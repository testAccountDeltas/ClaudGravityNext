package tiering

import "testing"

// TestHasAuxiliaryMarker_ConversationTitleGenerator proves the marker
// AUDIT_MITM_FLOWS_2026-12-06.md's finding #1 added is actually matched —
// this is the exact phrase that caused real auxiliary/checkpoint calls to
// collapse to thinking_budget 0 instead of the confirmed LOW (2048).
func TestHasAuxiliaryMarker_ConversationTitleGenerator(t *testing.T) {
	sys := "You are a conversation title generator. The message provided is a transcript of a USER's request."
	if !HasAuxiliaryMarker(sys) {
		t.Fatal("expected the conversation-title-generator prompt to match a known marker")
	}
}

func TestHasAuxiliaryMarker_NoMatchOnOrdinaryPrompt(t *testing.T) {
	if HasAuxiliaryMarker("You are a helpful coding assistant.") {
		t.Fatal("an ordinary system prompt must not match any auxiliary marker")
	}
}
