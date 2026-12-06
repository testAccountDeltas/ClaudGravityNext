// Part of the accounts package's port from superrelay (v1)'s
// auth_manager.go — see pool.go for the split rationale. This file
// holds the cached model catalog types and read/query accessors;
// catalog_fetch.go holds upstream fetching and per-account merging.
package accounts

import (
	"sort"
	"strings"
	"sync"
	"time"

	"claudgravity/internal/accounts/tiering"
)

const CloudCodeModelsEndpoint = "https://cloudcode-pa.googleapis.com/v1internal:fetchAvailableModels"

const modelCatalogTTL = 10 * time.Minute

// CatalogBroadcaster is an optional extension of Broadcaster for pushing live
// model catalog updates to connected dashboard clients without breaking
// existing Broadcaster implementations/mocks.
type CatalogBroadcaster interface {
	BroadcastCatalog(models []AvailableModelInfo)
}

// ModelAccountStatus captures one pooled account's availability and quota
// snapshot for a specific upstream model from fetchAvailableModels.
type ModelAccountStatus struct {
	Email          string  `json:"email"`
	Disabled       bool    `json:"disabled,omitempty"`
	HasQuota       bool    `json:"has_quota,omitempty"`
	QuotaRemaining float64 `json:"quota_remaining"`
	ResetTime      string  `json:"reset_time,omitempty"`
	TagTitle       string  `json:"tag_title,omitempty"`
}

type AvailableModelInfo struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name"`
	// UpstreamModelEnum is fetchAvailableModels' own "model" field (e.g.
	// "MODEL_PLACEHOLDER_M526") — confirmed against a live traffic capture
	// (AUDIT_MITM_FLOWS_2026-12-06.md finding #4) to be exactly what the
	// real client copies into request.labels.model_enum, instead of the
	// plain model id this gateway previously sent there.
	UpstreamModelEnum string               `json:"upstream_model_enum,omitempty"`
	ModelProvider     string               `json:"model_provider"`
	MaxTokens         int64                `json:"max_tokens"`
	MaxOutput         int64                `json:"max_output_tokens"`
	Thinking          bool                 `json:"supports_thinking"`
	AdaptiveThinking  bool                 `json:"supports_adaptive_thinking,omitempty"`
	ThinkingBudget    int                  `json:"thinking_budget"`
	MinThinkingBudget int                  `json:"min_thinking_budget"`
	HasQuota          bool                 `json:"has_quota,omitempty"`
	QuotaRemaining    float64              `json:"quota_remaining"`
	ResetTime         string               `json:"reset_time,omitempty"`
	Disabled          bool                 `json:"disabled,omitempty"`
	Recommended       bool                 `json:"recommended,omitempty"`
	TagTitle          string               `json:"tag_title,omitempty"`
	TagDescription    string               `json:"tag_description,omitempty"`
	AvailableAccounts []string             `json:"available_accounts,omitempty"`
	AccountStatuses   []ModelAccountStatus `json:"account_statuses,omitempty"`
}

type CachedModelCatalog struct {
	mu              sync.RWMutex
	fetchedAt       time.Time
	models          []AvailableModelInfo
	modelMap        map[string]AvailableModelInfo
	dashboardModels []AvailableModelInfo
	dashboardMap    map[string]AvailableModelInfo
}

var globalModelCatalog = &CachedModelCatalog{
	modelMap:     make(map[string]AvailableModelInfo),
	dashboardMap: make(map[string]AvailableModelInfo),
}

func (c *CachedModelCatalog) GetModel(id string) (AvailableModelInfo, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	m, ok := c.modelMap[id]
	return m, ok
}

// HasModelOrTierFamily reports whether id is an enabled model in the live
// catalog OR the base family name (e.g. "gemini-4-hydrogen", "gemini-3.8-flash")
// of enabled tiered models in the live catalog.
func (c *CachedModelCatalog) HasModelOrTierFamily(id string) bool {
	if id == "" {
		return false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if _, ok := c.modelMap[id]; ok {
		return true
	}
	prefix := id + "-"
	for k := range c.modelMap {
		if !strings.HasPrefix(k, prefix) {
			continue
		}
		suffix := strings.TrimPrefix(k, prefix)
		switch suffix {
		case "low", "medium", "high", "xhigh", "tiered", "tiered-low", "tiered-medium", "tiered-high", "tiered-xhigh":
			return true
		}
	}
	return false
}

// IsLoaded reports whether at least one live catalog fetch has populated models.
func (c *CachedModelCatalog) IsLoaded() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return !c.fetchedAt.IsZero() && (len(c.models) > 0 || len(c.dashboardModels) > 0)
}

// AccountModelStatus reports whether the live catalog knows about modelID on
// email, and whether that account has it enabled with remaining quota (> 1%).
func (c *CachedModelCatalog) AccountModelStatus(email, modelID string) (known bool, available bool) {
	if email == "" || modelID == "" {
		return false, false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	m, ok := c.dashboardMap[modelID]
	if !ok {
		return false, false
	}
	for _, st := range m.AccountStatuses {
		if st.Email == email {
			if st.Disabled {
				return true, false
			}
			if st.HasQuota && st.QuotaRemaining <= exhaustedFraction {
				return true, false
			}
			return true, true
		}
	}
	return false, false
}

func cloneModelInfo(m AvailableModelInfo) AvailableModelInfo {
	if len(m.AvailableAccounts) > 0 {
		accs := make([]string, len(m.AvailableAccounts))
		copy(accs, m.AvailableAccounts)
		m.AvailableAccounts = accs
	}
	if len(m.AccountStatuses) > 0 {
		st := make([]ModelAccountStatus, len(m.AccountStatuses))
		copy(st, m.AccountStatuses)
		m.AccountStatuses = st
	}
	return m
}

func (c *CachedModelCatalog) GetAll() []AvailableModelInfo {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]AvailableModelInfo, len(c.models))
	for i, m := range c.models {
		out[i] = cloneModelInfo(m)
	}
	return out
}

// GetAllDashboardModels returns both enabled models and plan-gated/disabled
// upstream models (with internal *-sonar models excluded) for display in the
// dashboard's gateway catalog view.
func (c *CachedModelCatalog) GetAllDashboardModels() []AvailableModelInfo {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]AvailableModelInfo, len(c.dashboardModels))
	for i, m := range c.dashboardModels {
		out[i] = cloneModelInfo(m)
	}
	return out
}

// FetchedAt reports when the catalog was last successfully refreshed.
func (c *CachedModelCatalog) FetchedAt() time.Time {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.fetchedAt
}

// ModelCatalog exposes the package-level singleton to callers outside
// this package (the dashboard, httpapi, translate).
func ModelCatalog() *CachedModelCatalog { return globalModelCatalog }

// ResolveAutoNativeModel finds the newest enabled native Claude model matching
// family ("sonnet", "opus", "haiku") in the live catalog, or "" if none is
// currently enabled on any account in the pool.
func ResolveAutoNativeModel(family string) string {
	fam := strings.ToLower(strings.TrimSpace(family))
	if fam == "" {
		return ""
	}
	models := globalModelCatalog.GetAll()
	var candidates []string
	for _, m := range models {
		if m.Disabled || m.ID == "" {
			continue
		}
		lower := strings.ToLower(m.ID)
		if !strings.HasPrefix(lower, "claude-") {
			continue
		}
		if tiering.ModelFamily(tiering.NormalizeModelID(lower)) == fam {
			candidates = append(candidates, m.ID)
		}
	}
	if len(candidates) == 0 {
		return ""
	}
	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i] > candidates[j]
	})
	return candidates[0]
}
