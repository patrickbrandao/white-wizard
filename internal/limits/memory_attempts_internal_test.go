package limits

import (
	"context"
	"strconv"
	"testing"
	"time"
)

// fillAttempts adds n attempt pairs that expire at exp, straight into the map.
func fillAttempts(m *Memory, prefix string, n int, exp time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range n {
		m.attempts[prefix+strconv.Itoa(i)+"\x00s"] = attempt{n: 1, exp: exp}
	}
}

func attemptsLen(m *Memory) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.attempts)
}

// TestMemoryAttemptsSweepAmortized: with 200 000 live pairs a sweep runs
// once and the next calls do not walk the map again until it doubles; the
// expired pairs are still removed by that later sweep.
func TestMemoryAttemptsSweepAmortized(t *testing.T) {
	m := NewMemory()
	ctx := context.Background()
	live := time.Now().Add(time.Hour)
	past := time.Now().Add(-time.Second)
	fillAttempts(m, "live", 200000, live)
	fillAttempts(m, "old", 1000, past)
	if n, _ := m.Attempts(ctx, "c", "s", time.Hour); n != 1 {
		t.Fatalf("first attempt = %d", n)
	}
	if got := attemptsLen(m); got != 200001 {
		t.Fatalf("after the first sweep: %d pairs, want 200001", got)
	}
	// Newly expired pairs are not swept on every call any more.
	fillAttempts(m, "old2-", 1000, past)
	for i := range 1000 {
		if _, err := m.Attempts(ctx, "x"+strconv.Itoa(i), "s", time.Hour); err != nil {
			t.Fatal(err)
		}
	}
	if got := attemptsLen(m); got != 202001 {
		t.Fatalf("the map was swept again before doubling: %d pairs, want 202001", got)
	}
	// Once the map doubles the expired pairs go away.
	fillAttempts(m, "more", 200000, live)
	if _, err := m.Attempts(ctx, "y", "s", time.Hour); err != nil {
		t.Fatal(err)
	}
	if got := attemptsLen(m); got != 401002 {
		t.Fatalf("after the map doubled: %d pairs, want 401002 (expired removed)", got)
	}
	// The count of a pair is unchanged by the sweeps.
	if n, _ := m.Attempts(ctx, "c", "s", time.Hour); n != 2 {
		t.Fatalf("second attempt = %d, want 2", n)
	}
}

// TestMemoryAttemptsSweepThresholdReset: Reset and ResetConversations bring
// the sweep threshold back in line with the emptied map.
func TestMemoryAttemptsSweepThresholdReset(t *testing.T) {
	ctx := context.Background()
	live := time.Now().Add(time.Hour)
	past := time.Now().Add(-time.Second)
	for name, reset := range map[string]func(m *Memory){
		"Reset":                    func(m *Memory) { _ = m.Reset(ctx) },
		"ResetConversations(all)":  func(m *Memory) { _, _ = m.ResetConversations(ctx, "") },
		"ResetConversations(conv)": func(m *Memory) { _, _ = m.ResetConversations(ctx, "c") },
	} {
		t.Run(name, func(t *testing.T) {
			m := NewMemory()
			m.mu.Lock()
			for i := range 200000 { // every pair belongs to conversation c
				m.attempts["c\x00s"+strconv.Itoa(i)] = attempt{n: 1, exp: live}
			}
			m.mu.Unlock()
			_, _ = m.Attempts(ctx, "c", "s", time.Hour) // sweep: threshold above 400 000
			reset(m)
			if got := attemptsLen(m); got != 0 {
				t.Fatalf("%s left %d pairs", name, got)
			}
			fillAttempts(m, "live", 100000, live)
			fillAttempts(m, "old", 1000, past)
			_, _ = m.Attempts(ctx, "c", "s", time.Hour)
			if got := attemptsLen(m); got != 100001 {
				t.Fatalf("expired pairs kept after %s: %d pairs, want 100001", name, got)
			}
		})
	}
}

func BenchmarkMemoryAttempts(b *testing.B) {
	for _, n := range []int{100001, 200000, 1000000} {
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			m := NewMemory()
			fillAttempts(m, "live", n, time.Now().Add(time.Hour))
			ctx := context.Background()
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; b.Loop(); i++ {
				_, _ = m.Attempts(ctx, "c", strconv.Itoa(i%1000), time.Hour)
			}
		})
	}
}
