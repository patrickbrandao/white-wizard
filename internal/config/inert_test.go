package config

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// inertKeys are the YAML fields accepted with no effect (ADR 0077, item 5):
// field is "<Go type>.<yaml tag>", yaml sets it to a value other than the
// default and want is a substring of the warning that value produces.
var inertKeys = []struct {
	field, yaml, want string
}{
	{"GeoConfig.blocked_cidrs", "geo: {blocked_cidrs: [10.0.0.0/8]}", "config: geo.blocked_cidrs is accepted but has no effect in this version"},
	{"Config.vars", "vars: {a: b}", "config: vars is accepted but has no effect"},
	{"AbuseConfig.strike_invalid_key", "abuse: {strike_invalid_key: {count: 3, window: 1m}}", "config: abuse.strike_invalid_key is accepted but has no effect"},
	{"AbuseConfig.shared_key_ips", "abuse: {shared_key_ips: 3}", "config: abuse.shared_key_ips is accepted but has no effect"},
	{"LadderStep.pct", "abuse: {ladder: [{action: suspend, pct: 50}]}", "config: abuse.ladder[0].pct is accepted but has no effect"},
	{"ScenariosConfig.conversation_id", "scenarios: {conversation_id: hash}", "config: scenarios.conversation_id is accepted but has no effect"},
	{"ScenariosConfig.on_no_match", "scenarios: {on_no_match: error}", "config: scenarios.on_no_match is accepted but has no effect"},
	{"MetricsConfig.enabled", "metrics: {enabled: false}", "config: metrics.enabled is accepted but has no effect"},
	{"LoggingConfig.sample", "logging: {sample: 0.1}", "config: logging.sample is accepted but has no effect"},
	{"LoggingConfig.http", "logging: {http: true}", "config: logging.http is accepted but has no effect"},
	{"Limits.max_queue", "tiers: {default: {limits: {max_queue: 5}}}", "config: tiers.default.limits.max_queue is accepted but has no effect"},
	{"LatencyProfile.queue_timeout", "profiles: {latency: {slow: {ttft: 1ms, queue_timeout: 2s}}}", "config: profiles.latency.slow.queue_timeout is accepted but has no effect"},
	{"Moderation.category", "profiles: {errors: {mod: {moderation: {probability: 1, mode: refusal, category: violence}}}}", "config: profiles.errors.mod.moderation.category is accepted but has no effect"},
	{"GenerationProfile.reasoning_field", "profiles: {generation: {g: {reasoning_field: reasoning}}}", "config: profiles.generation.g.reasoning_field is accepted but has no effect"},
	{"GenerationProfile.interleaved_thinking", "profiles: {generation: {g: {interleaved_thinking: true}}}", "config: profiles.generation.g.interleaved_thinking is accepted but has no effect"},
	{"ToolCallsGen.skip_validation", "profiles: {generation: {g: {tool_calls: {skip_validation: true}}}}", "config: profiles.generation.g.tool_calls.skip_validation is accepted but has no effect"},
}

const inertBase = "models:\n  - id: m\n"

func warns(c *Config, want string) bool {
	return slices.ContainsFunc(c.Warnings(), func(w string) bool { return strings.Contains(w, want) })
}

func TestInertKeysWarn(t *testing.T) {
	def, err := Parse([]byte(inertBase))
	if err != nil {
		t.Fatal(err)
	}
	if w := def.inertWarnings(); len(w) != 0 {
		t.Fatalf("defaults must not warn: %v", w)
	}
	for _, k := range inertKeys {
		t.Run(k.field, func(t *testing.T) {
			c, err := Parse([]byte(inertBase + k.yaml + "\n"))
			if err != nil {
				t.Fatal(err)
			}
			if !warns(c, k.want) {
				t.Errorf("missing warning %q in %v", k.want, c.Warnings())
			}
		})
	}
}

// The default values written out do not warn: the warning is for a value
// that asks for an effect.
func TestInertKeysDefaultValuesDoNotWarn(t *testing.T) {
	c, err := Parse([]byte(inertBase + `scenarios: {conversation_id: header, on_no_match: fallback}
metrics: {enabled: true}
logging: {sample: 1, http: false}
abuse: {ladder: [{action: suspend, duration: 1m, pct: 0}]}
`))
	if err != nil {
		t.Fatal(err)
	}
	if w := c.inertWarnings(); len(w) != 0 {
		t.Errorf("explicit defaults must not warn: %v", w)
	}
}

func TestInertKeysWarnEverywhere(t *testing.T) {
	c, err := Parse([]byte(inertBase + `  - id: inline
    latency: {ttft: 1ms, queue_timeout: 1s}
    errors: {moderation: {probability: 1, mode: refusal, category: x}}
    generation: {interleaved_thinking: true, tool_calls: {skip_validation: true}}
accounts: [{id: a, limits: {max_queue: 1}}]
projects: [{id: p, limits: {max_queue: 1}}]
keys: [{key: k1, account: a, project: p, limits: {max_queue: 1}}]
abuse:
  ladder:
    - {action: warn, duration: 1m}
    - {action: throttle, pct: 50, duration: 1m}
    - {action: ban, duration: 1h}
`))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"config: models[inline].latency.queue_timeout is accepted",
		"config: models[inline].errors.moderation.category is accepted",
		"config: models[inline].generation.interleaved_thinking is accepted",
		"config: models[inline].generation.tool_calls.skip_validation is accepted",
		"config: accounts[0].limits.max_queue is accepted",
		"config: projects[0].limits.max_queue is accepted",
		"config: keys[0].limits.max_queue is accepted",
		"config: abuse.ladder[0].duration is accepted but has no effect in this version (action warn",
		"config: abuse.ladder[1]: action throttle suspends the entity for duration, like suspend, in this version; pct is accepted but has no effect",
		"config: abuse.ladder[2].duration is accepted but has no effect in this version (action ban",
	} {
		if !warns(c, want) {
			t.Errorf("missing warning %q in %v", want, c.Warnings())
		}
	}
}

func TestLadderActionValidated(t *testing.T) {
	for _, a := range LadderActions {
		if _, err := Parse([]byte(inertBase + "abuse: {ladder: [{action: " + a + "}]}\n")); err != nil {
			t.Errorf("action %s: %v", a, err)
		}
	}
	for _, a := range []string{"suspnd", "", "Ban", "throttle(50)"} {
		_, err := Parse([]byte(inertBase + "abuse: {ladder: [{action: suspend}, {action: \"" + a + "\"}]}\n"))
		want := `config: abuse.ladder[1].action must be one of warn, throttle, suspend, block, ban, got "` + a + `"`
		if err == nil || err.Error() != want {
			t.Errorf("action %q: err = %v, want %s", a, err, want)
		}
	}
}

// TestEveryYAMLFieldIsReadOrWarned is the guard of ADR 0077, item 5: every
// YAML field reachable from Config is either named by some selector (x.Field)
// in the non-test code of internal/ and cmd/, outside inert.go and outside
// ApplyDefaults, or listed in inertKeys (and so warned about). The check is
// by Go field name, not by type: a new field whose name is already read on
// another type passes, and a field that is only validated counts as read.
func TestEveryYAMLFieldIsReadOrWarned(t *testing.T) {
	read := selectorNames(t, "../../internal", "../../cmd")
	inert := map[string]bool{}
	for _, k := range inertKeys {
		inert[k.field] = true
	}
	found := map[string]bool{}
	seen := map[reflect.Type]bool{}
	var walk func(reflect.Type)
	walk = func(tp reflect.Type) {
		for tp.Kind() == reflect.Pointer || tp.Kind() == reflect.Slice || tp.Kind() == reflect.Map || tp.Kind() == reflect.Array {
			tp = tp.Elem()
		}
		if tp.Kind() != reflect.Struct || tp.PkgPath() != reflect.TypeFor[Config]().PkgPath() || seen[tp] {
			return
		}
		seen[tp] = true
		for i := range tp.NumField() {
			f := tp.Field(i)
			tag, _, _ := strings.Cut(f.Tag.Get("yaml"), ",")
			if tag == "" || tag == "-" {
				continue
			}
			key := tp.Name() + "." + tag
			found[key] = true
			ft := f.Type
			if ft.Kind() == reflect.Pointer {
				ft = ft.Elem()
			}
			// A section (a struct of this package) is checked by its fields.
			section := ft.Kind() == reflect.Struct && ft.PkgPath() == tp.PkgPath()
			if !section && !inert[key] && !read[f.Name] {
				t.Errorf("%s (field %s) has no reader and no warning: read it, or add it to inertWarnings and inertKeys (ADR 0077, item 5)", key, f.Name)
			}
			walk(f.Type)
		}
	}
	walk(reflect.TypeFor[Config]())
	for k := range inert {
		if !found[k] {
			t.Errorf("inertKeys lists %s, which is not a YAML field reachable from Config", k)
		}
	}
}

// selectorNames returns the names selected (x.Name) in the non-test Go files
// under dirs, leaving out inert.go (it reads the inert fields to warn) and
// the body of ApplyDefaults (it only fills defaults in).
func selectorNames(t *testing.T, dirs ...string) map[string]bool {
	t.Helper()
	names := map[string]bool{}
	fset := token.NewFileSet()
	for _, dir := range dirs {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			if filepath.ToSlash(path) == "../../internal/config/inert.go" {
				return nil
			}
			f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			ast.Inspect(f, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.FuncDecl:
					if x.Name.Name == "ApplyDefaults" && strings.HasSuffix(filepath.ToSlash(path), "internal/config/load.go") {
						return false
					}
				case *ast.SelectorExpr:
					names[x.Sel.Name] = true
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return names
}
