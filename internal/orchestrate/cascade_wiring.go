// Part of the orchestrate package — see pipeline.go for the package doc
// comment. Split out purely for internal/ci's 400-line file-size ceiling:
// this holds the Antigravity cascade/trajectory identity wiring
// (confirmed against a live traffic capture, docs/22 in the agyCli
// reference) that pipeline.go's Execute loop calls once per attempt.
package orchestrate

import (
	"fmt"
	"strings"

	"claudgravity/internal/accounts"
	"claudgravity/internal/cascade"
	"claudgravity/internal/reqctx"

	"github.com/tidwall/gjson"
)

// sessionBucketKey is the per-conversation/subagent-instance key shared by
// session-bump bucketing (getSessionBump) and cascade identity
// (resolveCascadeContext) — same granularity session affinity already
// uses: every subagent instance gets its own bucket, and the title/
// summary "auxiliary" path gets its own so it never collapses onto the
// main thread's bucket (different model, different context).
func sessionBucketKey(p *reqctx.Params) string {
	if p.InstanceID != "" {
		return p.SessionID + ":" + p.InstanceID
	}
	if p.AgentType == "auxiliary" {
		return p.SessionID + ":aux"
	}
	return p.SessionID
}

// resolveCascadeContext resolves this call's cascade/trajectory identity
// and, for a subagent/auxiliary call, its labels.subagent_type — and, the
// first time a given key is seen, fires the real client's one-time
// writeTrajectoryAcls call for the newly minted trajectory.
//
// accountEmail is folded into both the cascade's own key and its parent
// key, exactly like acctSessionKey does for request.sessionId in
// pipeline.go. Without it, a failover to a different account on the SAME
// conversation (bucketKey alone, unqualified) reused the FIRST account's
// cascade_id/trajectory_id under the second account's Bearer token and
// never called WriteTrajectoryAcls for it — a same-UUID link between two
// different Google accounts within seconds, confirmed in
// AUDIT_ACCOUNT_BANS_TOS_VIOLATION.md (BAN-03). One real agy.exe process
// is always one account; failing over between our gateway's accounts
// must look, to Google, like switching to a different client instance,
// not the same one continuing.
func resolveCascadeContext(p *reqctx.Params, bucketKey, accountEmail, accessToken, resolvedModelName string) (cascade.Info, string) {
	// parentBucketKey decides whose cascade this call is rooted under.
	// A REAL subagent (InstanceID != "") is rooted under the main
	// thread's own key — confirmed against a live capture, which showed
	// subagent_type:"research" with parent_cascade_id pointing at the
	// root conversation. "auxiliary" (title/summary generation,
	// InstanceID=="") has no such confirmation at all: inventing a
	// parent/child relationship and a labels.subagent_type:"auxiliary"
	// the real client has never been observed sending
	// (AUDIT_ACCOUNT_BANS_FULL_2026-12-06.md) is an unconfirmed
	// extrapolation this gateway shouldn't make. Giving it its own
	// self-rooted cascade (parentBucketKey == bucketKey, so
	// CascadeID == RootCascadeID) keeps its separate session bucket
	// (still needed so it never collides with the main thread's sessionId/
	// cache) without sending that invented relationship.
	parentBucketKey := bucketKey
	if p.InstanceID != "" {
		parentBucketKey = p.SessionID
	}
	modelUsesClaude := strings.Contains(resolvedModelName, "claude")
	modelIsNonGemini := !strings.Contains(resolvedModelName, "gemini")
	casc := cascade.Advance(bucketKey+":"+accountEmail, parentBucketKey+":"+accountEmail, isFreshUserTurn(p.RawClaudeBody), modelUsesClaude, modelIsNonGemini)

	subagentType := ""
	if casc.CascadeID != casc.RootCascadeID {
		subagentType = p.SubagentName
		if subagentType == "" {
			subagentType = p.AgentType
		}
	}

	if casc.IsNewTrajectory && accessToken != "" {
		accounts.WriteTrajectoryAcls(accessToken, casc.TrajectoryID)
	}

	return casc, subagentType
}

// isFreshUserTurn reports whether rawClaudeBody's last message is a
// genuine new human-authored request rather than a tool-call-loop
// continuation — the signal labels.last_execution_id is minted on,
// confirmed against a live traffic capture (captures_live_2026-12-06 in
// the agyCli reference): the real client's execution id changes exactly
// when the newest content is plain user text (there, literally wrapped in
// "<USER_REQUEST>...</USER_REQUEST>"), and stays fixed across every
// subsequent functionCall/functionResponse round-trip and even across
// injected "<SYSTEM_MESSAGE>" continuations. Claude Code has no such
// wrapper tag, so the closest analogous signal is content shape: a user
// turn whose blocks are ALL tool_result is a continuation; anything else
// (plain text, a string body, images, ...) is treated as a fresh turn.
// An assistant-authored last message (prefill) is also treated as "not
// fresh" — it's not a new human request either.
func isFreshUserTurn(rawClaudeBody []byte) bool {
	messages := gjson.GetBytes(rawClaudeBody, "messages")
	if !messages.IsArray() {
		return true
	}
	all := messages.Array()
	if len(all) == 0 {
		return true
	}
	last := all[len(all)-1]
	if last.Get("role").String() != "user" {
		return false
	}
	content := last.Get("content")
	if content.Type == gjson.String {
		return true
	}
	if !content.IsArray() {
		return true
	}
	sawBlock := false
	for _, block := range content.Array() {
		sawBlock = true
		if block.Get("type").String() != "tool_result" {
			return true
		}
	}
	return !sawBlock
}

// buildPublicAPIURL builds the public (non-Antigravity) Gemini Developer
// API URL for this attempt, remapping tiering's internal-only model
// aliases (bareOnly gemini-3.5-flash-lite, any gemini-4-hydrogen
// sub-tier) to names that API actually recognizes, and appending the
// tenant's plain API key if configured.
func buildPublicAPIURL(p *reqctx.Params, attemptState *reqctx.State, isStreaming bool) string {
	modelName := attemptState.ResolvedModelName
	if modelName == "gemini-3.5-flash-lite" {
		// tiering's sonnet/fable target is CloudCode/Antigravity-internal
		// (bareOnly, see subtier.go) and the public Gemini Developer API
		// doesn't recognize it the same way — remap to a plain public-API
		// model, same as the retired gemini-3.8-flash aliases did before it.
		modelName = "gemini-2.5-flash"
		attemptState.ResolvedModelName = modelName
	} else if strings.HasPrefix(modelName, "gemini-4-hydrogen") {
		modelName = "gemini-4-hydrogen"
		attemptState.ResolvedModelName = modelName
	}
	baseURL := p.Tenant.GoogleBaseURL
	if baseURL == "" {
		baseURL = "https://generativelanguage.googleapis.com"
	}
	var directURL string
	if isStreaming {
		directURL = fmt.Sprintf("%s/v1beta/models/%s:streamGenerateContent?alt=sse", baseURL, modelName)
	} else {
		directURL = fmt.Sprintf("%s/v1beta/models/%s:generateContent", baseURL, modelName)
	}
	if p.Tenant.GoogleAPIKey != "" {
		if strings.Contains(directURL, "?") {
			directURL += "&key=" + p.Tenant.GoogleAPIKey
		} else {
			directURL += "?key=" + p.Tenant.GoogleAPIKey
		}
	}
	return directURL
}

// catalogModelEnum looks up modelName's real MODEL_PLACEHOLDER_* string
// from the live model catalog (AUDIT_MITM_FLOWS_2026-12-06.md finding
// #4) — empty when the catalog has no entry for it yet, letting
// warmup.WrapAntigravityPayload fall back to the plain model name.
func catalogModelEnum(modelName string) string {
	if info, ok := accounts.ModelCatalog().GetModel(modelName); ok {
		return info.UpstreamModelEnum
	}
	return ""
}
