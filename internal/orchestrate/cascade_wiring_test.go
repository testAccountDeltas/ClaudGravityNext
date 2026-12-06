package orchestrate

import (
	"testing"

	"claudgravity/internal/reqctx"
)

// TestResolveCascadeContext_AuxiliaryGetsOwnSelfRootedCascade proves the
// AUDIT_ACCOUNT_BANS_FULL_2026-12-06.md fix: an "auxiliary" request
// (title/summary generation, InstanceID=="") is its own root cascade —
// it must NOT be labeled as a subagent of the main thread, since no live
// capture has ever shown subagent_type:"auxiliary" or a parent_cascade_id
// on this path.
func TestResolveCascadeContext_AuxiliaryGetsOwnSelfRootedCascade(t *testing.T) {
	p := &reqctx.Params{SessionID: "sess-aux-test", AgentType: "auxiliary"}
	bucketKey := sessionBucketKey(p)

	casc, subagentType := resolveCascadeContext(p, bucketKey, "acc@example.com", "")
	if casc.CascadeID != casc.RootCascadeID {
		t.Fatalf("auxiliary must be self-rooted (CascadeID == RootCascadeID), got %+v", casc)
	}
	if subagentType != "" {
		t.Fatalf("auxiliary must not get a subagentType, got %q", subagentType)
	}
}

// TestResolveCascadeContext_RealSubagentIsRootedUnderMainThread proves a
// REAL subagent (InstanceID != "") still inherits root_cascade_id from
// the main thread and gets labeled with its own subagent_type — the
// pattern a live capture confirmed (subagent_type:"research").
func TestResolveCascadeContext_RealSubagentIsRootedUnderMainThread(t *testing.T) {
	p := &reqctx.Params{SessionID: "sess-sub-test", InstanceID: "inst-1", AgentType: "subagent", SubagentName: "research"}
	bucketKey := sessionBucketKey(p)

	// Advance the main thread first so its root cascade id is established.
	root := &reqctx.Params{SessionID: "sess-sub-test"}
	rootCasc, _ := resolveCascadeContext(root, sessionBucketKey(root), "acc@example.com", "")

	casc, subagentType := resolveCascadeContext(p, bucketKey, "acc@example.com", "")
	if casc.CascadeID == casc.RootCascadeID {
		t.Fatalf("a real subagent must get its OWN cascade id, distinct from its root, got %+v", casc)
	}
	if casc.RootCascadeID != rootCasc.CascadeID {
		t.Fatalf("a real subagent's RootCascadeID must equal the main thread's own CascadeID, got %q want %q", casc.RootCascadeID, rootCasc.CascadeID)
	}
	if subagentType != "research" {
		t.Fatalf("subagentType = %q, want %q", subagentType, "research")
	}
}
