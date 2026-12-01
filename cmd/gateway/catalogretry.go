package main

import (
	"time"

	"claudgravity/internal/accounts"
	"claudgravity/internal/accounts/tiering"
	"claudgravity/internal/logx"
)

// retryModelCatalog keeps asking for the model catalog after a failed start-up
// fetch. Without it one transient failure at launch left the catalog empty
// until the next restart, and every limit taken from it (output ceiling,
// thinking floor, context window) silently did not apply.
func retryModelCatalog() {
	retryUntilOK(func() error {
		_, err := accounts.Manager().FetchAvailableModels(true)
		if err == nil {
			tiering.ReapplyRawOverrides()
		}
		return err
	}, 30*time.Second, 10*time.Minute, time.Sleep)
}

// startCatalogAutoRefresh periodically refreshes the upstream CloudCode model
// catalog so newly added/upgraded models (e.g. Claude 5.5) appear in the
// dashboard, /v1/models, and "auto" family overrides without restarting.
func startCatalogAutoRefresh(interval time.Duration) {
	if interval <= 0 {
		interval = 10 * time.Minute
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for range ticker.C {
		if _, err := accounts.Manager().FetchAvailableModels(true); err == nil {
			tiering.ReapplyRawOverrides()
		}
	}
}

// retryUntilOK calls fetch until it succeeds, doubling the wait from first up to max.
func retryUntilOK(fetch func() error, first, max time.Duration, sleep func(time.Duration)) int {
	delay, tries := first, 0
	for {
		sleep(delay)
		tries++
		err := fetch()
		if err == nil {
			logx.LogGateway("[ClaudGravityNext] Model catalog loaded after %d retry attempt(s)", tries)
			return tries
		}
		logx.LogGateway("[ClaudGravityNext] Model catalog fetch retry %d failed: %v", tries, err)
		if delay *= 2; delay > max {
			delay = max
		}
	}
}
