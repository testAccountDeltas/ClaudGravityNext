// Part of the httpapi package — see errors.go for the package doc
// comment. GET /api/oauth/usage — ported from superrelay (v1)'s
// handleOAuthUsage: serves real per-account 5h/7d quota utilization
// (0-100 scale) and resets_at timestamps for Claude Code CLI's /usage
// command, instead of a hardcoded stub that resets the bars to 0.
package httpapi

import (
	"encoding/json"
	"math"
	"net/http"
	"strings"
	"time"

	"claudgravity/internal/accounts"
	"claudgravity/internal/config"
	"claudgravity/internal/ratelimit"
	"claudgravity/internal/requestlog"
)

func bucketToUsageWindow(b *accounts.QuotaBucket) map[string]interface{} {
	if b == nil {
		return nil
	}
	frac := ratelimit.BucketFraction(b)
	resetSec := ratelimit.BucketResetSec(b, 5*time.Hour)
	return map[string]interface{}{
		"utilization":       math.Round(frac * 100.0),
		"resets_at":         time.Unix(resetSec, 0).UTC().Format("2006-01-02T15:04:05.000Z"),
		"limit_dollars":     nil,
		"used_dollars":      nil,
		"remaining_dollars": nil,
		"locked_reason":     nil,
	}
}

// HandleOAuthUsage returns an http.HandlerFunc serving GET /api/oauth/usage
// with live account quota data (or a 5% synthetic fallback for api_key
// tenants without an OAuth pool).
func HandleOAuthUsage(cfgMgr *config.ConfigManager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			WriteAnthropicError(w, http.StatusMethodNotAllowed, "invalid_request_error", "Method Not Allowed")
			return
		}
		tenant, ok := authenticatedTenantFromRequest(cfgMgr, r)
		if !ok {
			WriteAnthropicError(w, http.StatusUnauthorized, "authentication_error", "Invalid or missing API key")
			return
		}
		clientKey := r.Header.Get("x-api-key")
		if clientKey == "" {
			authHeader := r.Header.Get("Authorization")
			if strings.HasPrefix(strings.ToLower(authHeader), "bearer ") {
				clientKey = strings.TrimSpace(authHeader[7:])
			} else {
				clientKey = authHeader
			}
		}

		tenantPrefix := requestlog.MaskKey(clientKey)
		convAnchor := r.URL.Query().Get("conversation")
		if convAnchor == "" {
			if headerSessionID := r.Header.Get("x-claude-code-session-id"); headerSessionID != "" {
				convAnchor = tenantPrefix + ":" + accounts.DeriveConversationAnchor(nil, headerSessionID, "")
			}
		}
		email := ""
		if convAnchor != "" {
			email = accounts.GlobalSelector().GetAffinityAccount(convAnchor)
		}
		if email == "" && tenant.StickyAccount != "" {
			email = tenant.StickyAccount
		}

		var acc *accounts.Record
		if email != "" {
			acc, _ = accounts.Manager().GetAccount(email)
		}
		if acc == nil {
			acc = accounts.GlobalSelector().GetOrAssignStickyAccount(clientKey, tenant)
		}

		var fiveHourBucket, weeklyBucket *accounts.QuotaBucket
		var fiveHourWindow, weeklyWindow map[string]interface{}
		if acc == nil {
			now := time.Now()
			synthWindow := func(reset time.Time) map[string]interface{} {
				return map[string]interface{}{
					"utilization":       5.0,
					"resets_at":         reset.UTC().Format("2006-01-02T15:04:05.000Z"),
					"limit_dollars":     nil,
					"used_dollars":      nil,
					"remaining_dollars": nil,
					"locked_reason":     nil,
				}
			}
			fiveHourWindow = synthWindow(now.Add(5 * time.Hour))
			weeklyWindow = synthWindow(now.Add(7 * 24 * time.Hour))
		} else {
			if len(acc.Quotas) == 0 {
				_ = accounts.Manager().FetchQuota(acc.Email)
				if fresh, ok := accounts.Manager().GetAccount(acc.Email); ok && fresh != nil {
					acc = fresh
				}
			} else {
				accounts.Manager().TriggerAsyncQuotaRefresh(acc.Email, 2*time.Minute)
			}
			fiveHourBucket, weeklyBucket = ratelimit.PickFiveHourAndWeekly(acc, "gemini-3.5-flash-lite")
			fiveHourWindow = bucketToUsageWindow(fiveHourBucket)
			weeklyWindow = bucketToUsageWindow(weeklyBucket)
		}

		if fiveHourWindow == nil && weeklyWindow == nil {
			b, _ := json.Marshal(map[string]interface{}{"limits": []interface{}{}})
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			_, _ = w.Write(b)
			return
		}

		fiveHourFrac := ratelimit.BucketFraction(fiveHourBucket)
		weeklyFrac := ratelimit.BucketFraction(weeklyBucket)
		if acc == nil {
			fiveHourFrac = 0.05
			weeklyFrac = 0.05
		}
		fiveHourIsBinding := weeklyBucket == nil || fiveHourFrac >= weeklyFrac

		severityFor := func(frac float64) string {
			pct := frac * 100
			if pct >= 95 {
				return "critical"
			} else if pct >= 75 {
				return "warning"
			}
			return "normal"
		}

		var limits []map[string]interface{}
		if fiveHourWindow != nil {
			limits = append(limits, map[string]interface{}{
				"kind":      "session",
				"group":     "session",
				"percent":   fiveHourWindow["utilization"],
				"severity":  severityFor(fiveHourFrac),
				"resets_at": fiveHourWindow["resets_at"],
				"scope":     nil,
				"is_active": fiveHourIsBinding,
			})
		}
		if weeklyWindow != nil {
			limits = append(limits, map[string]interface{}{
				"kind":      "weekly_all",
				"group":     "weekly",
				"percent":   weeklyWindow["utilization"],
				"severity":  severityFor(weeklyFrac),
				"resets_at": weeklyWindow["resets_at"],
				"scope":     nil,
				"is_active": !fiveHourIsBinding,
			})
			limits = append(limits, map[string]interface{}{
				"kind":      "weekly_scoped",
				"group":     "weekly",
				"percent":   weeklyWindow["utilization"],
				"severity":  severityFor(weeklyFrac),
				"resets_at": weeklyWindow["resets_at"],
				"scope": map[string]interface{}{
					"model": map[string]interface{}{
						"display_name": "Opus",
					},
				},
				"is_active": false,
			})
			limits = append(limits, map[string]interface{}{
				"kind":      "weekly_scoped",
				"group":     "weekly",
				"percent":   weeklyWindow["utilization"],
				"severity":  severityFor(weeklyFrac),
				"resets_at": weeklyWindow["resets_at"],
				"scope": map[string]interface{}{
					"model": map[string]interface{}{
						"display_name": "Sonnet",
					},
				},
				"is_active": false,
			})
		}

		resp := map[string]interface{}{
			"five_hour":            fiveHourWindow,
			"seven_day":            weeklyWindow,
			"seven_day_oauth_apps": nil,
			"seven_day_opus":       nil,
			"seven_day_sonnet":     nil,
			"extra_usage": map[string]interface{}{
				"is_enabled":           false,
				"monthly_limit":        0,
				"used_credits":         0,
				"utilization":          0,
				"currency":             "USD",
				"decimal_places":       nil,
				"disabled_reason":      nil,
				"user_disabled":        false,
				"spend_limit_reached":  false,
				"credits_ever_enabled": false,
				"daily":                nil,
				"weekly":               nil,
			},
			"limits": limits,
			"spend": map[string]interface{}{
				"used":                 map[string]interface{}{"amount_minor": 0, "currency": "USD", "exponent": 2},
				"limit":                nil,
				"percent":              0,
				"severity":             "normal",
				"enabled":              false,
				"disabled_reason":      nil,
				"cap":                  nil,
				"balance":              nil,
				"auto_reload":          nil,
				"can_purchase_credits": false,
				"can_toggle":           false,
			},
		}

		ratelimit.ApplyHeaders(w.Header(), acc, "gemini-3.5-flash-lite")
		b, _ := json.Marshal(resp)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(b)
	}
}
