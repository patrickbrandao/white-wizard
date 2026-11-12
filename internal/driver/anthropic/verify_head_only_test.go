package anthropic

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/patrickbrandao/white-wizard/internal/claudecode"
	"github.com/patrickbrandao/white-wizard/internal/driver"
)

// TestVerifyClientHeadOnly: VerifyClientHead is the verification of a
// request whose body is above the size limit (ADR 0077, item 4). The head
// of every inference capture passes whatever the body is, given its
// length; a forged head gets the refusal VerifyClient gives; without a
// raw head the refusal is the line's.
func TestVerifyClientHeadOnly(t *testing.T) {
	d := &Driver{verify: true}
	files, err := filepath.Glob(filepath.Join("..", "..", "..", "testdata", "real", "claude-code", "2.1.308", "*.raw"))
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.HasPrefix(raw, []byte("POST ")) {
			continue // HEAD /api/hello is no inference route
		}
		seen++
		kind := driver.KindMessages
		if bytes.HasPrefix(raw, []byte("POST /v1/messages/count_tokens")) {
			kind = driver.KindCountTokens
		}
		head, body := rawFixture(t, raw)
		if e := d.VerifyClientHead(kind, head, len(body)); e != nil {
			t.Errorf("%s: %v", filepath.Base(f), e)
		}
		// A body that VerifyClient refuses is not looked at.
		junk := bytes.Repeat([]byte("{"), len(body))
		if reason, _, _ := driver.ForgedReason(d.VerifyClient(kind, head, junk)); reason != claudecode.ReasonBodyEncoding {
			t.Errorf("%s with a body that is not JSON: VerifyClient = %q", filepath.Base(f), reason)
		}
		// The length is checked against Content-Length.
		if reason, _, _ := driver.ForgedReason(d.VerifyClientHead(kind, head, len(body)+1)); reason != claudecode.ReasonHeaderValue {
			t.Errorf("%s with another length: %q", filepath.Base(f), reason)
		}
		head.Line = strings.Replace(head.Line, "?beta=true", "", 1)
		e, want := d.VerifyClientHead(kind, head, len(body)), d.VerifyClient(kind, head, body)
		if reason, _, ok := driver.ForgedReason(e); !ok || reason != claudecode.ReasonQuery || e.Message != want.Message {
			t.Errorf("%s without ?beta=true: %+v, VerifyClient %+v", filepath.Base(f), e, want)
		}
	}
	if seen != 8 {
		t.Fatalf("%d inference fixtures, want 8", seen)
	}
	if reason, detail, _ := driver.ForgedReason(d.VerifyClientHead(driver.KindMessages, driver.RawHead{}, 0)); reason != claudecode.ReasonQuery || detail != "no request line received" {
		t.Errorf("without a raw head: %q (%s)", reason, detail)
	}
}

// TestForgedMessageBounded: the 403 quotes what diverged, and what
// diverged quotes the request; the detail, and so the message, has a
// size limit whatever the size of the request (spec 020).
func TestForgedMessageBounded(t *testing.T) {
	d := &Driver{verify: true}
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "real", "claude-code", "2.1.308", "004-sdk-cli-apikey-turn.raw"))
	if err != nil {
		t.Fatal(err)
	}
	head, body := rawFixture(t, raw)
	// 100 000 top-level keys: body_key_order lists them.
	var keys bytes.Buffer
	keys.WriteByte('{')
	for i := range 100_000 {
		if i > 0 {
			keys.WriteByte(',')
		}
		keys.WriteString(`"k` + strconv.Itoa(i) + `":0`)
	}
	keys.WriteByte('}')
	head.Block = strings.Replace(head.Block, "Content-Length: "+strconv.Itoa(len(body)), "Content-Length: "+strconv.Itoa(keys.Len()), 1)
	e := d.VerifyClient(driver.KindMessages, head, keys.Bytes())
	reason, detail, ok := driver.ForgedReason(e)
	const fixed = "Client verification failed: this request does not match Claude Code 2.1.308; the client is forging Claude Code requests (body_key_order: "
	if !ok || reason != claudecode.ReasonBodyKeyOrder || len(detail) > claudecode.MaxDetail || !strings.HasPrefix(detail, "top-level keys [k0 k1 ") {
		t.Fatalf("%q, detail of %d bytes", reason, len(detail))
	}
	if e.Message != fixed+detail+")." || len(e.Message) > len(fixed)+claudecode.MaxDetail+2 {
		t.Errorf("message of %d bytes: %.200s", len(e.Message), e.Message)
	}
}
