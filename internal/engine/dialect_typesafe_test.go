package engine_test

import (
	"testing"

	"github.com/patrickbrandao/white-wizard/internal/config"
	"github.com/patrickbrandao/white-wizard/internal/driver"
	"github.com/patrickbrandao/white-wizard/internal/engine"
)

// TestDialectOfRouteKinds: each inference route kind has one wire dialect
// (ADR 0048); TypeSafe's systemone is its own (ADR 0078).
func TestDialectOfRouteKinds(t *testing.T) {
	for kind, want := range map[driver.Kind]string{
		driver.KindChat:        config.DialectOpenAI,
		driver.KindResponses:   config.DialectOpenAI,
		driver.KindMessages:    config.DialectAnthropic,
		driver.KindCountTokens: config.DialectAnthropic,
		driver.KindGenerate:    config.DialectGemini,
		driver.KindSystemOne:   config.DialectTypeSafe,
	} {
		if got := engine.Dialect(kind); got != want {
			t.Errorf("Dialect(%s) = %q, want %q", kind, got, want)
		}
	}
	// A model without protocols, or with "*", speaks every dialect.
	for _, m := range []*config.ModelConfig{{}, {Protocols: []string{"*"}}} {
		if !m.Speaks(config.DialectTypeSafe) {
			t.Errorf("protocols %v must speak typesafe", m.Protocols)
		}
	}
	if (&config.ModelConfig{Protocols: []string{config.DialectOpenAI}}).Speaks(config.DialectTypeSafe) {
		t.Error("an openai-only model must not speak typesafe")
	}
}
