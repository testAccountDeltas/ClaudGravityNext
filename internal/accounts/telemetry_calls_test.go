package accounts

import (
	"testing"
	"time"
)

// TestProjectIDForTelemetry_WaitsForInFlightProbeThenReadsRealID proves
// AUDIT_ACCOUNT_BANS_TOS_VIOLATION.md's BAN-07 fix: if a project-id probe
// is in flight for an account, projectIDForTelemetry waits for it to
// clear before reading ProjectID, so it picks up the REAL project id the
// probe resolves instead of racing it with the stale fallback.
func TestProjectIDForTelemetry_WaitsForInFlightProbeThenReadsRealID(t *testing.T) {
	const email = "ban07@example.com"
	acc := &Record{Email: email, ProjectID: fallbackProjectID}
	seedAccounts(t, acc)

	projectIDProbeInFlight.Store(email, struct{}{})
	t.Cleanup(func() { projectIDProbeInFlight.Delete(email) })

	go func() {
		time.Sleep(150 * time.Millisecond)
		globalAccountManager.mu.Lock()
		acc.ProjectID = "real-project-123"
		globalAccountManager.mu.Unlock()
		projectIDProbeInFlight.Delete(email)
	}()

	got := projectIDForTelemetry(email)
	if got != "real-project-123" {
		t.Fatalf("projectIDForTelemetry = %q, want the real project id resolved by the in-flight probe", got)
	}
}

// TestProjectIDForTelemetry_GivesUpAfterTimeoutAndUsesWhateverIsCurrent
// proves the wait is bounded: a probe that never clears must not hang
// this function forever — it should give up after telemetryProbeWait and
// return whatever ProjectID the account has at that point.
func TestProjectIDForTelemetry_GivesUpAfterTimeoutAndUsesWhateverIsCurrent(t *testing.T) {
	const email = "ban07-stuck@example.com"
	acc := &Record{Email: email, ProjectID: fallbackProjectID}
	seedAccounts(t, acc)

	projectIDProbeInFlight.Store(email, struct{}{}) // never cleared
	t.Cleanup(func() { projectIDProbeInFlight.Delete(email) })

	start := time.Now()
	got := projectIDForTelemetry(email)
	elapsed := time.Since(start)

	if got != fallbackProjectID {
		t.Fatalf("projectIDForTelemetry = %q, want the fallback since the probe never cleared", got)
	}
	if elapsed < telemetryProbeWait {
		t.Fatalf("returned after %v, want at least the full %v wait", elapsed, telemetryProbeWait)
	}
}

// TestProjectIDForTelemetry_NoInFlightProbeReturnsImmediately proves the
// common case (no probe running at all, e.g. an already-probed account on
// a routine token refresh) doesn't pay the wait at all.
func TestProjectIDForTelemetry_NoInFlightProbeReturnsImmediately(t *testing.T) {
	const email = "ban07-fast@example.com"
	acc := &Record{Email: email, ProjectID: "already-known-project"}
	seedAccounts(t, acc)

	start := time.Now()
	got := projectIDForTelemetry(email)
	elapsed := time.Since(start)

	if got != "already-known-project" {
		t.Fatalf("projectIDForTelemetry = %q, want the account's current project id", got)
	}
	if elapsed >= telemetryProbeWait {
		t.Fatalf("took %v with no in-flight probe, want to return after at most one poll interval", elapsed)
	}
}
