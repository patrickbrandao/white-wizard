package tools

import (
	"encoding/json"
	"runtime"
	"strings"
	"testing"
)

// allocated returns the bytes allocated while f runs.
func allocated(f func()) uint64 {
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	f()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// TestEditFileReplaceAllTooBig: a replace_all whose result would pass the
// file limit answers the natural ENOSPC of the write without building the
// text, and the file is left intact (audit 482).
func TestEditFileReplaceAllTooBig(t *testing.T) {
	e, _, _ := newExec(t, nil)
	orig := strings.Repeat("a", MaxFileBytes)
	wantOK(t, run(t, e, ToolWriteFile, `{"path":"big.txt","content":"`+orig+`"}`))
	args := `{"path":"big.txt","old":"a","new":"` + strings.Repeat("b", 1<<10) + `","replace_all":true}`
	var r Result
	n := allocated(func() { r = run(t, e, ToolEditFile, args) })
	if !r.IsError || r.Outcome != OutcomeNatural || r.Content != "ENOSPC: no space left on device, write 'big.txt'" {
		t.Fatalf("result %+v", r)
	}
	// The result would be 64 MiB; what is allocated stays in the order of
	// the file (64 KiB), well under 4 MiB.
	if n > 4<<20 {
		t.Fatalf("allocated %d bytes", n)
	}
	if got := wantOK(t, run(t, e, ToolReadFile, `{"path":"big.txt"}`)); got != orig {
		t.Fatalf("file changed: %d bytes", len(got))
	}
}

// TestEditFileSizeBoundary: a result of exactly MaxFileBytes fits, one byte
// more is ENOSPC; shrinking and single replacements keep working.
func TestEditFileSizeBoundary(t *testing.T) {
	e, _, _ := newExec(t, nil)
	base := `{"path":"s.txt","content":"` + strings.Repeat("a", 1<<10) + `"}`
	wantOK(t, run(t, e, ToolWriteFile, base))
	fit := `{"path":"s.txt","old":"a","new":"` + strings.Repeat("c", 64) + `","replace_all":true}`
	if got := wantOK(t, run(t, e, ToolEditFile, fit)); got != "ok: 1024 substituições em s.txt" {
		t.Fatalf("fit: %q", got)
	}
	if got := wantOK(t, run(t, e, ToolReadFile, `{"path":"s.txt"}`)); len(got) != MaxFileBytes {
		t.Fatalf("size %d", len(got))
	}
	wantOK(t, run(t, e, ToolWriteFile, base))
	over := `{"path":"s.txt","old":"a","new":"` + strings.Repeat("c", 65) + `","replace_all":true}`
	wantNatural(t, run(t, e, ToolEditFile, over), "ENOSPC: no space left on device, write 's.txt'")
	if got := wantOK(t, run(t, e, ToolEditFile, `{"path":"s.txt","old":"aa","new":"b","replace_all":true}`)); got != "ok: 512 substituições em s.txt" {
		t.Fatalf("shrink: %q", got)
	}
	if got := wantOK(t, run(t, e, ToolEditFile, `{"path":"s.txt","old":"b","new":"xyz"}`)); got != "ok: 1 substituições em s.txt" {
		t.Fatalf("single: %q", got)
	}
	if got := wantOK(t, run(t, e, ToolReadFile, `{"path":"s.txt"}`)); got != "xyz"+strings.Repeat("b", 511) {
		t.Fatalf("content: %q", got)
	}
}

// TestRunCommandOutputCap: stdout and stderr of run_command stop at
// MaxCommandOutput bytes each, cut at the same byte for the same input; the
// exit code still reflects every operand (audit 482).
func TestRunCommandOutputCap(t *testing.T) {
	e, _, _ := newExec(t, nil)
	line := strings.Repeat("z", 99) + "\n"
	wantOK(t, run(t, e, ToolWriteFile, `{"path":"c.txt","content":"`+strings.ReplaceAll(line, "\n", `\n`)+`"}`))
	many := strings.TrimSpace(strings.Repeat("c.txt ", 10000))
	r := cmd(t, e, "cat "+many)
	if r.ExitCode != 0 || r.Stderr != "" || r.Stdout != strings.Repeat(line, 10000)[:MaxCommandOutput] {
		t.Fatalf("cat many: exit %d, stdout %d bytes, stderr %q", r.ExitCode, len(r.Stdout), r.Stderr)
	}
	if again := cmd(t, e, "cat "+many); again != r {
		t.Fatal("cut is not deterministic")
	}
	r = cmd(t, e, "cat "+many+" nope")
	if r.ExitCode != 1 || len(r.Stdout) != MaxCommandOutput || r.Stderr != "cat: nope: No such file or directory\n" {
		t.Fatalf("cat many + missing: exit %d, stdout %d, stderr %q", r.ExitCode, len(r.Stdout), r.Stderr)
	}
	missing := "cat " + strings.TrimSpace(strings.Repeat("no ", 10000))
	r = cmd(t, e, missing)
	want := strings.Repeat("cat: no: No such file or directory\n", 10000)[:MaxCommandOutput]
	if r.ExitCode != 1 || r.Stdout != "" || r.Stderr != want {
		t.Fatalf("cat missing: exit %d, stderr %d bytes", r.ExitCode, len(r.Stderr))
	}
	long := strings.Repeat("x", MaxCommandOutput+10)
	if r := cmd(t, e, long); r.ExitCode != 127 || r.Stderr != (long + ": command not found\n")[:MaxCommandOutput] {
		t.Fatalf("not found: exit %d, stderr %d bytes", r.ExitCode, len(r.Stderr))
	}
	if r := cmd(t, e, "ls "+long); r.ExitCode != 2 || len(r.Stderr) != MaxCommandOutput {
		t.Fatalf("ls: exit %d, stderr %d bytes", r.ExitCode, len(r.Stderr))
	}
	// The result stays valid JSON when the cut splits a multi-byte rune.
	wantOK(t, run(t, e, ToolWriteFile, `{"path":"u.txt","content":"a`+strings.Repeat("é", 100)+`"}`))
	args, _ := json.Marshal(map[string]string{"command": "cat " + strings.TrimSpace(strings.Repeat("u.txt ", 400)) + " x"})
	var cr commandResult
	if err := json.Unmarshal([]byte(wantOK(t, run(t, e, ToolRunCommand, string(args)))), &cr); err != nil {
		t.Fatal(err)
	}
}
