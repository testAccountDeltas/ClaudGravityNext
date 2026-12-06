// Part of the translate package — see translate.go for the package doc
// comment. Direct port of v1's translator.go "tool_use" content-block
// case inside Step 5's message loop.
package translate

import (
	"fmt"
	"hash/fnv"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"

	"claudgravity/internal/toolargs"
	"claudgravity/internal/toolsig"
)

// googleToolCallID derives a neutral, non-Anthropic-branded id for
// Gemini's functionCall.id/functionResponse.id from the client-visible
// Anthropic tool_use.id. A live traffic capture confirmed the literal
// "toolu_..." string otherwise goes straight to Google on every
// multi-turn tool-calling request (AUDIT_ACCOUNT_BANS_FULL_2026-12-06.md)
// — a far more legible fingerprint than any network-level signal. The
// hash is deterministic, so a functionCall and its paired
// functionResponse (both built from the SAME tool_use.id) still carry
// matching ids on the wire; the client itself never sees this value, only
// the real toolu_ id in its own tool_use/tool_result blocks.
func googleToolCallID(toolUseID string) string {
	if toolUseID == "" {
		return ""
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(toolUseID))
	return fmt.Sprintf("call_%x", h.Sum64())
}

// convertToolUseBlock converts one "tool_use" content block into a
// single Gemini part — a functionCall, or a degraded text summary when
// the enclosing role is wrong or the tool isn't actually declared to
// Gemini this request.
func convertToolUseBlock(p gjson.Result, role string, tn toolNameInfo, isAntigravity bool, opt ...interface{}) []string {
	var content gjson.Result
	// opt[1] is the session id; since the session-signature fallback was
	// removed (see below) nothing here needs it, but callers still pass it.
	// opt[2] is the resolved target model (e.g. "gemini-3.8-flash-tiered" or
	// "claude-sonnet-4-6" under model_overrides) — passed to toolsig.Get so
	// a signature produced for the other family isn't replayed across the
	// Gemini/native-Claude boundary a mid-session quota-exhaustion remap
	// can cross. "" (not passed) accepts any family, same as before.
	var targetModel string
	if len(opt) > 0 {
		if c, ok := opt[0].(gjson.Result); ok {
			content = c
		}
	}
	if len(opt) > 2 {
		if m, ok := opt[2].(string); ok {
			targetModel = m
		}
	}
	name := p.Get("name").String()
	callID := p.Get("id").String()
	argsRaw := p.Get("input").Raw
	if argsRaw == "" || argsRaw == "null" {
		// gjson's .Raw for a JSON `null` value is the literal string
		// "null", not "" — a tool_use block with "input": null passed
		// straight through as "args": null, which Gemini rejects with
		// 400 since functionCall.args must be an object.
		argsRaw = "{}"
	}
	// sse.go's own outbound responses already run newly-generated tool_use
	// args through the same normalization, but history containing a
	// non-object input (a client-supplied turn, or an older capture) needs
	// it applied here too, on replay.
	argsRaw = toolargs.NormalizeToArgsObject(name, argsRaw)

	// Prefer the real signature this exact call was originally emitted
	// with (cached when first sent, by internal/stream) over the
	// skip-validator bypass. If toolsig has no cached signature for callID,
	// look for a sibling "thinking" block in this same assistant turn which
	// carries the real signature echoed by Claude Code.
	sig := toolsig.Get(callID, targetModel)
	if sig == "" && content.IsArray() {
		content.ForEach(func(_, sibling gjson.Result) bool {
			if sibling.Get("type").String() == "thinking" {
				if s := sibling.Get("signature").String(); s != "" && s != "skip_thought_signature_validator" {
					sig = s
					return false
				}
			}
			return true
		})
	}
	// No session-level fallback here on purpose. "The last signature this
	// session produced" changes after EVERY response, so a past call whose
	// own signature was not found (the gateway restarted, the 2 h cache
	// expired, a call the gateway synthesized itself) was re-signed
	// differently on every turn; its position is near the start of the
	// conversation, so the whole prompt behind it stopped matching Gemini's
	// implicit cache (cache_read stuck near the 13-20k of system+tools). The
	// documented bypass value is deterministic and accepted by Gemini.
	if sig == "" {
		sig = "skip_thought_signature_validator"
	}

	if role != "assistant" {
		// Anthropic's own spec only ever puts tool_use in an assistant
		// turn, but a malformed/replayed/third-party client sending one
		// inside a USER message still produces "role":"user" with a
		// functionCall part, which Gemini's protobuf validator rejects
		// outright ("functionCall is only supported for model role"),
		// 400ing the WHOLE request instead of just degrading this one odd
		// block.
		part := `{"text":""}`
		part, _ = sjson.Set(part, "text", "[tool_use in unexpected role: "+name+"]")
		return []string{part}
	}

	if !tn.effectiveToolNames[name] {
		// A tool this request no longer declares to Gemini at all — most
		// commonly Grep/Glob under the default strip_search_tools, used in
		// an EARLIER turn before being stripped from every later turn's
		// functionDeclarations — must not be replayed as a functionCall
		// referencing an undeclared name: Gemini validates every
		// functionCall.name in the conversation against the CURRENT
		// declared list and 400s the WHOLE request otherwise.
		// The call is dropped, not narrated. It used to be replaced by a
		// "(Note: an earlier call to the X tool ... is omitted ...)" text
		// part in the MODEL turn, and the model then reproduced that note
		// verbatim as its own visible output (observed with TaskUpdate when
		// the client had deferred the tool). Earlier fixes tried neutral
		// prose instead of "[Called X(args)]"; any text the model sees as
		// its own past words gets imitated. What the call returned is still
		// kept: its paired tool_result is summarized in the USER turn
		// (toolresult.go). A model turn left empty by this gets the usual
		// placeholder in messages.go.
		return nil
	}

	part := `{"functionCall":{"name":"","args":{}}}`
	// Gemini attaches the thought signature to the FIRST functionCall of a
	// parallel group only (ai.google.dev "thought signatures"); replaying
	// the same signature on every sibling is not what the model produced.
	if isAntigravity && isFirstReplayedCall(p, content, tn) {
		part, _ = sjson.Set(part, "thoughtSignature", sig)
	}
	// disambiguatedToolName (computed once, up front) must be used so a
	// collision-disambiguated name ("docker_run_1") matches exactly what
	// the tools declaration sent — falling back to plain sanitization
	// only for a tool_use whose name isn't in the CURRENT request's
	// declared tools at all (e.g. truncated-out history).
	callFnName := tn.disambiguatedToolName[name]
	if callFnName == "" {
		callFnName = sanitizeGeminiFunctionName(name)
	}
	part, _ = sjson.Set(part, "functionCall.name", callFnName)
	if callID != "" {
		wireID := callID
		if isAntigravity {
			wireID = googleToolCallID(callID)
		}
		part, _ = sjson.Set(part, "functionCall.id", wireID)
	}
	part, _ = sjson.SetRaw(part, "functionCall.args", argsRaw)
	return []string{part}
}

// isFirstReplayedCall reports whether p is the first tool_use block of its
// assistant message that is replayed as a real functionCall (a tool this
// request no longer declares is replayed as prose and does not count). A
// message without sibling context (content not an array) is its own group.
func isFirstReplayedCall(p gjson.Result, content gjson.Result, tn toolNameInfo) bool {
	if !content.IsArray() {
		return true
	}
	first := true
	found := false
	content.ForEach(func(_, b gjson.Result) bool {
		if b.Get("type").String() != "tool_use" || !tn.effectiveToolNames[b.Get("name").String()] {
			return true
		}
		found = true
		first = b.Raw == p.Raw || (p.Get("id").String() != "" && b.Get("id").String() == p.Get("id").String())
		return false
	})
	return first || !found
}
