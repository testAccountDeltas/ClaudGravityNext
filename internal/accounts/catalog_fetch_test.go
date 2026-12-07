package accounts

import (
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const modelsReply = `{"models":{
 "claude-sonnet-4-6":{"displayName":"Claude Sonnet","modelProvider":"anthropic","maxTokens":200000,"maxOutputTokens":64000,"supportsThinking":true,"thinkingBudget":16000,"minThinkingBudget":1024,"quotaInfo":{"remainingFraction":0.4,"resetTime":"2030-01-01T00:00:00Z"}},
 "bare-model":{}
}}`

// resetCatalog empties the process-wide catalog for the test and puts it back.
func resetCatalog(t *testing.T) {
	t.Helper()
	// Wait for any background TriggerAsyncCatalogRefresh started by an earlier
	// test (e.g. oauth/pool tests) so it cannot hit this test's HTTP stub.
	for deadline := time.Now().Add(5 * time.Second); catalogRefreshInFlight.Load() && time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
	}
	restore := SetCatalogForTest(nil)
	t.Cleanup(restore)
	globalModelCatalog.mu.Lock()
	globalModelCatalog.fetchedAt = time.Time{}
	globalModelCatalog.mu.Unlock()
}

func catalogAccount(email string) *Record {
	return &Record{Email: email, RefreshToken: "r", AccessToken: "tok", ExpiresAt: time.Now().Add(time.Hour)}
}

func TestFetchAvailableModels_ParsesFillsDefaultsAndCaches(t *testing.T) {
	resetCatalog(t)
	seedAccounts(t, catalogAccount("cat-ok@example.com"))
	var calls atomic.Int32
	var auth string
	withStubbedHTTPClient(t, roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		auth = r.Header.Get("Authorization")
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(modelsReply)), Header: http.Header{}}, nil
	}))

	got, err := globalAccountManager.FetchAvailableModels(false)
	if err != nil || len(got) != 2 {
		t.Fatalf("got %d models, err=%v", len(got), err)
	}
	if auth != "Bearer tok" {
		t.Fatalf("Authorization = %q", auth)
	}
	m, ok := ModelCatalog().GetModel("claude-sonnet-4-6")
	if !ok || m.DisplayName != "Claude Sonnet" || m.MaxOutput != 64000 || !m.Thinking || m.MinThinkingBudget != 1024 || m.QuotaRemaining != 0.4 || m.ResetTime == "" {
		t.Fatalf("model fields not carried over: %+v ok=%v", m, ok)
	}
	if b, _ := ModelCatalog().GetModel("bare-model"); b.DisplayName != "bare-model" {
		t.Fatalf("a model without a display name must show its id, got %q", b.DisplayName)
	}
	if _, ok := ModelCatalog().GetModel("nope"); ok {
		t.Fatal("unknown model reported present")
	}

	// A second call inside the TTL is served from cache; force bypasses it.
	if _, err := globalAccountManager.FetchAvailableModels(false); err != nil || calls.Load() != 1 {
		t.Fatalf("cached call hit the network: calls=%d err=%v", calls.Load(), err)
	}
	if _, err := globalAccountManager.FetchAvailableModels(true); err != nil || calls.Load() != 2 {
		t.Fatalf("forced refresh must refetch: calls=%d err=%v", calls.Load(), err)
	}
	all := ModelCatalog().GetAll()
	all[0].ID = "mutated"
	if ModelCatalog().GetAll()[0].ID == "mutated" {
		t.Fatal("GetAll must return a copy")
	}
}

func TestFetchAvailableModels_Failures(t *testing.T) {
	for _, c := range []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{"http error", 503, `busy`, "HTTP 503"},
		{"no models key", 200, `{"other":1}`, "no 'models'"},
	} {
		t.Run(c.name, func(t *testing.T) {
			resetCatalog(t)
			seedAccounts(t, catalogAccount("cat-fail@example.com"))
			withStubbedHTTPClient(t, roundTripperFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: c.status, Body: io.NopCloser(strings.NewReader(c.body)), Header: http.Header{}}, nil
			}))
			if _, err := globalAccountManager.FetchAvailableModels(true); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want it to mention %q", err, c.want)
			}
			if len(ModelCatalog().GetAll()) != 0 {
				t.Fatal("a failed fetch must leave the catalog untouched")
			}
		})
	}
}

func TestFetchAvailableModels_SkipsUnusableAccounts(t *testing.T) {
	resetCatalog(t)
	off := catalogAccount("cat-off@example.com")
	off.Disabled = true
	seedAccounts(t, off)
	if _, err := globalAccountManager.FetchAvailableModels(true); err == nil || !strings.Contains(err.Error(), "no active") {
		t.Fatalf("with no usable account want a 'no active account' error, got %v", err)
	}
}

// TestFetchAvailableModels_TOSViolationDisablesAccount proves
// AUDIT_ACCOUNT_BANS_FULL_2026-12-06.md's fix: this loop used to ignore a
// 403 entirely (no cooldown, no disable) and keep retrying the other
// hosts with the same rejected account every 10-minute cron cycle.
func TestFetchAvailableModels_TOSViolationDisablesAccount(t *testing.T) {
	resetCatalog(t)
	seedAccounts(t, catalogAccount("cat-tos@example.com"))
	var calls int
	withStubbedHTTPClient(t, roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		// Only count/403 the call this test is actually about — see the
		// identical filter in TestFetchAvailableModels_StaggersCallsAcrossAccounts.
		if !strings.Contains(r.URL.String(), "fetchAvailableModels") {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{}`)), Header: http.Header{}}, nil
		}
		calls++
		return &http.Response{StatusCode: 403, Body: io.NopCloser(strings.NewReader(`{"error":{"code":403,"status":"PERMISSION_DENIED","details":[{"reason":"TOS_VIOLATION"}]}}`)), Header: http.Header{}}, nil
	}))
	if _, err := globalAccountManager.FetchAvailableModels(true); err == nil {
		t.Fatal("expected an error")
	}
	if calls != 1 {
		t.Fatalf("a TOS_VIOLATION 403 must stop trying the other hosts, got %d calls", calls)
	}
	got, _ := globalAccountManager.GetAccount("cat-tos@example.com")
	if !got.Disabled {
		t.Fatal("a TOS_VIOLATION 403 during fetchAvailableModels must disable the account outright")
	}
}

func TestFetchAvailableModels_FallsToTheNextAccountWhenARefreshFails(t *testing.T) {
	resetCatalog(t)
	stale := &Record{Email: "cat-stale@example.com", RefreshToken: "bad", ExpiresAt: time.Now().Add(-time.Hour)}
	seedAccounts(t, stale, catalogAccount("cat-good@example.com"))
	withStubbedHTTPClient(t, roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		if strings.Contains(r.URL.Host, "oauth2") || strings.Contains(r.URL.Host, "googleapis.com") && strings.Contains(r.URL.Path, "token") {
			return &http.Response{StatusCode: 400, Body: io.NopCloser(strings.NewReader(`{"error":"invalid_grant"}`)), Header: http.Header{}}, nil
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(modelsReply)), Header: http.Header{}}, nil
	}))
	if got, err := globalAccountManager.FetchAvailableModels(true); err != nil || len(got) != 2 {
		t.Fatalf("one broken account must not hide the catalog: %d models, err=%v", len(got), err)
	}
}

func TestFetchAvailableModels_SkipsDisabledAndInternalSonar(t *testing.T) {
	resetCatalog(t)
	seedAccounts(t, catalogAccount("cat-filter@example.com"))
	var gotUA string
	withStubbedHTTPClient(t, roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		gotUA = r.Header.Get("User-Agent")
		reply := `{"models":{
			"gemini-4-hydrogen-tiered-xhigh":{"displayName":"Gemini 4 Hydrogen (XHigh)","modelProvider":"GOOGLE","maxTokens":1048576,"maxOutputTokens":262144,"supportsThinking":true,"minThinkingBudget":32},
			"gemini-4-argon-disabled":{"displayName":"Gemini 4 Argon","disabled":true,"modelProvider":"GOOGLE"},
			"gemini-4-hydrogen-sonar":{"modelProvider":"GOOGLE","maxTokens":1048576},
			"tab_flash_lite_preview":{"modelProvider":"MODEL_PROVIDER_GOOGLE","maxTokens":16384}
		}}`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(reply)), Header: http.Header{}}, nil
	}))

	got, err := globalAccountManager.FetchAvailableModels(true)
	if err != nil {
		t.Fatalf("FetchAvailableModels error = %v", err)
	}
	if !strings.HasPrefix(gotUA, "antigravity/cli/") {
		t.Fatalf("User-Agent = %q, want antigravity/cli/* prefix", gotUA)
	}
	if len(got) != 1 || got[0].ID != "gemini-4-hydrogen-tiered-xhigh" {
		t.Fatalf("unexpected filtered catalog: %+v", got)
	}
	dash := ModelCatalog().GetAllDashboardModels()
	if len(dash) != 2 {
		t.Fatalf("dashboard catalog should retain normalized disabled entry, got %+v", dash)
	}
	if dash[0].ID != "gemini-4-argon" || !dash[0].Disabled {
		t.Fatalf("expected normalized disabled gemini-4-argon in dashboard catalog, got %+v", dash[0])
	}
	if !ModelCatalog().HasModelOrTierFamily("gemini-4-hydrogen") {
		t.Fatal("HasModelOrTierFamily(gemini-4-hydrogen) should be true when gemini-4-hydrogen-tiered-xhigh is present")
	}
}

// TestFetchAvailableModels_StaggersCallsAcrossAccounts proves
// AUDIT_ACCOUNT_BANS_TOS_VIOLATION.md's BAN-02 fix: fetchAvailableModels
// calls for different accounts are spaced out by catalogFetchMinGap, not
// fired back to back with zero pause (the one unmitigated cron loop the
// audit found — the per-account quota poll already had this via
// RefreshAllQuotasStaggered).
func TestFetchAvailableModels_StaggersCallsAcrossAccounts(t *testing.T) {
	resetCatalog(t)
	seedAccounts(t, catalogAccount("stagger-a@example.com"), catalogAccount("stagger-b@example.com"))
	var mu sync.Mutex
	var times []time.Time
	withStubbedHTTPClient(t, roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		// Only count the call this test is actually about: a stray
		// background goroutine from an earlier test's triggerProjectIDProbe
		// (loadCodeAssist/onboardUser — not guarded by testing.Testing(),
		// since projectid_test.go tests it directly) can still land on
		// this stub under `go test -shuffle=on` and inflate a raw count.
		if !strings.Contains(r.URL.String(), "fetchAvailableModels") {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{}`)), Header: http.Header{}}, nil
		}
		mu.Lock()
		times = append(times, time.Now())
		mu.Unlock()
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"models":{}}`)), Header: http.Header{}}, nil
	}))

	if _, err := globalAccountManager.FetchAvailableModels(true); err != nil {
		t.Fatalf("FetchAvailableModels error = %v", err)
	}
	if len(times) != 2 {
		t.Fatalf("expected 2 calls (one per account), got %d", len(times))
	}
	if gap := times[1].Sub(times[0]); gap < catalogFetchMinGap {
		t.Fatalf("gap between accounts = %v, want at least catalogFetchMinGap (%v)", gap, catalogFetchMinGap)
	}
}

func TestFetchAvailableModels_MergesAcrossAccountsAndTracksPlanDisabled(t *testing.T) {
	resetCatalog(t)
	seedAccounts(t, catalogAccount("a-free@example.com"), catalogAccount("b-pro@example.com"))
	withStubbedHTTPClient(t, roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		// Distinguish accounts by token? Both have "tok", so use atomic counter or inspect.
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"models":{
			"claude-opus-5-5-disabled":{"displayName":"Claude Opus 5.5","disabled":true,"tagTitle":"Paid Pro","tagDescription":"Pro only","modelProvider":"MODEL_PROVIDER_ANTHROPIC","maxTokens":1000000,"maxOutputTokens":128000,"supportsThinking":true},
			"claude-sonnet-5-5":{"displayName":"Claude Sonnet 5.5","modelProvider":"MODEL_PROVIDER_ANTHROPIC","maxTokens":1000000,"maxOutputTokens":128000,"supportsThinking":true}
		}}`)), Header: http.Header{}}, nil
	}))

	got, err := globalAccountManager.FetchAvailableModels(true)
	if err != nil {
		t.Fatalf("FetchAvailableModels error = %v", err)
	}
	if len(got) != 1 || got[0].ID != "claude-sonnet-5-5" || len(got[0].AvailableAccounts) != 2 {
		t.Fatalf("expected claude-sonnet-5-5 available on both accounts, got %+v", got)
	}
	dash := ModelCatalog().GetAllDashboardModels()
	if len(dash) != 2 {
		t.Fatalf("expected 2 dashboard models (1 enabled + 1 locked), got %+v", dash)
	}
	if dash[0].ID != "claude-opus-5-5" || !dash[0].Disabled || dash[0].TagTitle != "Paid Pro" {
		t.Fatalf("expected normalized disabled claude-opus-5-5 with Paid Pro tag, got %+v", dash[0])
	}
	if gotSonnet := ResolveAutoNativeModel("sonnet"); gotSonnet != "claude-sonnet-5-5" {
		t.Fatalf("ResolveAutoNativeModel(sonnet) = %q, want claude-sonnet-5-5", gotSonnet)
	}
	if gotOpus := ResolveAutoNativeModel("opus"); gotOpus != "" {
		t.Fatalf("ResolveAutoNativeModel(opus) = %q, want empty when disabled", gotOpus)
	}
	if !ModelCatalog().IsLoaded() {
		t.Fatal("ModelCatalog().IsLoaded() should be true")
	}
	if known, avail := ModelCatalog().AccountModelStatus("a-free@example.com", "claude-opus-5-5"); !known || avail {
		t.Fatalf("expected disabled model on account to report known=true avail=false, got (%v,%v)", known, avail)
	}
	if known, avail := ModelCatalog().AccountModelStatus("a-free@example.com", "claude-sonnet-5-5"); !known || !avail {
		t.Fatalf("expected enabled model without quota field to report known=true avail=true, got (%v,%v)", known, avail)
	}
}
