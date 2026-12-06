// Part of the dashboard package's port from superrelay (v1)'s ui.go —
// see register.go for the package doc comment. This file holds the
// account-pool-facing endpoints: list/delete/toggle/refresh-quotas/warmup.
package dashboard

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"claudgravity/internal/accounts"
)

// writeJSONError writes a JSON-shaped error body with the matching
// Content-Type — unlike http.Error, which unconditionally overwrites
// Content-Type to "text/plain; charset=utf-8" even when the caller
// already set (or is about to write) a JSON body, leaving every JSON
// error response on this dashboard API mislabeled as plain text
// (AUDIT_DEEP_2026-12-07.md finding #5).
func writeJSONError(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}

// handleAPIAccounts lists or deletes pool accounts. Listing only reads what
// the process already holds: viewing the dashboard never calls Google. Quotas
// are refreshed explicitly, through handleAPIRefreshQuotas.
func handleAPIAccounts(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodDelete {
		email := r.URL.Query().Get("email")
		if email == "" {
			writeJSONError(w, http.StatusBadRequest, `{"error":"missing required query param: email"}`)
			return
		}
		if err := accounts.Manager().DeleteAccount(email); err != nil {
			writeJSONError(w, http.StatusNotFound, fmt.Sprintf(`{"error":%q}`, err.Error()))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(fmt.Sprintf(`{"success":true,"email":%q}`, email)))
		return
	}

	list := accounts.Manager().GetAccounts()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(list)
}

func handleAPIAccountToggle(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, `{"error":"method not allowed"}`)
		return
	}
	email := r.URL.Query().Get("email")
	disabledStr := r.URL.Query().Get("disabled")
	if email == "" || disabledStr == "" {
		writeJSONError(w, http.StatusBadRequest, `{"error":"missing email or disabled parameter"}`)
		return
	}
	disabled := (disabledStr == "true" || disabledStr == "1")
	if err := accounts.Manager().ToggleAccountDisabled(email, disabled); err != nil {
		writeJSONError(w, http.StatusNotFound, fmt.Sprintf(`{"error":%q}`, err.Error()))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(fmt.Sprintf(`{"success":true,"email":%q,"disabled":%v}`, email, disabled)))
}

func handleAPIRefreshQuotas(w http.ResponseWriter, r *http.Request) {
	go accounts.Manager().RefreshAllQuotas()
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"status":"refresh_started"}`))
}

func handleAPIWarmup(w http.ResponseWriter, r *http.Request) {
	email := r.URL.Query().Get("email")
	if email == "" {
		writeJSONError(w, http.StatusBadRequest, `{"error":"missing email"}`)
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	msg, err := accounts.Manager().WarmupSingleAccount(ctx, email)
	w.Header().Set("Content-Type", "application/json")
	if err != nil {
		w.WriteHeader(http.StatusBadGateway)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"success": false, "error": err.Error()})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "message": msg})
}
