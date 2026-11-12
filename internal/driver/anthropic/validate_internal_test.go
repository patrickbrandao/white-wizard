package anthropic

import (
	"strconv"
	"strings"
	"testing"

	"github.com/patrickbrandao/white-wizard/internal/driver"
)

// Moved from internal/server with the validator (task 388); the HTTP cases
// stay in internal/server/validate_test.go.

func TestSerdeError(t *testing.T) {
	cases := map[string]string{
		`{"a":[1,2]}`:          "",
		` {"a": -1.5e+3} `:     "",
		`"\u00e9\n"`:           "",
		``:                     "EOF while parsing a value at line 1 column 0",
		`{"a":1}` + "\n x":     "trailing characters at line 2 column 2",
		`{`:                    "EOF while parsing an object at line 1 column 1",
		`{"a"`:                 "EOF while parsing an object at line 1 column 4",
		`{"a" 1}`:              "expected `:` at line 1 column 6",
		`{"a":1 "b":2}`:        "expected `,` or `}` at line 1 column 8",
		`{"a":1,}`:             "trailing comma at line 1 column 8",
		`{1:2}`:                "key must be a string at line 1 column 2",
		`{"a":1,`:              "EOF while parsing a value at line 1 column 7",
		`[1,]`:                 "trailing comma at line 1 column 4",
		`[1 2]`:                "expected `,` or `]` at line 1 column 4",
		`[1,`:                  "EOF while parsing a value at line 1 column 3",
		`[`:                    "EOF while parsing a list at line 1 column 1",
		`nul`:                  "EOF while parsing a value at line 1 column 3",
		`nux`:                  "expected ident at line 1 column 3",
		`tru`:                  "EOF while parsing a value at line 1 column 3",
		`falsy`:                "expected ident at line 1 column 5",
		`-`:                    "EOF while parsing a value at line 1 column 1",
		`-x`:                   "invalid number at line 1 column 2",
		`1.`:                   "EOF while parsing a value at line 1 column 2",
		`1.x`:                  "invalid number at line 1 column 3",
		`1e`:                   "EOF while parsing a value at line 1 column 2",
		`1ex`:                  "invalid number at line 1 column 3",
		`"abc`:                 "EOF while parsing a string at line 1 column 4",
		`"a\`:                  "EOF while parsing a string at line 1 column 3",
		`"a\q"`:                "invalid escape at line 1 column 4",
		`"\u12`:                "EOF while parsing a string at line 1 column 5",
		`"\u12x4"`:             "invalid escape at line 1 column 6",
		"\"a\x01\"":            "control character (\\u0000-\\u001F) found while parsing a string at line 1 column 3",
		`{"a":x}`:              "expected value at line 1 column 6",
		`["a",{"b":[true]}] ]`: "trailing characters at line 1 column 20",
	}
	for in, want := range cases {
		if got := serdeError([]byte(in)); got != want {
			t.Errorf("%q:\n got  %q\n want %q", in, got, want)
		}
	}
}

func TestValidatorBranches(t *testing.T) {
	// A body that is not an object, messages and blocks that are not
	// objects, and blocks of other types are left to the driver.
	for _, body := range []string{
		`[1]`,
		`{"model":"m","max_tokens":1,"messages":[1,{"role":"user","content":[1,{"type":"image","foo":1}]}]}`,
	} {
		if msg := anthropicCheck([]byte(body), anthropicFields[driver.KindMessages], nil); msg != "" {
			t.Errorf("%s: %s", body, msg)
		}
	}
	for in, want := range map[string]string{
		`[1 `:      "EOF while parsing a list at line 1 column 3",
		`[[1],x]`:  "expected value at line 1 column 6",
		`{"a":[x]`: "expected value at line 1 column 7",
		`{"a":1 `:  "EOF while parsing an object at line 1 column 7",
		`{"a`:      "EOF while parsing a string at line 1 column 3",
	} {
		if got := serdeError([]byte(in)); got != want {
			t.Errorf("%q: %q want %q", in, got, want)
		}
	}
	if hasBeta(nil, "x") {
		t.Fatal("beta without headers")
	}
	d := &Driver{}
	if err := d.ValidateRequest(driver.KindModels, nil, nil, nil); err != nil {
		t.Fatalf("models: %+v", err)
	}
}

// TestSerdeRecursionLimit: the parser refuses the 128th open array or
// object, as serde_json's default recursion limit does, whatever follows
// it; 127 levels and any number of siblings pass.
func TestSerdeRecursionLimit(t *testing.T) {
	const objOpen = `{"a":`
	// nest opens n levels, level k (0-based) as an object when object(k)
	// and as a list otherwise. It returns the opening half, the closing
	// half and the column of the last opening bracket.
	nest := func(n int, object func(k int) bool) (open, shut string, col int) {
		var o strings.Builder
		closing := make([]byte, n)
		for k := 0; k < n; k++ {
			col = o.Len() + 1
			if object(k) {
				o.WriteString(objOpen)
				closing[n-1-k] = '}'
			} else {
				o.WriteByte('[')
				closing[n-1-k] = ']'
			}
		}
		return o.String(), string(closing), col
	}
	kinds := map[string]func(int) bool{
		"lists":   func(int) bool { return false },
		"objects": func(int) bool { return true },
		"mixed":   func(k int) bool { return k%2 == 1 },
	}
	limit := func(col int) string {
		return "recursion limit exceeded at line 1 column " + strconv.Itoa(col)
	}
	for name, kind := range kinds {
		// 127 levels, closed, with a scalar inside.
		open, shut, _ := nest(127, kind)
		if got := serdeError([]byte(open + "1" + shut)); got != "" {
			t.Errorf("%s, 127 levels: %q", name, got)
		}
		// Siblings do not add up: two 126-level values inside one list.
		in, out, _ := nest(126, kind)
		if got := serdeError([]byte("[" + in + "1" + out + "," + in + "1" + out + "]")); got != "" {
			t.Errorf("%s, 127 levels twice: %q", name, got)
		}
		// The 128th bracket is refused where it opens, closed or not.
		open, shut, col := nest(128, kind)
		for _, doc := range []string{open, open + "1" + shut} {
			if got := serdeError([]byte(doc)); got != limit(col) {
				t.Errorf("%s, 128 levels:\n got  %q\n want %q", name, got, limit(col))
			}
		}
		// Far past the limit the answer is the same: the parser stops at
		// the 128th level instead of descending a level per byte.
		deep, _, _ := nest(1_000_000, kind)
		if got := serdeError([]byte(deep)); got != limit(col) {
			t.Errorf("%s, 1e6 levels:\n got  %q\n want %q", name, got, limit(col))
		}
	}
	// The exact text of the audit's acceptance criterion.
	if got := serdeError([]byte(strings.Repeat("[", 128))); got != "recursion limit exceeded at line 1 column 128" {
		t.Errorf("128 lists: %q", got)
	}
	// Line and column follow the offending bracket.
	if got := serdeError([]byte(strings.Repeat("[\n", 128))); got != "recursion limit exceeded at line 128 column 1" {
		t.Errorf("128 lists, one per line: %q", got)
	}
	// The message reaches the client with the prefix of an invalid body.
	want := "The request body is not valid JSON: recursion limit exceeded at line 1 column 128"
	if got := anthropicCheck([]byte(strings.Repeat("[", 4096)), anthropicFields[driver.KindMessages], nil); got != want {
		t.Errorf("anthropicCheck:\n got  %q\n want %q", got, want)
	}
}
