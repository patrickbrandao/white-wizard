package opencode_test

import (
	"strings"
	"testing"

	"github.com/patrickbrandao/white-wizard/internal/driver"
)

// TestRequireSessionAlwaysOn: x-opencode-session is required by default and
// require_session accepts only true (ADR 0059).
func TestRequireSessionAlwaysOn(t *testing.T) {
	d, err := driver.New("opencode", nil)
	if err != nil {
		t.Fatal(err)
	}
	c := d.Authenticate(driver.MapHeaders{"authorization": "Bearer k"})
	if len(c.Missing) != 1 || c.Missing[0] != "x-opencode-session" {
		t.Fatalf("Missing = %v, want [x-opencode-session]", c.Missing)
	}
	if _, err := driver.New("opencode", map[string]string{"require_session": "true"}); err != nil {
		t.Fatal(err)
	}
	if _, err := driver.New("opencode", map[string]string{"require_session": "false"}); err == nil || !strings.Contains(err.Error(), "require_session") {
		t.Fatalf("require_session=false: err = %v", err)
	}
}

// TestSessionCheckedWithoutCredential (audit of 2026-11-15, report 504):
// the session is the first check of the gateway (spec 006, "Ordem de
// validação"), so it is listed as missing with or without a credential.
func TestSessionCheckedWithoutCredential(t *testing.T) {
	d, err := driver.New("opencode", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name    string
		h       driver.MapHeaders
		scheme  string
		missing bool
	}{
		{"key and session", driver.MapHeaders{"authorization": "Bearer k", "x-opencode-session": "ses_1"}, "bearer", false},
		{"key without session", driver.MapHeaders{"authorization": "Bearer k"}, "bearer", true},
		{"session without key", driver.MapHeaders{"x-opencode-session": "ses_1"}, "none", false},
		{"neither", driver.MapHeaders{}, "none", true},
	} {
		cr := d.Authenticate(c.h)
		if cr.Scheme != c.scheme {
			t.Errorf("%s: Scheme = %q, want %q", c.name, cr.Scheme, c.scheme)
		}
		if got := len(cr.Missing) == 1 && cr.Missing[0] == "x-opencode-session"; got != c.missing || (!c.missing && len(cr.Missing) != 0) {
			t.Errorf("%s: Missing = %v, want session missing %v", c.name, cr.Missing, c.missing)
		}
	}
}
