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

// Texts observed on the real API on 2026-12-12 (no key was needed: spec
// 006 16.8).
const (
	msgNoKey      = "Must supply an API key! Check your request and try again."
	msgBadKey     = "Cannot authenticate with the server. Please check your API key and try again."
	msgNotFound   = "Not Found"
	msgNotAllowed = "Method Not Allowed"
)

// error_type values. authentication_error and api_usage_error were
// observed; max_tokens_exceeded is documented; the others are not
// conferred (spec 006, "Não conferidos no real").
const (
	typeAuth       = "authentication_error"
	typeUsage      = "api_usage_error"
	typeContext    = "max_tokens_exceeded"
	typePermission = "permission_error"
	typeRateLimit  = "rate_limit_error"
	typeOverloaded = "overloaded_error"
	typeServer     = "internal_server_error"
)

// extraBody is the Error.Extra key of a body the parser already built (the
// 422 list of FastAPI).
const extraBody = "typesafe:body"

// quote is s as a JSON string the way the real API writes it: UTF-8 as it
// is, nothing escaped for HTML.
func quote(s string) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s) // a string always encodes
	return strings.TrimSuffix(buf.String(), "\n")
}

// detailBody is {"detail":{"error_type","message"}}.
func detailBody(errType, msg string) []byte {
	return []byte(`{"detail":{"error_type":` + quote(errType) + `,"message":` + quote(msg) + `}}`)
}

// plainBody is {"detail":"<text>"}, the framework's own 404 and 405.
func plainBody(text string) []byte { return []byte(`{"detail":` + quote(text) + `}`) }

// usageError is a 400 of the application's own checks.
func usageError(status int, msg string) *core.Error {
	return &core.Error{Kind: core.ErrInvalidRequest, Status: status, Message: msg}
}

// vErr is one item of the 422 "detail" list (pydantic's error).
type vErr struct {
	typ   string
	loc   []any // strings and ints
	msg   string
	input string // text preview of the rejected input
	ctx   []kv   // in order; nil = no ctx
}

type kv struct {
	k string
	v any // string or int
}

// previewMax bounds the input preview; longer text ends with "…" (the
// OpenAPI says "may be shortened with …"; the length is not conferred).
const previewMax = 200

func preview(raw []byte) string {
	s := string(bytes.TrimSpace(raw))
	if len(s) <= previewMax {
		return s
	}
	cut := previewMax
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

func (e vErr) json() string {
	var b strings.Builder
	b.WriteString(`{"type":` + quote(e.typ) + `,"loc":[`)
	for i, l := range e.loc {
		if i > 0 {
			b.WriteByte(',')
		}
		switch v := l.(type) {
		case int:
			b.WriteString(strconv.Itoa(v))
		case string:
			b.WriteString(quote(v))
		}
	}
	b.WriteString(`],"msg":` + quote(e.msg) + `,"input":` + quote(e.input))
	if e.ctx != nil {
		b.WriteString(`,"ctx":{`)
		for i, c := range e.ctx {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(quote(c.k) + ":")
			switch v := c.v.(type) {
			case int:
				b.WriteString(strconv.Itoa(v))
			case string:
				b.WriteString(quote(v))
			}
		}
		b.WriteByte('}')
	}
	b.WriteByte('}')
	return b.String()
}

// validation is the 422 with the given items.
func validation(items ...vErr) *core.Error {
	parts := make([]string, len(items))
	for i, it := range items {
		parts[i] = it.json()
	}
	body := []byte(`{"detail":[` + strings.Join(parts, ",") + `]}`)
	return &core.Error{Kind: core.ErrInvalidRequest, Status: 422, Message: items[0].msg, Extra: map[string]any{extraBody: body}}
}

// beforeAuth marks e as raised before the credential is looked at.
func beforeAuth(e *core.Error) *core.Error {
	if e.Extra == nil {
		e.Extra = map[string]any{}
	}
	e.Extra[driver.ExtraBeforeAuth] = true
	return e
}

func orDefault(msg, def string) string {
	if msg == "" {
		return def
	}
	return msg
}

// ceilSeconds is d in whole seconds, rounded up, at least 1.
func ceilSeconds(e *core.Error) string {
	s := int64((e.RetryAfter + 999999999) / 1000000000)
	return strconv.FormatInt(max(s, 1), 10)
}

// presentedKey reports whether the request carries a bearer token.
func presentedKey(req *core.Request) bool {
	if req == nil {
		return false
	}
	return credentialOf(driver.MapHeaders(req.Headers)).Key != ""
}

// errorBody maps an error to the real answer: status, body and headers.
func errorBody(req *core.Request, e *core.Error) (int, []byte, map[string]string) {
	hdr := map[string]string{}
	var (
		status int
		body   []byte
	)
	switch e.Kind {
	case core.ErrInvalidRequest:
		status, body = 400, detailBody(typeUsage, orDefault(e.Message, "The request is invalid."))
	case core.ErrContentFilter:
		// The API has no content filter: an operator asking for one gets
		// the generic refusal.
		status, body = 400, detailBody(typeUsage, orDefault(e.Message, "The request was refused."))
	case core.ErrContextLength:
		status, body = 400, detailBody(typeContext, orDefault(e.Message, "The request is longer than the model's context length."))
	case core.ErrInvalidAPIKey:
		// Observed: 403 without a bearer token, 401 with one that is not
		// a key.
		status, body = 401, detailBody(typeAuth, msgBadKey)
		if !presentedKey(req) {
			status, body = 403, detailBody(typeAuth, msgNoKey)
		}
	case core.ErrPermission, core.ErrGeoBlocked, core.ErrAccountSuspended, core.ErrAccountBanned, core.ErrForgedRequest:
		status, body = 403, detailBody(typePermission, orDefault(e.Message, "You do not have access to this resource."))
	case core.ErrModelNotFound:
		name := ""
		if req != nil {
			name = req.Model
		}
		status, body = 400, detailBody(typeUsage, orDefault(e.Message, "Unknown model '"+name+"'. Use GET /v1/models to list the available models."))
	case core.ErrNotFound, core.ErrMissingSession:
		status, body = 404, plainBody(msgNotFound)
	case core.ErrMethodNotAllowed:
		status, body = 405, plainBody(msgNotAllowed)
	case core.ErrRequestTooLarge:
		status, body = 413, detailBody(typeUsage, "Request body is too large; the limit is 32 MiB.")
	case core.ErrRateLimit, core.ErrSlowDown, core.ErrQuota, core.ErrSpendLimit, core.ErrBudget:
		status, body = 429, detailBody(typeRateLimit, orDefault(e.Message, "Rate limit exceeded. Retry after a short delay."))
		if e.RetryAfter > 0 && (e.Kind == core.ErrRateLimit || e.Kind == core.ErrSlowDown) {
			hdr["retry-after"] = ceilSeconds(e)
		}
	case core.ErrOverloaded:
		status, body = 529, detailBody(typeOverloaded, orDefault(e.Message, "TypeSafe is temporarily overloaded. Retry after a short delay."))
		if e.RetryAfter > 0 {
			hdr["retry-after"] = ceilSeconds(e)
		}
	case core.ErrBadGateway:
		status, body = 502, detailBody(typeServer, orDefault(e.Message, "Bad gateway."))
	case core.ErrGatewayTimeout:
		status, body = 504, detailBody(typeServer, orDefault(e.Message, "Gateway timeout."))
	default:
		status, body = 500, detailBody(typeServer, orDefault(e.Message, "Internal server error."))
	}
	if e.Status > 0 {
		status = e.Status
	}
	if b, ok := e.Extra[extraBody].([]byte); ok {
		body = b
	}
	return status, body, hdr
}

// WriteError renders e as the real API does. Every error carries
// x-typesafe-request-id (observed, 404 and 405 included).
func (d *Driver) WriteError(w core.ResponseWriter, req *core.Request, e *core.Error, _ *core.RateLimitState) {
	status, body, hdr := errorBody(req, e)
	// A chaos/next raw body replaces the envelope; status and headers stay.
	b, ct := e.RenderBody(body, "application/json")
	w.Status(status)
	w.Header("Content-Type", ct)
	w.Header("Content-Length", strconv.Itoa(len(b)))
	w.Header(requestIDHeader, requestIDOf(req))
	for k, v := range hdr {
		w.Header(k, v)
	}
	for k, v := range e.Extra {
		if s, ok := v.(string); ok && strings.HasPrefix(k, "header:") {
			w.Header(strings.TrimPrefix(k, "header:"), s)
		}
	}
	_, _ = w.Write(b)
	_ = w.Flush()
}
