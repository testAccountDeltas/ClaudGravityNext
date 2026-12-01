// Part of the tiering package. By default every Claude family alias is served
// by a Gemini model. An operator can point a family (sonnet, opus, fable,
// haiku) at any enabled model discovered in the live CloudCode catalog (or
// "auto" to pick the newest enabled native Claude model in the live catalog),
// via server.model_overrides in config.json or the dashboard.
package tiering

import (
	"strings"
	"sync"
)

// NativeModels are the legacy third-party models the gateway passes through as-is
// even when model_overrides is empty. Current Claude 5.5 models (claude-sonnet-5-5,
// claude-opus-5-5) are NOT listed here because claude.exe sends those exact IDs
// for normal Gemini-routed sessions by default — use model_overrides to opt a
// family into native passthrough.
var NativeModels = []string{"claude-sonnet-4-6", "claude-opus-4-6-thinking", "gpt-oss-120b-medium"}

// IsNativeModel reports whether id is one of NativeModels (unconditional 3P passthrough).
func IsNativeModel(id string) bool {
	for _, m := range NativeModels {
		if id == m {
			return true
		}
	}
	return false
}

// IsNative3PUpstream reports whether a post-tiering resolved model name targets
// a native third-party (Claude/GPT) upstream model rather than Gemini.
func IsNative3PUpstream(id string) bool {
	n := strings.ToLower(strings.TrimSpace(id))
	if n == "" {
		return false
	}
	if IsNativeModel(n) {
		return true
	}
	return strings.HasPrefix(n, "claude-") || strings.HasPrefix(n, "gpt-")
}

var (
	overridesMu         sync.RWMutex
	overrides           = map[string]string{}
	rawOverrides        = map[string]string{}
	catalogModelChecker func(id string) bool
	exactCatalogChecker func(id string) bool
	catalogLoadedCheck  func() bool
	autoNativeResolver  func(family string) string
)

// SetCatalogModelChecker installs a callback that reports whether a model ID is
// currently enabled in the live ModelCatalog (kept as a hook so tiering stays
// decoupled from internal/accounts).
func SetCatalogModelChecker(fn func(id string) bool) {
	overridesMu.Lock()
	catalogModelChecker = fn
	overridesMu.Unlock()
}

// SetExactCatalogModelChecker installs a callback that reports whether an exact
// upstream model ID (not a grouped family name) is enabled in the live catalog.
func SetExactCatalogModelChecker(fn func(id string) bool) {
	overridesMu.Lock()
	exactCatalogChecker = fn
	overridesMu.Unlock()
}

func isLiveCatalogLoaded() bool {
	overridesMu.RLock()
	loadedFn := catalogLoadedCheck
	exactFn := exactCatalogChecker
	overridesMu.RUnlock()
	return loadedFn != nil && loadedFn() && exactFn != nil
}

func isExactModelInCatalog(id string) bool {
	overridesMu.RLock()
	exactFn := exactCatalogChecker
	overridesMu.RUnlock()
	return exactFn != nil && exactFn(id)
}

// SetCatalogLoadedChecker installs a callback reporting whether the live
// catalog has completed at least one fetch.
func SetCatalogLoadedChecker(fn func() bool) {
	overridesMu.Lock()
	catalogLoadedCheck = fn
	overridesMu.Unlock()
}

// SetAutoNativeResolver installs a callback that resolves "auto" for a family
// ("sonnet", "opus", "haiku") to the newest enabled native model in the live
// catalog, or "" to fall back to Gemini.
func SetAutoNativeResolver(fn func(family string) string) {
	overridesMu.Lock()
	autoNativeResolver = fn
	overridesMu.Unlock()
}

func looksLikeUpstreamModelID(id string) bool {
	l := strings.ToLower(id)
	return strings.HasPrefix(l, "claude-") || strings.HasPrefix(l, "gemini-") || strings.HasPrefix(l, "gpt-")
}

// IsValidOverrideTarget reports whether target is valid for server.model_overrides:
//   - "auto" is always valid.
//   - When the live gateway catalog is loaded, target must be an enabled model
//     in the live catalog (checked dynamically via catalogModelChecker).
//   - Before the catalog has loaded (startup / unit tests without a catalog),
//     known legacy NativeModels or plausible upstream IDs (claude-*/gemini-*/gpt-*)
//     are accepted and re-validated via ReapplyRawOverrides once the catalog loads.
func IsValidOverrideTarget(target string) bool {
	if target == "" {
		return false
	}
	if strings.EqualFold(target, "auto") {
		return true
	}
	overridesMu.RLock()
	chk := catalogModelChecker
	loadedFn := catalogLoadedCheck
	overridesMu.RUnlock()

	if loadedFn != nil && loadedFn() && chk != nil {
		return chk(target)
	}
	if chk != nil && chk(target) {
		return true
	}
	return IsNativeModel(target) || looksLikeUpstreamModelID(target)
}

// SetFamilyOverrides installs the family -> target map. Unknown families and
// invalid targets are ignored (returned as skipped) so a typo in the
// configuration can never route traffic to a nonexistent model.
func SetFamilyOverrides(m map[string]string) (skipped []string) {
	next := map[string]string{}
	rawCopy := map[string]string{}
	for fam, target := range m {
		fam = strings.ToLower(strings.TrimSpace(fam))
		target = strings.TrimSpace(target)
		switch fam {
		case "sonnet", "opus", "haiku", "fable":
		default:
			skipped = append(skipped, fam)
			continue
		}
		if target == "" {
			continue
		}
		rawCopy[fam] = target
		if strings.EqualFold(target, "auto") {
			next[fam] = "auto"
			continue
		}
		if !IsValidOverrideTarget(target) {
			skipped = append(skipped, fam+"="+target)
			continue
		}
		next[fam] = target
	}
	overridesMu.Lock()
	overrides = next
	rawOverrides = rawCopy
	overridesMu.Unlock()
	return skipped
}

// ReapplyRawOverrides re-evaluates previously configured overrides against the
// current live catalog (useful once FetchAvailableModels completes after startup).
func ReapplyRawOverrides() []string {
	overridesMu.RLock()
	if len(rawOverrides) == 0 {
		overridesMu.RUnlock()
		return nil
	}
	cp := make(map[string]string, len(rawOverrides))
	for k, v := range rawOverrides {
		cp[k] = v
	}
	overridesMu.RUnlock()
	return SetFamilyOverrides(cp)
}

// GetFamilyOverrides returns a copy of the active family -> override target map.
func GetFamilyOverrides() map[string]string {
	overridesMu.RLock()
	defer overridesMu.RUnlock()
	out := make(map[string]string, len(overrides))
	for k, v := range overrides {
		out[k] = v
	}
	return out
}

func familyOverride(fam string) string {
	overridesMu.RLock()
	target := overrides[fam]
	resolver := autoNativeResolver
	overridesMu.RUnlock()
	if target == "auto" {
		if resolver != nil {
			return resolver(fam)
		}
		return ""
	}
	return target
}

// WillRouteToNative3P reports whether reqModel will resolve to a native
// third-party (Claude/GPT) upstream model under current overrides.
func WillRouteToNative3P(reqModel string) bool {
	norm := NormalizeModelID(reqModel)
	if IsNativeModel(norm) {
		return true
	}
	if fam := ModelFamily(norm); fam != "" {
		if ov := familyOverride(fam); ov != "" && !strings.HasPrefix(ov, "gemini-") {
			return true
		}
	}
	return false
}
