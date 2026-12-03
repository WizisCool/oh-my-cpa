package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"strings"
	"sync"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/operations"
	"github.com/oh-my-cpa/oh-my-cpa/internal/quota"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
	"github.com/oh-my-cpa/oh-my-cpa/internal/usage"
)

var errAutoPauseStateMismatch = errors.New("auto_pause_state_mismatch")

const autoPauseAuditTimeout = 5 * time.Second

type quotaAutoPauseSignal struct {
	signal      *usage.QuotaSignalSnapshot
	timestampMS int64
	is429       bool
}

type quotaAutoPauseState struct {
	policyMu            sync.Mutex
	mu                  sync.Mutex
	dirtyAtMS           map[string]int64
	pending             map[string]quotaAutoPauseSignal
	retrySignals        map[string]quotaAutoPauseSignal
	creditResetCutoffMS map[string]int64
	pendingManualSync   map[string]bool
	draining            bool
	closed              bool
	ctx                 context.Context
	cancel              context.CancelFunc
	wg                  sync.WaitGroup
}

// CloseAutoPause cancels any in-flight real-time signal evaluation and waits for it to exit.
func (h *Handler) CloseAutoPause() {
	if h == nil {
		return
	}
	h.quotaAutoPause.mu.Lock()
	h.quotaAutoPause.closed = true
	cancel := h.quotaAutoPause.cancel
	h.quotaAutoPause.pending = nil
	h.quotaAutoPause.retrySignals = nil
	h.quotaAutoPause.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	h.quotaAutoPause.wg.Wait()
}

func (s *quotaAutoPauseState) ensureContextLocked() context.Context {
	if s.ctx == nil {
		s.ctx, s.cancel = context.WithCancel(context.Background())
	}
	return s.ctx
}

func (s *quotaAutoPauseState) snapshotDirty() map[string]int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.dirtyAtMS)
}

func (s *quotaAutoPauseState) clearDirtyUpTo(authIndex string, observedAtMS int64) {
	if authIndex == "" || observedAtMS <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if dirtyMS, ok := s.dirtyAtMS[authIndex]; ok && dirtyMS <= observedAtMS {
		delete(s.dirtyAtMS, authIndex)
	}
	if retry, ok := s.retrySignals[authIndex]; ok && retry.timestampMS <= observedAtMS {
		delete(s.retrySignals, authIndex)
	}
}

func (s *quotaAutoPauseState) recordCreditResetCutoff(authIndex string, cutoffMS int64) {
	authIndex = strings.TrimSpace(authIndex)
	if authIndex == "" || cutoffMS <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.creditResetCutoffMS == nil {
		s.creditResetCutoffMS = make(map[string]int64)
	}
	if cutoffMS > s.creditResetCutoffMS[authIndex] {
		s.creditResetCutoffMS[authIndex] = cutoffMS
	}
	if existing, ok := s.pending[authIndex]; ok && existing.timestampMS <= cutoffMS {
		delete(s.pending, authIndex)
	}
	if existing, ok := s.retrySignals[authIndex]; ok && existing.timestampMS <= cutoffMS {
		delete(s.retrySignals, authIndex)
	}
	if dirtyMS, ok := s.dirtyAtMS[authIndex]; ok && dirtyMS <= cutoffMS {
		delete(s.dirtyAtMS, authIndex)
	}
}

func (s *quotaAutoPauseState) isBeforeCreditResetCutoff(authIndex string, timestampMS int64) bool {
	if authIndex == "" {
		return false
	}
	s.mu.Lock()
	cutoff := s.creditResetCutoffMS[authIndex]
	s.mu.Unlock()
	return cutoff > 0 && timestampMS <= cutoff
}

func signalHasFutureWindow(signal *usage.QuotaSignalSnapshot, nowMS int64) bool {
	if signal == nil {
		return false
	}
	for _, w := range signal.Windows {
		if w.ResetAtMS > nowMS {
			return true
		}
	}
	return false
}

func (s *quotaAutoPauseState) retainBatchForRetry(batch map[string]quotaAutoPauseSignal, nowMS int64) {
	if len(batch) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	for authIndex, item := range batch {
		if authIndex == "" {
			continue
		}
		if cutoff := s.creditResetCutoffMS[authIndex]; cutoff > 0 && item.timestampMS <= cutoff {
			continue
		}
		markTS := item.timestampMS
		if markTS <= 0 {
			markTS = nowMS
		}
		if markTS > 0 {
			if s.dirtyAtMS == nil {
				s.dirtyAtMS = make(map[string]int64)
			}
			if markTS > s.dirtyAtMS[authIndex] {
				s.dirtyAtMS[authIndex] = markTS
			}
		}
		if item.signal != nil && signalHasFutureWindow(item.signal, nowMS) {
			if s.retrySignals == nil {
				s.retrySignals = make(map[string]quotaAutoPauseSignal)
			}
			existing, ok := s.retrySignals[authIndex]
			if !ok || existing.signal == nil || item.timestampMS >= existing.timestampMS {
				s.retrySignals[authIndex] = item
			}
		}
	}
}

func (s *quotaAutoPauseState) takeRetrySignals(nowMS int64) map[string]quotaAutoPauseSignal {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.retrySignals) == 0 {
		return nil
	}
	out := make(map[string]quotaAutoPauseSignal, len(s.retrySignals))
	for authIndex, item := range s.retrySignals {
		if cutoff := s.creditResetCutoffMS[authIndex]; cutoff > 0 && item.timestampMS <= cutoff {
			continue
		}
		if item.signal != nil && !signalHasFutureWindow(item.signal, nowMS) {
			continue
		}
		out[authIndex] = item
	}
	s.retrySignals = nil
	return out
}

func (s *quotaAutoPauseState) setPendingManualSync(authIndex string, disabled bool) {
	if authIndex == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pendingManualSync == nil {
		s.pendingManualSync = make(map[string]bool)
	}
	s.pendingManualSync[authIndex] = disabled
}

func (s *quotaAutoPauseState) clearPendingManualSync(authIndex string, clearRetry bool) {
	if authIndex == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.pendingManualSync, authIndex)
	if clearRetry {
		delete(s.retrySignals, authIndex)
	}
}

func (s *quotaAutoPauseState) hasPendingManualSync(authIndex string) bool {
	if authIndex == "" {
		return false
	}
	s.mu.Lock()
	_, ok := s.pendingManualSync[authIndex]
	s.mu.Unlock()
	return ok
}

func (s *quotaAutoPauseState) snapshotPendingManualSync() map[string]bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.pendingManualSync)
}

func (s *quotaAutoPauseState) forgetExcept(current map[string]management.AuthFile) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for authIndex := range s.dirtyAtMS {
		if _, ok := current[authIndex]; !ok {
			delete(s.dirtyAtMS, authIndex)
		}
	}
	for authIndex := range s.retrySignals {
		if _, ok := current[authIndex]; !ok {
			delete(s.retrySignals, authIndex)
		}
	}
	for authIndex := range s.creditResetCutoffMS {
		if _, ok := current[authIndex]; !ok {
			delete(s.creditResetCutoffMS, authIndex)
		}
	}
	for authIndex := range s.pendingManualSync {
		if _, ok := current[authIndex]; !ok {
			delete(s.pendingManualSync, authIndex)
		}
	}
}

// HandleIngestedUsageEvents accepts committed usage events from the ingest processor
// without blocking decoding. Header-bearing events trigger immediate threshold checks;
// headerless traffic records dirty timestamps for the 1m Dirty-on-Traffic loop.
func (h *Handler) HandleIngestedUsageEvents(events []usage.Event) {
	if h == nil || h.repo == nil || h.cfg.IsDemoMode || len(events) == 0 {
		return
	}
	h.quotaAutoPause.mu.Lock()
	defer h.quotaAutoPause.mu.Unlock()
	if h.quotaAutoPause.closed {
		return
	}
	for _, ev := range events {
		authIndex := strings.TrimSpace(ev.AuthIndex)
		if authIndex == "" {
			continue
		}
		if cutoff := h.quotaAutoPause.creditResetCutoffMS[authIndex]; cutoff > 0 && ev.TimestampMS <= cutoff {
			continue
		}
		if ev.QuotaSignal != nil {
			if h.quotaAutoPause.pending == nil {
				h.quotaAutoPause.pending = make(map[string]quotaAutoPauseSignal)
			}
			existing, ok := h.quotaAutoPause.pending[authIndex]
			if !ok || existing.signal == nil || ev.TimestampMS >= existing.timestampMS {
				h.quotaAutoPause.pending[authIndex] = quotaAutoPauseSignal{
					signal:      ev.QuotaSignal,
					timestampMS: ev.TimestampMS,
				}
			}
			// Keep dirtyAtMS until processAutoPauseSignals handles the header cleanly.
			if h.quotaAutoPause.dirtyAtMS == nil {
				h.quotaAutoPause.dirtyAtMS = make(map[string]int64)
			}
			if ev.TimestampMS > h.quotaAutoPause.dirtyAtMS[authIndex] {
				h.quotaAutoPause.dirtyAtMS[authIndex] = ev.TimestampMS
			}
			continue
		}

		if h.quotaAutoPause.dirtyAtMS == nil {
			h.quotaAutoPause.dirtyAtMS = make(map[string]int64)
		}
		if ev.TimestampMS > h.quotaAutoPause.dirtyAtMS[authIndex] {
			h.quotaAutoPause.dirtyAtMS[authIndex] = ev.TimestampMS
		}
		if ev.Failed && ev.FailStatusCode == 429 {
			if h.quotaAutoPause.pending == nil {
				h.quotaAutoPause.pending = make(map[string]quotaAutoPauseSignal)
			}
			existing, ok := h.quotaAutoPause.pending[authIndex]
			if !ok || (existing.signal == nil && ev.TimestampMS >= existing.timestampMS) {
				h.quotaAutoPause.pending[authIndex] = quotaAutoPauseSignal{
					timestampMS: ev.TimestampMS,
					is429:       true,
				}
			}
		}
	}
	if len(h.quotaAutoPause.pending) > 0 && !h.quotaAutoPause.draining {
		h.startAutoPauseDrainLocked()
	}
}

// HandleIngestedErrorEvent triggers a fast quota fallback check when CPA emits a 429
// or quota-exceeded error notification.
func (h *Handler) HandleIngestedErrorEvent(authIndex string, statusCode int, quotaExceeded bool, timestampMS int64) {
	if h == nil || h.repo == nil || h.cfg.IsDemoMode {
		return
	}
	authIndex = strings.TrimSpace(authIndex)
	if authIndex == "" || (statusCode != 429 && !quotaExceeded) {
		return
	}
	h.quotaAutoPause.mu.Lock()
	defer h.quotaAutoPause.mu.Unlock()
	if h.quotaAutoPause.closed {
		return
	}
	if cutoff := h.quotaAutoPause.creditResetCutoffMS[authIndex]; cutoff > 0 && timestampMS <= cutoff {
		return
	}
	if h.quotaAutoPause.dirtyAtMS == nil {
		h.quotaAutoPause.dirtyAtMS = make(map[string]int64)
	}
	if timestampMS > h.quotaAutoPause.dirtyAtMS[authIndex] {
		h.quotaAutoPause.dirtyAtMS[authIndex] = timestampMS
	}
	if h.quotaAutoPause.pending == nil {
		h.quotaAutoPause.pending = make(map[string]quotaAutoPauseSignal)
	}
	existing, ok := h.quotaAutoPause.pending[authIndex]
	if !ok || (existing.signal == nil && timestampMS >= existing.timestampMS) {
		h.quotaAutoPause.pending[authIndex] = quotaAutoPauseSignal{
			timestampMS: timestampMS,
			is429:       true,
		}
	}
	if !h.quotaAutoPause.draining {
		h.startAutoPauseDrainLocked()
	}
}

func (h *Handler) startAutoPauseDrainLocked() {
	ctx := h.quotaAutoPause.ensureContextLocked()
	h.quotaAutoPause.draining = true
	h.quotaAutoPause.wg.Add(1)
	go func() {
		defer h.quotaAutoPause.wg.Done()
		h.drainAutoPauseQueue(ctx)
	}()
}

func (h *Handler) drainAutoPauseQueue(ctx context.Context) {
	for {
		h.quotaAutoPause.mu.Lock()
		if h.quotaAutoPause.closed || ctx.Err() != nil || len(h.quotaAutoPause.pending) == 0 {
			h.quotaAutoPause.draining = false
			h.quotaAutoPause.mu.Unlock()
			return
		}
		batch := h.quotaAutoPause.pending
		h.quotaAutoPause.pending = nil
		h.quotaAutoPause.mu.Unlock()

		runCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		h.processAutoPauseSignals(runCtx, batch)
		cancel()
	}
}

func (h *Handler) loadAutoPauseSettings(ctx context.Context) quota.AutoPauseSettings {
	if h == nil || h.repo == nil {
		return quota.DefaultAutoPauseSettings()
	}
	raw, isStored, err := h.repo.GetPreference(ctx, repository.PreferenceQuotaAutoPause)
	if err != nil {
		return quota.DefaultAutoPauseSettings()
	}
	return quota.ResolveAutoPauseSettings(raw, isStored)
}

func (h *Handler) processAutoPauseSignals(ctx context.Context, batch map[string]quotaAutoPauseSignal) {
	if h == nil || h.repo == nil || h.cfg.IsDemoMode || len(batch) == 0 {
		return
	}
	settings := h.loadAutoPauseSettings(ctx)
	if !settings.AnyEnabled() {
		return
	}

	hasCandidate := false
	for authIndex := range batch {
		if settings.EffectiveFor(authIndex).IsActive() {
			hasCandidate = true
			break
		}
	}
	if !hasCandidate {
		return
	}

	client, err := h.capabilityClient(ctx)
	if err != nil {
		h.quotaAutoPause.retainBatchForRetry(batch, h.now().UnixMilli())
		return
	}
	filesResp, err := client.AuthFiles(ctx)
	if err != nil {
		h.quotaAutoPause.retainBatchForRetry(batch, h.now().UnixMilli())
		return
	}
	filesByIndex, claims := indexAuthFilesByAuthIndex(filesResp.Files)
	h.processAutoPauseSignalsWithFiles(ctx, batch, settings, client, filesByIndex, claims)
}

func (h *Handler) processAutoPauseSignalsWithFiles(
	ctx context.Context,
	batch map[string]quotaAutoPauseSignal,
	settings quota.AutoPauseSettings,
	client *management.Client,
	filesByIndex map[string]management.AuthFile,
	claims map[string]int,
) int {
	nowMS := h.now().UnixMilli()
	var svc *quota.Service
	paused := 0

	for authIndex, item := range batch {
		if ctx.Err() != nil {
			h.quotaAutoPause.retainBatchForRetry(map[string]quotaAutoPauseSignal{authIndex: item}, nowMS)
			continue
		}
		if h.quotaAutoPause.isBeforeCreditResetCutoff(authIndex, item.timestampMS) {
			h.quotaAutoPause.clearDirtyUpTo(authIndex, item.timestampMS)
			continue
		}
		if claims[authIndex] != 1 {
			continue
		}
		file, ok := filesByIndex[authIndex]
		if !ok || file.Disabled {
			continue
		}
		thresholds := settings.EffectiveFor(authIndex)
		if !thresholds.IsActive() {
			h.quotaAutoPause.clearDirtyUpTo(authIndex, item.timestampMS)
			continue
		}

		if item.signal != nil {
			windows := windowsFromQuotaSignal(item.signal)
			breach := quota.EvaluateAutoPause(thresholds, windows, nowMS)
			if breach == nil {
				h.quotaAutoPause.clearDirtyUpTo(authIndex, item.timestampMS)
				continue
			}
			applied, err := h.applyQuotaAutoPause(ctx, file, breach, "usage_headers", item.timestampMS, false)
			if err == nil {
				h.quotaAutoPause.clearDirtyUpTo(authIndex, item.timestampMS)
				if applied {
					file.Disabled = true
					filesByIndex[authIndex] = file
					paused++
				}
				continue
			}
			if errors.Is(err, errAutoPauseStateMismatch) {
				h.quotaAutoPause.clearDirtyUpTo(authIndex, item.timestampMS)
				continue
			}
			h.quotaAutoPause.retainBatchForRetry(map[string]quotaAutoPauseSignal{authIndex: item}, nowMS)
			if h.logger != nil {
				attrs := append([]any{"auth_index", authIndex}, safeAutoPauseLogAttrs(err)...)
				h.logger.Warn("auto-pause from response headers failed", attrs...)
			}
			continue
		}

		if item.is429 {
			provider := quota.DetectProvider(file.Type, file.Provider)
			if !quota.IsAutoRefreshProvider(provider) || !quota.CapabilitiesForFile(file).RefreshSupported {
				continue
			}
			if gate := h.quotaReadGates.forFile(file); gate != nil && gate.scheduledReadAt(authIndex) > nowMS {
				continue
			}
			if svc == nil {
				svc = h.newQuotaService(client)
			}
			prior := h.loadPriorNormalizedQuota(ctx, authIndex)
			refreshed, rErr := h.refreshAutomaticQuotaReading(ctx, svc, file, prior)
			if rErr != nil || refreshed == nil || refreshed.IsDeferred {
				continue
			}
			if isUsable, _ := quota.ReadOutcome(refreshed, nil); !isUsable {
				continue
			}
			if persistErr := h.persistNormalizedQuotaSnapshot(ctx, refreshed); persistErr != nil {
				continue
			}
			h.quotaAutoPause.clearDirtyUpTo(authIndex, refreshed.ObservedAtMS)
			if h.evaluateAutoPauseForReadingWithSettings(ctx, file, refreshed, settings, "error_429_refresh") {
				file.Disabled = true
				filesByIndex[authIndex] = file
				paused++
			}
		}
	}
	return paused
}

func safeAutoPauseLogAttrs(err error) []any {
	if err == nil {
		return nil
	}
	var httpErr *management.HTTPError
	if errors.As(err, &httpErr) {
		return []any{"error", publicCPAErrorMessage(err), "status_code", httpErr.StatusCode}
	}
	if errors.Is(err, management.ErrManagementDisabled) ||
		errors.Is(err, management.ErrManagementV8Required) ||
		errors.Is(err, management.ErrVerificationNotApplied) ||
		errors.Is(err, management.ErrConfigBackupUnavailable) ||
		errors.Is(err, management.ErrConfigPartiallyApplied) ||
		errors.Is(err, management.ErrConfigYAMLTooLarge) {
		return []any{"error", publicCPAErrorMessage(err)}
	}
	if _, rejected := management.IsConfigRejected(err); rejected {
		return []any{"error", publicCPAErrorMessage(err)}
	}
	return []any{"error", err.Error()}
}

func isDefinitiveCPADisableRejection(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, errAutoPauseStateMismatch) ||
		errors.Is(err, management.ErrManagementDisabled) ||
		errors.Is(err, management.ErrManagementV8Required) {
		return true
	}
	var httpErr *management.HTTPError
	return errors.As(err, &httpErr) && httpErr.StatusCode >= 400 && httpErr.StatusCode < 500
}

func (h *Handler) shouldRollbackAfterAmbiguousCPADisable(authIndex string) bool {
	probeCtx, cancel := context.WithTimeout(context.Background(), autoPauseAuditTimeout)
	defer cancel()
	client, err := h.capabilityClient(probeCtx)
	if err != nil {
		return false
	}
	filesResp, err := client.AuthFiles(probeCtx)
	if err != nil {
		return false
	}
	filesByIndex, claims := indexAuthFilesByAuthIndex(filesResp.Files)
	if claims[authIndex] != 1 {
		return false
	}
	live, ok := filesByIndex[authIndex]
	return ok && !live.Disabled
}

func windowsFromQuotaSignal(signal *usage.QuotaSignalSnapshot) []quota.QuotaWindow {
	if signal == nil || len(signal.Windows) == 0 {
		return nil
	}
	windows := make([]quota.QuotaWindow, 0, len(signal.Windows))
	for _, w := range signal.Windows {
		used := w.UsedPercent
		resetAt := w.ResetAtMS
		windows = append(windows, quota.QuotaWindow{
			ID:          w.ID,
			Kind:        w.ID,
			Scope:       "standard",
			UsedPercent: &used,
			ResetAtMS:   &resetAt,
		})
	}
	return windows
}

func indexAuthFilesByAuthIndex(files []management.AuthFile) (map[string]management.AuthFile, map[string]int) {
	filesByIndex := make(map[string]management.AuthFile, len(files))
	claims := make(map[string]int, len(files))
	for _, file := range files {
		authIndex := strings.TrimSpace(file.AuthIndex)
		if authIndex == "" {
			continue
		}
		claims[authIndex]++
		filesByIndex[authIndex] = file
	}
	return filesByIndex, claims
}

func credentialAutoPauseIdentity(file management.AuthFile) (provider, accountID string) {
	provider = quota.DetectProvider(file.Type, file.Provider)
	chatgptAcct := strings.TrimSpace(file.CodexChatgptAccountID())
	id := strings.TrimSpace(file.ID)
	email := strings.ToLower(strings.TrimSpace(file.Email))
	acct := strings.TrimSpace(file.Account)
	if chatgptAcct == "" && id == "" && email == "" && acct == "" {
		return provider, ""
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%s\x00%s", chatgptAcct, id, email, acct)))
	return provider, "sha256:" + hex.EncodeToString(sum[:16])
}

func matchesAutoPauseIdentity(file management.AuthFile, rec repository.QuotaAutoPauseRecord) bool {
	provider, accountID := credentialAutoPauseIdentity(file)
	if strings.TrimSpace(file.Name) != rec.FileName {
		return false
	}
	if provider != rec.Provider {
		return false
	}
	if rec.AccountID != "" && accountID != rec.AccountID {
		return false
	}
	return true
}

func (h *Handler) recordBackgroundAuditStrict(ctx context.Context, action, targetType, targetID, result string, details map[string]any) error {
	if h == nil || h.repo == nil {
		return errors.New("repository is unavailable")
	}
	auditCtx, cancel := context.WithTimeout(ctx, autoPauseAuditTimeout)
	defer cancel()
	_, err := h.repo.RecordAuditEvent(auditCtx, repository.AuditEvent{
		OccurredAtMS: h.now().UnixMilli(),
		Action:       action,
		TargetType:   targetType,
		TargetID:     targetID,
		Result:       result,
		Details:      details,
	})
	return err
}

func (h *Handler) evaluateAutoPauseForReading(ctx context.Context, file management.AuthFile, reading *quota.NormalizedQuota, source string) bool {
	if h == nil || h.repo == nil || h.cfg.IsDemoMode || reading == nil || file.Disabled {
		return false
	}
	settings := h.loadAutoPauseSettings(ctx)
	return h.evaluateAutoPauseForReadingWithSettings(ctx, file, reading, settings, source)
}

func (h *Handler) evaluateAutoPauseForReadingWithSettings(
	ctx context.Context,
	file management.AuthFile,
	reading *quota.NormalizedQuota,
	settings quota.AutoPauseSettings,
	source string,
) bool {
	if h == nil || h.repo == nil || h.cfg.IsDemoMode || reading == nil || file.Disabled || reading.IsDeferred {
		return false
	}
	if isUsable, _ := quota.ReadOutcome(reading, nil); !isUsable {
		return false
	}
	authIndex := strings.TrimSpace(file.AuthIndex)
	if authIndex == "" {
		return false
	}
	thresholds := settings.EffectiveFor(authIndex)
	if !thresholds.IsActive() {
		return false
	}
	breach := quota.EvaluateAutoPause(thresholds, reading.Windows, h.now().UnixMilli())
	if breach == nil {
		return false
	}
	applied, err := h.applyQuotaAutoPause(ctx, file, breach, source, reading.ObservedAtMS, source == "policy_sync")
	if err != nil {
		if h.logger != nil && !errors.Is(err, errAutoPauseStateMismatch) {
			attrs := append([]any{"auth_index", authIndex, "source", source}, safeAutoPauseLogAttrs(err)...)
			h.logger.Warn("auto-pause credential failed", attrs...)
		}
		return false
	}
	return applied
}

func liveBreachThresholdPercent(thresholds quota.EffectiveAutoPauseThresholds, breach *quota.AutoPauseBreach) (int, bool) {
	if breach == nil {
		return 0, false
	}
	switch breach.WindowID {
	case "five_hour":
		if thresholds.FiveHourMaxUsedPercent != nil && breach.UsedPercent >= float64(*thresholds.FiveHourMaxUsedPercent) {
			return *thresholds.FiveHourMaxUsedPercent, true
		}
	case "weekly":
		if thresholds.WeeklyMaxUsedPercent != nil && breach.UsedPercent >= float64(*thresholds.WeeklyMaxUsedPercent) {
			return *thresholds.WeeklyMaxUsedPercent, true
		}
	}
	return 0, false
}

func (h *Handler) flushPendingManualSyncFor(ctx context.Context, authIndex string) error {
	h.quotaAutoPause.mu.Lock()
	disabled, hasPending := h.quotaAutoPause.pendingManualSync[authIndex]
	h.quotaAutoPause.mu.Unlock()
	if !hasPending {
		return nil
	}
	if disabled {
		if err := h.repo.ClearActiveQuotaAutoPause(ctx, authIndex); err != nil {
			return err
		}
		h.quotaAutoPause.clearPendingManualSync(authIndex, true)
		return nil
	}
	if err := h.repo.SuppressActiveQuotaAutoPause(ctx, authIndex, h.now().UnixMilli()); err != nil {
		return err
	}
	h.quotaAutoPause.clearPendingManualSync(authIndex, false)
	return nil
}

func (h *Handler) flushAllPendingManualSync(ctx context.Context) {
	pending := h.quotaAutoPause.snapshotPendingManualSync()
	for authIndex := range pending {
		if ctx.Err() != nil {
			return
		}
		_ = h.flushPendingManualSyncFor(ctx, authIndex)
	}
}

func (h *Handler) applyQuotaAutoPause(
	ctx context.Context,
	file management.AuthFile,
	breach *quota.AutoPauseBreach,
	source string,
	observationMS int64,
	checkSnapshotCurrent bool,
) (bool, error) {
	if h == nil || h.repo == nil || h.cfg.IsDemoMode || breach == nil || file.Disabled {
		return false, nil
	}
	authIndex := strings.TrimSpace(file.AuthIndex)
	if authIndex == "" || strings.TrimSpace(file.Name) == "" {
		return false, nil
	}
	if err := h.flushPendingManualSyncFor(ctx, authIndex); err != nil {
		return false, err
	}
	provider, accountID := credentialAutoPauseIdentity(file)

	existing, err := h.repo.GetQuotaAutoPause(ctx, authIndex)
	if err != nil {
		return false, err
	}
	if existing != nil {
		if existing.IsActivePause() {
			return false, nil
		}
		if existing.SuppressedUntilMS != nil && breach.ResetAtMS <= *existing.SuppressedUntilMS+quota.AUTO_REFRESH_RESET_GRACE.Milliseconds() {
			return false, nil
		}
	}

	nowMS := h.now().UnixMilli()
	auditDetails := map[string]any{
		"auth_index":        authIndex,
		"provider":          provider,
		"source":            source,
		"window":            breach.WindowID,
		"used_percent":      breach.UsedPercent,
		"threshold_percent": breach.ThresholdPercent,
		"reset_at_ms":       breach.ResetAtMS,
		"recover_at_ms":     breach.RecoverAtMS,
	}
	if err := h.recordBackgroundAuditStrict(ctx, "quota.auto_pause", "auth_file", file.Name, "attempt", auditDetails); err != nil {
		return false, err
	}

	var prevRecord *repository.QuotaAutoPauseRecord
	persistedInVerify := false
	target := operations.CredentialTarget{Name: file.Name, AuthIndex: authIndex}
	err = h.operationsService().SetCredentialStatusChecked(ctx, target, true, func(live management.AuthFile) error {
		if live.Disabled {
			return errAutoPauseStateMismatch
		}
		if h.now().UnixMilli() >= breach.ResetAtMS {
			return errAutoPauseStateMismatch
		}
		if observationMS > 0 && h.quotaAutoPause.isBeforeCreditResetCutoff(authIndex, observationMS) {
			return errAutoPauseStateMismatch
		}
		liveProvider, liveAcct := credentialAutoPauseIdentity(live)
		if liveProvider != provider || (accountID != "" && liveAcct != accountID) {
			return errAutoPauseStateMismatch
		}

		// Revalidate effective policy, snapshot freshness, and persist pause ownership under
		// both providerWrites and policyMu before issuing the CPA disable, so concurrent edits,
		// credit resets, or DB failures never leave CPA disabled without local ownership.
		h.quotaAutoPause.policyMu.Lock()
		defer h.quotaAutoPause.policyMu.Unlock()

		if err := h.flushPendingManualSyncFor(ctx, authIndex); err != nil {
			return err
		}
		if checkSnapshotCurrent && observationMS > 0 {
			snapshots, snapErr := h.repo.GetLatestQuotaSnapshots(ctx, []string{authIndex})
			if snapErr != nil {
				return snapErr
			}
			if latest, ok := snapshots[authIndex]; ok && latest.ObservedAtMS > observationMS {
				return errAutoPauseStateMismatch
			}
		}
		latestSettings := h.loadAutoPauseSettings(ctx)
		liveThreshold, stillBreached := liveBreachThresholdPercent(latestSettings.EffectiveFor(authIndex), breach)
		if !stillBreached {
			return errAutoPauseStateMismatch
		}
		cur, curErr := h.repo.GetQuotaAutoPause(ctx, authIndex)
		if curErr != nil {
			return curErr
		}
		if cur != nil {
			if cur.IsActivePause() {
				return errAutoPauseStateMismatch
			}
			if cur.SuppressedUntilMS != nil && breach.ResetAtMS <= *cur.SuppressedUntilMS+quota.AUTO_REFRESH_RESET_GRACE.Milliseconds() {
				return errAutoPauseStateMismatch
			}
		}
		prevRecord = cur
		record := repository.QuotaAutoPauseRecord{
			AuthIndex:        authIndex,
			FileName:         file.Name,
			Provider:         provider,
			AccountID:        accountID,
			ReasonWindow:     breach.WindowID,
			UsedPercent:      breach.UsedPercent,
			ThresholdPercent: liveThreshold,
			PausedAtMS:       &nowMS,
			ResetAtMS:        breach.ResetAtMS,
			RecoverAtMS:      breach.RecoverAtMS,
			UpdatedAtMS:      nowMS,
		}
		if saveErr := h.repo.SaveQuotaAutoPause(ctx, record); saveErr != nil {
			return saveErr
		}
		persistedInVerify = true
		auditDetails["threshold_percent"] = liveThreshold
		return nil
	})
	if err != nil {
		if persistedInVerify && (isDefinitiveCPADisableRejection(err) || h.shouldRollbackAfterAmbiguousCPADisable(authIndex)) {
			restoreCtx, cancel := context.WithTimeout(context.Background(), autoPauseAuditTimeout)
			if prevRecord != nil {
				_ = h.repo.SaveQuotaAutoPause(restoreCtx, *prevRecord)
			} else {
				_ = h.repo.DeleteQuotaAutoPauseIfPausedAt(restoreCtx, authIndex, nowMS)
			}
			cancel()
		}
		if !errors.Is(err, errAutoPauseStateMismatch) {
			h.recordAuditWithoutRequest("quota.auto_pause", "auth_file", file.Name, "failure", map[string]any{
				"auth_index": authIndex,
				"error":      publicCPAErrorMessage(err),
			})
		}
		return false, err
	}

	h.recordAuditWithoutRequest("quota.auto_pause", "auth_file", file.Name, "success", auditDetails)
	h.invalidateCoordinator("management-auth-files", "management-quota")
	if h.logger != nil {
		h.logger.Info("credential auto-paused at quota threshold",
			"auth_index", authIndex, "name", file.Name, "window", breach.WindowID,
			"used_percent", breach.UsedPercent, "threshold_percent", auditDetails["threshold_percent"],
			"recover_at_ms", breach.RecoverAtMS)
	}
	return true, nil
}

// reconcileAutoPausesInRound auto-resumes paused credentials whose reset grace has passed
// and prunes stale suppression markers from earlier cycles.
func (h *Handler) reconcileAutoPausesInRound(
	ctx context.Context,
	filesByIndex map[string]management.AuthFile,
	claims map[string]int,
	nowMS int64,
) int {
	if h == nil || h.repo == nil || h.cfg.IsDemoMode {
		return 0
	}
	h.flushAllPendingManualSync(ctx)
	_ = h.repo.PruneExpiredQuotaAutoPauseSuppressions(ctx, nowMS-quota.AUTO_REFRESH_RESET_GRACE.Milliseconds())

	due, err := h.repo.ListDueQuotaAutoPauses(ctx, nowMS)
	if err != nil {
		if h.logger != nil {
			h.logger.Warn("due quota auto-pause lookup failed", "error", err.Error())
		}
		return 0
	}
	resumed := 0
	for _, rec := range due {
		if ctx.Err() != nil {
			break
		}
		if rec.PausedAtMS == nil {
			continue
		}
		if h.quotaAutoPause.hasPendingManualSync(rec.AuthIndex) {
			continue
		}
		pausedAtMS := *rec.PausedAtMS
		file, exists := filesByIndex[rec.AuthIndex]
		if !exists || claims[rec.AuthIndex] != 1 || !matchesAutoPauseIdentity(file, rec) {
			_ = h.repo.DeleteQuotaAutoPauseIfPausedAt(ctx, rec.AuthIndex, pausedAtMS)
			continue
		}
		if !file.Disabled {
			_ = h.repo.DeleteQuotaAutoPauseIfPausedAt(ctx, rec.AuthIndex, pausedAtMS)
			continue
		}

		auditDetails := map[string]any{
			"auth_index":    rec.AuthIndex,
			"provider":      rec.Provider,
			"reason":        "reset_window_passed",
			"window":        rec.ReasonWindow,
			"reset_at_ms":   rec.ResetAtMS,
			"recover_at_ms": rec.RecoverAtMS,
		}
		if err := h.recordBackgroundAuditStrict(ctx, "quota.auto_resume", "auth_file", file.Name, "attempt", auditDetails); err != nil {
			if h.logger != nil {
				h.logger.Warn("auto-resume audit failed; skipping CPA re-enable", "auth_index", rec.AuthIndex, "error", err.Error())
			}
			continue
		}

		target := operations.CredentialTarget{Name: file.Name, AuthIndex: rec.AuthIndex}
		mismatchSawUnresolvedSync := false
		err := h.operationsService().SetCredentialStatusChecked(ctx, target, false, func(live management.AuthFile) error {
			if h.quotaAutoPause.hasPendingManualSync(rec.AuthIndex) {
				mismatchSawUnresolvedSync = true
				return errAutoPauseStateMismatch
			}
			if !live.Disabled || !matchesAutoPauseIdentity(live, rec) {
				return errAutoPauseStateMismatch
			}
			cur, curErr := h.repo.GetQuotaAutoPause(ctx, rec.AuthIndex)
			if curErr != nil {
				return curErr
			}
			if cur == nil || !cur.IsActivePause() || cur.PausedAtMS == nil || *cur.PausedAtMS != pausedAtMS {
				return errAutoPauseStateMismatch
			}
			return nil
		})
		if err != nil {
			if errors.Is(err, errAutoPauseStateMismatch) {
				if !mismatchSawUnresolvedSync {
					_ = h.repo.DeleteQuotaAutoPauseIfPausedAt(ctx, rec.AuthIndex, pausedAtMS)
				}
			} else {
				h.recordAuditWithoutRequest("quota.auto_resume", "auth_file", file.Name, "failure", map[string]any{
					"auth_index": rec.AuthIndex,
					"error":      publicCPAErrorMessage(err),
				})
			}
			continue
		}

		_ = h.repo.DeleteQuotaAutoPauseIfPausedAt(ctx, rec.AuthIndex, pausedAtMS)
		h.recordAuditWithoutRequest("quota.auto_resume", "auth_file", file.Name, "success", auditDetails)
		file.Disabled = false
		filesByIndex[rec.AuthIndex] = file
		resumed++
		if h.logger != nil {
			h.logger.Info("credential auto-resumed after quota reset", "auth_index", rec.AuthIndex, "name", file.Name)
		}
	}
	if resumed > 0 {
		h.invalidateCoordinator("management-auth-files", "management-quota")
	}
	return resumed
}

func (h *Handler) recordOperationsAutoPauseSync(authIndex string, isDisabled bool, syncErr error) {
	authIndex = strings.TrimSpace(authIndex)
	if authIndex == "" {
		return
	}
	if syncErr != nil {
		h.quotaAutoPause.setPendingManualSync(authIndex, isDisabled)
		if h.logger != nil {
			h.logger.Warn("manual status change failed to sync quota auto-pause", "auth_index", authIndex, "disabled", isDisabled, "error", syncErr.Error())
		}
		return
	}
	h.quotaAutoPause.clearPendingManualSync(authIndex, isDisabled)
}

func (h *Handler) syncQuotaAutoPauseOnManualStatusChange(ctx context.Context, authIndex string, disabled bool) {
	if h == nil || h.repo == nil || h.cfg.IsDemoMode {
		return
	}
	authIndex = strings.TrimSpace(authIndex)
	if authIndex == "" {
		return
	}
	if !disabled {
		if err := h.repo.SuppressActiveQuotaAutoPause(ctx, authIndex, h.now().UnixMilli()); err != nil {
			h.quotaAutoPause.setPendingManualSync(authIndex, false)
			if h.logger != nil {
				h.logger.Warn("manual resume failed to suppress active quota auto-pause", "auth_index", authIndex, "error", err.Error())
			}
			return
		}
		h.quotaAutoPause.clearPendingManualSync(authIndex, false)
		return
	}
	if err := h.repo.ClearActiveQuotaAutoPause(ctx, authIndex); err != nil {
		h.quotaAutoPause.setPendingManualSync(authIndex, true)
		if h.logger != nil {
			h.logger.Warn("manual disable failed to clear active quota auto-pause", "auth_index", authIndex, "error", err.Error())
		}
		return
	}
	h.quotaAutoPause.clearPendingManualSync(authIndex, true)
}

// releaseQuotaAutoPauseOnCreditRedemption lifts an active OMC auto-pause after a
// rate-limit reset credit is redeemed. Callers must already hold providerWrites.
func (h *Handler) releaseQuotaAutoPauseOnCreditRedemption(
	ctx context.Context,
	client *management.Client,
	file management.AuthFile,
	refreshed *quota.NormalizedQuota,
) {
	if h == nil || h.repo == nil || h.cfg.IsDemoMode || client == nil {
		return
	}
	authIndex := strings.TrimSpace(file.AuthIndex)
	if authIndex == "" {
		return
	}
	h.quotaAutoPause.recordCreditResetCutoff(authIndex, h.now().UnixMilli())
	if err := h.flushPendingManualSyncFor(ctx, authIndex); err != nil || h.quotaAutoPause.hasPendingManualSync(authIndex) {
		return
	}
	rec, err := h.repo.GetQuotaAutoPause(ctx, authIndex)
	if err != nil || rec == nil {
		return
	}
	if !rec.IsActivePause() {
		if refreshed != nil {
			settings := h.loadAutoPauseSettings(ctx)
			if quota.EvaluateAutoPause(settings.EffectiveFor(authIndex), refreshed.Windows, h.now().UnixMilli()) == nil {
				_ = h.repo.DeleteQuotaAutoPause(ctx, authIndex)
			}
		}
		return
	}
	if !matchesAutoPauseIdentity(file, *rec) {
		_ = h.repo.DeleteQuotaAutoPause(ctx, authIndex)
		return
	}
	if file.Disabled {
		auditDetails := map[string]any{
			"auth_index": authIndex,
			"provider":   rec.Provider,
			"reason":     "credit_redeemed",
			"window":     rec.ReasonWindow,
		}
		if err := h.recordBackgroundAuditStrict(ctx, "quota.auto_resume", "auth_file", file.Name, "attempt", auditDetails); err != nil {
			return
		}
		if _, err := client.PatchAuthFileStatus(ctx, file.Name, authIndex, false); err != nil {
			h.recordAuditWithoutRequest("quota.auto_resume", "auth_file", file.Name, "failure", map[string]any{
				"auth_index": authIndex,
				"reason":     "credit_redeemed",
				"error":      publicCPAErrorMessage(err),
			})
			return
		}
		h.recordAuditWithoutRequest("quota.auto_resume", "auth_file", file.Name, "success", auditDetails)
		if refreshed != nil {
			refreshed.Disabled = false
		}
	}
	_ = h.repo.DeleteQuotaAutoPause(ctx, authIndex)
}

func projectQuotaAutoPauseDTO(file management.AuthFile, rec repository.QuotaAutoPauseRecord, ok bool) *QuotaAutoPauseDTO {
	if !ok || !file.Disabled || !rec.IsActivePause() || !matchesAutoPauseIdentity(file, rec) {
		return nil
	}
	return &QuotaAutoPauseDTO{
		IsActive:         true,
		ReasonWindow:     rec.ReasonWindow,
		UsedPercent:      rec.UsedPercent,
		ThresholdPercent: rec.ThresholdPercent,
		PausedAtMS:       *rec.PausedAtMS,
		ResetAtMS:        rec.ResetAtMS,
		RecoverAtMS:      rec.RecoverAtMS,
	}
}
