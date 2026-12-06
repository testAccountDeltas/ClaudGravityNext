package websearch

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"claudgravity/internal/accounts"
	"claudgravity/internal/config"
)

// TestSearchWithGoogleGrounding_TOSViolationDisablesAccount proves
// AUDIT_ACCOUNT_BANS_FULL_2026-12-06.md's fix: a 403 through the native
// WebSearch intercept path disables the account outright, same as every
// other path that talks to Google directly — it used to leave the
// account's health state untouched entirely.
func TestSearchWithGoogleGrounding_TOSViolationDisablesAccount(t *testing.T) {
	t.Cleanup(accounts.ResetForTest)
	dir := t.TempDir()
	const email = "ws-tos@example.com"
	path := filepath.Join(dir, email+".json")
	if err := os.WriteFile(path, []byte(`{"email":"`+email+`","access_token":"tok","refresh_token":"r"}`), 0644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := accounts.InitAccountManager(dir, config.ServerConfig{}); err != nil {
		t.Fatalf("InitAccountManager: %v", err)
	}

	client := &http.Client{Transport: stubRT(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: 403,
			Body:       io.NopCloser(strings.NewReader(`{"error":{"code":403,"status":"PERMISSION_DENIED","details":[{"reason":"TOS_VIOLATION"}]}}`)),
			Header:     http.Header{},
		}, nil
	})}

	_, _, err := searchWithGoogleGrounding(context.Background(), "q", "tok", "proj", client, "ua/1", email)
	if err == nil {
		t.Fatal("expected an error")
	}
	got, ok := accounts.Manager().GetAccount(email)
	if !ok {
		t.Fatal("account vanished")
	}
	if !got.Disabled {
		t.Fatal("a TOS_VIOLATION 403 through websearch grounding must disable the account outright")
	}
}
