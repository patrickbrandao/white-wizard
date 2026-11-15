package scenario

import (
	"os"
	"strings"
	"testing"
)

// inertScenario uses the three fields that are accepted and not executed
// (ADR 0077, item 6).
const inertScenario = `name: inert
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

// repeat, goto and fallback are accepted and reported as warnings, never as
// errors, by Check and InertWarnings (ADR 0077, item 6).
func TestCheckWarnsInertFields(t *testing.T) {
	s, err := ParseYAML([]byte(inertScenario))
	if err != nil {
		t.Fatal(err)
	}
	rep := s.Check(CheckOptions{})
	if !rep.OK() {
		t.Fatalf("errors: %v", rep.Errors)
	}
	joined := strings.Join(rep.Warnings, "\n")
	for _, want := range []string{
		`scenario "inert": fallback is accepted but not executed in this version`,
		`scenario "inert": step "ask" repeat is accepted but not executed in this version`,
		`scenario "inert": step "ask" goto is accepted but not executed in this version`,
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing warning %q in:\n%s", want, joined)
		}
	}
	if got := s.InertWarnings(); len(got) != 3 {
		t.Errorf("InertWarnings: %v", got)
	}
	// Without the fields, nothing is reported.
	plain, err := ParseYAML([]byte("name: plain\nsteps:\n  - content: hi\n"))
	if err != nil {
		t.Fatal(err)
	}
	if w := plain.InertWarnings(); len(w) != 0 {
		t.Errorf("plain: %v", w)
	}
	// fallback: random, the documented default, is not executed either.
	rnd, err := ParseYAML([]byte("name: rnd\nfallback: random\nsteps:\n  - content: hi\n"))
	if err != nil {
		t.Fatal(err)
	}
	if w := rnd.InertWarnings(); len(w) != 1 {
		t.Errorf("fallback random: %v", w)
	}
}

// spec011Example is the YAML block of the "agente de arquivos" example of
// spec 011.
func spec011Example(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile("../../specs/011-cenarios.md")
	if err != nil {
		t.Fatal(err)
	}
	doc := string(data)
	at := strings.Index(doc, "**Exemplo: agente de arquivos")
	if at < 0 {
		t.Fatal("example heading not found in spec 011")
	}
	doc = doc[at:]
	start := strings.Index(doc, "```yaml\n")
	if start < 0 {
		t.Fatal("no yaml block after the example heading")
	}
	body := doc[start+len("```yaml\n"):]
	end := strings.Index(body, "\n```")
	if end < 0 {
		t.Fatal("unterminated yaml block")
	}
	return body[:end]
}

// The example of spec 011, copied as it is, passes the checks of
// `wwz validate` with no error and no warning, and renders: the template
// syntax is the real one (rand_word, rand_int, .vars, .state).
func TestSpec011ExampleChecks(t *testing.T) {
	s, err := ParseYAML([]byte(spec011Example(t)))
	if err != nil {
		t.Fatal(err)
	}
	rep := s.Check(CheckOptions{})
	if !rep.OK() || len(rep.Warnings) != 0 {
		t.Fatalf("errors: %v\nwarnings: %v", rep.Errors, rep.Warnings)
	}
	for _, src := range []string{"{{rand.word}}", "{{vars.", "{{state."} {
		if strings.Contains(spec011Example(t), src) {
			t.Errorf("example still uses %q", src)
		}
	}
}
