package main

import (
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/patrickbrandao/white-wizard/internal/config"
	"github.com/patrickbrandao/white-wizard/internal/scenario"
)

const inertScenarioYAML = `name: inert
fallback: echo
steps:
  - id: ask
    expect: { turn: 1 }
    content: again
    repeat: { times: 3 }
    goto: done
  - id: done
    content: bye
`

// `wwz validate` prints the warnings of repeat, goto and fallback (accepted
// and not executed, ADR 0077 item 6) and still accepts the scenario.
func TestValidateWarnsInertScenarioFields(t *testing.T) {
	cleanEnv(t)
	path := tmpYAML(t, t.TempDir(), "inert.yaml", inertScenarioYAML)
	code, out, errs := runWWZ(t, "validate", path)
	if code != exitOK || errs != "" {
		t.Fatalf("code %d\nstdout: %s\nstderr: %s", code, out, errs)
	}
	for _, f := range []string{"fallback", `step "ask" repeat`, `step "ask" goto`} {
		if !strings.Contains(out, f+" is accepted but not executed in this version") {
			t.Errorf("missing warning for %s:\n%s", f, out)
		}
	}
}

// The load from scenarios.dir and scenarios.files logs the same warnings
// and keeps the scenario.
func TestLoadScenariosLogsInertFields(t *testing.T) {
	for name, cfg := range map[string]func(dir, file string) config.ScenariosConfig{
		"dir":   func(dir, _ string) config.ScenariosConfig { return config.ScenariosConfig{Dir: dir} },
		"files": func(_, file string) config.ScenariosConfig { return config.ScenariosConfig{Files: []string{file}} },
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			file := filepath.Join(dir, "inert.yaml")
			writeFile(t, file, inertScenarioYAML)
			var logs syncBuffer
			reg := scenario.NewRegistry()
			off := false
			loadScenarios(reg, &config.Config{Scenarios: func() config.ScenariosConfig {
				c := cfg(dir, file)
				c.Builtin = &off
				return c
			}()}, slog.New(slog.NewTextHandler(&logs, nil)))
			if reg.Get("inert") == nil {
				t.Fatalf("registry: %v", reg.Names())
			}
			if n := strings.Count(logs.String(), "is accepted but not executed in this version"); n != 3 {
				t.Fatalf("%d warnings, logs:\n%s", n, logs.String())
			}
		})
	}
}
