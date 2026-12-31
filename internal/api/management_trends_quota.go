package api

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/quota"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
	"github.com/oh-my-cpa/oh-my-cpa/internal/security"
)

const (
	trendsQuotaNormal           = "normal"
	trendsQuotaLimitReached     = "limit_reached"
	trendsQuotaProjectedExhaust = "projected_exhaust"
	trendsQuotaUnderutilized    = "underutilized"
)

type TrendsQuotaSummaryDTO struct {
	ActiveCredentials       int  `json:"active_credentials"`
	IsMembershipUnknown     bool `json:"is_membership_unknown,omitempty"`
	ObservableWindows       int  `json:"observable_windows"`
	HealthyWindows          int  `json:"healthy_windows"`
	LimitReachedWindows     int  `json:"limit_reached_windows"`
	ProjectedExhaustWindows int  `json:"projected_exhaust_windows"`
	UnderutilizedWindows    int  `json:"underutilized_windows"`
}

type TrendsQuotaBucketDTO struct {
	StartMS      int64   `json:"start_ms"`
	EndMS        int64   `json:"end_ms"`
	UsedPercent  float64 `json:"used_percent"`
	DeltaPercent float64 `json:"delta_percent"`
	Requests     int64   `json:"requests"`
	NetTokens    int64   `json:"net_tokens"`
	TotalTokens  int64   `json:"total_tokens"`
	IsForecast   bool    `json:"is_forecast"`
}

type TrendsQuotaCycleHistoryDTO struct {
	CycleStartMS      int64   `json:"cycle_start_ms"`
	CycleResetMS      int64   `json:"cycle_reset_ms"`
	IsCurrent         bool    `json:"is_current"`
	UsedPercent       float64 `json:"used_percent"`
	ActualRequests    int64   `json:"actual_requests"`
	ActualNetTokens   int64   `json:"actual_net_tokens"`
	ActualTotalTokens int64   `json:"actual_total_tokens"`
	FullRequests      *int64  `json:"full_requests,omitempty"`
	FullNetTokens     *int64  `json:"full_net_tokens,omitempty"`
	FullTotalTokens   *int64  `json:"full_total_tokens,omitempty"`
	FullCostNanos     *int64  `json:"full_cost_nanos,omitempty"`
	IsApproximate     bool    `json:"is_approximate,omitempty"`
}

type TrendsQuotaWindowUsageDTO struct {
	FromMS         int64    `json:"from_ms"`
	ToMS           int64    `json:"to_ms"`
	Requests       int64    `json:"requests"`
	PricedRequests int64    `json:"priced_requests"`
	Tokens         int64    `json:"tokens"`
	PromptTokens   int64    `json:"prompt_tokens,omitempty"`
	CachedTokens   int64    `json:"cached_tokens,omitempty"`
	CacheRate      *float64 `json:"cache_rate,omitempty"`
	CostNanos      int64    `json:"cost_nanos"`
}

type TrendsQuotaWindowCapacityDTO struct {
	Basis                string   `json:"basis"`
	SampleRequests       int64    `json:"sample_requests"`
	SamplePricedRequests int64    `json:"sample_priced_requests,omitempty"`
	Requests             int64    `json:"requests"`
	Tokens               int64    `json:"tokens"`
	CostNanos            *int64   `json:"cost_nanos,omitempty"`
	CacheRate            *float64 `json:"cache_rate,omitempty"`
}

func trendsQuotaWindowUsageDTO(usage quota.WindowUsage) *TrendsQuotaWindowUsageDTO {
	return &TrendsQuotaWindowUsageDTO{
		FromMS:         usage.FromMS,
		ToMS:           usage.ToMS,
		Requests:       usage.Requests,
		PricedRequests: usage.PricedRequests,
		Tokens:         usage.Tokens,
		PromptTokens:   usage.PromptTokens,
		CachedTokens:   usage.CachedTokens,
		CacheRate:      usage.CacheRate,
		CostNanos:      usage.CostNanos,
	}
}

func trendsQuotaWindowCapacityDTO(capacity *quota.WindowCapacity) *TrendsQuotaWindowCapacityDTO {
	if capacity == nil {
		return nil
	}
	return &TrendsQuotaWindowCapacityDTO{
		Basis:                capacity.Basis,
		SampleRequests:       capacity.SampleRequests,
		SamplePricedRequests: capacity.SamplePricedRequests,
		Requests:             capacity.Requests,
		Tokens:               capacity.Tokens,
		CostNanos:            capacity.CostNanos,
		CacheRate:            capacity.CacheRate,
	}
}

type TrendsQuotaWindowDTO struct {
	WindowID              string                        `json:"window_id"`
	Label                 string                        `json:"label,omitempty"`
	Kind                  string                        `json:"kind,omitempty"`
	Scope                 string                        `json:"scope,omitempty"`
	Model                 string                        `json:"model,omitempty"`
	PeriodHours           *float64                      `json:"period_hours"`
	CycleStartMS          int64                         `json:"cycle_start_ms"`
	CycleResetMS          int64                         `json:"cycle_reset_ms"`
	UsedPercent           float64                       `json:"used_percent"`
	RemainingPercent      float64                       `json:"remaining_percent"`
	Status                string                        `json:"status" enums:"normal,limit_reached,projected_exhaust,underutilized"`
	ExhaustedAtMS         *int64                        `json:"exhausted_at_ms,omitempty"`
	ProjectedExhaustAtMS  *int64                        `json:"projected_exhaust_at_ms,omitempty"`
	ProjectedEndPercent   *float64                      `json:"projected_end_percent,omitempty"`
	BurnRatePerHour       *float64                      `json:"burn_rate_per_hour,omitempty"`
	CurrentRequests       int64                         `json:"current_requests"`
	CurrentNetTokens      int64                         `json:"current_net_tokens"`
	CurrentTotalTokens    int64                         `json:"current_total_tokens"`
	CurrentCostNanos      int64                         `json:"current_cost_nanos"`
	IsApproximate         bool                          `json:"is_approximate,omitempty"`
	IsPhysicalUnavailable bool                          `json:"is_physical_unavailable,omitempty"`
	CurrentUsage          *TrendsQuotaWindowUsageDTO    `json:"current_usage,omitempty"`
	Capacity              *TrendsQuotaWindowCapacityDTO `json:"capacity,omitempty"`
	CapacityUnavailable   string                        `json:"capacity_unavailable,omitempty"`
	Buckets               []TrendsQuotaBucketDTO        `json:"buckets"`
	Cycles                []TrendsQuotaCycleHistoryDTO  `json:"cycles"`
}

type TrendsQuotaCredentialDTO struct {
	AuthIndex     string                 `json:"auth_index"`
	Provider      string                 `json:"provider"`
	OAuthProvider string                 `json:"oauth_provider,omitempty"`
	DisplayName   string                 `json:"display_name,omitempty"`
	AccountLabel  string                 `json:"account_label"`
	Status        string                 `json:"status"`
	PlanType      string                 `json:"plan_type,omitempty"`
	PlanTier      string                 `json:"plan_tier,omitempty"`
	ObservedAtMS  int64                  `json:"observed_at_ms"`
	Windows       []TrendsQuotaWindowDTO `json:"windows"`
}

type TrendsQuotaResponseDTO struct {
	AsOfMS  int64                      `json:"as_of_ms"`
	Summary TrendsQuotaSummaryDTO      `json:"summary"`
	Items   []TrendsQuotaCredentialDTO `json:"items"`
}

// @Summary Query credential quota trends
// @Description Return observed quota cycles, physical consumption and bounded forecasts for enabled OAuth credentials.
// @Tags Trends
// @Produce json
// @Security CookieAuth
// @Param provider query []string false "Provider filter" collectionFormat(multi)
// @Param auth_index query []string false "Credential filter" collectionFormat(multi)
// @Success 200 {object} TrendsQuotaResponseDTO
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/management/trends/quota [get]
func (h *Handler) trendsQuota(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	if h.repo == nil {
		writeError(writer, http.StatusServiceUnavailable, "database is unavailable")
		return
	}
	query := request.URL.Query()
	if len(query["provider"]) > repository.MaxUsageEventFilterValues || len(query["auth_index"]) > repository.MaxUsageEventFilterValues {
		writeError(writer, http.StatusBadRequest, "too many quota filter values")
		return
	}
	ctx, cancel := context.WithTimeout(request.Context(), h.queryTimeout())
	defer cancel()
	result, err := h.readTrendsQuota(ctx, query["provider"], query["auth_index"], h.now().UnixMilli())
	if err != nil {
		writeInternalError(writer, fmt.Errorf("read quota trends: %w", err))
		return
	}
	writeJSON(writer, http.StatusOK, result)
}

func (h *Handler) trendsOAuthFiles(ctx context.Context) (map[string]management.AuthFile, []management.AuthFile, int64, bool, bool) {
	if h.cipher == nil {
		return nil, nil, 0, false, false
	}
	// Leave enough of the handler's deadline to read snapshots if CPA is offline.
	liveCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	instance, err := h.repo.GetInstance(liveCtx, defaultInstanceID())
	if err != nil {
		return nil, nil, 0, false, false
	}
	client, err := h.clientForInstance(liveCtx, instance)
	if err != nil {
		return nil, nil, 0, false, false
	}
	authSnap, err := h.readCachedAuthFilesSnapshot(liveCtx, client)
	if err != nil {
		return nil, nil, 0, false, false
	}
	files := make(map[string]management.AuthFile, len(authSnap.files))
	for _, file := range authSnap.files {
		index := strings.TrimSpace(file.AuthIndex)
		if index == "" || file.Disabled || isAPIKeyAuthFile(file) {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(file.AccountType), "oauth") || file.OAuthProvider != "" || quota.CapabilitiesForFile(file).RefreshSupported {
			files[index] = file
		}
	}
	return files, authSnap.files, authSnap.maxErrorEventID, authSnap.hasMaxErrorEvent, true
}

func trendsMatches(values []string, value string) bool {
	hasFilter := false
	for _, filter := range values {
		filter = strings.TrimSpace(filter)
		if filter == "" {
			continue
		}
		hasFilter = true
		if filter == value {
			return true
		}
	}
	return !hasFilter
}

func trendsQuotaStatus(status string, isUnavailable bool) string {
	if isUnavailable {
		return "unavailable"
	}
	switch status = strings.ToLower(strings.TrimSpace(status)); status {
	case "ok", "active", "healthy", "ready", "error", "unavailable", "stale", "warning", "cooldown", "disabled", "exhausted", "unsupported":
		return status
	default:
		return "unknown"
	}
}

func trendsQuotaLabel(value string, file management.AuthFile) string {
	// Both the gateway's file identifier and its basename are private.
	if file.Name != "" {
		base := path.Base(strings.ReplaceAll(file.Name, `\`, "/"))
		if strings.EqualFold(value, file.Name) || (strings.Contains(base, ".") && strings.Contains(strings.ToLower(value), strings.ToLower(base))) {
			return ""
		}
	}
	if strings.ContainsAny(value, `/\`) && strings.Contains(strings.ToLower(value), ".json") {
		return ""
	}
	value = security.MaskAccountIn(value, file.Email)
	value = security.MaskAccountIn(value, file.ProjectID)
	if strings.Contains(file.Account, "@") {
		value = security.MaskAccountIn(value, file.Account)
	} else {
		value = security.RedactText(value, file.Account)
	}
	return security.MaskEmailAddresses(security.RedactText(value))
}

func trendsQuotaAccount(file management.AuthFile, archived repository.ArchivedCredential) string {
	var accountEmail string
	if strings.Contains(file.Account, "@") {
		accountEmail = file.Account
	}
	for _, value := range []string{file.Email, accountEmail, file.ProjectID, archived.MaskedAccount} {
		if value == "" || strings.ContainsAny(value, "/\\ \t\r\n") || strings.EqualFold(value, file.Name) || strings.HasSuffix(strings.ToLower(value), ".json") {
			continue
		}
		if safe := security.RedactText(value); safe != value {
			continue
		}
		return security.MaskEmailAddresses(security.MaskAccount(value))
	}
	return ""
}

func (h *Handler) readTrendsQuota(ctx context.Context, providers, indexes []string, nowMS int64) (TrendsQuotaResponseDTO, error) {
	result := TrendsQuotaResponseDTO{AsOfMS: nowMS, Items: []TrendsQuotaCredentialDTO{}}
	files, liveFiles, snapshotMaxEventID, hasSnapshotWatermark, isLive := h.trendsOAuthFiles(ctx)
	var authIndexes []string
	if isLive {
		for index := range files {
			authIndexes = append(authIndexes, index)
		}
	} else {
		var err error
		authIndexes, err = h.repo.ListQuotaSnapshotAuthIndexes(ctx)
		if err != nil {
			return result, err
		}
	}
	authIndexes = slices.DeleteFunc(authIndexes, func(index string) bool { return !trendsMatches(indexes, index) })
	slices.Sort(authIndexes)
	if len(authIndexes) == 0 {
		result.Summary.IsMembershipUnknown = !isLive
		return result, nil
	}
	var historyByAuth map[string][]repository.QuotaSnapshotRecord
	var err error
	if len(providers) > 0 {
		// Narrow provider-filtered requests via latest rows before batch-loading
		// 50-entry trajectories so unmatched credentials never load full histories.
		var latestByAuth map[string]repository.QuotaSnapshotRecord
		latestByAuth, err = h.repo.GetLatestQuotaSnapshots(ctx, authIndexes)
		if err != nil {
			return result, err
		}
		matchedAuths := make([]string, 0, len(authIndexes))
		for _, index := range authIndexes {
			file, hasFile := files[index]
			provider := quota.DetectProvider(file.Type, file.Provider)
			if snap, ok := latestByAuth[index]; ok && snap.Provider != "" && (!hasFile || snapshotMatchesFile(file, snap)) {
				provider = snap.Provider
			}
			if trendsMatches(providers, provider) {
				matchedAuths = append(matchedAuths, index)
			}
		}
		authIndexes = matchedAuths
		if len(authIndexes) == 0 {
			result.Summary.IsMembershipUnknown = !isLive
			return result, nil
		}
		historyByAuth, err = h.repo.GetQuotaSnapshotHistoryBatch(ctx, authIndexes, 50)
		if err != nil {
			return result, err
		}
	} else {
		// One batched history read serves both the latest reading (entry 0) and the
		// 50-reading trajectory for every credential.
		historyByAuth, err = h.repo.GetQuotaSnapshotHistoryBatch(ctx, authIndexes, 50)
		if err != nil {
			return result, err
		}
	}
	lastAttempts := h.lastQuotaAttempts(ctx, authIndexes)
	var activeCooldowns map[string]repository.ActiveCooldownRecord
	if cooldowns, cdErr := h.repo.BatchCorrelatedCooldowns(ctx, authIndexes, nowMS); cdErr == nil {
		if isLive {
			h.reconcileCPACredentialCooldowns(ctx, liveFiles, cooldowns, time.UnixMilli(nowMS), snapshotMaxEventID, hasSnapshotWatermark)
		}
		activeCooldowns = cooldowns
	}
	names, err := h.repo.ListCredentialDisplayNames(ctx, defaultInstanceID())
	if err != nil {
		return result, err
	}
	archived, _, err := h.repo.ListIdentityArchive(ctx, defaultInstanceID())
	if err != nil {
		return result, err
	}
	archive := make(map[string]repository.ArchivedCredential, len(archived))
	for _, entry := range archived {
		archive[entry.AuthIndex] = entry
	}

	preparedCreds := make([]*trendsQuotaPreparedCred, 0, len(authIndexes))
	credAuthsWithSnap := make([]string, 0, len(authIndexes))
	for _, index := range authIndexes {
		file, previous := files[index], archive[index]
		if !isLive && previous.Kind == "apikey" {
			continue
		}
		history := historyByAuth[index]
		hasOwnerSwitch := false
		if isLive {
			// Walk newest-first and stop at the first owner mismatch against the live
			// credential so replaced accounts at the same auth_index never surface here,
			// while carrying the owner boundary signal into forecast preparation.
			// For labeled Copilot credentials, pre-upgrade label-less 4-field fingerprints
			// intentionally fail closed rather than risking cross-account attribution.
			matched := make([]repository.QuotaSnapshotRecord, 0, len(history))
			for idx, record := range history {
				if !snapshotMatchesFile(file, record) {
					for _, prior := range history[idx:] {
						if prior.Status != "stale" && prior.Status != "error" && prior.ObservedAtMS > 0 {
							hasOwnerSwitch = true
							break
						}
					}
					break
				}
				matched = append(matched, record)
			}
			history = matched
		}
		var snapshot repository.QuotaSnapshotRecord
		hasStoredReading := len(history) > 0
		if hasStoredReading {
			snapshot = history[0]
		}
		provider := quota.DetectProvider(file.Type, file.Provider)
		if snapshot.Provider != "" {
			provider = snapshot.Provider
		}
		if !trendsMatches(providers, provider) {
			continue
		}
		if previous.Kind != "oauth" || previous.IsAmbiguous {
			previous = repository.ArchivedCredential{}
		}
		// Archived file names are identifiers for the display-name lookup, never labels.
		if file.Name == "" {
			file.Name = previous.FileName
		}
		name := names[file.Name].DisplayName
		if name == "" {
			name = previous.DisplayName
		}
		oauthProvider := file.OAuthProvider
		if oauthProvider == "" {
			oauthProvider = previous.OAuthProvider
		}
		healthCheck := normalizedQuotaFromSnapshot(index, snapshot)
		healthCheck.Disabled = file.Disabled
		if cooldown, ok := activeCooldowns[index]; ok && cooldown.IsActive {
			healthCheck.ActiveCooldown = &quota.ActiveCooldown{
				IsActive:          true,
				Reason:            cooldown.Reason,
				RecoverAtMS:       cooldown.RecoverAtMS,
				RetryAfterSeconds: cooldown.RetryAfterSeconds,
				CorrelatedAtMS:    cooldown.CorrelatedAtMS,
				RetryAtMS:         cooldown.RetryAtMS,
				BackoffLevel:      cooldown.BackoffLevel,
			}
		}
		quota.EvaluateStatusAndRecommendation(healthCheck, nowMS)
		attempt := quotaAttemptOf(lastAttempts[index])
		quota.ApplyReadingHealth(healthCheck, attempt, hasStoredReading, nowMS)
		isTrustworthyReading := isLive && !file.Unavailable && !file.Disabled && !healthCheck.HasFailedRead && healthCheck.Status != "stale" && healthCheck.Status != "error"

		status := snapshot.Status
		if healthCheck.Status == "error" || healthCheck.Status == "stale" {
			status = healthCheck.Status
		} else if !isLive {
			// When CPA is unavailable, archived credentials cannot be verified as enabled;
			// preserve the historical reading while reporting membership and risk as unknown.
			status = "unknown"
		} else if healthCheck.Status == "cooldown" {
			status = healthCheck.Status
		} else if file.Status != "" {
			status = file.Status
		}
		item := TrendsQuotaCredentialDTO{
			AuthIndex: trendsQuotaLabel(index, file), Provider: trendsQuotaLabel(provider, file), OAuthProvider: trendsQuotaLabel(oauthProvider, file),
			DisplayName: trendsQuotaLabel(name, file), AccountLabel: trendsQuotaAccount(file, previous),
			Status: trendsQuotaStatus(status, file.Unavailable), ObservedAtMS: snapshot.ObservedAtMS,
			Windows: []TrendsQuotaWindowDTO{},
		}
		if plan := planFromSnapshot(snapshot); plan != nil {
			item.PlanType, item.PlanTier = trendsQuotaLabel(plan.PlanType, file), trendsQuotaLabel(plan.Tier, file)
		}
		cred := &trendsQuotaPreparedCred{
			index:                index,
			file:                 file,
			snapshot:             snapshot,
			history:              history,
			hasOwnerSwitch:       hasOwnerSwitch,
			item:                 item,
			isTrustworthyReading: isTrustworthyReading,
		}
		preparedCreds = append(preparedCreds, cred)
		if snapshot.ObservedAtMS > 0 {
			credAuthsWithSnap = append(credAuthsWithSnap, index)
		}
	}

	var cyclesByAuth map[string]map[string][]quota.CycleCalibration
	if len(credAuthsWithSnap) > 0 {
		cyclesByAuth, err = h.repo.LoadCapacityCyclesBatch(ctx, credAuthsWithSnap)
		if err != nil {
			return result, err
		}
	}

	zone := h.insightsZone()
	credByAuth := make(map[string]*trendsQuotaPreparedCred, len(preparedCreds))
	spans := make([]repository.QuotaTrendCredentialSpan, 0, len(credAuthsWithSnap))
	for _, cred := range preparedCreds {
		if cred.snapshot.ObservedAtMS <= 0 {
			continue
		}
		prepareTrendsQuotaCredentialWindows(cred, cyclesByAuth[cred.index], nowMS, zone)
		if cred.hasSpan {
			credByAuth[cred.index] = cred
			spans = append(spans, repository.QuotaTrendCredentialSpan{
				AuthIndex:     cred.index,
				FromMS:        cred.minFromMS,
				ToMS:          cred.maxToMS,
				NeedModel:     cred.hasScopedWindow,
				NeedCapFromMS: cred.capMinFromMS,
				NeedCapToMS:   cred.capMaxToMS,
			})
		}
	}

	var dbWatermark int64
	if len(spans) > 0 {
		batchFacts, err := h.repo.ReadQuotaTrendBatch(
			ctx,
			defaultInstanceID(),
			spans,
			func(authIndex string, watermarkID int64, ev repository.QuotaTrendStreamEvent) {
				if cred := credByAuth[authIndex]; cred != nil {
					accumulateTrendsQuotaEvent(cred, ev, watermarkID)
				}
			},
		)
		if err != nil {
			return result, err
		}
		dbWatermark = batchFacts.WatermarkID
		for authIndex, cred := range credByAuth {
			if err := ctx.Err(); err != nil {
				return result, err
			}
			applyTrendsQuotaDeletedFacts(cred, batchFacts.HorizonMS, batchFacts.FactsByAuth[authIndex])
		}
	}

	for _, cred := range preparedCreds {
		if len(cred.windows) > 0 {
			cred.item.Windows = finalizeTrendsQuotaWindows(cred, nowMS, dbWatermark)
		}
		for _, window := range cred.item.Windows {
			result.Summary.ObservableWindows++
			if !cred.isTrustworthyReading || window.CycleResetMS <= nowMS {
				continue
			}
			switch window.Status {
			case trendsQuotaLimitReached:
				result.Summary.LimitReachedWindows++
			case trendsQuotaProjectedExhaust:
				result.Summary.ProjectedExhaustWindows++
			case trendsQuotaUnderutilized:
				result.Summary.UnderutilizedWindows++
			default:
				result.Summary.HealthyWindows++
			}
		}
		result.Items = append(result.Items, cred.item)
	}
	if isLive {
		result.Summary.ActiveCredentials = len(result.Items)
	} else {
		result.Summary.IsMembershipUnknown = true
	}
	return result, nil
}

const (
	capScopeUnset uint8 = iota
	capScopeMatch
	capScopeUnmatched
	capScopeIgnored
)

type trendsQuotaPriorCycleAcc struct {
	cycleStartMS  int64
	cycleResetMS  int64
	measuredToMS  int64
	resetBase     *quota.CalibrationPoint
	lastPoint     quota.CalibrationPoint
	physical      TrendsUsageTotalsDTO
	isApproximate bool
}

type trendsQuotaPreparedWindow struct {
	dto                  TrendsQuotaWindowDTO
	source               quota.QuotaWindow
	observation          *quota.NormalizedQuota
	start                int64
	at                   int64
	actualEnd            int64
	capacityTo           int64
	used                 float64
	emitForecast         bool
	hasMidCycleReset     bool
	activeStartMS        int64
	activeStartUsed      float64
	points               []trendsQuotaPoint
	cycles               []quota.CycleCalibration
	live                 int
	isFeature            bool
	isScoped             bool
	supportsCapacity     bool
	needsCapacity        bool
	scopeReason          string
	bucketCostNanos      []int64
	bucketCostedRequests []int64

	displayedPhysical      TrendsUsageTotalsDTO
	snapshotPhysical       TrendsUsageTotalsDTO
	activeSnapshotPhysical TrendsUsageTotalsDTO
	postPhysical           TrendsUsageTotalsDTO
	isApproximate          bool
	priorCycles            []trendsQuotaPriorCycleAcc

	canReconcileLive    bool
	isLegacyReconcile   bool
	liveCycleStartMS    int64
	liveStartLowerMS    int64
	liveLastObservedMS  int64
	liveLastWatermarkID int64
	legacyPointAcc      []quota.WindowUsage
	latePointDelta      []quota.WindowUsage

	capStartLowerMS       int64
	capLive               quota.WindowUsage
	hasLatestPoint        bool
	latestPointObservedMS int64
	capPostFromMS         int64
	capPost               quota.WindowUsage

	physicalScopeMemo map[string]bool
	capScopeMemo      map[string]uint8
}

type trendsQuotaPreparedCred struct {
	index                string
	file                 management.AuthFile
	snapshot             repository.QuotaSnapshotRecord
	history              []repository.QuotaSnapshotRecord
	hasOwnerSwitch       bool
	item                 TrendsQuotaCredentialDTO
	isTrustworthyReading bool
	windows              []*trendsQuotaPreparedWindow
	minFromMS            int64
	maxToMS              int64
	hasSpan              bool
	capMinFromMS         int64
	capMaxToMS           int64
	hasCapSpan           bool
	hasScopedWindow      bool
}

func (c *trendsQuotaPreparedCred) expandSpan(fromMS, toMS int64) {
	if toMS <= fromMS {
		return
	}
	if !c.hasSpan {
		c.minFromMS, c.maxToMS, c.hasSpan = fromMS, toMS, true
		return
	}
	c.minFromMS = min(c.minFromMS, fromMS)
	c.maxToMS = max(c.maxToMS, toMS)
}

func (c *trendsQuotaPreparedCred) expandCapSpan(fromMS, toMS int64) {
	if toMS <= fromMS {
		return
	}
	if !c.hasCapSpan {
		c.capMinFromMS, c.capMaxToMS, c.hasCapSpan = fromMS, toMS, true
		return
	}
	c.capMinFromMS = min(c.capMinFromMS, fromMS)
	c.capMaxToMS = max(c.capMaxToMS, toMS)
}

func (w *trendsQuotaPreparedWindow) isModelInPhysicalScope(model string) bool {
	if !w.isScoped {
		return true
	}
	if w.physicalScopeMemo == nil {
		w.physicalScopeMemo = make(map[string]bool, 8)
	}
	if matched, ok := w.physicalScopeMemo[model]; ok {
		return matched
	}
	matched := quota.IsModelInWindowScope(w.source, model)
	w.physicalScopeMemo[model] = matched
	return matched
}

func (w *trendsQuotaPreparedWindow) classifyCapacityModel(model string) uint8 {
	if !w.isScoped {
		return capScopeMatch
	}
	if w.capScopeMemo == nil {
		w.capScopeMemo = make(map[string]uint8, 8)
	}
	if cls, ok := w.capScopeMemo[model]; ok {
		return cls
	}
	selected, reason := quota.SelectWindowUsage(w.source, []quota.ModelWindowUsage{{
		Model: model,
		Usage: quota.WindowUsage{Requests: 1},
	}})
	var cls uint8
	switch {
	case reason != "":
		cls = capScopeIgnored
	case selected.Requests > 0:
		cls = capScopeMatch
	case selected.UnmatchedRequests > 0:
		cls = capScopeUnmatched
	default:
		cls = capScopeIgnored
	}
	w.capScopeMemo[model] = cls
	return cls
}

func addCapacityUsageSample(dst *quota.WindowUsage, ev quota.WindowUsage, scopeClass uint8) {
	switch scopeClass {
	case capScopeMatch:
		dst.Requests += ev.Requests
		dst.PricedRequests += ev.PricedRequests
		dst.Tokens += ev.Tokens
		dst.PromptTokens += ev.PromptTokens
		dst.CachedTokens += ev.CachedTokens
		dst.CostNanos += ev.CostNanos
	case capScopeUnmatched:
		dst.UnmatchedRequests += ev.Requests
	}
}

func isTrendsQuotaFeatureWindow(window quota.QuotaWindow) bool {
	if window.ID == "seven_day_oauth_apps" || window.ID == "seven_day_cowork" || strings.HasPrefix(window.ID, "code_review") {
		return true
	}
	if window.Scope == "model" || window.Scope == "group" || window.Scope == "standard" {
		return false
	}
	return window.Scope != ""
}

func prepareTrendsQuotaCredentialWindows(cred *trendsQuotaPreparedCred, cyclesByKey map[string][]quota.CycleCalibration, nowMS int64, zone *time.Location) {
	observation := normalizedQuotaFromSnapshot(cred.index, cred.snapshot)
	if len(observation.Windows) == 0 {
		return
	}

	// Walk history newest-first and stop at the first owner-fingerprint mismatch so
	// snapshots from a replaced account at the same auth_index never contaminate this cycle.
	latestOwner := cred.snapshot.OwnerFingerprint
	sameOwnerHistory := make([]repository.QuotaSnapshotRecord, 0, len(cred.history))
	hasOwnerSwitch := cred.hasOwnerSwitch
	var ownerBoundaryAtMS int64
	for _, record := range cred.history {
		if record.Status == "stale" || record.Status == "error" || record.ObservedAtMS <= 0 {
			continue
		}
		if latestOwner != "" && record.OwnerFingerprint != "" && record.OwnerFingerprint != latestOwner {
			hasOwnerSwitch = true
			break
		}
		sameOwnerHistory = append(sameOwnerHistory, record)
		if ownerBoundaryAtMS == 0 || record.ObservedAtMS < ownerBoundaryAtMS {
			ownerBoundaryAtMS = record.ObservedAtMS
		}
	}
	slices.Reverse(sameOwnerHistory)

	type parsedSnap struct {
		record  repository.QuotaSnapshotRecord
		windows []quota.QuotaWindow
		credits *quota.CodexResetCreditsInfo
		grants  []quota.ClaudeResetGrant
		hasGrnt bool
	}
	parsed := make([]parsedSnap, 0, len(sameOwnerHistory))
	for _, record := range sameOwnerHistory {
		var windows []quota.QuotaWindow
		if json.Unmarshal([]byte(record.WindowsJSON), &windows) != nil {
			continue
		}
		ps := parsedSnap{record: record, windows: windows}
		if record.ResetCreditsJSON != "" {
			var credits quota.CodexResetCreditsInfo
			if json.Unmarshal([]byte(record.ResetCreditsJSON), &credits) == nil {
				ps.credits = &credits
			}
		}
		if record.ResetGrantsJSON != "" {
			var grants []quota.ClaudeResetGrant
			if json.Unmarshal([]byte(record.ResetGrantsJSON), &grants) == nil {
				ps.grants = grants
				ps.hasGrnt = true
			}
		}
		parsed = append(parsed, ps)
	}

	reads := make(map[string][]trendsQuotaReading)
	for snapIdx, ps := range parsed {
		var prevSnap *parsedSnap
		if snapIdx > 0 {
			prevSnap = &parsed[snapIdx-1]
		}
		creditIDConsumed, creditCountDropped := false, false
		anyStandardReset := false
		var prevWinByKey map[string]quota.QuotaWindow
		if prevSnap != nil {
			creditIDConsumed, creditCountDropped = detectCodexResetCreditConsumption(prevSnap.credits, ps.credits, ps.record.ObservedAtMS)
			if creditIDConsumed || creditCountDropped {
				prevWinByKey = make(map[string]quota.QuotaWindow, len(prevSnap.windows))
				for _, pw := range prevSnap.windows {
					prevWinByKey[quota.CapacityWindowKey(prevSnap.record.Provider, pw)] = pw
				}
				for _, cw := range ps.windows {
					if cw.Scope != "standard" {
						continue
					}
					key := quota.CapacityWindowKey(ps.record.Provider, cw)
					pw, ok := prevWinByKey[key]
					if !ok {
						continue
					}
					cUsed, cOK := quota.WindowUsedPercent(cw)
					pUsed, pOK := quota.WindowUsedPercent(pw)
					if cOK && pOK && cUsed < pUsed-1.0 {
						anyStandardReset = true
						break
					}
					if cw.ResetAtMS != nil && pw.ResetAtMS != nil {
						tol := max(trendsQuotaCycleTolerance(cw.ResetAccuracy), trendsQuotaCycleTolerance(pw.ResetAccuracy))
						diff := *cw.ResetAtMS - *pw.ResetAtMS
						if diff > tol || diff < -tol {
							anyStandardReset = true
							break
						}
					}
				}
			}
		}

		for _, window := range ps.windows {
			used, ok := quota.WindowUsedPercent(window)
			if !ok || window.ResetAtMS == nil {
				continue
			}
			key := quota.CapacityWindowKey(ps.record.Provider, window)
			var periodHours float64
			if window.PeriodHours != nil {
				periodHours = *window.PeriodHours
			}
			isEntitlementReset := false
			if prevSnap != nil {
				if prevSnap.hasGrnt && ps.hasGrnt && detectClaudeResetGrantConsumption(prevSnap.grants, ps.grants, window, ps.record.ObservedAtMS) {
					isEntitlementReset = true
				}
				if window.Scope == "standard" && (creditIDConsumed || creditCountDropped) {
					if pw, found := prevWinByKey[key]; found {
						if pUsed, pOK := quota.WindowUsedPercent(pw); pOK {
							if (creditIDConsumed && (used <= pUsed || !anyStandardReset)) || (creditCountDropped && used < pUsed) {
								isEntitlementReset = true
							}
						}
					}
				}
			}
			reads[key] = append(reads[key], trendsQuotaReading{
				at:                 quota.WindowObservedAtMS(window, ps.record.ObservedAtMS),
				used:               used,
				usedAbs:            window.Used,
				limit:              window.Limit,
				reset:              *window.ResetAtMS,
				periodHours:        periodHours,
				resetAccuracy:      window.ResetAccuracy,
				planType:           ps.record.PlanType,
				planTier:           ps.record.PlanTier,
				isEntitlementReset: isEntitlementReset,
			})
		}
	}

	cred.windows = make([]*trendsQuotaPreparedWindow, 0, len(observation.Windows))
	for _, source := range observation.Windows {
		windowAt := quota.WindowObservedAtMS(source, observation.ObservedAtMS)
		start, at, reason := quota.WindowCycleRange(source, windowAt, windowAt)
		used, ok := quota.WindowUsedPercent(source)
		if reason != "" || !ok {
			continue
		}
		key := quota.CapacityWindowKey(cred.snapshot.Provider, source)
		rawCycles := cyclesByKey[key]
		cycles := slices.Clone(rawCycles)
		live := quota.LiveCycleIndex(source, windowAt, cycles)
		if live >= 0 {
			cycles[live].Points = slices.Clone(cycles[live].Points)
		}

		dto := TrendsQuotaWindowDTO{
			WindowID: trendsQuotaLabel(source.ID, cred.file), Label: trendsQuotaLabel(source.Label, cred.file),
			Kind: trendsQuotaLabel(source.Kind, cred.file), Scope: trendsQuotaLabel(source.Scope, cred.file),
			Model: trendsQuotaLabel(source.Model, cred.file), PeriodHours: source.PeriodHours,
			CycleStartMS: start, CycleResetMS: *source.ResetAtMS, UsedPercent: used, RemainingPercent: 100 - used,
			Status: trendsQuotaNormal, Cycles: []TrendsQuotaCycleHistoryDTO{},
		}
		points, hasPlanOrOwnerDiscontinuity := trendsQuotaPoints(dto, source, observation, windowAt, reads[key], cycles, live, hasOwnerSwitch, ownerBoundaryAtMS)
		active, hasSegmentReset := trendsQuotaActiveSegment(points)
		hasMidCycleReset := hasSegmentReset || hasPlanOrOwnerDiscontinuity
		activeStartMS := start
		activeStartUsed := 0.0
		if hasMidCycleReset && len(active) > 0 {
			activeStartMS = active[0].at
			activeStartUsed = active[0].used
		}
		actualEnd := min(at, dto.CycleResetMS)
		capacityTo := min(at, dto.CycleResetMS)
		emitForecast := cred.isTrustworthyReading && nowMS < dto.CycleResetMS
		if used >= 100 {
			cutoffAt := actualEnd
			if cutoff, _, ok := quota.ExhaustionCutoffPoint(source, observation.Plan, windowAt, cycles); ok && (!hasMidCycleReset || cutoff.ObservedAtMS >= activeStartMS) {
				cutoffAt = max(start, min(at, cutoff.ObservedAtMS))
			} else {
				for _, point := range active {
					if point.used >= 100 {
						cutoffAt = point.at
						break
					}
				}
			}
			capacityTo = cutoffAt
			dto.ExhaustedAtMS = &cutoffAt
			if emitForecast {
				dto.Status = trendsQuotaLimitReached
				actualEnd = cutoffAt
			} else if cred.isTrustworthyReading {
				actualEnd = dto.CycleResetMS
			}
		} else if emitForecast {
			// Measurements and projections track wall-clock time (`nowMS`), not the stale timestamp of the
			// last snapshot (`at`), so an unexhausted window's "Now" marker and exhaustion ETA never fall behind.
			actualEnd = max(at, min(nowMS, dto.CycleResetMS))
		} else if cred.isTrustworthyReading {
			actualEnd = dto.CycleResetMS
		}

		buckets := trendsQuotaGrid(start, dto.CycleResetMS, actualEnd, zone)
		if !emitForecast {
			buckets = slices.DeleteFunc(buckets, func(b TrendsQuotaBucketDTO) bool { return b.IsForecast })
		}
		dto.Buckets = buckets

		isFeature := isTrendsQuotaFeatureWindow(source)
		isScoped := source.Scope == "model" || source.Scope == "group"
		scopeReason := ""
		if isScoped {
			_, scopeReason = quota.SelectWindowUsage(source, nil)
		}
		supportsCapacity := quota.SupportsWindowCapacity(observation.Provider, source)
		needsCapacity := supportsCapacity && cred.isTrustworthyReading && nowMS < dto.CycleResetMS

		w := &trendsQuotaPreparedWindow{
			dto:                  dto,
			source:               source,
			observation:          observation,
			start:                start,
			at:                   at,
			actualEnd:            actualEnd,
			capacityTo:           capacityTo,
			used:                 used,
			emitForecast:         emitForecast,
			hasMidCycleReset:     hasMidCycleReset,
			activeStartMS:        activeStartMS,
			activeStartUsed:      activeStartUsed,
			points:               points,
			cycles:               cycles,
			live:                 live,
			isFeature:            isFeature,
			isScoped:             isScoped,
			supportsCapacity:     supportsCapacity,
			needsCapacity:        needsCapacity,
			scopeReason:          scopeReason,
			bucketCostNanos:      make([]int64, len(buckets)),
			bucketCostedRequests: make([]int64, len(buckets)),
			capStartLowerMS:      max(0, start-repository.CapacityLatencyLookbackMS),
		}

		if isScoped {
			cred.hasScopedWindow = true
		}
		if live >= 0 && quota.SameCalibrationPlan(cycles[live], observation.Plan) && len(cycles[live].Points) > 0 && scopeReason == "" {
			liveCycle := &cycles[live]
			lastPt := liveCycle.Points[len(liveCycle.Points)-1]
			w.canReconcileLive = true
			w.isLegacyReconcile = repository.CycleNeedsLegacyReconcile(liveCycle.Points)
			w.liveCycleStartMS = liveCycle.CycleStartMS()
			w.liveStartLowerMS = max(0, w.liveCycleStartMS-repository.CapacityLatencyLookbackMS)
			w.liveLastObservedMS = lastPt.ObservedAtMS
			w.liveLastWatermarkID = lastPt.UsageWatermarkID
			if w.isLegacyReconcile {
				w.legacyPointAcc = make([]quota.WindowUsage, len(liveCycle.Points))
			} else {
				w.latePointDelta = make([]quota.WindowUsage, len(liveCycle.Points))
			}
			cred.expandSpan(w.liveCycleStartMS, w.liveLastObservedMS)
			cred.expandCapSpan(w.liveCycleStartMS, w.liveLastObservedMS)
		}

		if needsCapacity && scopeReason == "" {
			cred.expandSpan(start, capacityTo)
			cred.expandCapSpan(start, capacityTo)
			if latest, ok := quota.LatestLiveCalibrationPoint(source, observation.Plan, capacityTo, cycles); ok {
				w.hasLatestPoint = true
				w.latestPointObservedMS = latest.ObservedAtMS
				w.capPostFromMS = max(start, latest.ObservedAtMS)
			}
		}

		if !isFeature {
			cred.expandSpan(start, actualEnd)
			tolerance := trendsQuotaCycleTolerance(source.ResetAccuracy)
			const trendsQuotaMaxPriorCycles = 5
			for idx, cycle := range cycles {
				if len(w.priorCycles) >= trendsQuotaMaxPriorCycles {
					break
				}
				if idx == live || !quota.SameCalibrationOwner(cycle, cred.snapshot.OwnerFingerprint) || cycle.CycleResetAtMS > start+tolerance || len(cycle.Points) == 0 {
					continue
				}
				upperBound := min(cycle.CycleResetAtMS, start)
				boundedPoints := make([]quota.CalibrationPoint, 0, len(cycle.Points))
				for _, pt := range cycle.Points {
					if pt.ObservedAtMS <= upperBound {
						boundedPoints = append(boundedPoints, pt)
					}
				}
				if len(boundedPoints) == 0 {
					continue
				}
				last, resetBase := trendsQuotaCycleMeasurement(boundedPoints)
				measuredTo := min(last.ObservedAtMS, upperBound)
				if measuredTo <= cycle.CycleStartMS() {
					continue
				}
				w.priorCycles = append(w.priorCycles, trendsQuotaPriorCycleAcc{
					cycleStartMS: cycle.CycleStartMS(),
					cycleResetMS: cycle.CycleResetAtMS,
					measuredToMS: measuredTo,
					resetBase:    resetBase,
					lastPoint:    last,
				})
				cred.expandSpan(cycle.CycleStartMS(), measuredTo)
			}
		}

		cred.windows = append(cred.windows, w)
	}
}

func findQuotaBucketIndex(buckets []TrendsQuotaBucketDTO, at int64) int {
	if len(buckets) == 0 {
		return -1
	}
	bucketIndex, _ := slices.BinarySearchFunc(buckets, at, func(bucket TrendsQuotaBucketDTO, at int64) int {
		if at >= bucket.EndMS {
			return -1
		}
		if at < bucket.StartMS {
			return 1
		}
		return 0
	})
	if bucketIndex < len(buckets) && at < buckets[bucketIndex].EndMS && at >= buckets[bucketIndex].StartMS {
		return bucketIndex
	}
	return -1
}

func applyTrendsQuotaDeletedFacts(cred *trendsQuotaPreparedCred, horizonMS int64, factRows []repository.UsageFactRow) {
	if horizonMS <= 0 || len(factRows) == 0 {
		return
	}
	applySpan := func(
		isScoped bool,
		fromMS, splitMS, toMS int64,
		buckets []TrendsQuotaBucketDTO,
		bucketCostNanos, bucketCostedRequests []int64,
		displayed, beforeSplit, afterSplit *TrendsUsageTotalsDTO,
		isApprox *bool,
	) {
		if toMS <= fromMS || horizonMS <= fromMS {
			return
		}
		if splitMS < fromMS {
			splitMS = fromMS
		}
		if splitMS > toMS {
			splitMS = toMS
		}
		factEnd := min(toMS, horizonMS)
		if isScoped {
			// Permanent 15m facts store requested model rather than serving model;
			// mark scoped history approximate when deleted fact residuals remain.
			for _, row := range factRows {
				rowEnd := row.StartMS + repository.QuarterHourBucketMS
				if rowEnd > fromMS && row.StartMS < factEnd && row.Requests > 0 {
					*isApprox = true
					break
				}
			}
			return
		}
		for _, row := range factRows {
			rowEnd := row.StartMS + repository.QuarterHourBucketMS
			if rowEnd <= fromMS || row.StartMS >= factEnd || row.Requests <= 0 {
				continue
			}
			if row.StartMS < fromMS || rowEnd > factEnd {
				*isApprox = true
				continue
			}
			// Permanent 15m facts bucket by request start time (`timestamp_ms`) rather
			// than completion time (`completed_at_ms`), and aggregate failures together with
			// zero-token rows, so any deleted-detail fact span is marked approximate.
			*isApprox = true
			physical := trendsUsageMeasures(row.UsageMeasures)
			displayed.add(physical)
			if beforeSplit != nil {
				if rowEnd <= splitMS {
					beforeSplit.add(physical)
				} else if row.StartMS >= splitMS {
					afterSplit.add(physical)
				} else if splitMS < toMS {
					*isApprox = true
				}
			}
			if len(buckets) > 0 {
				if bucketIndex := findQuotaBucketIndex(buckets, row.StartMS); bucketIndex >= 0 {
					bucket := &buckets[bucketIndex]
					bucket.Requests += physical.Requests
					bucket.NetTokens += physical.NetTokens
					bucket.TotalTokens += physical.TotalTokens
					if bucketIndex < len(bucketCostNanos) {
						bucketCostNanos[bucketIndex] += physical.CostNanos
						bucketCostedRequests[bucketIndex] += physical.CostedRequests
					}
				}
			}
		}
	}

	for _, w := range cred.windows {
		if w.isFeature {
			continue
		}
		applySpan(w.isScoped, w.start, w.capacityTo, w.actualEnd, w.dto.Buckets, w.bucketCostNanos, w.bucketCostedRequests, &w.displayedPhysical, &w.snapshotPhysical, &w.postPhysical, &w.isApproximate)
		for i := range w.priorCycles {
			pc := &w.priorCycles[i]
			applySpan(w.isScoped, pc.cycleStartMS, pc.measuredToMS, pc.measuredToMS, nil, nil, nil, &pc.physical, nil, nil, &pc.isApproximate)
		}
	}
}

func accumulateTrendsQuotaEvent(cred *trendsQuotaPreparedCred, ev repository.QuotaTrendStreamEvent, dbWatermark int64) {
	physical := trendsUsageMeasures(ev.Measures)
	for _, w := range cred.windows {
		if !w.isFeature {
			if ev.CompletedMS >= w.start && ev.CompletedMS < w.actualEnd && w.isModelInPhysicalScope(ev.Model) {
				w.displayedPhysical.add(physical)
				splitMS := min(max(w.capacityTo, w.start), w.actualEnd)
				if ev.CompletedMS+1 <= splitMS {
					w.snapshotPhysical.add(physical)
					if ev.CompletedMS >= w.activeStartMS {
						w.activeSnapshotPhysical.add(physical)
					}
				} else if ev.CompletedMS >= splitMS {
					w.postPhysical.add(physical)
				}
				if bucketIndex := findQuotaBucketIndex(w.dto.Buckets, ev.CompletedMS); bucketIndex >= 0 {
					bucket := &w.dto.Buckets[bucketIndex]
					bucket.Requests += physical.Requests
					bucket.NetTokens += physical.NetTokens
					bucket.TotalTokens += physical.TotalTokens
					if bucketIndex < len(w.bucketCostNanos) {
						w.bucketCostNanos[bucketIndex] += physical.CostNanos
						w.bucketCostedRequests[bucketIndex] += physical.CostedRequests
					}
				}
			}
			for i := range w.priorCycles {
				pc := &w.priorCycles[i]
				if ev.CompletedMS >= pc.cycleStartMS && ev.CompletedMS < pc.measuredToMS && w.isModelInPhysicalScope(ev.Model) {
					pc.physical.add(physical)
				}
			}
		}

		if !ev.HasCapacityTokens || w.scopeReason != "" {
			continue
		}

		var capClass uint8
		resolveCapClass := func() uint8 {
			if capClass == capScopeUnset {
				capClass = w.classifyCapacityModel(ev.Model)
			}
			return capClass
		}

		if w.canReconcileLive && ev.StartedMS >= w.liveStartLowerMS && ev.CompletedMS >= w.liveCycleStartMS && ev.CompletedMS < w.liveLastObservedMS {
			effectiveWatermark := max(dbWatermark, w.liveLastWatermarkID)
			if ev.ID <= effectiveWatermark {
				if w.isLegacyReconcile {
					cls := resolveCapClass()
					if cls == capScopeMatch || cls == capScopeUnmatched {
						pts := w.cycles[w.live].Points
						for p := range pts {
							if ev.CompletedMS < pts[p].ObservedAtMS {
								addCapacityUsageSample(&w.legacyPointAcc[p], ev.CapacityUsage, cls)
							}
						}
					}
				} else if effectiveWatermark > w.liveLastWatermarkID && ev.ID > w.liveLastWatermarkID {
					cls := resolveCapClass()
					if cls == capScopeMatch || cls == capScopeUnmatched {
						pts := w.cycles[w.live].Points
						for p := range pts {
							if ev.CompletedMS < pts[p].ObservedAtMS {
								addCapacityUsageSample(&w.latePointDelta[p], ev.CapacityUsage, cls)
							}
						}
					}
				}
			}
		}

		if w.needsCapacity && ev.StartedMS >= w.capStartLowerMS && ev.CompletedMS < w.capacityTo {
			if ev.CompletedMS >= w.start {
				addCapacityUsageSample(&w.capLive, ev.CapacityUsage, resolveCapClass())
			}
			if w.hasLatestPoint && w.latestPointObservedMS < w.capacityTo && ev.CompletedMS >= w.capPostFromMS {
				addCapacityUsageSample(&w.capPost, ev.CapacityUsage, resolveCapClass())
			}
		}
	}
}

func finalizeTrendsQuotaWindows(cred *trendsQuotaPreparedCred, nowMS, dbWatermark int64) []TrendsQuotaWindowDTO {
	out := make([]TrendsQuotaWindowDTO, 0, len(cred.windows))
	for _, w := range cred.windows {
		if w.canReconcileLive {
			pts := w.cycles[w.live].Points
			effectiveWatermark := max(dbWatermark, w.liveLastWatermarkID)
			if w.isLegacyReconcile {
				for idx := range pts {
					point := &pts[idx]
					fresh := w.legacyPointAcc[idx]
					if fresh.Requests > point.Requests {
						point.Requests = fresh.Requests
						point.PricedRequests = fresh.PricedRequests
						point.Tokens = fresh.Tokens
						point.PromptTokens = fresh.PromptTokens
						point.CachedTokens = fresh.CachedTokens
						point.CostNanos = fresh.CostNanos
					}
					if fresh.UnmatchedRequests > point.UnmatchedRequests {
						point.UnmatchedRequests = fresh.UnmatchedRequests
					}
					if idx > 0 {
						prev := &pts[idx-1]
						if prev.Requests > point.Requests {
							point.Requests = prev.Requests
							point.PricedRequests = max(point.PricedRequests, prev.PricedRequests)
							point.Tokens = max(point.Tokens, prev.Tokens)
							point.PromptTokens = max(point.PromptTokens, prev.PromptTokens)
							point.CachedTokens = max(point.CachedTokens, prev.CachedTokens)
							point.CostNanos = max(point.CostNanos, prev.CostNanos)
						}
						if prev.UnmatchedRequests > point.UnmatchedRequests {
							point.UnmatchedRequests = prev.UnmatchedRequests
						}
					}
					point.HasUsageGap = false
				}
				pts[len(pts)-1].UsageWatermarkID = effectiveWatermark
			} else if effectiveWatermark > w.liveLastWatermarkID {
				for idx := range pts {
					delta := w.latePointDelta[idx]
					if delta.Requests == 0 && delta.UnmatchedRequests == 0 {
						continue
					}
					point := &pts[idx]
					point.Requests += delta.Requests
					point.PricedRequests += delta.PricedRequests
					point.Tokens += delta.Tokens
					point.PromptTokens += delta.PromptTokens
					point.CachedTokens += delta.CachedTokens
					point.CostNanos += delta.CostNanos
					point.UnmatchedRequests += delta.UnmatchedRequests
				}
				pts[len(pts)-1].UsageWatermarkID = effectiveWatermark
			}
		}

		isApproximate := w.isApproximate
		snapshotPhysical := w.snapshotPhysical
		reconciledFromCalibration := false
		if w.supportsCapacity {
			if !cred.isTrustworthyReading {
				w.dto.CapacityUnavailable = quota.CapacityReasonNoReading
			} else if nowMS >= w.dto.CycleResetMS {
				w.dto.CapacityUnavailable = quota.CapacityReasonExpired
			} else if w.scopeReason != "" {
				w.dto.CapacityUnavailable = w.scopeReason
			} else {
				liveUsage := w.capLive
				liveUsage.FromMS, liveUsage.ToMS = w.start, w.capacityTo
				liveUsage.CacheRate = quota.ComputeCacheRate(liveUsage.CachedTokens, liveUsage.PromptTokens)
				usage := quota.EffectiveWindowUsage(w.source, w.observation.Plan, w.capacityTo, liveUsage, w.cycles)
				if latest, ok := quota.LatestLiveCalibrationPoint(w.source, w.observation.Plan, w.capacityTo, w.cycles); ok {
					fromPoint := quota.WindowUsage{
						FromMS:            w.start,
						ToMS:              w.capacityTo,
						Requests:          latest.Requests,
						PricedRequests:    latest.PricedRequests,
						Tokens:            latest.Tokens,
						PromptTokens:      latest.PromptTokens,
						CachedTokens:      latest.CachedTokens,
						CacheRate:         quota.ComputeCacheRate(latest.CachedTokens, latest.PromptTokens),
						CostNanos:         latest.CostNanos,
						UnmatchedRequests: latest.UnmatchedRequests,
					}
					if latest.ObservedAtMS < w.capacityTo {
						postPoint := w.capPost
						postPoint.FromMS, postPoint.ToMS = w.capPostFromMS, w.capacityTo
						postPoint.CacheRate = quota.ComputeCacheRate(postPoint.CachedTokens, postPoint.PromptTokens)
						fromPoint = quota.AddWindowUsage(fromPoint, postPoint)
					}
					if fromPoint.Requests > usage.Requests {
						usage = fromPoint
					}
				}
				w.dto.CurrentUsage = trendsQuotaWindowUsageDTO(usage)
				var estimated *quota.WindowCapacity
				var capReason string
				if w.hasMidCycleReset {
					activeUsage := quota.WindowUsage{
						FromMS:         w.activeStartMS,
						ToMS:           w.capacityTo,
						Requests:       w.activeSnapshotPhysical.Requests,
						PricedRequests: w.activeSnapshotPhysical.PricedRequests,
						Tokens:         w.activeSnapshotPhysical.TotalTokens,
						PromptTokens:   w.activeSnapshotPhysical.PromptTokens,
						CachedTokens:   w.activeSnapshotPhysical.CacheReadTokens,
						CostNanos:      w.activeSnapshotPhysical.CostNanos,
					}
					if activeCap := quota.ScaleWindowCapacity(quota.CapacityBasisCurrentWindow, w.used-w.activeStartUsed, activeUsage); activeCap != nil {
						estimated = activeCap
					} else {
						// Active post-reset segment lacks evidence; only allow a previous-window
						// fallback and never scale whole-cycle totals as current-window capacity.
						zeroUsage := quota.WindowUsage{FromMS: w.start, ToMS: w.capacityTo}
						if fallback, _ := quota.EstimateWindowCapacity(w.source, w.observation.Plan, w.at, nowMS, &zeroUsage, w.cycles); fallback != nil && fallback.Basis == quota.CapacityBasisPreviousWindow {
							estimated = fallback
						} else {
							capReason = quota.CapacityReasonResetMidCycle
						}
					}
				} else {
					estimated, capReason = quota.EstimateWindowCapacity(w.source, w.observation.Plan, w.at, nowMS, &usage, w.cycles)
				}
				w.dto.Capacity, w.dto.CapacityUnavailable = trendsQuotaWindowCapacityDTO(estimated), capReason
				if usage.Requests > snapshotPhysical.Requests && w.live >= 0 {
					var netApprox bool
					snapshotPhysical, netApprox = mergeTrendsQuotaUsage(snapshotPhysical, usage)
					isApproximate = isApproximate || netApprox
					reconciledFromCalibration = true
				}
			}
		}

		physical := w.displayedPhysical
		if reconciledFromCalibration {
			reconciled := snapshotPhysical
			if w.actualEnd > w.capacityTo {
				reconciled.add(w.postPhysical)
			}
			if reconciled.Requests > physical.Requests {
				physical = reconciled
			}
		}

		if w.used < 100 && w.emitForecast {
			activeSnapPhys := snapshotPhysical
			if w.hasMidCycleReset {
				activeSnapPhys = w.activeSnapshotPhysical
			}
			forecast := computeTrendsQuotaForecast(trendsQuotaForecastInput{
				cycleStartMS:     w.start,
				cycleResetMS:     w.dto.CycleResetMS,
				observedAtMS:     w.at,
				actualEndMS:      w.actualEnd,
				usedPercent:      w.used,
				hasDiscontinuity: w.hasMidCycleReset,
				points:           w.points,
				snapshotPhysical: activeSnapPhys,
				postPhysical:     w.postPhysical,
				isFeature:        w.isFeature,
				isApproximate:    isApproximate,
			})
			w.dto.BurnRatePerHour = forecast.burnRatePerHour
			w.dto.ProjectedEndPercent = forecast.projectedEndPercent
			w.dto.ProjectedExhaustAtMS = forecast.projectedExhaustAtMS
			w.dto.Status = forecast.status
		}
		if !w.emitForecast || (w.used < 100 && w.dto.BurnRatePerHour == nil) {
			w.dto.Buckets, w.bucketCostNanos, w.bucketCostedRequests = trimForecastQuotaBuckets(w.dto.Buckets, w.bucketCostNanos, w.bucketCostedRequests)
		}
		fillTrendsQuotaBuckets(w.dto.Buckets, w.bucketCostNanos, w.bucketCostedRequests, w.points, w.dto, w.actualEnd)

		w.dto.CurrentRequests, w.dto.CurrentNetTokens, w.dto.CurrentTotalTokens, w.dto.CurrentCostNanos = physical.Requests, physical.NetTokens, physical.TotalTokens, physical.CostNanos
		w.dto.IsApproximate = isApproximate
		w.dto.IsPhysicalUnavailable = w.isFeature
		w.dto.Cycles = append(w.dto.Cycles, trendsQuotaCurrentCycle(w, physical, snapshotPhysical, isApproximate))
		for _, pc := range w.priorCycles {
			prior := pc.physical
			priorApproximate := pc.isApproximate
			if pc.lastPoint.Requests > prior.Requests {
				var netApprox bool
				prior, netApprox = mergeTrendsQuotaUsage(prior, quota.WindowUsage{
					Requests: pc.lastPoint.Requests, Tokens: pc.lastPoint.Tokens,
					PromptTokens: pc.lastPoint.PromptTokens, CachedTokens: pc.lastPoint.CachedTokens,
					PricedRequests: pc.lastPoint.PricedRequests, CostNanos: pc.lastPoint.CostNanos,
				})
				priorApproximate = priorApproximate || netApprox
			}
			w.dto.Cycles = append(w.dto.Cycles, trendsQuotaPriorCycle(pc, prior, priorApproximate, w.supportsCapacity))
		}
		out = append(out, w.dto)
	}
	return out
}

const (
	trendsQuotaCycleToleranceMS            = int64(60_000)
	trendsQuotaApproximateCycleToleranceMS = int64(3_600_000)
	trendsQuotaMaxProjectionHorizonMS      = int64(100 * 365 * 24 * repository.HourBucketMS)
)

func trendsQuotaCycleTolerance(accuracy string) int64 {
	if accuracy == "approximate" {
		return trendsQuotaApproximateCycleToleranceMS
	}
	return trendsQuotaCycleToleranceMS
}

type trendsQuotaReading struct {
	at, reset          int64
	used               float64
	usedAbs            *float64
	limit              *float64
	periodHours        float64
	resetAccuracy      string
	planType, planTier string
	isEntitlementReset bool
}

type trendsQuotaPoint struct {
	at      int64
	used    float64
	usedAbs *float64
	limit   *float64
	isReset bool
}

func detectCodexResetCreditConsumption(prev, cur *quota.CodexResetCreditsInfo, curAt int64) (idConsumed, countDropped bool) {
	if prev == nil || cur == nil || prev.Error != "" || cur.Error != "" {
		return false, false
	}
	if len(prev.Credits) > 0 {
		curIDs := make(map[string]struct{}, len(cur.Credits))
		for _, c := range cur.Credits {
			if c.ID != "" {
				curIDs[c.ID] = struct{}{}
			}
		}
		for _, c := range prev.Credits {
			if c.ID == "" {
				continue
			}
			if _, stillPresent := curIDs[c.ID]; !stillPresent {
				if c.ExpiresAtMS == nil || *c.ExpiresAtMS > curAt {
					return true, false
				}
			}
		}
		return false, false
	}
	return false, cur.AvailableCount < prev.AvailableCount
}

func detectClaudeResetGrantConsumption(prev, cur []quota.ClaudeResetGrant, window quota.QuotaWindow, curAt int64) bool {
	if len(prev) == 0 {
		return false
	}
	curByID := make(map[string]quota.ClaudeResetGrant, len(cur))
	for _, g := range cur {
		if g.ID != "" {
			curByID[g.ID] = g
		}
	}
	for _, pg := range prev {
		if pg.ID == "" || pg.ResetsLeft <= 0 {
			continue
		}
		applies := false
		if len(pg.Clears) == 0 {
			applies = window.Scope == "standard"
		} else {
			applies = slices.Contains(pg.Clears, window.ID)
		}
		if !applies {
			continue
		}
		if cg, found := curByID[pg.ID]; found {
			if cg.ResetsLeft < pg.ResetsLeft {
				return true
			}
		} else if pg.EndsAtMS == nil || *pg.EndsAtMS > curAt {
			return true
		}
	}
	return false
}

func trendsQuotaReadingMatchesCycle(source quota.QuotaWindow, cycleResetMS int64, read trendsQuotaReading) bool {
	if source.PeriodHours != nil && read.periodHours > 0 && *source.PeriodHours != read.periodHours {
		return false
	}
	tolerance := max(trendsQuotaCycleTolerance(source.ResetAccuracy), trendsQuotaCycleTolerance(read.resetAccuracy))
	diff := read.reset - cycleResetMS
	return -tolerance <= diff && diff <= tolerance
}

func trendsQuotaLimitChanged(prev, cur *float64) bool {
	if prev == nil || cur == nil || *prev <= 0 || *cur <= 0 {
		return false
	}
	return math.Abs(*cur-*prev) / *prev > 0.01
}

func trendsQuotaPoints(
	window TrendsQuotaWindowDTO,
	source quota.QuotaWindow,
	observation *quota.NormalizedQuota,
	windowAt int64,
	reads []trendsQuotaReading,
	cycles []quota.CycleCalibration,
	live int,
	hasOwnerSwitch bool,
	ownerBoundaryAtMS int64,
) ([]trendsQuotaPoint, bool) {
	pointsByTime := map[int64]trendsQuotaPoint{}
	hasDiscontinuity := hasOwnerSwitch && ownerBoundaryAtMS > window.CycleStartMS
	// Find the latest reading in this cycle with a different plan/tier so that a round-trip
	// plan switch (e.g. Plus -> Pro -> Plus) cuts off all pre-transition points cleanly.
	var planCutoffAtMS int64
	hasPlanCutoff := false
	if observation.Plan != nil {
		for _, read := range reads {
			if read.at < window.CycleStartMS || read.at >= windowAt {
				continue
			}
			if read.reset != window.CycleResetMS && !trendsQuotaReadingMatchesCycle(source, window.CycleResetMS, read) {
				continue
			}
			if read.planType != observation.Plan.PlanType || read.planTier != observation.Plan.Tier {
				if !hasPlanCutoff || read.at > planCutoffAtMS {
					planCutoffAtMS = read.at
					hasPlanCutoff = true
				}
			}
		}
		if hasPlanCutoff {
			hasDiscontinuity = true
		}
	}
	if live >= 0 && quota.SameCalibrationPlan(cycles[live], observation.Plan) {
		for _, point := range cycles[live].Points {
			if point.ObservedAtMS < window.CycleStartMS || point.ObservedAtMS > windowAt {
				continue
			}
			if hasOwnerSwitch && point.ObservedAtMS < ownerBoundaryAtMS {
				continue
			}
			if hasPlanCutoff && point.ObservedAtMS <= planCutoffAtMS {
				continue
			}
			pointsByTime[point.ObservedAtMS] = trendsQuotaPoint{at: point.ObservedAtMS, used: point.UsedPercent}
		}
	}
	for _, read := range reads {
		if read.at < window.CycleStartMS || read.at > windowAt {
			continue
		}
		if read.reset != window.CycleResetMS && !trendsQuotaReadingMatchesCycle(source, window.CycleResetMS, read) {
			continue
		}
		if hasPlanCutoff && read.at <= planCutoffAtMS {
			continue
		}
		if observation.Plan != nil && (read.planType != observation.Plan.PlanType || read.planTier != observation.Plan.Tier) {
			continue
		}
		existing := pointsByTime[read.at]
		pt := trendsQuotaPoint{
			at:      read.at,
			used:    read.used,
			usedAbs: read.usedAbs,
			limit:   read.limit,
			isReset: existing.isReset || read.isEntitlementReset,
		}
		pointsByTime[read.at] = pt
	}
	latest := pointsByTime[windowAt]
	latest.at = windowAt
	latest.used = window.UsedPercent
	if source.Used != nil {
		latest.usedAbs = source.Used
	}
	if source.Limit != nil {
		latest.limit = source.Limit
	}
	pointsByTime[windowAt] = latest

	points := make([]trendsQuotaPoint, 0, len(pointsByTime))
	for _, pt := range pointsByTime {
		points = append(points, pt)
	}
	slices.SortFunc(points, func(left, right trendsQuotaPoint) int { return cmp.Compare(left.at, right.at) })

	// Mark segment reset boundaries consistently across percentage drops (>1.0%, matching
	// quota.capacityResetTolerancePercent), entitlement redemptions, and limit changes.
	for i := 1; i < len(points); i++ {
		prev, cur := points[i-1], &points[i]
		if cur.isReset {
			continue
		}
		if trendsQuotaLimitChanged(prev.limit, cur.limit) {
			// A recharge/top-up that expands Limit while keeping Used monotonic can be
			// re-normalized in computeTrendsQuotaForecast without throwing away prior history.
			if prev.usedAbs == nil || cur.usedAbs == nil || *cur.usedAbs < *prev.usedAbs-1e-6 {
				cur.isReset = true
			}
			continue
		}
		if isTrendsQuotaMidCycleReset(prev.used, cur.used) {
			cur.isReset = true
		}
	}
	return points, hasDiscontinuity
}

func isTrendsQuotaMidCycleReset(prev, cur float64) bool {
	drop := prev - cur
	if drop <= 1.0 {
		return false
	}
	// Dropping all the way to ~0% is always a real reset, even from low usage (e.g. 4% -> 0%).
	if cur <= 0.5 {
		return true
	}
	// Otherwise require a material absolute (>= 10pp) or relative (>= 25% of prior reading)
	// drop so minor upstream calibration revisions (e.g. 96.8% -> 94.5%) stay smooth.
	return drop >= 10.0 || (prev >= 4.0 && drop >= 0.25*prev)
}

func isCountedLimitTopUp(prev, cur trendsQuotaPoint) bool {
	return trendsQuotaLimitChanged(prev.limit, cur.limit) &&
		prev.usedAbs != nil && cur.usedAbs != nil &&
		*cur.usedAbs >= *prev.usedAbs-1e-6
}

func trendsQuotaActiveSegment(points []trendsQuotaPoint) ([]trendsQuotaPoint, bool) {
	for index := len(points) - 1; index > 0; index-- {
		prev, cur := points[index-1], points[index]
		if cur.isReset {
			return points[index:], true
		}
		// Keep counted-limit top-ups (Limit expanded with monotonic Used) in the active
		// segment so trendsQuotaNormalizeActiveLimit can rebase prior readings onto the new Limit.
		if isCountedLimitTopUp(prev, cur) {
			continue
		}
		if isTrendsQuotaMidCycleReset(prev.used, cur.used) {
			return points[index:], true
		}
	}
	return points, false
}

// trendsQuotaNormalizeActiveLimit handles counted-limit recharge cards where Limit
// increases mid-cycle while cumulative Used keeps climbing monotonically. When all
// points in active carry Used and the latest reading carries Limit, re-projecting
// historical points onto the new Limit yields an immediately accurate post-topup
// burn rate instead of discarding history or seeing a negative percentage slope.
func trendsQuotaNormalizeActiveLimit(active []trendsQuotaPoint, hasDiscontinuity bool) ([]trendsQuotaPoint, bool) {
	if len(active) < 2 {
		return active, hasDiscontinuity
	}
	lastLimitChange := -1
	for i := 1; i < len(active); i++ {
		if trendsQuotaLimitChanged(active[i-1].limit, active[i].limit) {
			lastLimitChange = i
		}
	}
	if lastLimitChange < 0 {
		return active, hasDiscontinuity
	}
	targetLimit := active[len(active)-1].limit
	if targetLimit == nil || *targetLimit <= 0 {
		return active[lastLimitChange:], true
	}
	canRenormalize := true
	for i, pt := range active {
		if pt.usedAbs == nil || *pt.usedAbs < 0 {
			canRenormalize = false
			break
		}
		if i > 0 && *pt.usedAbs < *active[i-1].usedAbs-1e-6 {
			canRenormalize = false
			break
		}
	}
	if !canRenormalize {
		return active[lastLimitChange:], true
	}
	out := make([]trendsQuotaPoint, len(active))
	for i, pt := range active {
		out[i] = pt
		out[i].used = min(100, max(0, *pt.usedAbs / *targetLimit * 100))
	}
	return out, hasDiscontinuity
}

type trendsQuotaForecastInput struct {
	cycleStartMS     int64
	cycleResetMS     int64
	observedAtMS     int64
	actualEndMS      int64
	usedPercent      float64
	hasDiscontinuity bool
	points           []trendsQuotaPoint
	snapshotPhysical TrendsUsageTotalsDTO
	postPhysical     TrendsUsageTotalsDTO
	isFeature        bool
	isApproximate    bool
}

type trendsQuotaForecastResult struct {
	burnRatePerHour      *float64
	projectedEndPercent  *float64
	projectedExhaustAtMS *int64
	status               string
}

func trendsQuotaMinEvidenceSpans(spanMS int64) (minNormal, minModerate, minFast int64) {
	const (
		minuteMS = int64(time.Minute / time.Millisecond)
		hourMS   = repository.HourBucketMS
	)
	minNormal = min(spanMS/5, min(4*hourMS, max(10*minuteMS, spanMS/40)))
	minNormal = max(minuteMS, minNormal)
	minModerate = min(minNormal, min(spanMS/8, min(2*hourMS, max(10*minuteMS, spanMS/80))))
	minModerate = max(minuteMS, minModerate)
	minFast = min(minModerate, min(spanMS/10, min(hourMS, max(5*minuteMS, spanMS/100))))
	minFast = max(minuteMS, minFast)
	return minNormal, minModerate, minFast
}

func trendsQuotaPhysicalMeasurePair(snap, post TrendsUsageTotalsDTO) (snapVal, postVal float64) {
	if snap.Requests > 0 && post.Requests > 0 &&
		snap.CostedRequests >= snap.Requests && post.CostedRequests >= post.Requests &&
		snap.CostNanos > 0 && post.CostNanos > 0 {
		return float64(snap.CostNanos), float64(post.CostNanos)
	}
	if snap.NetTokens > 0 && post.NetTokens > 0 {
		return float64(snap.NetTokens), float64(post.NetTokens)
	}
	if snap.TotalTokens > 0 && post.TotalTokens > 0 {
		return float64(snap.TotalTokens), float64(post.TotalTokens)
	}
	if snap.Requests > 0 && post.Requests > 0 {
		return float64(snap.Requests), float64(post.Requests)
	}
	return 0, 0
}

// computeTrendsQuotaForecast estimates the active burn rate and cycle-end projection
// using time-integrated weighting rather than raw snapshot-count medians:
//   - Intra-day windows (<48h) use continuous-time exponential decay (CT-EWMA), which is
//     invariant to irregular polling cadence, response-header bursts, flat heartbeats,
//     and 1% quantization ticks while adapting smoothly to session ramp-up or cooldown.
//   - Multi-day windows (>=48h) use 24-hour diurnal blocks with daily exponential decay
//     to eliminate workday/night oscillation and short-burst panic, blending smoothly into
//     short-horizon CT-EWMA during the final 12 hours before reset or imminent exhaustion.
//   - Discontinuities (mid-cycle resets, reset credits/grants, credential replacements,
//     plan upgrades, and recharge-card top-ups) isolate or re-normalize the active segment
//     so pre-event readings never distort post-event rates.
//   - Projected cycle-end usage is physically capped at 100%; windows projected to hit 100%
//     before reset report their exact ProjectedExhaustAtMS alongside status projected_exhaust.
func computeTrendsQuotaForecast(in trendsQuotaForecastInput) trendsQuotaForecastResult {
	result := trendsQuotaForecastResult{status: trendsQuotaNormal}
	spanMS := in.cycleResetMS - in.cycleStartMS
	if spanMS <= 0 || in.actualEndMS >= in.cycleResetMS {
		return result
	}

	active, hasSegmentReset := trendsQuotaActiveSegment(in.points)
	hasDiscontinuity := in.hasDiscontinuity || hasSegmentReset
	active, hasDiscontinuity = trendsQuotaNormalizeActiveLimit(active, hasDiscontinuity)
	seg := make([]trendsQuotaPoint, 0, len(active)+2)
	if !hasDiscontinuity && (len(active) == 0 || active[0].at > in.cycleStartMS) {
		seg = append(seg, trendsQuotaPoint{at: in.cycleStartMS, used: 0})
	}
	seg = append(seg, active...)
	if len(seg) == 0 {
		return result
	}
	// Smooth sub-1% upstream rounding dips backward from the authoritative endpoint
	// so intervals remain monotonically non-decreasing without shifting the final level.
	for i := len(seg) - 2; i >= 0; i-- {
		if seg[i].used > seg[i+1].used {
			seg[i].used = seg[i+1].used
		}
	}

	const hourMS = float64(repository.HourBucketMS)
	spanHours := float64(spanMS) / hourMS
	obsEnd := seg[len(seg)-1]
	obsSpanMS := obsEnd.at - seg[0].at
	obsDelta := max(0, obsEnd.used-seg[0].used)

	// Append a virtual post-observation interval [observedAtMS, actualEndMS] for rate
	// estimation when this window is locally driven and not a feature allowance.
	if gapMS := in.actualEndMS - obsEnd.at; gapMS > 0 && !in.isFeature {
		if in.postPhysical.Requests == 0 {
			if in.snapshotPhysical.Requests > 0 || obsEnd.used == 0 {
				seg = append(seg, trendsQuotaPoint{at: in.actualEndMS, used: obsEnd.used})
			}
		} else if obsDelta == 0 && (obsEnd.used == 0 || in.hasDiscontinuity) {
			// Local requests occurred after a 0% or post-reset flat observation before upstream ticked;
			// withhold projection rather than asserting a false 0%/h rate.
			return result
		} else if !in.isApproximate && obsDelta >= 2.0 && obsSpanMS > 0 && in.snapshotPhysical.Requests >= 3 {
			if snapM, postM := trendsQuotaPhysicalMeasurePair(in.snapshotPhysical, in.postPhysical); snapM > 0 && postM > 0 {
				rawDelta := obsDelta * (postM / snapM)
				obsAvgRate := obsDelta / (float64(obsSpanMS) / hourMS)
				maxPostRate := max(3.0*obsAvgRate, 100.0/max(1.0, spanHours))
				cappedDelta := min(rawDelta, maxPostRate*(float64(gapMS)/hourMS))
				if cappedDelta >= 0 && !math.IsNaN(cappedDelta) && !math.IsInf(cappedDelta, 0) {
					seg = append(seg, trendsQuotaPoint{at: in.actualEndMS, used: obsEnd.used + cappedDelta})
				}
			}
		}
	}
	if len(seg) < 2 {
		return result
	}

	evalEnd := seg[len(seg)-1]
	evalSpanMS := evalEnd.at - seg[0].at
	evalDelta := max(0, evalEnd.used-seg[0].used)
	minNormal, minModerate, minFast := trendsQuotaMinEvidenceSpans(spanMS)
	requiredSpan := minNormal
	switch {
	case evalDelta >= 10.0:
		requiredSpan = minFast
	case evalDelta >= 3.0:
		requiredSpan = minModerate
	}
	if evalSpanMS < requiredSpan {
		return result
	}

	// On intra-day windows (for example, a 5-hour window opened early by scheduled warmup),
	// drop an explicitly observed leading 0% prefix once sustained non-trivial burn starts.
	evalSeg := seg
	if spanHours < 48 && evalDelta >= 5.0 {
		lastZeroIdx := -1
		for i, pt := range evalSeg {
			if pt.used <= 0 {
				lastZeroIdx = i
			} else {
				break
			}
		}
		if lastZeroIdx > 0 && evalEnd.at-evalSeg[lastZeroIdx].at >= minModerate {
			evalSeg = evalSeg[lastZeroIdx:]
		}
	}

	remainingHours := float64(in.cycleResetMS-in.actualEndMS) / hourMS
	var rate float64
	var ok bool
	if spanHours < 48 {
		tauHours := min(6.0, max(0.25, 0.20*spanHours))
		rate, ok = trendsQuotaCTEwmaRate(evalSeg, tauHours)
	} else {
		tauDayHours := min(168.0, max(24.0, 0.25*spanHours))
		dailyRate, dailyOK := trendsQuotaDiurnalBlockRate(evalSeg, tauDayHours)
		if dailyOK {
			rate, ok = dailyRate, true
			if remainingHours < 12.0 {
				shortTau := min(4.0, max(1.0, 0.5*remainingHours))
				if shortRate, shortOK := trendsQuotaCTEwmaRate(evalSeg, shortTau); shortOK {
					alpha := 1.0 - remainingHours/12.0
					rate = (1.0-alpha)*dailyRate + alpha*shortRate
				}
			} else if dailyRate > 0 {
				// When exhaustion is already imminent (<12h away), an active faster session
				// will hit 100% before the next overnight trough; blend upward without letting
				// a short idle pause erase a multi-day exhaustion warning.
				hoursToExhaust := (100 - in.usedPercent) / dailyRate
				if hoursToExhaust > 0 && hoursToExhaust < 12.0 {
					shortTau := min(4.0, max(1.0, 0.5*hoursToExhaust))
					if shortRate, shortOK := trendsQuotaCTEwmaRate(evalSeg, shortTau); shortOK && shortRate > dailyRate {
						alpha := 0.75 * (1.0 - hoursToExhaust/12.0)
						rate = (1.0-alpha)*dailyRate + alpha*shortRate
					}
				}
			}
		}
	}
	if !ok || math.IsNaN(rate) || math.IsInf(rate, 0) {
		return result
	}
	rate = max(0, rate)
	rawProjected := in.usedPercent + rate*remainingHours
	if math.IsNaN(rawProjected) || math.IsInf(rawProjected, 0) {
		return result
	}
	projected := min(100.0, max(0.0, rawProjected))
	result.burnRatePerHour = &rate
	result.projectedEndPercent = &projected
	if rate > 0 {
		msToExhaustion := math.Ceil((100 - in.usedPercent) / rate * hourMS)
		if !math.IsNaN(msToExhaustion) && !math.IsInf(msToExhaustion, 0) && msToExhaustion >= 0 && msToExhaustion <= float64(trendsQuotaMaxProjectionHorizonMS) {
			projectedMS := max(in.actualEndMS+1, in.actualEndMS+int64(msToExhaustion))
			result.projectedExhaustAtMS = &projectedMS
			if projectedMS < in.cycleResetMS {
				result.status = trendsQuotaProjectedExhaust
			}
		}
	}
	// A credential that reset, upgraded, or switched owners mid-cycle already consumed
	// prior allowance and must not be mislabeled as underutilized.
	if !hasDiscontinuity && result.status == trendsQuotaNormal && float64(in.actualEndMS-in.cycleStartMS)/float64(spanMS) > 0.60 && projected < 35 {
		result.status = trendsQuotaUnderutilized
	}
	return result
}

func trendsQuotaCTEwmaRate(seg []trendsQuotaPoint, tauHours float64) (float64, bool) {
	if len(seg) < 2 || tauHours <= 0 {
		return 0, false
	}
	const hourMS = float64(repository.HourBucketMS)
	tEnd := seg[len(seg)-1].at
	var weightedBurn, weightedTime float64
	for i := 1; i < len(seg); i++ {
		dtHours := float64(seg[i].at-seg[i-1].at) / hourMS
		if dtHours <= 0 {
			continue
		}
		dy := max(0, seg[i].used-seg[i-1].used)
		ageEnd := float64(tEnd-seg[i].at) / hourMS
		u := dtHours / tauHours
		oneMinusExp := -math.Expm1(-u)
		decay := math.Exp(-ageEnd / tauHours)
		weightedBurn += dy * decay * (oneMinusExp / u)
		weightedTime += tauHours * decay * oneMinusExp
	}
	if weightedTime <= 0 {
		return 0, false
	}
	return weightedBurn / weightedTime, true
}

func trendsQuotaEvalCumulative(seg []trendsQuotaPoint, at int64) float64 {
	if at <= seg[0].at {
		return seg[0].used
	}
	last := seg[len(seg)-1]
	if at >= last.at {
		return last.used
	}
	idx, found := slices.BinarySearchFunc(seg, at, func(pt trendsQuotaPoint, target int64) int {
		return cmp.Compare(pt.at, target)
	})
	if found {
		return seg[idx].used
	}
	left, right := seg[idx-1], seg[idx]
	span := right.at - left.at
	if span <= 0 {
		return right.used
	}
	fraction := float64(at-left.at) / float64(span)
	return left.used + (right.used-left.used)*fraction
}

func trendsQuotaDiurnalBlockRate(seg []trendsQuotaPoint, tauDayHours float64) (float64, bool) {
	if len(seg) < 2 || tauDayHours <= 0 {
		return 0, false
	}
	const (
		hourMS = float64(repository.HourBucketMS)
		dayMS  = repository.DayBucketMS
	)
	tStart, tEnd := seg[0].at, seg[len(seg)-1].at
	if tEnd <= tStart {
		return 0, false
	}
	gamma := math.Exp(-24.0 / tauDayHours)
	weight := 1.0
	var weightedBurn, weightedHours float64
	for hi := tEnd; hi > tStart; hi -= dayMS {
		lo := max(tStart, hi-dayMS)
		delta := max(0, trendsQuotaEvalCumulative(seg, hi)-trendsQuotaEvalCumulative(seg, lo))
		hours := float64(hi-lo) / hourMS
		weightedBurn += weight * delta
		weightedHours += weight * hours
		weight *= gamma
		if weight < 1e-9 {
			break
		}
	}
	if weightedHours <= 0 {
		return 0, false
	}
	return weightedBurn / weightedHours, true
}

func trimForecastQuotaBuckets(buckets []TrendsQuotaBucketDTO, costNanos, costedReqs []int64) ([]TrendsQuotaBucketDTO, []int64, []int64) {
	keep := 0
	for keep < len(buckets) && !buckets[keep].IsForecast {
		keep++
	}
	if keep == len(buckets) {
		return buckets, costNanos, costedReqs
	}
	outBuckets := make([]TrendsQuotaBucketDTO, 0, keep)
	outCost := make([]int64, 0, keep)
	outCosted := make([]int64, 0, keep)
	for i, b := range buckets {
		if b.IsForecast {
			continue
		}
		outBuckets = append(outBuckets, b)
		if i < len(costNanos) {
			outCost = append(outCost, costNanos[i])
			outCosted = append(outCosted, costedReqs[i])
		}
	}
	return outBuckets, outCost, outCosted
}

func trendsQuotaCycleMeasurement(points []quota.CalibrationPoint) (quota.CalibrationPoint, *quota.CalibrationPoint) {
	start := 0
	for i := 1; i < len(points); i++ {
		if isTrendsQuotaMidCycleReset(points[i-1].UsedPercent, points[i].UsedPercent) {
			start = i
		}
	}
	var resetBase *quota.CalibrationPoint
	if start > 0 {
		base := points[start]
		resetBase = &base
	}
	for _, point := range points[start:] {
		if point.UsedPercent >= 100 {
			return point, resetBase
		}
	}
	return points[len(points)-1], resetBase
}

// Calibration preserves a cycle's total and cached reads after request detail
// disappears. Prefer the normalized net ratio from the usage that survives,
// since the calibration does not carry cache writes; flag reconstructed net
// tokens as approximate whenever calibration scales beyond surviving physical facts.
func mergeTrendsQuotaUsage(physical TrendsUsageTotalsDTO, usage quota.WindowUsage) (TrendsUsageTotalsDTO, bool) {
	net := int64(0)
	isNetApproximate := false
	if physical.TotalTokens > 0 {
		net = min(usage.Tokens, int64(math.Round(float64(physical.NetTokens)/float64(physical.TotalTokens)*float64(usage.Tokens))))
		isNetApproximate = usage.Tokens != physical.TotalTokens
	} else if usage.PromptTokens > 0 || usage.CachedTokens > 0 {
		net = max(0, usage.Tokens-usage.CachedTokens)
		isNetApproximate = usage.Tokens > 0
	} else if usage.Tokens > 0 {
		isNetApproximate = true
	}
	return TrendsUsageTotalsDTO{
		TrendsUsageGroupMeasuresDTO: TrendsUsageGroupMeasuresDTO{Requests: usage.Requests, TotalTokens: usage.Tokens, NetTokens: net, CostNanos: usage.CostNanos},
		PromptTokens:                max(usage.PromptTokens, physical.PromptTokens), CompletionTokens: physical.CompletionTokens,
		CacheReadTokens: max(usage.CachedTokens, physical.CacheReadTokens), CostedRequests: usage.PricedRequests,
	}, isNetApproximate
}

const trendsQuotaMaxInt64Exclusive = float64(uint64(1) << 63)

func trendsQuotaCurrentCycle(w *trendsQuotaPreparedWindow, actualPhysical, snapshotPhysical TrendsUsageTotalsDTO, isApproximate bool) TrendsQuotaCycleHistoryDTO {
	if !w.hasMidCycleReset {
		return trendsQuotaCycle(w.start, w.dto.CycleResetMS, w.used, actualPhysical, snapshotPhysical, true, isApproximate, w.supportsCapacity)
	}
	result := TrendsQuotaCycleHistoryDTO{
		CycleStartMS: w.start, CycleResetMS: w.dto.CycleResetMS, IsCurrent: true, UsedPercent: w.used,
		ActualRequests: actualPhysical.Requests, ActualNetTokens: actualPhysical.NetTokens, ActualTotalTokens: actualPhysical.TotalTokens,
		IsApproximate: isApproximate,
	}
	if w.supportsCapacity && w.dto.Capacity != nil && w.dto.Capacity.Basis == quota.CapacityBasisCurrentWindow {
		req, tok := w.dto.Capacity.Requests, w.dto.Capacity.Tokens
		result.FullRequests, result.FullTotalTokens, result.FullCostNanos = &req, &tok, w.dto.Capacity.CostNanos
		dUsed := w.used - w.activeStartUsed
		if !isApproximate && dUsed >= 0.01 && w.activeSnapshotPhysical.NetTokens > 0 &&
			(w.activeSnapshotPhysical.PromptTokens > 0 || w.activeSnapshotPhysical.CompletionTokens > 0 || w.activeSnapshotPhysical.CacheReadTokens > 0) {
			value := math.Round(float64(w.activeSnapshotPhysical.NetTokens) * 100 / dUsed)
			if !math.IsNaN(value) && !math.IsInf(value, 0) && value >= 0 && value < trendsQuotaMaxInt64Exclusive {
				net := max(w.activeSnapshotPhysical.NetTokens, int64(value))
				result.FullNetTokens = &net
			}
		}
	}
	return result
}

func trendsQuotaPriorCycle(pc trendsQuotaPriorCycleAcc, actualPhysical TrendsUsageTotalsDTO, isApproximate, supportsCapacity bool) TrendsQuotaCycleHistoryDTO {
	if pc.resetBase == nil {
		return trendsQuotaCycle(pc.cycleStartMS, pc.cycleResetMS, pc.lastPoint.UsedPercent, actualPhysical, actualPhysical, false, isApproximate, supportsCapacity)
	}
	result := TrendsQuotaCycleHistoryDTO{
		CycleStartMS: pc.cycleStartMS, CycleResetMS: pc.cycleResetMS, IsCurrent: false, UsedPercent: pc.lastPoint.UsedPercent,
		ActualRequests: actualPhysical.Requests, ActualNetTokens: actualPhysical.NetTokens, ActualTotalTokens: actualPhysical.TotalTokens,
		IsApproximate: isApproximate,
	}
	if !supportsCapacity {
		return result
	}
	dUsed := pc.lastPoint.UsedPercent - pc.resetBase.UsedPercent
	dUsage := quota.WindowUsage{
		Requests:       max(pc.lastPoint.Requests-pc.resetBase.Requests, 0),
		PricedRequests: max(pc.lastPoint.PricedRequests-pc.resetBase.PricedRequests, 0),
		Tokens:         max(pc.lastPoint.Tokens-pc.resetBase.Tokens, 0),
		CostNanos:      max(pc.lastPoint.CostNanos-pc.resetBase.CostNanos, 0),
	}
	if capacity := quota.ScaleWindowCapacity(quota.CapacityBasisCurrentWindow, dUsed, dUsage); capacity != nil {
		result.FullRequests, result.FullTotalTokens, result.FullCostNanos = &capacity.Requests, &capacity.Tokens, capacity.CostNanos
	}
	return result
}

func trendsQuotaCycle(start, reset int64, used float64, actualPhysical, snapshotPhysical TrendsUsageTotalsDTO, isCurrent, isApproximate, supportsCapacity bool) TrendsQuotaCycleHistoryDTO {
	result := TrendsQuotaCycleHistoryDTO{
		CycleStartMS: start, CycleResetMS: reset, IsCurrent: isCurrent, UsedPercent: used,
		ActualRequests: actualPhysical.Requests, ActualNetTokens: actualPhysical.NetTokens, ActualTotalTokens: actualPhysical.TotalTokens,
		IsApproximate: isApproximate,
	}
	if !supportsCapacity {
		return result
	}
	usage := quota.WindowUsage{Requests: snapshotPhysical.Requests, Tokens: snapshotPhysical.TotalTokens, CostNanos: snapshotPhysical.CostNanos, PricedRequests: snapshotPhysical.CostedRequests}
	if capacity := quota.ScaleWindowCapacity(quota.CapacityBasisCurrentWindow, used, usage); capacity != nil {
		result.FullRequests, result.FullTotalTokens, result.FullCostNanos = &capacity.Requests, &capacity.Tokens, capacity.CostNanos
		value := math.Round(float64(snapshotPhysical.NetTokens) * 100 / used)
		if !math.IsNaN(value) && !math.IsInf(value, 0) && value >= 0 && value < trendsQuotaMaxInt64Exclusive &&
			(snapshotPhysical.PromptTokens > 0 || snapshotPhysical.CompletionTokens > 0 || snapshotPhysical.CacheReadTokens > 0) {
			net := max(snapshotPhysical.NetTokens, int64(value))
			result.FullNetTokens = &net
		}
	}
	return result
}

func trendsQuotaGrid(start, reset, measuredTo int64, zone *time.Location) []TrendsQuotaBucketDTO {
	const hour = repository.HourBucketMS
	span := reset - start
	var step int64
	switch {
	case span <= 6*hour:
		step = repository.QuarterHourBucketMS
	case span <= 48*hour:
		step = hour
	case span <= 12*repository.DayBucketMS:
		step = 6 * hour
	case span <= 21*repository.DayBucketMS:
		step = 12 * hour
	case span > 55*repository.DayBucketMS:
		step = (span + 54) / 55
	}
	buckets := make([]TrendsQuotaBucketDTO, 0, 56)
	for cursor := start; cursor < reset; {
		end := reset
		if step > 0 {
			end = min(end, start+((cursor-start)/step+1)*step)
		} else {
			at := time.UnixMilli(cursor)
			day := insightsBucketDay.bucketStart(at, zone)
			end = min(end, insightsBucketDay.next(day, zone).UnixMilli())
		}
		if cursor < measuredTo {
			end = min(end, measuredTo)
		}
		if end <= cursor {
			end = min(reset, cursor+repository.DayBucketMS)
		}
		buckets = append(buckets, TrendsQuotaBucketDTO{StartMS: cursor, EndMS: end, IsForecast: cursor >= measuredTo})
		cursor = end
	}
	return buckets
}

func fillTrendsQuotaBuckets(buckets []TrendsQuotaBucketDTO, bucketCostNanos, bucketCostedRequests []int64, readings []trendsQuotaPoint, window TrendsQuotaWindowDTO, measuredEndMS int64) {
	if len(buckets) == 0 {
		return
	}
	points := make([]trendsQuotaPoint, 1, len(readings)+1)
	points[0] = trendsQuotaPoint{at: window.CycleStartMS}
	for _, point := range readings {
		previous := &points[len(points)-1]
		if point.at == previous.at {
			*previous = point
			continue
		}
		points = append(points, point)
	}
	// Smooth sub-1% rounding dips within each continuous non-reset segment while
	// preserving genuine mid-cycle resets and keeping the final reading exact.
	segStart := 0
	for i := 1; i <= len(points); i++ {
		if i == len(points) || points[i].isReset || isTrendsQuotaMidCycleReset(points[i-1].used, points[i].used) {
			for j := i - 2; j >= segStart; j-- {
				if points[j].used > points[j+1].used {
					points[j].used = points[j+1].used
				}
			}
			segStart = i
		}
	}

	last := points[len(points)-1]
	forecastFrom := max(last.at, measuredEndMS)
	interpolate := func(at int64) float64 {
		if window.ExhaustedAtMS != nil && at >= *window.ExhaustedAtMS {
			return 100
		}
		if at >= last.at {
			if at <= forecastFrom || window.BurnRatePerHour == nil {
				return last.used
			}
			return min(100, last.used+*window.BurnRatePerHour*float64(at-forecastFrom)/float64(repository.HourBucketMS))
		}
		for idx := 1; idx < len(points); idx++ {
			right, left := points[idx], points[idx-1]
			if at > right.at {
				continue
			}
			if at == right.at {
				return right.used
			}
			if right.isReset || right.used < left.used {
				return left.used
			} // An observed reset or top-up is a step, not negative consumption.
			totalWeights := trendsQuotaWeights(buckets, bucketCostNanos, bucketCostedRequests, left.at, right.at)
			partialWeights := trendsQuotaWeights(buckets, bucketCostNanos, bucketCostedRequests, left.at, at)
			fraction := float64(at-left.at) / float64(right.at-left.at)
			switch {
			case totalWeights.requests > 0 && totalWeights.costed >= totalWeights.requests-1e-9 && totalWeights.cost > 0:
				fraction = partialWeights.cost / totalWeights.cost
			case totalWeights.net > 0:
				fraction = partialWeights.net / totalWeights.net
			case totalWeights.total > 0:
				fraction = partialWeights.total / totalWeights.total
			case totalWeights.requests > 0:
				fraction = partialWeights.requests / totalWeights.requests
			}
			return left.used + (right.used-left.used)*min(1, max(0, fraction))
		}
		return last.used
	}
	previous := points[0].used
	for index := range buckets {
		bucket := &buckets[index]
		bucket.UsedPercent = interpolate(bucket.EndMS)
		bucket.DeltaPercent = max(0, bucket.UsedPercent-previous)
		previous = bucket.UsedPercent
	}
}

type trendsQuotaWeightSum struct {
	cost, costed, net, total, requests float64
}

func trendsQuotaWeights(buckets []TrendsQuotaBucketDTO, bucketCostNanos, bucketCostedRequests []int64, fromMS, toMS int64) trendsQuotaWeightSum {
	var sum trendsQuotaWeightSum
	for i, bucket := range buckets {
		if bucket.IsForecast || bucket.StartMS >= toMS {
			break
		}
		overlap := min(toMS, bucket.EndMS) - max(fromMS, bucket.StartMS)
		if overlap <= 0 {
			continue
		}
		weight := float64(overlap) / float64(bucket.EndMS-bucket.StartMS)
		sum.net += weight * float64(bucket.NetTokens)
		sum.total += weight * float64(bucket.TotalTokens)
		sum.requests += weight * float64(bucket.Requests)
		if i < len(bucketCostNanos) {
			sum.cost += weight * float64(bucketCostNanos[i])
			sum.costed += weight * float64(bucketCostedRequests[i])
		}
	}
	return sum
}
