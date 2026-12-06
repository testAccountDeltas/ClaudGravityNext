// Part of the cascade package — see cascade.go. The cascade_id/
// trajectory_id/step table lived only in memory, so a gateway restart mid-
// conversation minted a brand-new cascade identity for an already-long
// conversation — a real agy.exe process keeps the SAME identity for hours
// (confirmed in a live traffic capture spanning 9+ hours on one
// trajectory_id), and only ever changes it by actually restarting, which a
// gateway redeploy is not from the conversation's own point of view
// (AUDIT_ACCOUNT_BANS_TOS_VIOLATION.md BAN-09). Persisted the same way
// internal/accounts' session affinity table already is: a small JSON file,
// written periodically and on shutdown, read back at start-up.
package cascade

import (
	"encoding/json"
	"os"
	"time"

	"claudgravity/internal/atomicfile"
	"claudgravity/internal/logx"
)

type fileEntry struct {
	Key           string `json:"key"`
	CascadeID     string `json:"cascade_id"`
	TrajectoryID  string `json:"trajectory_id"`
	Step          int    `json:"step"`
	ExecutionID   string `json:"execution_id,omitempty"`
	UsedClaude    bool   `json:"used_claude,omitempty"`
	UsedNonGemini bool   `json:"used_non_gemini,omitempty"`
}

type file struct {
	// Entries run from least to most recently used, so loading them in
	// order rebuilds the same LRU (same convention as accounts/
	// affinity_persist.go's own file format).
	Entries []fileEntry `json:"entries"`
}

func snapshotLocked() file {
	var f file
	for el := lru.Back(); el != nil; el = el.Prev() {
		s := el.Value.(*state)
		f.Entries = append(f.Entries, fileEntry{Key: s.key, CascadeID: s.cascadeID, TrajectoryID: s.trajectoryID, Step: s.step, ExecutionID: s.executionID, UsedClaude: s.usedClaude, UsedNonGemini: s.usedNonGemini})
	}
	return f
}

// Save writes the current table to path. It reports whether a file was
// written.
func Save(path string) bool {
	mu.Lock()
	snap := snapshotLocked()
	mu.Unlock()
	b, err := json.Marshal(snap)
	if err != nil {
		return false
	}
	if err := atomicfile.WriteFile(path, b); err != nil {
		logx.LogGateway("[Cascade] could not save %s: %v", path, err)
		return false
	}
	return true
}

// Load restores entries written by Save, oldest first. It returns the
// number restored.
func Load(path string) int {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	var f file
	if json.Unmarshal(b, &f) != nil {
		return 0
	}
	mu.Lock()
	defer mu.Unlock()
	n := 0
	for _, e := range f.Entries {
		if e.Key == "" || e.CascadeID == "" || e.TrajectoryID == "" {
			continue
		}
		if _, exists := idx[e.Key]; exists {
			continue
		}
		s := &state{key: e.Key, cascadeID: e.CascadeID, trajectoryID: e.TrajectoryID, step: e.Step, executionID: e.ExecutionID, usedClaude: e.UsedClaude, usedNonGemini: e.UsedNonGemini}
		idx[e.Key] = lru.PushFront(s)
		if lru.Len() > maxEntries {
			if oldest := lru.Back(); oldest != nil {
				lru.Remove(oldest)
				delete(idx, oldest.Value.(*state).key)
			}
		}
		n++
	}
	return n
}

// StartPersistence restores the table from path and then saves it every
// interval until the process ends. Call it once at start-up, after Load
// would find anything worth restoring (i.e. any time before the first
// real request, since Advance mints fresh entries on demand regardless).
func StartPersistence(path string, interval time.Duration) {
	if n := Load(path); n > 0 {
		logx.LogGateway("[Cascade] restored %d cascade/trajectory binding(s) from %s", n, path)
	}
	go func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		for range t.C {
			Save(path)
		}
	}()
}
