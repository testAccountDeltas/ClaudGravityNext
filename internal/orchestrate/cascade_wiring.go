// Part of the orchestrate package — see pipeline.go for the package doc
// comment. Split out purely for internal/ci's 400-line file-size ceiling:
// this holds the Antigravity cascade/trajectory identity wiring
// (confirmed against a live traffic capture, docs/22 in the agyCli
// reference) that pipeline.go's Execute loop calls once per attempt.
package orchestrate

import (
	"claudgravity/internal/accounts"
	"claudgravity/internal/cascade"
	"claudgravity/internal/reqctx"
)

// sessionBucketKey is the per-conversation/subagent-instance key shared by
// session-bump bucketing (getSessionBump) and cascade identity
// (resolveCascadeContext) — same granularity session affinity already
// uses: every subagent instance gets its own bucket, and the title/
// summary "auxiliary" path gets its own so it never collapses onto the
// main thread's bucket (different model, different context).
func sessionBucketKey(p *reqctx.Params) string {
	if p.InstanceID != "" {
		return p.SessionID + ":" + p.InstanceID
	}
	if p.AgentType == "auxiliary" {
		return p.SessionID + ":aux"
	}
	return p.SessionID
}

// resolveCascadeContext resolves this call's cascade/trajectory identity
// and, for a subagent/auxiliary call, its labels.subagent_type — and, the
// first time a given key is seen, fires the real client's one-time
// writeTrajectoryAcls call for the newly minted trajectory.
func resolveCascadeContext(p *reqctx.Params, bucketKey, accessToken string) (cascade.Info, string) {
	casc := cascade.Advance(bucketKey, p.SessionID)

	subagentType := ""
	if casc.CascadeID != casc.RootCascadeID {
		subagentType = p.SubagentName
		if subagentType == "" {
			subagentType = p.AgentType
		}
	}

	if casc.IsNewTrajectory && accessToken != "" {
		accounts.WriteTrajectoryAcls(accessToken, casc.TrajectoryID)
	}

	return casc, subagentType
}
