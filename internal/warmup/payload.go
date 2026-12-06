// Part of the warmup package's partial port from superrelay (v1)'s
// warmup.go — see errors.go for the split rationale and what's
// deliberately not yet ported.
package warmup

import (
	"strconv"
	"strings"
	"time"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"

	"github.com/google/uuid"

	"claudgravity/internal/cascade"
	"claudgravity/internal/sessionkey"
)

// WrapOptions carries the per-call cascade/trajectory identity and
// subagent context for the Antigravity envelope's labels block. The zero
// value is valid and means "no conversation-level cascade state": used by
// the one-off, never-repeated call sites (the websearch grounding probe,
// the account warmup probe) where a fresh, unlinked cascade/trajectory id
// pair is harmless since nothing else is ever sent under that identity.
type WrapOptions struct {
	// Cascade identifies the conversation/subagent-instance this call
	// belongs to (same granularity as session affinity) — pass the
	// cascade.Advance result for every call on the real request path.
	Cascade cascade.Info
	// SubagentType is the real client's labels.subagent_type (confirmed
	// against a live traffic capture, docs/22 in the agyCli reference —
	// e.g. "research"): set only when this call is NOT the root
	// conversation (Cascade.CascadeID != Cascade.RootCascadeID).
	SubagentType string
	// ModelEnum is the catalog's own MODEL_PLACEHOLDER_* string for this
	// model (accounts.AvailableModelInfo.UpstreamModelEnum), confirmed
	// against a live traffic capture (AUDIT_MITM_FLOWS_2026-12-06.md
	// finding #4) to be what the real client sends as labels.model_enum.
	// Empty falls back to the plain model name (no catalog entry yet, or
	// a model the catalog never reported an enum for).
	ModelEnum string
	// IsCheckpoint switches WrapAntigravityPayload to the real client's
	// minimal "checkpoint" envelope for title/summary auxiliary calls —
	// confirmed against a live traffic capture (AUDIT_MITM_FLOWS_2026-
	// 12-06.md finding #5): requestType:"checkpoint", a bare
	// "checkpoint/<uuid>" requestId (no cascade/trajectory/step), and no
	// request.labels at all, while request.sessionId is still sent.
	IsCheckpoint bool
}

// AntigravityHosts is the host list used by the one-off warmup probe
// (ported alongside WrapAntigravityPayload since both travel together in
// v1; the probe itself — WarmupSingleAccount — is deferred, see errors.go).
// Sandbox host removed (see MainInferenceHosts below) — kept as a single
// daily entry rather than a one-element list stripped down to nothing.
var AntigravityHosts = []string{
	"https://daily-cloudcode-pa.googleapis.com",
}

// MainInferenceHosts is the fallback order for the main inference path
// specifically — NOT the same list as AntigravityHosts (used only by the
// one-off warmup probe, where hitting production once is low-stakes).
// Sandbox host removed: a live traffic capture of the real client
// (captures_live_2026-12-06 in the agyCli reference, 225 calls) showed
// 0 calls to daily-cloudcode-pa.sandbox.googleapis.com — it only ever uses
// the plain daily host. No measured benefit justified keeping it in this
// gateway's path, and account TOS_VIOLATION bans only started appearing
// after sandbox-first was introduced here; revisit only with concrete
// evidence sandbox helps. Production cloudcode-pa.googleapis.com stays
// excluded: it answers every request from a free-tier account with
// `429 RESOURCE_EXHAUSTED`, and a 429 here trips account cooldown,
// poisoning every subsequent request on this account for 15 minutes — a
// host that only ever says "quota" can never serve the caller that just
// got location-gated in the first place.
var MainInferenceHosts = []string{
	"https://daily-cloudcode-pa.googleapis.com",
}

// WrapAntigravityPayload wraps a Gemini request for the Antigravity envelope.
// generation selects which deterministic session bucket to use: 0 is the
// conversation's normal, stable bucket (same every call, for prompt-cache
// reuse); bumping it (1, 2, ...) rotates to a fresh session bucket on the
// SAME account/conversation, which is how a request recovers from Google's
// per-session ~1,048,576-token wall. opts carries the cascade/trajectory
// identity for the labels block; its zero value is valid (see WrapOptions).
func WrapAntigravityPayload(modelName string, payload []byte, projectID string, generation int, fallbackSessionKey string, opts WrapOptions) []byte {
	var requestRaw string
	if reqNode := gjson.GetBytes(payload, "request"); reqNode.IsObject() {
		requestRaw = reqNode.Raw
	} else {
		requestRaw = string(payload)
	}

	pid := projectID
	if pid == "" {
		pid = "aicode-consumers"
	}

	// requestType WAS deliberately omitted on an unconfirmed, second-hand
	// report (a different gateway project claimed sending "agent" here
	// triggered a false 429 RESOURCE_EXHAUSTED). A direct, first-party
	// traffic capture of the real agy.exe 1.5.25 client (docs/22 in the
	// agyCli reference) shows it unconditionally sends requestType:"agent"
	// on this exact path — capturing the CLIENT's own request shape isn't
	// affected by that capture having used a local stub backend (only
	// backend-side ACCEPT/REJECT behavior would be). Matching the
	// confirmed real client takes priority over the unconfirmed report;
	// watch for 429 regressions after deploy and revert this one field if
	// they reappear.
	// Derive stable session ID early so it can be reused for both
	// request.sessionId and the conversation-segment of requestId.
	sessionID := sessionkey.GenerateStableSessionID(payload, generation, fallbackSessionKey)

	// casc identifies this call's cascade/trajectory. The zero value (no
	// conversation state tracked for this call site) falls back to a
	// fresh, unlinked id pair — only the non-conversational one-off call
	// sites (websearch grounding, the account warmup probe) hit this path.
	casc := opts.Cascade
	if casc.CascadeID == "" {
		casc = cascade.Info{CascadeID: uuid.NewString(), TrajectoryID: uuid.NewString()}
		casc.RootCascadeID = casc.CascadeID
	}

	// requestId format matches the real agy.exe cascade format, confirmed
	// against a live traffic capture (docs/22 in the agyCli reference):
	// "agent/<cascade-id>/<timestamp-ms>/<trajectory-id>/<step>"
	// — cascade_id and trajectory_id are the SAME values the labels block
	// below carries, and <step> is casc.Step+1 (the capture showed
	// last_step_index N paired with requestId step N+1 every time).
	// A checkpoint (title/summary) call uses a wholly different, bare
	// "checkpoint/<uuid>" id instead — confirmed by the same capture
	// (AUDIT_MITM_FLOWS_2026-12-06.md finding #5).
	requestType := "agent"
	requestID := "agent/" + casc.CascadeID + "/" +
		strconv.FormatInt(time.Now().UnixMilli(), 10) + "/" +
		casc.TrajectoryID + "/" + strconv.Itoa(casc.Step+1)
	if opts.IsCheckpoint {
		requestType = "checkpoint"
		requestID = "checkpoint/" + uuid.NewString()
	}

	template := `{"project":"","model":"","userAgent":"antigravity","requestId":"","requestType":"agent","request":{}}`
	template, _ = sjson.Set(template, "project", pid)
	template, _ = sjson.Set(template, "model", modelName)
	template, _ = sjson.Set(template, "requestId", requestID)
	template, _ = sjson.Set(template, "requestType", requestType)
	template, _ = sjson.SetRaw(template, "request", requestRaw)

	// labels: metadata-only block attached to every real generateContent
	// call EXCEPT a checkpoint (title/summary) call, which the real
	// client sends with no request.labels at all (AUDIT_MITM_FLOWS_2026-
	// 12-06.md finding #5). used_claude/used_claude_conservative/
	// used_non_gemini_model are STICKY per cascade (finding #8), computed
	// by cascade.Advance (see cascade.Info.UsedClaude/UsedNonGemini): a
	// capture with Gemini models showed all three "false" throughout; a
	// second capture using claude-opus-5-5-medium showed all three "true"
	// throughout — including LATER gemini-4-hydrogen calls in the same
	// cascade, which never reverted to "false". last_execution_id's
	// trigger (a fresh human request vs. a tool-call-loop continuation)
	// was later confirmed against a larger capture — see
	// cascade.Info.ExecutionID.
	if opts.IsCheckpoint {
		template, _ = sjson.Set(template, "request.sessionId", sessionID)
		if gjson.Get(template, "request.systemInstruction").Exists() {
			template, _ = sjson.Set(template, "request.systemInstruction.role", "user")
		}
		// The real client's checkpoint call carries only thinkingConfig —
		// no maxOutputTokens at all (same finding as above).
		template, _ = sjson.Delete(template, "request.generationConfig.maxOutputTokens")
		return []byte(template)
	}
	usedClaude := casc.UsedClaude || strings.Contains(modelName, "claude")
	usedNonGemini := casc.UsedNonGemini || !strings.Contains(modelName, "gemini")
	template, _ = sjson.Set(template, "request.labels.cascade_id", casc.CascadeID)
	template, _ = sjson.Set(template, "request.labels.root_cascade_id", casc.RootCascadeID)
	template, _ = sjson.Set(template, "request.labels.trajectory_id", casc.TrajectoryID)
	template, _ = sjson.Set(template, "request.labels.last_step_index", strconv.Itoa(casc.Step))
	template, _ = sjson.Set(template, "request.labels.request_id", casc.TrajectoryID+"-"+strconv.Itoa(casc.Step))
	modelEnum := modelName
	if opts.ModelEnum != "" {
		modelEnum = opts.ModelEnum
	}
	template, _ = sjson.Set(template, "request.labels.model_enum", modelEnum)
	template, _ = sjson.Set(template, "request.labels.trajectory_source", "CORTEX_TRAJECTORY_SOURCE_CLI")
	template, _ = sjson.Set(template, "request.labels.used_claude", strconv.FormatBool(usedClaude))
	template, _ = sjson.Set(template, "request.labels.used_claude_conservative", strconv.FormatBool(usedClaude))
	template, _ = sjson.Set(template, "request.labels.used_non_gemini_model", strconv.FormatBool(usedNonGemini))
	if casc.ExecutionID != "" {
		template, _ = sjson.Set(template, "request.labels.last_execution_id", casc.ExecutionID)
	}
	if opts.SubagentType != "" && casc.RootCascadeID != "" && casc.RootCascadeID != casc.CascadeID {
		template, _ = sjson.Set(template, "request.labels.parent_cascade_id", casc.RootCascadeID)
		template, _ = sjson.Set(template, "request.labels.subagent_type", opts.SubagentType)
	}
	// The Antigravity client's protobuf-JSON is camelCase throughout; the
	// gateway's internal Gemini body spells this one key in snake_case.
	// systemInstruction.role is "user" on every real call (confirmed
	// against a live traffic capture across four unrelated model
	// families — gemini-4-hydrogen, gemini-3.5-flash-lite, claude-opus-
	// 5-5 — AUDIT_ACCOUNT_BANS_FULL_2026-12-06.md); a previous "REST spec
	// doesn't require it" assumption was never confirmed and is now
	// directly contradicted. Set only here (the Antigravity envelope),
	// not in translate/system.go, so the public (non-Antigravity) Gemini
	// Developer API path — unconfirmed either way — is unaffected.
	if si := gjson.Get(template, "request.system_instruction"); si.Exists() && !gjson.Get(template, "request.systemInstruction").Exists() {
		raw := si.Raw
		template, _ = sjson.Delete(template, "request.system_instruction")
		template, _ = sjson.SetRaw(template, "request.systemInstruction", raw)
	}
	if gjson.Get(template, "request.systemInstruction").Exists() {
		template, _ = sjson.Set(template, "request.systemInstruction.role", "user")
	}

	template, _ = sjson.Set(template, "request.sessionId", sessionID)

	return []byte(template)
}

// WrapWebSearchPayload wraps a Gemini request for the real client's
// web_search envelope — confirmed against a live traffic capture
// (AUDIT_MITM_FLOWS_2026-12-06.md finding #3) to be a deliberately
// minimal variant of WrapAntigravityPayload's "agent" envelope: no
// requestId, no request.sessionId, no request.labels at all. systemText
// is the real client's own fixed web_search system prompt, set as
// systemInstruction.role:"user" like every other Antigravity call.
func WrapWebSearchPayload(modelName string, payload []byte, projectID string, systemText string) []byte {
	var requestRaw string
	if reqNode := gjson.GetBytes(payload, "request"); reqNode.IsObject() {
		requestRaw = reqNode.Raw
	} else {
		requestRaw = string(payload)
	}

	pid := projectID
	if pid == "" {
		pid = "aicode-consumers"
	}

	template := `{"project":"","model":"","userAgent":"antigravity","requestType":"web_search","request":{}}`
	template, _ = sjson.Set(template, "project", pid)
	template, _ = sjson.Set(template, "model", modelName)
	template, _ = sjson.SetRaw(template, "request", requestRaw)

	if systemText != "" {
		template, _ = sjson.Set(template, "request.systemInstruction.role", "user")
		template, _ = sjson.Set(template, "request.systemInstruction.parts.0.text", systemText)
	}

	return []byte(template)
}
