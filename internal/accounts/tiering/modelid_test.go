package tiering

import (
	"strings"
	"testing"
)

func TestNormalizeModelID(t *testing.T) {
	cases := map[string]string{
		"Claude-Opus-4-5": "claude-opus-4-5",
		"us.anthropic.claude-sonnet-4-5-20250929-v1:0":   "claude-sonnet-4-5",
		"eu.anthropic.claude-3-5-haiku-20241022-v1:0":    "claude-3-5-haiku",
		"global.anthropic.claude-opus-4-5":               "claude-opus-4-5",
		"bedrock/anthropic.claude-3-haiku-20240307-v1:0": "claude-3-haiku",
		"vertex_ai/claude-sonnet-4@20250514":             "claude-sonnet-4",
		"vertex/claude-opus-4-1@20250805":                "claude-opus-4-1",
		"claude-3-5-sonnet-latest":                       "claude-3-5-sonnet",
		"claude-opus-4-6[1m]":                            "claude-opus-4-6",
		"claude-sonnet-4-5-20250929":                     "claude-sonnet-4-5",
		"gemini-2.5-pro":                                 "gemini-2.5-pro",
		"":                                               "",
	}
	for in, want := range cases {
		if got := NormalizeModelID(in); got != want {
			t.Errorf("NormalizeModelID(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestResolveTieringNormalisedAliases(t *testing.T) {
	for _, id := range []string{"OPUS", "us.anthropic.claude-opus-4-5-20251101-v1:0", "claude-opus-4-1@20250805", "claude-opus-4-5[1m]", "claude-3-opus-latest"} {
		m, _ := ResolveTieringAndEffort(map[string]interface{}{"model": id}, "", "")
		if m != "gemini-4-hydrogen-xhigh" {
			t.Errorf("%s -> %s, want gemini-4-hydrogen-xhigh", id, m)
		}
	}
	for _, id := range []string{"claude-fable-5-2", "fable"} {
		m, _ := ResolveTieringAndEffort(map[string]interface{}{"model": id}, "", "")
		if m != "gemini-3.5-flash-lite" {
			t.Errorf("%s -> %s, want gemini-3.5-flash-lite", id, m)
		}
	}
	m, _ := ResolveTieringAndEffort(map[string]interface{}{"model": "eu.anthropic.claude-3-5-haiku-20241022-v1:0"}, "", "")
	if m != "gemini-2.5-flash" {
		t.Errorf("haiku bedrock -> %s", m)
	}
	m, _ = ResolveTieringAndEffort(map[string]interface{}{"model": "bedrock/claude-sonnet-4-5-20250929"}, "", "")
	if m != "gemini-3.5-flash-lite" {
		t.Errorf("sonnet bedrock -> %s", m)
	}
	m, _ = ResolveTieringAndEffort(map[string]interface{}{"model": "gpt-4o"}, "", "")
	if m != "gemini-3.5-flash-lite" {
		t.Errorf("unknown -> %s", m)
	}
}

func TestCompactionWorkflowTier(t *testing.T) {
	th := map[string]interface{}{"type": "adaptive"}
	for _, class := range []string{"compaction", "workflow"} {
		m, b := ResolveTieringAndEffort(map[string]interface{}{"model": "claude-opus-4-5", "thinking": th}, class, "")
		if m != "gemini-4-hydrogen-medium" || b != 8192 {
			t.Errorf("%s opus with thinking: %s/%d", class, m, b)
		}
		m, b = ResolveTieringAndEffort(map[string]interface{}{"model": "claude-opus-4-5"}, class, "")
		if m != "gemini-4-hydrogen-medium" || b != 0 {
			t.Errorf("%s opus without thinking: %s/%d", class, m, b)
		}
		m, b = ResolveTieringAndEffort(map[string]interface{}{"model": "claude-fable-5-2", "thinking": th}, class, "")
		if m != "gemini-3.5-flash-lite" || b != 8192 {
			t.Errorf("%s fable with thinking: %s/%d", class, m, b)
		}
		m, b = ResolveTieringAndEffort(map[string]interface{}{"model": "claude-fable-5-2"}, class, "")
		if m != "gemini-3.5-flash-lite" || b != 0 {
			t.Errorf("%s fable without thinking: %s/%d", class, m, b)
		}
	}
}

func TestClassifyRequestClass(t *testing.T) {
	if got := ClassifyRequestClass("compaction", "x", 10, false, "", ""); got != "compaction" {
		t.Errorf("explicit class must win, got %q", got)
	}
	if got := ClassifyRequestClass("", "claude-haiku-4-5", 32, false, "Generate a concise title", ""); got != "auxiliary" {
		t.Errorf("title request = %q", got)
	}
	if got := ClassifyRequestClass("", "claude-sonnet-4-5", 200, false, "Write a sentence-case title for this", ""); got != "auxiliary" {
		t.Errorf("marker request = %q", got)
	}
	if got := ClassifyRequestClass("", "claude-sonnet-4-5", 200, true, "Generate a concise title", ""); got != "" {
		t.Errorf("tools present must not be auxiliary, got %q", got)
	}
	if got := ClassifyRequestClass("", "claude-sonnet-4-5", 8000, false, "You are a coding agent", ""); got != "" {
		t.Errorf("normal request = %q", got)
	}
	// AUDIT_MITM_FLOWS_2026-12-06.md finding #1's third root cause: the
	// marker can live in the messages array instead of system.
	if got := ClassifyRequestClass("", "claude-haiku-4-5", 200, false, "", "Generate a concise title for this"); got != "auxiliary" {
		t.Errorf("messages-only marker request = %q", got)
	}
}

// TestExtractMessagesText proves the helper AUDIT_MITM_FLOWS_2026-12-06.md
// finding #1's fix relies on: it finds marker text regardless of whether
// a message's content is the old bare-string form or the content-block
// array form, and ignores non-text blocks.
func TestExtractMessagesText(t *testing.T) {
	body := []byte(`{"messages":[
		{"role":"user","content":"plain string content"},
		{"role":"user","content":[{"type":"text","text":"block form content"},{"type":"tool_result","tool_use_id":"t1"}]}
	]}`)
	got := ExtractMessagesText(body)
	if !strings.Contains(got, "plain string content") || !strings.Contains(got, "block form content") {
		t.Fatalf("expected both message texts extracted, got %q", got)
	}
}

// TestClassifyRequestClass_LongHaikuChatMentioningAMarkerWordStaysMain
// proves AUDIT_PROJECT_2026-12-06.md finding #3: a long, ordinary haiku
// conversation that happens to mention a marker word (e.g. "classifier")
// somewhere in its history must NOT be misclassified as auxiliary - only
// a markER match in the (short, Claude-Code-controlled) system prompt
// may feed the unconstrained haiku branch; a match in arbitrary message
// content only counts when the request is also small (maxTokens<=512).
func TestClassifyRequestClass_LongHaikuChatMentioningAMarkerWordStaysMain(t *testing.T) {
	longChat := strings.Repeat("ordinary conversation text. ", 200) + "by the way, what's a classifier?"
	if got := ClassifyRequestClass("", "claude-haiku-4-5", 4096, false, "You are a helpful coding assistant.", longChat); got != "" {
		t.Errorf("long haiku chat mentioning a marker word = %q, want unclassified (main)", got)
	}
	// The same marker word IN THE SYSTEM PROMPT still counts, regardless
	// of maxTokens - that's Claude Code's own controlled instruction, not
	// arbitrary conversation content.
	if got := ClassifyRequestClass("", "claude-haiku-4-5", 4096, false, "You are a classifier.", ""); got != "auxiliary" {
		t.Errorf("system-prompt marker on haiku = %q, want auxiliary", got)
	}
}
