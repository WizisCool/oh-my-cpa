package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/statecoord"
)

const (
	managementOverviewBucketCount   = 20
	managementOverviewBucketMinutes = 10
)

// managementOverviewResponse is deliberately a projection rather than a
// wrapper around any CPA response. In particular, it never contains the raw
// config, auth-file metadata, API-key usage map, or an upstream error body.
type managementOverviewResponse struct {
	Status        string                        `json:"status"`
	CPAConnected  bool                          `json:"cpa_connected"`
	CPABaseURL    string                        `json:"cpa_base_url,omitempty"`
	CPAInstanceID string                        `json:"cpa_instance_id,omitempty"`
	CPAInstance   string                        `json:"cpa_instance_name,omitempty"`
	OMCVersion    string                        `json:"omc_version,omitempty"`
	CPAVersion    string                        `json:"cpa_version,omitempty"`
	CPABuildDate  string                        `json:"cpa_build_date,omitempty"`
	Counts        managementOverviewCounts      `json:"counts"`
	Traffic       *managementOverviewTraffic    `json:"traffic"`
	Providers     []managementOverviewProvider  `json:"providers"`
	Credentials   *managementOverviewCredential `json:"credentials"`
	PartialErrors []string                      `json:"partial_errors"`
}

type managementOverviewCounts struct {
	ManagementKeys *int `json:"management_keys"`
	ProviderKeys   *int `json:"provider_keys"`
	Credentials    *int `json:"credentials"`
	Models         *int `json:"models"`
}

type managementOverviewBucket struct {
	Time    string `json:"time,omitempty"`
	Success int64  `json:"success"`
	Failed  int64  `json:"failed"`
}

type managementOverviewTraffic struct {
	BucketMinutes int                        `json:"bucket_minutes"`
	WindowMinutes int                        `json:"window_minutes"`
	Buckets       []managementOverviewBucket `json:"buckets"`
	TotalSuccess  int64                      `json:"total_success"`
	TotalFailure  int64                      `json:"total_failure"`
	Total         int64                      `json:"total"`
	SuccessRate   *float64                   `json:"success_rate"`
}

type managementOverviewProvider struct {
	ID          string                     `json:"id"`
	Credentials int                        `json:"credentials"`
	Success     int64                      `json:"success"`
	Failure     int64                      `json:"failure"`
	Total       int64                      `json:"total"`
	SuccessRate *float64                   `json:"success_rate"`
	Buckets     []managementOverviewBucket `json:"buckets"`
}

type managementOverviewCredential struct {
	Total       int                           `json:"total"`
	Active      int                           `json:"active"`
	Disabled    int                           `json:"disabled"`
	Unavailable int                           `json:"unavailable"`
	ByType      []managementOverviewTypeCount `json:"by_type"`
}

type managementOverviewTypeCount struct {
	Type  string `json:"type"`
	Count int    `json:"count"`
	// Disabled is how many of Count the gateway currently reports disabled. A
	// surface needs it to tell a channel switched off wholesale from one whose
	// remaining credentials still serve, which the total alone cannot say.
	Disabled int `json:"disabled"`
	// APIKeys is how many of Count are the runtime entries CPA lists for its
	// `{family}-api-key` configuration rather than auth files, and
	// APIKeysDisabled how many of those are disabled. CPA files both under the
	// family's type, so without the split a Codex OAuth channel would count every
	// configured Codex API key as one of its own credentials.
	APIKeys         int `json:"api_keys"`
	APIKeysDisabled int `json:"api_keys_disabled"`
}

// managementOverview returns a safe, read-only aggregation of the CPA
// management endpoints used by the dashboard. It is registered below the
// existing /api/v1 authentication middleware.
var errOverviewPartialTimeout = errors.New("overview partial timeout")

// @Summary Get management overview
// @Description Return a sanitized aggregation of CPA configuration counts, traffic, and credential health.
// @Tags Dashboard
// @Produce json
// @Security CookieAuth
// @Param If-None-Match header string false "ETag from a previous response"
// @Success 200 {object} managementOverviewResponse
// @Success 304 "Not Modified"
// @Failure 401 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Router /v1/management/overview [get]
func (h *Handler) managementOverview(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	response := managementOverviewResponse{
		Status:        "unconfigured",
		OMCVersion:    h.cfg.Version,
		Providers:     []managementOverviewProvider{},
		PartialErrors: []string{},
	}

	instance, err := h.repo.GetInstance(request.Context(), defaultInstanceID())
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) || strings.Contains(err.Error(), sql.ErrNoRows.Error()) {
			response.PartialErrors = append(response.PartialErrors, "instance: default CPA instance is not configured")
			writeJSON(writer, http.StatusOK, response)
			return
		}
		writeInternalError(writer, err)
		return
	}

	response.CPAInstanceID = instance.ID
	response.CPAInstance = instance.Name
	response.CPABaseURL = safeCPAURL(instance.BaseURL)

	client, err := h.clientForInstance(request.Context(), instance)
	if err != nil {
		response.Status = "disconnected"
		response.PartialErrors = append(response.PartialErrors, "connection: CPA is unavailable")
		writeJSON(writer, http.StatusOK, response)
		return
	}

	// Keep the aggregation bounded even if a caller disconnects or a CPA
	// endpoint stalls. Client-level timeouts remain the final safety net.
	timeout := h.cfg.RequestTimeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}

	loadOverview := func(loadCtx context.Context) (managementOverviewResponse, error) {
		opCtx, opCancel := context.WithTimeout(loadCtx, timeout)
		defer opCancel()
		res := response
		var (
			rawConfig          map[string]any
			configMeta         management.ResponseMeta
			configErr          error
			projectedKeyCounts bool
			projectedMgmtKeys  int
			projectedProvKeys  int
			authFiles          management.AuthFilesResponse
			authMeta           management.ResponseMeta
			authErr            error
			usage              management.APIKeyUsageResponse
			usageMeta          management.ResponseMeta
			usageErr           error
		)
		if h.stateCoord != nil {
			if env, ready, coordErr := statecoord.PeekTyped(h.stateCoord, func(state projectedConfigState, _ uint64) ([2]int, error) {
				if state.IsBaselineUnknown {
					return [2]int{}, errStateSliceUnavailable
				}
				mgmtCount := state.ManagementKeyCount
				if len(state.ClientKeys) > 0 || mgmtCount == 0 {
					mgmtCount = len(state.ClientKeys)
				}
				return [2]int{mgmtCount, state.ProviderKeyCount}, nil
			}); coordErr == nil && ready {
				projectedKeyCounts = true
				projectedMgmtKeys = env.Data[0]
				projectedProvKeys = env.Data[1]
			}
		}
		var group sync.WaitGroup
		if !projectedKeyCounts {
			group.Add(1)
			go func() {
				defer group.Done()
				rawConfig, configMeta, configErr = client.ConfigView(opCtx)
			}()
		}
		group.Add(2)
		go func() {
			defer group.Done()
			snap, err := h.readCachedAuthFilesSnapshot(opCtx, client)
			if err != nil {
				authErr = err
				return
			}
			authFiles = management.AuthFilesResponse{Files: snap.files}
			authMeta = snap.meta
		}()
		go func() {
			defer group.Done()
			usage, usageMeta, usageErr = client.APIKeyUsage(opCtx)
		}()
		group.Wait()

		authOK := authErr == nil
		usageOK := usageErr == nil
		// A cached coordinator projection supplies counts without an extra
		// ConfigView call, but must not report CPA as connected when neither
		// live upstream endpoint responded.
		configOK := (projectedKeyCounts && (authOK || usageOK)) || (!projectedKeyCounts && configErr == nil)
		successfulEndpoints := 0
		if configOK {
			successfulEndpoints++
			if projectedKeyCounts {
				res.Counts.ManagementKeys = intPointer(projectedMgmtKeys)
				res.Counts.ProviderKeys = intPointer(projectedProvKeys)
			} else {
				managementKeys, providerKeys := countConfiguredKeys(rawConfig)
				res.Counts.ManagementKeys = intPointer(managementKeys)
				res.Counts.ProviderKeys = intPointer(providerKeys)
			}
			// The management API does not provide a reliable global model count.
			// Keep this null instead of inferring one from aliases or credentials.
		} else if projectedKeyCounts {
			res.Counts.ManagementKeys = intPointer(projectedMgmtKeys)
			res.Counts.ProviderKeys = intPointer(projectedProvKeys)
		}
		if authOK {
			successfulEndpoints++
			res.Counts.Credentials = intPointer(len(authFiles.Files))
			res.Credentials = buildCredentialHealth(authFiles.Files)
		}
		if usageOK {
			successfulEndpoints++
		}

		if !projectedKeyCounts && !configOK {
			res.PartialErrors = append(res.PartialErrors, overviewError("config", configErr))
		}
		if !authOK {
			res.PartialErrors = append(res.PartialErrors, overviewError("auth-files", authErr))
		}
		if !usageOK {
			res.PartialErrors = append(res.PartialErrors, overviewError("api-key-usage", usageErr))
		}

		obsVersion, obsBuildDate, _ := client.ObservedGatewayMeta()
		if metaValue := safeVersionHeader(configMeta.Header); metaValue != "" {
			res.CPAVersion = metaValue
		} else if metaValue := safeVersionHeader(authMeta.Header); metaValue != "" {
			res.CPAVersion = metaValue
		} else if metaValue := safeVersionHeader(usageMeta.Header); metaValue != "" {
			res.CPAVersion = metaValue
		} else if obsVersion != "" {
			res.CPAVersion = obsVersion
		}
		if metaValue := safeBuildDateHeader(configMeta.Header); metaValue != "" {
			res.CPABuildDate = metaValue
		} else if metaValue := safeBuildDateHeader(authMeta.Header); metaValue != "" {
			res.CPABuildDate = metaValue
		} else if metaValue := safeBuildDateHeader(usageMeta.Header); metaValue != "" {
			res.CPABuildDate = metaValue
		} else if obsBuildDate != "" {
			res.CPABuildDate = obsBuildDate
		}

		if successfulEndpoints == 0 {
			res.Status = "disconnected"
		} else if successfulEndpoints == 3 {
			res.Status = "connected"
		} else {
			res.Status = "degraded"
		}
		res.CPAConnected = successfulEndpoints > 0

		if authOK || usageOK {
			res.Traffic, res.Providers = buildTrafficOverview(authOK, authFiles.Files, usageOK, usage)
		}
		if opCtx.Err() != nil {
			// Return partial timeout results directly without caching them.
			return res, errOverviewPartialTimeout
		}
		return res, nil
	}

	writeOverview := func(res managementOverviewResponse) {
		if res.Status == "connected" && len(res.PartialErrors) == 0 {
			h.writePrivateCachedJSON(writer, request, "management-overview", res)
			return
		}
		writeJSON(writer, http.StatusOK, res)
	}

	if h.readCaches != nil {
		key := h.readCacheStateKey(h.readCaches.authFilesGen.Load(), client.AuthFilesCacheGen()) + "|" + client.CacheScope()
		cached, cacheErr := h.readCaches.overview.GetOrLoad(request.Context(), key, h.readCacheTTL(2*time.Second), loadOverview)
		if cacheErr == nil || errors.Is(cacheErr, errOverviewPartialTimeout) {
			writeOverview(cached)
			return
		}
		if request.Context().Err() != nil {
			return
		}
	}
	computed, _ := loadOverview(request.Context())
	writeOverview(computed)
}

func intPointer(value int) *int { return &value }

func safeCPAURL(raw string) string {
	parsed, err := http.NewRequest(http.MethodGet, strings.TrimSpace(raw), nil)
	if err != nil || parsed.URL == nil || parsed.URL.Scheme == "" || parsed.URL.Host == "" {
		return ""
	}
	parsed.URL.User = nil
	parsed.URL.RawQuery = ""
	parsed.URL.ForceQuery = false
	parsed.URL.Fragment = ""
	return strings.TrimRight(parsed.URL.String(), "/")
}

func overviewError(endpoint string, err error) string {
	var httpErr *management.HTTPError
	if errors.As(err, &httpErr) {
		if httpErr.StatusCode == http.StatusNotFound || httpErr.StatusCode == http.StatusMethodNotAllowed {
			return fmt.Sprintf("%s: unsupported by CPA (HTTP %d)", endpoint, httpErr.StatusCode)
		}
		return fmt.Sprintf("%s: CPA returned HTTP %d", endpoint, httpErr.StatusCode)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return endpoint + ": CPA request timed out"
	}
	return endpoint + ": CPA unavailable"
}

func safeVersionHeader(headers http.Header) string {
	for _, name := range []string{
		"X-CPA-Version",
		"X-Server-Version",
	} {
		if value := strings.TrimSpace(headers.Get(name)); value != "" {
			return value
		}
	}
	return ""
}

func safeBuildDateHeader(headers http.Header) string {
	for _, name := range []string{
		"X-CPA-Build-Date",
		"X-Server-Build-Date",
	} {
		if value := strings.TrimSpace(headers.Get(name)); value != "" {
			return value
		}
	}
	return ""
}

// countConfiguredKeys counts client keys and upstream credentials in the v8
// view: client keys under `access.api-keys`, and one credential per key of each
// `api-keys.<family>` group.
func countConfiguredKeys(view map[string]any) (managementKeys, providerKeys int) {
	clientKeys, _ := management.ValueAt(view, management.CLIENT_KEYS_PATH)
	managementKeys = arrayLength(clientKeys)
	families, _ := view["api-keys"].(map[string]any)
	for family, groups := range families {
		groupList, _ := groups.([]any)
		// CPAMC presents each openai-compatibility group as one provider. Its
		// keys are credentials within that provider, not another provider row
		// in the top-level count.
		if family == "openai-compatibility" {
			providerKeys += len(groupList)
			continue
		}
		for _, group := range groupList {
			entry, _ := group.(map[string]any)
			providerKeys += arrayLength(entry["keys"])
		}
	}
	return managementKeys, providerKeys
}

func arrayLength(value any) int {
	switch values := value.(type) {
	case []any:
		return len(values)
	case []string:
		return len(values)
	default:
		return 0
	}
}

func buildCredentialHealth(files []management.AuthFile) *managementOverviewCredential {
	result := &managementOverviewCredential{
		ByType: []managementOverviewTypeCount{},
	}
	counts := make(map[string]int)
	disabledCounts := make(map[string]int)
	apiKeyCounts := make(map[string]int)
	apiKeyDisabledCounts := make(map[string]int)
	for _, file := range files {
		provider := overviewProviderID(file.Type, file.Provider)
		isAPIKey := isAPIKeyAuthFile(file)
		// The per-type tally counts every file, disabled ones included; the API-key
		// share is reported beside it rather than removed, so the health card's
		// per-type figures still add up to its total.
		counts[provider]++
		if isAPIKey {
			apiKeyCounts[provider]++
		}
		switch {
		case file.Disabled:
			result.Disabled++
			disabledCounts[provider]++
			if isAPIKey {
				apiKeyDisabledCounts[provider]++
			}
		case file.Unavailable:
			result.Unavailable++
		}
	}
	result.Total = len(files)
	result.Active = result.Total - result.Disabled - result.Unavailable
	if result.Active < 0 {
		result.Active = 0
	}
	for provider, count := range counts {
		result.ByType = append(result.ByType, managementOverviewTypeCount{
			Type:            provider,
			Count:           count,
			Disabled:        disabledCounts[provider],
			APIKeys:         apiKeyCounts[provider],
			APIKeysDisabled: apiKeyDisabledCounts[provider],
		})
	}
	sort.Slice(result.ByType, func(i, j int) bool {
		if result.ByType[i].Count != result.ByType[j].Count {
			return result.ByType[i].Count > result.ByType[j].Count
		}
		return result.ByType[i].Type < result.ByType[j].Type
	})
	return result
}

// isAPIKeyAuthFile reports whether an auth-files entry is the runtime entry CPA
// synthesizes for a configured API key rather than an OAuth or service-account
// file. CPA marks those with the `api_key` account type.
func isAPIKeyAuthFile(file management.AuthFile) bool {
	return strings.EqualFold(strings.TrimSpace(file.AccountType), "api_key")
}

func overviewProviderID(values ...string) string {
	for _, value := range values {
		if normalized := strings.ToLower(strings.TrimSpace(value)); normalized != "" && normalized != "empty" {
			if strings.HasPrefix(normalized, management.OpenAICompatibilityLabelPrefix) {
				return strings.TrimPrefix(normalized, management.OpenAICompatibilityLabelPrefix)
			}
			return normalized
		}
	}
	return "unknown"
}

type overviewTrafficAccumulator struct {
	credentials int
	success     int64
	failure     int64
	groups      [][]management.RecentRequest
}

func buildTrafficOverview(authOK bool, files []management.AuthFile, usageOK bool, usage management.APIKeyUsageResponse) (*managementOverviewTraffic, []managementOverviewProvider) {
	accumulators := make(map[string]*overviewTrafficAccumulator)
	allGroups := make([][]management.RecentRequest, 0)
	apiKeysFromUsage := make(map[string]struct{})

	accumulatorFor := func(provider string) *overviewTrafficAccumulator {
		if existing := accumulators[provider]; existing != nil {
			return existing
		}
		created := &overviewTrafficAccumulator{}
		accumulators[provider] = created
		return created
	}
	add := func(provider string, credentials int, success, failure int64, recent []management.RecentRequest) {
		accumulator := accumulatorFor(provider)
		accumulator.credentials += credentials
		accumulator.success += success
		accumulator.failure += failure
		if len(recent) > 0 {
			accumulator.groups = append(accumulator.groups, recent)
			allGroups = append(allGroups, recent)
		}
	}

	if usageOK {
		for provider, entries := range usage {
			providerID := overviewProviderID(provider)
			for compositeKey, entry := range entries {
				if apiKey := apiKeyFromCompositeKey(compositeKey); apiKey != "" {
					apiKeysFromUsage[apiKey] = struct{}{}
				}
				add(providerID, 1, entry.Success, entry.Failed, entry.RecentRequests)
			}
		}
	}
	if authOK {
		for _, file := range files {
			account := strings.TrimSpace(file.Account)
			if isAPIKeyAuthFile(file) && account != "" {
				if _, exists := apiKeysFromUsage[account]; exists {
					continue
				}
			}
			add(overviewProviderID(file.Type, file.Provider), 1, file.Success, file.Failed, file.RecentRequests)
		}
	}

	providers := make([]managementOverviewProvider, 0, len(accumulators))
	for id, accumulator := range accumulators {
		buckets := mergeOverviewRequestGroups(accumulator.groups)
		row := managementOverviewProvider{
			ID:          id,
			Credentials: accumulator.credentials,
			Success:     accumulator.success,
			Failure:     accumulator.failure,
			Total:       accumulator.success + accumulator.failure,
			Buckets:     convertOverviewBuckets(buckets),
		}
		if row.Total > 0 {
			rate := float64(row.Success) / float64(row.Total) * 100
			row.SuccessRate = &rate
		}
		providers = append(providers, row)
	}
	sort.Slice(providers, func(i, j int) bool {
		if providers[i].Total != providers[j].Total {
			return providers[i].Total > providers[j].Total
		}
		if providers[i].Credentials != providers[j].Credentials {
			return providers[i].Credentials > providers[j].Credentials
		}
		return providers[i].ID < providers[j].ID
	})

	trafficBuckets := mergeOverviewRequestGroups(allGroups)
	trafficSuccess, trafficFailure := sumOverviewRequestBuckets(trafficBuckets)
	traffic := &managementOverviewTraffic{
		BucketMinutes: managementOverviewBucketMinutes,
		WindowMinutes: managementOverviewBucketCount * managementOverviewBucketMinutes,
		Buckets:       convertOverviewBuckets(trafficBuckets),
		TotalSuccess:  trafficSuccess,
		TotalFailure:  trafficFailure,
	}
	traffic.Total = traffic.TotalSuccess + traffic.TotalFailure
	if traffic.Total > 0 {
		rate := float64(traffic.TotalSuccess) / float64(traffic.Total) * 100
		traffic.SuccessRate = &rate
	}
	return traffic, providers
}

func sumOverviewRequestBuckets(buckets []management.RecentRequest) (success, failure int64) {
	for _, bucket := range buckets {
		success += bucket.Success
		failure += bucket.Failed
	}
	return success, failure
}

func apiKeyFromCompositeKey(value string) string {
	separator := strings.IndexByte(value, '|')
	if separator < 0 || separator+1 >= len(value) {
		return ""
	}
	return strings.TrimSpace(value[separator+1:])
}

func mergeOverviewRequestGroups(groups [][]management.RecentRequest) []management.RecentRequest {
	if len(groups) == 0 {
		return make([]management.RecentRequest, managementOverviewBucketCount)
	}
	maxLength := 0
	for _, group := range groups {
		if len(group) > maxLength {
			maxLength = len(group)
		}
	}
	if maxLength > managementOverviewBucketCount {
		maxLength = managementOverviewBucketCount
	}
	merged := make([]management.RecentRequest, maxLength)
	for _, group := range groups {
		if len(group) > managementOverviewBucketCount {
			group = group[len(group)-managementOverviewBucketCount:]
		}
		tail := group
		if len(tail) > maxLength {
			tail = tail[len(tail)-maxLength:]
		}
		offset := maxLength - len(tail)
		for index, bucket := range tail {
			target := &merged[offset+index]
			target.Success += bucket.Success
			target.Failed += bucket.Failed
			if target.Time == "" {
				target.Time = bucket.Time
			}
		}
	}
	if len(merged) < managementOverviewBucketCount {
		padded := make([]management.RecentRequest, managementOverviewBucketCount)
		copy(padded[managementOverviewBucketCount-len(merged):], merged)
		return padded
	}
	return merged
}

func convertOverviewBuckets(input []management.RecentRequest) []managementOverviewBucket {
	result := make([]managementOverviewBucket, 0, len(input))
	for _, bucket := range input {
		result = append(result, managementOverviewBucket{
			Time:    bucket.Time,
			Success: bucket.Success,
			Failed:  bucket.Failed,
		})
	}
	return result
}
