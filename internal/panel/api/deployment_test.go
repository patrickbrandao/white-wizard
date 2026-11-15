package api

import (
	"strings"
	"testing"

	"github.com/patrickbrandao/white-wizard/internal/limits"
)

// TestDeploymentKind: the panel accepts the deployment kind of the contract
// (EntityKind) and of the wwz admin (ADR 0065), in the path, in the
// entities filter and in the events filter.
func TestDeploymentKind(t *testing.T) {
	if e, err := ParseEntity("deployment", "acme/gpt-4o"); err != nil || e.Kind != limits.KindDeployment || e.ID != "acme/gpt-4o" {
		t.Fatalf("ParseEntity(deployment) = %+v, %v", e, err)
	}
	e := newEnv(t)
	var res ActionResult
	r := e.do("POST", "/api/v1/entities/deployment/dep-1/block", `{"reason":"teste"}`, operator)
	r.decode(t, &res)
	if r.code != 200 || res.Entity == nil || res.Entity.Entity.Kind != limits.KindDeployment || res.Entity.Status != limits.StatusSuspended {
		t.Fatalf("block de deployment: %d %s", r.code, r.body)
	}
	if r := e.do("GET", "/api/v1/entities/deployment/dep-1", "", operator); r.code != 200 {
		t.Fatalf("GET deployment: %d %s", r.code, r.body)
	}
	if r := e.do("GET", "/api/v1/entities?kind=deployment", "", operator); r.code != 200 || !strings.Contains(string(r.body), `"dep-1"`) {
		t.Fatalf("lista por kind=deployment: %d %s", r.code, r.body)
	}
	if r := e.do("GET", "/api/v1/events?entity_kind=deployment", "", operator); r.code != 200 {
		t.Fatalf("eventos por entity_kind=deployment: %d %s", r.code, r.body)
	}
}
