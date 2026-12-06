// Package tiering is a port of superrelay (v1)'s tiering.go — a
// separate subpackage of internal/accounts per
// ARCHITECTURE_V2_SPECIFICATION_AND_MIGRATION_PLAN.md Part 6.5: this
// logic is about the REQUEST (which model/effort to route to), not about
// the account pool itself, so the package boundary is explicit rather
// than "it happened to live next to auth_manager.go in v1". Fully
// self-contained — no dependency on internal/accounts' own types.
package tiering

import "strings"

// cheapThinkingBudget is the ceiling for auxiliary / lightweight-subagent
// requests even when the client explicitly enabled thinking.
const cheapThinkingBudget = 2048

// maxThinkingBudget is the fixed budget of effort "max" (agy's own table:
// low 2048, medium 8192, high 16384, max 65535; xhigh is left to the model).
// Upstream Google enforces thinking_budget <= 65535, and applyGenerationConfig
// lowers it further when it would leave no room for the answer.
const maxThinkingBudget = 65535

// midThinkingBudget caps thinking for compaction/workflow requests.
const midThinkingBudget = 8192

// auxTitleMarkerKey is a private key the caller (translate.go) sets on
// the input map, passed to ResolveTieringAndEffort, to carry
// HasAuxiliaryMarker's result through — see its use below for why this
// needs to be narrower than the plain "auxiliary" reqClass check. Doing
// it this way (an extra map key) instead of a new function parameter
// keeps every one of this function's many direct callers in tests
// unaffected: they simply don't set it, and default to the old behavior.
const auxTitleMarkerKey = "__aux_title_marker__"

// SetAuxiliaryTitleMarker records on m (the map ResolveTieringAndEffort
// will be called with) whether HasAuxiliaryMarker matched the real
// request's system prompt. Call this from the input-map builder before
// ResolveTieringAndEffort; harmless to call unconditionally, since the
// consuming check also requires reqClass=="auxiliary".
func SetAuxiliaryTitleMarker(m map[string]interface{}, confirmed bool) {
	m[auxTitleMarkerKey] = confirmed
}

func isHaikuFastFlashModel(model string) bool {
	switch model {
	case "gemini-2.5-flash", "gemini-2.5-flash-lite", "gemini-3.5-flash-lite", "gemini-3.1-flash-lite":
		return true
	default:
		return false
	}
}

// ResolveTieringAndEffort handles dynamic tiering and effort mapping:
// 1. Prioritizes ultra-fast gemini-3.8-flash-tiered with prompt caching for claude-* models.
// 2. Maps *-tiered models based on output_config.effort or auxiliary requests.
// 3. Configures thinking budget:
//   - low -> 2048 (gemini-3.8-flash-low)
//   - medium -> 8192 (gemini-3.8-flash-medium, safe production default)
//   - high -> 16384 (gemini-3.8-flash-high)
//   - xhigh / ultracode -> -1 (gemini-3.8-flash-tiered with Native Google ModeAuto:
//     the model sizes its own thinking; also the default when no effort is given)
//   - max -> 65535 (gemini-3.8-flash-tiered / gemini-4-hydrogen-tiered-xhigh, fixed)
//   - auxiliary -> 2048 (gemini-3.8-flash-low, eliminates 20s stalls on metadata)
//
// The levels above only apply when the client ENABLED thinking (thinking.type
// enabled/adaptive); with no thinking field or type "disabled" the returned
// budget is 0 and the effort only influences model selection.
func ResolveTieringAndEffort(claudeReqJSON map[string]interface{}, reqClass string, agentKey string) (string, int) {
	model, _ := claudeReqJSON["model"].(string)
	model = NormalizeModelID(model)
	// compaction / workflow requests are summarisation-style work: a
	// mid-weight tier (never the heavy ModeAuto one) with thinking governed
	// by the usual enabled/disabled rules and capped at midThinkingBudget.
	midClass := reqClass == "compaction" || reqClass == "workflow"

	// An audit caught that this function only ever checked reqClass ==
	// "auxiliary" for the cheap/fast tier — reqClass == "subagent" (the
	// generic Task-tool fallback) was never special-cased at all, and a
	// lightweight Explore subagent (ParseAgentInfo's agentKey ==
	// "sub:Explore") inherited the SAME heavy ModeAuto/unlimited-thinking
	// budget as the main Opus-class thread, adding 30-60s of thinking
	// latency to what should be a quick, cheap search. Explore (and any
	// other investigation-only subagent with no edit/write tools, by
	// convention named the same way) gets the auxiliary-style cheap tier
	// treatment below instead.
	// An audit caught this only ever matched "sub:Explore" literally —
	// other read-only, investigation-only subagent types (doc lookup,
	// trivial config edits, a read-only transcript scan) got the SAME
	// heavy ModeAuto/unlimited-thinking treatment as a full Opus-class
	// coding subagent, for the same reason Explore originally needed
	// this fix. Scoped to the specific known-lightweight types rather
	// than "any subagent", since most subagent types (general-purpose,
	// code-reviewer, etc.) genuinely do need full reasoning capacity.
	isLightweightSubagent := false
	switch strings.ToLower(agentKey) {
	case "sub:explore", "sub:claude-code-guide", "sub:statusline-setup", "sub:fewer-permission-prompts":
		isLightweightSubagent = true
	}

	// 1. Explicit native models preservation, then family mapping by
	// substring (so "us.anthropic.claude-opus-4-5-20250929-v1:0", "OPUS",
	// "claude-sonnet-4-5[1m]" all behave like their bare alias).
	//
	// claudeFamily is kept around past this if-chain: sonnet/fable and
	// haiku now both resolve to the literal same model string
	// (gemini-3.5-flash-lite — see subtier.go's bareOnly), so step 2
	// below can no longer tell them apart by model NAME alone and needs
	// to know which claude family actually produced it.
	claudeFamily := ""
	if IsNativeModel(model) {
		// Native 3P models supported by CloudCode - keep if explicitly requested
	} else if fam := ModelFamily(model); fam != "" && familyOverride(fam) != "" {
		model = familyOverride(fam) // operator mapped this family to a native model
	} else if fam != "" {
		claudeFamily = fam
		switch fam {
		case "sonnet":
			model = "gemini-3.5-flash-lite"
		case "haiku":
			if isLiveCatalogLoaded() && isExactModelInCatalog("gemini-3.5-flash-lite") {
				model = "gemini-3.5-flash-lite"
			} else {
				model = "gemini-2.5-flash"
			}
		case "fable", "mythos":
			// Fable 5.2 / Mythos: gemini-3.8-flash is retired (never seen
			// in a 225-call live capture, captures_live_2026-12-06) — the
			// real client's replacement for this class is the bare,
			// non-tiered gemini-3.5-flash-lite (see subtier.go's bareOnly).
			model = "gemini-3.5-flash-lite"
		case "opus":
			// Opus binds to Gemini 4 Hydrogen flagship tiered-xhigh.
			model = "gemini-4-hydrogen-tiered-xhigh"
		default:
			model = "gemini-3.5-flash-lite"
		}
	} else if model != "" && !strings.HasPrefix(model, "gemini-") {
		// Fallback for unmapped or legacy models (claude-2.1, claude-instant, etc.)
		// — tiered the same as fable/default, not a raw passthrough, so
		// step 2 below must not treat this as a direct gemini-3.5-flash-lite
		// request (which would get Haiku's zero-budget treatment instead).
		model = "gemini-3.5-flash-lite"
		claudeFamily = "legacy"
	}
	// A Round 15 audit caught that an empty model (the request simply
	// didn't set one) fell into the generic unmapped/legacy fallback
	// above like any other unrecognized name, forcing
	// "gemini-3.8-flash-tiered" — which made the translator's own
	// `if modelName == "" { modelName = tenant.DefaultModel }` fallback
	// permanently dead code, since this function could never actually
	// return "". Leaving model empty here doesn't break the rest of this
	// function: every later check below is an explicit prefix/equality
	// match against a real model name, so an empty model simply falls
	// through to the generic non-tiered budget defaults, same as any
	// other model this function doesn't specifically recognize.

	effort := ""
	if outCfg, ok := claudeReqJSON["output_config"].(map[string]interface{}); ok {
		if eff, ok := outCfg["effort"].(string); ok {
			effort = strings.ToLower(eff)
		}
	}
	// Mid-conversation messages can carry per-turn output_config (e.g. dynamic effort level)
	// Only scan messages if effort is not explicitly set at the top-level output_config!
	if effort == "" {
		if msgs, ok := claudeReqJSON["messages"].([]interface{}); ok {
			for i := len(msgs) - 1; i >= 0; i-- {
				if m, ok := msgs[i].(map[string]interface{}); ok {
					if outCfg, ok := m["output_config"].(map[string]interface{}); ok {
						if eff, ok := outCfg["effort"].(string); ok && eff != "" {
							effort = strings.ToLower(eff)
							break
						}
					}
				}
			}
		}
	}

	// 2. Dynamic sub-tier and budget mapping for multi-tier Gemini families.
	// Skipped for Haiku even though it now shares gemini-3.5-flash-lite's
	// exact model name with the sonnet/fable bareOnly spec (subtier.go):
	// Haiku's whole point is a fast, thinking-free response (the
	// isHaikuFastFlashModel branch below), a different budget policy than
	// sonnet/fable's tiered one despite the identical model id. Gated on
	// claudeFamily (which family actually produced this model string),
	// not on the string itself — a RAW gemini-3.5-flash-lite request with
	// no claude-family mapping at all (claudeFamily == "") still gets the
	// cheap/fast treatment via isHaikuFastFlashModel below.
	budget := 8192 // default medium

	if resolvedModel, resolvedBudget, ok := func() (string, int, bool) {
		if claudeFamily == "haiku" || (claudeFamily == "" && isHaikuFastFlashModel(model)) {
			return "", 0, false
		}
		return resolveGeminiSubTier(
			model, effort, reqClass, midClass, isLightweightSubagent, midThinkingBudget, maxThinkingBudget,
		)
	}(); ok {
		model = resolvedModel
		budget = resolvedBudget
	} else if strings.HasSuffix(model, "-tiered") {
		base := strings.TrimSuffix(model, "-tiered")
		if reqClass == "auxiliary" || isLightweightSubagent {
			model = base + "-low"
			budget = 2048
		} else if midClass && effort != "low" && effort != "none" && effort != "off" && effort != "disabled" {
			model = base + "-medium"
			budget = midThinkingBudget
		} else {
			switch effort {
			case "low":
				model = base + "-low"
				budget = 2048
			case "medium":
				model = base + "-medium"
				budget = 8192
			case "high":
				model = base + "-high"
				budget = 16384
			case "xhigh", "max", "ultracode":
				model = base + "-tiered"
				budget = -1
			case "none", "off", "disabled":
				model = base + "-medium"
				budget = 0
			default:
				model = base + "-medium"
				budget = 8192
			}
		}
	} else {
		// Non-tiered models thinking budget
		//
		// An audit caught two related gaps for Haiku (gemini-2.5-flash),
		// whose whole point is a fast, cheap, thinking-free response:
		// (1) the auxiliary/lightweight-subagent branch below ran
		// UNCONDITIONALLY and forced budget=2048 even for Haiku, before
		// the switch's own Haiku zero-budget default case ever got a
		// chance to run; (2) Claude Code's CLAUDE_CODE_EFFORT_LEVEL env
		// var (read client-side, arriving here as output_config.effort)
		// is a GLOBAL default applied to every model including Haiku —
		// "medium"/"low" land straight in the switch's explicit case
		// branches, never reaching the Haiku-specific default either.
		// Only a clear, deliberate high-effort escalation (xhigh/max/
		// ultracode) is still honored for Haiku; that's unlikely to be a
		// mere inherited global default and more likely a genuine ask
		// for Haiku to actually reason hard on this one call.
		if isHaikuFastFlashModel(model) && effort != "xhigh" && effort != "max" && effort != "ultracode" {
			budget = 0
		} else if strings.HasSuffix(model, "-thinking") && effort == "" {
			// A Round 15 audit caught that a "-thinking"-suffixed native
			// model (e.g. "claude-opus-4-6-thinking", preserved verbatim
			// by the native-models branch above) never matched any of
			// this switch's -high/-low/-medium suffix checks in its
			// default: case, so with no explicit effort it silently kept
			// budget at this function's generic 8192 initializer instead
			// of the unlimited ModeAuto reasoning its name and purpose
			// call for. Only applies with no explicit effort override —
			// an explicit low/medium/high/xhigh request below still wins.
			budget = -1
		} else if reqClass == "auxiliary" || isLightweightSubagent {
			budget = 2048
		} else {
			switch effort {
			case "low":
				budget = 2048
			case "medium":
				budget = 8192
			case "high":
				budget = 16384
			case "xhigh", "max", "ultracode":
				budget = -1
			case "none", "off", "disabled":
				budget = 0
			default:
				if strings.HasSuffix(model, "-high") {
					budget = 16384
				} else if strings.HasSuffix(model, "-low") {
					budget = 2048
				} else if strings.HasSuffix(model, "-medium") {
					budget = 8192
				}
			}
		}
	}

	// Standard Anthropic "thinking" object: explicit client request takes precedence
	// over output_config.effort (e.g. environment variable CLAUDE_CODE_EFFORT_LEVEL).
	//
	// Anthropic semantics: thinking happens ONLY when the client enabled it
	// (type enabled/adaptive/between_tools, or a legacy bare budget_tokens>0).
	// No thinking field / type "disabled" means no thinking, so the
	// effort-derived budget computed above is used for MODEL selection only
	// and the budget itself collapses to 0 (see applyGenerationConfig for the
	// models whose thinking cannot be fully disabled). Previously the
	// effort/default budget (8192 or ModeAuto) leaked through, so a bare
	// "Say hi" with max_tokens=32 produced thousands of thinking tokens.
	thinkingOn := false
	cheap := reqClass == "auxiliary" || isLightweightSubagent
	if th, ok := claudeReqJSON["thinking"].(map[string]interface{}); ok {
		var btVal float64
		hasBT := false
		if v, ok := th["budget_tokens"].(float64); ok {
			btVal = v
			hasBT = true
		} else if v, ok := th["budget_tokens"].(int); ok {
			btVal = float64(v)
			hasBT = true
		} else if v, ok := th["budget_tokens"].(int64); ok {
			btVal = float64(v)
			hasBT = true
		}

		switch th["type"] {
		case "disabled":
			budget = 0
		case "enabled":
			thinkingOn = true
			if hasBT {
				if btVal == 0 {
					budget = 0
				} else if btVal > 0 {
					budget = int(btVal)
				}
			}
		case "adaptive", "between_tools":
			// ModeAuto is the closest Gemini-side equivalent to "let the
			// model decide its own thinking depth" (and, GAP-TH-09, to
			// "reason between tool calls"), except for the cheap/fast
			// classes, which must never get unbounded thinking: they keep
			// the small budget the tier branch above chose.
			//
			// An explicit effort keeps the fixed budget its tier chose
			// (low 2048 / medium 8192 / high 16384): "adaptive" only says the
			// client allows thinking, and forcing ModeAuto here made every
			// effort behave like xhigh. Auto remains for xhigh/ultracode and for no
			// effort at all.
			thinkingOn = true
			if !cheap && !(isHaikuFastFlashModel(model) && budget == 0) && (effort == "" || effort == "xhigh" || effort == "ultracode") {
				budget = -1
			}
		default:
			if hasBT && btVal > 0 {
				thinkingOn = true
				budget = int(btVal)
			}
		}
	}
	if !thinkingOn {
		// titleMarkerConfirmed (set by translate.go, present only when
		// reqClass=="auxiliary" AND HasAuxiliaryMarker matched the real
		// system prompt) is deliberately narrower than the plain "cheap"
		// check: a live traffic capture (captures_live_2026-12-06 in the
		// agyCli reference) confirmed the real client's own title
		// generator (requestType "checkpoint", system prompt "You are a
		// conversation title generator", model gemini-3.5-flash-lite)
		// sends thinkingConfig {includeThoughts:true, thinkingLevel:
		// "LOW"} unconditionally even though Claude Code's own title/
		// summary call never sets a "thinking" field — but "auxiliary"
		// also catches ANY small tool-less request via the generic
		// maxTokens<=64 heuristic in classify.go, which has no such
		// confirmation and must keep collapsing to budget 0.
		titleMarkerConfirmed, _ := claudeReqJSON[auxTitleMarkerKey].(bool)
		if cheap && titleMarkerConfirmed {
			budget = cheapThinkingBudget
		} else {
			budget = 0
		}
	} else if cheap && (budget < 0 || budget > cheapThinkingBudget) {
		budget = cheapThinkingBudget
	} else if midClass && (budget < 0 || budget > midThinkingBudget) {
		budget = midThinkingBudget
	}

	claudeReqJSON["model"] = model
	return model, budget
}
