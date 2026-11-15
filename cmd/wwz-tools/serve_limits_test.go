package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/patrickbrandao/white-wizard/internal/tools"
)

// TestCallBigBodyDoesNotExhaustMemory: bodies just under the 1 MiB limit
// that ask edit_file and cat for results thousands of times larger answer
// normally (ENOSPC, capped output) and the server keeps serving (audit 482).
func TestCallBigBodyDoesNotExhaustMemory(t *testing.T) {
	ts := newTestServer(t, "")
	call := func(name string, args any) callResult {
		t.Helper()
		b, _ := json.Marshal(map[string]any{"session": "big", "name": name, "arguments": args})
		if len(b) > maxBody {
			t.Fatalf("body of %d bytes is over the limit", len(b))
		}
		r := do(t, ts, req{method: "POST", path: "/v1/call", body: string(b), header: map[string]string{"x-wwz-tools-outcome": "success"}})
		if r.code != http.StatusOK {
			t.Fatalf("%s: %d %.200s", name, r.code, r.body)
		}
		return decodeCall(t, r)
	}
	content := strings.Repeat("a", tools.MaxFileBytes)
	call(tools.ToolWriteFile, map[string]any{"path": "f", "content": content})
	// 65 536 replacements of ~1 MiB each would be 64 GiB.
	r := call(tools.ToolEditFile, map[string]any{"path": "f", "old": "a", "new": strings.Repeat("b", maxBody-200), "replace_all": true})
	if !r.IsError || r.Content != "ENOSPC: no space left on device, write 'f'" {
		t.Fatalf("edit: %+v", r)
	}
	// ~500 000 operands of a 64 KiB file would be 32 GiB of stdout.
	r = call(tools.ToolRunCommand, map[string]any{"command": "cat" + strings.Repeat(" f", (maxBody-200)/2)})
	var out struct {
		ExitCode int    `json:"exit_code"`
		Stdout   string `json:"stdout"`
	}
	if err := json.Unmarshal([]byte(r.Content), &out); err != nil || out.ExitCode != 0 || len(out.Stdout) != tools.MaxCommandOutput {
		t.Fatalf("cat: %v exit %d, %d bytes", err, out.ExitCode, len(out.Stdout))
	}
	if h := do(t, ts, req{method: "GET", path: "/healthz"}); h.code != http.StatusOK {
		t.Fatalf("healthz after big calls: %d", h.code)
	}
}
