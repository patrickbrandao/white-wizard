package server

import (
	"strconv"
	"strings"
	"testing"
)

// TestClaudeCodeStrictBodySizeOverTCP: on the strict mount a body above
// server.max_request_body_mb (4 MiB) is not decoded by the verification
// (ADR 0077, item 4): with the head of a capture it gets the driver's 413
// on both inference routes, with a forged head the 403 of the head. A
// body within the limit is decoded whatever it holds, and the 403 that
// quotes it has a bounded size.
func TestClaudeCodeStrictBodySizeOverTCP(t *testing.T) {
	fx := strictFixtures(t)
	f004, f014 := parseCC(t, fx["004-sdk-cli-apikey-turn.raw"]), parseCC(t, fx["014-sdk-cli-apikey-count-tokens.raw"])
	ccKey := strings.TrimPrefix(f004.lines[f004.index("x-api-key")], "x-api-key: ")
	eng, addr := strictServer(t, ccKey)

	junk := strings.Repeat("{", 4*1024*1024+1) // not JSON: decoded, it is body_encoding
	for name, f := range map[string]ccRequest{"messages": f004, "count_tokens": f014} {
		big := f.clone()
		big.body = junk
		a := strictDo(t, addr, big.String())
		if a.status != 413 || !strings.HasPrefix(a.body, `{"type":"error","error":{"type":"request_too_large","message":"Request entity too large"}`) ||
			a.header["x-wwz-client-verification"] != "" {
			t.Errorf("%s above the limit: %d %v %.200s", name, a.status, a.header, a.body)
		}
		checkForged(t, strictDo(t, addr, big.line("?beta=true", "").String()), "query")
		atLimit := f.clone()
		atLimit.body = junk[:len(junk)-1]
		checkForged(t, strictDo(t, addr, atLimit.String()), "body_encoding")
	}
	if n := eng.M.ClientVerificationFailures.Total(); n != 4 {
		t.Errorf("wwz_client_verification_failures_total = %d, want the 4 refusals", n)
	}

	// 200 000 top-level keys within the limit: read, and refused for the
	// keys, which the message lists only up to its limit.
	var keys strings.Builder
	keys.WriteByte('{')
	for i := range 200_000 {
		if i > 0 {
			keys.WriteByte(',')
		}
		keys.WriteString(`"k` + strconv.Itoa(i) + `":0`)
	}
	keys.WriteByte('}')
	many := f004.clone()
	many.body = keys.String()
	a := strictDo(t, addr, many.String())
	checkForged(t, a, "body_key_order")
	if len(a.body) > 2048 || !strings.Contains(a.body, "top-level keys [k0 k1 ") {
		t.Errorf("403 of %d bytes: %.200s", len(a.body), a.body)
	}
}
