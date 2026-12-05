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

	// requestType deliberately omitted: the real Antigravity IDE client
	// omits it entirely on the agent/chat path (it only sets one for the
	// image_gen/search buckets this gateway doesn't send through this
	// function). An independent gateway doing the same Claude-Code-over-
	// Antigravity translation (9router) found that sending
	// requestType:"agent" here makes Google bucket the request and return
	// a detail-free 429 RESOURCE_EXHAUSTED even with quota available —
	// and matching the real client's omission is also one less fingerprint
	// mismatch for the account-ban risk §6 of FEATURES_AND_STRUCTURE_V2.md
	// already names. Forced tool_choice already has an independent
	// enforcement path (the system-prompt text duplication in
	// translate/system.go, §3.6) that does not depend on this field.
	// Derive stable session ID early so it can be reused for both
	// request.sessionId and the conversation-segment of requestId.
	sessionID := sessionkey.GenerateStableSessionID(payload, generation, fallbackSessionKey)
	// requestId format matches the real agy.exe cascade format:
	// "agent/<convo-seg>/<timestamp-ms>/<uuid>/1"
	// convo-seg is derived from the stable session key (a large signed integer
	// rendered as a string); stripping the leading "-" keeps it URL-safe while
	// remaining stable across all requests in the same conversation.
	convoSeg := strings.TrimPrefix(sessionID, "-")
	requestID := "agent/" + convoSeg + "/" +
		strconv.FormatInt(time.Now().UnixMilli(), 10) + "/" +
		uuid.NewString() + "/1"

	template := `{"project":"","model":"","userAgent":"antigravity","requestId":"","request":{}}`
	template, _ = sjson.Set(template, "project", pid)
	template, _ = sjson.Set(template, "model", modelName)
	template, _ = sjson.Set(template, "requestId", requestID)
	template, _ = sjson.SetRaw(template, "request", requestRaw)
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
