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

	"claudgravity/internal/sessionkey"
)

// AntigravityHosts is the host list used by the one-off warmup probe
// (ported alongside WrapAntigravityPayload since both travel together in
// v1; the probe itself — WarmupSingleAccount — is deferred, see errors.go).
var AntigravityHosts = []string{
	"https://daily-cloudcode-pa.sandbox.googleapis.com",
	"https://daily-cloudcode-pa.googleapis.com",
}

// MainInferenceHosts is the fallback order for the main inference path
// specifically — NOT the same list as AntigravityHosts (used only by the
// one-off warmup probe, where hitting production once is low-stakes).
// Sandbox first: the plain daily host throttles far more readily (measured
// independently in clirelay: the daily host rate-limited requests the
// sandbox host then served without complaint). Production is deliberately
// excluded: it answers every request from a free-tier account with
// `429 RESOURCE_EXHAUSTED`, and a 429 here trips account cooldown,
// poisoning every subsequent request on this account for 15 minutes — a
// host that only ever says "quota" can never serve the caller that just
// got location-gated in the first place.
var MainInferenceHosts = []string{
	"https://daily-cloudcode-pa.sandbox.googleapis.com",
	"https://daily-cloudcode-pa.googleapis.com",
}

// WrapAntigravityPayload wraps a Gemini request for the Antigravity envelope.
// generation selects which deterministic session bucket to use: 0 is the
// conversation's normal, stable bucket (same every call, for prompt-cache
// reuse); bumping it (1, 2, ...) rotates to a fresh session bucket on the
// SAME account/conversation, which is how a request recovers from Google's
// per-session ~1,048,576-token wall.
func WrapAntigravityPayload(modelName string, payload []byte, projectID string, generation int, fallbackSessionKey string) []byte {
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
	// requestId format matches the real agy.exe cascade format:
	// "agent/<convo-seg>/<timestamp-ms>/<trajectory-id>/<step>"
	// convo-seg is derived from the stable session key (a large signed integer
	// rendered as a string); stripping any leading "-" keeps it URL-safe while
	// remaining stable across all requests in the same conversation.
	// trajectoryID is a fresh id per call: the real client appears to reuse one
	// trajectory id across several steps of the same turn (step advances
	// 1, 3, ... in the captured traffic) which would need per-conversation
	// step-counter state this pure function doesn't have — generating a
	// fresh one per call is a known, documented simplification, not a claim
	// of exact step-sequence parity.
	convoSeg := strings.TrimPrefix(sessionID, "-")
	trajectoryID := uuid.NewString()
	requestID := "agent/" + convoSeg + "/" +
		strconv.FormatInt(time.Now().UnixMilli(), 10) + "/" +
		trajectoryID + "/1"

	template := `{"project":"","model":"","userAgent":"antigravity","requestId":"","requestType":"agent","request":{}}`
	template, _ = sjson.Set(template, "project", pid)
	template, _ = sjson.Set(template, "model", modelName)
	template, _ = sjson.Set(template, "requestId", requestID)
	template, _ = sjson.SetRaw(template, "request", requestRaw)

	// labels: metadata-only block attached to every real generateContent
	// call (docs/22 in the agyCli reference). Best-effort approximation —
	// model_enum should be a Google-internal MODEL_PLACEHOLDER_* enum we
	// have no production mapping for, so the plain model name is sent
	// instead; last_step_index/request_id assume a single-step turn (see
	// the trajectoryID comment above); used_claude is always true because
	// this gateway only ever receives Claude-shaped requests.
	usedNonGemini := "true"
	if strings.Contains(modelName, "gemini") {
		usedNonGemini = "false"
	}
	template, _ = sjson.Set(template, "request.labels.cascade_id", convoSeg)
	template, _ = sjson.Set(template, "request.labels.root_cascade_id", convoSeg)
	template, _ = sjson.Set(template, "request.labels.trajectory_id", trajectoryID)
	template, _ = sjson.Set(template, "request.labels.last_step_index", "0")
	template, _ = sjson.Set(template, "request.labels.request_id", trajectoryID+"-0")
	template, _ = sjson.Set(template, "request.labels.model_enum", modelName)
	template, _ = sjson.Set(template, "request.labels.trajectory_source", "CORTEX_TRAJECTORY_SOURCE_CLI")
	template, _ = sjson.Set(template, "request.labels.used_claude", "true")
	template, _ = sjson.Set(template, "request.labels.used_claude_conservative", "false")
	template, _ = sjson.Set(template, "request.labels.used_non_gemini_model", usedNonGemini)
	// The Antigravity client's protobuf-JSON is camelCase throughout; the
	// gateway's internal Gemini body spells this one key in snake_case.
	if si := gjson.Get(template, "request.system_instruction"); si.Exists() && !gjson.Get(template, "request.systemInstruction").Exists() {
		raw := si.Raw
		template, _ = sjson.Delete(template, "request.system_instruction")
		template, _ = sjson.SetRaw(template, "request.systemInstruction", raw)
	}
	// The Antigravity client does not send maxOutputTokens for Gemini models
	// (only Claude models carry one); the gateway enforces the client's
	// max_tokens on the visible answer itself. Matches the reference relay.
	if !strings.Contains(modelName, "claude") {
		template, _ = sjson.Delete(template, "request.generationConfig.maxOutputTokens")
	}

	template, _ = sjson.Set(template, "request.sessionId", sessionID)

	return []byte(template)
}
