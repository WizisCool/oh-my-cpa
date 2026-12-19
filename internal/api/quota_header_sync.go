package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/quota"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
	"github.com/oh-my-cpa/oh-my-cpa/internal/usage"
)

const (
	// quotaHeaderStateSyncMinInterval coalesces high-frequency live header quota
	// updates into bounded SSE management-quota invalidations while publishing
	// the first change immediately on the leading edge.
	quotaHeaderStateSyncMinInterval = 2 * time.Second

	// quotaHeaderIneligibleTTL temporarily suppresses redundant CPA auth-file
	// lookups for auth_indexes that are not enabled Codex/Claude OAuth credentials
	// (such as disabled credentials or API-key relays forwarding quota headers).
	quotaHeaderIneligibleTTL = time.Minute
)

func mergePendingQuotaSignal(existing, incoming quotaAutoPauseSignal) quotaAutoPauseSignal {
	if existing.signal == nil {
		return incoming
	}
	if incoming.signal == nil {
		if incoming.timestampMS >= existing.timestampMS {
			return incoming
		}
		return existing
	}
	if incoming.timestampMS < existing.timestampMS {
		return existing
	}
	// Never promote windows from an earlier observation onto a newer timestamp:
	// a delayed T0 reading could otherwise bypass a T1 recovery (including across
	// restarts when T1 only lives in SQLite) once a T2 partial signal arrives.
	if incoming.timestampMS > existing.timestampMS || existing.signal.Provider != incoming.signal.Provider {
		return incoming
	}
	mergedWindows := make([]usage.QuotaSignalWindow, 0, len(incoming.signal.Windows)+len(existing.signal.Windows))
	seen := make(map[string]struct{}, len(incoming.signal.Windows))
	for _, w := range incoming.signal.Windows {
		seen[w.ID] = struct{}{}
		mergedWindows = append(mergedWindows, w)
	}
	for _, w := range existing.signal.Windows {
		if _, exists := seen[w.ID]; !exists {
			mergedWindows = append(mergedWindows, w)
		}
	}
	return quotaAutoPauseSignal{
		signal: &usage.QuotaSignalSnapshot{
			Provider: incoming.signal.Provider,
			Windows:  mergedWindows,
		},
		timestampMS: incoming.timestampMS,
	}
}

func (s *quotaAutoPauseState) isHeaderIneligible(authIndex string, nowMS int64) bool {
	if authIndex == "" {
		return true
	}
	s.mu.Lock()
	untilMS := s.headerIneligibleUntilMS[authIndex]
	s.mu.Unlock()
	return untilMS > nowMS
}

func (s *quotaAutoPauseState) markHeaderIneligible(authIndex string, nowMS int64) {
	if authIndex == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	if s.headerIneligibleUntilMS == nil {
		s.headerIneligibleUntilMS = make(map[string]int64)
	}
	s.headerIneligibleUntilMS[authIndex] = nowMS + quotaHeaderIneligibleTTL.Milliseconds()
}

func (s *quotaAutoPauseState) clearHeaderIneligible(authIndex string) {
	if authIndex == "" {
		return
	}
	s.mu.Lock()
	delete(s.headerIneligibleUntilMS, authIndex)
	s.mu.Unlock()
}

func headerCredentialIdentity(file management.AuthFile) string {
	provider, accountID := credentialAutoPauseIdentity(file)
	name := strings.TrimSpace(file.Name)
	if provider == "" && name == "" && accountID == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(provider + "\x00" + name + "\x00" + accountID))
	return "sha256:" + hex.EncodeToString(sum[:16])
}

// hasHeaderIdentityChanged reports whether CPA swapped a different credential into
// authIndex without mutating tracked identity, so a failed persistence attempt does
// not drop suppression on the next event.
func (s *quotaAutoPauseState) hasHeaderIdentityChanged(file management.AuthFile) bool {
	authIndex := strings.TrimSpace(file.AuthIndex)
	if authIndex == "" {
		return false
	}
	identity := headerCredentialIdentity(file)
	s.mu.Lock()
	prev, exists := s.headerIdentities[authIndex]
	s.mu.Unlock()
	return exists && prev != identity
}

func (s *quotaAutoPauseState) recordHeaderIdentity(file management.AuthFile) {
	authIndex := strings.TrimSpace(file.AuthIndex)
	if authIndex == "" {
		return
	}
	identity := headerCredentialIdentity(file)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	if s.headerIdentities == nil {
		s.headerIdentities = make(map[string]string)
	}
	s.headerIdentities[authIndex] = identity
}

func (h *Handler) headerSignalMayUpdateSnapshot(
	authIndex string,
	item quotaAutoPauseSignal,
	snapshots map[string]repository.QuotaSnapshotRecord,
	attempts map[string]repository.QuotaRefreshAttemptRecord,
	nowMS int64,
) bool {
	if item.signal == nil || len(item.signal.Windows) == 0 {
		return false
	}
	if h.quotaAutoPause.isHeaderIneligible(authIndex, nowMS) {
		return false
	}
	observedAtMS := item.timestampMS
	if observedAtMS <= 0 {
		observedAtMS = nowMS
	}
	var prior *quota.NormalizedQuota
	if snap, ok := snapshots[authIndex]; ok {
		prior = normalizedQuotaFromSnapshot(authIndex, snap)
	}
	var attempt *quota.ReadAttempt
	if attempts != nil {
		attempt = quotaAttemptOf(attempts[authIndex])
	}
	return quota.HeaderSignalNeedsUpdate(prior, item.signal, observedAtMS, attempt, nowMS, false)
}

type headerApplyOutcome int

const (
	headerApplyNoop headerApplyOutcome = iota
	headerApplyPersisted
	headerApplyRetry
	headerApplyStaleOwner
)

func (h *Handler) applyHeaderQuotaSignal(
	ctx context.Context,
	file management.AuthFile,
	item quotaAutoPauseSignal,
	snapshots map[string]repository.QuotaSnapshotRecord,
	attempts map[string]repository.QuotaRefreshAttemptRecord,
	nowMS int64,
	isRetry bool,
) headerApplyOutcome {
	if h == nil || h.repo == nil || h.cfg.IsDemoMode || item.signal == nil || file.Disabled {
		return headerApplyNoop
	}
	authIndex := strings.TrimSpace(file.AuthIndex)
	if authIndex == "" {
		return headerApplyNoop
	}
	// Cache index-wide ineligibility only when the live credential itself cannot
	// consume header updates; a provider mismatch from a delayed signal must not
	// suppress valid headers for the credential currently occupying authIndex.
	if !quota.SupportsHeaderQuotaFile(file) {
		if !isRetry {
			h.quotaAutoPause.markHeaderIneligible(authIndex, nowMS)
		}
		return headerApplyNoop
	}
	h.quotaAutoPause.clearHeaderIneligible(authIndex)

	observedAtMS := item.timestampMS
	if observedAtMS <= 0 {
		observedAtMS = nowMS
	}

	var attempt *quota.ReadAttempt
	if attempts != nil {
		attempt = quotaAttemptOf(attempts[authIndex])
	} else {
		attempt = quotaAttemptOf(h.lastQuotaAttempts(ctx, []string{authIndex})[authIndex])
	}

	liveOwner := headerCredentialIdentity(file)

	// Merge against the SQLite snapshot current at write time and commit
	// conditionally so a full refresh that completed while AuthFiles was in
	// flight is never overwritten with stale carried windows.
	for range 3 {
		fetched, err := h.repo.GetLatestQuotaSnapshots(ctx, []string{authIndex})
		if err != nil {
			if h.logger != nil {
				h.logger.Warn("read latest quota snapshot before header merge failed", "auth_index", authIndex, "error", err.Error())
			}
			return headerApplyRetry
		}
		var expectedLatestID string
		var prior *quota.NormalizedQuota
		snap, hasSnap := fetched[authIndex]
		if hasSnap {
			expectedLatestID = snap.ID
			prior = normalizedQuotaFromSnapshot(authIndex, snap)
		}

		ownerMismatch := false
		if hasSnap {
			if snap.OwnerFingerprint != "" {
				ownerMismatch = snap.OwnerFingerprint != liveOwner
			} else {
				ownerMismatch = h.quotaAutoPause.hasHeaderIdentityChanged(file)
				if !ownerMismatch {
					if gate := h.quotaReadGates.forFile(file); gate != nil && gate.shouldSuppressPrior(authIndex, file, prior) {
						ownerMismatch = true
					}
				}
			}
		}
		if ownerMismatch {
			if isRetry {
				// Retained retry signals predate a credential replacement at authIndex.
				return headerApplyStaleOwner
			}
			prior = nil
		}

		merged, ok := quota.MergeHeaderQuotaReading(file, prior, item.signal, observedAtMS, nowMS)
		if !ok {
			return headerApplyNoop
		}

		if !quota.ShouldPersistHeaderQuotaUpdate(prior, merged, attempt, nowMS, isRetry) {
			if !ownerMismatch {
				h.quotaAutoPause.recordHeaderIdentity(file)
			}
			if snapshots != nil && hasSnap {
				snapshots[authIndex] = snap
			}
			return headerApplyNoop
		}
		saved, err := h.persistNormalizedQuotaSnapshotIfLatestForFile(ctx, file, merged, expectedLatestID)
		if err != nil {
			if h.logger != nil {
				h.logger.Warn("persist header quota reading failed", "auth_index", authIndex, "error", err.Error())
			}
			return headerApplyRetry
		}
		if !saved {
			continue
		}
		if gate := h.quotaReadGates.forFile(file); gate != nil {
			gate.noteHeaderSnapshotOwned(authIndex, file, merged.ObservedAtMS)
		}
		if snapshots != nil {
			rec := quotaSnapshotRecordOf(merged)
			rec.OwnerFingerprint = liveOwner
			snapshots[authIndex] = rec
		}
		return headerApplyPersisted
	}
	return headerApplyRetry
}

// publishQuotaHeaderStateSync notifies open console tabs that management-quota
// readings changed via live response headers. The first update publishes
// immediately; subsequent bursts coalesce into one trailing notification after
// quotaHeaderStateSyncMinInterval.
func (h *Handler) publishQuotaHeaderStateSync() {
	if h == nil {
		return
	}
	h.invalidateReadCachesForScopes("management-quota")
	if h.stateCoord == nil {
		return
	}
	now := time.Now()
	h.quotaAutoPause.mu.Lock()
	if h.quotaAutoPause.closed {
		h.quotaAutoPause.mu.Unlock()
		return
	}
	elapsed := now.Sub(h.quotaAutoPause.headerSyncLastAt)
	if h.quotaAutoPause.headerSyncLastAt.IsZero() || elapsed >= quotaHeaderStateSyncMinInterval {
		h.quotaAutoPause.headerSyncLastAt = now
		h.quotaAutoPause.headerSyncPending = false
		h.quotaAutoPause.headerSyncTimerGen++
		if h.quotaAutoPause.headerSyncTimer != nil {
			h.quotaAutoPause.headerSyncTimer.Stop()
			h.quotaAutoPause.headerSyncTimer = nil
		}
		h.quotaAutoPause.mu.Unlock()
		h.publishStateSync("management-quota")
		return
	}
	h.quotaAutoPause.headerSyncPending = true
	if h.quotaAutoPause.headerSyncTimer == nil {
		wait := quotaHeaderStateSyncMinInterval - elapsed
		h.quotaAutoPause.headerSyncTimerGen++
		gen := h.quotaAutoPause.headerSyncTimerGen
		h.quotaAutoPause.headerSyncTimer = time.AfterFunc(wait, func() {
			h.flushQuotaHeaderStateSync(gen)
		})
	}
	h.quotaAutoPause.mu.Unlock()
}

func (h *Handler) flushQuotaHeaderStateSync(gen uint64) {
	h.quotaAutoPause.mu.Lock()
	if h.quotaAutoPause.closed || h.quotaAutoPause.headerSyncTimerGen != gen {
		h.quotaAutoPause.mu.Unlock()
		return
	}
	h.quotaAutoPause.headerSyncTimer = nil
	if !h.quotaAutoPause.headerSyncPending {
		h.quotaAutoPause.mu.Unlock()
		return
	}
	h.quotaAutoPause.headerSyncPending = false
	h.quotaAutoPause.headerSyncLastAt = time.Now()
	h.quotaAutoPause.mu.Unlock()
	h.publishStateSync("management-quota")
}
