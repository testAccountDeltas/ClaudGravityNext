package tiering

import "strings"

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

// ClassifyRequestClass returns the effective request class. An explicit
// x-claude-code-request-class value always wins. Without it (hint headers
// are optional: CLAUDE_CODE_GATEWAY_HINT_HEADERS), small tool-less requests
// that look like title/summary/topic/classifier helpers are classified
// "auxiliary" so they land on the cheap tier.
func ClassifyRequestClass(reqClass, model string, maxTokens int64, hasTools bool, systemText string) string {
	if reqClass != "" {
		return reqClass
	}
	if hasTools || maxTokens <= 0 {
		return reqClass
	}
	marker := HasAuxiliaryMarker(systemText)
	haiku := ModelFamily(NormalizeModelID(model)) == "haiku"
	switch {
	case maxTokens <= 64:
		return "auxiliary"
	case marker && maxTokens <= 512:
		return "auxiliary"
	case haiku && marker:
		return "auxiliary"
	}
	return reqClass
}
