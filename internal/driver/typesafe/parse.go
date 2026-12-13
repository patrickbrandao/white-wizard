package typesafe

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/patrickbrandao/white-wizard/internal/core"
	"github.com/patrickbrandao/white-wizard/internal/driver"
)

// Limits of the request rules (documented, api/errors).
const (
	maxNesting  = 64
	maxChoices  = 255
	maxLevels   = 10
	maxBodySize = 32 << 20
)

// Question types.
const (
	typeNoul   = "noul"
	typeChoice = "choice"
	typeScore  = "score"
	typeBox    = "box"
)

var questionTypes = []string{typeNoul, typeChoice, typeScore, typeBox}

// entry is one member of a JSON object, in the order of the text.
type entry struct {
	key string
	raw json.RawMessage
}

// question is one named question of the request.
type question struct {
	name string
	typ  string
	raw  json.RawMessage
	// instructions and criteria as sent (nil when absent).
	instructions json.RawMessage
	criteria     json.RawMessage
	// options are a choice's names and levels a score's descriptions, in
	// the order of the request.
	options []string
	levels  []json.RawMessage
}

// parsed is a request body that passed the validation.
type parsed struct {
	model     string
	state     json.RawMessage
	questions []question
	assets    []entry
}

// kindOf is the JSON type of raw: o(bject), a(rray), s(tring), n(ull),
// b(oolean) or 0 (number).
func kindOf(raw []byte) byte {
	raw = bytes.TrimLeft(raw, " \t\r\n")
	if len(raw) == 0 {
		return 'n'
	}
	switch raw[0] {
	case '{':
		return 'o'
	case '[':
		return 'a'
	case '"':
		return 's'
	case 'n':
		return 'n'
	case 't', 'f':
		return 'b'
	}
	return '0'
}

// entries reads the members of the object raw in order; a repeated key
// keeps its first position and its last value, as a Python dict does.
func entries(raw []byte) []entry {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if _, err := dec.Token(); err != nil {
		return nil
	}
	var out []entry
	at := map[string]int{}
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return out
		}
		var v json.RawMessage
		if dec.Decode(&v) != nil {
			return out
		}
		k, _ := t.(string)
		if i, ok := at[k]; ok {
			out[i].raw = v
			continue
		}
		at[k] = len(out)
		out = append(out, entry{key: k, raw: v})
	}
	return out
}

// field returns the member named key.
func field(es []entry, key string) (json.RawMessage, bool) {
	for _, e := range es {
		if e.key == key {
			return e.raw, true
		}
	}
	return nil, false
}

// elements reads the items of the array raw.
func elements(raw []byte) []json.RawMessage {
	var out []json.RawMessage
	_ = json.Unmarshal(raw, &out)
	return out
}

func text(raw []byte) string {
	var s string
	_ = json.Unmarshal(raw, &s)
	return s
}

func loc(base []any, more ...any) []any {
	return append(append([]any{}, base...), more...)
}

func missing(at []any, parent []byte) vErr {
	return vErr{typ: "missing", loc: at, msg: "Field required", input: preview(parent)}
}

// contentErrs are the errors of a value that is not text, an object or a
// list (pydantic reports each member of the union).
func contentErrs(at []any, raw []byte) []vErr {
	in := preview(raw)
	return []vErr{
		{typ: "string_type", loc: loc(at, "str"), msg: "Input should be a valid string", input: in},
		{typ: "dict_type", loc: loc(at, "dict[str,any]"), msg: "Input should be a valid dictionary", input: in},
		{typ: "list_type", loc: loc(at, "list[any]"), msg: "Input should be a valid list", input: in},
	}
}

// content checks a string | object | array value; null passes when
// nullable.
func content(at []any, raw []byte, nullable bool) []vErr {
	switch kindOf(raw) {
	case 's', 'o', 'a':
		return nil
	case 'n':
		if nullable {
			return nil
		}
	}
	return contentErrs(at, raw)
}

func tooShort(at []any, raw []byte, what string) vErr {
	return vErr{
		typ: "too_short", loc: at, input: preview(raw),
		msg: what + " should have at least 1 item after validation, not 0",
		ctx: []kv{{"field_type", what}, {"min_length", 1}, {"actual_length", 0}},
	}
}

func tooLong(at []any, raw []byte, what string, maxLen, n int) vErr {
	return vErr{
		typ: "too_long", loc: at, input: preview(raw),
		msg: what + " should have at most " + strconv.Itoa(maxLen) + " items after validation, not " + strconv.Itoa(n),
		ctx: []kv{{"field_type", what}, {"max_length", maxLen}, {"actual_length", n}},
	}
}

// decode validates the JSON text body as the API's request model does
// (the OpenAPI schema; FastAPI and pydantic write the 422). It returns
// what it could read even with errors.
func decode(body []byte) (*parsed, []vErr) {
	root := []any{"body"}
	if kindOf(body) != 'o' {
		return &parsed{}, []vErr{{
			typ: "model_attributes_type", loc: root, input: preview(body),
			msg: "Input should be a valid dictionary or object to extract fields from",
		}}
	}
	top := entries(body)
	p := &parsed{}
	var errs []vErr

	if raw, ok := field(top, "model"); !ok {
		errs = append(errs, missing(loc(root, "model"), body))
	} else if kindOf(raw) != 's' {
		errs = append(errs, vErr{typ: "string_type", loc: loc(root, "model"), msg: "Input should be a valid string", input: preview(raw)})
	} else {
		p.model = text(raw)
	}

	if raw, ok := field(top, "state"); !ok {
		errs = append(errs, missing(loc(root, "state"), body))
	} else {
		p.state = raw
		errs = append(errs, content(loc(root, "state"), raw, false)...)
	}

	if raw, ok := field(top, "questions"); !ok {
		errs = append(errs, missing(loc(root, "questions"), body))
	} else if at := loc(root, "questions"); kindOf(raw) != 'o' {
		errs = append(errs, vErr{typ: "dict_type", loc: at, msg: "Input should be a valid dictionary", input: preview(raw)})
	} else if qs := entries(raw); len(qs) == 0 {
		errs = append(errs, tooShort(at, raw, "Dictionary"))
	} else {
		for _, e := range qs {
			q, qe := decodeQuestion(loc(at, e.key), e)
			errs = append(errs, qe...)
			p.questions = append(p.questions, q)
		}
	}

	if raw, ok := field(top, "assets"); ok && kindOf(raw) != 'n' {
		at := loc(root, "assets")
		switch as := entries(raw); {
		case kindOf(raw) != 'o':
			errs = append(errs, vErr{typ: "dict_type", loc: at, msg: "Input should be a valid dictionary", input: preview(raw)})
		case len(as) == 0:
			errs = append(errs, tooShort(at, raw, "Dictionary"))
		default:
			for _, e := range as {
				errs = append(errs, decodeAsset(loc(at, e.key), e.raw)...)
			}
			p.assets = as
		}
	}
	return p, errs
}

func decodeQuestion(at []any, e entry) (question, []vErr) {
	q := question{name: e.key, raw: e.raw}
	if kindOf(e.raw) != 'o' {
		return q, []vErr{{
			typ: "model_attributes_type", loc: at, input: preview(e.raw),
			msg: "Input should be a valid dictionary or object to extract fields from",
		}}
	}
	fs := entries(e.raw)
	tag, ok := field(fs, "type")
	if !ok {
		return q, []vErr{{
			typ: "union_tag_not_found", loc: at, input: preview(e.raw),
			msg: "Unable to extract tag using discriminator 'type'",
			ctx: []kv{{"discriminator", "'type'"}},
		}}
	}
	name := strings.Trim(string(bytes.TrimSpace(tag)), `"`)
	if kindOf(tag) == 's' {
		name = text(tag)
	}
	known := false
	for _, t := range questionTypes {
		known = known || kindOf(tag) == 's' && t == name
	}
	if !known {
		return q, []vErr{{
			typ: "union_tag_invalid", loc: at, input: preview(e.raw),
			msg: "Input tag '" + name + "' found using 'type' does not match any of the expected tags: 'noul', 'choice', 'score', 'box'",
			ctx: []kv{{"discriminator", "'type'"}, {"tag", name}, {"expected_tags", "'noul', 'choice', 'score', 'box'"}},
		}}
	}
	q.typ = name
	at = loc(at, name)
	var errs []vErr
	if raw, ok := field(fs, "instructions"); ok {
		q.instructions = raw
		errs = append(errs, content(loc(at, "instructions"), raw, true)...)
	}
	crit, hasCrit := field(fs, "criteria")
	cat := loc(at, "criteria")
	switch name {
	case typeChoice:
		switch {
		case !hasCrit:
			errs = append(errs, missing(cat, e.raw))
		case kindOf(crit) != 'o':
			errs = append(errs, vErr{typ: "dict_type", loc: cat, msg: "Input should be a valid dictionary", input: preview(crit)})
		default:
			opts := entries(crit)
			switch {
			case len(opts) == 0:
				errs = append(errs, tooShort(cat, crit, "Dictionary"))
			case len(opts) > maxChoices:
				errs = append(errs, tooLong(cat, crit, "Dictionary", maxChoices, len(opts)))
			}
			for _, o := range opts {
				q.options = append(q.options, o.key)
				errs = append(errs, content(loc(cat, o.key), o.raw, true)...)
			}
			q.criteria = crit
		}
	case typeScore:
		switch {
		case !hasCrit:
			errs = append(errs, missing(cat, e.raw))
		case kindOf(crit) != 'a':
			errs = append(errs, vErr{typ: "list_type", loc: cat, msg: "Input should be a valid list", input: preview(crit)})
		default:
			q.levels = elements(crit)
			switch {
			case len(q.levels) == 0:
				errs = append(errs, tooShort(cat, crit, "List"))
			case len(q.levels) > maxLevels:
				errs = append(errs, tooLong(cat, crit, "List", maxLevels, len(q.levels)))
			}
			for i, l := range q.levels {
				errs = append(errs, content(loc(cat, i), l, false)...)
			}
			q.criteria = crit
		}
	case typeNoul:
		switch {
		case !hasCrit || kindOf(crit) == 'n':
		case kindOf(crit) != 'o':
			errs = append(errs, vErr{
				typ: "model_attributes_type", loc: cat, input: preview(crit),
				msg: "Input should be a valid dictionary or object to extract fields from",
			})
		default:
			cs := entries(crit)
			for _, k := range []string{"true", "false"} {
				if raw, ok := field(cs, k); ok {
					errs = append(errs, content(loc(cat, k), raw, true)...)
				}
			}
			q.criteria = crit
		}
	}
	return q, errs
}

func decodeAsset(at []any, raw []byte) []vErr {
	if kindOf(raw) != 'o' {
		return []vErr{{
			typ: "model_attributes_type", loc: at, input: preview(raw),
			msg: "Input should be a valid dictionary or object to extract fields from",
		}}
	}
	fs := entries(raw)
	var errs []vErr
	if v, ok := field(fs, "type"); ok && (kindOf(v) != 's' || text(v) != "image") {
		errs = append(errs, vErr{
			typ: "literal_error", loc: loc(at, "type"), msg: "Input should be 'image'", input: preview(v),
			ctx: []kv{{"expected", "'image'"}},
		})
	}
	if v, ok := field(fs, "format"); ok && kindOf(v) != 'n' {
		if f := text(v); kindOf(v) != 's' || f != "png" && f != "jpg" && f != "jpeg" {
			errs = append(errs, vErr{
				typ: "literal_error", loc: loc(at, "format"), msg: "Input should be 'png', 'jpg' or 'jpeg'", input: preview(v),
				ctx: []kv{{"expected", "'png', 'jpg' or 'jpeg'"}},
			})
		}
	}
	for _, k := range []string{"data_base64", "part"} {
		if v, ok := field(fs, k); ok && kindOf(v) != 's' && kindOf(v) != 'n' {
			errs = append(errs, vErr{typ: "string_type", loc: loc(at, k), msg: "Input should be a valid string", input: preview(v)})
		}
	}
	return errs
}

// walked is what a pass over a JSON value found.
type walked struct {
	depth   int      // nested levels of objects and arrays
	bigNum  bool     // a number a float64 cannot hold (1e400)
	strings []string // every string value
}

// walk reads raw once: nesting, numbers out of range and the strings.
func walk(raw []byte) walked {
	var w walked
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if dec.Decode(&v) == nil {
		w.visit(v, 0)
	}
	return w
}

func (w *walked) visit(v any, depth int) {
	switch x := v.(type) {
	case map[string]any:
		w.depth = max(w.depth, depth+1)
		for _, e := range x {
			w.visit(e, depth+1)
		}
	case []any:
		w.depth = max(w.depth, depth+1)
		for _, e := range x {
			w.visit(e, depth+1)
		}
	case json.Number:
		if _, err := strconv.ParseFloat(x.String(), 64); err != nil {
			w.bigNum = true
		}
	case string:
		w.strings = append(w.strings, x)
	}
}

// ParseRequest reads POST /v1/systemone in the order the real API checks
// (spec 006 16.8): the Content-Encoding (415) and, on a plain JSON body,
// its syntax (422 json_invalid) come before the key (observed); the rest
// comes after it.
func (d *Driver) ParseRequest(kind driver.Kind, body []byte, h driver.Headers) (*core.Request, *core.Error) {
	if kind != driver.KindSystemOne {
		return nil, &core.Error{Kind: core.ErrNotFound}
	}
	enc := strings.ToLower(strings.TrimSpace(h.Get("content-encoding")))
	switch enc {
	case "", "identity", "gzip", "x-gzip", "zstd":
	default:
		msg := "Unsupported Content-Encoding '" + h.Get("content-encoding") + "'; supported: gzip, zstd."
		return nil, beforeAuth(usageError(415, msg))
	}
	ct := mediaType(h.Get("content-type"))
	plain := enc == "" || enc == "identity"
	if plain && isJSON(ct) && len(body) > 0 && utf8.Valid(body) && !bytes.HasPrefix(body, bom) {
		if sc := pyScan(body); sc.msg != "" {
			return nil, beforeAuth(jsonInvalid(sc))
		}
	}

	if !plain {
		var err *core.Error
		if body, err = inflate(enc, body); err != nil {
			return nil, err
		}
	}
	var parts map[string]filePart
	multi := strings.HasPrefix(ct, "multipart/form-data")
	switch {
	case multi:
		var err *core.Error
		if body, parts, err = readMultipart(h.Get("content-type"), body); err != nil {
			return nil, err
		}
	case len(body) == 0:
		return nil, validation(vErr{typ: "missing", loc: []any{"body"}, msg: "Field required", input: "null"})
	case !isJSON(ct):
		// Without a JSON content type FastAPI hands the body over as
		// text, which is not the request object.
		return nil, validation(vErr{
			typ: "model_attributes_type", loc: []any{"body"}, input: preview(body),
			msg: "Input should be a valid dictionary or object to extract fields from",
		})
	}
	if err := syntax(body); err != nil {
		return nil, err
	}
	p, errs := decode(body)
	if len(errs) > 0 {
		return nil, validation(errs...)
	}
	if err := rules(p); err != nil {
		return nil, err
	}
	uses, err := checkImages(p, parts, multi, h)
	if err != nil {
		return nil, err
	}
	return &core.Request{
		Driver: d.Name(), Endpoint: core.EndpointChat, Model: p.model, Raw: body,
		MaxTokens: outputTokens(p.questions),
		Messages:  []core.Message{{Role: "user", Content: promptText(p), ImageParts: uses}},
	}, nil
}

var bom = []byte{0xEF, 0xBB, 0xBF}

func jsonInvalid(sc scanResult) *core.Error {
	return validation(vErr{
		typ: "json_invalid", loc: []any{"body", sc.pos}, msg: "JSON decode error", input: "{}",
		ctx: []kv{{"error", sc.msg}},
	})
}

// syntax applies the request rules to the JSON text (documented: UTF-8
// without a BOM, finite numbers) and its syntax.
func syntax(body []byte) *core.Error {
	switch {
	case bytes.HasPrefix(body, bom):
		return usageError(400, "Request body must be UTF-8 JSON without a byte order mark (BOM).")
	case !utf8.Valid(body):
		return usageError(400, "Request body is not valid UTF-8.")
	}
	sc := pyScan(body)
	switch {
	case sc.msg != "":
		return jsonInvalid(sc)
	case sc.deep:
		return usageError(400, nestingMessage)
	case sc.nonFinite:
		return usageError(400, finiteMessage)
	}
	return nil
}

const (
	nestingMessage = "Request content is nested too deeply; state, instructions and criteria accept at most 64 nested levels of objects and arrays."
	finiteMessage  = "Request numbers must be finite; NaN, Infinity and numbers too large to represent are rejected."
)

// rules applies the request rules to a valid request: nesting of state,
// instructions and criteria and numbers a float cannot hold.
func rules(p *parsed) *core.Error {
	vals := []json.RawMessage{p.state}
	for _, q := range p.questions {
		vals = append(vals, q.instructions, q.criteria)
	}
	for _, v := range vals {
		if len(v) == 0 {
			continue
		}
		switch w := walk(v); {
		case w.depth > maxNesting:
			return usageError(400, nestingMessage)
		case w.bigNum:
			return usageError(400, finiteMessage)
		}
	}
	return nil
}

// mediaType is the lower-cased media type of a Content-Type value.
func mediaType(v string) string {
	v, _, _ = strings.Cut(v, ";")
	return strings.ToLower(strings.TrimSpace(v))
}

// isJSON reports whether ct is application/json or application/*+json.
func isJSON(ct string) bool {
	sub, ok := strings.CutPrefix(ct, "application/")
	return ok && (sub == "json" || strings.HasSuffix(sub, "+json"))
}

// promptText is what the engine counts as the prompt: the state once and
// every question's instructions and criteria.
func promptText(p *parsed) string {
	var b strings.Builder
	if kindOf(p.state) == 's' {
		b.WriteString(text(p.state))
	} else {
		b.Write(p.state)
	}
	for _, q := range p.questions {
		b.WriteString("\n" + q.name + " (" + q.typ + ")")
		for _, v := range []json.RawMessage{q.instructions, q.criteria} {
			if len(v) > 0 && kindOf(v) != 'n' {
				b.WriteByte(' ')
				if kindOf(v) == 's' {
					b.WriteString(text(v))
				} else {
					b.Write(v)
				}
			}
		}
	}
	return b.String()
}
