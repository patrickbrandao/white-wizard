package claudecode

import (
	"bytes"
	"errors"
	"strconv"
	"testing"
	"time"
)

// keysObject is the object {"k0":0,"k1":1,…} of n members, as
// JSON.stringify writes it.
func keysObject(n int) []byte {
	var b bytes.Buffer
	b.WriteByte('{')
	for i := range n {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(`"k` + strconv.Itoa(i) + `":` + strconv.Itoa(i))
	}
	b.WriteByte('}')
	return b.Bytes()
}

// TestParseDuplicateKeyAtAnySize: a repeated key is refused with the same
// error and text, and the parser stops at the same byte (the repeated
// key), whether the object is searched member by member or through the
// set: every size around keyIndexAfter, the repeated key being the first,
// one in the middle and the last read.
func TestParseDuplicateKeyAtAnySize(t *testing.T) {
	for _, n := range []int{1, 2, keyIndexAfter - 1, keyIndexAfter, keyIndexAfter + 1, keyIndexAfter + 2, 3 * keyIndexAfter, 5000} {
		for _, again := range []int{0, n / 2, n - 1} {
			body := keysObject(n)
			at := len(body) // the opening quote of the repeated key
			body = append(body[:len(body)-1], `,"k`+strconv.Itoa(again)+`":true}`...)
			_, err := Parse(body)
			want := `duplicate key "k` + strconv.Itoa(again) + `"`
			if !errors.Is(err, ErrDuplicateKey) || err.Error() != want {
				t.Errorf("%d members, k%d again: %v, want %s", n, again, err, want)
			}
			p := parser{data: body}
			if _, err := p.value(0); err == nil || p.i != at {
				t.Errorf("%d members, k%d again: the parser stopped at byte %d, want %d (%v)", n, again, p.i, at, err)
			}
		}
	}
	// The same key twice in a row, past the point where the set starts.
	body := keysObject(keyIndexAfter + 3)
	body = append(body[:len(body)-1], `,"x":1,"x":2}`...)
	if _, err := Parse(body); !errors.Is(err, ErrDuplicateKey) || err.Error() != `duplicate key "x"` {
		t.Errorf("x twice: %v", err)
	}
	// A key equal to another only after its escapes are decoded.
	body = keysObject(keyIndexAfter + 3)
	body = append(body[:len(body)-1], `,"k1":2}`...)
	if _, err := Parse(body); !errors.Is(err, ErrDuplicateKey) || err.Error() != `duplicate key "k1"` {
		t.Errorf("escaped k1: %v", err)
	}
}

// TestParseManyKeys: an object of distinct keys comes out with every
// member, in the order of the body, and serializes back to the same
// bytes, at every size around keyIndexAfter and far above it; so does an
// object nested in an object that already uses the set.
func TestParseManyKeys(t *testing.T) {
	for _, n := range []int{0, 1, keyIndexAfter - 1, keyIndexAfter, keyIndexAfter + 1, 2 * keyIndexAfter, 100_000} {
		body := keysObject(n)
		v, err := Parse(body)
		if err != nil {
			t.Fatalf("%d members: %v", n, err)
		}
		ms := v.Members()
		if len(ms) != n {
			t.Fatalf("%d members: got %d", n, len(ms))
		}
		for i, m := range ms {
			if m.Key != "k"+strconv.Itoa(i) || m.Value.Num() != float64(i) {
				t.Fatalf("%d members: member %d is %s=%v", n, i, m.Key, m.Value.Num())
			}
		}
		if !bytes.Equal(Marshal(v), body) {
			t.Errorf("%d members: Marshal differs from the body", n)
		}
	}
	// The keys of an inner object are its own: the outer set is not asked.
	inner := keysObject(2 * keyIndexAfter)
	body := keysObject(2 * keyIndexAfter)
	body = append(body[:len(body)-1], `,"in":`...)
	body = append(append(body, inner...), '}')
	v, err := Parse(body)
	if err != nil || !bytes.Equal(Marshal(v), body) {
		t.Errorf("nested: %v", err)
	}
}

// parseTime is the shortest of three Parse of body.
func parseTime(t *testing.T, body []byte) time.Duration {
	t.Helper()
	best := time.Duration(-1)
	for range 3 {
		start := time.Now()
		_, err := Parse(body)
		took := time.Since(start)
		if err != nil {
			t.Fatal(err)
		}
		if best < 0 || took < best {
			best = took
		}
	}
	return best
}

// TestParseLinearCost: the cost of an object of distinct keys grows with
// its size, not with the square of the number of keys. An object with 8
// times the keys costs about 8 times as much; with the search member by
// member it cost about 64 times. The limit of 32 times holds on a slow
// machine and under the race detector, which slow both sizes alike.
func TestParseLinearCost(t *testing.T) {
	const small, factor = 10_000, 8
	base := parseTime(t, keysObject(small))
	if took := parseTime(t, keysObject(small*factor)); took > 4*factor*base {
		t.Errorf("%d keys took %v, %d keys took %v: more than %d times", small*factor, took, small, base, 4*factor)
	}
}

func BenchmarkParseKeys(b *testing.B) {
	for _, n := range []int{1_000, 10_000, 100_000, 1_000_000} {
		body := keysObject(n)
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			b.SetBytes(int64(len(body)))
			b.ReportAllocs()
			for b.Loop() {
				if _, err := Parse(body); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
