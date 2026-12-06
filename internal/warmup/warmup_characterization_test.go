// Phase 1 characterization test for the ported (partial) warmup package —
// proves the three error classifiers and WrapAntigravityPayload behave as
// in v1.
package warmup

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/tidwall/gjson"

	"claudgravity/internal/cascade"
)

func TestIsAntigravityLocationGateError_MatchesOnlyThatMessage(t *testing.T) {
	if !IsAntigravityLocationGateError(http.StatusBadRequest, "User location is not supported for the API use.") {
		t.Fatal("exact location-gate message must match")
	}
	if !IsAntigravityLocationGateError(http.StatusBadRequest, "USER LOCATION IS NOT SUPPORTED") {
		t.Fatal("match must be case-insensitive")
	}
	if IsAntigravityLocationGateError(http.StatusTooManyRequests, "User location is not supported") {
		t.Fatal("must require status 400, not just the message text")
	}
	if IsAntigravityLocationGateError(http.StatusBadRequest, "some other 400 error") {
		t.Fatal("must not match unrelated 400 errors")
	}
}

func TestIsTransientNetworkError_MatchesNetworkMarkersOnly(t *testing.T) {
	transient := []string{
		"dial tcp 1.2.3.4:443: connect: connection refused",
		"lookup daily-cloudcode-pa.sandbox.googleapis.com: no such host",
		"read: connection reset by peer",
		"context deadline exceeded",
	}
	for _, msg := range transient {
		if !IsTransientNetworkError(http.StatusBadGateway, msg) {
			t.Errorf("expected %q to be classified as a transient network error", msg)
		}
	}
	if IsTransientNetworkError(http.StatusTooManyRequests, "dial tcp: connection refused") {
		t.Fatal("must require status 502 — this is a verdict on the client's own Do() failure, not a real upstream status")
	}
	if IsTransientNetworkError(http.StatusBadGateway, "upstream returned 502 Bad Gateway") {
		t.Fatal("a REAL 502 from the upstream (no network-error marker) must not be classified as transient-network")
	}
}

func TestIsSessionTokenWallError_MatchesTokenCeilingMessages(t *testing.T) {
	if !IsSessionTokenWallError(http.StatusBadRequest, "request exceeds the maximum number of tokens allowed") {
		t.Fatal("expected the token-ceiling phrase to match")
	}
	if !IsSessionTokenWallError(http.StatusBadRequest, "limit of 1048576 tokens exceeded") {
		t.Fatal("expected the literal 1048576 ceiling number to match")
	}
	if IsSessionTokenWallError(http.StatusTooManyRequests, "exceeds the maximum number of tokens") {
		t.Fatal("must require status 400, not a 429 quota error")
	}
}

func TestWrapAntigravityPayload_StructureAndDefaults(t *testing.T) {
	payload := []byte(`{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`)
	wrapped := WrapAntigravityPayload("gemini-2.5-flash", payload, "", 0, "", WrapOptions{})

	var v map[string]interface{}
	if err := json.Unmarshal(wrapped, &v); err != nil {
		t.Fatalf("wrapped payload is not valid JSON: %v", err)
	}
	if v["project"] != "aicode-consumers" {
		t.Fatalf("empty projectID must default to aicode-consumers, got %v", v["project"])
	}
	if v["model"] != "gemini-2.5-flash" {
		t.Fatalf("model must be preserved, got %v", v["model"])
	}
	if v["userAgent"] != "antigravity" {
		t.Fatalf("fixed envelope fields changed from v1: %+v", v)
	}
	// requestType must be "agent" — see payload.go's comment: a live
	// traffic capture of the real agy.exe client confirmed it always
	// sends this field on the generation path.
	if v["requestType"] != "agent" {
		t.Fatalf("requestType must be \"agent\", got %v", v["requestType"])
	}
	labels, _ := v["request"].(map[string]interface{})["labels"].(map[string]interface{})
	if labels == nil {
		t.Fatal("request.labels must be present")
	}
	for _, key := range []string{"cascade_id", "root_cascade_id", "trajectory_id", "last_step_index", "request_id", "model_enum", "trajectory_source", "used_claude", "used_claude_conservative", "used_non_gemini_model"} {
		if _, ok := labels[key]; !ok {
			t.Errorf("request.labels.%s must be present", key)
		}
	}
	reqID, _ := v["requestId"].(string)
	// format: "agent/<convo-seg>/<ts-ms>/<uuid>/1"
	parts := strings.SplitN(reqID, "/", 5)
	if len(parts) != 5 || parts[0] != "agent" {
		t.Fatalf("requestId must be in cascade format agent/<convo>/<ts>/<uuid>/1, got %q", reqID)
	}
	sessionID := gjson.GetBytes(wrapped, "request.sessionId").String()
	if sessionID == "" {
		t.Fatal("request.sessionId must be set")
	}
}

func TestWrapAntigravityPayload_PreservesCustomProjectID(t *testing.T) {
	payload := []byte(`{"contents":[]}`)
	wrapped := WrapAntigravityPayload("gemini-2.5-flash", payload, "my-real-project", 0, "", WrapOptions{})
	if got := gjson.GetBytes(wrapped, "project").String(); got != "my-real-project" {
		t.Fatalf("a non-empty projectID must be preserved, got %q", got)
	}
}

func TestWrapAntigravityPayload_SessionIDStableAcrossCalls(t *testing.T) {
	payload := []byte(`{"contents":[{"role":"user","parts":[{"text":"same text"}]}]}`)
	id1 := gjson.GetBytes(WrapAntigravityPayload("m", payload, "", 0, "", WrapOptions{}), "request.sessionId").String()
	id2 := gjson.GetBytes(WrapAntigravityPayload("m", payload, "", 0, "", WrapOptions{}), "request.sessionId").String()
	if id1 != id2 {
		t.Fatalf("same payload/generation must produce the same sessionId (prefix-cache stability), got %q then %q", id1, id2)
	}
}

// TestWrapAntigravityPayload_UsedClaudeLabelsFollowTheResolvedModel proves
// labels.used_claude/used_claude_conservative/used_non_gemini_model track
// the ACTUAL resolved model for this call, not the client's origin —
// confirmed against two live traffic captures: an all-Gemini session had
// all three "false" throughout, and a claude-opus-5-5-medium session had
// all three "true" throughout (used_claude_conservative always matching
// used_claude exactly in both).
func TestWrapAntigravityPayload_UsedClaudeLabelsFollowTheResolvedModel(t *testing.T) {
	payload := []byte(`{"contents":[]}`)
	for _, tc := range []struct {
		model               string
		wantClaude, wantNon bool
	}{
		{"gemini-4-hydrogen-medium", false, false},
		{"claude-opus-5-5-medium", true, true},
	} {
		wrapped := WrapAntigravityPayload(tc.model, payload, "", 0, "", WrapOptions{})
		if got := gjson.GetBytes(wrapped, "request.labels.used_claude").String(); got != boolStr(tc.wantClaude) {
			t.Errorf("%s: used_claude = %q, want %q", tc.model, got, boolStr(tc.wantClaude))
		}
		if got := gjson.GetBytes(wrapped, "request.labels.used_claude_conservative").String(); got != boolStr(tc.wantClaude) {
			t.Errorf("%s: used_claude_conservative = %q, want %q", tc.model, got, boolStr(tc.wantClaude))
		}
		if got := gjson.GetBytes(wrapped, "request.labels.used_non_gemini_model").String(); got != boolStr(tc.wantNon) {
			t.Errorf("%s: used_non_gemini_model = %q, want %q", tc.model, got, boolStr(tc.wantNon))
		}
	}
}

func boolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

// TestWrapAntigravityPayload_CascadeIdentityDrivesRequestIDAndLabels proves
// the WrapOptions.Cascade identity (cascade_id/trajectory_id/step) flows
// through into both requestId's segments and the labels block exactly as
// confirmed against a live traffic capture (docs/22 in the agyCli
// reference): requestId's cascade/trajectory segments equal
// labels.cascade_id/trajectory_id, and requestId's step equals
// labels.last_step_index + 1.
func TestWrapAntigravityPayload_CascadeIdentityDrivesRequestIDAndLabels(t *testing.T) {
	payload := []byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`)
	casc := cascade.Info{CascadeID: "casc-1", RootCascadeID: "casc-1", TrajectoryID: "traj-1", Step: 4}
	wrapped := WrapAntigravityPayload("gemini-3.8-flash", payload, "", 0, "", WrapOptions{Cascade: casc})

	if got := gjson.GetBytes(wrapped, "requestId").String(); !strings.HasPrefix(got, "agent/casc-1/") || !strings.HasSuffix(got, "/traj-1/5") {
		t.Fatalf("requestId must carry the cascade/trajectory ids and step+1, got %q", got)
	}
	if got := gjson.GetBytes(wrapped, "request.labels.cascade_id").String(); got != "casc-1" {
		t.Fatalf("labels.cascade_id = %q", got)
	}
	if got := gjson.GetBytes(wrapped, "request.labels.trajectory_id").String(); got != "traj-1" {
		t.Fatalf("labels.trajectory_id = %q", got)
	}
	if got := gjson.GetBytes(wrapped, "request.labels.last_step_index").String(); got != "4" {
		t.Fatalf("labels.last_step_index = %q, want \"4\"", got)
	}
}

// TestWrapAntigravityPayload_ExecutionIDLabel proves labels.last_execution_id
// is carried through verbatim when Cascade.ExecutionID is set, and omitted
// entirely when it's empty (an unresolved cascade, or a call site that
// never advanced through cascade.Advance).
func TestWrapAntigravityPayload_ExecutionIDLabel(t *testing.T) {
	payload := []byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`)

	withExec := cascade.Info{CascadeID: "casc-1", RootCascadeID: "casc-1", TrajectoryID: "traj-1", Step: 0, ExecutionID: "exec-1"}
	wrapped := WrapAntigravityPayload("gemini-3.8-flash", payload, "", 0, "", WrapOptions{Cascade: withExec})
	if got := gjson.GetBytes(wrapped, "request.labels.last_execution_id").String(); got != "exec-1" {
		t.Fatalf("labels.last_execution_id = %q, want %q", got, "exec-1")
	}

	noExec := cascade.Info{CascadeID: "casc-2", RootCascadeID: "casc-2", TrajectoryID: "traj-2", Step: 0}
	wrapped2 := WrapAntigravityPayload("gemini-3.8-flash", payload, "", 0, "", WrapOptions{Cascade: noExec})
	if gjson.GetBytes(wrapped2, "request.labels.last_execution_id").Exists() {
		t.Fatal("labels.last_execution_id must be omitted when ExecutionID is empty")
	}
}

// TestWrapAntigravityPayload_SubagentCarriesParentAndType proves a
// subagent call (RootCascadeID != CascadeID) attaches parent_cascade_id/
// subagent_type, and the root conversation's own call (RootCascadeID ==
// CascadeID) never does — confirmed against the live capture, which only
// ever showed these two fields on subagent trajectories.
func TestWrapAntigravityPayload_SubagentCarriesParentAndType(t *testing.T) {
	payload := []byte(`{"contents":[]}`)

	sub := cascade.Info{CascadeID: "sub-casc", RootCascadeID: "root-casc", TrajectoryID: "sub-traj", Step: 0}
	wrapped := WrapAntigravityPayload("gemini-3.8-flash", payload, "", 0, "", WrapOptions{Cascade: sub, SubagentType: "research"})
	if got := gjson.GetBytes(wrapped, "request.labels.parent_cascade_id").String(); got != "root-casc" {
		t.Fatalf("subagent call must carry parent_cascade_id = root-casc, got %q", got)
	}
	if got := gjson.GetBytes(wrapped, "request.labels.subagent_type").String(); got != "research" {
		t.Fatalf("subagent call must carry subagent_type = research, got %q", got)
	}

	root := cascade.Info{CascadeID: "root-casc", RootCascadeID: "root-casc", TrajectoryID: "root-traj", Step: 0}
	wrapped = WrapAntigravityPayload("gemini-3.8-flash", payload, "", 0, "", WrapOptions{Cascade: root})
	if gjson.GetBytes(wrapped, "request.labels.parent_cascade_id").Exists() {
		t.Fatal("the root conversation's own call must not carry parent_cascade_id")
	}
}
