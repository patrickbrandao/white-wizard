package main

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestAdminConfigRoundTripKeepsAPIKeys: on a real `wwz serve`, the body of
// GET /admin/config (keys as a list, every key masked) sent back to
// POST /admin/config keeps the API keys: the real keys still authenticate on
// the data plane and the mask never does. A masked key without a current key
// to keep is refused and changes nothing.
func TestAdminConfigRoundTripKeepsAPIKeys(t *testing.T) {
	cleanEnv(t)
	t.Setenv("WWZ_ADMIN_TOKEN", "tok")
	path := filepath.Join(t.TempDir(), "wwz.yaml")
	writeFile(t, path, `
server: {seed: 7}
keys:
  - {key: fake-key-one, label: one}
  - {key: fake-key-two, label: two}
models:
  - id: m-plain
    protocols: [openai]
    latency: {ttft: 0ms, itl: 0ms}
`)
	in := startServe(t, "-config", path)
	admin := map[string]string{"Authorization": "Bearer tok", "Content-Type": "application/json"}
	chat := func(key string) (int, string) {
		h := map[string]string{"Authorization": "Bearer " + key, "Content-Type": "application/json"}
		code, _, body := do(t, "POST", url(in.a.Data, "/v1/chat/completions"), h, `{"model":"m-plain","messages":[{"role":"user","content":"hi"}]}`)
		return code, body
	}
	check := func(when string) {
		t.Helper()
		for _, key := range []string{"fake-key-one", "fake-key-two"} {
			if code, body := chat(key); code != 200 {
				t.Fatalf("%s: real key %s: %d %s", when, key, code, body)
			}
		}
		if code, body := chat("***"); code != 401 {
			t.Fatalf("%s: the mask authenticated: %d %s", when, code, body)
		}
	}
	check("before")

	code, _, doc := do(t, "GET", url(in.a.Admin, "/admin/config"), admin, "")
	if code != 200 || strings.Contains(doc, "fake-key-") || !strings.Contains(doc, `"key":"***"`) {
		t.Fatalf("GET /admin/config: %d %s", code, doc)
	}
	if code, _, out := do(t, "POST", url(in.a.Admin, "/admin/config"), admin, doc); code != 200 {
		t.Fatalf("round trip: %d %s", code, out)
	}
	check("after the round trip")

	// A new key in clear next to the masked ones is accepted.
	body := `{"keys":[{"key":"***","label":"one"},{"key":"***","label":"two"},{"key":"fake-key-three","label":"three"}]}`
	if code, _, out := do(t, "POST", url(in.a.Admin, "/admin/config"), admin, body); code != 200 {
		t.Fatalf("list with a new key: %d %s", code, out)
	}
	check("after adding a key")
	if code, out := chat("fake-key-three"); code != 200 {
		t.Fatalf("new key: %d %s", code, out)
	}

	// A masked key with no current key of that label is refused; nothing changes.
	body = `{"keys":[{"key":"***","label":"one"},{"key":"***","label":"ghost"}]}`
	if code, _, out := do(t, "POST", url(in.a.Admin, "/admin/config"), admin, body); code != 400 || !strings.Contains(out, "ghost") {
		t.Fatalf("masked key without a current one: %d %s", code, out)
	}
	check("after the refused patch")
	if code, out := chat("fake-key-three"); code != 200 {
		t.Fatalf("refused patch dropped a key: %d %s", code, out)
	}
}
