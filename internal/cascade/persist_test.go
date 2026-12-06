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
	a := Advance(key, key)
	b := Advance(key, key) // step 1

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

	c := Advance(key, key) // should continue from step 2, same ids as a/b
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
	live := Advance(key, key)

	path := filepath.Join(t.TempDir(), "cascade_state.json")
	Save(path) // on-disk now matches live

	// Advance it further so the in-memory step diverges from what's on disk.
	Advance(key, key)
	Advance(key, key)
	beforeLoad := Advance(key, key)

	Load(path)

	after := Advance(key, key)
	if after.CascadeID != live.CascadeID || after.Step != beforeLoad.Step+1 {
		t.Fatalf("Load must not reset a live entry's progress: got %+v", after)
	}
}
