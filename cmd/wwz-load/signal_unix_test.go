//go:build unix

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/patrickbrandao/white-wizard/internal/loadgen"
)

// TestMain lets the test binary act as wwz-load: with WWZ_LOAD_TEST_MAIN=1 it
// runs main() instead of the tests (used to exercise real signals).
func TestMain(m *testing.M) {
	if os.Getenv("WWZ_LOAD_TEST_MAIN") == "1" {
		os.Args = append([]string{"wwz-load"}, strings.Fields(os.Getenv("WWZ_LOAD_TEST_ARGS"))...)
		main()
		return
	}
	os.Exit(m.Run())
}

// TestBinarySIGINT: SIGINT stops the starts and still prints the partial
// report with "interrupted": true and exit 0.
func TestBinarySIGINT(t *testing.T) {
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"x"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`))
	}))
	defer fake.Close()
	cmd := exec.Command(os.Args[0], "-test.run=^$") //nolint:gosec // G204: re-executes the test binary itself
	cmd.Env = append(os.Environ(), "WWZ_LOAD_TEST_MAIN=1",
		"WWZ_LOAD_TEST_ARGS=--target "+fake.URL+" --stream=false --rps 50 --duration 1m --output json --progress 0")
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(400 * time.Millisecond)
	_ = cmd.Process.Signal(syscall.SIGINT)
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("exit: %v", err)
		}
	case <-time.After(10 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("no exit after SIGINT")
	}
	var rep loadgen.Report
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil || !rep.Interrupted || rep.Total.Requests == 0 {
		t.Fatalf("report %v: %s", err, out.String())
	}
}

// TestBinarySecondSIGINT (report 508): with a call stuck after the first
// SIGINT (a wwz-tools that never answers, --timeout 1h), the second SIGINT
// ends the process at once.
func TestBinarySecondSIGINT(t *testing.T) {
	base := startWWZWith(t, agentsCfg)
	tools, hits := hangingTools(t)
	cmd := exec.Command(os.Args[0], "-test.run=^$") //nolint:gosec // G204: re-executes the test binary itself
	cmd.Env = append(os.Environ(), "WWZ_LOAD_TEST_MAIN=1",
		"WWZ_LOAD_TEST_ARGS=agents --target "+base+" --agents 1 --turns 1 --tools-url "+tools+
			" --timeout 1h --tool-prob 100 --retries 0 --output json --progress 0")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-hits:
	case <-time.After(10 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("no tool call")
	}
	_ = cmd.Process.Signal(syscall.SIGINT)
	select {
	case err := <-done:
		t.Fatalf("exited on the first SIGINT with the call stuck: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	_ = cmd.Process.Signal(syscall.SIGINT)
	select {
	case err := <-done:
		var ee *exec.ExitError
		if !errors.As(err, &ee) || ee.Sys().(syscall.WaitStatus).Signal() != syscall.SIGINT {
			t.Fatalf("exit after the second SIGINT: %v", err)
		}
	case <-time.After(5 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("no exit after the second SIGINT")
	}
}
