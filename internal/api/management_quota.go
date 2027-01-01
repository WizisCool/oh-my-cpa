package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/quota"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
	"github.com/oh-my-cpa/oh-my-cpa/internal/statecoord"
	"github.com/oh-my-cpa/oh-my-cpa/internal/warmup"
)

// QuotaAutoPauseDTO describes an active OMC-managed proactive pause on a credential.
type QuotaAutoPauseDTO struct {
	IsActive         bool    `json:"is_active"`
	ReasonWindow     string  `json:"reason_window,omitempty"`
	UsedPercent      float64 `json:"used_percent"`
	ThresholdPercent int     `json:"threshold_percent"`
	PausedAtMS       int64   `json:"paused_at_ms"`
	ResetAtMS        int64   `json:"reset_at_ms"`
	RecoverAtMS      int64   `json:"recover_at_ms"`
}

// QuotaItemDTO keeps the legacy quota_exceeded/quota_reason fields alongside the
// embedded normalized quota, so older clients still see the summary they expect.
type QuotaItemDTO struct {
	quota.NormalizedQuota
	Quota            *managementQuotaObservation           `json:"quota,omitempty"`
	ModelQuotas      map[string]managementQuotaObservation `json:"model_quotas,omitempty"`
	QuotaExceeded    bool                                  `json:"quota_exceeded"`
	QuotaReason      string                                `json:"quota_reason,omitempty"`
	NextRecoverAtMS  *int64                                `json:"next_recover_at_ms,omitempty"`
	NextRetryAfterMS *int64                                `json:"next_retry_after_ms,omitempty"`
	LastRefresh      *QuotaRefreshAttemptDTO               `json:"last_refresh,omitempty"`
	AutoPause        *QuotaAutoPauseDTO                    `json:"auto_pause,omitempty"`
}

func projectModelCooldowns(records []repository.ActiveCooldownRecord) []quota.ActiveCooldown {
	var result []quota.ActiveCooldown
	for _, record := range records {
		result = append(result, quota.ActiveCooldown{
			IsActive: record.IsActive, Model: record.Model, Reason: record.Reason,
			RecoverAtMS: record.RecoverAtMS, RetryAtMS: record.RetryAtMS,
			CorrelatedAtMS: record.CorrelatedAtMS, BackoffLevel: record.BackoffLevel,
		})
	}
	return result
}

// oauthGlobalAliasRules is the provider-wide OAuth model alias document every catalog build
// needs: the warmup task model list and each quota read ask for the same rules.
// Prefers StateCoordinator's in-memory projection (0 CPA requests) when ready.
func (h *Handler) oauthGlobalAliasRules(ctx context.Context, client *management.Client) map[string][]management.OAuthModelAlias {
	if h != nil && h.stateCoord != nil {
		if env, ready, err := statecoord.PeekTyped(h.stateCoord, func(state projectedConfigState, _ uint64) (map[string][]management.OAuthModelAlias, error) {
			if state.IsBaselineUnknown || state.OAuthAliasesUnavailable {
				return nil, errStateSliceUnavailable
			}
			out := make(map[string][]management.OAuthModelAlias, len(state.OAuthAliases))
			for provider, list := range state.OAuthAliases {
				out[provider] = managementOAuthModelAliasesToCPA(list)
			}
			return out, nil
		}); err == nil && ready {
			return env.Data
		}
	}
	if client == nil {
		return nil
	}
	return h.cachedAliasRules(globalAliasCacheKey, func() (aliasCacheEntry, error) {
		aliases, err := client.OAuthModelAliases(ctx)
		return aliasCacheEntry{global: aliases}, err
	}).global
}

// modelCooldownKeyResolver folds the spellings stored in error_events onto the model CPA keys
// them under. A rule recorded before CPA resolved it to its upstream leaves the alias behind, so
// without this one resting model would be listed once per spelling it was ever reported under.
// When the alias document cannot be read, spellings alone still group the rows.
func (h *Handler) modelCooldownKeyResolver(ctx context.Context, client *management.Client, files map[string]management.AuthFile) repository.ModelCooldownKeyResolver {
	aliases := h.oauthGlobalAliasRules(ctx, client)
	if len(aliases) == 0 {
		return nil
	}
	rules := make(map[string][]management.OAuthModelAlias, len(files))
	for authIndex, file := range files {
		// Rules resolve the way CPA resolves a call point: this credential's provider first.
		if family := management.ModelAliasFamily(file); len(aliases[family]) > 0 {
			rules[authIndex] = aliases[family]
		}
	}
	if len(rules) == 0 {
		return nil
	}
	return func(authIndex, model string) string {
		return management.ResolveOAuthModelAlias(model, rules[authIndex])
	}
}

// QuotaRefreshResponseDTO documents either a single refreshed quota or a batch refresh summary.
type QuotaRefreshResponseDTO struct {
	Status string                   `json:"status"`
	Quota  *quota.NormalizedQuota   `json:"quota,omitempty"`
	Quotas []*quota.NormalizedQuota `json:"quotas,omitempty"`
	Total  *int                     `json:"total,omitempty"`
}

// QuotaSingleRefreshResponseDTO returns a single refreshed credential quota reading.
type QuotaSingleRefreshResponseDTO struct {
	Status string                 `json:"status"`
	Quota  *quota.NormalizedQuota `json:"quota"`
}

// QuotaBatchRefreshResponseDTO returns the batch quota refresh results and count, preserving empty collections.
type QuotaBatchRefreshResponseDTO struct {
	Status string                   `json:"status"`
	Quotas []*quota.NormalizedQuota `json:"quotas"`
	Total  int                      `json:"total"`
}

// QuotaSnapshotDTO projects a persisted normalized quota snapshot record for detail history responses.
type QuotaSnapshotDTO struct {
	WarmupJSON       string `json:"warmup_json,omitempty"`
	ID               string `json:"id"`
	AuthIndex        string `json:"auth_index"`
	Provider         string `json:"provider"`
	Status           string `json:"status"`
	PlanType         string `json:"plan_type"`
	PlanTier         string `json:"plan_tier"`
	PlanJSON         string `json:"plan_json,omitempty"`
	WindowsJSON      string `json:"windows_json"`
	ResetCreditsJSON string `json:"reset_credits_json,omitempty"`
	ResetGrantsJSON  string `json:"reset_grants_json,omitempty"`
	ObservedAtMS     int64  `json:"observed_at_ms"`
	CreatedAtMS      int64  `json:"created_at_ms"`
}

func projectQuotaSnapshotDTOs(records []repository.QuotaSnapshotRecord) []QuotaSnapshotDTO {
	out := make([]QuotaSnapshotDTO, 0, len(records))
	for _, record := range records {
		out = append(out, QuotaSnapshotDTO{
			WarmupJSON:       record.WarmupJSON,
			ID:               record.ID,
			AuthIndex:        record.AuthIndex,
			Provider:         record.Provider,
			Status:           record.Status,
			PlanType:         record.PlanType,
			PlanTier:         record.PlanTier,
			PlanJSON:         record.PlanJSON,
			WindowsJSON:      record.WindowsJSON,
			ResetCreditsJSON: record.ResetCreditsJSON,
			ResetGrantsJSON:  record.ResetGrantsJSON,
			ObservedAtMS:     record.ObservedAtMS,
			CreatedAtMS:      record.CreatedAtMS,
		})
	}
	return out
}

// QuotaCooldownClearResponseDTO confirms cooldown/quota reset for an auth index.
type QuotaCooldownClearResponseDTO struct {
	Status    string `json:"status"`
	AuthIndex string `json:"auth_index"`
}

// QuotaRedeemCreditResponseDTO confirms Codex credit redemption and cooldown clearing.
type QuotaRedeemCreditResponseDTO struct {
	Status          string                 `json:"status"`
	CreditID        string                 `json:"credit_id,omitempty"`
	Quota           *quota.NormalizedQuota `json:"quota"`
	CooldownCleared bool                   `json:"cooldown_cleared"`
	CooldownError   string                 `json:"cooldown_error,omitempty"`
}

// CredentialQuotaDetailResponseDTO returns normalized quota, snapshot history, model quotas, and last refresh attempt.
type CredentialQuotaDetailResponseDTO struct {
	Quota       quota.NormalizedQuota                 `json:"quota"`
	History     []QuotaSnapshotDTO                    `json:"history"`
	ModelQuotas map[string]managementQuotaObservation `json:"model_quotas"`
	LastRefresh *QuotaRefreshAttemptDTO               `json:"last_refresh,omitempty"`
	AutoPause   *QuotaAutoPauseDTO                    `json:"auto_pause,omitempty"`
}

// @Summary Get credential quota overview
// @Description Return normalized quota windows, active cooldowns, capacity forecasts, and overview summary across credentials. Reconciles stale local credential-scoped cooldown evidence up to the pre-read watermark when CPA affirmatively reports a credential available, without issuing a credential-wide CPA cooldown reset.
// @Tags Quota
// @Produce json
// @Security CookieAuth
// @Param If-None-Match header string false "ETag from a previous response"
// @Success 200 {object} quotaOverviewData
// @Success 304 "Not Modified"
// @Failure 401 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Router /v1/management/quota [get]
func (h *Handler) getQuotaOverview(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	client, ok := h.managementClientOrError(writer, request)
	if !ok {
		return
	}

	overview, err := h.buildQuotaOverview(request.Context(), client)
	if err != nil {
		writeCPAFacadeError(writer, err)
		return
	}
	if overview.degraded {
		writeJSON(writer, http.StatusOK, overview)
		return
	}
	h.writePrivateCachedJSON(writer, request, "management-quota", overview)
}

// quotaRefreshStreamWriteDeadline bounds one frame of a batch refresh stream.
const quotaRefreshStreamWriteDeadline = 10 * time.Second

type refreshQuotaRequest struct {
	AuthIndex   string   `json:"auth_index,omitempty"`
	AuthIndexes []string `json:"auth_indexes,omitempty"`
}

// QuotaRefreshAttemptDTO is the last try to read a credential's quota, as the console shows it.
//
// It travels beside the reading rather than inside it: the reading is the last successful
// observation, and a failure must not become one. A page that has both can say "refreshed 3
// minutes ago, failed with 401" instead of presenting a reading from three days ago as current.
type QuotaRefreshAttemptDTO struct {
	AttemptedAtMS int64  `json:"attempted_at_ms"`
	Outcome       string `json:"outcome"`
	Error         string `json:"error,omitempty"`
}

// newQuotaService constructs a quota.Service bound to this handler's clock and
// supplementary read pacing.
func (h *Handler) newQuotaService(client quota.CPAClient) *quota.Service {
	svc := quota.NewServiceWithClock(client, h.now)
	if h.claudeResetGrantsDelay != nil {
		svc.WithClaudeResetGrantsDelay(*h.claudeResetGrantsDelay)
	}
	return svc
}

// refreshQuotaReading runs one credential read and records the attempt before returning.
//
// It is the single door to quota.Service.RefreshCredentialQuota for every surface that can read
// a credential - the manual refresh, the background loop, the warmup probe and the Agent
// capability - so a failure the operator is shown in a toast is also the failure the page can
// still report after the toast is gone.
func (h *Handler) refreshQuotaReading(ctx context.Context, svc *quota.Service, file management.AuthFile, prior *quota.NormalizedQuota) (*quota.NormalizedQuota, error) {
	refreshed, _, err := h.refreshQuotaReadingWithPolicy(ctx, svc, file, prior, false, true, nil)
	return refreshed, err
}

func (h *Handler) refreshQuotaReadingWithAttempt(ctx context.Context, svc *quota.Service, file management.AuthFile, prior *quota.NormalizedQuota) (*quota.NormalizedQuota, int64, error) {
	return h.refreshQuotaReadingWithPolicy(ctx, svc, file, prior, false, true, nil)
}

func (h *Handler) refreshQuotaReadingWithAttemptAndRoute(ctx context.Context, svc *quota.Service, file management.AuthFile, prior *quota.NormalizedQuota, route *quota.PluginQuotaRoute) (*quota.NormalizedQuota, int64, error) {
	return h.refreshQuotaReadingWithPolicy(ctx, svc, file, prior, false, true, route)
}

// refreshQuotaReadingWithoutCooldownReleaseAndRoute reads and records the credential's quota
// without issuing a credential-wide CPA cooldown reset. Used after an operator verify, where CPA
// has already applied its own scoped credential_quota release while preserving independent model
// and force cooldowns.
func (h *Handler) refreshQuotaReadingWithoutCooldownReleaseAndRoute(ctx context.Context, svc *quota.Service, file management.AuthFile, prior *quota.NormalizedQuota, route *quota.PluginQuotaRoute) (*quota.NormalizedQuota, error) {
	refreshed, _, err := h.refreshQuotaReadingWithPolicy(ctx, svc, file, prior, false, false, route)
	return refreshed, err
}

// refreshAutomaticQuotaReading is the same read for a caller no operator is waiting on. It also
// honors the credential backoff a refused automatic read established; a manual refresh keeps its
// existing rule and waits only for the provider pause, because the operator is asking for the
// answer now.
func (h *Handler) resolvePluginQuotaRoute(ctx context.Context, listPlugins func(context.Context) ([]management.PluginItem, error), file management.AuthFile) quota.PluginQuotaRoute {
	route := quota.ResolvePluginQuotaRoute(ctx, listPlugins, file)
	if route.Err != nil && h.logger != nil {
		attrs := append([]any{"auth_index", strings.TrimSpace(file.AuthIndex), "provider", quota.DetectProvider(file.Type, file.Provider)}, safeAutoPauseLogAttrs(route.Err)...)
		h.logger.Warn("failed to verify plugin quota route", attrs...)
	}
	return route
}

func (h *Handler) refreshAutomaticQuotaReading(ctx context.Context, svc *quota.Service, file management.AuthFile, prior *quota.NormalizedQuota) (*quota.NormalizedQuota, error) {
	route := h.resolvePluginQuotaRoute(ctx, svc.Plugins, file)
	return h.refreshAutomaticQuotaReadingWithRoute(ctx, svc, file, prior, route)
}

const quotaSnapshotPersistFailedCode = "quota_snapshot_persist_failed"

// errQuotaSnapshotPersistFailed is the stable machine-readable reason recorded
// and returned when a live upstream quota reading cannot be persisted to SQLite.
var errQuotaSnapshotPersistFailed = errors.New(quotaSnapshotPersistFailedCode)

func applyQuotaPersistFailure(reading, prior *quota.NormalizedQuota, nowMS int64) {
	if reading == nil {
		return
	}
	reading.Error = quotaSnapshotPersistFailedCode
	reading.RateLimit = nil
	reading.ClaudeProfileObserved = false
	if prior != nil && len(prior.Windows) > 0 {
		reading.Status = "stale"
		reading.ObservedAtMS = prior.ObservedAtMS
		reading.Windows = prior.Windows
		reading.Plan = prior.Plan
		reading.ResetCredits = prior.ResetCredits
		reading.ResetGrants = prior.ResetGrants
		reading.ResetGrantsObserved = prior.ResetGrantsObserved
		reading.ResetGrantsError = prior.ResetGrantsError
		reading.WarmupEvidence = prior.WarmupEvidence
	} else {
		reading.Status = "error"
		reading.Windows = []quota.QuotaWindow{}
		reading.Plan = nil
		reading.ResetCredits = nil
		reading.ResetGrants = nil
		reading.ResetGrantsObserved = false
		reading.ResetGrantsError = ""
		reading.WarmupEvidence = nil
	}
	quota.EvaluateStatusAndRecommendation(reading, nowMS)
}

func (h *Handler) refreshAutomaticQuotaReadingWithRoute(ctx context.Context, svc *quota.Service, file management.AuthFile, prior *quota.NormalizedQuota, route quota.PluginQuotaRoute) (*quota.NormalizedQuota, error) {
	refreshed, _, err := h.refreshAutomaticQuotaReadingWithAttemptAndRoute(ctx, svc, file, prior, route)
	return refreshed, err
}

func (h *Handler) refreshAutomaticQuotaReadingWithAttemptAndRoute(ctx context.Context, svc *quota.Service, file management.AuthFile, prior *quota.NormalizedQuota, route quota.PluginQuotaRoute) (*quota.NormalizedQuota, int64, error) {
	if route.Err != nil {
		return nil, 0, route.Err
	}
	if !quota.IsAutoRefreshForRoute(file, route) {
		return nil, 0, fmt.Errorf("%s quota requires a manual refresh", quota.DetectProvider(file.Type, file.Provider))
	}
	return h.refreshQuotaReadingWithPolicy(ctx, svc, file, prior, true, true, &route)
}

func (h *Handler) refreshQuotaReadingWithPolicy(ctx context.Context, svc *quota.Service, file management.AuthFile, prior *quota.NormalizedQuota, isAutomatic bool, shouldReleaseCooldown bool, route *quota.PluginQuotaRoute) (*quota.NormalizedQuota, int64, error) {
	// Stamped before the read, on the same clock the service stamps the reading with: two reads of
	// one credential can overlap, and the stored attempt must answer "which read started last", not
	// "which response landed last". A slow failing read that started first may finish after a newer
	// successful one, and completion order would let it report the credential as broken.
	attemptedAtMS := svc.Now().UnixMilli()
	refreshed, err := h.readThroughGate(ctx, svc, file, prior, isAutomatic, func(options quota.ReadOptions) (*quota.NormalizedQuota, error) {
		options.ResolvedPluginRoute = route
		return svc.RefreshCredentialQuotaWith(ctx, file, prior, options)
	})
	if refreshed != nil && refreshed.IsDeferred {
		return refreshed, attemptedAtMS, err
	}
	h.recordQuotaReadAttempt(ctx, file, attemptedAtMS, refreshed, err)
	// Credential-downloading reads (built-in Meta/Copilot) gate post-read side
	// effects behind their fail-closed outcome audit; callers release cooldowns
	// through commitQuotaReadAfterAudit only after that audit succeeds.
	if shouldReleaseCooldown && !isCredentialQuotaReadForRoute(file, route) && err == nil && quota.HasRestoredCapacity(refreshed, attemptedAtMS) {
		h.releaseRestoredCooldown(ctx, svc, file, refreshed)
	}
	return refreshed, attemptedAtMS, err
}

// commitQuotaReadAfterAudit applies post-read side effects (deferred cooldown
// release for credential-downloading reads and snapshot persistence) only after
// the caller's fail-closed outcome audit has succeeded.
func (h *Handler) commitQuotaReadAfterAudit(ctx context.Context, svc *quota.Service, file management.AuthFile, reading *quota.NormalizedQuota, attemptedAtMS int64) error {
	return h.commitQuotaReadAfterAuditForRoute(ctx, svc, file, reading, attemptedAtMS, nil)
}

func (h *Handler) commitQuotaReadAfterAuditForRoute(ctx context.Context, svc *quota.Service, file management.AuthFile, reading *quota.NormalizedQuota, attemptedAtMS int64, route *quota.PluginQuotaRoute) error {
	if isCredentialQuotaReadForRoute(file, route) && reading != nil && !reading.IsDeferred && quota.HasRestoredCapacity(reading, attemptedAtMS) {
		h.releaseRestoredCooldown(ctx, svc, file, reading)
	}
	return h.persistNormalizedQuotaSnapshotForFile(ctx, file, reading)
}

func cachedPluginListFunc(listPlugins func(context.Context) ([]management.PluginItem, error)) func(context.Context) ([]management.PluginItem, error) {
	if listPlugins == nil {
		return nil
	}
	var (
		mu      sync.Mutex
		loaded  bool
		plugins []management.PluginItem
		loadErr error
	)
	return func(ctx context.Context) ([]management.PluginItem, error) {
		mu.Lock()
		defer mu.Unlock()
		if !loaded {
			plugins, loadErr = listPlugins(ctx)
			loaded = true
		}
		return plugins, loadErr
	}
}

// releaseRestoredCooldown lifts a CPA cooldown once a fresh read shows the credential has
// capacity again. A provider can reset a quota before the recovery time CPA recorded, and
// without this the credential stays blocked until that time even though it could serve.
//
// It runs for eligible providers so a manual refresh, the background loop and the warmup
// probe all release the credential the same way. Copilot (both built-in and plugin-hosted)
// is excluded from automatic credential-wide cooldown resets; operators and agents clear
// Copilot cooldowns through the explicit audited endpoint instead. Admission is fail-closed
// on the pre-reset attempt audit while keeping the quota reading itself intact.
func (h *Handler) releaseRestoredCooldown(ctx context.Context, svc *quota.Service, file management.AuthFile, reading *quota.NormalizedQuota) {
	if quota.DetectProvider(file.Type, file.Provider) == "copilot" ||
		quota.DetectProvider(reading.Type, reading.Provider) == "copilot" {
		return
	}
	authIndex := strings.TrimSpace(reading.AuthIndex)
	if h.repo == nil || authIndex == "" {
		return
	}
	hasEvidence, err := h.repo.HasCooldownEvidence(ctx, authIndex)
	if err != nil || !hasEvidence {
		return
	}
	// The CPA reset is credential-wide; a restored global reading cannot justify
	// clearing another model's still-active cooldown or an active force cooldown.
	nowMS := svc.Now().UnixMilli()
	hasModelEvidence, err := h.repo.HasActiveModelCooldownEvidence(ctx, authIndex, nowMS)
	if err != nil || hasModelEvidence {
		return
	}
	hasForceEvidence, err := h.repo.HasActiveForceCooldownEvidence(ctx, authIndex, nowMS)
	if err != nil || hasForceEvidence {
		return
	}
	// Plugin quota reads can trigger a credential-wide CPA cooldown reset by
	// auth_index; re-verify the live CPA listing first so an intervening account
	// replacement or plugin withdrawal never clears a successor's cooldown.
	if quota.IsPluginQuotaFile(file) {
		if _, err := quota.VerifyLivePluginQuotaCredential(management.WithFreshAuthFiles(ctx), svc.AuthFiles, file); err != nil {
			if h.logger != nil {
				h.logger.Warn("skipping CPA cooldown release: live credential changed after plugin quota read", "auth_index", authIndex)
			}
			return
		}
	}
	if err := h.recordBackgroundAuditStrict(ctx, "quota.clear_cooldown.automatic", "quota", authIndex, "attempt", map[string]any{"reason": "capacity_restored"}); err != nil {
		if h.logger != nil {
			h.logger.Warn("skipping CPA cooldown release: automatic cooldown audit could not be recorded",
				"auth_index", authIndex,
				"error", err.Error(),
			)
		}
		return
	}
	clearErr := svc.ClearCPACooldown(ctx, authIndex)
	h.invalidateReadCachesForScopes("management-auth-files")
	var evidenceErr error
	if clearErr == nil {
		evidenceErr = h.repo.ClearCooldownEvidence(ctx, authIndex)
		// Notify open consoles immediately (including Dashboard overview and
		// auth-files) whenever CPA's cooldown reset succeeded, even if local
		// evidence cleanup fails.
		h.publishStateSync("management-auth-files", "management-quota")
	}
	h.recordAutomaticCooldownClear(authIndex, "capacity_restored", clearErr, evidenceErr)
	if clearErr != nil || evidenceErr != nil {
		h.logCooldownClearFailure("quota restored but CPA cooldown release failed", authIndex, 0, clearErr, evidenceErr)
		return
	}
	// The reading carried the prior cooldown forward; the response must show what it is now.
	reading.ActiveCooldown = nil
	reading.ModelCooldowns = nil
	quota.EvaluateStatusAndRecommendation(reading, svc.Now().UnixMilli())
	if h.logger != nil {
		h.logger.Info("CPA cooldown cleared after quota restored", "auth_index", authIndex, "status", reading.Status)
	}
}

// recordQuotaReadAttempt stores what a read produced for the console's next question about it.
//
// Best effort in the way the observation write is not: the read already happened upstream, and a
// storage failure must not turn a successful refresh into an error reply. It is logged, because
// a page silently showing an older attempt is exactly the confusion this record exists to end.
func (h *Handler) recordQuotaReadAttempt(ctx context.Context, file management.AuthFile, attemptedAtMS int64, reading *quota.NormalizedQuota, readErr error) {
	index := strings.TrimSpace(file.AuthIndex)
	// A disabled credential is never read upstream: its reading is the operator's own decision,
	// and recording an attempt would invent a try the console never made.
	if h.repo == nil || index == "" || file.Disabled {
		return
	}
	isUsable, reason := quota.ReadOutcome(reading, readErr)
	attempt := repository.QuotaRefreshAttemptRecord{
		AuthIndex:     index,
		AttemptedAtMS: attemptedAtMS,
		Outcome:       repository.QuotaRefreshAttemptSucceeded,
		Error:         reason,
	}
	if !isUsable {
		attempt.Outcome = repository.QuotaRefreshAttemptFailed
	}
	if err := h.repo.SaveQuotaRefreshAttempt(ctx, attempt); err != nil && h.logger != nil {
		h.logger.Warn("quota read attempt could not be recorded", "auth_index", index, "error", err)
	}
}

// lastQuotaAttempts reads the recorded attempts for the credentials a response describes.
func (h *Handler) lastQuotaAttempts(ctx context.Context, authIndexes []string) map[string]repository.QuotaRefreshAttemptRecord {
	attempts, _ := h.lastQuotaAttemptsWithStatus(ctx, authIndexes)
	return attempts
}

func (h *Handler) lastQuotaAttemptsWithStatus(ctx context.Context, authIndexes []string) (map[string]repository.QuotaRefreshAttemptRecord, bool) {
	if h.repo == nil || len(authIndexes) == 0 {
		return nil, true
	}
	attempts, err := h.repo.GetQuotaRefreshAttempts(ctx, authIndexes)
	if err != nil {
		if h.logger != nil {
			h.logger.Warn("quota refresh attempts unavailable", "error", err)
		}
		return nil, false
	}
	return attempts, true
}

// quotaAttemptOf turns a stored attempt into the domain fact the status derivation reads.
func quotaAttemptOf(record repository.QuotaRefreshAttemptRecord) *quota.ReadAttempt {
	if record.AttemptedAtMS == 0 {
		return nil
	}
	return &quota.ReadAttempt{
		AttemptedAtMS: record.AttemptedAtMS,
		IsFailed:      record.Outcome == repository.QuotaRefreshAttemptFailed,
		Failure:       record.Error,
	}
}

// quotaAttemptDTO is the same attempt as the console reads it, absent when nobody has tried.
func quotaAttemptDTO(attempt *quota.ReadAttempt) *QuotaRefreshAttemptDTO {
	if attempt == nil {
		return nil
	}
	outcome := repository.QuotaRefreshAttemptSucceeded
	if attempt.IsFailed {
		outcome = repository.QuotaRefreshAttemptFailed
	}
	return &QuotaRefreshAttemptDTO{AttemptedAtMS: attempt.AttemptedAtMS, Outcome: outcome, Error: attempt.Failure}
}

// @Summary Refresh credential quota
// @Description Refresh quota observations for one auth_index or up to 10 auth_indexes (supports SSE when Accept includes text/event-stream).
// @Tags Quota
// @Accept json
// @Produce json,text/event-stream
// @Security CookieAuth
// @Param body body refreshQuotaRequest true "Single or batch auth_index selection"
// @Success 200 {object} QuotaRefreshResponseDTO
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 404 {object} ErrorResponseDTO
// @Failure 413 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Router /v1/management/quota/refresh [post]
func (h *Handler) refreshCredentialQuota(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	var req refreshQuotaRequest
	if err := decodeManagementJSON(writer, request, 32*1024, &req); err != nil {
		return
	}

	client, ok := h.managementClientOrError(writer, request)
	if !ok {
		return
	}

	ctx := request.Context()
	// Manual quota refreshes persist owner-fingerprinted observations (e.g.
	// Claude reads dispatched by auth_index), so always confirm live CPA
	// credential identity instead of reusing the short-TTL list cache.
	filesResp, err := client.AuthFiles(management.WithFreshAuthFiles(ctx))
	if err != nil {
		writeCPAFacadeError(writer, err)
		return
	}

	audit := func(action, targetType, targetID, result string, details map[string]any) error {
		return h.recordAudit(request, action, targetType, targetID, result, details)
	}

	fileMap := make(map[string]management.AuthFile, len(filesResp.Files))
	for _, f := range filesResp.Files {
		if idx := strings.TrimSpace(f.AuthIndex); idx != "" {
			fileMap[idx] = f
		}
	}

	targetIndex := strings.TrimSpace(req.AuthIndex)
	if targetIndex != "" {
		file, exists := fileMap[targetIndex]
		if !exists {
			writeError(writer, http.StatusNotFound, fmt.Sprintf("credential with auth_index %q not found", targetIndex))
			return
		}

		route := h.resolvePluginQuotaRoute(ctx, client.Plugins, file)
		isCredentialRead := isCredentialQuotaReadForRoute(file, &route)
		if err := auditQuotaCredentialReadForRoute(file, &route, audit); err != nil {
			writeAuditFailure(writer, "quota refresh attempt could not be audited")
			return
		}
		prior := h.loadPriorNormalizedQuota(ctx, file)
		svc := h.newQuotaService(client)
		refreshed, attemptedAtMS, err := h.refreshQuotaReadingWithAttemptAndRoute(ctx, svc, file, prior, &route)
		if err != nil {
			if isCredentialRead {
				if auditErr := h.recordAudit(request, "quota.refresh", "quota", targetIndex, "failure", nil); auditErr != nil {
					writeAuditFailure(writer, "quota refresh outcome could not be audited")
					return
				}
			}
			writeError(writer, http.StatusBadGateway, fmt.Sprintf("refresh quota failed: %v", err))
			return
		}

		outcome := "success"
		if isCredentialRead && refreshed.Error != "" {
			outcome = "failure"
		}
		// Credential-read outcomes fail closed: withhold the reading and defer
		// post-read side effects when the outcome audit cannot be persisted.
		if auditErr := h.recordAudit(request, "quota.refresh", "quota", targetIndex, outcome, map[string]any{
			"status": refreshed.Status,
		}); auditErr != nil && isCredentialRead {
			writeAuditFailure(writer, "quota refresh outcome could not be audited")
			return
		}
		if persistErr := h.commitQuotaReadAfterAuditForRoute(ctx, svc, file, refreshed, attemptedAtMS, &route); persistErr != nil {
			h.recordQuotaReadAttempt(ctx, file, attemptedAtMS, nil, errQuotaSnapshotPersistFailed)
			h.invalidateReadCachesForScopes("management-quota")
			h.publishStateSync("management-quota")
			writeErrorCode(writer, http.StatusInternalServerError, quotaSnapshotPersistFailedCode, "quota snapshot could not be saved")
			return
		}
		if !h.cfg.IsDemoMode && h.evaluateAutoPauseForReading(ctx, file, refreshed, "manual_refresh") {
			refreshed.Disabled = true
		}
		h.attachQuotaCapacity(ctx, refreshed, h.now().UnixMilli())
		h.publishStateSync("management-quota")

		writeJSON(writer, http.StatusOK, QuotaSingleRefreshResponseDTO{
			Status: "ok",
			Quota:  refreshed,
		})
		return
	}

	// Deduplicate before auditing or exchanging keys: repeated selections must
	// not perform the same credential-bearing observation more than once.
	targetIndexes := make([]string, 0, len(req.AuthIndexes))
	seenIndexes := make(map[string]bool, len(req.AuthIndexes))
	for _, value := range req.AuthIndexes {
		authIndex := strings.TrimSpace(value)
		if authIndex != "" && !seenIndexes[authIndex] {
			seenIndexes[authIndex] = true
			targetIndexes = append(targetIndexes, authIndex)
		}
	}
	if len(targetIndexes) == 0 {
		writeError(writer, http.StatusBadRequest, "auth_index or auth_indexes is required")
		return
	}
	if len(targetIndexes) > 10 {
		targetIndexes = targetIndexes[:10]
	}

	listPlugins := cachedPluginListFunc(func(callCtx context.Context) ([]management.PluginItem, error) {
		return h.readCachedRawPlugins(callCtx, client)
	})
	routesByIndex := make(map[string]quota.PluginQuotaRoute, len(targetIndexes))
	for _, targetIndex := range targetIndexes {
		cleanIdx := strings.TrimSpace(targetIndex)
		if file, exists := fileMap[cleanIdx]; exists {
			route := h.resolvePluginQuotaRoute(ctx, listPlugins, file)
			routesByIndex[cleanIdx] = route
			if err := auditQuotaCredentialReadForRoute(file, &route, audit); err != nil {
				writeAuditFailure(writer, "quota refresh attempt could not be audited")
				return
			}
		}
	}
	svc := h.newQuotaService(client)
	type batchQuotaReading struct {
		file            management.AuthFile
		route           quota.PluginQuotaRoute
		prior           *quota.NormalizedQuota
		priorSuppressed bool
		quota           *quota.NormalizedQuota
		attemptedAtMS   int64
		err             error
		wasDisabled     bool
	}
	readings := make(chan batchQuotaReading)
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)

	for _, idx := range targetIndexes {
		cleanIdx := strings.TrimSpace(idx)
		file, exists := fileMap[cleanIdx]
		if !exists {
			continue
		}
		resolvedRoute := routesByIndex[cleanIdx]
		wg.Add(1)
		go func(f management.AuthFile, route quota.PluginQuotaRoute) {
			defer wg.Done()
			if h.holdsCallerSlot(f) {
				sem <- struct{}{}
				defer func() { <-sem }()
			}

			wasDisabled := f.Disabled
			prior := h.loadPriorNormalizedQuota(ctx, f)
			priorSuppressed := false
			if gate := h.quotaReadGates.forFile(f); gate != nil && gate.shouldSuppressPrior(strings.TrimSpace(f.AuthIndex), f, prior) {
				priorSuppressed = true
			}
			refreshed, attemptedAtMS, rErr := h.refreshQuotaReadingWithAttemptAndRoute(ctx, svc, f, prior, &route)
			readings <- batchQuotaReading{
				file:            f,
				route:           route,
				prior:           prior,
				priorSuppressed: priorSuppressed,
				quota:           refreshed,
				attemptedAtMS:   attemptedAtMS,
				err:             rErr,
				wasDisabled:     wasDisabled,
			}
		}(file, resolvedRoute)
	}
	go func() {
		wg.Wait()
		close(readings)
	}()

	// A batch is as slow as its slowest provider, and a gated one reads one credential at a time.
	// A caller that accepts an event stream gets each reading the moment it lands, so the console
	// can settle that credential while the rest are still being read; every other caller keeps the
	// one JSON answer in request order.
	if !strings.Contains(request.Header.Get("Accept"), "text/event-stream") {
		byIndex := make(map[string]*quota.NormalizedQuota, len(targetIndexes))
		auditFailed := false
		for entry := range readings {
			emit, err := h.finishBatchReading(request, svc, entry.file, &entry.route, entry.prior, entry.priorSuppressed, entry.quota, entry.attemptedAtMS, entry.err, entry.wasDisabled)
			if err != nil {
				auditFailed = true
				continue
			}
			if !emit {
				continue
			}
			byIndex[entry.quota.AuthIndex] = entry.quota
		}
		if len(byIndex) > 0 {
			h.publishStateSync("management-quota")
		}
		if auditFailed {
			writeAuditFailure(writer, "quota refresh outcome could not be audited")
			return
		}
		out := make([]*quota.NormalizedQuota, 0, len(byIndex))
		for _, idx := range targetIndexes {
			if r, ok := byIndex[strings.TrimSpace(idx)]; ok {
				out = append(out, r)
			}
		}
		writeJSON(writer, http.StatusOK, QuotaBatchRefreshResponseDTO{Status: "ok", Quotas: out, Total: len(out)})
		return
	}

	// The stream is one `quota` frame per reading, then `done` with the count; a stream that ends
	// without `done` was cut.
	controller := http.NewResponseController(writer)
	writer.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	writer.Header().Set("X-Accel-Buffering", "no")
	writer.WriteHeader(http.StatusOK)
	isWritable := controller.Flush() == nil
	writeFrame := func(event string, value any) {
		if !isWritable {
			return
		}
		payload, err := json.Marshal(value)
		if err != nil {
			return
		}
		// The server's write timeout counts from the request; a batch that outlives it is still alive.
		_ = controller.SetWriteDeadline(time.Now().Add(quotaRefreshStreamWriteDeadline))
		if _, err := fmt.Fprintf(writer, "event: %s\ndata: %s\n\n", event, payload); err != nil {
			isWritable = false
			return
		}
		isWritable = controller.Flush() == nil
	}

	// Drained to the end even after the client has gone, so no read is left blocked on the channel.
	total := 0
	auditFailed := false
	for entry := range readings {
		emit, err := h.finishBatchReading(request, svc, entry.file, &entry.route, entry.prior, entry.priorSuppressed, entry.quota, entry.attemptedAtMS, entry.err, entry.wasDisabled)
		if err != nil {
			auditFailed = true
			continue
		}
		if !emit {
			continue
		}
		total++
		writeFrame("quota", entry.quota)
	}
	if total > 0 {
		h.publishStateSync("management-quota")
	}
	if auditFailed {
		// Withhold `done` and report the audit failure so SSE callers treat
		// the withheld credential reading as failed rather than complete.
		writeFrame("error", map[string]any{
			"error": "quota refresh outcome could not be audited",
			"code":  auditWriteFailedCode,
		})
		return
	}
	writeFrame("done", map[string]any{"status": "ok", "total": total})
}

// A capability invocation or warmup task audit identifies the operation. Each
// credential download also needs its own admission record before contacting CPA.
func auditQuotaCredentialReadForRoute(file management.AuthFile, route *quota.PluginQuotaRoute, audit providerAudit) error {
	action := quotaCredentialActionForRoute(file, route)
	if action == "" || file.Disabled {
		return nil
	}
	provider := quota.DetectProvider(file.Type, file.Provider)
	return audit("quota.refresh", "quota", strings.TrimSpace(file.AuthIndex), "attempt", map[string]any{
		"provider": provider, "upstream_action": action,
	})
}

func (h *Handler) auditQuotaReadWithoutRequest(ctx context.Context, file management.AuthFile, source string) error {
	return h.auditQuotaReadWithoutRequestForRoute(ctx, file, nil, source)
}

func (h *Handler) auditQuotaReadWithoutRequestForRoute(ctx context.Context, file management.AuthFile, route *quota.PluginQuotaRoute, source string) error {
	return auditQuotaCredentialReadForRoute(file, route, func(action, targetType, targetID, result string, details map[string]any) error {
		details["source"] = source
		return h.recordBackgroundAuditStrict(ctx, action, targetType, targetID, result, details)
	})
}

func (h *Handler) recordQuotaReadOutcomeWithoutRequest(ctx context.Context, file management.AuthFile, source string, reading *quota.NormalizedQuota, readErr error) error {
	return h.recordQuotaReadOutcomeWithoutRequestForRoute(ctx, file, nil, source, reading, readErr)
}

func (h *Handler) recordQuotaReadOutcomeWithoutRequestForRoute(ctx context.Context, file management.AuthFile, route *quota.PluginQuotaRoute, source string, reading *quota.NormalizedQuota, readErr error) error {
	action := quotaCredentialActionForRoute(file, route)
	if action == "" || file.Disabled {
		return nil
	}
	provider := quota.DetectProvider(file.Type, file.Provider)
	outcome := "success"
	details := map[string]any{
		"provider":        provider,
		"upstream_action": action,
		"source":          source,
	}
	if readErr != nil || reading == nil || reading.Error != "" {
		outcome = "failure"
	}
	if reading != nil && reading.Status != "" {
		details["status"] = reading.Status
	}
	// The upstream read already executed; detach from caller cancellation so
	// the outcome audit still lands within the bounded write timeout.
	return h.recordBackgroundAuditStrict(context.WithoutCancel(ctx), "quota.refresh", "quota", strings.TrimSpace(file.AuthIndex), outcome, details)
}

func quotaCredentialAction(provider string) string {
	switch provider {
	case "meta":
		return "key_exchange"
	case "copilot":
		return "quota_read"
	default:
		return ""
	}
}

func quotaCredentialActionForFile(file management.AuthFile) string {
	if quota.IsPluginQuotaFile(file) {
		return ""
	}
	return quotaCredentialAction(quota.DetectProvider(file.Type, file.Provider))
}

func quotaCredentialActionForRoute(file management.AuthFile, route *quota.PluginQuotaRoute) string {
	if route != nil {
		if route.IsPlugin {
			return ""
		}
		return quotaCredentialAction(quota.DetectProvider(file.Type, file.Provider))
	}
	return quotaCredentialActionForFile(file)
}

func isCredentialQuotaReadForRoute(file management.AuthFile, route *quota.PluginQuotaRoute) bool {
	return !file.Disabled && quotaCredentialActionForRoute(file, route) != ""
}

// snapshotMatchesFile reports whether a stored quota snapshot belongs to the live
// credential currently occupying file.AuthIndex. Legacy snapshots without an
// owner fingerprint remain readable only when their provider still matches.
func snapshotMatchesFile(file management.AuthFile, snapshot repository.QuotaSnapshotRecord) bool {
	if snapProvider := strings.TrimSpace(snapshot.Provider); snapProvider != "" {
		if snapProvider != quota.DetectProvider(file.Type, file.Provider) {
			return false
		}
	}
	if snapshot.OwnerFingerprint != "" {
		if liveOwner := headerCredentialIdentity(file); liveOwner != "" && snapshot.OwnerFingerprint != liveOwner {
			return false
		}
	}
	return true
}

// finishBatchReading audits credential downloads fail-closed before applying
// post-read side effects, persisting, or returning a reading.
func (h *Handler) finishBatchReading(request *http.Request, svc *quota.Service, file management.AuthFile, route *quota.PluginQuotaRoute, prior *quota.NormalizedQuota, priorSuppressed bool, r *quota.NormalizedQuota, attemptedAtMS int64, readErr error, wasDisabled bool) (bool, error) {
	isCredentialRead := !wasDisabled && quotaCredentialActionForRoute(file, route) != ""
	if readErr != nil || r == nil {
		if isCredentialRead {
			if err := h.recordAudit(request, "quota.refresh", "quota", strings.TrimSpace(file.AuthIndex), "failure", nil); err != nil {
				return false, err
			}
		}
		return false, nil
	}
	if isCredentialRead {
		outcome := "success"
		if r.Error != "" {
			outcome = "failure"
		}
		if err := h.recordAudit(request, "quota.refresh", "quota", r.AuthIndex, outcome, map[string]any{"status": r.Status}); err != nil {
			return false, err
		}
	}
	ctx := request.Context()
	if persistErr := h.commitQuotaReadAfterAuditForRoute(ctx, svc, file, r, attemptedAtMS, route); persistErr != nil {
		h.recordQuotaReadAttempt(ctx, file, attemptedAtMS, nil, errQuotaSnapshotPersistFailed)
		h.invalidateReadCachesForScopes("management-quota")
		fallbackPrior := prior
		if priorSuppressed {
			fallbackPrior = nil
		} else if gate := h.quotaReadGates.forFile(file); gate != nil && gate.shouldSuppressPrior(strings.TrimSpace(file.AuthIndex), file, fallbackPrior) {
			fallbackPrior = nil
		}
		applyQuotaPersistFailure(r, fallbackPrior, h.now().UnixMilli())
		h.attachQuotaCapacity(ctx, r, h.now().UnixMilli())
		return true, nil
	}
	if !h.cfg.IsDemoMode && h.evaluateAutoPauseForReading(ctx, file, r, "manual_refresh") {
		r.Disabled = true
	}
	h.attachQuotaCapacity(ctx, r, h.now().UnixMilli())
	return true, nil
}

func (h *Handler) loadPriorNormalizedQuota(ctx context.Context, file management.AuthFile) *quota.NormalizedQuota {
	authIndex := strings.TrimSpace(file.AuthIndex)
	if h.repo == nil || authIndex == "" {
		return nil
	}
	snapshots, err := h.repo.GetLatestQuotaSnapshots(ctx, []string{authIndex})
	if err != nil {
		return nil
	}
	snapshot, ok := snapshots[authIndex]
	if !ok || !snapshotMatchesFile(file, snapshot) {
		return nil
	}
	q := normalizedQuotaFromSnapshot(authIndex, snapshot)
	if q != nil && q.Provider == "claude" {
		q.ResetGrantsError = h.quotaReadGates.claudeResetGrantsErrorForFile(file)
	}
	return q
}

// normalizedQuotaFromSnapshot rebuilds the prior reading a refresh starts from.
func normalizedQuotaFromSnapshot(authIndex string, snapshot repository.QuotaSnapshotRecord) *quota.NormalizedQuota {
	q := &quota.NormalizedQuota{
		AuthIndex:    authIndex,
		Provider:     snapshot.Provider,
		Status:       snapshot.Status,
		ObservedAtMS: snapshot.ObservedAtMS,
	}
	if plan := planFromSnapshot(snapshot); plan != nil {
		q.Plan = plan
	}
	if snapshot.WindowsJSON != "" {
		var windows []quota.QuotaWindow
		if err := json.Unmarshal([]byte(snapshot.WindowsJSON), &windows); err == nil {
			q.Windows = windows
		}
	}
	if snapshot.ResetCreditsJSON != "" {
		var credits quota.CodexResetCreditsInfo
		if err := json.Unmarshal([]byte(snapshot.ResetCreditsJSON), &credits); err == nil {
			q.ResetCredits = &credits
		}
	}
	if snapshot.ResetGrantsJSON != "" {
		var grants []quota.ClaudeResetGrant
		if err := json.Unmarshal([]byte(snapshot.ResetGrantsJSON), &grants); err == nil {
			q.ResetGrants = grants
			q.ResetGrantsObserved = true
		}
	}
	if snapshot.WarmupJSON != "" {
		var observation warmup.Observation
		if json.Unmarshal([]byte(snapshot.WarmupJSON), &observation) == nil {
			q.WarmupEvidence = &observation
		}
	}
	return q
}

func quotaSnapshotRecordOf(q *quota.NormalizedQuota) repository.QuotaSnapshotRecord {
	windows := append([]quota.QuotaWindow(nil), q.Windows...)
	for i := range windows {
		window := &windows[i]
		window.Usage, window.Capacity, window.CapacityUnavailable = nil, nil, ""
	}
	q.Windows = windows
	winJSON := "[]"
	if len(q.Windows) > 0 {
		if b, err := json.Marshal(windows); err == nil {
			winJSON = string(b)
		}
	}
	creditsJSON := ""
	if q.ResetCredits != nil {
		if b, err := json.Marshal(q.ResetCredits); err == nil {
			creditsJSON = string(b)
		}
	}
	grantsJSON := ""
	if len(q.ResetGrants) > 0 {
		if b, err := json.Marshal(q.ResetGrants); err == nil {
			grantsJSON = string(b)
		}
	} else if q.ResetGrantsObserved {
		// Persist an explicit empty array so restarts keep distinguishing a confirmed
		// zero-grants read ("[]") from an unobserved or failed initial grants read ("").
		grantsJSON = "[]"
	}
	planType := ""
	planTier := ""
	planJSON := ""
	if q.Plan != nil {
		planType = q.Plan.PlanType
		planTier = q.Plan.Tier
		if b, err := json.Marshal(q.Plan); err == nil {
			planJSON = string(b)
		}
	}
	warmupJSON := ""
	if q.WarmupEvidence != nil {
		if raw, err := json.Marshal(q.WarmupEvidence); err == nil {
			warmupJSON = string(raw)
		}
	}
	return repository.QuotaSnapshotRecord{
		WarmupJSON:       warmupJSON,
		AuthIndex:        q.AuthIndex,
		Provider:         q.Provider,
		Status:           q.Status,
		PlanType:         planType,
		PlanTier:         planTier,
		PlanJSON:         planJSON,
		WindowsJSON:      winJSON,
		ResetCreditsJSON: creditsJSON,
		ResetGrantsJSON:  grantsJSON,
		ObservedAtMS:     q.ObservedAtMS,
	}
}

func (h *Handler) persistNormalizedQuotaSnapshot(ctx context.Context, q *quota.NormalizedQuota) error {
	if h.repo == nil || q == nil || q.Disabled {
		return nil
	}
	// Only a usable reading becomes an observation: a failed or stale read leaves the last good
	// one in place, and the attempt beside it carries the failure.
	if isUsable, _ := quota.ReadOutcome(q, nil); !isUsable {
		return nil
	}
	err := h.repo.SaveQuotaSnapshot(ctx, quotaSnapshotRecordOf(q))
	if err == nil {
		h.quotaAutoPause.recordAcceptedEvidence(q.AuthIndex, q.ObservedAtMS)
	}
	return err
}

func (h *Handler) persistNormalizedQuotaSnapshotForFile(ctx context.Context, file management.AuthFile, q *quota.NormalizedQuota) error {
	if h.repo == nil || q == nil || q.Disabled {
		return nil
	}
	if isUsable, _ := quota.ReadOutcome(q, nil); !isUsable {
		return nil
	}
	rec := quotaSnapshotRecordOf(q)
	rec.OwnerFingerprint = headerCredentialIdentity(file)
	err := h.repo.SaveQuotaSnapshot(ctx, rec)
	if err != nil {
		if h.logger != nil {
			h.logger.Warn("persist quota snapshot failed",
				"auth_index", q.AuthIndex,
				"provider", q.Provider,
				"error", err.Error(),
			)
		}
		return err
	}
	h.quotaAutoPause.recordAcceptedEvidence(q.AuthIndex, q.ObservedAtMS)
	h.quotaAutoPause.recordHeaderIdentity(file)
	h.invalidateReadCachesForScopes("management-quota")
	return nil
}

func (h *Handler) persistNormalizedQuotaSnapshotIfLatestForFile(ctx context.Context, file management.AuthFile, q *quota.NormalizedQuota, expectedLatestID string) (bool, error) {
	if h.repo == nil || q == nil || q.Disabled {
		return false, nil
	}
	if isUsable, _ := quota.ReadOutcome(q, nil); !isUsable {
		return false, nil
	}
	rec := quotaSnapshotRecordOf(q)
	rec.OwnerFingerprint = headerCredentialIdentity(file)
	saved, err := h.repo.SaveQuotaSnapshotIfLatest(ctx, rec, expectedLatestID)
	if err == nil && saved {
		h.quotaAutoPause.recordAcceptedEvidence(q.AuthIndex, q.ObservedAtMS)
		h.quotaAutoPause.recordHeaderIdentity(file)
	}
	return saved, err
}

// planFromSnapshot rebuilds the full normalized plan (including subscription
// expiry and extra usage) from the persisted plan payload, falling back to the
// legacy plan_type/plan_tier columns for snapshots written before plan_json.
func planFromSnapshot(snapshot repository.QuotaSnapshotRecord) *quota.QuotaPlan {
	if snapshot.PlanJSON != "" {
		var plan quota.QuotaPlan
		if err := json.Unmarshal([]byte(snapshot.PlanJSON), &plan); err == nil && plan.PlanType != "" {
			return &plan
		}
	}
	if snapshot.PlanType != "" {
		return &quota.QuotaPlan{
			PlanType:  snapshot.PlanType,
			PlanLabel: snapshot.PlanType,
			Tier:      snapshot.PlanTier,
		}
	}
	return nil
}

type quotaActionRequest struct {
	AuthIndex string `json:"auth_index"`
}

type quotaRedeemCreditRequest struct {
	AuthIndex string `json:"auth_index"`
	CreditID  string `json:"credit_id,omitempty"`
}

func (h *Handler) clearCredentialCooldownWithAction(writer http.ResponseWriter, request *http.Request, action string) {
	writer.Header().Set("Cache-Control", "no-store")
	var req quotaActionRequest
	if err := decodeManagementJSON(writer, request, 8*1024, &req); err != nil {
		return
	}

	authIndex := strings.TrimSpace(req.AuthIndex)
	if authIndex == "" {
		writeError(writer, http.StatusBadRequest, "auth_index is required")
		return
	}

	client, ok := h.managementClientOrError(writer, request)
	if !ok {
		return
	}

	if err := h.providerWrites.acquire(request.Context()); err != nil {
		writeProviderWriteError(writer, err)
		return
	}
	defer h.providerWrites.release()
	if err := h.flushCoordinatorUnderProviderGate(request.Context()); err != nil {
		writeCPAFacadeError(writer, err)
		return
	}
	result, err := h.clearQuotaCooldown(request.Context(), client, authIndex, action, func(action, targetType, targetID, result string, details map[string]any) error {
		return h.recordAudit(request, action, targetType, targetID, result, details)
	})
	if err != nil {
		writeProviderWriteError(writer, err)
		return
	}
	h.invalidateCoordinator("management-auth-files", "management-quota")
	writeJSON(writer, 200, result)
}

// @Summary Clear credential cooldown
// @Description Clear active gateway cooldown and local cooldown evidence for a credential auth_index.
// @Tags Quota
// @Accept json
// @Produce json
// @Security CookieAuth
// @Param body body quotaActionRequest true "Credential auth_index"
// @Success 200 {object} QuotaCooldownClearResponseDTO
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 404 {object} ErrorResponseDTO
// @Failure 413 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/management/quota/clear-cooldown [post]
func (h *Handler) clearCredentialCooldown(writer http.ResponseWriter, request *http.Request) {
	h.clearCredentialCooldownWithAction(writer, request, "quota.clear_cooldown")
}

// @Summary Reset credential quota state
// @Description Reset gateway quota cooldown state for a credential auth_index.
// @Tags Quota
// @Accept json
// @Produce json
// @Security CookieAuth
// @Param body body quotaActionRequest true "Credential auth_index"
// @Success 200 {object} QuotaCooldownClearResponseDTO
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 404 {object} ErrorResponseDTO
// @Failure 413 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/management/quota/reset [post]
func (h *Handler) resetCredentialQuota(writer http.ResponseWriter, request *http.Request) {
	h.clearCredentialCooldownWithAction(writer, request, "quota.reset")
}

// @Summary Redeem Codex rate-limit reset credit
// @Description Redeem a specific or earliest-expiring Codex quota reset credit, clear gateway cooldown, and refresh the credential quota reading.
// @Tags Quota
// @Accept json
// @Produce json
// @Security CookieAuth
// @Param body body quotaRedeemCreditRequest true "Codex credential auth_index and optional credit_id"
// @Success 200 {object} QuotaRedeemCreditResponseDTO
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 404 {object} ErrorResponseDTO
// @Failure 409 {object} ErrorResponseDTO
// @Failure 413 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/management/quota/redeem-credit [post]
func (h *Handler) redeemCodexResetCredit(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	var req quotaRedeemCreditRequest
	if err := decodeManagementJSON(writer, request, 8*1024, &req); err != nil {
		return
	}

	authIndex := strings.TrimSpace(req.AuthIndex)
	if authIndex == "" {
		writeError(writer, http.StatusBadRequest, "auth_index is required")
		return
	}

	client, ok := h.managementClientOrError(writer, request)
	if !ok {
		return
	}

	if err := h.providerWrites.acquire(request.Context()); err != nil {
		writeProviderWriteError(writer, err)
		return
	}
	defer h.providerWrites.release()
	if err := h.flushCoordinatorUnderProviderGate(request.Context()); err != nil {
		writeCPAFacadeError(writer, err)
		return
	}
	result, err := h.redeemQuotaCredit(request.Context(), client, authIndex, strings.TrimSpace(req.CreditID), func(action, targetType, targetID, result string, details map[string]any) error {
		return h.recordAudit(request, action, targetType, targetID, result, details)
	})
	if err != nil {
		writeProviderWriteError(writer, err)
		return
	}
	h.invalidateCoordinator("management-auth-files", "management-quota")
	writeJSON(writer, 200, result)
}

func (h *Handler) latestErrorEventID(ctx context.Context) (int64, bool) {
	if h.repo == nil {
		return 0, false
	}
	maxID, err := h.repo.LatestErrorEventID(ctx)
	if err != nil {
		if h.logger != nil {
			h.logger.Warn("failed to read error_events watermark before CPA auth-files fetch", "error", err)
		}
		return 0, false
	}
	return maxID, true
}

// reconcileCPACredentialCooldowns delegates live CPA auth-file cooldown reconciliation
// to internal/operations so HTTP projections never mutate repository evidence directly.
func (h *Handler) reconcileCPACredentialCooldowns(
	ctx context.Context,
	files []management.AuthFile,
	activeCooldowns map[string]repository.ActiveCooldownRecord,
	now time.Time,
	snapshotMaxEventID int64,
	hasSnapshotWatermark bool,
) {
	if !hasSnapshotWatermark || snapshotMaxEventID <= 0 {
		return
	}
	if err := h.operationsService().ReconcileCPACredentialCooldowns(ctx, files, activeCooldowns, now, snapshotMaxEventID); err != nil && h.logger != nil {
		h.logger.Warn("failed to release local cooldown evidence superseded by CPA state", "error", err)
	}
}

// @Summary Get credential quota detail
// @Description Return normalized quota windows, snapshot history, model quotas, and last refresh attempt for one credential. Reconciles stale local credential-scoped cooldown evidence up to the pre-read watermark when CPA affirmatively reports the credential available, without issuing a credential-wide CPA cooldown reset.
// @Tags Quota
// @Produce json
// @Security CookieAuth
// @Param authIndex path string true "Credential runtime auth_index"
// @Success 200 {object} CredentialQuotaDetailResponseDTO
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 404 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Router /v1/management/quota/{authIndex} [get]
func (h *Handler) getCredentialQuotaDetail(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	authIndex := strings.TrimSpace(chi.URLParam(request, "authIndex"))
	if authIndex == "" {
		writeError(writer, http.StatusBadRequest, "auth_index is required")
		return
	}

	client, ok := h.managementClientOrError(writer, request)
	if !ok {
		return
	}

	ctx := request.Context()
	authSnap, err := h.readCachedAuthFilesSnapshot(ctx, client)
	if err != nil {
		writeCPAFacadeError(writer, err)
		return
	}
	snapshotMaxEventID, hasSnapshotWatermark := authSnap.maxErrorEventID, authSnap.hasMaxErrorEvent

	var targetFile *management.AuthFile
	for _, f := range authSnap.files {
		if strings.TrimSpace(f.AuthIndex) == authIndex {
			targetFile = &f
			break
		}
	}
	if targetFile == nil {
		writeError(writer, http.StatusNotFound, fmt.Sprintf("credential %q not found", authIndex))
		return
	}

	nowMS := h.now().UnixMilli()
	stdProvider := quota.DetectProvider(targetFile.Type, targetFile.Provider)
	caps := quota.CapabilitiesForFile(*targetFile)

	normalized := quota.NormalizedQuota{
		AuthIndex:    authIndex,
		Name:         targetFile.Name,
		Type:         targetFile.Type,
		Provider:     stdProvider,
		Disabled:     targetFile.Disabled,
		ObservedAtMS: nowMS,
		Capabilities: caps,
		Windows:      []quota.QuotaWindow{},
	}
	// Whether an observation exists at all is what a failure means here: beside a reading it is a
	// reason the previous numbers still stand, and without one it is the whole answer about the
	// credential. See quota.ApplyReadingHealth.
	hasStoredReading := false

	if h.repo != nil {
		cooldownKeys := h.modelCooldownKeyResolver(ctx, client, map[string]management.AuthFile{authIndex: *targetFile})
		if cooldowns, err := h.repo.BatchCorrelatedCooldowns(ctx, []string{authIndex}, nowMS); err == nil {
			h.reconcileCPACredentialCooldowns(ctx, authSnap.files, cooldowns, time.UnixMilli(nowMS), snapshotMaxEventID, hasSnapshotWatermark)
			if cooldown, ok := cooldowns[authIndex]; ok && cooldown.IsActive {
				normalized.ActiveCooldown = &quota.ActiveCooldown{
					IsActive:          true,
					Reason:            cooldown.Reason,
					RecoverAtMS:       cooldown.RecoverAtMS,
					RetryAfterSeconds: cooldown.RetryAfterSeconds,
					CorrelatedAtMS:    cooldown.CorrelatedAtMS,
					RetryAtMS:         cooldown.RetryAtMS,
					BackoffLevel:      cooldown.BackoffLevel,
				}
			}
		}
		if cooldowns, err := h.repo.BatchModelCooldowns(ctx, []string{authIndex}, nowMS, cooldownKeys); err == nil {
			normalized.ModelCooldowns = projectModelCooldowns(cooldowns[authIndex])
		}
		if snapshots, err := h.repo.GetLatestQuotaSnapshots(ctx, []string{authIndex}); err == nil {
			if snapshot, ok := snapshots[authIndex]; ok && snapshotMatchesFile(*targetFile, snapshot) {
				hasStoredReading = true
				normalized.ObservedAtMS = snapshot.ObservedAtMS
				// See buildQuotaOverview: an empty reading survives only through the stored status.
				normalized.Status = snapshot.Status
				if plan := planFromSnapshot(snapshot); plan != nil {
					normalized.Plan = plan
				}
				if snapshot.WindowsJSON != "" && snapshot.WindowsJSON != "[]" {
					var windows []quota.QuotaWindow
					if err := json.Unmarshal([]byte(snapshot.WindowsJSON), &windows); err == nil {
						normalized.Windows = windows
					}
				}
				if snapshot.ResetCreditsJSON != "" {
					var credits quota.CodexResetCreditsInfo
					if err := json.Unmarshal([]byte(snapshot.ResetCreditsJSON), &credits); err == nil {
						normalized.ResetCredits = &credits
					}
				}
				if snapshot.ResetGrantsJSON != "" {
					var grants []quota.ClaudeResetGrant
					if err := json.Unmarshal([]byte(snapshot.ResetGrantsJSON), &grants); err == nil {
						normalized.ResetGrants = grants
						normalized.ResetGrantsObserved = true
					}
				}
			}
		}
	}

	if !normalized.Disabled && normalized.Provider == "claude" {
		normalized.ResetGrantsError = h.quotaReadGates.claudeResetGrantsErrorForFile(*targetFile)
	}
	quota.RestorePluginQuotaAvailability(*targetFile, normalized.Windows, h.quotaSnapshotPlugins(ctx, client))
	quota.EvaluateStatusAndRecommendation(&normalized, nowMS)
	lastAttempts := h.lastQuotaAttempts(ctx, []string{authIndex})
	attempt := quotaAttemptOf(lastAttempts[authIndex])
	quota.ApplyReadingHealth(&normalized, attempt, hasStoredReading, nowMS)
	h.attachQuotaCapacity(ctx, &normalized, nowMS)

	var history []repository.QuotaSnapshotRecord
	var autoPause *QuotaAutoPauseDTO
	if h.repo != nil {
		if hist, err := h.repo.GetQuotaSnapshotHistory(ctx, authIndex, 20); err == nil {
			filtered := make([]repository.QuotaSnapshotRecord, 0, len(hist))
			for _, record := range hist {
				if snapshotMatchesFile(*targetFile, record) {
					filtered = append(filtered, record)
				}
			}
			history = filtered
		}
		if rec, err := h.repo.GetQuotaAutoPause(ctx, authIndex); err == nil && rec != nil {
			autoPause = projectQuotaAutoPauseDTO(*targetFile, *rec, true)
		}
	}

	response := CredentialQuotaDetailResponseDTO{
		Quota:       normalized,
		History:     projectQuotaSnapshotDTOs(history),
		ModelQuotas: projectModelQuotas(targetFile.ModelQuotas),
		LastRefresh: quotaAttemptDTO(attempt),
		AutoPause:   autoPause,
	}
	writeJSON(writer, http.StatusOK, response)
}

type quotaOverviewData struct {
	Summary  quota.QuotaOverviewSummary `json:"summary"`
	Quotas   []QuotaItemDTO             `json:"quotas"`
	Total    int                        `json:"total"`
	degraded bool
}

func (h *Handler) quotaSnapshotPlugins(ctx context.Context, client *management.Client) func() []management.PluginItem {
	return sync.OnceValue(func() []management.PluginItem {
		plugins, _ := h.readCachedRawPlugins(ctx, client)
		return plugins
	})
}

func (h *Handler) quotaOverviewCacheKey(client *management.Client) string {
	var analyticsRev uint64
	if h.repo != nil {
		analyticsRev = h.repo.AnalyticsRevision()
	}
	return h.readCacheStateKey(
		analyticsRev,
		h.readCaches.authFilesGen.Load(),
		h.readCaches.quotaGen.Load(),
		h.readCaches.pluginGen.Load(),
		client.AuthFilesCacheGen(),
	) + "|" + client.CacheScope()
}

func (h *Handler) buildQuotaOverview(ctx context.Context, client *management.Client) (quotaOverviewData, error) {
	loader := func(loadCtx context.Context) (quotaOverviewData, error) {
		return h.computeQuotaOverview(loadCtx, client)
	}
	if h.readCaches != nil && client != nil {
		key := h.quotaOverviewCacheKey(client)
		return h.readCaches.quotaOverview.GetOrLoad(ctx, key, h.readCacheTTL(1500*time.Millisecond), loader)
	}
	return loader(ctx)
}

func (h *Handler) computeQuotaOverview(ctx context.Context, client *management.Client) (quotaOverviewData, error) {
	authSnap, err := h.readCachedAuthFilesSnapshot(ctx, client)
	if err != nil {
		return quotaOverviewData{}, err
	}
	rawFiles := authSnap.files
	snapshotMaxEventID, hasSnapshotWatermark := authSnap.maxErrorEventID, authSnap.hasMaxErrorEvent

	authIndexes := make([]string, 0, len(rawFiles))
	fileMap := make(map[string]management.AuthFile)
	for _, file := range rawFiles {
		authIndex := strings.TrimSpace(file.AuthIndex)
		if authIndex == "" {
			continue
		}
		authIndexes = append(authIndexes, authIndex)
		fileMap[authIndex] = file
	}

	nowMS := h.now().UnixMilli()
	var latestSnapshots map[string]repository.QuotaSnapshotRecord
	var activeCooldowns map[string]repository.ActiveCooldownRecord
	var modelCooldowns map[string][]repository.ActiveCooldownRecord
	var activeAutoPauses map[string]repository.QuotaAutoPauseRecord
	var batchCycles map[string]map[string][]quota.CycleCalibration
	var hasBatchCycles bool
	var degraded bool

	if h.repo != nil && len(authIndexes) > 0 {
		// One alias read serves the whole fleet: it is what a stored cooldown spelling resolves to.
		cooldownKeys := h.modelCooldownKeyResolver(ctx, client, fileMap)
		if snapshots, err := h.repo.GetLatestQuotaSnapshots(ctx, authIndexes); err == nil {
			latestSnapshots = snapshots
		} else {
			degraded = true
		}
		if cooldowns, err := h.repo.BatchCorrelatedCooldowns(ctx, authIndexes, nowMS); err == nil {
			h.reconcileCPACredentialCooldowns(ctx, rawFiles, cooldowns, time.UnixMilli(nowMS), snapshotMaxEventID, hasSnapshotWatermark)
			activeCooldowns = cooldowns
		} else {
			degraded = true
		}
		if cooldowns, err := h.repo.BatchModelCooldowns(ctx, authIndexes, nowMS, cooldownKeys); err == nil {
			modelCooldowns = cooldowns
		} else {
			degraded = true
		}
		if pauses, err := h.repo.BatchActiveQuotaAutoPauses(ctx, authIndexes); err == nil {
			activeAutoPauses = pauses
		} else {
			degraded = true
		}
		if loadedCycles, err := h.repo.LoadCapacityCyclesBatch(ctx, authIndexes); err == nil {
			batchCycles = loadedCycles
			hasBatchCycles = true
		} else {
			if h.logger != nil {
				h.logger.Warn("quota capacity cycles unavailable for overview", "error", err.Error())
			}
			degraded = true
		}
	}
	// Every row is read against the last attempt, because a reading alone cannot say whether the
	// console's own refreshes are still working; see quota.ApplyReadingHealth.
	lastAttempts, attemptsOK := h.lastQuotaAttemptsWithStatus(ctx, authIndexes)
	if !attemptsOK {
		degraded = true
	}

	items := make([]QuotaItemDTO, 0, len(authIndexes))
	var soonestRecoveryMS *int64

	var healthyCount, warningCount, exhaustedCount, cooldownCount, attentionCount int
	plugins := h.quotaSnapshotPlugins(ctx, client)

	for _, authIndex := range authIndexes {
		file := fileMap[authIndex]
		stdProvider := quota.DetectProvider(file.Type, file.Provider)
		caps := quota.CapabilitiesForFile(file)

		normalized := quota.NormalizedQuota{
			AuthIndex:    authIndex,
			Name:         file.Name,
			Type:         file.Type,
			Provider:     stdProvider,
			Disabled:     file.Disabled,
			ObservedAtMS: nowMS,
			Capabilities: caps,
			Windows:      []quota.QuotaWindow{},
		}

		if file.Quota != nil {
			if signals, ok := file.Quota["signals"].(map[string]any); ok {
				rawSigs := make(map[string]string)
				for k, v := range signals {
					rawSigs[k] = fmt.Sprint(v)
				}
				normalized.RawSignals = rawSigs
			}
		}

		if cooldown, ok := activeCooldowns[authIndex]; ok && cooldown.IsActive {
			normalized.ActiveCooldown = &quota.ActiveCooldown{
				IsActive:          true,
				Reason:            cooldown.Reason,
				RecoverAtMS:       cooldown.RecoverAtMS,
				RetryAfterSeconds: cooldown.RetryAfterSeconds,
				CorrelatedAtMS:    cooldown.CorrelatedAtMS,
				RetryAtMS:         cooldown.RetryAtMS,
				BackoffLevel:      cooldown.BackoffLevel,
			}
			if cooldown.RecoverAtMS != nil && *cooldown.RecoverAtMS > nowMS {
				if soonestRecoveryMS == nil || *cooldown.RecoverAtMS < *soonestRecoveryMS {
					soonestRecoveryMS = cooldown.RecoverAtMS
				}
			}
		}

		normalized.ModelCooldowns = projectModelCooldowns(modelCooldowns[authIndex])
		for _, cooldown := range normalized.ModelCooldowns {
			at := cooldown.RecoverAtMS
			if cooldown.RetryAtMS != nil && (at == nil || *cooldown.RetryAtMS > *at) {
				at = cooldown.RetryAtMS
			}
			if at != nil && *at > nowMS && (soonestRecoveryMS == nil || *at < *soonestRecoveryMS) {
				soonestRecoveryMS = at
			}
		}

		hasStoredReading := false
		if snapshot, ok := latestSnapshots[authIndex]; ok && snapshotMatchesFile(file, snapshot) {
			hasStoredReading = true
			normalized.ObservedAtMS = snapshot.ObservedAtMS
			// The stored status is what the last read produced, and an empty reading is only
			// knowable from it: without it the evaluation below recomputes the credential as one
			// nobody has read, and the console asks for a repeat of a read that already happened.
			normalized.Status = snapshot.Status
			if plan := planFromSnapshot(snapshot); plan != nil {
				normalized.Plan = plan
			}
			if snapshot.WindowsJSON != "" && snapshot.WindowsJSON != "[]" {
				var windows []quota.QuotaWindow
				if err := json.Unmarshal([]byte(snapshot.WindowsJSON), &windows); err == nil {
					normalized.Windows = windows
					// Check windows for soonest recovery
					for _, w := range windows {
						if w.ResetAtMS != nil && *w.ResetAtMS > nowMS {
							if soonestRecoveryMS == nil || *w.ResetAtMS < *soonestRecoveryMS {
								soonestRecoveryMS = w.ResetAtMS
							}
						}
					}
				}
			}
			if snapshot.ResetCreditsJSON != "" {
				var credits quota.CodexResetCreditsInfo
				if err := json.Unmarshal([]byte(snapshot.ResetCreditsJSON), &credits); err == nil {
					normalized.ResetCredits = &credits
				}
			}
			if snapshot.ResetGrantsJSON != "" {
				var grants []quota.ClaudeResetGrant
				if err := json.Unmarshal([]byte(snapshot.ResetGrantsJSON), &grants); err == nil {
					normalized.ResetGrants = grants
					normalized.ResetGrantsObserved = true
				}
			}
		}

		if !normalized.Disabled && normalized.Provider == "claude" {
			normalized.ResetGrantsError = h.quotaReadGates.claudeResetGrantsErrorForFile(file)
		}
		quota.RestorePluginQuotaAvailability(file, normalized.Windows, plugins)
		quota.EvaluateStatusAndRecommendation(&normalized, nowMS)
		attempt := quotaAttemptOf(lastAttempts[authIndex])
		quota.ApplyReadingHealth(&normalized, attempt, hasStoredReading, nowMS)
		h.attachQuotaCapacityWithCycles(ctx, &normalized, nowMS, batchCycles[authIndex], hasBatchCycles)

		hasPartialCooldown := !normalized.Disabled && len(normalized.ModelCooldowns) > 0
		switch normalized.Status {
		case "healthy":
			if hasPartialCooldown {
				warningCount++
				attentionCount++
			} else {
				healthyCount++
			}
		case "idle", "unpublished":
			if hasPartialCooldown {
				warningCount++
				attentionCount++
			}
		case "warning":
			warningCount++
			attentionCount++
		case "exhausted":
			exhaustedCount++
			attentionCount++
		case "cooldown":
			cooldownCount++
			attentionCount++
		case "error":
			attentionCount++
		}

		pauseRec, hasPause := activeAutoPauses[authIndex]
		dto := QuotaItemDTO{
			NormalizedQuota: normalized,
			Quota:           projectQuota(file.Quota),
			ModelQuotas:     projectModelQuotas(file.ModelQuotas),
			LastRefresh:     quotaAttemptDTO(attempt),
			AutoPause:       projectQuotaAutoPauseDTO(file, pauseRec, hasPause),
		}
		if normalized.ActiveCooldown != nil && normalized.ActiveCooldown.IsActive {
			dto.QuotaExceeded = true
			dto.QuotaReason = normalized.ActiveCooldown.Reason
			dto.NextRecoverAtMS = normalized.ActiveCooldown.RecoverAtMS
			if normalized.ActiveCooldown.RetryAfterSeconds != nil {
				ms := *normalized.ActiveCooldown.RetryAfterSeconds * 1000
				dto.NextRetryAfterMS = &ms
			}
		} else if normalized.Status == "exhausted" {
			dto.QuotaExceeded = true
			dto.QuotaReason = "配额已耗尽"
		}

		items = append(items, dto)
	}

	summary := quota.QuotaOverviewSummary{
		TotalCredentials:  len(items),
		HealthyCount:      healthyCount,
		WarningCount:      warningCount,
		ExhaustedCount:    exhaustedCount,
		CooldownCount:     cooldownCount,
		AttentionCount:    attentionCount,
		SoonestRecoveryMS: soonestRecoveryMS,
	}

	return quotaOverviewData{Summary: summary, Quotas: items, Total: len(items), degraded: degraded}, nil
}
