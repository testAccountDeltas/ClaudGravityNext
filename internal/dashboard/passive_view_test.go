package dashboard

import (
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"claudgravity/internal/accounts"
)

// Looking at the dashboard must not generate upstream traffic: listing accounts
// and models only reads cached state, and the page has no timer that polls
// Google.
func TestDashboard_ViewingDoesNotCallGoogle(t *testing.T) {
	e := newAdminEnv(t)
	// Let any background work started by the pool initialisation settle.
	time.Sleep(200 * time.Millisecond)

	var calls atomic.Int32
	restore := accounts.SetHTTPClientForTest(&http.Client{Transport: stubTransport(func(r *http.Request) (*http.Response, error) {
		// A stray background goroutine from an EARLIER test's successful
		// RefreshAccessToken (triggerProjectIDProbe's own loadCodeAssist/
		// onboardUser calls — it has no test-mode guard, since
		// projectid_test.go in internal/accounts tests it directly) can
		// still be in flight when this test's stub becomes active under
		// `go test -shuffle=on`, inflating this exact-zero-calls assertion.
		for _, ep := range []string{"loadCodeAssist", "onboardUser", "fetchAdminControls", "fetchUserInfo", "listExperiments"} {
			if strings.Contains(r.URL.String(), ep) {
				return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
			}
		}
		calls.Add(1)
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
	})})
	defer restore()

	for _, p := range []string{"/api/accounts", "/api/gateway-models", "/dashboard"} {
		if code, _ := e.do(t, http.MethodGet, p, "", true); code != 200 {
			t.Fatalf("%s = %d", p, code)
		}
	}
	time.Sleep(200 * time.Millisecond)
	if n := calls.Load(); n != 0 {
		t.Fatalf("viewing the dashboard made %d upstream calls", n)
	}

	_, html := e.do(t, http.MethodGet, "/dashboard", "", true)
	if got := strings.Count(html, "/api/refresh-quotas"); got != 1 {
		t.Fatalf("/api/refresh-quotas referenced %d times, want only the manual button", got)
	}
}
