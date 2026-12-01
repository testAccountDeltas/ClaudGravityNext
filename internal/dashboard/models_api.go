package dashboard

import (
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"time"

	"claudgravity/internal/accounts"
	"claudgravity/internal/accounts/tiering"
	"claudgravity/internal/config"
)

type gatewayModelsResponse struct {
	Models              []accounts.AvailableModelInfo `json:"models"`
	EnabledCount        int                           `json:"enabled_count"`
	FetchedAt           string                        `json:"fetched_at,omitempty"`
	Overrides           map[string]string             `json:"overrides"`
	ConfiguredOverrides map[string]string             `json:"configured_overrides"`
	NativeTargets       []string                      `json:"native_targets"`
}

func availableNativeTargets() []string {
	seen := make(map[string]bool)
	var out []string
	add := func(id string) {
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		out = append(out, id)
	}
	models := accounts.ModelCatalog().GetAllDashboardModels()
	if len(models) == 0 {
		models = accounts.ModelCatalog().GetAll()
	}
	for _, m := range models {
		lower := strings.ToLower(m.ID)
		if strings.HasPrefix(lower, "tab_") || strings.HasPrefix(lower, "gemini-") {
			continue
		}
		add(m.ID)
	}
	sort.Strings(out)
	return out
}

func buildGatewayModelsPayload(cfgMgr *config.ConfigManager) gatewayModelsResponse {
	dashModels := accounts.ModelCatalog().GetAllDashboardModels()
	if len(dashModels) == 0 {
		dashModels = accounts.ModelCatalog().GetAll()
	}
	enabledCount := 0
	for _, m := range dashModels {
		if !m.Disabled {
			enabledCount++
		}
	}
	var fetchedAt string
	if ts := accounts.ModelCatalog().FetchedAt(); !ts.IsZero() {
		fetchedAt = ts.UTC().Format(time.RFC3339)
	}
	var configured map[string]string
	if cfgMgr != nil {
		if src := cfgMgr.GetServerConfig().ModelOverrides; len(src) > 0 {
			configured = make(map[string]string, len(src))
			for k, v := range src {
				configured[k] = v
			}
		}
	}
	if configured == nil {
		configured = map[string]string{}
	}
	return gatewayModelsResponse{
		Models:              dashModels,
		EnabledCount:        enabledCount,
		FetchedAt:           fetchedAt,
		Overrides:           tiering.GetFamilyOverrides(),
		ConfiguredOverrides: configured,
		NativeTargets:       availableNativeTargets(),
	}
}

func handleAPIGatewayModels(cfgMgr *config.ConfigManager, w http.ResponseWriter, r *http.Request) {
	if len(accounts.Manager().GetAccounts()) > 0 {
		accounts.Manager().TriggerAsyncCatalogRefresh(10 * time.Minute)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(buildGatewayModelsPayload(cfgMgr))
}

func handleAPIGatewayModelsRefresh(cfgMgr *config.ConfigManager, w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost && r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	_, err := accounts.Manager().FetchAvailableModels(true)
	if err == nil {
		tiering.ReapplyRawOverrides()
	}
	payload := buildGatewayModelsPayload(cfgMgr)
	w.Header().Set("Content-Type", "application/json")
	if err != nil {
		w.WriteHeader(http.StatusBadGateway)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"error":                err.Error(),
			"models":               payload.Models,
			"enabled_count":        payload.EnabledCount,
			"fetched_at":           payload.FetchedAt,
			"overrides":            payload.Overrides,
			"configured_overrides": payload.ConfiguredOverrides,
			"native_targets":       payload.NativeTargets,
		})
		return
	}
	_ = json.NewEncoder(w).Encode(payload)
}

func handleAPIModelOverrides(cfgMgr *config.ConfigManager, w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method == http.MethodGet {
		payload := buildGatewayModelsPayload(cfgMgr)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"overrides":            payload.Overrides,
			"configured_overrides": payload.ConfiguredOverrides,
			"native_targets":       payload.NativeTargets,
		})
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var raw map[string]json.RawMessage
	if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"error": "invalid JSON: " + err.Error()})
		return
	}

	input := make(map[string]string)
	if nested, ok := raw["overrides"]; ok {
		if err := json.Unmarshal(nested, &input); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"error": "invalid overrides map: " + err.Error()})
			return
		}
	} else {
		for k, v := range raw {
			var s string
			if err := json.Unmarshal(v, &s); err == nil {
				input[k] = s
			}
		}
	}

	clean := make(map[string]string)
	var invalid []string
	for fam, target := range input {
		fam = strings.ToLower(strings.TrimSpace(fam))
		target = strings.TrimSpace(target)
		switch fam {
		case "sonnet", "opus", "haiku", "fable":
		default:
			invalid = append(invalid, fam)
			continue
		}
		if target == "" {
			continue
		}
		if strings.EqualFold(target, "auto") {
			target = "auto"
		}
		if !tiering.IsValidOverrideTarget(target) {
			invalid = append(invalid, fam+"="+target)
			continue
		}
		clean[fam] = target
	}
	if len(invalid) > 0 {
		sort.Strings(invalid)
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"error":   "unsupported model override(s): " + strings.Join(invalid, ", "),
			"skipped": invalid,
		})
		return
	}

	tiering.SetFamilyOverrides(clean)
	if cfgMgr != nil {
		if err := cfgMgr.UpdateModelOverrides(clean); err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"error": "failed to save config: " + err.Error()})
			return
		}
	}
	payload := buildGatewayModelsPayload(cfgMgr)
	globalWSHub.Broadcast("overrides:update", map[string]interface{}{
		"overrides":            payload.Overrides,
		"configured_overrides": payload.ConfiguredOverrides,
		"native_targets":       payload.NativeTargets,
	})
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"success":              true,
		"overrides":            payload.Overrides,
		"configured_overrides": payload.ConfiguredOverrides,
		"native_targets":       payload.NativeTargets,
	})
}
