package anthropic

import (
	"testing"

	"github.com/patrickbrandao/white-wizard/internal/core"
	"github.com/patrickbrandao/white-wizard/internal/driver"
)

// TestCountTokensThinkingEnabled: count_tokens accepts thinking enabled
// with any budget from 1024 up (the route has no max_tokens to compare it
// with; the driver's placeholder does not count), and adaptive as before.
// The floor of 1024 stays, max_tokens from the client stays refused on
// the route, and /v1/messages still wants max_tokens above the budget.
func TestCountTokensThinkingEnabled(t *testing.T) {
	d := &Driver{}
	const msgs = `"messages":[{"role":"user","content":"hi"}]`
	for _, thinking := range []string{
		`{"type":"enabled","budget_tokens":1024}`,
		`{"type":"enabled","budget_tokens":16000}`,
		`{"type":"adaptive"}`,
	} {
		body := []byte(`{"model":"m","thinking":` + thinking + `,` + msgs + `}`)
		if e := d.ValidateRequest(driver.KindCountTokens, body, anthHeaders, nil); e != nil {
			t.Errorf("ValidateRequest with thinking %s: %+v", thinking, e)
		}
		req, e := d.ParseRequest(driver.KindCountTokens, body, anthHeaders)
		if e != nil || req.Endpoint != core.EndpointCountTokens || req.Model != "m" {
			t.Errorf("ParseRequest with thinking %s: %+v %+v", thinking, req, e)
		}
	}
	low := []byte(`{"model":"m","thinking":{"type":"enabled","budget_tokens":1023},` + msgs + `}`)
	if _, e := d.ParseRequest(driver.KindCountTokens, low, anthHeaders); e == nil || e.Message != "thinking.budget_tokens: Input should be greater than or equal to 1024" {
		t.Errorf("count_tokens below the floor: %+v", e)
	}
	withMax := []byte(`{"model":"m","max_tokens":2048,"thinking":{"type":"enabled","budget_tokens":1024},` + msgs + `}`)
	if e := d.ValidateRequest(driver.KindCountTokens, withMax, anthHeaders, nil); e == nil || e.Message != "max_tokens: Extra inputs are not permitted" {
		t.Errorf("count_tokens with max_tokens: %+v", e)
	}
	for _, maxTokens := range []string{"1", "1024"} {
		body := []byte(`{"model":"m","max_tokens":` + maxTokens + `,"thinking":{"type":"enabled","budget_tokens":1024},` + msgs + `}`)
		if _, e := d.ParseRequest(driver.KindMessages, body, anthHeaders); e == nil || e.Message != "max_tokens must be greater than thinking.budget_tokens" {
			t.Errorf("messages with max_tokens %s and budget 1024: %+v", maxTokens, e)
		}
	}
	if _, e := d.ParseRequest(driver.KindMessages, withMax, anthHeaders); e != nil {
		t.Errorf("messages with max_tokens above the budget: %+v", e)
	}
}
