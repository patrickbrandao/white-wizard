package admin

import (
	"strings"
	"testing"
)

// A patch that fails YAML decoding answers 400 with the error position but
// without the source excerpt: the document is the effective configuration,
// secrets unmasked.
func TestPatchYAMLErrorHidesSecrets(t *testing.T) {
	const secret = "sk-secret-0123456789"
	s := newServer(t, fastCfg+"store: {password: pw-secret-42}\nkeys:\n  - {key: "+secret+", label: a}\n")
	r := do(t, s, "POST", "/admin/config", "application/json", `{"store":{"bogus":1}}`)
	want(t, r, 400)
	body := string(r.body)
	for _, v := range []string{secret, "pw-secret-42", testToken} {
		if strings.Contains(body, v) {
			t.Fatalf("400 leaks %q: %s", v, body)
		}
	}
	if strings.Contains(body, " | ") {
		t.Fatalf("400 carries the source excerpt: %s", body)
	}
	if !strings.Contains(body, `unknown field \"bogus\"`) || !strings.Contains(body, "config: [") {
		t.Fatalf("400 without the field and the position: %s", body)
	}
}
