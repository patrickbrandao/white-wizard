package config

import (
	"strings"
	"testing"
)

// TestKeyStatusAndExpiresAtValidation: keys[].status is one of the accepted
// states and keys[].expires_at is an RFC 3339 date-time; anything else is
// refused citing keys[i].<field> instead of leaving the key active forever
// (spec 003).
func TestKeyStatusAndExpiresAtValidation(t *testing.T) {
	for _, c := range []struct{ key, want string }{
		{`{key: k, status: gone}`, `config: keys[1].status must be one of active, suspended, banned, expired, revoked, deactivated, got "gone"`},
		{`{key: k, status: Banned}`, `keys[1].status must be one of`},
		{`{key: k, status: suspend}`, `keys[1].status must be one of`},
		{`{key: k, status: disabled}`, `keys[1].status must be one of`},
		{`{key: k, status: " active"}`, `keys[1].status must be one of`},
		{`{key: k, expires_at: "2026-01-01"}`, `config: keys[1].expires_at must be an RFC 3339 date-time (e.g. 2027-01-31T23:59:59Z), got "2026-01-01"`},
		{`{key: k, expires_at: "not a date"}`, `keys[1].expires_at must be an RFC 3339 date-time`},
		{`{key: k, expires_at: "2026-01-01 00:00:00"}`, `keys[1].expires_at must be an RFC 3339 date-time`},
		{`{key: k, expires_at: "1767225600"}`, `keys[1].expires_at must be an RFC 3339 date-time`},
		{`{key: k, expires_at: "2026-02-30T00:00:00Z"}`, `keys[1].expires_at must be an RFC 3339 date-time`},
	} {
		_, err := Parse([]byte("keys:\n  - {key: ok}\n  - " + c.key + "\n"))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err %v, want %q", c.key, err, c.want)
		}
	}
	cfg, err := Parse([]byte(`keys:
  - {key: k0}
  - {key: k1, status: active}
  - {key: k2, status: suspended}
  - {key: k3, status: banned}
  - {key: k4, status: expired}
  - {key: k5, status: revoked}
  - {key: k6, status: deactivated}
  - {key: k7, expires_at: "2027-01-31T23:59:59Z"}
  - key: k8
    expires_at: 2027-01-31T20:59:59-03:00
  - {key: k9, expires_at: "2027-01-31T23:59:59.5Z"}
`))
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.FindKey("k0").Status; got != "active" {
		t.Errorf("default status = %q", got)
	}
	if got := cfg.FindKey("k6").Status; got != "deactivated" {
		t.Errorf("status = %q", got)
	}
	// The text is kept as written (the OpenRouter key route echoes it).
	if got := cfg.FindKey("k8").ExpiresAt; got != "2027-01-31T20:59:59-03:00" {
		t.Errorf("expires_at = %q", got)
	}
	// A Config changed in code may leave the status empty (= active).
	cfg.Keys[0].Status = ""
	if err := cfg.Validate(); err != nil {
		t.Errorf("empty status: %v", err)
	}
}
