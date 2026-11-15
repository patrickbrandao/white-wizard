package scenario

import "fmt"

// Fields accepted and not executed (ADR 0077, item 6).
//
// repeat and goto of a step and fallback of the scenario are decoded and
// nothing reads them: the engine is stateless and picks the step only from
// step_limit, expect, weight and on_no_match. They stay in the schema
// (removing a field breaks the YAML contract) and InertWarnings reports each
// one that is set, so `wwz validate`, the load from scenarios.dir and
// scenarios.files and POST /admin/scenarios say so instead of letting the
// operator test a flow that does not run as written.

// InertWarnings lists the fields of s that are set and not executed in this
// version, in the format of Report.Warnings.
func (s *Scenario) InertWarnings() []string {
	var w []string
	inert := func(field, why string) {
		w = append(w, fmt.Sprintf("scenario %q: %s is accepted but not executed in this version (%s)", s.Name, field, why))
	}
	if s.Fallback != "" {
		inert("fallback", "the fallback answer is the generation of the model")
	}
	for i := range s.Steps {
		st := &s.Steps[i]
		if st.Repeat != nil {
			inert(fmt.Sprintf("step %q repeat", st.ID), "the step is not repeated")
		}
		if st.Goto != "" {
			inert(fmt.Sprintf("step %q goto", st.ID), "the step order does not change")
		}
	}
	return w
}
