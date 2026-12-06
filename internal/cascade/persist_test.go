package cascade

import (
	"path/filepath"
	"testing"
)

// TestSaveLoad_RestoresIdentityAndStep proves AUDIT_ACCOUNT_BANS_TOS_
// VIOLATION.md's BAN-09 fix: a saved cascade/trajectory/step survives
// being written out and read back, including the step counter — a
// restart must not reset an in-progress conversation back to step 0 with
// a brand-new cascade_id.
func TestSaveLoad_RestoresIdentityAndStep(t *testing.T) {
	key := "persist-test-" + t.Name()
	a := Advance(key, key, true, false, false)
	b := Advance(key, key, true, false, false) // step 1

	path := filepath.Join(t.TempDir(), "cascade_state.json")
	if !Save(path) {
		t.Fatal("Save reported failure")
	}

	// Simulate a restart: drop this key from the in-memory table (as if a
	// fresh process started with nothing loaded yet) before loading back.
	mu.Lock()
	if el, ok := idx[key]; ok {
		lru.Remove(el)
		delete(idx, key)
	}
	mu.Unlock()

	if n := Load(path); n == 0 {
		t.Fatal("Load restored nothing")
	}

	c := Advance(key, key, true, false, false) // should continue from step 2, same ids as a/b
	if c.CascadeID != a.CascadeID || c.TrajectoryID != a.TrajectoryID {
		t.Fatalf("restored identity mismatch: got %+v, want cascade/trajectory matching %+v", c, a)
	}
	if c.Step != b.Step+1 {
		t.Fatalf("Step = %d, want %d (continuing after the saved step, not resetting to 0)", c.Step, b.Step+1)
	}
	if c.IsNewTrajectory {
		t.Fatal("a restored entry must not be reported as a new trajectory")
	}
}

// TestLoad_DoesNotOverwriteAnAlreadyLiveEntry proves Load never clobbers
// an entry Advance has already minted in this process (e.g. a request
// that raced the startup Load call) with a stale on-disk value.
func TestLoad_DoesNotOverwriteAnAlreadyLiveEntry(t *testing.T) {
	key := "persist-live-" + t.Name()
	live := Advance(key, key, true, false, false)

	path := filepath.Join(t.TempDir(), "cascade_state.json")
	Save(path) // on-disk now matches live

	// Advance it further so the in-memory step diverges from what's on disk.
	Advance(key, key, true, false, false)
	Advance(key, key, true, false, false)
	beforeLoad := Advance(key, key, true, false, false)

	Load(path)

	after := Advance(key, key, true, false, false)
	if after.CascadeID != live.CascadeID || after.Step != beforeLoad.Step+1 {
		t.Fatalf("Load must not reset a live entry's progress: got %+v", after)
	}
}

// TestSaveLoad_RestoresExecutionID proves ExecutionID survives the same
// restart Save/Load round-trip as cascade/trajectory/step — a restart
// mid-tool-call-loop must not fabricate a new execution id for an
// in-progress agent run.
func TestSaveLoad_RestoresExecutionID(t *testing.T) {
	key := "persist-exec-" + t.Name()
	a := Advance(key, key, true, false, false)
	b := Advance(key, key, false, false, false) // same execution, tool-call continuation

	path := filepath.Join(t.TempDir(), "cascade_state.json")
	if !Save(path) {
		t.Fatal("Save reported failure")
	}

	mu.Lock()
	if el, ok := idx[key]; ok {
		lru.Remove(el)
		delete(idx, key)
	}
	mu.Unlock()

	if n := Load(path); n == 0 {
		t.Fatal("Load restored nothing")
	}

	c := Advance(key, key, false, false, false)
	if c.ExecutionID != a.ExecutionID || c.ExecutionID != b.ExecutionID {
		t.Fatalf("ExecutionID must survive a restart, got %q want %q", c.ExecutionID, a.ExecutionID)
	}
}
