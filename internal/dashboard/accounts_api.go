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

// handleAPIAccounts lists or deletes pool accounts. Listing only reads what
// the process already holds: viewing the dashboard never calls Google. Quotas
// are refreshed explicitly, through handleAPIRefreshQuotas.
func handleAPIAccounts(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodDelete {
		email := r.URL.Query().Get("email")
		if email == "" {
			http.Error(w, `{"error":"missing required query param: email"}`, http.StatusBadRequest)
			return
		}
		if err := accounts.Manager().DeleteAccount(email); err != nil {
			http.Error(w, fmt.Sprintf(`{"error":%q}`, err.Error()), http.StatusNotFound)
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
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	email := r.URL.Query().Get("email")
	disabledStr := r.URL.Query().Get("disabled")
	if email == "" || disabledStr == "" {
		http.Error(w, `{"error":"missing email or disabled parameter"}`, http.StatusBadRequest)
		return
	}
	disabled := (disabledStr == "true" || disabledStr == "1")
	if err := accounts.Manager().ToggleAccountDisabled(email, disabled); err != nil {
		http.Error(w, fmt.Sprintf(`{"error":%q}`, err.Error()), http.StatusNotFound)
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
		http.Error(w, "missing email", http.StatusBadRequest)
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
