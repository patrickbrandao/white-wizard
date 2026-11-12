package admin

import (
	"strings"
	"testing"
)

const maskedKeysCfg = `
admin: {token: fake-admin-token}
store: {password: fake-store-pass}
keys:
  - {key: fake-key-a, label: a}
  - {key: fake-key-b, label: b, tier: default}
`

// details returns the validation details of a 400 answer.
func details(t *testing.T, r resp) string {
	t.Helper()
	var p struct {
		Details []string `json:"details"`
	}
	r.json(t, &p)
	return strings.Join(p.Details, "\n")
}

// TestPatchRoundTripKeepsMaskedKeys: the body of GET /admin/config (keys as a
// list, every secret masked) sent back unchanged keeps every secret; the mask
// never becomes an API key.
func TestPatchRoundTripKeepsMaskedKeys(t *testing.T) {
	s := newServer(t, maskedKeysCfg)
	r := do(t, s, "GET", "/admin/config", "", "")
	want(t, r, 200)
	if strings.Contains(string(r.body), "fake-") {
		t.Fatalf("secret leaked: %s", r.body)
	}
	r = do(t, s, "POST", "/admin/config", "application/json", string(r.body))
	want(t, r, 200)
	if strings.Contains(string(r.body), "fake-") {
		t.Fatalf("secret leaked in the answer: %s", r.body)
	}
	c := s.Config()
	if c.Admin.Token != "fake-admin-token" || c.Store.Password != "fake-store-pass" {
		t.Fatalf("secrets changed: %+v %+v", c.Admin, c.Store)
	}
	if len(c.Keys) != 2 || c.Keys[0].Key != "fake-key-a" || c.Keys[0].Label != "a" || c.Keys[1].Key != "fake-key-b" || c.Keys[1].Label != "b" {
		t.Fatalf("keys changed: %+v", c.Keys)
	}
	if k := c.FindKey(masked); k != nil {
		t.Fatalf("the mask became an API key: %+v", k)
	}
}

// TestPatchKeysListMaskedAndPlain: in a list, a masked item takes the current
// key of the same label wherever it sits, next to new keys in clear and to
// edits of other fields.
func TestPatchKeysListMaskedAndPlain(t *testing.T) {
	s := newServer(t, maskedKeysCfg)
	r := do(t, s, "POST", "/admin/config", "application/json",
		`{"keys":[{"key":"fake-key-new","label":"new"},{"key":"***","label":"b","status":"suspended"},{"key":"fake-key-a2","label":"a"}]}`)
	want(t, r, 200)
	c := s.Config()
	if len(c.Keys) != 3 {
		t.Fatalf("keys: %+v", c.Keys)
	}
	if k := c.FindKey("fake-key-new"); k == nil || k.Label != "new" {
		t.Fatalf("new key in clear: %+v", c.Keys)
	}
	if k := c.FindKey("fake-key-b"); k == nil || k.Label != "b" || k.Status != "suspended" {
		t.Fatalf("masked key not kept: %+v", c.Keys)
	}
	if k := c.FindKey("fake-key-a2"); k == nil || k.Label != "a" || c.FindKey("fake-key-a") != nil {
		t.Fatalf("key replaced in clear: %+v", c.Keys)
	}
	if c.FindKey(masked) != nil {
		t.Fatalf("the mask became an API key: %+v", c.Keys)
	}
}

// TestPatchMaskedKeyWithoutCurrentIsRefused: a masked key that names no
// single current key is refused with 400 and nothing changes, in both forms.
func TestPatchMaskedKeyWithoutCurrentIsRefused(t *testing.T) {
	cases := []struct{ name, cfg, body, msg string }{
		{"list, unknown label", maskedKeysCfg, `{"keys":[{"key":"***","label":"a"},{"key":"***","label":"ghost"}]}`, `keys[1].key is masked and there is no current key labeled "ghost"`},
		{"list, no label", maskedKeysCfg, `{"keys":[{"key":"***"}]}`, `keys[0].key is masked and the item has no label`},
		{"list, label repeated in the patch", maskedKeysCfg, `{"keys":[{"key":"***","label":"a"},{"key":"***","label":"a"}]}`, `keys[1].key is masked and the label "a" repeats`},
		{"list, ambiguous current label", `
keys:
  - {key: fake-key-a, label: dup}
  - {key: fake-key-b, label: dup}
`, `{"keys":[{"key":"***","label":"dup"}]}`, `keys[0].key is masked and more than one current key is labeled "dup"`},
		{"map, new label", maskedKeysCfg, `{"keys":{"ghost":{"key":"***","tier":"default"}}}`, `keys.ghost.key is masked and there is no current key labeled "ghost"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newServer(t, tc.cfg)
			before := s.Config()
			r := do(t, s, "POST", "/admin/config", "application/json", tc.body)
			want(t, r, 400)
			if got := details(t, r); !strings.Contains(got, tc.msg) {
				t.Fatalf("details %q, want %q", got, tc.msg)
			}
			if s.Config() != before {
				t.Fatal("a refused patch changed the configuration")
			}
		})
	}
}

// TestPatchRefusesTheMaskAsSecret: after the merge the literal mask is never
// accepted as admin.token, store.password or keys[].key, whatever path it
// came by (here: a configuration file that already holds it).
func TestPatchRefusesTheMaskAsSecret(t *testing.T) {
	for field, cfg := range map[string]string{
		"admin.token":    "admin: {token: \"***\"}\n",
		"store.password": "store: {password: \"***\"}\n",
		"keys[1].key":    "keys:\n  - {key: fake-key-a, label: a}\n  - {key: \"***\", label: b}\n",
	} {
		t.Run(field, func(t *testing.T) {
			s := newServer(t, cfg)
			before := s.Config()
			r := do(t, s, "POST", "/admin/config", "application/json", `{"vars":{"a":"b"}}`)
			want(t, r, 400)
			if got := details(t, r); !strings.Contains(got, field+` is the mask "***"`) {
				t.Fatalf("details %q, want them to name %s", got, field)
			}
			if s.Config() != before {
				t.Fatal("a refused patch changed the configuration")
			}
		})
	}
}

func TestKeepSecretsIgnoresOtherShapes(t *testing.T) {
	doc := map[string]any{"keys": []any{"not an object", map[string]any{"label": "a", "key": "fake-key-a"}}}
	for _, p := range []map[string]any{
		{"keys": "text"},
		{"keys": nil},
		{"keys": []any{"text", map[string]any{"label": "x", "key": "fake-clear"}}},
		{"keys": map[string]any{"a": nil, "b": "text", "c": map[string]any{"key": "fake-clear"}}},
	} {
		if err := keepSecrets(doc, p); err != nil {
			t.Fatalf("%v: %v", p, err)
		}
	}
	p := map[string]any{"keys": []any{map[string]any{"label": "a", "key": masked}}}
	if err := keepSecrets(doc, p); err != nil || p["keys"].([]any)[0].(map[string]any)["key"] != "fake-key-a" {
		t.Fatalf("restore: %v %v", p, err)
	}
	p = map[string]any{"keys": map[string]any{"a": map[string]any{"key": masked}}}
	if err := keepSecrets(doc, p); err != nil {
		t.Fatal(err)
	}
	if _, has := p["keys"].(map[string]any)["a"].(map[string]any)["key"]; has {
		t.Fatalf("masked key of a current label must leave the patch: %v", p)
	}
	if err := keepSecrets(map[string]any{}, map[string]any{"keys": []any{map[string]any{"label": "a", "key": masked}}}); err == nil {
		t.Fatal("a masked key against a document without keys must be refused")
	}
}
