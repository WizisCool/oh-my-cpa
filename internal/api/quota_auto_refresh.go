package api

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/quota"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
)

// Automatic quota refresh cadence. The loop wakes every minute, which is the resolution a
// reset-driven read needs. A wake with nothing due makes no provider request: it costs the
// settings read, CPA's credential list and the latest stored observations, the same reads
// the dashboard's Credential Quota panel already makes each minute.
const (
	QUOTA_AUTO_REFRESH_TICK = time.Minute
	// A round reads at most this many credentials, and the rest are due again on the next
	// tick. A fleet whose windows all reset at one instant would otherwise turn a single
	// minute into a burst of credential-bearing requests through CPA.
	QUOTA_AUTO_REFRESH_ROUND_LIMIT = 16
	// The same concurrency bound the manual batch refresh uses.
	QUOTA_AUTO_REFRESH_CONCURRENCY = 4
)

// quotaAutoRefreshState remembers when this process last tried each credential. It lives
// in memory because it only exists to stop a failing read from repeating every tick: a
// failed read is never persisted, so the stored observation alone would keep it due.
type quotaAutoRefreshState struct {
	mu                  sync.Mutex
	lastAttemptsMS      map[string]int64
	lastClearAttemptsMS map[string]int64
	// lastRoundError keeps a gateway that stays unreachable from logging the same warning
	// every minute: a failure is logged when it starts or changes, and recovery once.
	lastRoundError string
}

// quotaAutoRefreshRound summarizes one round for the service log.
type quotaAutoRefreshRound struct {
	Due              int
	Refreshed        int
	Failed           int
	ByReset          int
	CooldownsCleared int
	AutoResumed      int
	AutoPaused       int
	// Deferred reads were skipped because the provider asked to wait; they stay due.
	Deferred int
}

// RunQuotaAutoRefresh reads due credentials' quotas in the background until ctx ends.
//
// It is best effort in the way the pricing sync is: a round that cannot reach CPA leaves
// the stored readings as they were, and the next tick tries again. The policy is read on
// every tick, so a change made in the console takes effect within a minute.
func (h *Handler) RunQuotaAutoRefresh(ctx context.Context) error {
	ticker := time.NewTicker(QUOTA_AUTO_REFRESH_TICK)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			round, err := h.runQuotaAutoRefreshRound(ctx)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			h.logQuotaAutoRefreshFailure(err)
			if (round.Due > 0 || round.AutoResumed > 0 || round.AutoPaused > 0) && h.logger != nil {
				h.logger.Info("automatic quota refresh round",
					"due", round.Due, "refreshed", round.Refreshed, "failed", round.Failed,
					"after_reset", round.ByReset, "cooldowns_cleared", round.CooldownsCleared,
					"auto_resumed", round.AutoResumed, "auto_paused", round.AutoPaused, "deferred", round.Deferred)
			}
		}
	}
}

func (h *Handler) loadQuotaAutoRefreshSettings(ctx context.Context) (quota.AutoRefreshSettings, error) {
	raw, isStored, err := h.repo.GetPreference(ctx, repository.PreferenceQuotaAutoRefresh)
	if err != nil {
		return quota.AutoRefreshSettings{}, err
	}
	return quota.ResolveAutoRefreshSettings(raw, isStored), nil
}

// runQuotaAutoRefreshRound performs one tick's work and reports what it did.
func (h *Handler) runQuotaAutoRefreshRound(ctx context.Context) (quotaAutoRefreshRound, error) {
	if h.repo == nil {
		return quotaAutoRefreshRound{}, nil
	}
	settings, err := h.loadQuotaAutoRefreshSettings(ctx)
	if err != nil {
		return quotaAutoRefreshRound{}, err
	}
	pauseSettings := h.loadAutoPauseSettings(ctx)
	hasActivePauses := false
	if !h.cfg.IsDemoMode {
		if active, activeErr := h.repo.HasActiveQuotaAutoPauses(ctx); activeErr == nil {
			hasActivePauses = active
		}
	}
	hasPendingSync := len(h.quotaAutoPause.snapshotPendingManualSync()) > 0
	hasRetrySignals := !h.cfg.IsDemoMode && h.quotaAutoPause.hasRetrySignals(h.now().UnixMilli())
	if !settings.IsEnabled() && !pauseSettings.AnyEnabled() && !hasActivePauses && !hasPendingSync && !hasRetrySignals {
		return quotaAutoRefreshRound{}, nil
	}

	instance, err := h.repo.GetInstance(ctx, defaultInstanceID())
	if errors.Is(err, sql.ErrNoRows) {
		// A deployment with no gateway configured yet has nothing to read.
		return quotaAutoRefreshRound{}, nil
	}
	if err != nil {
		return quotaAutoRefreshRound{}, err
	}
	client, err := h.clientForInstance(ctx, instance)
	if err != nil {
		return quotaAutoRefreshRound{}, err
	}
	authSnap, err := h.readCachedAuthFilesSnapshot(ctx, client)
	if err != nil {
		return quotaAutoRefreshRound{}, err
	}
	snapshotMaxEventID, hasSnapshotWatermark := authSnap.maxErrorEventID, authSnap.hasMaxErrorEvent

	// An index two credentials claim is the workspace's ambiguity diagnostic, not a
	// credential: reading it would store an observation that belongs to neither.
	filesByIndex := make(map[string]management.AuthFile, len(authSnap.files))
	claims := make(map[string]int, len(authSnap.files))
	for _, file := range authSnap.files {
		authIndex := strings.TrimSpace(file.AuthIndex)
		if authIndex == "" {
			continue
		}
		claims[authIndex]++
		filesByIndex[authIndex] = file
	}
	authIndexes := make([]string, 0, len(filesByIndex))
	for authIndex := range filesByIndex {
		if claims[authIndex] == 1 {
			authIndexes = append(authIndexes, authIndex)
		}
	}

	// A cooldown whose recovery times have all passed still blocks the credential until its
	// evidence is cleared. BatchCorrelatedCooldowns cannot find it: its six-hour lookback
	// drops evidence that expired earlier, which is exactly the evidence nobody cleared.
	nowMS := h.now().UnixMilli()
	resumed := h.reconcileAutoPausesInRound(ctx, filesByIndex, claims, nowMS)
	if len(authIndexes) == 0 {
		h.quotaAutoPause.forgetExcept(filesByIndex)
		return quotaAutoRefreshRound{AutoResumed: resumed}, nil
	}
	snapshots, err := h.repo.GetLatestQuotaSnapshots(ctx, authIndexes)
	if err != nil {
		return quotaAutoRefreshRound{}, err
	}
	retryPaused := 0
	if !h.cfg.IsDemoMode {
		if retryBatch := h.quotaAutoPause.takeRetrySignals(nowMS); len(retryBatch) > 0 {
			retryPaused = h.processAutoPauseSignalsWithFiles(ctx, retryBatch, pauseSettings, client, filesByIndex, claims, snapshots, true)
		}
	}
	h.quotaAutoPause.forgetExcept(filesByIndex)

	var expiredCooldowns map[string]int64
	var reconciledCleared, reconciledFailed int
	if h.repo != nil {
		expired, err := h.repo.BatchExpiredCooldowns(ctx, authIndexes, nowMS)
		if err != nil && h.logger != nil {
			h.logger.Warn("expired cooldown lookup failed", "error", err.Error())
		}
		expiredCooldowns = expired
		if hasSnapshotWatermark && snapshotMaxEventID > 0 {
			reconcileCandidates, credErr := h.repo.BatchExpiredCredentialCooldowns(ctx, authIndexes, nowMS)
			if credErr != nil && h.logger != nil {
				h.logger.Warn("expired credential cooldown lookup failed", "error", credErr.Error())
			}
			var clearErr error
			reconciledCleared, reconciledFailed, clearErr = h.operationsService().ReconcileExpiredCPACredentialCooldowns(ctx, authSnap.files, reconcileCandidates, expiredCooldowns, time.UnixMilli(nowMS), snapshotMaxEventID)
			if clearErr != nil && h.logger != nil {
				h.logger.Warn("failed to clear expired cooldown evidence already lifted by CPA", "error", clearErr.Error())
			}
		}
	}

	type dueCredential struct {
		file                management.AuthFile
		route               quota.PluginQuotaRoute
		prior               *quota.NormalizedQuota
		trigger             string
		observedMS          int64
		cooldownRecoverAtMS int64
	}
	listPlugins := cachedPluginListFunc(func(callCtx context.Context) ([]management.PluginItem, error) {
		return h.readCachedRawPlugins(callCtx, client)
	})
	lastAttempts := h.quotaAutoRefresh.snapshotAttempts()
	lastClearAttempts := h.quotaAutoRefresh.snapshotClearAttempts()
	dirtyMap := h.quotaAutoPause.snapshotDirty()
	evaluateDue := func(authIndex string, file management.AuthFile) (dueCredential, bool) {
		caps := quota.CapabilitiesForFile(file)
		effectivePause := pauseSettings.EffectiveFor(authIndex)
		// Only a credential whose windows gate its whole schedule can be paused, so
		// only it earns the denser Dirty-on-Traffic polling the threshold needs.
		canAutoPause := caps.AutoPauseSupported && effectivePause.IsActive()
		route := h.resolvePluginQuotaRoute(ctx, listPlugins, file)
		candidate := quota.AutoRefreshCandidate{
			Provider:             quota.DetectProvider(file.Type, file.Provider),
			IsPluginQuota:        route.IsPlugin && route.Err == nil,
			IsDisabled:           file.Disabled,
			IsSupported:          caps.RefreshSupported,
			LastAttemptAtMS:      lastAttempts[authIndex],
			LastClearAttemptAtMS: lastClearAttempts[authIndex],
			AutoPauseEnabled:     canAutoPause,
			DirtyAtMS:            dirtyMap[authIndex],
		}
		var prior *quota.NormalizedQuota
		if snapshot, ok := snapshots[authIndex]; ok && snapshotMatchesFile(file, snapshot) {
			prior = normalizedQuotaFromSnapshot(authIndex, snapshot)
			candidate.LastObservedAtMS = snapshot.ObservedAtMS
			candidate.ResetAtMS = quota.WindowResetTimes(prior.Windows)
			candidate.WindowResets = quota.WindowResetObservations(prior.Windows, snapshot.ObservedAtMS)
			candidate.IsNearAutoPause = canAutoPause && quota.ShouldDirtyRefreshNearThreshold(effectivePause, prior.Windows)
		}
		if recoverAtMS, ok := expiredCooldowns[authIndex]; ok {
			candidate.ActiveCooldownExpiredAtMS = recoverAtMS
		}
		if gate := h.quotaReadGates.forFile(file); gate != nil {
			candidate.ReadBackoffUntilMS = gate.scheduledReadAt(authIndex)
		}
		trigger := quota.AutoRefreshTrigger(settings, candidate, nowMS)
		if trigger == quota.AutoRefreshTriggerNone {
			return dueCredential{}, false
		}
		return dueCredential{
			file:                file,
			route:               route,
			prior:               prior,
			trigger:             trigger,
			observedMS:          candidate.LastObservedAtMS,
			cooldownRecoverAtMS: expiredCooldowns[authIndex],
		}, true
	}
	due := make([]dueCredential, 0)
	dueIndex := make(map[string]bool)
	for _, authIndex := range authIndexes {
		if item, isDue := evaluateDue(authIndex, filesByIndex[authIndex]); isDue {
			due = append(due, item)
			dueIndex[authIndex] = true
		}
	}
	// Priority tiers within one bounded round:
	//   0. Non-Copilot reset-driven reads (fresh restored readings also clear cooldowns)
	//   1. Expired cooldown clears (never crowded out by Copilot plugin resets)
	//   2. Copilot plugin reset-driven reads (Copilot reads skip capacity-restored clears)
	//   3. Scheduled interval and dirty reads, oldest reading first.
	triggerPriority := func(item dueCredential) int {
		switch item.trigger {
		case quota.AutoRefreshTriggerReset:
			if quota.DetectProvider(item.file.Type, item.file.Provider) == "copilot" {
				return 2
			}
			return 0
		case quota.AutoRefreshTriggerCooldownExpired:
			return 1
		default:
			return 3
		}
	}
	slices.SortFunc(due, func(a, b dueCredential) int {
		if pa, pb := triggerPriority(a), triggerPriority(b); pa != pb {
			return cmp.Compare(pa, pb)
		}
		return cmp.Or(cmp.Compare(a.observedMS, b.observedMS), strings.Compare(a.file.AuthIndex, b.file.AuthIndex))
	})
	round := quotaAutoRefreshRound{
		Due:              len(due),
		CooldownsCleared: reconciledCleared,
		Failed:           reconciledFailed,
		AutoResumed:      resumed,
		AutoPaused:       retryPaused,
	}
	// Also check non-due credentials whose latest snapshot in the current window already
	// crosses a newly lowered auto-pause threshold (0 upstream requests).
	if !h.cfg.IsDemoMode && pauseSettings.AnyEnabled() {
		for _, authIndex := range authIndexes {
			if dueIndex[authIndex] {
				continue
			}
			file := filesByIndex[authIndex]
			if file.Disabled {
				continue
			}
			if snapshot, ok := snapshots[authIndex]; ok && snapshotMatchesFile(file, snapshot) {
				prior := normalizedQuotaFromSnapshot(authIndex, snapshot)
				if h.evaluateAutoPauseForReadingWithSettings(ctx, file, prior, pauseSettings, "policy_sync") {
					round.AutoPaused++
				}
			}
		}
	}
	if len(due) > QUOTA_AUTO_REFRESH_ROUND_LIMIT {
		due = due[:QUOTA_AUTO_REFRESH_ROUND_LIMIT]
	}

	// Idle rounds reuse the warm read cache; when a round is actually about to
	// dispatch upstream quota reads or expired cooldown resets, confirm live CPA
	// credential state and eligibility once so disabled or replaced accounts at
	// the same auth_index are never misattributed or prematurely cleared.
	if len(due) > 0 && h.readCacheTTL(1500*time.Millisecond) > 0 {
		liveResp, liveErr := client.AuthFiles(management.WithFreshAuthFiles(ctx))
		if liveErr != nil {
			return round, liveErr
		}
		liveByIndex, liveClaims := indexAuthFilesByAuthIndex(liveResp.Files)
		verified := make([]dueCredential, 0, len(due))
		for _, item := range due {
			idx := strings.TrimSpace(item.file.AuthIndex)
			liveFile, ok := liveByIndex[idx]
			if !ok || liveClaims[idx] != 1 || liveFile.Disabled {
				continue
			}
			if item.trigger == quota.AutoRefreshTriggerCooldownExpired {
				// Cooldown resets target auth_index on CPA; require the same
				// live enabled credential identity before clearing.
				if headerCredentialIdentity(liveFile) != headerCredentialIdentity(item.file) {
					continue
				}
				item.file = liveFile
				verified = append(verified, item)
				continue
			}
			// Re-evaluate live route, capabilities, prior observation, and due
			// trigger so a plugin-route change or replacement credential never
			// inherits stale routing or a predecessor's trigger.
			rechecked, stillDue := evaluateDue(idx, liveFile)
			if !stillDue || rechecked.trigger == quota.AutoRefreshTriggerCooldownExpired {
				continue
			}
			verified = append(verified, rechecked)
		}
		due = verified
		round.Due = len(due)
	}

	svc := h.newQuotaService(client)
	var wg sync.WaitGroup
	var countMu sync.Mutex
	cpaCooldownResetSucceeded := false
	sem := make(chan struct{}, QUOTA_AUTO_REFRESH_CONCURRENCY)
	for _, credential := range due {
		authIndex := strings.TrimSpace(credential.file.AuthIndex)
		previousAttemptMS := lastAttempts[authIndex]
		if credential.trigger == quota.AutoRefreshTriggerCooldownExpired {
			h.quotaAutoRefresh.recordClearAttempt(authIndex, nowMS)
		} else {
			h.quotaAutoRefresh.recordAttempt(authIndex, nowMS)
		}
		wg.Add(1)
		go func(file management.AuthFile, route quota.PluginQuotaRoute, prior *quota.NormalizedQuota, trigger string, recoverAtMS int64) {
			defer wg.Done()
			if trigger == quota.AutoRefreshTriggerCooldownExpired || h.holdsCallerSlot(file) {
				sem <- struct{}{}
				defer func() { <-sem }()
			}

			// An expired cooldown needs a clear, not a read: the same CPA reset and evidence
			// wipe the operator's Clear Cooldown performs.
			if trigger == quota.AutoRefreshTriggerCooldownExpired {
				authIndex := strings.TrimSpace(file.AuthIndex)
				clearErr := svc.ClearCPACooldown(ctx, authIndex)
				h.invalidateReadCachesForScopes("management-auth-files")
				var evidenceErr error
				if clearErr == nil && h.repo != nil {
					evidenceErr = h.repo.ClearCooldownEvidence(ctx, authIndex)
				}
				countMu.Lock()
				defer countMu.Unlock()
				if clearErr == nil {
					cpaCooldownResetSucceeded = true
				}
				if clearErr != nil || evidenceErr != nil {
					round.Failed++
				} else {
					round.CooldownsCleared++
				}
				h.recordAutomaticCooldownClear(authIndex, "recovery_time_passed", clearErr, evidenceErr)
				h.logExpiredCooldownClear(authIndex, recoverAtMS, clearErr, evidenceErr)
				return
			}

			refreshed, attemptedAtMS, err := h.refreshAutomaticQuotaReadingWithAttemptAndRoute(ctx, svc, file, prior, route)
			if err == nil && refreshed != nil && refreshed.IsDeferred {
				// Nothing was sent, so the attempt this round recorded is taken back: the read
				// stays due as it was and goes out once the provider's pause has passed.
				h.quotaAutoRefresh.restoreAttempt(authIndex, previousAttemptMS)
				countMu.Lock()
				round.Deferred++
				countMu.Unlock()
				return
			}
			// The same persistence rule as a manual refresh: a failed or stale read
			// never replaces the last good observation.
			isRefreshed := err == nil && refreshed != nil
			if isRefreshed {
				if isUsable, _ := quota.ReadOutcome(refreshed, nil); !isUsable {
					isRefreshed = false
				} else if persistErr := h.persistNormalizedQuotaSnapshotForFile(ctx, file, refreshed); persistErr != nil {
					h.recordQuotaReadAttempt(ctx, file, attemptedAtMS, nil, errQuotaSnapshotPersistFailed)
					h.invalidateReadCachesForScopes("management-quota")
					isRefreshed = false
				} else {
					h.quotaAutoPause.clearDirtyUpTo(authIndex, refreshed.ObservedAtMS)
				}
			}
			paused := false
			if isRefreshed {
				paused = h.evaluateAutoPauseForReadingWithSettings(ctx, file, refreshed, pauseSettings, "quota_refresh")
			}
			countMu.Lock()
			defer countMu.Unlock()
			if !isRefreshed {
				round.Failed++
				return
			}
			round.Refreshed++
			if paused {
				round.AutoPaused++
			}
			if trigger == quota.AutoRefreshTriggerReset {
				round.ByReset++
			}
		}(credential.file, credential.route, credential.prior, credential.trigger, credential.cooldownRecoverAtMS)
	}
	wg.Wait()
	h.quotaAutoRefresh.forgetExcept(filesByIndex)
	h.quotaReadGates.forgetExcept(filesByIndex)
	if round.CooldownsCleared > 0 || cpaCooldownResetSucceeded {
		h.publishStateSync("management-auth-files", "management-quota")
	} else if round.Refreshed > 0 || round.Failed > 0 {
		h.publishStateSync("management-quota")
	}
	return round, nil
}

func (h *Handler) logQuotaAutoRefreshFailure(err error) {
	message := ""
	if err != nil {
		message = err.Error()
	}
	h.quotaAutoRefresh.mu.Lock()
	previous := h.quotaAutoRefresh.lastRoundError
	h.quotaAutoRefresh.lastRoundError = message
	h.quotaAutoRefresh.mu.Unlock()
	if h.logger == nil || message == previous {
		return
	}
	if message == "" {
		h.logger.Info("automatic quota refresh rounds recovered")
		return
	}
	h.logger.Warn("automatic quota refresh round failed", "error", message)
}

func (s *quotaAutoRefreshState) snapshotAttempts() map[string]int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.lastAttemptsMS)
}

func (s *quotaAutoRefreshState) snapshotClearAttempts() map[string]int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.lastClearAttemptsMS)
}

func (s *quotaAutoRefreshState) recordAttempt(authIndex string, nowMS int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lastAttemptsMS == nil {
		s.lastAttemptsMS = make(map[string]int64)
	}
	s.lastAttemptsMS[authIndex] = nowMS
}

func (s *quotaAutoRefreshState) recordClearAttempt(authIndex string, nowMS int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lastClearAttemptsMS == nil {
		s.lastClearAttemptsMS = make(map[string]int64)
	}
	s.lastClearAttemptsMS[authIndex] = nowMS
}

// restoreAttempt puts back the attempt a round recorded for a read it did not send.
func (s *quotaAutoRefreshState) restoreAttempt(authIndex string, previousMS int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if previousMS == 0 {
		delete(s.lastAttemptsMS, authIndex)
		return
	}
	s.lastAttemptsMS[authIndex] = previousMS
}

// forgetExcept drops attempts for credentials CPA no longer lists, so the map is bounded
// by the fleet rather than by every index the process has ever seen.
func (s *quotaAutoRefreshState) forgetExcept(current map[string]management.AuthFile) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for authIndex := range s.lastAttemptsMS {
		if _, ok := current[authIndex]; !ok {
			delete(s.lastAttemptsMS, authIndex)
		}
	}
	for authIndex := range s.lastClearAttemptsMS {
		if _, ok := current[authIndex]; !ok {
			delete(s.lastClearAttemptsMS, authIndex)
		}
	}
}

// logExpiredCooldownClear records every automatic release by credential, so an operator can see
// which credential was released and when its recovery time had passed.
func (h *Handler) logExpiredCooldownClear(authIndex string, recoverAtMS int64, clearErr, evidenceErr error) {
	if clearErr != nil || evidenceErr != nil {
		h.logCooldownClearFailure("expired CPA cooldown clear failed", authIndex, recoverAtMS, clearErr, evidenceErr)
		return
	}
	if h.logger != nil {
		h.logger.Info("expired CPA cooldown cleared", "auth_index", authIndex, "recover_at_ms", recoverAtMS)
	}
}

// logCooldownClearFailure names which step of an automatic release failed. CPA errors can carry
// upstream bodies, so only their status is kept, as the redemption path does.
func (h *Handler) logCooldownClearFailure(message, authIndex string, recoverAtMS int64, clearErr, evidenceErr error) {
	if h.logger == nil {
		return
	}
	attrs := []any{"auth_index", authIndex}
	if recoverAtMS > 0 {
		attrs = append(attrs, "recover_at_ms", recoverAtMS)
	}
	if clearErr != nil {
		attrs = append(attrs, "step", "cpa_reset", "status_code", cpaErrorStatus(clearErr))
	} else {
		attrs = append(attrs, "step", "evidence_wipe", "error", evidenceErr.Error())
	}
	h.logger.Warn(message, attrs...)
}

// recordAutomaticCooldownClear keeps an automatic release in the audit trail beside the
// operator's quota.clear_cooldown, because both change what CPA routes to.
func (h *Handler) recordAutomaticCooldownClear(authIndex, reason string, clearErr, evidenceErr error) {
	result, details := "success", map[string]any{"reason": reason}
	switch {
	case clearErr != nil:
		result, details["step"], details["status_code"] = "failure", "cpa_reset", cpaErrorStatus(clearErr)
	case evidenceErr != nil:
		result, details["step"] = "failure", "evidence_wipe"
	}
	h.recordAuditWithoutRequest("quota.clear_cooldown.automatic", "quota", authIndex, result, details)
}

// cpaErrorStatus is the HTTP status of a CPA management error, or zero when it never answered.
func cpaErrorStatus(err error) int {
	var httpError *management.HTTPError
	if errors.As(err, &httpError) {
		return httpError.StatusCode
	}
	return 0
}
