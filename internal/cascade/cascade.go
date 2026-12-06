// Package cascade tracks the per-conversation cascade_id/trajectory_id/
// step identity the real agy.exe client maintains for the lifetime of one
// agent run (confirmed against a live traffic capture, docs/22 in the
// agyCli reference): cascade_id and trajectory_id are minted ONCE per
// conversation (or per subagent instance — each gets its own, with
// root_cascade_id pointing back at the top-level conversation's own
// cascade_id) and stay fixed for every subsequent call in it; the step
// index only ever increases.
//
// This gateway increments step by 1 per outbound call rather than
// replicating the real client's internal step-accounting exactly (which
// also counts purely IDE-side actions this gateway never sees, and was
// observed advancing by 2-3 per visible turn in the capture) — a
// documented simplification, not a claim of exact step-number parity.
package cascade

import (
	"container/list"
	"sync"

	"github.com/google/uuid"
)

// maxEntries bounds memory on a long-lived process, mirroring the same
// LRU-with-capacity pattern internal/accounts/selector.go uses for its
// session-affinity map: evict the conversation that's gone longest
// without a call, never an arbitrary one.
const maxEntries = 1000

type state struct {
	key           string
	cascadeID     string
	trajectoryID  string
	step          int
	executionID   string
	usedClaude    bool
	usedNonGemini bool
}

// Info is one call's resolved cascade identity.
type Info struct {
	CascadeID       string
	RootCascadeID   string
	TrajectoryID    string
	Step            int // 0-based; requestId's step segment is Step+1
	IsNewTrajectory bool
	// ExecutionID is labels.last_execution_id: a fresh id minted whenever
	// freshUserTurn is true, held stable across every subsequent call in
	// the same agent run (tool-call round-trips included) until the next
	// one. Semantics confirmed against a live traffic capture
	// (captures_live_2026-12-06 in the agyCli reference): the real
	// client's execution id changes exactly when the newest content is a
	// genuine user-authored request, not a tool result or an
	// injected <SYSTEM_MESSAGE> continuation.
	ExecutionID string
	// UsedClaude and UsedNonGemini are sticky for this cascade: once a
	// call in it used a claude-*/non-gemini model, every LATER call in
	// the same cascade keeps reporting true even after switching back to
	// a gemini-* model. Confirmed against a live traffic capture
	// (AUDIT_MITM_FLOWS_2026-12-06.md finding #8): gemini-4-hydrogen
	// calls after one claude-opus-5-5-medium call in the same cascade_id
	// kept labels.used_claude/used_claude_conservative/
	// used_non_gemini_model all "true", not reverting to "false".
	UsedClaude    bool
	UsedNonGemini bool
}

var (
	mu  sync.Mutex
	lru = list.New() // front = most recently used
	idx = make(map[string]*list.Element)
)

// ensureLocked returns key's state, minting a fresh cascade/trajectory id
// pair and marking it most-recently-used if it doesn't exist yet. Caller
// must hold mu.
func ensureLocked(key string) *state {
	if el, ok := idx[key]; ok {
		lru.MoveToFront(el)
		return el.Value.(*state)
	}
	s := &state{key: key, cascadeID: uuid.NewString(), trajectoryID: uuid.NewString()}
	idx[key] = lru.PushFront(s)
	if lru.Len() > maxEntries {
		oldest := lru.Back()
		if oldest != nil {
			lru.Remove(oldest)
			delete(idx, oldest.Value.(*state).key)
		}
	}
	return s
}

// Advance returns key's cascade/trajectory identity for one outbound call
// and increments its step counter. key identifies the conversation or
// subagent instance (same granularity as session affinity — distinct
// subagent instances get distinct keys, matching the real client minting
// a separate cascade/trajectory per subagent). parentKey is the ROOT
// conversation's own key — equal to key for the main agent, and used only
// to resolve RootCascadeID for a subagent call; pass "" if there is no
// separate root. freshUserTurn mints a new ExecutionID (see Info) when
// true; otherwise the previous one (if any) carries over unchanged.
// modelUsesClaude/modelIsNonGemini report THIS call's own resolved
// model, OR'd into the cascade's sticky UsedClaude/UsedNonGemini (see
// Info) rather than replacing it.
func Advance(key, parentKey string, freshUserTurn bool, modelUsesClaude, modelIsNonGemini bool) Info {
	mu.Lock()
	defer mu.Unlock()

	s := ensureLocked(key)
	isNew := s.step == 0
	s.step++

	if freshUserTurn || s.executionID == "" {
		s.executionID = uuid.NewString()
	}
	s.usedClaude = s.usedClaude || modelUsesClaude
	s.usedNonGemini = s.usedNonGemini || modelIsNonGemini

	root := s.cascadeID
	if parentKey != "" && parentKey != key {
		root = ensureLocked(parentKey).cascadeID
	}

	return Info{
		CascadeID:       s.cascadeID,
		RootCascadeID:   root,
		TrajectoryID:    s.trajectoryID,
		Step:            s.step - 1,
		IsNewTrajectory: isNew,
		ExecutionID:     s.executionID,
		UsedClaude:      s.usedClaude,
		UsedNonGemini:   s.usedNonGemini,
	}
}
