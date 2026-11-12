package claudecode

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// TestVerifyHead: the head of every inference capture passes without its
// body being read; the length of the body is still checked against
// Content-Length, and a refusal of the head is the one Verify gives.
func TestVerifyHead(t *testing.T) {
	seen := 0
	for _, f := range fixtures(t) {
		if f.head.Method != "POST" {
			continue // HEAD /api/hello is not an inference route
		}
		seen++
		if reason, detail, ok := VerifyHead(f.head, len(f.body)); !ok {
			t.Errorf("%s: VerifyHead refused: %s: %s", f.name, reason, detail)
		}
		// The body is not looked at: only its length.
		if reason, detail, ok := VerifyHead(f.head, len(f.body)+1); ok || reason != ReasonHeaderValue ||
			detail != `Content-Length: expected "`+strconv.Itoa(len(f.body)+1)+`", got "`+strconv.Itoa(len(f.body))+`"` {
			t.Errorf("%s with another length: VerifyHead = %q (%s)", f.name, reason, detail)
		}
		r := fromFixture(f)
		r.head.Target = strings.Replace(r.head.Target, "?beta=true", "", 1)
		reason, detail, ok := VerifyHead(r.head, len(r.body))
		wantReason, wantDetail, _ := Verify(r.head, r.body)
		if ok || reason != ReasonQuery || reason != wantReason || detail != wantDetail {
			t.Errorf("%s without ?beta=true: VerifyHead = %q (%s), Verify = %q (%s)", f.name, reason, detail, wantReason, wantDetail)
		}
	}
	if seen != 8 {
		t.Fatalf("%d inference fixtures, want 8", seen)
	}
}

// TestVerifyDetailBounded: what diverged quotes the request, and the
// request can be as large as the server accepts; the detail is cut to
// MaxDetail bytes, never inside a UTF-8 sequence, and a detail within the
// limit comes whole.
func TestVerifyDetailBounded(t *testing.T) {
	fx := loadFixture(t, "002-sdk-cli-oauth-turn.raw")
	check := func(name string, r req, reason, prefix string) {
		t.Helper()
		got, detail, ok := Verify(r.head, r.body)
		if ok || got != reason || !strings.HasPrefix(detail, prefix) {
			t.Errorf("%s: Verify = %q (%.80s), want %s: %s…", name, got, detail, reason, prefix)
		}
		if len(detail) > MaxDetail || len(detail) < MaxDetail-utf8.UTFMax || !utf8.ValidString(detail) {
			t.Errorf("%s: detail of %d bytes (valid UTF-8: %v), want it cut to %d", name, len(detail), utf8.ValidString(detail), MaxDetail)
		}
	}
	// Thousands of top-level keys: the detail lists them.
	check("keys", fromFixture(fx).withBody(keysObject(20_000)), ReasonBodyKeyOrder, "top-level keys [k0 k1 k2 ")
	// A repeated key of 1 MiB, of 2-byte characters.
	long := strings.Repeat("é", 512*1024)
	check("duplicate key", fromFixture(fx).withBody([]byte(`{"`+long+`":1,"`+long+`":2}`)), ReasonBodyEncoding, `duplicate key "ééé`)
	// A header value: the request line of a long target.
	r := fromFixture(fx)
	r.head.Target = "/v1/messages?" + strings.Repeat("ã", 4000)
	check("target", r, ReasonQuery, `expected "POST <path>?beta=true HTTP/1.1", got "POST /v1/messages?ããã`)
	// A system[1] of 1 MiB.
	check("identity", fromFixture(fx).edit(t, editSystem(func(b []Value) []Value {
		b[1] = TextBlock(strings.Repeat("x", 1<<20), CacheControl(CredentialOAuth))
		return b
	})), ReasonIdentity, `system[1] is {"type":"text","text":"xxx`)

	if capDetail(strings.Repeat("a", MaxDetail)) != strings.Repeat("a", MaxDetail) {
		t.Error("a detail of MaxDetail bytes was cut")
	}
	// The cut falls inside the last "é": the whole character goes.
	if got := capDetail("a" + strings.Repeat("é", MaxDetail)); got != "a"+strings.Repeat("é", (MaxDetail-1)/2) {
		t.Errorf("cut inside a character: %d bytes", len(got))
	}
}

// TestFingerprintsOfManyTexts: the candidates are as many as the first
// user message has text blocks. Their distinct fingerprints keep the
// order of first appearance, and listing them costs the same whether
// they repeat or not: with the search in the list, texts of distinct
// fingerprints cost over ten times those of a single one.
func TestFingerprintsOfManyTexts(t *testing.T) {
	const n = 20_000
	distinct, same := make([]string, n), make([]string, n)
	for i := range distinct {
		b := []byte("abcdefghijklmnopqrstuvwxyz")
		b[4], b[7], b[20] = byte('0'+i%64), byte('0'+(i/64)%64), byte('0'+(i/4096)%64)
		distinct[i], same[i] = string(b), "abcdefghijklmnopqrstuvwxyz"
	}
	var want []string
	listed := map[string]bool{}
	for _, text := range distinct {
		if fp := Fingerprint(text, "2.1.308"); !listed[fp] {
			listed[fp] = true
			want = append(want, fp)
		}
	}
	if got := fingerprints(distinct, "2.1.308"); !slices.Equal(got, want) || len(got) < 4000 {
		t.Fatalf("%d fingerprints, want %d, in the order of first appearance", len(got), len(want))
	}
	if got := fingerprints(same, "2.1.308"); len(got) != 1 {
		t.Fatalf("%d fingerprints of one text", len(got))
	}
	best := func(texts []string) time.Duration {
		d := time.Duration(-1)
		for range 3 {
			start := time.Now()
			fingerprints(texts, "2.1.308")
			if took := time.Since(start); d < 0 || took < d {
				d = took
			}
		}
		return d
	}
	if base, took := best(same), best(distinct); took > 4*base {
		t.Errorf("%d texts of distinct fingerprints took %v, of one fingerprint %v: more than 4 times", n, took, base)
	}
}
