package loadgen

import (
	"errors"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// decodeWith runs SSE events through d (reset first), like the client does.
func decodeWith(d *decoder, proto Protocol, stream string) (*Result, error) {
	res := &Result{}
	d.reset(proto, res, true)
	p := sseParser{onEvent: func(n, data []byte) error {
		if err := d.event(n, data); err != nil {
			return err
		}
		if d.content {
			res.ContentEvents++
		}
		return nil
	}}
	err := p.Feed([]byte(stream))
	if err == nil {
		err = p.Close()
	}
	if err == nil {
		d.finish()
	}
	return res, err
}

func sseJoin(events ...string) string { return strings.Join(events, "\n\n") + "\n\n" }

// allocatedBytes reports the bytes allocated by f.
func allocatedBytes(f func()) uint64 {
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	f()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// TestDecodeIndexOutOfRange: tool call and block indexes come from the
// target and are not trusted (audit report 468): out of range is a parse
// error, never a panic nor an allocation proportional to the index.
func TestDecodeIndexOutOfRange(t *testing.T) {
	oaTool := func(idx string) string {
		return `data: {"choices":[{"delta":{"tool_calls":[{"index":` + idx + `,"id":"c","function":{"name":"f","arguments":"{}"}}]}}]}`
	}
	anStart := func(idx, typ string) string {
		return `data: {"type":"content_block_start","index":` + idx + `,"content_block":{"type":"` + typ + `","id":"t","name":"f","input":{}}}`
	}
	stream := []struct {
		name   string
		proto  Protocol
		stream string
	}{
		{"openai negative", OpenAI, sseJoin(oaTool("-1"), "data: [DONE]")},
		{"openai huge", OpenAI, sseJoin(oaTool("2000000000"), "data: [DONE]")},
		{"openai ceiling", OpenAI, sseJoin(oaTool("1024"), "data: [DONE]")},
		{"anthropic negative tool_use", Anthropic, sseJoin(anStart("-1", "tool_use"), `data: {"type":"message_stop"}`)},
		{"anthropic negative text", Anthropic, sseJoin(anStart("-1", "text"), `data: {"type":"message_stop"}`)},
		{"anthropic huge text", Anthropic, sseJoin(anStart("4000000000", "text"), `data: {"type":"message_stop"}`)},
		{"anthropic ceiling", Anthropic, sseJoin(anStart("65536", "text"), `data: {"type":"message_stop"}`)},
	}
	for _, c := range stream {
		t.Run("stream/"+c.name, func(t *testing.T) {
			var d decoder
			var err error
			n := allocatedBytes(func() { _, err = decodeWith(&d, c.proto, c.stream) })
			if !errors.Is(err, errParse) {
				t.Fatalf("got %v, want errParse", err)
			}
			if n > 1<<20 {
				t.Fatalf("%d bytes allocated", n)
			}
		})
	}

	// The last index below each ceiling is accepted.
	var d decoder
	if res, err := decodeWith(&d, OpenAI, sseJoin(oaTool("1023"), "data: [DONE]")); err != nil || len(res.ToolCalls) != maxToolCalls {
		t.Fatalf("index 1023: %v", err)
	}
	if _, err := decodeWith(&d, Anthropic, sseJoin(anStart("65535", "tool_use"), `data: {"type":"message_stop"}`)); err != nil {
		t.Fatalf("index 65535: %v", err)
	}

	// More tool_use blocks than maxToolCalls.
	many := make([]string, 0, maxToolCalls+2)
	for i := range maxToolCalls + 1 {
		many = append(many, anStart(strconv.Itoa(i), "tool_use"))
	}
	if _, err := decodeWith(&d, Anthropic, sseJoin(append(many, `data: {"type":"message_stop"}`)...)); !errors.Is(err, errParse) {
		t.Fatalf("too many tool_use blocks: %v", err)
	}

	whole := []struct {
		name  string
		proto Protocol
		body  string
	}{
		{"openai negative", OpenAI, `{"choices":[{"message":{"tool_calls":[{"index":-1,"id":"c","function":{"name":"f","arguments":"{}"}}]}}]}`},
		{"openai huge", OpenAI, `{"choices":[{"message":{"tool_calls":[{"index":2000000000,"id":"c","function":{"name":"f","arguments":"{}"}}]}}]}`},
	}
	for _, c := range whole {
		t.Run("whole/"+c.name, func(t *testing.T) {
			var d decoder
			d.reset(c.proto, &Result{}, false)
			var err error
			n := allocatedBytes(func() { err = d.whole([]byte(c.body)) })
			if !errors.Is(err, errParse) {
				t.Fatalf("got %v, want errParse", err)
			}
			if n > 1<<20 {
				t.Fatalf("%d bytes allocated", n)
			}
		})
	}
	t.Run("whole/anthropic too many tool_use", func(t *testing.T) {
		blocks := strings.Repeat(`{"type":"tool_use","id":"t","name":"f","input":{}},`, maxToolCalls+1)
		var d decoder
		d.reset(Anthropic, &Result{}, false)
		if err := d.whole([]byte(`{"type":"message","content":[` + strings.TrimSuffix(blocks, ",") + `]}`)); !errors.Is(err, errParse) {
			t.Fatalf("got %v, want errParse", err)
		}
	})
}

// TestDecodeDeltaNegativeIndex: an input_json_delta with a negative index is
// ignored like any unknown index.
func TestDecodeDeltaNegativeIndex(t *testing.T) {
	var d decoder
	res, err := decodeWith(&d, Anthropic, sseJoin(
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"t","name":"f","input":{}}}`,
		`data: {"type":"content_block_delta","index":-1,"delta":{"type":"input_json_delta","partial_json":"x"}}`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{}"}}`,
		`data: {"type":"message_stop"}`,
	))
	if err != nil || len(res.ToolCalls) != 1 || res.ToolCalls[0] != (ToolCall{"t", "f", "{}"}) {
		t.Fatalf("%v %+v", err, res.ToolCalls)
	}
}

// TestDecodeInterleavedToolCalls: arguments of two tool calls interleaved
// (0, 1, 0, 1) build both calls, with a new and with a reused decoder.
func TestDecodeInterleavedToolCalls(t *testing.T) {
	oa := sseJoin(
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","function":{"name":"f","arguments":"{\"a\""}}]}}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":1,"id":"c2","function":{"name":"g","arguments":"{\"b\""}}]}}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":":1}"}}]}}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":1,"function":{"arguments":":2}"}}]}}]}`,
		`data: [DONE]`,
	)
	an := sseJoin(
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"c1","name":"f","input":{}}}`,
		`data: {"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"c2","name":"g","input":{}}}`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"a\""}}`,
		`data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"b\""}}`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":":1}"}}`,
		`data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":":2}"}}`,
		`data: {"type":"message_stop"}`,
	)
	want := []ToolCall{{"c1", "f", `{"a":1}`}, {"c2", "g", `{"b":2}`}}
	for _, c := range []struct {
		proto  Protocol
		stream string
	}{{OpenAI, oa}, {Anthropic, an}} {
		var d decoder
		for round := range 3 { // new decoder, then reused (buffers kept)
			res, err := decodeWith(&d, c.proto, c.stream)
			if err != nil || len(res.ToolCalls) != 2 || res.ToolCalls[0] != want[0] || res.ToolCalls[1] != want[1] {
				t.Fatalf("%s round %d: %v %+v", c.proto, round, err, res.ToolCalls)
			}
		}
	}
	// A reused decoder does not leak arguments from the previous response.
	var d decoder
	if _, err := decodeWith(&d, OpenAI, oa); err != nil {
		t.Fatal(err)
	}
	res, err := decodeWith(&d, OpenAI, sseJoin(`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c3","function":{"name":"h","arguments":"{}"}}]}}]}`, "data: [DONE]"))
	if err != nil || len(res.ToolCalls) != 1 || res.ToolCalls[0] != (ToolCall{"c3", "h", "{}"}) {
		t.Fatalf("reuse: %v %+v", err, res.ToolCalls)
	}
}

// TestIndexOutOfRangeEndToEnd: a malformed event from the target becomes
// Result.Err == parse instead of crashing the process.
func TestIndexOutOfRangeEndToEnd(t *testing.T) {
	cl := NewClient(Options{})
	cases := []struct {
		name string
		p    Protocol
		h    http.HandlerFunc
	}{
		{"openai stream", OpenAI, func(w http.ResponseWriter, _ *http.Request) {
			writeSSE(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":-1,"function":{"arguments":"x"}}]}}]}`+"\n\n", "data: [DONE]\n\n")
		}},
		{"anthropic stream", Anthropic, func(w http.ResponseWriter, _ *http.Request) {
			writeSSE(w, `data: {"type":"content_block_start","index":-1,"content_block":{"type":"tool_use","id":"t","name":"f"}}`+"\n\n", `data: {"type":"message_stop"}`+"\n\n")
		}},
		{"openai whole", OpenAI, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"choices":[{"message":{"tool_calls":[{"index":-1,"function":{"arguments":"x"}}]}}]}`))
		}},
	}
	for _, c := range cases {
		res := cl.Do(bg, baseReq(fake(t, c.h), c.p, "m", true))
		if res.Err != ErrParse {
			t.Errorf("%s: got %q (%v), want %q", c.name, res.Err, res.Cause, ErrParse)
		}
	}
}

// FuzzDecoder: no input of the target makes the decoder panic.
func FuzzDecoder(f *testing.F) {
	for _, s := range []string{
		`{"choices":[{"delta":{"content":"a","tool_calls":[{"index":0,"id":"c","function":{"name":"f","arguments":"{}"}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":-1}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":2000000000}]}}]}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"t","name":"f","input":{"a":1}}}`,
		`{"type":"content_block_start","index":-1,"content_block":{"type":"tool_use"}}`,
		`{"type":"content_block_start","index":4000000000,"content_block":{"type":"text"}}`,
		`{"type":"content_block_delta","index":-1,"delta":{"type":"input_json_delta","partial_json":"x"}}`,
		`{"type":"message","content":[{"type":"tool_use","id":"t","name":"f","input":{}}]}`,
		`[DONE]`,
	} {
		f.Add(false, []byte(s), []byte(s))
		f.Add(true, []byte(s), []byte(s))
	}
	f.Fuzz(func(_ *testing.T, anthropic bool, a, b []byte) {
		proto := OpenAI
		if anthropic {
			proto = Anthropic
		}
		var d decoder
		d.reset(proto, &Result{}, true)
		_ = d.event(nil, a)
		_ = d.event(nil, b)
		_ = d.event(nil, a)
		d.finish()
		d.reset(proto, &Result{}, true)
		_ = d.whole(a)
		d.finish()
	})
}
