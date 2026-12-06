// Phase 2 characterization test for the ported tiering package — covers
// the key routing rules unchanged from v1.
package tiering

import "testing"

func TestResolveTieringAndEffort_OpusMapsToTieredModeAuto(t *testing.T) {
	req := map[string]interface{}{"model": "claude-opus-4-5", "thinking": map[string]interface{}{"type": "enabled"}}
	model, budget := ResolveTieringAndEffort(req, "main", "main")
	if model != "gemini-4-hydrogen-xhigh" || budget != -1 {
		t.Fatalf("expected opus with no explicit effort to map to Hydrogen tiered ModeAuto (-1), got model=%q budget=%d", model, budget)
	}
}

func TestResolveTieringAndEffort_FableMapsToFlashLiteModeAuto(t *testing.T) {
	req := map[string]interface{}{"model": "claude-fable-5-2", "thinking": map[string]interface{}{"type": "enabled"}}
	model, budget := ResolveTieringAndEffort(req, "main", "main")
	if model != "gemini-3.5-flash-lite" || budget != -1 {
		t.Fatalf("expected fable 5.2 with no explicit effort to map to gemini-3.5-flash-lite ModeAuto (-1), got model=%q budget=%d", model, budget)
	}
}

func TestResolveTieringAndEffort_HaikuIsZeroBudgetByDefault(t *testing.T) {
	req := map[string]interface{}{"model": "claude-haiku-4-5"}
	model, budget := ResolveTieringAndEffort(req, "main", "main")
	if model != "gemini-2.5-flash" || budget != 0 {
		t.Fatalf("expected haiku to map to gemini-2.5-flash with budget=0, got model=%q budget=%d", model, budget)
	}
}

func TestResolveTieringAndEffort_AuxiliaryRequestClassIsCheapTier(t *testing.T) {
	req := map[string]interface{}{"model": "claude-opus-4-5", "thinking": map[string]interface{}{"type": "enabled"}}
	model, budget := ResolveTieringAndEffort(req, "auxiliary", "main")
	if model != "gemini-4-hydrogen-low" || budget != 2048 {
		t.Fatalf("expected auxiliary opus request to downgrade to the cheap low tier, got model=%q budget=%d", model, budget)
	}
}

func TestResolveTieringAndEffort_LightweightSubagentIsCheapTier(t *testing.T) {
	req := map[string]interface{}{"model": "claude-opus-4-5", "thinking": map[string]interface{}{"type": "enabled"}}
	model, budget := ResolveTieringAndEffort(req, "subagent", "sub:Explore")
	if model != "gemini-4-hydrogen-low" || budget != 2048 {
		t.Fatalf("expected a known-lightweight subagent (sub:Explore) to get the cheap tier regardless of model, got model=%q budget=%d", model, budget)
	}
}

func TestResolveTieringAndEffort_ExplicitEffortLevels(t *testing.T) {
	cases := []struct {
		effort     string
		wantModel  string
		wantBudget int
	}{
		{"low", "gemini-3.5-flash-lite", 2048},
		{"medium", "gemini-3.5-flash-lite", 8192},
		{"high", "gemini-3.5-flash-lite", 16384},
		{"none", "gemini-3.5-flash-lite", 0},
	}
	for _, c := range cases {
		// claude-sonnet-4-6 (unlike -4-5) is in the native-3P-preserved
		// allowlist and is deliberately left unmapped — use a model that
		// actually falls into the sonnet->gemini-3.5-flash-lite mapping branch.
		req := map[string]interface{}{
			"model":         "claude-sonnet-4-5",
			"thinking":      map[string]interface{}{"type": "enabled"},
			"output_config": map[string]interface{}{"effort": c.effort},
		}
		model, budget := ResolveTieringAndEffort(req, "main", "main")
		if model != c.wantModel || budget != c.wantBudget {
			t.Errorf("effort=%q: got model=%q budget=%d, want model=%q budget=%d", c.effort, model, budget, c.wantModel, c.wantBudget)
		}
	}
}

func TestResolveTieringAndEffort_OpusLowEffortUsesHydrogenLow(t *testing.T) {
	req := map[string]interface{}{
		"model":         "claude-opus-4-5",
		"thinking":      map[string]interface{}{"type": "enabled"},
		"output_config": map[string]interface{}{"effort": "low"},
	}
	model, budget := ResolveTieringAndEffort(req, "main", "main")
	if model != "gemini-4-hydrogen-low" || budget != 2048 {
		t.Fatalf("expected opus on low effort to map to gemini-4-hydrogen-low (2048), got model=%q budget=%d", model, budget)
	}
}

func TestResolveTieringAndEffort_EmptyModelFallsThroughSafely(t *testing.T) {
	req := map[string]interface{}{"model": ""}
	model, _ := ResolveTieringAndEffort(req, "main", "main")
	if model != "" {
		t.Fatalf("an empty input model must stay empty (not forced into a fallback tier), got %q", model)
	}
}

func TestResolveTieringAndEffort_AnthropicThinkingObjectDisabled(t *testing.T) {
	req := map[string]interface{}{
		"model":    "claude-sonnet-4-6",
		"thinking": map[string]interface{}{"type": "disabled"},
	}
	_, budget := ResolveTieringAndEffort(req, "main", "main")
	if budget != 0 {
		t.Fatalf("a standard Anthropic thinking.type=disabled must force budget=0, got %d", budget)
	}
}

func TestResolveTieringAndEffort_AnthropicThinkingObjectDisabled_OverridesEffort(t *testing.T) {
	req := map[string]interface{}{
		"model":         "claude-sonnet-4-6",
		"output_config": map[string]interface{}{"effort": "high"},
		"thinking":      map[string]interface{}{"type": "disabled"},
	}
	_, budget := ResolveTieringAndEffort(req, "main", "main")
	if budget != 0 {
		t.Fatalf("thinking.type=disabled must override effort and force budget=0, got %d", budget)
	}
}

func TestResolveTieringAndEffort_AnthropicThinkingExplicitBudget_OverridesEffort(t *testing.T) {
	req := map[string]interface{}{
		"model":         "claude-opus-4-5",
		"output_config": map[string]interface{}{"effort": "low"},
		"thinking":      map[string]interface{}{"type": "enabled", "budget_tokens": float64(4096)},
	}
	_, budget := ResolveTieringAndEffort(req, "main", "main")
	if budget != 4096 {
		t.Fatalf("explicit thinking budget must override effort and force budget=4096, got %d", budget)
	}
}

func TestResolveTieringAndEffort_AnthropicThinkingBudgetTokensZero(t *testing.T) {
	req := map[string]interface{}{
		"model":         "claude-opus-4-5",
		"output_config": map[string]interface{}{"effort": "high"},
		"thinking":      map[string]interface{}{"type": "enabled", "budget_tokens": float64(0)},
	}
	_, budget := ResolveTieringAndEffort(req, "main", "main")
	if budget != 0 {
		t.Fatalf("budget_tokens=0 must force budget=0, got %d", budget)
	}

	req2 := map[string]interface{}{
		"model":         "claude-opus-4-5",
		"output_config": map[string]interface{}{"effort": "high"},
		"thinking":      map[string]interface{}{"budget_tokens": float64(0)},
	}
	_, budget2 := ResolveTieringAndEffort(req2, "main", "main")
	if budget2 != 0 {
		t.Fatalf("budget_tokens=0 without type must force budget=0, got %d", budget2)
	}
}

func TestResolveTieringAndEffort_BareModelAlias(t *testing.T) {
	req := map[string]interface{}{"model": "opus"}
	model, _ := ResolveTieringAndEffort(req, "main", "main")
	if model != "gemini-4-hydrogen-xhigh" {
		t.Fatalf("the bare alias 'opus' (no claude- prefix) must map the same as claude-opus-*, got %q", model)
	}
	fableReq := map[string]interface{}{"model": "fable"}
	fableModel, _ := ResolveTieringAndEffort(fableReq, "main", "main")
	if fableModel != "gemini-3.5-flash-lite" {
		t.Fatalf("the bare alias 'fable' must map to gemini-3.5-flash-lite, got %q", fableModel)
	}
}

func TestResolveTieringAndEffort_OpusMaxEffort(t *testing.T) {
	cases := map[string]struct {
		wantModel  string
		wantBudget int
	}{
		"max":       {"gemini-4-hydrogen-tiered-xhigh", maxThinkingBudget},
		"xhigh":     {"gemini-4-hydrogen-xhigh", -1},
		"ultracode": {"gemini-4-hydrogen-xhigh", -1},
	}
	for effort, want := range cases {
		req := map[string]interface{}{
			"model":         "claude-opus-4-5",
			"thinking":      map[string]interface{}{"type": "enabled"},
			"output_config": map[string]interface{}{"effort": effort},
		}
		model, budget := ResolveTieringAndEffort(req, "main", "main")
		if model != want.wantModel || budget != want.wantBudget {
			t.Fatalf("expected opus with %q effort to map to %s (%d), got model=%q budget=%d", effort, want.wantModel, want.wantBudget, model, budget)
		}
	}
}

func TestResolveTieringAndEffort_NoThinkingFieldMeansZeroBudget(t *testing.T) {
	for _, m := range []string{"claude-opus-4-5", "claude-sonnet-4-5", "claude-haiku-4-5", "opus"} {
		for _, class := range []string{"main", "subagent", "auxiliary"} {
			for _, effort := range []string{"", "low", "high", "max"} {
				req := map[string]interface{}{"model": m}
				if effort != "" {
					req["output_config"] = map[string]interface{}{"effort": effort}
				}
				if _, budget := ResolveTieringAndEffort(req, class, "main"); budget != 0 {
					t.Errorf("model=%s class=%s effort=%q: no thinking field must give budget 0, got %d", m, class, effort, budget)
				}
			}
		}
	}
}

// TestResolveTieringAndEffort_AuxiliaryForcesLowThinkingEvenWithoutAThinkingField
// proves the one deliberate exception to the rule above: a live traffic
// capture (captures_live_2026-12-06 in the agyCli reference) showed the
// real client's own title/summary generator (requestType "checkpoint")
// sends thinkingConfig {includeThoughts:true, thinkingLevel:"LOW"}
// unconditionally, even though Claude Code's own auxiliary title/summary
// calls never set a "thinking" field at all — but ONLY when the caller
// (translate.go) confirms the real system prompt actually matched a
// title/summary marker (SetAuxiliaryTitleMarker), never for "auxiliary"
// classified purely by the generic maxTokens<=64 heuristic (see the
// previous test): that one has no capture evidence behind it at all.
func TestResolveTieringAndEffort_AuxiliaryForcesLowThinkingEvenWithoutAThinkingField(t *testing.T) {
	for _, m := range []string{"claude-opus-4-5", "claude-sonnet-4-5", "claude-haiku-4-5", "opus"} {
		for _, effort := range []string{"", "low", "high", "max"} {
			req := map[string]interface{}{"model": m}
			if effort != "" {
				req["output_config"] = map[string]interface{}{"effort": effort}
			}
			SetAuxiliaryTitleMarker(req, true)
			if _, budget := ResolveTieringAndEffort(req, "auxiliary", "main"); budget != 2048 {
				t.Errorf("model=%s class=auxiliary effort=%q: title-marker-confirmed auxiliary must force the cheap 2048 budget, got %d", m, effort, budget)
			}
		}
	}
}

func TestResolveTieringAndEffort_AdaptiveIsModeAutoExceptCheap(t *testing.T) {
	th := map[string]interface{}{"type": "adaptive"}
	_, b := ResolveTieringAndEffort(map[string]interface{}{"model": "claude-opus-4-5", "thinking": th}, "main", "main")
	if b != -1 {
		t.Fatalf("adaptive on main opus: want -1, got %d", b)
	}
	_, b = ResolveTieringAndEffort(map[string]interface{}{"model": "claude-opus-4-5", "thinking": th}, "auxiliary", "main")
	if b != 2048 {
		t.Fatalf("adaptive on auxiliary must stay cheap (2048), got %d", b)
	}
	_, b = ResolveTieringAndEffort(map[string]interface{}{"model": "claude-haiku-4-5", "thinking": th}, "main", "main")
	if b != 0 {
		t.Fatalf("adaptive on haiku must not escalate to ModeAuto, got %d", b)
	}
}

func TestResolveTieringAndEffort_AuxiliaryExplicitBudgetCapped(t *testing.T) {
	req := map[string]interface{}{
		"model":    "claude-opus-4-5",
		"thinking": map[string]interface{}{"type": "enabled", "budget_tokens": float64(16000)},
	}
	if _, b := ResolveTieringAndEffort(req, "auxiliary", "main"); b != 2048 {
		t.Fatalf("auxiliary budget must be capped at 2048, got %d", b)
	}
}
