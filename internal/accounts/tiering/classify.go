package tiering

import (
	"strings"

	"github.com/tidwall/gjson"
)

// auxiliaryMarkers are system-prompt fragments of Claude Code's own
// background helpers (session title, topic detection, summaries, ...).
var auxiliaryMarkers = []string{
	"generate a concise title",
	"sentence-case title",
	"sentence case title",
	"3-5 word title",
	// Confirmed against a live traffic capture (AUDIT_MITM_FLOWS_2026-12-06.md
	// finding #1): the real client's checkpoint/title call's system prompt
	// phrase, not covered by the fragments above.
	"conversation title generator",
	"summarize this coding session",
	"summarize the conversation",
	"summarise the conversation",
	"detect new conversation topic",
	"isnewtopic",
	"analyze if this message indicates a new conversation topic",
	"extract any file paths",
	"classify whether",
	"classifier",
}

// HasAuxiliaryMarker reports whether systemText contains one of Claude
// Code's own background-helper system-prompt fragments (session title,
// topic detection, summary, classifier). Exported so tiering.go's thinking-
// budget resolution can tell "a title/summary request" (confirmed by a
// live capture to force LOW thinking server-side — see tiering.go) apart
// from the broader maxTokens<=64 heuristic below, which catches any small
// request regardless of what it actually is.
func HasAuxiliaryMarker(systemText string) bool {
	sys := strings.ToLower(systemText)
	for _, m := range auxiliaryMarkers {
		if strings.Contains(sys, m) {
			return true
		}
	}
	return false
}

// ExtractMessagesText concatenates every text block across every
// message's content (string or content-block-array form) in a raw
// Claude request body. AUDIT_MITM_FLOWS_2026-12-06.md finding #1's
// third root cause: Claude Code puts some auxiliary instructions (e.g.
// a prompt-suggestion helper) in the messages array instead of the top-
// level "system" field, which HasAuxiliaryMarker alone never sees.
func ExtractMessagesText(bodyBytes []byte) string {
	var sb strings.Builder
	gjson.GetBytes(bodyBytes, "messages").ForEach(func(_, msg gjson.Result) bool {
		content := msg.Get("content")
		if content.Type == gjson.String {
			sb.WriteString(content.String())
			sb.WriteString("\n")
			return true
		}
		content.ForEach(func(_, block gjson.Result) bool {
			if t := block.Get("text"); t.Exists() {
				sb.WriteString(t.String())
				sb.WriteString("\n")
			}
			return true
		})
		return true
	})
	return sb.String()
}

// ClassifyRequestClass returns the effective request class. An explicit
// x-claude-code-request-class value always wins. Without it (hint headers
// are optional: CLAUDE_CODE_GATEWAY_HINT_HEADERS), small tool-less requests
// that look like title/summary/topic/classifier helpers are classified
// "auxiliary" so they land on the cheap tier. messagesText (optional —
// pass "" to check system only) is scanned for the same markers when
// systemText alone has no match.
func ClassifyRequestClass(reqClass, model string, maxTokens int64, hasTools bool, systemText, messagesText string) string {
	if reqClass != "" {
		return reqClass
	}
	if hasTools || maxTokens <= 0 {
		return reqClass
	}
	// systemMarker alone (not messagesText) feeds the unconstrained
	// haiku&&marker branch below: the system prompt is Claude Code's own
	// injected instruction, short and controlled, while messagesText is
	// arbitrary conversation content with no size bound in that branch —
	// AUDIT_PROJECT_2026-12-06.md finding #3: a long haiku chat that
	// merely mentions a word like "classifier" anywhere would otherwise
	// be misclassified as auxiliary/checkpoint regardless of size.
	systemMarker := HasAuxiliaryMarker(systemText)
	anyMarker := systemMarker || HasAuxiliaryMarker(messagesText)
	haiku := ModelFamily(NormalizeModelID(model)) == "haiku"
	switch {
	case maxTokens <= 64:
		return "auxiliary"
	case anyMarker && maxTokens <= 512:
		return "auxiliary"
	case haiku && systemMarker:
		return "auxiliary"
	}
	return reqClass
}
