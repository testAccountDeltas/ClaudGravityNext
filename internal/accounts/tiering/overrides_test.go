package tiering

import "testing"

func TestFamilyOverride_SonnetToNative(t *testing.T) {
	t.Cleanup(func() { SetFamilyOverrides(nil) })
	req := func() map[string]interface{} { return map[string]interface{}{"model": "claude-sonnet-4-5"} }
	if m, _ := ResolveTieringAndEffort(req(), "main", ""); m != "gemini-3.5-flash-lite" {
		t.Fatalf("default sonnet must stay on Gemini, got %s", m)
	}
	if sk := SetFamilyOverrides(map[string]string{"sonnet": "claude-sonnet-4-6", "opus": "nonsense", "x": "claude-sonnet-4-6"}); len(sk) != 2 {
		t.Fatalf("expected 2 skipped entries, got %v", sk)
	}
	if m, _ := ResolveTieringAndEffort(req(), "main", ""); m != "claude-sonnet-4-6" {
		t.Fatalf("sonnet override not applied, got %s", m)
	}
	opus := map[string]interface{}{"model": "claude-opus-4-5"}
	if m, _ := ResolveTieringAndEffort(opus, "main", ""); m != "gemini-4-hydrogen-xhigh" {
		t.Fatalf("opus must stay on Gemini 4 Hydrogen, got %s", m)
	}
}

func TestFamilyOverride_Claude55AndAutoAndDynamicCatalog(t *testing.T) {
	t.Cleanup(func() {
		SetFamilyOverrides(nil)
		SetCatalogModelChecker(nil)
		SetAutoNativeResolver(nil)
	})

	// Without overrides, claude-sonnet-5-5 and claude-opus-5-5 still route to Gemini.
	if m, _ := ResolveTieringAndEffort(map[string]interface{}{"model": "claude-sonnet-5-5"}, "main", ""); m != "gemini-3.5-flash-lite" {
		t.Fatalf("default claude-sonnet-5-5 must map to gemini-3.5-flash-lite, got %s", m)
	}
	if m, _ := ResolveTieringAndEffort(map[string]interface{}{"model": "claude-opus-5-5"}, "main", ""); m != "gemini-4-hydrogen-xhigh" {
		t.Fatalf("default claude-opus-5-5 must map to gemini-4-hydrogen-xhigh, got %s", m)
	}

	// Explicit Claude 5.5 overrides work.
	if sk := SetFamilyOverrides(map[string]string{"sonnet": "claude-sonnet-5-5", "opus": "claude-opus-5-5"}); len(sk) != 0 {
		t.Fatalf("unexpected skipped entries: %v", sk)
	}
	if m, _ := ResolveTieringAndEffort(map[string]interface{}{"model": "claude-sonnet-5-5"}, "main", ""); m != "claude-sonnet-5-5" {
		t.Fatalf("sonnet override failed, got %s", m)
	}
	if m, _ := ResolveTieringAndEffort(map[string]interface{}{"model": "claude-opus-5-5"}, "main", ""); m != "claude-opus-5-5" {
		t.Fatalf("opus override failed, got %s", m)
	}
	if !WillRouteToNative3P("claude-sonnet-5-5") || !WillRouteToNative3P("sonnet") {
		t.Fatal("WillRouteToNative3P must report true when family override is active")
	}
	if !IsNative3PUpstream("claude-sonnet-5-5") || !IsNative3PUpstream("claude-opus-5-5") || IsNative3PUpstream("gemini-4-hydrogen-tiered-xhigh") {
		t.Fatal("IsNative3PUpstream mismatch")
	}

	// "auto" resolves dynamically and falls back to Gemini when no native model is available.
	SetAutoNativeResolver(func(fam string) string {
		if fam == "sonnet" {
			return "claude-sonnet-5-5"
		}
		return ""
	})
	if sk := SetFamilyOverrides(map[string]string{"sonnet": "auto", "opus": "auto"}); len(sk) != 0 {
		t.Fatalf("auto overrides unexpectedly skipped: %v", sk)
	}
	if m, _ := ResolveTieringAndEffort(map[string]interface{}{"model": "sonnet"}, "main", ""); m != "claude-sonnet-5-5" {
		t.Fatalf("auto sonnet should resolve to claude-sonnet-5-5, got %s", m)
	}
	if m, _ := ResolveTieringAndEffort(map[string]interface{}{"model": "opus"}, "main", ""); m != "gemini-4-hydrogen-xhigh" {
		t.Fatalf("auto opus with no catalog model must fall back to Gemini, got %s", m)
	}

	// When catalog is loaded, unknown models are rejected and live catalog models are accepted.
	SetCatalogLoadedChecker(func() bool { return true })
	SetCatalogModelChecker(func(id string) bool { return id == "claude-sonnet-6-0" })
	t.Cleanup(func() { SetCatalogLoadedChecker(nil) })

	if sk := SetFamilyOverrides(map[string]string{"sonnet": "claude-sonnet-4-6"}); len(sk) != 1 {
		t.Fatalf("expected model absent from loaded catalog to be skipped, got %v", sk)
	}
	if sk := SetFamilyOverrides(map[string]string{"sonnet": "claude-sonnet-6-0"}); len(sk) != 0 {
		t.Fatalf("expected live catalog model to be accepted, skipped=%v", sk)
	}
	if m, _ := ResolveTieringAndEffort(map[string]interface{}{"model": "sonnet"}, "main", ""); m != "claude-sonnet-6-0" {
		t.Fatalf("catalog override failed, got %s", m)
	}

	// Simulate startup before catalog loads, then ReapplyRawOverrides once loaded.
	SetCatalogLoadedChecker(func() bool { return false })
	SetCatalogModelChecker(nil)
	if sk := SetFamilyOverrides(map[string]string{"sonnet": "claude-sonnet-7-0"}); len(sk) != 0 {
		t.Fatalf("pre-catalog plausible id should be held pending verification, got skipped=%v", sk)
	}
	SetCatalogLoadedChecker(func() bool { return true })
	SetCatalogModelChecker(func(id string) bool { return id == "claude-sonnet-7-0" })
	if sk := ReapplyRawOverrides(); len(sk) != 0 {
		t.Fatalf("expected ReapplyRawOverrides to accept catalog model, skipped=%v", sk)
	}
	if m, _ := ResolveTieringAndEffort(map[string]interface{}{"model": "sonnet"}, "main", ""); m != "claude-sonnet-7-0" {
		t.Fatalf("reapplied catalog model failed, got %s", m)
	}

	// Grouping override: setting sonnet -> "gemini-4-hydrogen" scales sub-tiers by effort.
	SetCatalogModelChecker(func(id string) bool { return id == "gemini-4-hydrogen" })
	if sk := SetFamilyOverrides(map[string]string{"sonnet": "gemini-4-hydrogen"}); len(sk) != 0 {
		t.Fatalf("expected gemini-4-hydrogen family override to be accepted, skipped=%v", sk)
	}
	if m, b := ResolveTieringAndEffort(map[string]interface{}{
		"model":         "sonnet",
		"thinking":      map[string]interface{}{"type": "adaptive"},
		"output_config": map[string]interface{}{"effort": "low"},
	}, "main", ""); m != "gemini-4-hydrogen-low" || b != 2048 {
		t.Fatalf("expected gemini-4-hydrogen-low (2048) for low effort, got (%s, %d)", m, b)
	}
	if m, b := ResolveTieringAndEffort(map[string]interface{}{
		"model":         "sonnet",
		"thinking":      map[string]interface{}{"type": "adaptive"},
		"output_config": map[string]interface{}{"effort": "xhigh"},
	}, "main", ""); m != "gemini-4-hydrogen-xhigh" || b != -1 {
		t.Fatalf("expected gemini-4-hydrogen-xhigh (-1) for xhigh effort, got (%s, %d)", m, b)
	}

	// Fable override routes claude-fable-* through the chosen family override.
	if sk := SetFamilyOverrides(map[string]string{"fable": "gemini-4-hydrogen"}); len(sk) != 0 {
		t.Fatalf("expected fable override to be accepted, skipped=%v", sk)
	}
	if m, b := ResolveTieringAndEffort(map[string]interface{}{
		"model":         "claude-fable-5-2",
		"thinking":      map[string]interface{}{"type": "adaptive"},
		"output_config": map[string]interface{}{"effort": "high"},
	}, "main", ""); m != "gemini-4-hydrogen-high" || b != 16384 {
		t.Fatalf("expected fable->gemini-4-hydrogen-high (16384), got (%s, %d)", m, b)
	}
}

// TestSubTierFallbackToLiveTieredModelWhenSubTiersAbsent proves
// pickAvailableTierModel's catalog fallback: when a family's suffixed
// sub-tier model (gemini-4-hydrogen-low/-high) is absent from the live
// catalog, resolution falls back to the family's unified tiered model
// instead of requesting an id Google doesn't serve. sonnet/fable's
// family (gemini-3.5-flash-lite) is bareOnly and never produces a
// suffixed name to begin with, so this fallback no longer applies to
// them — hydrogen (opus) is the only family left where it's exercised.
func TestSubTierFallbackToLiveTieredModelWhenSubTiersAbsent(t *testing.T) {
	t.Cleanup(func() {
		SetFamilyOverrides(nil)
		SetCatalogLoadedChecker(nil)
		SetExactCatalogModelChecker(nil)
	})

	SetCatalogLoadedChecker(func() bool { return true })
	SetExactCatalogModelChecker(func(id string) bool {
		return id == "gemini-4-hydrogen-tiered-xhigh"
	})

	for _, tc := range []struct {
		model      string
		effort     string
		wantBudget int
	}{
		{"claude-opus-4-5", "low", 2048},
		{"claude-opus-4-5", "medium", 8192},
		{"claude-opus-4-5", "high", 16384},
		{"claude-opus-4-5", "xhigh", -1},
	} {
		req := map[string]interface{}{
			"model":    tc.model,
			"thinking": map[string]interface{}{"type": "enabled"},
		}
		if tc.effort != "" {
			req["output_config"] = map[string]interface{}{"effort": tc.effort}
		}
		m, b := ResolveTieringAndEffort(req, "main", "")
		if m != "gemini-4-hydrogen-tiered-xhigh" || b != tc.wantBudget {
			t.Errorf("%s effort=%q: got (%s, %d), want (gemini-4-hydrogen-tiered-xhigh, %d)", tc.model, tc.effort, m, b, tc.wantBudget)
		}
	}
}

func TestHaikuPrefersCanonical35FlashLiteWhenInCatalog(t *testing.T) {
	t.Cleanup(func() {
		SetFamilyOverrides(nil)
		SetCatalogLoadedChecker(nil)
		SetExactCatalogModelChecker(nil)
	})

	SetCatalogLoadedChecker(func() bool { return true })
	SetExactCatalogModelChecker(func(id string) bool {
		return id == "gemini-3.5-flash-lite" || id == "gemini-2.5-flash-lite"
	})

	req := map[string]interface{}{
		"model":    "claude-haiku-5-5",
		"thinking": map[string]interface{}{"type": "adaptive"},
	}
	if m, b := ResolveTieringAndEffort(req, "main", ""); m != "gemini-3.5-flash-lite" || b != 0 {
		t.Fatalf("expected gemini-3.5-flash-lite with budget=0, got (%s, %d)", m, b)
	}

	reqMax := map[string]interface{}{
		"model":         "claude-haiku-5-5",
		"thinking":      map[string]interface{}{"type": "adaptive"},
		"output_config": map[string]interface{}{"effort": "max"},
	}
	if m, b := ResolveTieringAndEffort(reqMax, "main", ""); m != "gemini-3.5-flash-lite" || b != -1 {
		t.Fatalf("expected gemini-3.5-flash-lite with budget=-1 on max effort, got (%s, %d)", m, b)
	}
}
