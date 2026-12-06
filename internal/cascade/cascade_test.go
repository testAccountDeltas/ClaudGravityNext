package cascade

import "testing"

func TestAdvance_StableIdentityAcrossCalls(t *testing.T) {
	a := Advance("conv-1", "conv-1")
	b := Advance("conv-1", "conv-1")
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
	a := Advance("conv-distinct-a", "conv-distinct-a")
	b := Advance("conv-distinct-b", "conv-distinct-b")
	if a.CascadeID == b.CascadeID || a.TrajectoryID == b.TrajectoryID {
		t.Fatal("different keys must never collide on cascade/trajectory id")
	}
}

func TestAdvance_SubagentResolvesRootCascadeFromParentKey(t *testing.T) {
	root := Advance("conv-root", "conv-root")
	sub := Advance("conv-root:inst-1", "conv-root")
	if sub.RootCascadeID != root.CascadeID {
		t.Fatalf("subagent's RootCascadeID must equal the parent's own CascadeID, got %q want %q", sub.RootCascadeID, root.CascadeID)
	}
	if sub.CascadeID == sub.RootCascadeID {
		t.Fatal("a subagent must get its own CascadeID, distinct from the root's")
	}
}

func TestAdvance_RootConversationIsItsOwnRoot(t *testing.T) {
	info := Advance("conv-self-root", "conv-self-root")
	if info.CascadeID != info.RootCascadeID {
		t.Fatalf("the main conversation's own call must have RootCascadeID == CascadeID, got %q vs %q", info.RootCascadeID, info.CascadeID)
	}
}

func TestAdvance_ParentNotYetSeenIsMintedOnFirstLookup(t *testing.T) {
	// The subagent fires before any direct call under the parent's own key
	// — root cascade id must still resolve to something stable, not "".
	sub := Advance("conv-lazy-parent:inst-1", "conv-lazy-parent")
	if sub.RootCascadeID == "" {
		t.Fatal("RootCascadeID must never be empty even if the parent key was never Advanced directly")
	}
	root := Advance("conv-lazy-parent", "conv-lazy-parent")
	if root.CascadeID != sub.RootCascadeID {
		t.Fatalf("the parent's own later Advance() must reuse the id already minted for it, got %q want %q", root.CascadeID, sub.RootCascadeID)
	}
}
