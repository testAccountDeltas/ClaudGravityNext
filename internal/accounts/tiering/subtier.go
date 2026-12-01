package tiering

import "strings"

type tierSpec struct {
	prefix      string
	tieredModel string
	noneModel   string
}

var geminiSubTierSpecs = []tierSpec{
	{
		prefix:      "gemini-3.8-flash",
		tieredModel: "gemini-3.8-flash-tiered",
		noneModel:   "gemini-3.8-flash-medium",
	},
	{
		prefix:      "gemini-4-hydrogen",
		tieredModel: "gemini-4-hydrogen-tiered-xhigh",
		noneModel:   "gemini-4-hydrogen-low",
	},
}

// resolveGeminiSubTier maps Claude effort/request-class hints onto a Gemini
// 3.8 Flash (fable/sonnet) or Gemini 4 Hydrogen (opus) sub-tier model and
// thinking budget. Both families expose 4 Google levels; Claude's 5 effort
// options map to low, medium, high, tiered/ModeAuto (xhigh), and tiered/max.
func resolveGeminiSubTier(
	model, effort, reqClass string,
	midClass, isLightweightSubagent bool,
	midThinkingBudget, maxThinkingBudget int,
) (string, int, bool) {
	var spec *tierSpec
	for i := range geminiSubTierSpecs {
		if strings.HasPrefix(model, geminiSubTierSpecs[i].prefix) {
			spec = &geminiSubTierSpecs[i]
			break
		}
	}
	if spec == nil {
		return "", 0, false
	}

	wasTieredClass := model == spec.prefix ||
		model == spec.prefix+"-tiered" ||
		strings.HasPrefix(model, spec.prefix+"-tiered-")

	res := func(chosen string, b int) (string, int, bool) {
		return pickAvailableTierModel(chosen, spec), b, true
	}

	if reqClass == "auxiliary" || isLightweightSubagent {
		return res(spec.prefix+"-low", 2048)
	}
	if midClass && effort != "low" && effort != "none" && effort != "off" && effort != "disabled" {
		return res(spec.prefix+"-medium", midThinkingBudget)
	}

	switch effort {
	case "low":
		return res(spec.prefix+"-low", 2048)
	case "medium":
		return res(spec.prefix+"-medium", 8192)
	case "high":
		return res(spec.prefix+"-high", 16384)
	case "xhigh", "ultracode":
		return res(spec.tieredModel, -1)
	case "max":
		return res(spec.tieredModel, maxThinkingBudget)
	case "none", "off", "disabled":
		return res(spec.noneModel, 0)
	default:
		if wasTieredClass {
			return res(spec.tieredModel, -1)
		}
		switch model {
		case spec.prefix + "-low":
			return res(model, 2048)
		case spec.prefix + "-high":
			return res(model, 16384)
		case spec.prefix + "-xhigh":
			return res(model, -1)
		default:
			return res(spec.prefix+"-medium", 8192)
		}
	}
}

// pickAvailableTierModel prevents routing to a sub-tier ID (e.g.
// gemini-3.8-flash-high) that Google no longer serves when the live catalog is
// loaded: if candidate is absent from the live catalog while the family's
// unified tiered model (e.g. gemini-3.8-flash-tiered) exists, keep the live
// tiered model and let thinkingBudget control depth.
func pickAvailableTierModel(candidate string, spec *tierSpec) string {
	if !isLiveCatalogLoaded() {
		return candidate
	}
	if isExactModelInCatalog(candidate) {
		return candidate
	}
	for _, fallback := range []string{spec.tieredModel, spec.noneModel, spec.prefix, spec.prefix + "-medium", spec.prefix + "-high", spec.prefix + "-low"} {
		if fallback != "" && isExactModelInCatalog(fallback) {
			return fallback
		}
	}
	return candidate
}
