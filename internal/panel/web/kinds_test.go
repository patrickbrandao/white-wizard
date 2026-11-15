package web

import "testing"

// TestDeploymentKindInForms: the blocks and limits forms offer the
// deployment kind (contract EntityKind, ADR 0065).
func TestDeploymentKindInForms(t *testing.T) {
	e := newEnv(t)
	op := e.login("op", opPass)
	for _, p := range []string{"/blocks", "/limits"} {
		has(t, p, e.do("GET", p, nil, op).body, `<option value="deployment">deployment</option>`)
	}
}
