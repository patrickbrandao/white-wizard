package engine

import (
	"strings"
	"testing"

	"github.com/patrickbrandao/white-wizard/internal/config"
	"github.com/patrickbrandao/white-wizard/internal/core"
	"github.com/patrickbrandao/white-wizard/internal/limits"
)

// userID is the id of the user subject of subs ("" when absent).
func userID(subs []limits.Subject) string {
	for _, s := range subs {
		if s.Entity.Kind == limits.KindUser {
			return s.Entity.ID
		}
	}
	return ""
}

// TestSubjectsCapClientID: a user id (body user or x-opencode-session)
// above 200 bytes becomes a stable capped id; up to 200 bytes it is kept.
func TestSubjectsCapClientID(t *testing.T) {
	cfg, err := config.Parse([]byte(`
keys:
  - {key: k1, account: a1}
models:
  - id: m1
`))
	if err != nil {
		t.Fatal(err)
	}
	e := New(cfg, limits.NewMemory(), nil, NewMetrics(newReg(), nil), discardLog())
	oc := covDriver(t, "opencode")
	key := cfg.FindKey("k1")
	subjects := func(req *core.Request) []limits.Subject {
		return e.subjects(cfg, oc, key, req, &cfg.Models[0])
	}
	exact := strings.Repeat("u", limits.MaxEntityID)
	if got := userID(subjects(&core.Request{Metadata: map[string]string{"user": exact}})); got != exact {
		t.Fatalf("a 200-byte user changed (%d bytes)", len(got))
	}
	long := strings.Repeat("u", 4096)
	first := userID(subjects(&core.Request{Metadata: map[string]string{"user": long}}))
	second := userID(subjects(&core.Request{Metadata: map[string]string{"user": long}}))
	if len(first) > limits.MaxEntityID || first != second || first != limits.CapEntityID(long) {
		t.Fatalf("long user not capped: %d / %d bytes", len(first), len(second))
	}
	sess := strings.Repeat("s", 9000)
	hdr := func() []limits.Subject {
		return subjects(&core.Request{Headers: map[string]string{"x-opencode-session": sess}})
	}
	a, b := userID(hdr()), userID(hdr())
	if len(a) > limits.MaxEntityID || a != b || a != limits.CapEntityID(sess) {
		t.Fatalf("long session not capped: %d / %d bytes", len(a), len(b))
	}
	if got := userID(subjects(&core.Request{Headers: map[string]string{"x-opencode-session": "ses_1"}})); got != "ses_1" {
		t.Fatalf("short session changed: %q", got)
	}
}
