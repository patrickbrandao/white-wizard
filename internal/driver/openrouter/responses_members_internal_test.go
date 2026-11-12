package openrouter

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// linearMembers is the reading lenientMembers replaced: the same walk with
// a linear search for the repeated key. It is the oracle of the tests
// below and must only see small bodies (it is quadratic).
func linearMembers(body []byte) (ms []member, kind string) {
	b := bytes.TrimSpace(body)
	if json.Valid(b) && (len(b) == 0 || b[0] != '{') {
		return nil, zodType(b)
	}
	if len(b) == 0 || b[0] != '{' {
		return nil, ""
	}
	put := func(k string, v json.RawMessage) {
		for i := range ms {
			if ms[i].key == k {
				ms[i].val = v
				return
			}
		}
		ms = append(ms, member{k, v})
	}
	null := json.RawMessage("null")
	i := 1
	for {
		i = skipSpace(b, i)
		if i >= len(b) || b[i] == '}' {
			return ms, ""
		}
		if b[i] == ',' {
			i++
			continue
		}
		j := stringEnd(b, i)
		if j < 0 {
			return ms, ""
		}
		var key string
		if json.Unmarshal(b[i:j], &key) != nil {
			return ms, ""
		}
		i = skipSpace(b, j)
		if i >= len(b) || b[i] != ':' {
			put(key, null)
			return ms, ""
		}
		dec := json.NewDecoder(bytes.NewReader(b[i+1:]))
		var v json.RawMessage
		if dec.Decode(&v) != nil {
			put(key, null)
			return ms, ""
		}
		put(key, v)
		i += 1 + int(dec.InputOffset())
	}
}

func sameMembers(t *testing.T, name string, body []byte) {
	t.Helper()
	got, gotKind := lenientMembers(body)
	want, wantKind := linearMembers(body)
	if gotKind != wantKind || len(got) != len(want) {
		t.Fatalf("%s: %d members kind %q, want %d kind %q", name, len(got), gotKind, len(want), wantKind)
	}
	for i := range want {
		if got[i].key != want[i].key || !bytes.Equal(got[i].val, want[i].val) {
			t.Fatalf("%s: member %d is %s=%s, want %s=%s", name, i, got[i].key, got[i].val, want[i].key, want[i].val)
		}
	}
}

// manyKeys is an object of n members k0..k(n-1), every key again each
// `repeat` members when repeat > 0 (the repeated one carries another value).
func manyKeys(n, repeat int) []byte {
	var b bytes.Buffer
	b.WriteByte('{')
	for i := range n {
		if i > 0 {
			b.WriteByte(',')
		}
		k := i
		if repeat > 0 && i%repeat == repeat-1 {
			k = i / 2
		}
		b.WriteString(`"k` + strconv.Itoa(k) + `":` + strconv.Itoa(i))
	}
	b.WriteByte('}')
	return b.Bytes()
}

// TestLenientMembersSameAsLinear: the indexed reading returns the members
// of the linear one, in the same order, for every recorded request body of
// the route and of the validation, and for bodies around and far above the
// point where the index starts: distinct keys, repeated keys (first place,
// last value), a trailing comma and a body cut after thousands of members.
func TestLenientMembersSameAsLinear(t *testing.T) {
	for _, dir := range []string{"responses", "validation"} {
		files, err := filepath.Glob(filepath.Join("..", "..", "..", "testdata", "real", "openrouter", dir, "*.json"))
		if err != nil || len(files) == 0 {
			t.Fatalf("%s: %v (%d files)", dir, err, len(files))
		}
		for _, f := range files {
			raw, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			var fx struct {
				Request struct {
					Body string `json:"body"`
				} `json:"request"`
			}
			if err := json.Unmarshal(raw, &fx); err != nil {
				t.Fatalf("%s: %v", f, err)
			}
			sameMembers(t, f, []byte(fx.Request.Body))
		}
	}
	for _, n := range []int{0, 1, indexAfter - 1, indexAfter, indexAfter + 1, 2 * indexAfter, 2000} {
		for _, repeat := range []int{0, 2, 3, 7} {
			body := manyKeys(n, repeat)
			name := "n=" + strconv.Itoa(n) + " repeat=" + strconv.Itoa(repeat)
			sameMembers(t, name, body)
			sameMembers(t, name+" trailing comma", append(body[:len(body)-1:len(body)-1], ",}"...))
			for _, cut := range []int{1, 2, 3, 4, 9} {
				if len(body) > cut {
					sameMembers(t, name+" cut "+strconv.Itoa(cut), body[:len(body)-cut])
				}
			}
		}
	}
	// The same key in every member: one member, the last value.
	ms, _ := lenientMembers([]byte("{" + strings.Repeat(`"a":1,`, 3000) + `"a":2}`))
	if len(ms) != 1 || ms[0].key != "a" || string(ms[0].val) != "2" {
		t.Errorf("repeated key: %v", ms)
	}
	// A key repeated across the point where the index starts keeps its
	// first place.
	body := manyKeys(4*indexAfter, 0)
	body = append(body[:len(body)-1:len(body)-1], `,"k0":"x","k`+strconv.Itoa(indexAfter)+`":"y"}`...)
	ms, _ = lenientMembers(body)
	if len(ms) != 4*indexAfter || ms[0].key != "k0" || string(ms[0].val) != `"x"` || ms[indexAfter].key != "k"+strconv.Itoa(indexAfter) || string(ms[indexAfter].val) != `"y"` {
		t.Errorf("first place, last value: %d members, %s=%s, %s=%s", len(ms), ms[0].key, ms[0].val, ms[indexAfter].key, ms[indexAfter].val)
	}
}

// parseTime is the shortest of three parses of body by the route: the
// members are read and the body is refused for the missing input.
func parseTime(t *testing.T, body []byte) time.Duration {
	t.Helper()
	best := time.Duration(-1)
	for range 3 {
		start := time.Now()
		_, err := (&Driver{}).parseResponses(body)
		took := time.Since(start)
		if err == nil {
			t.Fatal("a body without input passed")
		}
		if best < 0 || took < best {
			best = took
		}
	}
	return best
}

// TestLenientMembersLinearCost: the cost of a body of distinct keys grows
// with its size, not with the square of the number of members. A body
// with 8 times the members costs about 8 times as much; with the linear
// search per member it cost about 64 times. The limit of 32 times holds
// on a slow machine and under the race detector, which slow both sizes
// alike.
func TestLenientMembersLinearCost(t *testing.T) {
	const small, factor = 10_000, 8
	big := manyKeys(small*factor, 0)
	ms, kind := lenientMembers(big)
	if kind != "" || len(ms) != small*factor || ms[len(ms)-1].key != "k"+strconv.Itoa(small*factor-1) {
		t.Fatalf("%d members, kind %q", len(ms), kind)
	}
	base := parseTime(t, manyKeys(small, 0))
	if took := parseTime(t, big); took > 4*factor*base {
		t.Errorf("%d members took %v, %d members took %v: more than %d times", small*factor, took, small, base, 4*factor)
	}
}

func BenchmarkLenientMembers(b *testing.B) {
	for _, n := range []int{1_000, 10_000, 100_000} {
		body := manyKeys(n, 0)
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			b.SetBytes(int64(len(body)))
			for b.Loop() {
				lenientMembers(body)
			}
		})
	}
}
