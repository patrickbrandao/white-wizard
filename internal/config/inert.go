package config

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Keys accepted and without effect (ADR 0077, item 5).
//
// The YAML is strict, so an accepted key reads as a working one. The keys
// below are decoded and nothing reads them: the feature is not implemented
// in this version. They stay in the schema (removing a key breaks the YAML
// contract) and Warnings reports each one that holds a value other than its
// default, so `wwz validate`, the boot and the reload say so instead of
// letting the operator test without the condition they thought was on.
//
// A new YAML field needs a reader or an entry here:
// TestEveryYAMLFieldIsReadOrWarned fails otherwise.

// LadderActions are the values of abuse.ladder[].action: warn does nothing
// (a rung that only counts), throttle, suspend and block suspend the entity
// for duration (1 minute when absent) and ban bans it.
var LadderActions = []string{"warn", "throttle", "suspend", "block", "ban"}

// validateLadder refuses an action outside LadderActions: the escalation
// would skip the rung in silence.
func (a AbuseConfig) validateLadder() error {
	for i, st := range a.Ladder {
		if !slices.Contains(LadderActions, st.Action) {
			return fmt.Errorf("config: abuse.ladder[%d].action must be one of %s, got %q", i, strings.Join(LadderActions, ", "), st.Action)
		}
	}
	return nil
}

// inertWarning is the warning of a key that is accepted and not read; why
// says what happens instead, when that helps.
func inertWarning(path, why string) string {
	w := "config: " + path + " is accepted but has no effect in this version"
	if why != "" {
		w += " (" + why + ")"
	}
	return w
}

// inertWarnings lists the keys without effect that hold a value other than
// their default, in the root sections, the abuse ladder, the limits of
// every level and the profiles, named and inline.
func (c *Config) inertWarnings() []string {
	var w []string
	inert := func(set bool, path, why string) {
		if set {
			w = append(w, inertWarning(path, why))
		}
	}
	inert(len(c.Geo.BlockedCIDRs) > 0, "geo.blocked_cidrs", "geo blocking is not implemented")
	inert(len(c.Vars) > 0, "vars", "templates read the vars of the scenario")
	inert(c.Abuse.StrikeInvalidKey != nil, "abuse.strike_invalid_key", "only strike_429 produces strikes")
	inert(c.Abuse.SharedKeyIPs != 0, "abuse.shared_key_ips", "only strike_429 produces strikes")
	for i, st := range c.Abuse.Ladder {
		if st.Action == "throttle" {
			// Not the generic text: the rung does act, as something else.
			w = append(w, fmt.Sprintf("config: abuse.ladder[%d]: action throttle suspends the entity for duration, like suspend, in this version; pct is accepted but has no effect", i))
			continue
		}
		inert(st.Pct != 0, fmt.Sprintf("abuse.ladder[%d].pct", i), "the step only uses action and duration")
		if st.Action == "warn" || st.Action == "ban" {
			inert(st.Duration != 0, fmt.Sprintf("abuse.ladder[%d].duration", i), "action "+st.Action+" has no duration")
		}
	}
	inert(c.Scenarios.ConversationID != "" && c.Scenarios.ConversationID != "header", "scenarios.conversation_id",
		"the conversation is always the x-wwz-conversation-id header (or an alias) and, without it, a hash of the model, the first user message and the system prompt")
	inert(c.Scenarios.OnNoMatch != "" && c.Scenarios.OnNoMatch != "fallback", "scenarios.on_no_match", "each scenario has its own on_no_match")
	inert(c.Metrics.Enabled != nil && !*c.Metrics.Enabled, "metrics.enabled", "the metrics are always collected and served")
	inert(c.Logging.Sample != 0 && c.Logging.Sample != 1, "logging.sample", "log sampling is not implemented")
	inert(c.Logging.HTTP, "logging.http", "")

	const maxQueue = "on_limit: queue has no queue size; the queue of a model is latency.max_queue"
	for _, name := range slices.Sorted(maps.Keys(c.Tiers)) {
		inert(c.Tiers[name].Limits.MaxQueue != 0, "tiers."+name+".limits.max_queue", maxQueue)
	}
	for i, a := range c.Accounts {
		inert(a.Limits != nil && a.Limits.MaxQueue != 0, fmt.Sprintf("accounts[%d].limits.max_queue", i), maxQueue)
	}
	for i, p := range c.Projects {
		inert(p.Limits != nil && p.Limits.MaxQueue != 0, fmt.Sprintf("projects[%d].limits.max_queue", i), maxQueue)
	}
	for i, k := range c.Keys {
		inert(k.Limits != nil && k.Limits.MaxQueue != 0, fmt.Sprintf("keys[%d].limits.max_queue", i), maxQueue)
	}

	latency := func(path string, p LatencyProfile) {
		inert(p.QueueTimeout != 0, path+".queue_timeout", "the queue of a model has no timeout")
	}
	errs := func(path string, p ErrorProfile) {
		inert(p.Moderation != nil && p.Moderation.Category != "", path+".moderation.category", "")
	}
	generation := func(path string, g GenerationProfile) {
		inert(g.ReasoningField != "", path+".reasoning_field",
			"the reasoning format comes from drivers[].options.reasoning_field; the value is only checked against the drivers")
		inert(g.InterleavedThinking, path+".interleaved_thinking", "interleaved thinking is not implemented")
		inert(g.ToolCalls != nil && g.ToolCalls.SkipValidation, path+".tool_calls.skip_validation", "")
	}
	for _, name := range slices.Sorted(maps.Keys(c.Profiles.Latency)) {
		latency("profiles.latency."+name, c.Profiles.Latency[name])
	}
	for _, name := range slices.Sorted(maps.Keys(c.Profiles.Errors)) {
		errs("profiles.errors."+name, c.Profiles.Errors[name])
	}
	for _, name := range slices.Sorted(maps.Keys(c.Profiles.Generation)) {
		generation("profiles.generation."+name, c.Profiles.Generation[name])
	}
	// An inline profile that does not decode already failed Validate.
	for i := range c.Models {
		m := &c.Models[i]
		if isInline(m.Latency) {
			if p, err := c.LatencyFor(m); err == nil {
				latency(fmt.Sprintf("models[%s].latency", m.ID), p)
			}
		}
		if isInline(m.Errors) {
			if p, err := c.ErrorsFor(m); err == nil {
				errs(fmt.Sprintf("models[%s].errors", m.ID), p)
			}
		}
		if isInline(m.Generation) {
			if g, err := c.GenerationFor(m); err == nil {
				generation(fmt.Sprintf("models[%s].generation", m.ID), g)
			}
		}
	}
	return w
}
