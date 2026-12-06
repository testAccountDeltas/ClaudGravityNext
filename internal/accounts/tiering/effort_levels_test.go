package tiering

import "testing"

// low / medium / high are fixed budgets; only xhigh+ (and no effort at all)
// lets the model size its own thinking. This must hold for every model class
// and for both ways a client asks for thinking: Claude Code sends
// thinking {type: adaptive} together with output_config.effort.
func TestResolveTieringAndEffort_EffortLevelsAreFixedBudgetsExceptXhigh(t *testing.T) {
	type want struct {
		model  string
		budget int
	}
	// Hydrogen's xhigh/ultracode/no-effort cases use the bare
	// "-xhigh" model (not "-tiered-xhigh"), confirmed against a live
	// traffic capture (captures_live_2026-12-06 in the agyCli reference):
	// the real client never uses ModeAuto for this specific model, only
	// a fixed numeric thinkingLevel (handled in translate/generation.go).
	// "max" is unconfirmed and keeps the model + explicit budget.
	// gemini-3.8-flash is retired: a 225-call live capture never sent it,
	// and the gateway's own live Google catalog confirms -low/-medium/
	// -high variants of it never existed at all (only the bare
	// "-tiered" form was ever real). sonnet/fable now route to the bare,
	// non-tiered gemini-3.5-flash-lite for every tier (subtier.go's
	// bareOnly): the model name never changes, only the budget below.
	cases := map[string]map[string]want{
		"opus": {
			"low":       {"gemini-4-hydrogen-low", 2048},
			"medium":    {"gemini-4-hydrogen-medium", 8192},
			"high":      {"gemini-4-hydrogen-high", 16384},
			"xhigh":     {"gemini-4-hydrogen-xhigh", -1},
			"max":       {"gemini-4-hydrogen-tiered-xhigh", 65535},
			"ultracode": {"gemini-4-hydrogen-xhigh", -1},
			"":          {"gemini-4-hydrogen-xhigh", -1},
		},
		"claude-fable-5-2": {
			"low":       {"gemini-3.5-flash-lite", 2048},
			"medium":    {"gemini-3.5-flash-lite", 8192},
			"high":      {"gemini-3.5-flash-lite", 16384},
			"xhigh":     {"gemini-3.5-flash-lite", -1},
			"max":       {"gemini-3.5-flash-lite", 65535},
			"ultracode": {"gemini-3.5-flash-lite", -1},
			"":          {"gemini-3.5-flash-lite", -1},
		},
		"sonnet": {
			"low":    {"gemini-3.5-flash-lite", 2048},
			"medium": {"gemini-3.5-flash-lite", 8192},
			"high":   {"gemini-3.5-flash-lite", 16384},
			"xhigh":  {"gemini-3.5-flash-lite", -1},
			"max":    {"gemini-3.5-flash-lite", 65535},
			"":       {"gemini-3.5-flash-lite", -1},
		},
	}
	thinking := map[string]map[string]interface{}{
		"adaptive": {"type": "adaptive"},
		"enabled":  {"type": "enabled"},
	}
	for fam, byEffort := range cases {
		for effort, w := range byEffort {
			for kind, th := range thinking {
				req := map[string]interface{}{"model": fam, "thinking": th}
				if effort != "" {
					req["output_config"] = map[string]interface{}{"effort": effort}
				}
				model, budget := ResolveTieringAndEffort(req, "main", "main")
				wantBudget := w.budget
				if effort == "" && kind == "adaptive" {
					wantBudget = -1 // adaptive with no effort: the model decides
				}
				if model != w.model || budget != wantBudget {
					t.Errorf("%s effort=%q thinking=%s: got (%s, %d), want (%s, %d)", fam, effort, kind, model, budget, w.model, wantBudget)
				}
			}
		}
	}
}

// A client's explicit budget_tokens still wins over the effort tier.
func TestResolveTieringAndEffort_ExplicitBudgetBeatsEffort(t *testing.T) {
	req := map[string]interface{}{
		"model":         "opus",
		"thinking":      map[string]interface{}{"type": "enabled", "budget_tokens": float64(3000)},
		"output_config": map[string]interface{}{"effort": "xhigh"},
	}
	if _, b := ResolveTieringAndEffort(req, "main", "main"); b != 3000 {
		t.Fatalf("explicit budget_tokens must win: %d", b)
	}
}
