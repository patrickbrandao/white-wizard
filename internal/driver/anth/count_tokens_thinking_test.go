package anth

import "testing"

// TestParseMessagesNoMaxTokensThinking: a body that came without
// max_tokens (count_tokens, OpenRouter's Messages) has nothing to compare
// the budget of an enabled thinking with: the placeholder the driver
// fills the field with does not count. ParseMessages still compares it,
// and the floor of 1024 holds on both.
func TestParseMessagesNoMaxTokensThinking(t *testing.T) {
	body := func(thinking string) []byte {
		return []byte(`{"model":"m","max_tokens":1,"thinking":` + thinking + `,"messages":[{"role":"user","content":"hi"}]}`)
	}
	h := &Hooks{}
	for _, budget := range []string{"1024", "16000", "1000000"} {
		b := body(`{"type":"enabled","budget_tokens":` + budget + `}`)
		req, e := ParseMessagesNoMaxTokens(h, b, nil, "anthropic")
		if e != nil || !req.Reasoning.Requested || req.MaxTokens != 1 || req.Model != "m" || len(req.Messages) != 1 {
			t.Errorf("ParseMessagesNoMaxTokens with budget %s: %+v %+v", budget, req, e)
		}
		if _, e := ParseMessages(h, b, nil, "anthropic"); e == nil || e.Message != "max_tokens must be greater than thinking.budget_tokens" {
			t.Errorf("ParseMessages with budget %s and max_tokens 1: %+v", budget, e)
		}
	}
	const floor = "thinking.budget_tokens: Input should be greater than or equal to 1024"
	low := body(`{"type":"enabled","budget_tokens":1023}`)
	if _, e := ParseMessagesNoMaxTokens(h, low, nil, "anthropic"); e == nil || e.Message != floor {
		t.Errorf("ParseMessagesNoMaxTokens below the floor: %+v", e)
	}
	if _, e := ParseMessages(h, low, nil, "anthropic"); e == nil || e.Message != floor {
		t.Errorf("ParseMessages below the floor: %+v", e)
	}
	// Every other refusal of the parser is the same on the route.
	if _, e := ParseMessagesNoMaxTokens(h, []byte(`{"model":"m","max_tokens":1,"messages":[]}`), nil, "anthropic"); e == nil || e.Message != "messages: at least one message is required" {
		t.Errorf("ParseMessagesNoMaxTokens without messages: %+v", e)
	}
}
