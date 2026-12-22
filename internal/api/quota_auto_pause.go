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

const (
	autoPauseAuditTimeout       = 5 * time.Second
	autoPause429FallbackSpacing = 2 * time.Minute
)

type quotaAutoPauseSignal struct {
	signal      *usage.QuotaSignalSnapshot
	timestampMS int64
	is429       bool
}

type quotaAutoPauseState struct {
	policyMu                sync.Mutex
	mu                      sync.Mutex
	pendingExtensions       map[string]repository.QuotaAutoPauseRecord
	dirtyAtMS               map[string]int64
	pending                 map[string]quotaAutoPauseSignal
	retrySignals            map[string]quotaAutoPauseSignal
	lastAcceptedSignalMS    map[string]int64
	fallbackReadAfterMS     map[string]int64
	creditResetCutoffMS     map[string]int64
	pendingManualSync       map[string]bool
	headerIdentities        map[string]string
	headerIneligibleUntilMS map[string]int64
	headerSyncLastAt        time.Time
	headerSyncTimer         *time.Timer
	headerSyncTimerGen      uint64
	headerSyncPending       bool
	draining                bool
	closed                  bool
	ctx                     context.Context
	cancel                  context.CancelFunc
	wg                      sync.WaitGroup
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
	h.quotaAutoPause.headerSyncPending = false
	h.quotaAutoPause.headerSyncTimerGen++
	if h.quotaAutoPause.headerSyncTimer != nil {
		h.quotaAutoPause.headerSyncTimer.Stop()
		h.quotaAutoPause.headerSyncTimer = nil
	}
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

func (s *quotaAutoPauseState) recordAcceptedEvidence(authIndex string, observedAtMS int64) {
	if authIndex == "" || observedAtMS <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lastAcceptedSignalMS == nil {
		s.lastAcceptedSignalMS = make(map[string]int64)
	}
	if observedAtMS > s.lastAcceptedSignalMS[authIndex] {
		s.lastAcceptedSignalMS[authIndex] = observedAtMS
	}
	if pending, ok := s.pending[authIndex]; ok && pending.timestampMS > 0 && pending.timestampMS < observedAtMS {
		delete(s.pending, authIndex)
	}
	if retry, ok := s.retrySignals[authIndex]; ok && retry.timestampMS < observedAtMS {
		delete(s.retrySignals, authIndex)
	}
}

func (s *quotaAutoPauseState) hasNewerAcceptedEvidence(authIndex string, timestampMS int64) bool {
	if authIndex == "" || timestampMS <= 0 {
		return false
	}
	s.mu.Lock()
	acceptedMS := s.lastAcceptedSignalMS[authIndex]
	s.mu.Unlock()
	return acceptedMS > timestampMS
}

func (s *quotaAutoPauseState) tryClaimFallbackRead(authIndex string, nowMS int64) bool {
	if authIndex == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fallbackReadAfterMS[authIndex] > nowMS {
		return false
	}
	if s.fallbackReadAfterMS == nil {
		s.fallbackReadAfterMS = make(map[string]int64)
	}
	s.fallbackReadAfterMS[authIndex] = nowMS + autoPause429FallbackSpacing.Milliseconds()
	return true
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
	delete(s.fallbackReadAfterMS, authIndex)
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
			if acceptedMS := s.lastAcceptedSignalMS[authIndex]; item.timestampMS > 0 && acceptedMS > item.timestampMS {
				continue
			}
			if s.retrySignals == nil {
				s.retrySignals = make(map[string]quotaAutoPauseSignal)
			}
			if existing, ok := s.retrySignals[authIndex]; ok {
				s.retrySignals[authIndex] = mergePendingQuotaSignal(existing, item)
			} else {
				s.retrySignals[authIndex] = item
			}
		}
	}
}

func (s *quotaAutoPauseState) retainHeaderSignalsForRetry(batch map[string]quotaAutoPauseSignal, nowMS int64) {
	if len(batch) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	for authIndex, item := range batch {
		if authIndex == "" || item.signal == nil || !signalHasFutureWindow(item.signal, nowMS) {
			continue
		}
		if cutoff := s.creditResetCutoffMS[authIndex]; cutoff > 0 && item.timestampMS <= cutoff {
			continue
		}
		if acceptedMS := s.lastAcceptedSignalMS[authIndex]; item.timestampMS > 0 && acceptedMS > item.timestampMS {
			continue
		}
		if s.retrySignals == nil {
			s.retrySignals = make(map[string]quotaAutoPauseSignal)
		}
		if existing, ok := s.retrySignals[authIndex]; ok {
			s.retrySignals[authIndex] = mergePendingQuotaSignal(existing, item)
		} else {
			s.retrySignals[authIndex] = item
		}
	}
}

func (s *quotaAutoPauseState) hasRetrySignals(nowMS int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for authIndex, item := range s.retrySignals {
		if cutoff := s.creditResetCutoffMS[authIndex]; cutoff > 0 && item.timestampMS <= cutoff {
			continue
		}
		if acceptedMS := s.lastAcceptedSignalMS[authIndex]; item.timestampMS > 0 && acceptedMS > item.timestampMS {
			continue
		}
		if item.signal != nil && !signalHasFutureWindow(item.signal, nowMS) {
			continue
		}
		return true
	}
	return false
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
		if acceptedMS := s.lastAcceptedSignalMS[authIndex]; acceptedMS > item.timestampMS {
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

func (s *quotaAutoPauseState) setPendingExtension(authIndex string, rec *repository.QuotaAutoPauseRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if rec == nil {
		delete(s.pendingExtensions, authIndex)
		return
	}
	if s.pendingExtensions == nil {
		s.pendingExtensions = make(map[string]repository.QuotaAutoPauseRecord)
	}
	s.pendingExtensions[authIndex] = *rec
}

func (s *quotaAutoPauseState) pendingExtension(authIndex string) (repository.QuotaAutoPauseRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.pendingExtensions[authIndex]
	return rec, ok
}

// forgetExcept leaves pendingExtensions alone: dropping a retry signal would let a
// later round resume against a deadline this process already knows is obsolete.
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
	for authIndex := range s.lastAcceptedSignalMS {
		if _, ok := current[authIndex]; !ok {
			delete(s.lastAcceptedSignalMS, authIndex)
		}
	}
	for authIndex := range s.fallbackReadAfterMS {
		if _, ok := current[authIndex]; !ok {
			delete(s.fallbackReadAfterMS, authIndex)
		}
	}
	for authIndex := range s.headerIdentities {
		if _, ok := current[authIndex]; !ok {
			delete(s.headerIdentities, authIndex)
		}
	}
	for authIndex := range s.headerIneligibleUntilMS {
		if _, ok := current[authIndex]; !ok {
			delete(s.headerIneligibleUntilMS, authIndex)
		}
	}
}

// HandleIngestedUsageEvents accepts committed usage events from the ingest processor
// without blocking decoding. Header-bearing events update real-time Codex/Claude quota
// readings and trigger immediate auto-pause checks; headerless traffic records dirty
// timestamps for the 1m Dirty-on-Traffic loop.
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
			if ev.TimestampMS > 0 && h.quotaAutoPause.lastAcceptedSignalMS[authIndex] > ev.TimestampMS {
				continue
			}
			if h.quotaAutoPause.pending == nil {
				h.quotaAutoPause.pending = make(map[string]quotaAutoPauseSignal)
			}
			incoming := quotaAutoPauseSignal{
				signal:      ev.QuotaSignal,
				timestampMS: ev.TimestampMS,
			}
			if existing, ok := h.quotaAutoPause.pending[authIndex]; ok {
				h.quotaAutoPause.pending[authIndex] = mergePendingQuotaSignal(existing, incoming)
			} else {
				h.quotaAutoPause.pending[authIndex] = incoming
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
	nowMS := h.now().UnixMilli()

	hasAutoPauseCandidate := false
	signalIndexes := make([]string, 0, len(batch))
	for authIndex, item := range batch {
		if settings.EffectiveFor(authIndex).IsActive() {
			hasAutoPauseCandidate = true
		}
		if item.signal != nil && !h.quotaAutoPause.isBeforeCreditResetCutoff(authIndex, item.timestampMS) {
			signalIndexes = append(signalIndexes, authIndex)
		}
	}
	if len(signalIndexes) == 0 && !hasAutoPauseCandidate {
		return
	}

	var snapshots map[string]repository.QuotaSnapshotRecord
	var attempts map[string]repository.QuotaRefreshAttemptRecord
	needsHeaderPersist := false
	if len(signalIndexes) > 0 {
		var snapErr error
		snapshots, snapErr = h.repo.GetLatestQuotaSnapshots(ctx, signalIndexes)
		if snapErr == nil {
			attempts = h.lastQuotaAttempts(ctx, signalIndexes)
			for _, authIndex := range signalIndexes {
				if h.headerSignalMayUpdateSnapshot(authIndex, batch[authIndex], snapshots, attempts, nowMS) {
					needsHeaderPersist = true
					break
				}
			}
		} else {
			needsHeaderPersist = true
		}
	}
	if !needsHeaderPersist && !hasAutoPauseCandidate {
		return
	}

	client, err := h.capabilityClient(ctx)
	if err != nil {
		if hasAutoPauseCandidate {
			h.quotaAutoPause.retainBatchForRetry(batch, nowMS)
		} else if needsHeaderPersist {
			h.quotaAutoPause.retainHeaderSignalsForRetry(batch, nowMS)
		}
		return
	}
	rawFiles, err := h.readCachedAuthFiles(ctx, client)
	if err != nil {
		if hasAutoPauseCandidate {
			h.quotaAutoPause.retainBatchForRetry(batch, nowMS)
		} else if needsHeaderPersist {
			h.quotaAutoPause.retainHeaderSignalsForRetry(batch, nowMS)
		}
		return
	}
	filesByIndex, claims := indexAuthFilesByAuthIndex(rawFiles)
	if h.readCacheTTL(1500*time.Millisecond) > 0 {
		needsLiveConfirm := false
		for authIndex := range batch {
			if claims[authIndex] != 1 || filesByIndex[authIndex].Disabled {
				needsLiveConfirm = true
				break
			}
		}
		if needsLiveConfirm {
			// A credential added or re-enabled directly on CPA can emit live
			// response headers while the 1.5s read cache still holds the prior
			// listing. Confirm cached negative/disabled matches against live CPA
			// before discarding signals or marking the index header-ineligible.
			liveResp, liveErr := client.AuthFiles(management.WithFreshAuthFiles(ctx))
			if liveErr != nil {
				if hasAutoPauseCandidate {
					h.quotaAutoPause.retainBatchForRetry(batch, nowMS)
				} else if needsHeaderPersist {
					h.quotaAutoPause.retainHeaderSignalsForRetry(batch, nowMS)
				}
				return
			}
			filesByIndex, claims = indexAuthFilesByAuthIndex(liveResp.Files)
		}
	}
	h.processAutoPauseSignalsWithState(ctx, batch, settings, client, filesByIndex, claims, snapshots, attempts, false)
}

func (h *Handler) hasNewerAcceptedSnapshot(ctx context.Context, file management.AuthFile, observationMS int64, snapshots map[string]repository.QuotaSnapshotRecord) bool {
	authIndex := strings.TrimSpace(file.AuthIndex)
	if authIndex == "" || observationMS <= 0 {
		return false
	}
	if h.quotaAutoPause.hasNewerAcceptedEvidence(authIndex, observationMS) {
		return true
	}
	if snapshots != nil {
		if latest, ok := snapshots[authIndex]; ok && snapshotMatchesFile(file, latest) && latest.ObservedAtMS > observationMS {
			return true
		}
		return false
	}
	if h.repo == nil {
		return false
	}
	fetched, err := h.repo.GetLatestQuotaSnapshots(ctx, []string{authIndex})
	if err != nil {
		return false
	}
	latest, ok := fetched[authIndex]
	return ok && snapshotMatchesFile(file, latest) && latest.ObservedAtMS > observationMS
}

func (h *Handler) processAutoPauseSignalsWithFiles(
	ctx context.Context,
	batch map[string]quotaAutoPauseSignal,
	settings quota.AutoPauseSettings,
	client *management.Client,
	filesByIndex map[string]management.AuthFile,
	claims map[string]int,
	snapshots map[string]repository.QuotaSnapshotRecord,
	isRetry bool,
) int {
	return h.processAutoPauseSignalsWithState(ctx, batch, settings, client, filesByIndex, claims, snapshots, nil, isRetry)
}

func (h *Handler) processAutoPauseSignalsWithState(
	ctx context.Context,
	batch map[string]quotaAutoPauseSignal,
	settings quota.AutoPauseSettings,
	client *management.Client,
	filesByIndex map[string]management.AuthFile,
	claims map[string]int,
	snapshots map[string]repository.QuotaSnapshotRecord,
	attempts map[string]repository.QuotaRefreshAttemptRecord,
	isRetry bool,
) int {
	nowMS := h.now().UnixMilli()
	var svc *quota.Service
	paused := 0
	headerUpdates := 0

	for authIndex, item := range batch {
		if ctx.Err() != nil {
			if settings.EffectiveFor(authIndex).IsActive() {
				h.quotaAutoPause.retainBatchForRetry(map[string]quotaAutoPauseSignal{authIndex: item}, nowMS)
			} else if item.signal != nil {
				h.quotaAutoPause.retainHeaderSignalsForRetry(map[string]quotaAutoPauseSignal{authIndex: item}, nowMS)
			}
			continue
		}
		if h.quotaAutoPause.isBeforeCreditResetCutoff(authIndex, item.timestampMS) {
			h.quotaAutoPause.clearDirtyUpTo(authIndex, item.timestampMS)
			continue
		}
		if claims[authIndex] != 1 {
			if item.signal != nil && !isRetry {
				h.quotaAutoPause.markHeaderIneligible(authIndex, nowMS)
			}
			continue
		}
		file, ok := filesByIndex[authIndex]
		if !ok || file.Disabled {
			if item.signal != nil && !isRetry {
				h.quotaAutoPause.markHeaderIneligible(authIndex, nowMS)
			}
			continue
		}
		if item.signal != nil {
			switch h.applyHeaderQuotaSignal(ctx, file, item, snapshots, attempts, nowMS, isRetry) {
			case headerApplyPersisted:
				headerUpdates++
			case headerApplyRetry:
				// Defer auto-pause until the breaching reading commits (or retries
				// cleanly) so CPA never disables a credential while the console still
				// shows pre-breach usage.
				if settings.EffectiveFor(authIndex).IsActive() {
					h.quotaAutoPause.retainBatchForRetry(map[string]quotaAutoPauseSignal{authIndex: item}, nowMS)
				} else {
					h.quotaAutoPause.retainHeaderSignalsForRetry(map[string]quotaAutoPauseSignal{authIndex: item}, nowMS)
				}
				continue
			case headerApplyStaleOwner:
				h.quotaAutoPause.clearDirtyUpTo(authIndex, item.timestampMS)
				continue
			}
		}
		thresholds := settings.EffectiveFor(authIndex)
		if !thresholds.IsActive() {
			h.quotaAutoPause.clearDirtyUpTo(authIndex, item.timestampMS)
			continue
		}

		if item.signal != nil {
			if !quota.CapabilitiesForFile(file).AutoPauseSupported {
				// The header evidence is real, but this provider's schedule is not
				// whole-credential: pausing it would stop every model it still serves.
				h.quotaAutoPause.clearDirtyUpTo(authIndex, item.timestampMS)
				continue
			}
			if isRetry && h.hasNewerAcceptedSnapshot(ctx, file, item.timestampMS, snapshots) {
				h.quotaAutoPause.clearDirtyUpTo(authIndex, item.timestampMS)
				continue
			}
			windows := windowsFromQuotaSignal(item.signal)
			breach := quota.EvaluateAutoPause(thresholds, windows, nowMS)
			if breach == nil {
				h.quotaAutoPause.recordAcceptedEvidence(authIndex, item.timestampMS)
				h.quotaAutoPause.clearDirtyUpTo(authIndex, item.timestampMS)
				continue
			}
			applied, err := h.applyQuotaAutoPause(ctx, file, breach, "usage_headers", item.timestampMS, isRetry)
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
			if !quota.IsAutoRefreshFile(file) || !quota.CapabilitiesForFile(file).RefreshSupported {
				continue
			}
			if gate := h.quotaReadGates.forFile(file); gate != nil && gate.scheduledReadAt(authIndex) > nowMS {
				continue
			}
			if !h.quotaAutoPause.tryClaimFallbackRead(authIndex, nowMS) {
				continue
			}
			if svc == nil {
				svc = h.newQuotaService(client)
			}
			prior := h.loadPriorNormalizedQuota(ctx, file)
			refreshed, rErr := h.refreshAutomaticQuotaReading(ctx, svc, file, prior)
			if rErr != nil || refreshed == nil || refreshed.IsDeferred {
				continue
			}
			if isUsable, _ := quota.ReadOutcome(refreshed, nil); !isUsable {
				continue
			}
			if persistErr := h.persistNormalizedQuotaSnapshotForFile(ctx, file, refreshed); persistErr != nil {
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
	if headerUpdates > 0 {
		h.publishQuotaHeaderStateSync()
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

func shouldRollbackAfterAmbiguousCPADisable(ctx context.Context, client *management.Client, record repository.QuotaAutoPauseRecord) bool {
	probeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), autoPauseAuditTimeout)
	defer cancel()
	filesResp, err := client.AuthFiles(management.WithFreshAuthFiles(probeCtx))
	if err != nil {
		return false
	}
	files, claims := indexAuthFilesByAuthIndex(filesResp.Files)
	live := files[record.AuthIndex]
	return claims[record.AuthIndex] == 1 && !live.Disabled && matchesAutoPauseIdentity(live, record)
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
	if provider == "copilot" {
		// Copilot credentials typically omit email/account and project GitHub's
		// username into Label. Include normalized Label when non-empty so labeled
		// accounts distinguish replacements while label-less Copilot credentials
		// keep their 4-field fingerprint stable.
		//
		// Deliberate fail-closed boundary: accepting legacy 4-field label-less
		// fingerprints for a currently labeled Copilot file would allow a different
		// GitHub account reusing the same auth_index/name to inherit prior snapshots.
		// Copilot never qualifies for auto-pause (AutoPauseSupported == false), so
		// no persisted auto-pause migration is affected; one refresh after upgrade
		// records the label-bound fingerprint.
		if label := strings.ToLower(strings.TrimSpace(file.Label)); label != "" {
			sum := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%s\x00%s\x00%s", chatgptAcct, id, email, acct, label)))
			return provider, "sha256:" + hex.EncodeToString(sum[:16])
		}
	}
	if chatgptAcct == "" && id == "" && email == "" && acct == "" {
		return provider, ""
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%s\x00%s", chatgptAcct, id, email, acct)))
	return provider, "sha256:" + hex.EncodeToString(sum[:16])
}

func matchesAutoPauseIdentity(file management.AuthFile, rec repository.QuotaAutoPauseRecord) bool {
	provider, accountID := credentialAutoPauseIdentity(file)
	if strings.TrimSpace(file.Name) != rec.FileName || strings.TrimSpace(file.AuthIndex) != rec.AuthIndex {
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
	if !quota.CapabilitiesForFile(file).AutoPauseSupported {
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
	threshold, active := thresholds.ThresholdForWindow(breach.WindowID)
	if !active || breach.UsedPercent < float64(threshold) {
		return 0, false
	}
	return threshold, true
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
	provider, accountID := credentialAutoPauseIdentity(file)

	existing, err := h.repo.GetQuotaAutoPause(ctx, authIndex)
	if err != nil {
		return false, err
	}
	if existing != nil {
		if existing.ManualDisablePendingAtMS != nil {
			return false, nil
		}
		if existing.IsActivePause() && !existing.PendingVerify {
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

	service := h.operationsService()
	if err := service.Acquire(ctx); err != nil {
		return false, err
	}
	defer service.Release()
	client, err := h.capabilityClient(ctx)
	if err != nil {
		return false, err
	}
	// Keep ownership, verification and policy edits ordered through the CPA write.
	h.quotaAutoPause.policyMu.Lock()
	defer h.quotaAutoPause.policyMu.Unlock()
	var prevRecord *repository.QuotaAutoPauseRecord
	var savedRecord *repository.QuotaAutoPauseRecord
	target := operations.CredentialTarget{Name: file.Name, AuthIndex: authIndex}
	err = operations.SetCredentialStatusCheckedUnderGate(ctx, client, target, true, func(live management.AuthFile) error {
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

		if err := h.flushPendingManualSyncFor(ctx, authIndex); err != nil {
			return err
		}
		if h.quotaAutoPause.hasNewerAcceptedEvidence(authIndex, observationMS) {
			return errAutoPauseStateMismatch
		}
		if checkSnapshotCurrent && observationMS > 0 {
			snapshots, snapErr := h.repo.GetLatestQuotaSnapshots(ctx, []string{authIndex})
			if snapErr != nil {
				return snapErr
			}
			if latest, ok := snapshots[authIndex]; ok && snapshotMatchesFile(live, latest) && latest.ObservedAtMS > observationMS {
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
			if cur.ManualDisablePendingAtMS != nil {
				return errAutoPauseStateMismatch
			}
			if cur.IsActivePause() && !cur.PendingVerify {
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
			PendingVerify:    true,
			UpdatedAtMS:      nowMS,
		}
		if saveErr := h.repo.SaveQuotaAutoPause(ctx, record); saveErr != nil {
			return saveErr
		}
		savedRecord = &record
		auditDetails["threshold_percent"] = liveThreshold
		return nil
	}, func() error {
		// Admission is ordered with header acceptance at the watermark mutex,
		// after the CPA backup and without holding that mutex on network I/O.
		if h.now().UnixMilli() >= breach.ResetAtMS || h.quotaAutoPause.hasNewerAcceptedEvidence(authIndex, observationMS) {
			return errAutoPauseStateMismatch
		}
		return nil
	})
	if err != nil {
		if savedRecord != nil && (errors.Is(err, errAutoPauseStateMismatch) || operations.IsCredentialStatusRejected(err) || shouldRollbackAfterAmbiguousCPADisable(ctx, client, *savedRecord)) {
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

	if confirmErr := h.repo.ConfirmQuotaAutoPause(ctx, authIndex, nowMS, h.now().UnixMilli()); confirmErr != nil && h.logger != nil {
		h.logger.Warn("confirm quota auto-pause ownership failed; will confirm on next listing", "auth_index", authIndex, "error", confirmErr.Error())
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

// Reconcile write outcomes only against a listing taken inside the write gate:
// the round's earlier list may predate an in-flight disable.
func (h *Handler) reconcilePendingAutoPauses(ctx context.Context, current map[string]management.AuthFile, nowMS int64) {
	manual, err := h.repo.ListManualDisablePendingQuotaAutoPauses(ctx)
	if err != nil {
		return
	}
	pending, err := h.repo.ListPendingVerifyQuotaAutoPauses(ctx)
	if err != nil || len(manual)+len(pending) == 0 {
		return
	}
	if err := h.providerWrites.acquire(ctx); err != nil {
		return
	}
	defer h.providerWrites.release()
	client, err := h.capabilityClient(ctx)
	if err != nil {
		return
	}
	listing, err := client.AuthFiles(management.WithFreshAuthFiles(ctx))
	if err != nil {
		return
	}
	filesByIndex, claims := indexAuthFilesByAuthIndex(listing.Files)
	for _, rec := range manual {
		if claims[rec.AuthIndex] > 1 {
			continue
		}
		if err := h.repo.DeleteQuotaAutoPauseForManualDisable(ctx, rec.AuthIndex, *rec.ManualDisablePendingAtMS); err == nil {
			h.quotaAutoPause.clearPendingManualSync(rec.AuthIndex, true)
		}
	}
	changed := false
	for _, rec := range pending {
		if ctx.Err() != nil {
			break
		}
		if rec.PausedAtMS == nil {
			continue
		}
		pausedAtMS := *rec.PausedAtMS
		file, exists := filesByIndex[rec.AuthIndex]
		if exists && claims[rec.AuthIndex] != 1 {
			continue
		}
		if !exists {
			_ = h.repo.DeleteQuotaAutoPauseIfPausedAt(ctx, rec.AuthIndex, pausedAtMS)
			continue
		}
		if !matchesAutoPauseIdentity(file, rec) {
			if file.Disabled {
				h.recordAutoPauseIdentityMismatch(file.Name, rec.AuthIndex)
			}
			_ = h.repo.DeleteQuotaAutoPauseIfPausedAt(ctx, rec.AuthIndex, pausedAtMS)
			continue
		}
		if file.Disabled {
			if confirmErr := h.repo.ConfirmQuotaAutoPause(ctx, rec.AuthIndex, pausedAtMS, nowMS); confirmErr == nil {
				if _, exists := current[rec.AuthIndex]; exists {
					current[rec.AuthIndex] = file
				}
				h.recordAuditWithoutRequest("quota.auto_pause", "auth_file", file.Name, "success", map[string]any{
					"auth_index":        rec.AuthIndex,
					"provider":          rec.Provider,
					"source":            "verify_reconcile",
					"window":            rec.ReasonWindow,
					"used_percent":      rec.UsedPercent,
					"threshold_percent": rec.ThresholdPercent,
					"reset_at_ms":       rec.ResetAtMS,
					"recover_at_ms":     rec.RecoverAtMS,
				})
				changed = true
			}
			continue
		}
		_ = h.repo.DeleteQuotaAutoPauseIfPausedAt(ctx, rec.AuthIndex, pausedAtMS)
		changed = true
	}
	if changed {
		h.invalidateCoordinator("management-auth-files", "management-quota")
	}
}

func (h *Handler) recordAutoPauseIdentityMismatch(fileName, authIndex string) {
	h.recordAuditWithoutRequest("quota.auto_resume", "auth_file", fileName, "failure", map[string]any{
		"auth_index": authIndex,
		"reason":     "identity_mismatch",
	})
	if h.logger != nil {
		h.logger.Warn("auto-paused credential identity changed; skipping auto-resume", "auth_index", authIndex, "name", fileName)
	}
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
	h.reconcilePendingAutoPauses(ctx, filesByIndex, nowMS)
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
		if rec.PausedAtMS == nil || rec.ManualDisablePendingAtMS != nil {
			continue
		}
		if h.quotaAutoPause.hasPendingManualSync(rec.AuthIndex) {
			continue
		}
		pausedAtMS := *rec.PausedAtMS
		file, exists := filesByIndex[rec.AuthIndex]
		if !exists {
			_ = h.repo.DeleteQuotaAutoPauseIfPausedAt(ctx, rec.AuthIndex, pausedAtMS)
			continue
		}
		if claims[rec.AuthIndex] != 1 {
			// Retain pause ownership while runtime index is ambiguous so auto-resume
			// retries once the listing becomes unique.
			continue
		}
		if !matchesAutoPauseIdentity(file, rec) {
			if file.Disabled {
				h.recordAutoPauseIdentityMismatch(file.Name, rec.AuthIndex)
			}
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
		shouldPreservePause := false
		err := h.operationsService().SetCredentialStatusChecked(ctx, target, false, func(live management.AuthFile) error {
			if h.quotaAutoPause.hasPendingManualSync(rec.AuthIndex) {
				shouldPreservePause = true
				return errAutoPauseStateMismatch
			}
			if !live.Disabled {
				return errAutoPauseStateMismatch
			}
			if !matchesAutoPauseIdentity(live, rec) {
				h.recordAutoPauseIdentityMismatch(live.Name, rec.AuthIndex)
				return errAutoPauseStateMismatch
			}
			cur, curErr := h.repo.GetQuotaAutoPause(ctx, rec.AuthIndex)
			if curErr != nil {
				return curErr
			}
			if cur == nil || !cur.IsActivePause() || cur.PendingVerify || cur.RecoverAtMS > h.now().UnixMilli() {
				shouldPreservePause = true
				return errAutoPauseStateMismatch
			}
			if *cur.PausedAtMS != pausedAtMS {
				return errAutoPauseStateMismatch
			}
			shouldWait, err := h.reconcileExtendedAutoPause(ctx, live, *cur)
			if err != nil {
				return err
			}
			if shouldWait {
				shouldPreservePause = true
				return errAutoPauseStateMismatch
			}
			return nil
		})
		if err != nil {
			if errors.Is(err, errAutoPauseStateMismatch) {
				if !shouldPreservePause {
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
		h.quotaAutoPause.clearHeaderIneligible(rec.AuthIndex)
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
	if !isDisabled {
		h.quotaAutoPause.clearHeaderIneligible(authIndex)
	}
	if syncErr != nil {
		h.quotaAutoPause.setPendingManualSync(authIndex, isDisabled)
		if h.logger != nil {
			h.logger.Warn("manual status change failed to sync quota auto-pause", "auth_index", authIndex, "disabled", isDisabled, "error", syncErr.Error())
		}
		return
	}
	h.quotaAutoPause.clearPendingManualSync(authIndex, isDisabled)
	h.quotaAutoPause.setPendingExtension(authIndex, nil)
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
		h.quotaAutoPause.clearHeaderIneligible(authIndex)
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

func (h *Handler) isActiveAutoPauseForRedemption(ctx context.Context, file management.AuthFile) bool {
	if h == nil || h.repo == nil || h.cfg.IsDemoMode {
		return false
	}
	authIndex := strings.TrimSpace(file.AuthIndex)
	if authIndex == "" || h.quotaAutoPause.hasPendingManualSync(authIndex) {
		return false
	}
	rec, err := h.repo.GetQuotaAutoPause(ctx, authIndex)
	if err != nil || rec == nil || !rec.IsActivePause() {
		return false
	}
	return matchesAutoPauseIdentity(file, *rec)
}

// releaseQuotaAutoPauseOnCreditRedemption checks fresh evidence under the policy
// lock. The redemption operation already holds the provider write gate.
func (h *Handler) releaseQuotaAutoPauseOnCreditRedemption(
	ctx context.Context,
	client *management.Client,
	file management.AuthFile,
	refreshed *quota.NormalizedQuota,
	cutoffMS int64,
) bool {
	if h.repo == nil || h.cfg.IsDemoMode || refreshed == nil || refreshed.IsDeferred ||
		refreshed.Disabled || refreshed.ObservedAtMS < cutoffMS || len(refreshed.Windows) == 0 {
		return false
	}
	if isUsable, _ := quota.ReadOutcome(refreshed, nil); !isUsable {
		return false
	}
	authIndex := strings.TrimSpace(file.AuthIndex)
	h.quotaAutoPause.policyMu.Lock()
	defer h.quotaAutoPause.policyMu.Unlock()

	if err := h.flushPendingManualSyncFor(ctx, authIndex); err != nil {
		return false
	}
	rec, err := h.repo.GetQuotaAutoPause(ctx, authIndex)
	if err != nil || rec == nil || rec.ManualDisablePendingAtMS != nil {
		return false
	}
	nowMS := h.now().UnixMilli()
	thresholds := h.loadAutoPauseSettings(ctx).EffectiveFor(authIndex)
	breach := quota.EvaluateAutoPause(thresholds, refreshed.Windows, nowMS)
	if !rec.IsActivePause() {
		if breach == nil {
			_ = h.repo.DeleteQuotaAutoPause(ctx, authIndex)
		}
		return false
	}
	if !matchesAutoPauseIdentity(file, *rec) {
		h.recordAutoPauseIdentityMismatch(file.Name, authIndex)
		_ = h.repo.DeleteQuotaAutoPauseIfPausedAt(ctx, authIndex, *rec.PausedAtMS)
		return false
	}
	if h.quotaAutoPause.hasNewerAcceptedEvidence(authIndex, refreshed.ObservedAtMS) {
		return false
	}
	if breach != nil {
		updated := autoPauseWithBreach(*rec, breach, nowMS)
		if err := h.repo.SaveQuotaAutoPause(ctx, updated); err != nil {
			h.quotaAutoPause.setPendingExtension(authIndex, &updated)
			if h.logger != nil {
				h.logger.Warn("could not save quota pause after credit redemption; will retry before resuming", "auth_index", authIndex, "error", err)
			}
		} else {
			h.quotaAutoPause.setPendingExtension(authIndex, nil)
		}
		return false
	}
	auditDetails := map[string]any{
		"auth_index": authIndex,
		"provider":   rec.Provider,
		"reason":     "credit_redeemed",
		"window":     rec.ReasonWindow,
	}
	isAlreadyEnabled := false
	target := operations.CredentialTarget{Name: file.Name, AuthIndex: authIndex}
	err = operations.SetCredentialStatusCheckedUnderGate(ctx, client, target, false, func(live management.AuthFile) error {
		if !matchesAutoPauseIdentity(live, *rec) {
			h.recordAutoPauseIdentityMismatch(live.Name, authIndex)
			_ = h.repo.DeleteQuotaAutoPauseIfPausedAt(ctx, authIndex, *rec.PausedAtMS)
			return errAutoPauseStateMismatch
		}
		if !live.Disabled {
			isAlreadyEnabled = true
			return errAutoPauseStateMismatch
		}
		return h.recordBackgroundAuditStrict(ctx, "quota.auto_resume", "auth_file", file.Name, "attempt", auditDetails)
	}, nil)
	if err != nil && !isAlreadyEnabled {
		if !errors.Is(err, errAutoPauseStateMismatch) {
			h.recordAuditWithoutRequest("quota.auto_resume", "auth_file", file.Name, "failure", map[string]any{
				"auth_index": authIndex,
				"reason":     "credit_redeemed",
				"error":      publicCPAErrorMessage(err),
			})
		}
		return false
	}
	_ = h.repo.DeleteQuotaAutoPauseIfPausedAt(ctx, authIndex, *rec.PausedAtMS)
	h.quotaAutoPause.setPendingExtension(authIndex, nil)
	h.quotaAutoPause.clearHeaderIneligible(authIndex)
	if !isAlreadyEnabled {
		h.recordAuditWithoutRequest("quota.auto_resume", "auth_file", file.Name, "success", auditDetails)
	}
	return true
}

func autoPauseWithBreach(rec repository.QuotaAutoPauseRecord, breach *quota.AutoPauseBreach, nowMS int64) repository.QuotaAutoPauseRecord {
	rec.ReasonWindow = breach.WindowID
	rec.UsedPercent = breach.UsedPercent
	rec.ThresholdPercent = breach.ThresholdPercent
	rec.ResetAtMS = breach.ResetAtMS
	rec.RecoverAtMS = breach.RecoverAtMS
	rec.UpdatedAtMS = nowMS
	return rec
}

// reconcileExtendedAutoPause runs under the provider gate, after checking the live
// identity and current ownership. Never resume against an obsolete deadline.
func (h *Handler) reconcileExtendedAutoPause(ctx context.Context, live management.AuthFile, current repository.QuotaAutoPauseRecord) (bool, error) {
	index := current.AuthIndex
	if pending, ok := h.quotaAutoPause.pendingExtension(index); ok {
		ownsSamePause := pending.PausedAtMS != nil && current.PausedAtMS != nil && *pending.PausedAtMS == *current.PausedAtMS
		if ownsSamePause && matchesAutoPauseIdentity(live, pending) && pending.RecoverAtMS > current.RecoverAtMS {
			if err := h.repo.SaveQuotaAutoPause(ctx, pending); err != nil {
				return true, err
			}
			h.quotaAutoPause.setPendingExtension(index, nil)
			return pending.RecoverAtMS > h.now().UnixMilli(), nil
		}
		h.quotaAutoPause.setPendingExtension(index, nil)
	}
	if current.Provider != "codex" {
		return false, nil
	}
	// The quota snapshot is saved separately from pause ownership after redemption.
	// When only the snapshot landed, it can recover the extension after a restart.
	snapshots, err := h.repo.GetLatestQuotaSnapshots(ctx, []string{index})
	if err != nil {
		return true, err
	}
	snapshot, ok := snapshots[index]
	if !ok || !snapshotMatchesFile(live, snapshot) || snapshot.ObservedAtMS < current.UpdatedAtMS {
		return false, nil
	}
	raw, isStored, err := h.repo.GetPreference(ctx, repository.PreferenceQuotaAutoPause)
	if err != nil {
		return true, err
	}
	reading := normalizedQuotaFromSnapshot(index, snapshot)
	settings := quota.ResolveAutoPauseSettings(raw, isStored).EffectiveFor(index)
	breach := quota.EvaluateAutoPause(settings, reading.Windows, snapshot.ObservedAtMS)
	nowMS := h.now().UnixMilli()
	if breach == nil || breach.RecoverAtMS <= max(current.RecoverAtMS, nowMS) {
		return false, nil
	}
	return true, h.repo.SaveQuotaAutoPause(ctx, autoPauseWithBreach(current, breach, nowMS))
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
