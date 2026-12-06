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
)

var telemetryFiredOnce sync.Map // email -> struct{}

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
func fireBackgroundTelemetryCalls(email, accessToken, projectID string) {
	if testing.Testing() {
		// See the identical guard in WriteTrajectoryAcls above.
		return
	}
	if _, loaded := telemetryFiredOnce.LoadOrStore(email, struct{}{}); loaded {
		return
	}
	body, err := json.Marshal(map[string]string{"project": projectID})
	if err != nil {
		return
	}
	go func() {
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
