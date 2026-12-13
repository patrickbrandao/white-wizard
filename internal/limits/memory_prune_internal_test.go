package limits

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/patrickbrandao/white-wizard/internal/config"
)

// fakeWall is a controllable wall clock for the Memory prune.
type fakeWall struct{ t time.Time }

func (f *fakeWall) now() time.Time          { return f.t }
func (f *fakeWall) advance(d time.Duration) { f.t = f.t.Add(d) }
func newPruneMemory(capN int) (*Memory, *fakeWall) {
	w := &fakeWall{t: time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)}
	m := NewMemory()
	m.entMax = capN
	m.wall = w.now
	return m, w
}

func entsLen(m *Memory) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.ents)
}

func hasEnt(m *Memory, e Entity) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.ents[e]
	return ok
}

func checkIP(t *testing.T, m *Memory, id string, l config.Limits) {
	t.Helper()
	dec, err := m.Check(context.Background(), CheckRequest{Subjects: []Subject{{Entity: Entity{Kind: KindIP, ID: id}, Limits: l}}})
	if err != nil || !dec.Allowed {
		t.Fatalf("check %s: %+v %v", id, dec, err)
	}
}

// TestMemoryPruneCapUnmarked: with more unmarked entities than the cap the
// store never holds more than the cap, and the newest ones survive.
func TestMemoryPruneCapUnmarked(t *testing.T) {
	const capN = 10
	m, w := newPruneMemory(capN)
	for i := range 3*capN + 1 {
		w.advance(time.Second)
		checkIP(t, m, "10.0.0."+strconv.Itoa(i), config.Limits{})
		if n := entsLen(m); n > capN {
			t.Fatalf("after %d entities the store holds %d records, cap %d", i+1, n, capN)
		}
	}
	last := Entity{Kind: KindIP, ID: "10.0.0." + strconv.Itoa(3*capN)}
	if !hasEnt(m, last) {
		t.Fatal("the newest entity was evicted")
	}
	if hasEnt(m, Entity{Kind: KindIP, ID: "10.0.0.0"}) {
		t.Fatal("the oldest entity survived the cap")
	}
	// List and ListKind see only the kept records.
	all, _ := m.List(context.Background(), "", 0)
	ips, complete, _ := m.ListKind(context.Background(), KindIP, 0)
	if len(all) != entsLen(m) || len(ips) != len(all) || !complete {
		t.Fatalf("List %d, ListKind %d (complete %v), records %d", len(all), len(ips), complete, entsLen(m))
	}
}

// TestMemoryPruneIdle: an unmarked entity goes away after 30 days without
// use; one used within the 30 days stays.
func TestMemoryPruneIdle(t *testing.T) {
	m, w := newPruneMemory(0) // default cap
	checkIP(t, m, "old", config.Limits{})
	w.advance(20 * 24 * time.Hour)
	checkIP(t, m, "recent", config.Limits{})
	w.advance(10*24*time.Hour + 2*time.Hour)
	checkIP(t, m, "trigger", config.Limits{})
	if hasEnt(m, Entity{Kind: KindIP, ID: "old"}) {
		t.Fatal("an entity idle for 30 days was kept")
	}
	if !hasEnt(m, Entity{Kind: KindIP, ID: "recent"}) || !hasEnt(m, Entity{Kind: KindIP, ID: "trigger"}) {
		t.Fatal("an entity used within 30 days was dropped")
	}
	if st, _ := m.Get(context.Background(), Entity{Kind: KindIP, ID: "old"}); st.Status != StatusActive || st.Requests != 0 {
		t.Fatalf("pruned entity reads %+v", st)
	}
}

// TestMemoryPruneKeepsMarked: ban, block, credits, tier, a dollar limit with
// spend in the period, live strikes/escalation and a request in flight
// survive both the idle prune and the cap.
func TestMemoryPruneKeepsMarked(t *testing.T) {
	ctx := context.Background()
	m, w := newPruneMemory(4)
	ent := func(id string) Entity { return Entity{Kind: KindUser, ID: id} }
	_ = m.Ban(ctx, ent("banned"), "r", "t")
	_ = m.Block(ctx, ent("blocked"), "r", 0, "t")
	_ = m.Block(ctx, ent("blocked-90d"), "r", 90*24*time.Hour, "t")
	_ = m.SetCredits(ctx, ent("credits"), 5)
	if err := m.SetTier(ctx, Entity{Kind: KindAccount, ID: "tiered"}, "pro"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Strike(ctx, ent("striked"), "s", 60*24*time.Hour); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Escalate(ctx, ent("escalated"), true, 60*24*time.Hour); err != nil {
		t.Fatal(err)
	}
	inflight := Subject{Entity: ent("inflight"), Limits: config.Limits{Concurrency: 5}}
	if dec, _ := m.Check(ctx, CheckRequest{Subjects: []Subject{inflight}}); !dec.Allowed {
		t.Fatal("inflight check denied")
	}
	// A spend limit with spend in the month: the limit must keep counting.
	spender := Subject{Entity: ent("spender"), Limits: config.Limits{SpendMonthlyUSD: 100}}
	if dec, _ := m.Check(ctx, CheckRequest{Subjects: []Subject{spender}, Now: w.t}); !dec.Allowed {
		t.Fatal("spender check denied")
	}
	_ = m.Finish(ctx, FinishRequest{Subjects: []Subject{spender}, CostMicroUSD: 1_000_000, Now: w.t})
	marked := []Entity{ent("banned"), ent("blocked"), ent("blocked-90d"), ent("credits"), {Kind: KindAccount, ID: "tiered"}, ent("striked"), ent("escalated"), ent("inflight"), ent("spender")}
	// 25 days idle, then far more unmarked entities than the cap.
	w.advance(25 * 24 * time.Hour)
	for i := range 20 {
		w.advance(time.Minute)
		checkIP(t, m, "flood-"+strconv.Itoa(i), config.Limits{})
	}
	// And the 30 days of the idle prune (the spend month already ended).
	w.advance(10 * 24 * time.Hour)
	checkIP(t, m, "trigger", config.Limits{})
	for _, e := range marked {
		if e.ID == "spender" {
			continue // its month ended: checked below
		}
		if !hasEnt(m, e) {
			t.Fatalf("marked entity %v was dropped", e)
		}
	}
	if st, _ := m.Get(ctx, ent("banned")); st.Status != StatusBanned {
		t.Fatalf("ban lost: %+v", st)
	}
	if st, _ := m.Get(ctx, ent("credits")); st.Credits == nil || *st.Credits != 5 {
		t.Fatalf("credits lost: %+v", st)
	}
	if n := entsLen(m) - len(marked); n > 4 {
		t.Fatalf("%d unmarked records above a cap of 4", n)
	}
}

// TestMemoryPruneSpendWithinMonth: spend against a monthly limit keeps the
// entity under the cap until the month ends.
func TestMemoryPruneSpendWithinMonth(t *testing.T) {
	ctx := context.Background()
	m, w := newPruneMemory(2)
	// Get reads the spend of the month of the real clock, so the fake wall
	// starts in that month (a fixed date fails once its month is over).
	real := time.Now().UTC()
	w.t = time.Date(real.Year(), real.Month(), 1, 0, 0, 0, 0, time.UTC)
	spender := Subject{Entity: Entity{Kind: KindUser, ID: "spender"}, Limits: config.Limits{SpendMonthlyUSD: 100}}
	if dec, _ := m.Check(ctx, CheckRequest{Subjects: []Subject{spender}, Now: w.t}); !dec.Allowed {
		t.Fatal("denied")
	}
	_ = m.Finish(ctx, FinishRequest{Subjects: []Subject{spender}, CostMicroUSD: 1_000_000, Now: w.t})
	for i := range 10 {
		w.advance(time.Minute)
		checkIP(t, m, "f"+strconv.Itoa(i), config.Limits{})
	}
	if !hasEnt(m, spender.Entity) {
		t.Fatal("entity with spend against a limit in the month was evicted")
	}
	if st, _ := m.Get(ctx, spender.Entity); st.SpendUSD != 1 {
		t.Fatalf("spend = %v", st.SpendUSD)
	}
	// Spend without a dollar limit is no mark: the cap evicts it.
	plain := Subject{Entity: Entity{Kind: KindUser, ID: "plain"}}
	_, _ = m.Check(ctx, CheckRequest{Subjects: []Subject{plain}, Now: w.t})
	_ = m.Finish(ctx, FinishRequest{Subjects: []Subject{plain}, CostMicroUSD: 1_000_000, Now: w.t})
	for i := range 10 {
		w.advance(time.Minute)
		checkIP(t, m, "g"+strconv.Itoa(i), config.Limits{})
	}
	if hasEnt(m, plain.Entity) {
		t.Fatal("spend without a dollar limit kept the entity")
	}
}

// TestMemoryPruneAfterResets: ResetCounters keeps the last use and the
// strike expiry, so a reset entity is not pruned early; ResetEntity with
// strikes drops the strike mark.
func TestMemoryPruneAfterResets(t *testing.T) {
	ctx := context.Background()
	m, w := newPruneMemory(0)
	e := Entity{Kind: KindUser, ID: "u"}
	if _, err := m.Strike(ctx, e, "s", 60*24*time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := m.ResetCounters(ctx); err != nil {
		t.Fatal(err)
	}
	w.advance(31 * 24 * time.Hour)
	checkIP(t, m, "trigger", config.Limits{})
	if !hasEnt(m, e) {
		t.Fatal("live strikes lost after ResetCounters")
	}
	if err := m.ResetEntity(ctx, e, false, true); err != nil {
		t.Fatal(err)
	}
	w.advance(2 * time.Hour)
	checkIP(t, m, "trigger2", config.Limits{})
	// Like reset_entity, ResetEntity does not renew the entity: without the
	// strikes it is idle for more than 30 days and goes away.
	if hasEnt(m, e) {
		t.Fatal("entity without strikes kept after 30 idle days")
	}
}

func TestCapEntityID(t *testing.T) {
	short := strings.Repeat("a", MaxEntityID)
	if CapEntityID(short) != short {
		t.Fatal("an id of 200 bytes changed")
	}
	long := strings.Repeat("s", 5000)
	got := CapEntityID(long)
	if len(got) > MaxEntityID || got != CapEntityID(long) {
		t.Fatalf("capped id %q (%d bytes)", got, len(got))
	}
	h := escapeID(long) // "~" + 32 hex of sha256, the escapeID form
	if !strings.HasSuffix(got, h) || !strings.HasPrefix(got, "sss") {
		t.Fatalf("capped id %q does not end in the escapeID hash %q", got, h)
	}
	if CapEntityID(long+"x") == got {
		t.Fatal("different ids collide")
	}
	// The cut never splits a UTF-8 sequence.
	multi := strings.Repeat("é", 300)
	if c := CapEntityID(multi); !strings.HasPrefix(c, "é") || strings.ContainsRune(c[:len(c)-33], '�') || !utf8.ValidString(c) {
		t.Fatalf("capped multibyte id %q", c)
	}
}
