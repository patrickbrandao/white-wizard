package admin

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/patrickbrandao/white-wizard/internal/limits"
)

// storeOnly hides every optional interface (limits.KindLister included).
type storeOnly struct{ limits.Store }

// fillStats creates keys first and then more than maxStatsKeys newer ips.
func fillStats(t *testing.T, st limits.Store, keys []string) {
	t.Helper()
	ctx := context.Background()
	for _, id := range keys {
		if err := st.Block(ctx, limits.Entity{Kind: limits.KindKey, ID: id}, "x", 0, "t"); err != nil {
			t.Fatal(err)
		}
	}
	for i := range maxStatsKeys + 1 {
		if err := st.Block(ctx, limits.Entity{Kind: limits.KindIP, ID: fmt.Sprintf("10.%d.%d.%d", i>>16, (i>>8)&255, i&255)}, "x", 0, "t"); err != nil {
			t.Fatal(err)
		}
	}
}

func getStats(t *testing.T, s *Server) (Stats, string) {
	t.Helper()
	r := do(t, s, "GET", "/admin/stats", "", "")
	want(t, r, 200)
	var st Stats
	r.json(t, &st)
	return st, string(r.body)
}

// TestStatsByKeyPastOtherKinds (report 483): more than 10 000 entities of
// other kinds, newer than the keys, no longer push the keys out of by_key.
func TestStatsByKeyPastOtherKinds(t *testing.T) {
	s := newServer(t, fastCfg)
	fillStats(t, s.eng.Store, []string{"k-b", "k-a", "k-c"})
	st, body := getStats(t, s)
	if len(st.ByKey) != 3 || st.ByKey[0].Key != "k-a" || st.ByKey[2].Key != "k-c" || st.ByKeyTruncated {
		t.Fatalf("by_key %+v truncated=%v", st.ByKey, st.ByKeyTruncated)
	}
	if strings.Contains(body, "by_key_truncated") {
		t.Fatalf("by_key_truncated must be omitted when complete: %s", body[:min(len(body), 200)])
	}
}

// TestStatsByKeyTruncatedWithoutKindLister: a store that only lists every
// kind sets by_key_truncated once its 10 000 newest entities fill the batch.
func TestStatsByKeyTruncatedWithoutKindLister(t *testing.T) {
	s := newServer(t, fastCfg)
	mem := s.eng.Store
	s.eng.Store = storeOnly{mem}
	if err := mem.Block(context.Background(), limits.Entity{Kind: limits.KindKey, ID: "k-1"}, "x", 0, "t"); err != nil {
		t.Fatal(err)
	}
	if st, _ := getStats(t, s); len(st.ByKey) != 1 || st.ByKeyTruncated {
		t.Fatalf("small store: by_key %+v truncated=%v", st.ByKey, st.ByKeyTruncated)
	}
	fillStats(t, mem, nil)
	if st, _ := getStats(t, s); len(st.ByKey) != 0 || !st.ByKeyTruncated {
		t.Fatalf("full batch: by_key %+v truncated=%v", st.ByKey, st.ByKeyTruncated)
	}
}

// TestStatsByKeyListError: a failing store read still answers 200, but with
// by_key_truncated and a warning in the log.
func TestStatsByKeyListError(t *testing.T) {
	var buf bytes.Buffer
	s := newServer(t, fastCfg, func(o *Options) { o.Logger = slog.New(slog.NewTextHandler(&buf, nil)) })
	s.eng.Store = failStore{Store: s.eng.Store}
	st, _ := getStats(t, s)
	if len(st.ByKey) != 0 || !st.ByKeyTruncated {
		t.Fatalf("by_key %+v truncated=%v", st.ByKey, st.ByKeyTruncated)
	}
	if log := buf.String(); !strings.Contains(log, "level=WARN") || !strings.Contains(log, "boom") {
		t.Fatalf("warning not logged: %q", log)
	}
}

// TestStatsByKeyKindListerError: the error of ListKind is handled the same.
func TestStatsByKeyKindListerError(t *testing.T) {
	s := newServer(t, fastCfg)
	s.eng.Store = failKinds{Store: s.eng.Store}
	if st, _ := getStats(t, s); len(st.ByKey) != 0 || !st.ByKeyTruncated {
		t.Fatalf("by_key %+v truncated=%v", st.ByKey, st.ByKeyTruncated)
	}
}

type failKinds struct{ limits.Store }

func (failKinds) ListKind(context.Context, limits.EntityKind, int) ([]limits.EntityState, bool, error) {
	return nil, true, fmt.Errorf("kind boom")
}
