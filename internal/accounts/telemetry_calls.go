// Part of the accounts package — fire-and-forget background CloudCode
// calls the real agy.exe client makes once per account session (confirmed
// against a live traffic capture, docs/22 in the agyCli reference):
// fetchAdminControls, fetchUserInfo, listExperiments, each {"project":"<pid>"}.
// Nothing in this gateway reads their responses; they exist purely so an
// account's traffic shape includes calls a real client always makes —
// a client that NEVER makes them is itself a fingerprint. writeTrajectoryAcls
// (per-new-trajectory, not per-account) is not covered here: it needs
// per-conversation trajectory tracking this gateway doesn't have yet.
package accounts

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"sync"
	"testing"
	"time"
)

// telemetryProbeWait/telemetryProbePoll bound how long
// fireBackgroundTelemetryCalls waits for a concurrently running
// triggerProjectIDProbe before giving up and using whatever ProjectID the
// account currently has. Capped well under the probe's own 45s budget:
// these calls are low-priority fire-and-forget noise, not worth stalling
// a fresh-login goroutine for the full onboardUser poll window.
const (
	telemetryProbeWait = 5 * time.Second
	telemetryProbePoll = 100 * time.Millisecond
)

var telemetryFiredOnce sync.Map // email -> struct{}

// projectIDForTelemetry waits briefly for a concurrently running
// triggerProjectIDProbe to finish (AUDIT_ACCOUNT_BANS_TOS_VIOLATION.md
// BAN-07), then returns the account's current ProjectID — the real one if
// the probe resolved it in time, otherwise whatever fallback the account
// still has. Extracted from fireBackgroundTelemetryCalls as its own
// (network-free) function so the wait/read logic can be unit tested
// without the testing.Testing() guard on the HTTP calls around it.
func projectIDForTelemetry(email string) string {
	// Sleep before each check, not after: triggerProjectIDProbe is
	// itself started via `go am.triggerProjectIDProbe(...)` at one call
	// site, so its own LoadOrStore into projectIDProbeInFlight may not
	// have run yet the instant this function starts — checking before
	// ever sleeping could see "not in flight" simply because the other
	// goroutine hasn't been scheduled yet, not because the probe already
	// finished.
	for waited := time.Duration(0); waited < telemetryProbeWait; waited += telemetryProbePoll {
		time.Sleep(telemetryProbePoll)
		if _, inFlight := projectIDProbeInFlight.Load(email); !inFlight {
			break
		}
	}
	globalAccountManager.mu.RLock()
	defer globalAccountManager.mu.RUnlock()
	if acc, ok := globalAccountManager.accounts[email]; ok {
		return acc.ProjectID
	}
	return fallbackProjectID
}

var backgroundTelemetryCalls = []string{
	"fetchAdminControls",
	"fetchUserInfo",
	"listExperiments",
}

// WriteTrajectoryAcls fires the real agy.exe client's once-per-new-
// trajectory call (confirmed against a live traffic capture, docs/22 in
// the agyCli reference: body is exactly {"trajectoryId":"<uuid>"}, one
// call per newly minted trajectory_id). Fire-and-forget like the calls
// above — nothing depends on it succeeding.
func WriteTrajectoryAcls(accessToken, trajectoryID string) {
	if testing.Testing() {
		// A real HTTP call fired from a background goroutine can outlive
		// the test that triggered it (RefreshAccessToken succeeding) and
		// land on whatever http.Client a LATER, unrelated test has
		// swapped in via SetHTTPClientForTest — inflating that test's own
		// exact-call-count assertions nondeterministically under
		// `go test -shuffle=on`. Nothing in this package tests this
		// function's own behavior, so skipping it entirely under test is
		// a clean, idiomatic no-op (testing.Testing(), Go 1.21+) rather
		// than threading a disable flag through every test helper that
		// counts HTTP calls.
		return
	}
	body, err := json.Marshal(map[string]string{"trajectoryId": trajectoryID})
	if err != nil {
		return
	}
	go func() {
		req, err := http.NewRequest(http.MethodPost, QuotaHosts[0]+"/v1internal:writeTrajectoryAcls", bytes.NewReader(body))
		if err != nil {
			return
		}
		req.Header.Set("Authorization", "Bearer "+accessToken)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", AntigravityUserAgent)
		resp, err := httpClient().Do(req)
		if err != nil {
			return
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}()
}

// fireBackgroundTelemetryCalls sends the passive calls above once per
// account per process lifetime. Best-effort: every error is dropped
// silently, since no code path depends on these ever succeeding.
//
// It does NOT take a projectID: a fresh login's record is seeded with the
// generic fallbackProjectID ("aicode-consumers") and only gets its real
// project id once triggerProjectIDProbe's own goroutine resolves it —
// firing these calls with a snapshot taken before that probe finishes
// sent the placeholder project id to Google (AUDIT_ACCOUNT_BANS_TOS_
// VIOLATION.md BAN-07). Waiting briefly for the probe and reading the
// account's CURRENT ProjectID at send time picks up the real one once
// it's known, the same way the probe's own callers already do.
func fireBackgroundTelemetryCalls(email, accessToken string) {
	if testing.Testing() {
		// See the identical guard in WriteTrajectoryAcls above.
		return
	}
	if _, loaded := telemetryFiredOnce.LoadOrStore(email, struct{}{}); loaded {
		return
	}
	go func() {
		projectID := projectIDForTelemetry(email)

		body, err := json.Marshal(map[string]string{"project": projectID})
		if err != nil {
			return
		}
		host := QuotaHosts[0]
		client := httpClient()
		for _, ep := range backgroundTelemetryCalls {
			req, err := http.NewRequest(http.MethodPost, host+"/v1internal:"+ep, bytes.NewReader(body))
			if err != nil {
				continue
			}
			req.Header.Set("Authorization", "Bearer "+accessToken)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("User-Agent", AntigravityUserAgent)
			resp, err := client.Do(req)
			if err != nil {
				continue
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
		}
	}()
}
