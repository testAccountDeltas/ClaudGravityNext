// Part of the accounts package — see pool.go for the package doc comment.
// Holds the structured per-account health signal the dashboard renders:
// WHY an account is unusable (quota, ban, revoked token, ...) and until
// when, instead of only a free-form LastError string from the quota poll.
package accounts

import (
	"strings"
	"time"
	"unicode/utf8"
)

// Error kinds surfaced to the dashboard as Record.ErrorKind.
const (
	ErrKindQuota        = "quota_exhausted" // upstream 429 / RESOURCE_EXHAUSTED
	ErrKindRateLimit    = "rate_limited"    // short-lived 429 (per-minute / refresh)
	ErrKindForbidden    = "forbidden"       // 403: banned, suspended, region/ToS-gated
	ErrKindAuthExpired  = "auth_expired"    // upstream 401, token will be re-fetched
	ErrKindTokenRevoked = "token_revoked"   // invalid_grant & co: needs re-login
	ErrKindOverloaded   = "overloaded"      // 503 / 529
	ErrKindNetwork      = "network"         // timeout, DNS, connection refused
	ErrKindOther        = "other"
)

// stickyErrorKinds never clear on a successful quota poll alone: the quota
// endpoint can answer fine for an account whose inference is banned, so a
// green poll proves nothing about them. They expire via ErrorUntil.
var stickyErrorKinds = map[string]bool{ErrKindForbidden: true, ErrKindTokenRevoked: true}

// IsTOSViolation reports whether a 403 error body carries Google's own
// permanent Terms-of-Service ban marker. Unlike an ordinary 403 (which
// can be a transient/regional/permission hiccup that clears on its own),
// this one never self-clears via a cooldown — only a human appeal
// (the response's own appeal_url) resolves it.
func IsTOSViolation(body string) bool {
	return strings.Contains(body, `"reason":"TOS_VIOLATION"`) || strings.Contains(body, `"reason": "TOS_VIOLATION"`)
}

// HandleForbidden applies the shared 403 policy and must be the ONLY
// place that decides what a 403 means for an account's health: Google's
// own permanent TOS_VIOLATION ban disables the account outright
// (persisted, the same path the dashboard's toggle uses — AUDIT_ACCOUNT_
// BANS_TOS_VIOLATION.md BAN-04); any other 403 gets a 60-minute cooldown.
// AUDIT_ACCOUNT_BANS_FULL_2026-12-06.md found the original BAN-04 fix
// only wired into the inference failover path — every other caller that
// talks to Google directly (quota polls, catalog fetch, warmup, websearch
// grounding) must route its own 403 through this function instead of
// leaving a banned account to keep getting hit from those paths too.
func (am *AccountManager) HandleForbidden(email, body string) {
	if IsTOSViolation(body) {
		_ = am.ToggleAccountDisabled(email, true)
		// A far-future ErrorUntil keeps the sticky "forbidden" error (and
		// the appeal_url in ErrorDetail) visible on the dashboard without
		// implying an automatic unlock time.
		am.RecordAccountError(email, 403, body, time.Now().Add(365*24*time.Hour))
		return
	}
	am.MarkAccountCooldown(email, 60*time.Minute)
	am.RecordAccountError(email, 403, body, time.Now().Add(60*time.Minute))
	globalSelector.UnstickAccount(email)
}

// ClassifyError maps an HTTP status and/or error text to an error kind.
func ClassifyError(status int, text string) string {
	t := strings.ToLower(text)
	switch {
	case strings.Contains(t, "invalid_grant"), strings.Contains(t, "unauthorized_client"),
		strings.Contains(t, "invalid_client"), strings.Contains(t, "no refresh token"):
		return ErrKindTokenRevoked
	case status == 403:
		return ErrKindForbidden
	case status == 401:
		return ErrKindAuthExpired
	case status == 429 && strings.Contains(t, "refresh"):
		return ErrKindRateLimit
	case status == 429, strings.Contains(t, "resource_exhausted"):
		return ErrKindQuota
	case status == 503, status == 529, strings.Contains(t, "overloaded"):
		return ErrKindOverloaded
	case status == 0 && (strings.Contains(t, "timeout") || strings.Contains(t, "deadline") ||
		strings.Contains(t, "connection") || strings.Contains(t, "no such host") ||
		strings.Contains(t, "eof")):
		return ErrKindNetwork
	}
	return ErrKindOther
}

// RecordAccountError stores a classified error on the account. until is when
// the condition is expected to clear (zero if unknown).
func (am *AccountManager) RecordAccountError(email string, status int, text string, until time.Time) {
	kind := ClassifyError(status, text)
	// A real Google error body (e.g. a 403 TOS_VIOLATION) carries its most
	// actionable content — reason, appeal_url — inside a "details" array
	// near the END of the JSON, often past 300 bytes; truncating there cut
	// the dashboard's error box off before the appeal link, leaving only a
	// dangling '"details": ['. 4000 bytes comfortably covers any real
	// upstream error body seen in practice while still bounding a
	// pathological one.
	text = truncateRunes(text, 4000)
	am.mu.Lock()
	if acc, ok := am.accounts[email]; ok {
		acc.ErrorKind = kind
		acc.ErrorDetail = text
		acc.ErrorAt = time.Now()
		acc.ErrorUntil = until
	}
	am.mu.Unlock()
	if b := currentBroadcaster(); b != nil {
		b.BroadcastAccounts(am.GetAccounts())
	}
}

// clearTransientErrorLocked is called with am.mu held after a successful quota
// poll: drops transient errors, keeps sticky ones until ErrorUntil passes.
func clearTransientErrorLocked(acc *Record) {
	if stickyErrorKinds[acc.ErrorKind] && time.Now().Before(acc.ErrorUntil) {
		return
	}
	acc.ErrorKind, acc.ErrorDetail = "", ""
	acc.ErrorAt, acc.ErrorUntil = time.Time{}, time.Time{}
}

// statusFromErr extracts the HTTP status from this package's own
// "HTTP 403 from host: ..." / "refresh failed (429): ..." error texts.
func statusFromErr(err error) int {
	s := err.Error()
	for _, pre := range []string{"HTTP ", "refresh failed (", "refresh rate-limited ("} {
		if i := strings.Index(s, pre); i >= 0 {
			n := 0
			for _, c := range s[i+len(pre):] {
				if c < '0' || c > '9' {
					break
				}
				n = n*10 + int(c-'0')
			}
			if n >= 100 {
				return n
			}
		}
	}
	return 0
}

// truncateRunes cuts s to at most max bytes without splitting a UTF-8 rune.
func truncateRunes(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}
