package accounts

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/tidwall/gjson"
)

// catalogFetchMinGap/MaxGap space out fetchAvailableModels calls across
// accounts the same way RefreshAllQuotasStaggered already does for quota
// polls. Without this, a catalog refresh (on startup, then every 10
// minutes, 24/7 — cmd/gateway/catalogretry.go) hit every account back to
// back with zero pause between them, each one its own
// Authorization/project pair from the same IP — a clean multi-account
// timing signature that cost nothing to remove (AUDIT_ACCOUNT_BANS_TOS_
// VIOLATION.md BAN-02; the per-account quota poll was already staggered,
// this loop was the one gap left).
const (
	catalogFetchMinGap = 500 * time.Millisecond
	catalogFetchMaxGap = 2 * time.Second
)

var catalogRefreshInFlight atomic.Bool

// TriggerAsyncCatalogRefresh kicks off a background FetchAvailableModels if
// the catalog is older than maxAge (0 forces an immediate refresh) and no
// refresh is already running.
func (am *AccountManager) TriggerAsyncCatalogRefresh(maxAge time.Duration) {
	if maxAge > 0 {
		globalModelCatalog.mu.RLock()
		last := globalModelCatalog.fetchedAt
		hasModels := len(globalModelCatalog.models) > 0
		globalModelCatalog.mu.RUnlock()
		if hasModels && time.Since(last) < maxAge {
			return
		}
	}
	if !catalogRefreshInFlight.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer catalogRefreshInFlight.Store(false)
		_, _ = am.FetchAvailableModels(maxAge == 0)
	}()
}

func (am *AccountManager) FetchAvailableModels(forceRefresh bool) ([]AvailableModelInfo, error) {
	globalModelCatalog.mu.RLock()
	if !forceRefresh && len(globalModelCatalog.models) > 0 && time.Since(globalModelCatalog.fetchedAt) < modelCatalogTTL {
		cached := make([]AvailableModelInfo, len(globalModelCatalog.models))
		for i, m := range globalModelCatalog.models {
			cached[i] = cloneModelInfo(m)
		}
		globalModelCatalog.mu.RUnlock()
		return cached, nil
	}
	globalModelCatalog.mu.RUnlock()

	accounts := am.GetAccounts()
	var usable []*Record
	var lastTokenErr error
	for _, a := range accounts {
		if a.Disabled || a.RefreshToken == "" {
			continue
		}
		tok := a.AccessToken
		if tok == "" || time.Now().After(a.ExpiresAt) {
			refreshed, err := am.RefreshAccessToken(a.Email)
			if err != nil {
				lastTokenErr = fmt.Errorf("refresh token for %s: %w", a.Email, err)
				continue
			}
			tok = refreshed
		}
		cp := a.snapshot()
		cp.AccessToken = tok
		usable = append(usable, cp)
	}
	if len(usable) == 0 {
		if lastTokenErr != nil {
			return nil, lastTokenErr
		}
		return nil, fmt.Errorf("no active Antigravity account available")
	}

	enabledMap := make(map[string]AvailableModelInfo)
	dashboardMap := make(map[string]AvailableModelInfo)
	successCount := 0
	var lastFetchErr error

	for i, acc := range usable {
		if i > 0 {
			time.Sleep(catalogFetchMinGap + time.Duration(rand.Int63n(int64(catalogFetchMaxGap-catalogFetchMinGap)+1)))
		}
		// The real agy.exe client always sends {"project":"<pid>"} on this
		// call (confirmed against a live traffic capture, docs/22 in the
		// agyCli reference) — an empty "{}" body was an unnecessary
		// fingerprint mismatch. A known project ID is sent first; "{}" stays
		// as a fallback for the rare case a project isn't known yet.
		body := []byte("{}")
		if acc.ProjectID != "" && acc.ProjectID != fallbackProjectID {
			if b, err := json.Marshal(map[string]string{"project": acc.ProjectID}); err == nil {
				body = b
			}
		}
		var respBytes []byte
		var fetchErr error
		for _, host := range QuotaHosts {
			req, err := http.NewRequest("POST", host+"/v1internal:fetchAvailableModels", bytes.NewReader(body))
			if err != nil {
				return nil, err
			}
			req.Header.Set("Authorization", "Bearer "+acc.AccessToken)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("User-Agent", AntigravityUserAgent)

			resp, err := httpClient().Do(req)
			if err != nil {
				fetchErr = fmt.Errorf("do fetchAvailableModels: %w", err)
				continue
			}
			b, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusForbidden {
				// AUDIT_ACCOUNT_BANS_FULL_2026-12-06.md: this loop used to
				// ignore a 403 entirely and keep trying the other 2 hosts
				// with the same banned/rejected account, every 10-minute
				// cron cycle, 24/7. Apply the shared policy and stop
				// burning hosts on an account that's either now disabled
				// or cooling down regardless of which host answers.
				am.HandleForbidden(acc.Email, string(b))
				fetchErr = fmt.Errorf("fetchAvailableModels HTTP 403: %s", string(b))
				break
			}
			if resp.StatusCode != http.StatusOK {
				fetchErr = fmt.Errorf("fetchAvailableModels HTTP %d: %s", resp.StatusCode, string(b))
				continue
			}
			respBytes, fetchErr = b, nil
			break
		}
		if respBytes == nil {
			lastFetchErr = fetchErr
			continue
		}

		root := gjson.ParseBytes(respBytes)
		modelsObj := root.Get("models")
		if !modelsObj.Exists() {
			lastFetchErr = fmt.Errorf("no 'models' map in response")
			continue
		}
		successCount++

		modelsObj.ForEach(func(key, val gjson.Result) bool {
			mergeCatalogEntry(acc.Email, key.String(), val, enabledMap, dashboardMap)
			return true
		})
	}

	if successCount == 0 {
		if lastFetchErr != nil {
			return nil, lastFetchErr
		}
		return nil, fmt.Errorf("fetchAvailableModels failed for all accounts")
	}

	result := sortedCatalogSlice(enabledMap)
	dashboardResult := sortedCatalogSlice(dashboardMap)

	globalModelCatalog.mu.Lock()
	globalModelCatalog.models = result
	globalModelCatalog.modelMap = enabledMap
	globalModelCatalog.dashboardModels = dashboardResult
	globalModelCatalog.dashboardMap = dashboardMap
	globalModelCatalog.fetchedAt = time.Now()
	globalModelCatalog.mu.Unlock()

	if b := currentBroadcaster(); b != nil {
		if cb, ok := b.(CatalogBroadcaster); ok {
			cb.BroadcastCatalog(dashboardResult)
		}
	}

	return result, nil
}

func mergeCatalogEntry(email, modelKey string, val gjson.Result, enabledMap, dashboardMap map[string]AvailableModelInfo) {
	if strings.HasSuffix(modelKey, "-sonar") || strings.HasPrefix(modelKey, "tab_") {
		return
	}
	isDisabled := val.Get("disabled").Bool()
	disp := val.Get("displayName").String()
	if disp == "" {
		disp = modelKey
	}
	hasQuota := val.Get("quotaInfo.remainingFraction").Exists()
	qRem := val.Get("quotaInfo.remainingFraction").Float()
	resetTime := val.Get("quotaInfo.resetTime").String()
	info := AvailableModelInfo{
		ID:                modelKey,
		DisplayName:       disp,
		UpstreamModelEnum: val.Get("model").String(),
		ModelProvider:     val.Get("modelProvider").String(),
		MaxTokens:         val.Get("maxTokens").Int(),
		MaxOutput:         val.Get("maxOutputTokens").Int(),
		Thinking:          val.Get("supportsThinking").Bool(),
		AdaptiveThinking:  val.Get("supportsAdaptiveThinking").Bool(),
		ThinkingBudget:    int(val.Get("thinkingBudget").Int()),
		MinThinkingBudget: int(val.Get("minThinkingBudget").Int()),
		HasQuota:          hasQuota,
		QuotaRemaining:    qRem,
		ResetTime:         resetTime,
		Disabled:          isDisabled,
		Recommended:       val.Get("recommended").Bool(),
		TagTitle:          val.Get("tagTitle").String(),
		TagDescription:    val.Get("tagDescription").String(),
	}
	accStatus := ModelAccountStatus{
		Email:          email,
		Disabled:       isDisabled || strings.HasSuffix(modelKey, "-disabled"),
		HasQuota:       hasQuota,
		QuotaRemaining: qRem,
		ResetTime:      resetTime,
		TagTitle:       info.TagTitle,
	}

	dashID := strings.TrimSuffix(modelKey, "-disabled")
	dashInfo := info
	dashInfo.ID = dashID
	if strings.HasSuffix(modelKey, "-disabled") {
		dashInfo.Disabled = true
	}
	if existing, ok := dashboardMap[dashID]; ok {
		statuses := append([]ModelAccountStatus{}, existing.AccountStatuses...)
		statuses = append(statuses, accStatus)
		if !dashInfo.Disabled {
			dashInfo.AvailableAccounts = mergeUniqueStrings(existing.AvailableAccounts, email)
			if !existing.Disabled && existing.HasQuota && (!dashInfo.HasQuota || existing.QuotaRemaining > dashInfo.QuotaRemaining) {
				dashInfo.HasQuota = existing.HasQuota
				dashInfo.QuotaRemaining = existing.QuotaRemaining
				dashInfo.ResetTime = existing.ResetTime
			}
			dashInfo.AccountStatuses = statuses
			dashboardMap[dashID] = dashInfo
		} else {
			existing.AccountStatuses = statuses
			dashboardMap[dashID] = existing
		}
	} else {
		dashInfo.AccountStatuses = []ModelAccountStatus{accStatus}
		if !dashInfo.Disabled {
			dashInfo.AvailableAccounts = []string{email}
		}
		dashboardMap[dashID] = dashInfo
	}

	if isDisabled {
		return
	}
	info.AvailableAccounts = []string{email}
	info.AccountStatuses = []ModelAccountStatus{accStatus}
	if existing, ok := enabledMap[modelKey]; ok {
		info.AvailableAccounts = mergeUniqueStrings(existing.AvailableAccounts, email)
		info.AccountStatuses = append(append([]ModelAccountStatus{}, existing.AccountStatuses...), accStatus)
		if existing.HasQuota && (!info.HasQuota || existing.QuotaRemaining > info.QuotaRemaining) {
			info.HasQuota = existing.HasQuota
			info.QuotaRemaining = existing.QuotaRemaining
			info.ResetTime = existing.ResetTime
		}
	}
	enabledMap[modelKey] = info
}

func sortedCatalogSlice(m map[string]AvailableModelInfo) []AvailableModelInfo {
	out := make([]AvailableModelInfo, 0, len(m))
	for _, item := range m {
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func mergeUniqueStrings(list []string, item string) []string {
	for _, v := range list {
		if v == item {
			return list
		}
	}
	out := make([]string, len(list), len(list)+1)
	copy(out, list)
	return append(out, item)
}
