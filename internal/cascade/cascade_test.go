package cascade

import (
	"testing"

	"github.com/google/uuid"
)

func TestAdvance_StableIdentityAcrossCalls(t *testing.T) {
	// A fresh key per run: Advance's state is a process-lifetime global
	// map (matching internal/accounts/selector.go's own affinity LRU), so
	// a literal key here would collide with itself across `go test
	// -count=2`'s repeated run of this same test in one process, carrying
	// over the previous run's step/IsNewTrajectory state.
	key := "conv-" + uuid.NewString()
	a := Advance(key, key, true, false, false)
	b := Advance(key, key, true, false, false)
	if a.CascadeID != b.CascadeID || a.TrajectoryID != b.TrajectoryID {
		t.Fatalf("same key must reuse the same cascade/trajectory id, got %+v then %+v", a, b)
	}
	if a.Step != 0 || b.Step != 1 {
		t.Fatalf("step must increase by 1 each call, got %d then %d", a.Step, b.Step)
	}
	if !a.IsNewTrajectory || b.IsNewTrajectory {
		t.Fatalf("only the first Advance() call for a key is a new trajectory, got %v then %v", a.IsNewTrajectory, b.IsNewTrajectory)
	}
}

func TestAdvance_DistinctKeysGetDistinctIdentities(t *testing.T) {
	a := Advance("conv-distinct-a", "conv-distinct-a", true, false, false)
	b := Advance("conv-distinct-b", "conv-distinct-b", true, false, false)
	if a.CascadeID == b.CascadeID || a.TrajectoryID == b.TrajectoryID {
		t.Fatal("different keys must never collide on cascade/trajectory id")
	}
}

func TestAdvance_SubagentResolvesRootCascadeFromParentKey(t *testing.T) {
	root := Advance("conv-root", "conv-root", true, false, false)
	sub := Advance("conv-root:inst-1", "conv-root", true, false, false)
	if sub.RootCascadeID != root.CascadeID {
		t.Fatalf("subagent's RootCascadeID must equal the parent's own CascadeID, got %q want %q", sub.RootCascadeID, root.CascadeID)
	}
	if sub.CascadeID == sub.RootCascadeID {
		t.Fatal("a subagent must get its own CascadeID, distinct from the root's")
	}
}

func TestAdvance_RootConversationIsItsOwnRoot(t *testing.T) {
	info := Advance("conv-self-root", "conv-self-root", true, false, false)
	if info.CascadeID != info.RootCascadeID {
		t.Fatalf("the main conversation's own call must have RootCascadeID == CascadeID, got %q vs %q", info.RootCascadeID, info.CascadeID)
	}
}

func TestAdvance_ParentNotYetSeenIsMintedOnFirstLookup(t *testing.T) {
	// The subagent fires before any direct call under the parent's own key
	// — root cascade id must still resolve to something stable, not "".
	sub := Advance("conv-lazy-parent:inst-1", "conv-lazy-parent", true, false, false)
	if sub.RootCascadeID == "" {
		t.Fatal("RootCascadeID must never be empty even if the parent key was never Advanced directly")
	}
	root := Advance("conv-lazy-parent", "conv-lazy-parent", true, false, false)
	if root.CascadeID != sub.RootCascadeID {
		t.Fatalf("the parent's own later Advance() must reuse the id already minted for it, got %q want %q", root.CascadeID, sub.RootCascadeID)
	}
}

func TestAdvance_ExecutionIDStaysStableUntilNextFreshTurn(t *testing.T) {
	key := "conv-" + uuid.NewString()
	a := Advance(key, key, true, false, false)
	b := Advance(key, key, false, false, false)
	c := Advance(key, key, false, false, false)
	if a.ExecutionID == "" {
		t.Fatal("a fresh user turn must mint a non-empty ExecutionID")
	}
	if b.ExecutionID != a.ExecutionID || c.ExecutionID != a.ExecutionID {
		t.Fatalf("tool-call continuations (freshUserTurn=false) must keep the same ExecutionID, got %q, %q, %q", a.ExecutionID, b.ExecutionID, c.ExecutionID)
	}
	d := Advance(key, key, true, false, false)
	if d.ExecutionID == a.ExecutionID {
		t.Fatal("the next fresh user turn must mint a new ExecutionID")
	}
}

func TestAdvance_FirstCallMintsExecutionIDEvenIfNotFreshTurn(t *testing.T) {
	key := "conv-" + uuid.NewString()
	info := Advance(key, key, false, false, false)
	if info.ExecutionID == "" {
		t.Fatal("the very first call for a key must still mint an ExecutionID even if freshUserTurn is false")
	}
}

// TestAdvance_UsedClaudeAndUsedNonGeminiAreStickyPerCascade proves
// AUDIT_MITM_FLOWS_2026-12-06.md finding #8: once a cascade's call uses
// a claude-*/non-gemini model, UsedClaude/UsedNonGemini stay true for
// every later call in the SAME cascade even after switching back to a
// gemini-* model — confirmed against a live traffic capture.
func TestAdvance_UsedClaudeAndUsedNonGeminiAreStickyPerCascade(t *testing.T) {
	key := "conv-" + uuid.NewString()
	a := Advance(key, key, true, false, false)
	if a.UsedClaude || a.UsedNonGemini {
		t.Fatalf("a gemini-only call must not report used_claude/used_non_gemini, got %+v", a)
	}
	b := Advance(key, key, false, true, true)
	if !b.UsedClaude || !b.UsedNonGemini {
		t.Fatalf("a claude call must report both flags true, got %+v", b)
	}
	c := Advance(key, key, false, false, false)
	if !c.UsedClaude || !c.UsedNonGemini {
		t.Fatalf("switching back to gemini must keep both flags sticky true, got %+v", c)
	}

	// A different cascade key must start fresh, unaffected by the one above.
	other := Advance("conv-"+uuid.NewString(), "", true, false, false)
	if other.UsedClaude || other.UsedNonGemini {
		t.Fatalf("an unrelated cascade must not inherit stickiness, got %+v", other)
	}
}
