package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"time"
)

const stateScopeProviderBalances = "management-providers-balances"

// RunProviderBalanceAutoRefresh runs independently of the credential quota worker, so a
// slow official provider cannot delay credential reset or auto-pause checks.
func (h *Handler) RunProviderBalanceAutoRefresh(ctx context.Context) error {
	ticker := time.NewTicker(QUOTA_AUTO_REFRESH_TICK)
	defer ticker.Stop()
	var lastError string
	unsavedAttempts := make(map[string]int64)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			err := h.runProviderBalanceAutoRefreshRound(ctx, unsavedAttempts)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			message := ""
			if err != nil {
				message = err.Error()
				if h.logger != nil && message != lastError {
					h.logger.Warn("automatic provider balance refresh failed", "error", message)
				}
			}
			lastError = message
		}
	}
}

func (h *Handler) runProviderBalanceAutoRefreshRound(ctx context.Context, unsavedAttempts map[string]int64) error {
	if h.repo == nil || h.cipher == nil || h.cfg.IsDemoMode {
		return nil
	}
	settings, err := h.loadQuotaAutoRefreshSettings(ctx)
	if err != nil {
		return fmt.Errorf("read quota refresh settings: %w", err)
	}
	if settings.IntervalMinutes == 0 {
		return nil
	}

	client, err := h.capabilityClient(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return errors.New("CPA management client unavailable")
	}
	items, known := h.readProviderItemsWithStatus(ctx, client)
	if !known && len(items) == 0 {
		return errors.New("upstream providers unavailable")
	}
	targets, areKeysKnown := h.balanceTargetsFromProviders(ctx, items)
	cache, err := h.loadProviderBalanceCache(ctx)
	if err != nil {
		return errors.New("failed to read cached provider balances")
	}

	// Cached observations (including failed checks) set the cadence per key and route.
	// Using the same cache as manual checks avoids another request right after one.
	nowMS := h.now().UnixMilli()
	maps.DeleteFunc(unsavedAttempts, func(fp string, attemptMS int64) bool {
		return cache[fp].ObservedAtMS >= attemptMS || settings.IsIntervalDue(nowMS, attemptMS)
	})
	due := make([]balanceProviderTarget, 0, len(targets))
	seen := make(map[string]bool)
	for _, target := range targets {
		if target.disabled {
			continue
		}
		keys := target.keys[:0]
		for _, key := range target.keys {
			fp := key.fingerprint
			if fp == "" || seen[fp] || !settings.IsIntervalDue(nowMS, max(cache[fp].ObservedAtMS, unsavedAttempts[fp])) {
				continue
			}
			seen[fp] = true
			keys = append(keys, key)
		}
		if len(keys) > 0 {
			target.keys = keys
			due = append(due, target)
		}
	}
	if len(due) > 0 {
		response, err := h.refreshStoredProviderBalances(ctx, client, due, "all", func(action, targetType, targetID, result string, details map[string]any) error {
			details["source"] = "scheduled"
			return h.recordBackgroundAuditStrict(ctx, action, targetType, targetID, result, details)
		})
		if err != nil {
			return fmt.Errorf("record provider balance audit: %w", err)
		}
		if response.PersistError != "" {
			// Keep completed reads on the configured cadence even when the cache cannot be written.
			for ti, target := range due {
				for ki, key := range target.keys {
					unsavedAttempts[key.fingerprint] = response.Providers[ti].Keys[ki].ObservedAtMS
				}
			}
			return errors.New(response.PersistError)
		}
		h.publishStateSync(stateScopeProviderBalances)
	}
	if !areKeysKnown {
		return errors.New("stored provider balance keys unavailable")
	}
	return nil
}
