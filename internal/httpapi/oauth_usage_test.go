package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"claudgravity/internal/accounts"
	"claudgravity/internal/testutil"
)

func TestHandleOAuthUsage_SyntheticFallback(t *testing.T) {
	testutil.SeedAccounts(t, 0)
	cfgMgr := newTestConfigManager(t, "sk-test-api")
	h := HandleOAuthUsage(cfgMgr)
	req := httptest.NewRequest(http.MethodGet, "/api/oauth/usage", nil)
	req.Header.Set("x-api-key", "sk-test-api")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var got map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"five_hour", "seven_day", "limits", "extra_usage", "spend"} {
		if _, ok := got[k]; !ok {
			t.Errorf("usage lacks %q", k)
		}
	}
	fh, _ := got["five_hour"].(map[string]interface{})
	if fh["utilization"] != 5.0 {
		t.Fatalf("synthetic five_hour.utilization = %v, want 5", fh["utilization"])
	}
	if limits, _ := got["limits"].([]interface{}); len(limits) != 4 {
		t.Fatalf("limits len = %d, want 4", len(limits))
	}
}

func TestHandleOAuthUsage_RealAccountQuotasScale0To100(t *testing.T) {
	testutil.SeedAccounts(t, 1)
	now := time.Now()
	reset5h := now.Add(3 * time.Hour).UTC().Format(time.RFC3339)
	reset7d := now.Add(4 * 24 * time.Hour).UTC().Format(time.RFC3339)
	restore := accounts.SetHTTPClientForTest(&http.Client{Transport: testutil.RoundTripFunc(func(*http.Request) (*http.Response, error) {
		return testutil.Response(200, `{"groups":[{"displayName":"Gemini Models","buckets":[{"bucketId":"b1","window":"5h","remainingFraction":0.72,"resetTime":"`+reset5h+`"},{"bucketId":"b2","window":"7d","remainingFraction":0.35,"resetTime":"`+reset7d+`"}]}]}`), nil
	})})
	t.Cleanup(restore)

	if err := accounts.Manager().FetchQuota("tu-0@example.com"); err != nil {
		t.Fatal(err)
	}

	cfgMgr := newTestConfigManager(t, "sk-test-oauth")
	h := HandleOAuthUsage(cfgMgr)
	req := httptest.NewRequest(http.MethodGet, "/api/oauth/usage", nil)
	req.Header.Set("Authorization", "Bearer sk-test-oauth")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var got map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	fh, _ := got["five_hour"].(map[string]interface{})
	sd, _ := got["seven_day"].(map[string]interface{})
	if fh["utilization"] != 28.0 {
		t.Errorf("five_hour.utilization = %v, want 28", fh["utilization"])
	}
	if sd["utilization"] != 65.0 {
		t.Errorf("seven_day.utilization = %v, want 65", sd["utilization"])
	}
	if rec.Header().Get("anthropic-ratelimit-unified-5h-utilization") != "0.28" {
		t.Errorf("5h header = %q, want 0.28", rec.Header().Get("anthropic-ratelimit-unified-5h-utilization"))
	}
	if rec.Header().Get("anthropic-ratelimit-unified-7d-utilization") != "0.65" {
		t.Errorf("7d header = %q, want 0.65", rec.Header().Get("anthropic-ratelimit-unified-7d-utilization"))
	}
}

func TestHandleOAuthUsage_RequiresAuthAndGet(t *testing.T) {
	testutil.SeedAccounts(t, 1)
	cfgMgr := newTestConfigManager(t, "sk-test-valid")
	h := HandleOAuthUsage(cfgMgr)

	for _, tc := range []struct {
		name   string
		method string
		key    string
		want   int
	}{
		{"missing_key", http.MethodGet, "", http.StatusUnauthorized},
		{"wrong_key", http.MethodGet, "sk-wrong", http.StatusUnauthorized},
		{"post_method", http.MethodPost, "sk-test-valid", http.StatusMethodNotAllowed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, "/api/oauth/usage", nil)
			if tc.key != "" {
				req.Header.Set("x-api-key", tc.key)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d (body=%s)", rec.Code, tc.want, rec.Body.String())
			}
		})
	}
}
