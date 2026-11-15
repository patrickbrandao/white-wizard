package gemini

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/patrickbrandao/white-wizard/internal/config"
	"github.com/patrickbrandao/white-wizard/internal/driver"
	"github.com/patrickbrandao/white-wizard/internal/limits"
)

// Task 481 (ADR 0077, item 16): caps of cachedContents.

func errStatus(t *testing.T, b []byte) string {
	t.Helper()
	e, _ := decode(t, b)["error"].(map[string]any)
	s, _ := e["status"].(string)
	return s
}

// TestCacheAboveContextWindow: a cache with more tokens than the model's
// context window is a 400 INVALID_ARGUMENT and is not written.
func TestCacheAboveContextWindow(t *testing.T) {
	isolateAccount(t)
	shareStore(t, limits.NewMemory())
	d := &Driver{}
	minTok := 5
	ms := []driver.ModelInfo{{Cfg: &config.ModelConfig{ID: "m-win", ContextWindow: 20, PromptCache: &config.PromptCacheRule{MinTokens: &minTok}}}}
	body := func(words int) string {
		return `{"model": "m-win", "contents": [{"parts": [{"text": "` + strings.TrimSpace(strings.Repeat("w ", words)) + `"}]}]}`
	}
	w := resourceCall(d, "POST", "/v1beta/cachedContents", "", body(200), ms)
	if w.StatusCode() != 400 || errStatus(t, w.Body()) != "INVALID_ARGUMENT" || !strings.Contains(errMessage(t, w), "max_total_token_count=20") {
		t.Fatalf("above the window: %d %s", w.StatusCode(), w.Body())
	}
	if list := decode(t, resourceCall(d, "GET", "/v1beta/cachedContents", "", "", ms).Body()); len(list) != 0 {
		t.Fatalf("refused cache listed: %v", list)
	}
	if w := resourceCall(d, "POST", "/v1beta/cachedContents", "", body(8), ms); w.StatusCode() != 200 {
		t.Fatalf("within the window: %d %s", w.StatusCode(), w.Body())
	}
}

// TestCacheOwnerFull: at the cap a create is a 429 RESOURCE_EXHAUSTED that
// writes nothing; a PATCH still works, and a delete frees a slot.
func TestCacheOwnerFull(t *testing.T) {
	isolateAccount(t)
	mem := limits.NewMemory()
	shareStore(t, mem)
	d := &Driver{}
	ms := unitModels()
	owner := "p:" + unitAccount + "/cache"
	now := time.Now()
	for i := range limits.CachedContentMaxPerOwner {
		if err := mem.CachedContentPut(t.Context(), limits.CachedContent{Owner: owner, Name: fmt.Sprintf("cachedContents/f%04d", i), Model: "models/m-small", Create: now, Update: now, Expire: now.Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	create := `{"model": "m-small", "contents": [{"parts": [{"text": "a b c d e f g"}]}]}`
	w := resourceCall(d, "POST", "/v1beta/cachedContents", "", create, ms)
	if w.StatusCode() != 429 || errStatus(t, w.Body()) != "RESOURCE_EXHAUSTED" {
		t.Fatalf("create when full: %d %s", w.StatusCode(), w.Body())
	}
	if l, _ := mem.CachedContentList(t.Context(), owner, time.Now()); len(l) != limits.CachedContentMaxPerOwner {
		t.Fatalf("entries after the refusal: %d", len(l))
	}
	if w := resourceCall(d, "PATCH", "/v1beta/cachedContents/f0000", "", `{"ttl": "7200s"}`, ms); w.StatusCode() != 200 {
		t.Fatalf("patch when full: %d %s", w.StatusCode(), w.Body())
	}
	if w := resourceCall(d, "DELETE", "/v1beta/cachedContents/f0001", "", "", ms); w.StatusCode() != 200 {
		t.Fatalf("delete: %d %s", w.StatusCode(), w.Body())
	}
	if w := resourceCall(d, "POST", "/v1beta/cachedContents", "", create, ms); w.StatusCode() != 200 {
		t.Fatalf("create after a delete: %d %s", w.StatusCode(), w.Body())
	}
}

// TestCacheExtremeTTL: a ttl that is not finite or is above the range of a
// protobuf Duration is a 400 like a negative one; a huge valid one (and a
// far expireTime) saturates at the last instant the store keeps in ns,
// never at an architecture-dependent overflow.
func TestCacheExtremeTTL(t *testing.T) {
	from := time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC)
	for _, s := range []string{"Infs", "+Infs", "-Infs", "NaNs", "1e30s", "-1s", "315576000001s"} {
		if _, ok, e := expiry(map[string]any{"ttl": s}, from); ok || e == nil {
			t.Errorf("ttl %q accepted", s)
		}
	}
	for _, c := range []struct {
		body map[string]any
		want time.Time
	}{
		{map[string]any{"ttl": "300s"}, from.Add(300 * time.Second)},
		{map[string]any{"ttl": "1.5s"}, from.Add(1500 * time.Millisecond)},
		{map[string]any{"ttl": "315576000000s"}, maxExpire},
		{map[string]any{"ttl": "9223372036s"}, maxExpire},
		{map[string]any{"expireTime": "9999-12-31T23:59:59Z"}, maxExpire},
		{map[string]any{"expireTime": "2099-01-01T00:00:00Z"}, time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC)},
	} {
		got, ok, e := expiry(c.body, from)
		if !ok || e != nil || !got.Equal(c.want) {
			t.Errorf("%v: %v %v %v, want %v", c.body, got, ok, e, c.want)
		}
	}
	if maxExpire.UnixNano() != math.MaxInt64 {
		t.Fatalf("maxExpire = %v", maxExpire)
	}
}
