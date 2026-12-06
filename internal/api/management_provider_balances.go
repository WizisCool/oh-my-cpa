package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/providerid"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
	"github.com/oh-my-cpa/oh-my-cpa/internal/security"
)

const (
	deepSeekBalanceEndpoint  = "https://api.deepseek.com/user/balance"
	openRouterCreditsURL     = "https://openrouter.ai/api/v1/credits"
	openCodeGoUsageURL       = "https://opencode.ai/inference/go/v1/usage"
	providerBalanceTimeout   = 15 * time.Second
	providerBalanceMaxBytes  = 1 * 1024 * 1024
	providerBalanceRedirects = 5
	providerBalanceMaxDraft  = 20
	providerBalanceWorkers   = 4
)

var (
	errProviderBalanceInvalidProxy = errors.New("invalid proxy URL")
	errProviderBalanceRedirect     = errors.New("provider balance redirect refused")
	errKeyIndexRequiresProvider    = errors.New("provider_id is required when key_index is set")
	errInvalidBalanceKeyIndex      = errors.New("key_index must not be negative")
	errBalanceKeyNotFound          = errors.New("provider key not found")
	errProviderBalanceDisabled     = errors.New("provider is disabled")
	errProviderBalanceKeyAmbiguous = errors.New("multiple legacy balance keys exist on members of this connection; save the connection's account key to resolve")

	balanceCurrencyPattern = regexp.MustCompile(`^[A-Z]{2,10}$`)
	balanceDecimalPattern  = regexp.MustCompile(`^-?\d+(?:\.\d+)?$`)
)

// DeepSeekCurrencyBalanceDTO represents one currency bucket returned by DeepSeek's balance API.
type DeepSeekCurrencyBalanceDTO struct {
	Currency        string `json:"currency"`
	TotalBalance    string `json:"total_balance"`
	GrantedBalance  string `json:"granted_balance"`
	ToppedUpBalance string `json:"topped_up_balance"`
}

// DeepSeekBalanceDTO reports DeepSeek account availability and per-currency balance breakdown.
type DeepSeekBalanceDTO struct {
	IsAvailable bool                         `json:"is_available"`
	Balances    []DeepSeekCurrencyBalanceDTO `json:"balances"`
}

// OpenRouterCreditsDTO reports the account credits OpenRouter's credits API returns for a
// management key: what was purchased, what was spent, and the difference left to spend.
type OpenRouterCreditsDTO struct {
	TotalCredits     float64 `json:"total_credits"`
	TotalUsage       float64 `json:"total_usage"`
	RemainingCredits float64 `json:"remaining_credits"`
}

// OpenCodeGoMeterDTO reports one OpenCode Go usage limit: the share used and when it resets.
type OpenCodeGoMeterDTO struct {
	UsedPercent int   `json:"used_percent"`
	IsLimited   bool  `json:"is_limited"`
	ResetsAtMS  int64 `json:"resets_at_ms"`
}

// OpenCodeGoUsageDTO reports the OpenCode Go subscription's three usage limits for one API key.
type OpenCodeGoUsageDTO struct {
	Rolling OpenCodeGoMeterDTO `json:"rolling"`
	Weekly  OpenCodeGoMeterDTO `json:"weekly"`
	Monthly OpenCodeGoMeterDTO `json:"monthly"`
}

// ProviderKeyBalanceDTO reports the latest cached or freshly queried balance reading for one provider key.
type ProviderKeyBalanceDTO struct {
	KeyIndex     int                   `json:"key_index"`
	KeyMask      string                `json:"key_mask"`
	Status       string                `json:"status"`
	ObservedAtMS int64                 `json:"observed_at_ms,omitempty"`
	Error        string                `json:"error,omitempty"`
	HTTPStatus   int                   `json:"http_status,omitempty"`
	DeepSeek     *DeepSeekBalanceDTO   `json:"deepseek,omitempty"`
	OpenRouter   *OpenRouterCreditsDTO `json:"openrouter,omitempty"`
	OpenCodeGo   *OpenCodeGoUsageDTO   `json:"opencode_go,omitempty"`
}

// ProviderBalanceItemDTO groups balance and limit readings for one recognized official AI provider.
type ProviderBalanceItemDTO struct {
	ProviderID       string                  `json:"provider_id"`
	OfficialProvider string                  `json:"official_provider"`
	DisplayName      string                  `json:"display_name"`
	BaseURL          string                  `json:"base_url"`
	Disabled         bool                    `json:"disabled,omitempty"`
	Keys             []ProviderKeyBalanceDTO `json:"keys"`
}

// DeepSeekHolidayYearDTO lists the Chinese statutory days off for a published year.
type DeepSeekHolidayYearDTO struct {
	Year    int      `json:"year"`
	OffDays []string `json:"off_days"`
}

// ProviderBalancesResponseDTO returns observed balance and limit records for recognized official providers.
type ProviderBalancesResponseDTO struct {
	Providers        []ProviderBalanceItemDTO `json:"providers"`
	PersistError     string                   `json:"persist_error,omitempty"`
	DeepSeekHolidays []DeepSeekHolidayYearDTO `json:"deepseek_holidays,omitempty"`
}

// RefreshProviderBalanceKeyInputDTO specifies one unsaved draft key for ad-hoc balance verification.
type RefreshProviderBalanceKeyInputDTO struct {
	KeyIndex *int   `json:"key_index,omitempty"`
	APIKey   string `json:"api_key"`
	ProxyURL string `json:"proxy_url,omitempty"`
}

// RefreshProviderBalancesRequestDTO selects either stored providers to refresh or an unsaved draft key set to inspect.
// A draft for a provider whose balance needs an account key (OpenRouter) carries that key in
// balance_key and no API keys.
type RefreshProviderBalancesRequestDTO struct {
	ProviderID  string   `json:"provider_id,omitempty"`
	ProviderIDs []string `json:"provider_ids,omitempty"`
	// IncludeDisabled permits querying a disabled stored provider, used for manual checks inside the editor drawer.
	IncludeDisabled bool                                `json:"include_disabled,omitempty"`
	BaseURL         string                              `json:"base_url,omitempty"`
	APIKey          string                              `json:"api_key,omitempty"`
	ProxyURL        string                              `json:"proxy_url,omitempty"`
	KeyIndex        *int                                `json:"key_index,omitempty"`
	Keys            []RefreshProviderBalanceKeyInputDTO `json:"keys,omitempty"`
	BalanceKey      string                              `json:"balance_key,omitempty"`
}

type cachedProviderKeyBalance struct {
	OfficialProvider string                `json:"official_provider"`
	Status           string                `json:"status"`
	ObservedAtMS     int64                 `json:"observed_at_ms,omitempty"`
	Error            string                `json:"error,omitempty"`
	HTTPStatus       int                   `json:"http_status,omitempty"`
	DeepSeek         *DeepSeekBalanceDTO   `json:"deepseek,omitempty"`
	OpenRouter       *OpenRouterCreditsDTO `json:"openrouter,omitempty"`
	OpenCodeGo       *OpenCodeGoUsageDTO   `json:"opencode_go,omitempty"`
}

type balanceRouteMode uint8

const (
	routeInherited balanceRouteMode = iota
	routeDirect
	routeExplicitProxy
)

type balanceRouteSpec struct {
	mode           balanceRouteMode
	inheritedProxy *url.URL
	inheritedErr   error
	cacheIdentity  string
}

type balanceKeySpec struct {
	index       int
	disabled    bool
	apiKey      string
	proxyURL    string
	route       balanceRouteSpec
	fingerprint string
	mask        string
}

type balanceProviderTarget struct {
	providerID string
	spec       providerid.Spec
	name       string
	baseURL    string
	disabled   bool
	keys       []balanceKeySpec
}

// @Summary List cached official provider balances
// @Description Return the latest cached balance and usage-limit observations for enabled official DeepSeek and OpenCode Go providers and enabled OpenRouter providers with a stored management key (or a single named provider including disabled ones), without making outbound requests to those providers. Includes available Chinese holiday calendars for DeepSeek pricing windows.
// @Tags Providers
// @Produce json
// @Security CookieAuth
// @Param provider_id query string false "Optional provider ID to read cached balance for a single provider, including disabled connections"
// @Param connection query boolean false "Return balance observations by CPA configuration group"
// @Success 200 {object} ProviderBalancesResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 409 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/management/providers/balances [get]
func (h *Handler) listProviderBalances(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	client, ok := h.managementClientOrError(writer, request)
	if !ok {
		return
	}
	items, known := h.readProviderItemsWithStatus(request.Context(), client)
	if !known && len(items) == 0 {
		writeCPAFacadeError(writer, errors.New("upstream providers unavailable"))
		return
	}

	var (
		targets      []balanceProviderTarget
		ambiguousIDs map[string]bool
	)
	if isConnectionRequest(request) {
		targets, ambiguousIDs, _ = h.balanceTargetsFromGroupedProviders(request.Context(), items)
	} else {
		targets, _ = h.balanceTargetsFromProviders(request.Context(), items)
	}
	// The price marker is independent of whether a connection may be read, so its calendar comes
	// from every recognized DeepSeek target before the list drops disabled balance rows.
	holidays := h.deepSeekHolidays(targets)
	providerID := strings.TrimSpace(request.URL.Query().Get("provider_id"))
	if providerID != "" && ambiguousIDs[providerID] {
		writeErrorCode(writer, http.StatusConflict, providerBalanceKeyAmbiguousCode, errProviderBalanceKeyAmbiguous.Error())
		return
	}
	targets = filterListedBalanceTargets(targets, providerID)
	if h.cfg.IsDemoMode {
		writeJSON(writer, http.StatusOK, ProviderBalancesResponseDTO{
			Providers:        h.demoProviderBalances(targets),
			DeepSeekHolidays: holidays,
		})
		return
	}

	cache, _ := h.loadProviderBalanceCache(request.Context())
	providers := make([]ProviderBalanceItemDTO, 0, len(targets))
	for _, target := range targets {
		providers = append(providers, projectProviderBalanceFromCache(target, cache))
	}
	writeJSON(writer, http.StatusOK, ProviderBalancesResponseDTO{Providers: providers, DeepSeekHolidays: holidays})
}

func (h *Handler) deepSeekHolidays(targets []balanceProviderTarget) []DeepSeekHolidayYearDTO {
	if !slices.ContainsFunc(targets, func(target balanceProviderTarget) bool {
		return target.spec.ID == providerid.IDDeepSeek
	}) {
		return nil
	}
	var calendars []DeepSeekHolidayYearDTO
	for _, data := range h.chineseHolidays.Available(h.now()) {
		calendars = append(calendars, DeepSeekHolidayYearDTO{Year: data.Number, OffDays: data.OffDays})
	}
	return calendars
}

func (h *Handler) RefreshChineseHolidays(ctx context.Context) {
	if err := h.chineseHolidays.Refresh(ctx, h.outboundTransport, h.now()); err != nil && ctx.Err() == nil {
		h.logger.Warn("refresh Chinese holiday calendar", "error", err)
	}
}

// @Summary Refresh official provider balances
// @Description Query DeepSeek's balance API or OpenCode Go's usage API with a provider's API keys, or OpenRouter's credits API with its stored management key, for enabled stored providers or an unsaved draft in the editor. Disabled stored providers are skipped or refused unless include_disabled is true.
// @Tags Providers
// @Accept json
// @Produce json
// @Security CookieAuth
// @Param body body RefreshProviderBalancesRequestDTO false "Optional stored provider ID(s) or unsaved draft credentials"
// @Param connection query boolean false "Refresh stored balance observations by CPA configuration group"
// @Success 200 {object} ProviderBalancesResponseDTO
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 404 {object} ErrorResponseDTO
// @Failure 409 {object} ErrorResponseDTO
// @Failure 413 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/management/providers/balances/refresh [post]
func (h *Handler) refreshProviderBalances(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	var req RefreshProviderBalancesRequestDTO
	if err := decodeOptionalManagementJSON(writer, request, 64*1024, &req); err != nil {
		return
	}

	isDraftRequest := strings.TrimSpace(req.BaseURL) != "" ||
		strings.TrimSpace(req.APIKey) != "" ||
		strings.TrimSpace(req.ProxyURL) != "" ||
		strings.TrimSpace(req.BalanceKey) != "" ||
		len(req.Keys) > 0
	if isDraftRequest {
		h.refreshDraftProviderBalances(writer, request, req)
		return
	}

	client, ok := h.managementClientOrError(writer, request)
	if !ok {
		return
	}
	items, known := h.readProviderItemsWithStatus(request.Context(), client)
	if !known && len(items) == 0 {
		writeCPAFacadeError(writer, errors.New("upstream providers unavailable"))
		return
	}

	var (
		allTargets   []balanceProviderTarget
		ambiguousIDs map[string]bool
	)
	if isConnectionRequest(request) {
		allTargets, ambiguousIDs, _ = h.balanceTargetsFromGroupedProviders(request.Context(), items)
	} else {
		allTargets, _ = h.balanceTargetsFromProviders(request.Context(), items)
	}
	selectedTargets, err := filterBalanceTargets(allTargets, ambiguousIDs, req)
	if err != nil {
		if errors.Is(err, errKeyIndexRequiresProvider) {
			writeErrorCode(writer, http.StatusBadRequest, "provider_id_required", err.Error())
			return
		}
		if errors.Is(err, errInvalidBalanceKeyIndex) {
			writeErrorCode(writer, http.StatusBadRequest, "invalid_key_index", err.Error())
			return
		}
		if errors.Is(err, errBalanceKeyNotFound) {
			writeErrorCode(writer, http.StatusNotFound, "provider_key_not_found", err.Error())
			return
		}
		if errors.Is(err, errProviderBalanceKeyAmbiguous) {
			writeErrorCode(writer, http.StatusConflict, providerBalanceKeyAmbiguousCode, err.Error())
			return
		}
		if errors.Is(err, errProviderBalanceDisabled) {
			writeErrorCode(writer, http.StatusConflict, "provider_disabled", err.Error())
			return
		}
		writeErrorCode(writer, http.StatusNotFound, "provider_not_found", err.Error())
		return
	}

	auditTarget := "all"
	if id := strings.TrimSpace(req.ProviderID); id != "" {
		auditTarget = id
	} else if len(req.ProviderIDs) == 1 {
		auditTarget = strings.TrimSpace(req.ProviderIDs[0])
	}
	response, err := h.refreshStoredProviderBalances(request.Context(), client, selectedTargets, auditTarget, func(action, targetType, targetID, result string, details map[string]any) error {
		return h.recordAudit(request, action, targetType, targetID, result, details)
	})
	if err != nil {
		writeAuditFailure(writer, "audit log failure; provider balance check aborted")
		return
	}
	response.DeepSeekHolidays = h.deepSeekHolidays(allTargets)
	writeJSON(writer, http.StatusOK, response)
}

func (h *Handler) refreshStoredProviderBalances(ctx context.Context, client *management.Client, targets []balanceProviderTarget, auditTarget string, audit providerAudit) (ProviderBalancesResponseDTO, error) {
	keyCount := 0
	for _, target := range targets {
		keyCount += len(target.keys)
	}
	if keyCount == 0 {
		cache, _ := h.loadProviderBalanceCache(ctx)
		out := make([]ProviderBalanceItemDTO, 0, len(targets))
		for _, target := range targets {
			out = append(out, projectProviderBalanceFromCache(target, cache))
		}
		return ProviderBalancesResponseDTO{Providers: out}, nil
	}

	if err := audit("provider.balance_check", "provider", auditTarget, "attempt", map[string]any{
		"provider_count": len(targets),
		"key_count":      keyCount,
	}); err != nil {
		return ProviderBalancesResponseDTO{}, err
	}

	results, okCount, errCount := h.executeBalanceTargets(ctx, targets)
	outcome := "success"
	if errCount > 0 && okCount == 0 {
		outcome = "failed"
	} else if errCount > 0 {
		outcome = "partial"
	}
	_ = audit("provider.balance_check", "provider", auditTarget, outcome, map[string]any{
		"provider_count": len(targets),
		"ok_count":       okCount,
		"error_count":    errCount,
	})

	response := ProviderBalancesResponseDTO{Providers: results}
	if err := h.persistProviderBalanceResults(ctx, client, targets, results); err != nil {
		response.PersistError = err.Error()
	}
	return response, nil
}

func (h *Handler) refreshDraftProviderBalances(writer http.ResponseWriter, request *http.Request, req RefreshProviderBalancesRequestDTO) {
	baseURL := strings.TrimSpace(req.BaseURL)
	if baseURL == "" {
		writeErrorCode(writer, http.StatusBadRequest, "unsupported_balance_provider", "base_url is required")
		return
	}
	spec, ok := providerid.RecognizeEndpoint(baseURL)
	if !ok || !spec.SupportsBalance {
		writeErrorCode(writer, http.StatusBadRequest, "unsupported_balance_provider", "base_url does not match an official balance-capable provider")
		return
	}

	draftKeys := make([]balanceKeySpec, 0)
	defaultProxy := strings.TrimSpace(req.ProxyURL)
	balanceKey, err := normalizeProviderBalanceKey(req.BalanceKey)
	if err != nil {
		writeErrorCode(writer, http.StatusBadRequest, "invalid_balance_key", err.Error())
		return
	}
	if spec.RequiresBalanceKey {
		// The account key alone reads the balance; the API keys that serve requests cannot.
		if balanceKey == "" {
			writeErrorCode(writer, http.StatusBadRequest, "balance_key_required", "balance_key is required for this provider")
			return
		}
		if strings.TrimSpace(req.APIKey) != "" || len(req.Keys) > 0 {
			writeErrorCode(writer, http.StatusBadRequest, "invalid_request", "api_key and keys do not apply to this provider")
			return
		}
		draftKeys = append(draftKeys, balanceKeySpec{
			apiKey:   balanceKey,
			proxyURL: defaultProxy,
			route:    h.resolveBalanceKeyRoute(request.Context(), spec.ID, defaultProxy),
			mask:     security.MaskSecret(balanceKey),
		})
	} else if balanceKey != "" {
		writeErrorCode(writer, http.StatusBadRequest, "invalid_request", "balance_key does not apply to this provider")
		return
	} else if strings.TrimSpace(req.APIKey) != "" && len(req.Keys) > 0 {
		writeErrorCode(writer, http.StatusBadRequest, "invalid_request", "api_key and keys cannot both be set")
		return
	} else if len(req.Keys) > 0 {
		if len(req.Keys) > providerBalanceMaxDraft {
			writeErrorCode(writer, http.StatusBadRequest, "too_many_keys", fmt.Sprintf("at most %d keys may be checked at once", providerBalanceMaxDraft))
			return
		}
		for pos, entry := range req.Keys {
			trimmedKey := strings.TrimSpace(entry.APIKey)
			if trimmedKey == "" {
				continue
			}
			keyIndex := pos
			if entry.KeyIndex != nil && *entry.KeyIndex >= 0 {
				keyIndex = *entry.KeyIndex
			}
			keyProxy := strings.TrimSpace(entry.ProxyURL)
			if keyProxy == "" {
				keyProxy = defaultProxy
			}
			draftKeys = append(draftKeys, balanceKeySpec{
				index:    keyIndex,
				apiKey:   trimmedKey,
				proxyURL: keyProxy,
				route:    h.resolveBalanceKeyRoute(request.Context(), spec.ID, keyProxy),
				mask:     security.MaskSecret(trimmedKey),
			})
		}
	} else if trimmedKey := strings.TrimSpace(req.APIKey); trimmedKey != "" {
		keyIndex := 0
		if req.KeyIndex != nil && *req.KeyIndex >= 0 {
			keyIndex = *req.KeyIndex
		}
		draftKeys = append(draftKeys, balanceKeySpec{
			index:    keyIndex,
			apiKey:   trimmedKey,
			proxyURL: defaultProxy,
			route:    h.resolveBalanceKeyRoute(request.Context(), spec.ID, defaultProxy),
			mask:     security.MaskSecret(trimmedKey),
		})
	}

	if len(draftKeys) == 0 {
		writeErrorCode(writer, http.StatusBadRequest, "api_key_required", "api_key is required")
		return
	}

	auditTarget := string(spec.ID)
	if err := h.recordAudit(request, "provider.balance_check", "provider", auditTarget, "attempt", map[string]any{
		"official_provider": string(spec.ID),
		"draft":             true,
		"key_count":         len(draftKeys),
	}); err != nil {
		writeAuditFailure(writer, "audit log failure; provider balance check aborted")
		return
	}

	target := balanceProviderTarget{
		providerID: "",
		spec:       spec,
		name:       spec.DisplayName,
		baseURL:    security.PublicURL(baseURL),
		keys:       draftKeys,
	}
	results, okCount, errCount := h.executeBalanceTargets(request.Context(), []balanceProviderTarget{target})
	outcome := "success"
	if errCount > 0 && okCount == 0 {
		outcome = "failed"
	} else if errCount > 0 {
		outcome = "partial"
	}
	_ = h.recordAudit(request, "provider.balance_check", "provider", auditTarget, outcome, map[string]any{
		"official_provider": string(spec.ID),
		"draft":             true,
		"ok_count":          okCount,
		"error_count":       errCount,
	})

	writeJSON(writer, http.StatusOK, ProviderBalancesResponseDTO{Providers: results})
}

func decodeOptionalManagementJSON(writer http.ResponseWriter, request *http.Request, limit int64, output any) error {
	request.Body = http.MaxBytesReader(writer, request.Body, limit)
	raw, err := io.ReadAll(request.Body)
	if err != nil {
		if maxBytes, tooLarge := isRequestBodyTooLarge(err); tooLarge {
			writeRequestBodyTooLarge(writer, maxBytes)
			return err
		}
		writeError(writer, http.StatusBadRequest, "invalid request body")
		return err
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(output); err != nil {
		writeError(writer, http.StatusBadRequest, "invalid request body")
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		writeError(writer, http.StatusBadRequest, "invalid request body")
		return errors.New("multiple JSON values")
	}
	return nil
}

// balanceTargetsFromProviders joins the provider list with what each balance is read with. The
// second result is false when the stored balance keys could not be read, so the targets are
// missing every provider that needs one and must not be taken as the active set.
func (h *Handler) balanceTargetsFromProviders(ctx context.Context, items []ProviderItemDTO) ([]balanceProviderTarget, bool) {
	targets := make([]balanceProviderTarget, 0)
	var (
		balanceKeys       map[string]string
		balanceKeysLoaded bool
		balanceKeysErr    error
	)
	for _, item := range items {
		spec, ok := providerid.RecognizeEndpoint(item.BaseURL)
		if !ok || !spec.SupportsBalance {
			continue
		}
		if spec.RequiresBalanceKey {
			if !balanceKeysLoaded {
				balanceKeys, balanceKeysErr = h.loadProviderBalanceKeys(ctx)
				balanceKeysLoaded = true
			}
			// Without its account key the provider has no balance to show, so it is not a target.
			balanceKey := balanceKeys[item.ID]
			if balanceKey == "" {
				continue
			}
			route := h.resolveBalanceKeyRoute(ctx, spec.ID, "")
			targets = append(targets, balanceProviderTarget{
				providerID: item.ID,
				spec:       spec,
				name:       item.Name,
				baseURL:    security.PublicURL(item.BaseURL),
				disabled:   item.Disabled,
				keys: []balanceKeySpec{{
					apiKey:      balanceKey,
					route:       route,
					fingerprint: h.providerBalanceKeyFingerprint(spec.ID, balanceKey, route.cacheIdentity),
					mask:        security.MaskSecret(balanceKey),
				}},
			})
			continue
		}
		keys := make([]balanceKeySpec, 0, len(item.KeyEntries))
		for _, entry := range item.KeyEntries {
			trimmedKey := strings.TrimSpace(entry.APIKey)
			if trimmedKey == "" {
				continue
			}
			keyProxy := strings.TrimSpace(entry.ProxyURL)
			route := h.resolveBalanceKeyRoute(ctx, spec.ID, keyProxy)
			keys = append(keys, balanceKeySpec{
				index:       entry.Index,
				apiKey:      trimmedKey,
				proxyURL:    keyProxy,
				route:       route,
				fingerprint: h.providerBalanceKeyFingerprint(spec.ID, trimmedKey, route.cacheIdentity),
				mask:        security.MaskSecret(trimmedKey),
			})
		}
		if len(keys) == 0 && strings.TrimSpace(item.APIKey) != "" {
			trimmedKey := strings.TrimSpace(item.APIKey)
			route := h.resolveBalanceKeyRoute(ctx, spec.ID, "")
			keys = append(keys, balanceKeySpec{
				index:       0,
				apiKey:      trimmedKey,
				route:       route,
				fingerprint: h.providerBalanceKeyFingerprint(spec.ID, trimmedKey, route.cacheIdentity),
				mask:        security.MaskSecret(trimmedKey),
			})
		}
		targets = append(targets, balanceProviderTarget{
			providerID: item.ID,
			spec:       spec,
			name:       item.Name,
			baseURL:    security.PublicURL(item.BaseURL),
			disabled:   item.Disabled,
			keys:       keys,
		})
	}
	return targets, balanceKeysErr == nil
}

// balanceTargetsFromGroupedProviders classifies each runtime member by its own
// effective endpoint BEFORE folding results under the CPA configuration group's
// anchor ID, preserving group-relative key indices so a relay sibling inside a
// mixed-endpoint native group is never misclassified or sent to an official
// balance endpoint. For account-key providers (OpenRouter), the anchor's stored
// key is authoritative, a single unambiguous legacy continuation key is reused,
// and conflicting legacy keys are reported in ambiguousIDs rather than chosen
// silently.
func (h *Handler) balanceTargetsFromGroupedProviders(ctx context.Context, rawItems []ProviderItemDTO) ([]balanceProviderTarget, map[string]bool, bool) {
	targets := make([]balanceProviderTarget, 0)
	var (
		balanceKeys       map[string]string
		balanceKeysLoaded bool
		balanceKeysErr    error
		ambiguousIDs      map[string]bool
	)
	loadBalanceKeys := func() map[string]string {
		if !balanceKeysLoaded {
			balanceKeys, balanceKeysErr = h.loadProviderBalanceKeys(ctx)
			balanceKeysLoaded = true
		}
		return balanceKeys
	}

	for start := 0; start < len(rawItems); {
		end := start + 1
		for end < len(rawItems) && rawItems[end].isGroupContinuation {
			end++
		}
		members := rawItems[start:end]
		start = end
		anchor := members[0]

		if len(members) == 1 {
			single, ok := h.balanceTargetsFromProviders(ctx, members)
			if !ok {
				balanceKeysErr = errors.New("load balance keys failed")
			}
			targets = append(targets, single...)
			continue
		}

		memberIDs := make([]string, len(members))
		for i, m := range members {
			memberIDs[i] = m.ID
		}

		type groupedSpecAcc struct {
			spec     providerid.Spec
			baseURL  string
			disabled bool
			keys     []balanceKeySpec
		}
		var (
			specOrder []providerid.ID
			bySpec    = make(map[providerid.ID]*groupedSpecAcc)
			acctSpecs = make(map[providerid.ID]*groupedSpecAcc)
		)
		keyOffset := 0
		for _, member := range members {
			spec, ok := providerid.RecognizeEndpoint(member.BaseURL)
			memberKeyCount := len(member.KeyEntries)
			if memberKeyCount == 0 && strings.TrimSpace(member.APIKey) != "" {
				memberKeyCount = 1
			}
			if ok && spec.SupportsBalance {
				if spec.RequiresBalanceKey {
					acc := acctSpecs[spec.ID]
					if acc == nil {
						acc = &groupedSpecAcc{
							spec:     spec,
							baseURL:  security.PublicURL(member.BaseURL),
							disabled: true,
						}
						acctSpecs[spec.ID] = acc
						specOrder = append(specOrder, spec.ID)
					}
					acc.disabled = acc.disabled && member.Disabled
				} else {
					acc := bySpec[spec.ID]
					if acc == nil {
						acc = &groupedSpecAcc{
							spec:     spec,
							baseURL:  security.PublicURL(member.BaseURL),
							disabled: true,
						}
						bySpec[spec.ID] = acc
						specOrder = append(specOrder, spec.ID)
					}
					acc.disabled = acc.disabled && member.Disabled
					if len(member.KeyEntries) > 0 {
						for ki, entry := range member.KeyEntries {
							trimmedKey := strings.TrimSpace(entry.APIKey)
							if trimmedKey == "" {
								continue
							}
							keyProxy := strings.TrimSpace(entry.ProxyURL)
							route := h.resolveBalanceKeyRoute(ctx, spec.ID, keyProxy)
							acc.keys = append(acc.keys, balanceKeySpec{
								index:       keyOffset + ki,
								disabled:    member.Disabled,
								apiKey:      trimmedKey,
								proxyURL:    keyProxy,
								route:       route,
								fingerprint: h.providerBalanceKeyFingerprint(spec.ID, trimmedKey, route.cacheIdentity),
								mask:        security.MaskSecret(trimmedKey),
							})
						}
					} else if trimmedKey := strings.TrimSpace(member.APIKey); trimmedKey != "" {
						route := h.resolveBalanceKeyRoute(ctx, spec.ID, "")
						acc.keys = append(acc.keys, balanceKeySpec{
							index:       keyOffset,
							disabled:    member.Disabled,
							apiKey:      trimmedKey,
							route:       route,
							fingerprint: h.providerBalanceKeyFingerprint(spec.ID, trimmedKey, route.cacheIdentity),
							mask:        security.MaskSecret(trimmedKey),
						})
					}
				}
			}
			keyOffset += memberKeyCount
		}

		for _, specID := range specOrder {
			if acc := acctSpecs[specID]; acc != nil {
				storedKeys := loadBalanceKeys()
				balanceKey, ambiguous := resolveGroupedBalanceKey(memberIDs, storedKeys)
				if ambiguous {
					if ambiguousIDs == nil {
						ambiguousIDs = make(map[string]bool)
					}
					ambiguousIDs[anchor.ID] = true
					continue
				}
				if balanceKey == "" {
					continue
				}
				route := h.resolveBalanceKeyRoute(ctx, acc.spec.ID, "")
				targets = append(targets, balanceProviderTarget{
					providerID: anchor.ID,
					spec:       acc.spec,
					name:       anchor.Name,
					baseURL:    acc.baseURL,
					disabled:   acc.disabled,
					keys: []balanceKeySpec{{
						apiKey:      balanceKey,
						route:       route,
						fingerprint: h.providerBalanceKeyFingerprint(acc.spec.ID, balanceKey, route.cacheIdentity),
						mask:        security.MaskSecret(balanceKey),
					}},
				})
				continue
			}
			if acc := bySpec[specID]; acc != nil {
				targets = append(targets, balanceProviderTarget{
					providerID: anchor.ID,
					spec:       acc.spec,
					name:       anchor.Name,
					baseURL:    acc.baseURL,
					disabled:   acc.disabled,
					keys:       acc.keys,
				})
			}
		}
	}
	return targets, ambiguousIDs, balanceKeysErr == nil
}

func filterListedBalanceTargets(targets []balanceProviderTarget, providerID string) []balanceProviderTarget {
	out := make([]balanceProviderTarget, 0, len(targets))
	for _, target := range targets {
		if providerID != "" {
			if target.providerID == providerID {
				out = append(out, target)
			}
			continue
		}
		if target.disabled {
			continue
		}
		enabledKeys := make([]balanceKeySpec, 0, len(target.keys))
		for _, key := range target.keys {
			if !key.disabled {
				enabledKeys = append(enabledKeys, key)
			}
		}
		if len(enabledKeys) == 0 {
			continue
		}
		target.keys = enabledKeys
		out = append(out, target)
	}
	return out
}

func filterBalanceTargets(all []balanceProviderTarget, ambiguousIDs map[string]bool, req RefreshProviderBalancesRequestDTO) ([]balanceProviderTarget, error) {
	wanted := make(map[string]bool)
	if id := strings.TrimSpace(req.ProviderID); id != "" {
		wanted[id] = true
	}
	for _, id := range req.ProviderIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			wanted[trimmed] = true
		}
	}
	if len(wanted) == 0 {
		if req.KeyIndex != nil {
			return nil, errKeyIndexRequiresProvider
		}
		if req.IncludeDisabled {
			return all, nil
		}
		enabled := make([]balanceProviderTarget, 0, len(all))
		for _, target := range all {
			if target.disabled {
				continue
			}
			enabledKeys := make([]balanceKeySpec, 0, len(target.keys))
			for _, key := range target.keys {
				if !key.disabled {
					enabledKeys = append(enabledKeys, key)
				}
			}
			if len(enabledKeys) == 0 {
				continue
			}
			target.keys = enabledKeys
			enabled = append(enabled, target)
		}
		return enabled, nil
	}
	if req.KeyIndex != nil && *req.KeyIndex < 0 {
		return nil, errInvalidBalanceKeyIndex
	}
	if len(ambiguousIDs) > 0 {
		ambiguousMatched := make([]string, 0)
		for id := range wanted {
			if ambiguousIDs[id] {
				ambiguousMatched = append(ambiguousMatched, id)
			}
		}
		if len(ambiguousMatched) > 0 {
			slices.Sort(ambiguousMatched)
			return nil, fmt.Errorf("%w: %s", errProviderBalanceKeyAmbiguous, strings.Join(ambiguousMatched, ", "))
		}
	}
	disabledOnlyIDs := make(map[string]bool)
	enabledMatchedIDs := make(map[string]bool, len(wanted))
	foundIDs := make(map[string]bool, len(wanted))
	keyFoundForID := make(map[string]bool, len(wanted))
	filtered := make([]balanceProviderTarget, 0, len(wanted))
	for _, target := range all {
		if !wanted[target.providerID] {
			continue
		}
		foundIDs[target.providerID] = true
		// An omitted key_index reads every eligible key of the provider; a named one must exist.
		if req.KeyIndex != nil {
			var matchedKeys []balanceKeySpec
			var matchedDisabled bool
			for _, k := range target.keys {
				if k.index == *req.KeyIndex {
					if (target.disabled || k.disabled) && !req.IncludeDisabled {
						matchedDisabled = true
						continue
					}
					matchedKeys = append(matchedKeys, k)
				}
			}
			if matchedDisabled && len(matchedKeys) == 0 {
				keyFoundForID[target.providerID] = true
				disabledOnlyIDs[target.providerID] = true
				continue
			}
			if len(matchedKeys) == 0 {
				continue
			}
			keyFoundForID[target.providerID] = true
			enabledMatchedIDs[target.providerID] = true
			target.keys = matchedKeys
		} else if !req.IncludeDisabled {
			if target.disabled {
				disabledOnlyIDs[target.providerID] = true
				continue
			}
			enabledKeys := make([]balanceKeySpec, 0, len(target.keys))
			for _, k := range target.keys {
				if !k.disabled {
					enabledKeys = append(enabledKeys, k)
				}
			}
			if len(enabledKeys) == 0 {
				disabledOnlyIDs[target.providerID] = true
				continue
			}
			enabledMatchedIDs[target.providerID] = true
			target.keys = enabledKeys
		} else {
			enabledMatchedIDs[target.providerID] = true
		}
		filtered = append(filtered, target)
	}
	missing := make([]string, 0)
	for id := range wanted {
		if !foundIDs[id] {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		slices.Sort(missing)
		return nil, fmt.Errorf("balance-capable provider not found: %s", strings.Join(missing, ", "))
	}
	disabledIDs := make([]string, 0, len(disabledOnlyIDs))
	for id := range disabledOnlyIDs {
		if !enabledMatchedIDs[id] {
			disabledIDs = append(disabledIDs, id)
		}
	}
	if len(disabledIDs) > 0 {
		slices.Sort(disabledIDs)
		return nil, fmt.Errorf("%w: %s", errProviderBalanceDisabled, strings.Join(disabledIDs, ", "))
	}
	if req.KeyIndex != nil {
		for id := range wanted {
			if !keyFoundForID[id] {
				return nil, fmt.Errorf("%w: %s key %d", errBalanceKeyNotFound, id, *req.KeyIndex)
			}
		}
	}
	return filtered, nil
}

func officialBalanceEndpointFor(id providerid.ID) string {
	switch id {
	case providerid.IDOpenRouter:
		return openRouterCreditsURL
	case providerid.IDOpenCode:
		return openCodeGoUsageURL
	default:
		return deepSeekBalanceEndpoint
	}
}

func isDirectBalanceProxy(raw string) bool {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	return trimmed == "direct" || trimmed == "none"
}

func normalizeProviderBalanceProxy(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if isDirectBalanceProxy(trimmed) {
		return "direct"
	}
	if pURL, err := parseProviderBalanceProxy(trimmed); err == nil {
		return pURL.String()
	}
	return trimmed
}

func (h *Handler) resolveBalanceKeyRoute(ctx context.Context, id providerid.ID, rawProxy string) balanceRouteSpec {
	trimmed := strings.TrimSpace(rawProxy)
	if isDirectBalanceProxy(trimmed) {
		return balanceRouteSpec{
			mode:          routeDirect,
			cacheIdentity: "explicit:direct",
		}
	}
	if trimmed != "" {
		return balanceRouteSpec{
			mode:          routeExplicitProxy,
			cacheIdentity: "explicit:" + normalizeProviderBalanceProxy(trimmed),
		}
	}
	endpoint := officialBalanceEndpointFor(id)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return balanceRouteSpec{
			mode:          routeInherited,
			inheritedErr:  err,
			cacheIdentity: "inherited:unavailable",
		}
	}
	proxyURL, err := h.providerProxy()(req)
	if err != nil {
		return balanceRouteSpec{
			mode:          routeInherited,
			inheritedErr:  err,
			cacheIdentity: "inherited:unavailable",
		}
	}
	if proxyURL == nil {
		return balanceRouteSpec{
			mode:          routeInherited,
			cacheIdentity: "inherited:direct",
		}
	}
	return balanceRouteSpec{
		mode:           routeInherited,
		inheritedProxy: proxyURL,
		cacheIdentity:  "inherited:" + proxyURL.String(),
	}
}

func (h *Handler) providerBalanceKeyFingerprint(id providerid.ID, apiKey, routeIdentity string) string {
	trimmed := strings.TrimSpace(apiKey)
	if trimmed == "" || h.cipher == nil {
		return ""
	}
	fp, err := h.cipher.Fingerprint("provider-balance-key-v2", string(id), trimmed, routeIdentity)
	if err != nil {
		return ""
	}
	return fp
}

// loadProviderBalanceCache reads the cached readings. A missing document is an empty cache; a
// document that cannot be read or decoded is an error, so a write never replaces readings it
// could not see.
func (h *Handler) loadProviderBalanceCache(ctx context.Context) (map[string]cachedProviderKeyBalance, error) {
	if h.repo == nil {
		return nil, nil
	}
	raw, ok, err := h.repo.GetPreference(ctx, repository.PreferenceProviderBalances)
	if err != nil {
		return nil, err
	}
	if !ok || strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var decoded map[string]cachedProviderKeyBalance
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		return nil, err
	}
	return decoded, nil
}

func (h *Handler) persistProviderBalanceResults(
	ctx context.Context,
	client *management.Client,
	refreshedTargets []balanceProviderTarget,
	results []ProviderBalanceItemDTO,
) error {
	if h.repo == nil || h.cipher == nil {
		return nil
	}

	h.providerBalancesMu.Lock()
	defer h.providerBalancesMu.Unlock()

	stored, err := h.loadProviderBalanceCache(ctx)
	if err != nil {
		return errors.New("failed to read cached provider balances")
	}
	if stored == nil {
		stored = make(map[string]cachedProviderKeyBalance)
	}

	for ti, target := range refreshedTargets {
		if ti >= len(results) {
			break
		}
		resItem := results[ti]
		for ki, key := range target.keys {
			if key.fingerprint == "" || ki >= len(resItem.Keys) {
				continue
			}
			reading := resItem.Keys[ki]
			if reading.Status == "unfetched" {
				continue
			}
			if existing, exists := stored[key.fingerprint]; exists && existing.ObservedAtMS > reading.ObservedAtMS {
				continue
			}
			stored[key.fingerprint] = cachedProviderKeyBalance{
				OfficialProvider: string(target.spec.ID),
				Status:           reading.Status,
				ObservedAtMS:     reading.ObservedAtMS,
				Error:            reading.Error,
				HTTPStatus:       reading.HTTPStatus,
				DeepSeek:         reading.DeepSeek,
				OpenRouter:       reading.OpenRouter,
				OpenCodeGo:       reading.OpenCodeGo,
			}
		}
	}

	// Re-read the active provider inventory under the commit lock so concurrent additions
	// survive and partial CPA outages skip pruning rather than dropping unseen keys.
	// Union both flat and grouped balance fingerprints so a grouped OpenRouter account key
	// anchored on a relay member is retained alongside flat-mode readings.
	if client != nil {
		currentItems, known := h.readProviderItemsWithStatus(ctx, client)
		flatTargets, areFlatKeysKnown := h.balanceTargetsFromProviders(ctx, currentItems)
		groupedTargets, _, areGroupedKeysKnown := h.balanceTargetsFromGroupedProviders(ctx, currentItems)
		if known && areFlatKeysKnown && areGroupedKeysKnown {
			activeFingerprints := make(map[string]bool)
			for _, target := range flatTargets {
				for _, key := range target.keys {
					if key.fingerprint != "" {
						activeFingerprints[key.fingerprint] = true
					}
				}
			}
			for _, target := range groupedTargets {
				for _, key := range target.keys {
					if key.fingerprint != "" {
						activeFingerprints[key.fingerprint] = true
					}
				}
			}
			for fp := range stored {
				if !activeFingerprints[fp] {
					delete(stored, fp)
				}
			}
		}
	}

	encoded, err := json.Marshal(stored)
	if err != nil {
		return errors.New("failed to encode cached provider balances")
	}
	if len(encoded) > repository.MaxPreferenceValueBytes {
		return errors.New("provider balance cache exceeded storage limit")
	}
	if err := h.repo.PutPreference(ctx, repository.PreferenceProviderBalances, string(encoded)); err != nil {
		return errors.New("failed to save cached provider balances")
	}
	return nil
}

func projectProviderBalanceFromCache(target balanceProviderTarget, cache map[string]cachedProviderKeyBalance) ProviderBalanceItemDTO {
	keys := make([]ProviderKeyBalanceDTO, 0, len(target.keys))
	for _, key := range target.keys {
		if key.fingerprint != "" && cache != nil {
			if cached, ok := cache[key.fingerprint]; ok && cached.OfficialProvider == string(target.spec.ID) {
				keys = append(keys, ProviderKeyBalanceDTO{
					KeyIndex:     key.index,
					KeyMask:      key.mask,
					Status:       cached.Status,
					ObservedAtMS: cached.ObservedAtMS,
					Error:        cached.Error,
					HTTPStatus:   cached.HTTPStatus,
					DeepSeek:     cached.DeepSeek,
					OpenRouter:   cached.OpenRouter,
					OpenCodeGo:   cached.OpenCodeGo,
				})
				continue
			}
		}
		keys = append(keys, ProviderKeyBalanceDTO{
			KeyIndex: key.index,
			KeyMask:  key.mask,
			Status:   "unfetched",
		})
	}
	return ProviderBalanceItemDTO{
		ProviderID:       target.providerID,
		OfficialProvider: string(target.spec.ID),
		DisplayName:      target.name,
		BaseURL:          target.baseURL,
		Disabled:         target.disabled,
		Keys:             keys,
	}
}

// demoProviderBalances answers the demonstration with a fixed DeepSeek reading. Its fixture
// stores no OpenRouter management key, so DeepSeek is the only balance it can show.
func (h *Handler) demoProviderBalances(targets []balanceProviderTarget) []ProviderBalanceItemDTO {
	observedMS := h.now().Add(-4 * time.Minute).UnixMilli()
	out := make([]ProviderBalanceItemDTO, 0, len(targets))
	for _, target := range targets {
		if target.spec.ID != providerid.IDDeepSeek {
			continue
		}
		keys := make([]ProviderKeyBalanceDTO, 0, len(target.keys))
		for _, key := range target.keys {
			keys = append(keys, ProviderKeyBalanceDTO{
				KeyIndex:     key.index,
				KeyMask:      key.mask,
				Status:       "ok",
				ObservedAtMS: observedMS,
				DeepSeek: &DeepSeekBalanceDTO{
					IsAvailable: true,
					Balances: []DeepSeekCurrencyBalanceDTO{{
						Currency:        "CNY",
						TotalBalance:    "128.50",
						GrantedBalance:  "8.50",
						ToppedUpBalance: "120.00",
					}},
				},
			})
		}
		out = append(out, ProviderBalanceItemDTO{
			ProviderID:       target.providerID,
			OfficialProvider: string(target.spec.ID),
			DisplayName:      target.name,
			BaseURL:          target.baseURL,
			Disabled:         target.disabled,
			Keys:             keys,
		})
	}
	return out
}

func (h *Handler) executeBalanceTargets(ctx context.Context, targets []balanceProviderTarget) ([]ProviderBalanceItemDTO, int, int) {
	results := make([]ProviderBalanceItemDTO, len(targets))
	type job struct {
		targetIdx int
		keyIdx    int
		specID    providerid.ID
		key       balanceKeySpec
	}
	var jobs []job
	for ti, target := range targets {
		results[ti] = ProviderBalanceItemDTO{
			ProviderID:       target.providerID,
			OfficialProvider: string(target.spec.ID),
			DisplayName:      target.name,
			BaseURL:          target.baseURL,
			Disabled:         target.disabled,
			Keys:             make([]ProviderKeyBalanceDTO, len(target.keys)),
		}
		for ki, key := range target.keys {
			jobs = append(jobs, job{
				targetIdx: ti,
				keyIdx:    ki,
				specID:    target.spec.ID,
				key:       key,
			})
		}
	}

	var (
		mu       sync.Mutex
		okCount  int
		errCount int
		wg       sync.WaitGroup
		sem      = make(chan struct{}, providerBalanceWorkers)
	)
	for _, j := range jobs {
		wg.Add(1)
		go func(current job) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			reading := h.fetchSingleProviderKeyBalance(ctx, current.specID, current.key)
			mu.Lock()
			results[current.targetIdx].Keys[current.keyIdx] = reading
			if reading.Status == "ok" {
				okCount++
			} else if reading.Status == "error" {
				errCount++
			}
			mu.Unlock()
		}(j)
	}
	wg.Wait()
	return results, okCount, errCount
}

func (h *Handler) fetchSingleProviderKeyBalance(ctx context.Context, id providerid.ID, key balanceKeySpec) ProviderKeyBalanceDTO {
	nowMS := h.now().UnixMilli()
	reading := ProviderKeyBalanceDTO{
		KeyIndex:     key.index,
		KeyMask:      key.mask,
		ObservedAtMS: nowMS,
	}
	client, cleanup, err := h.balanceHTTPClient(key)
	if err != nil {
		reading.Status = "error"
		reading.Error = sanitizeBalanceClientError(err)
		return reading
	}
	defer cleanup()

	reqCtx, cancel := context.WithTimeout(ctx, providerBalanceTimeout)
	defer cancel()

	switch id {
	case providerid.IDDeepSeek:
		ds, statusCode, fetchErr := fetchDeepSeekBalance(reqCtx, client, key.apiKey)
		reading.HTTPStatus = statusCode
		if fetchErr != nil {
			reading.Status = "error"
			reading.Error = fetchErr.Error()
			return reading
		}
		reading.Status = "ok"
		reading.DeepSeek = ds
	case providerid.IDOpenRouter:
		orBal, statusCode, fetchErr := fetchOpenRouterCredits(reqCtx, client, key.apiKey)
		reading.HTTPStatus = statusCode
		if fetchErr != nil {
			reading.Status = "error"
			reading.Error = fetchErr.Error()
			return reading
		}
		reading.Status = "ok"
		reading.OpenRouter = orBal
	case providerid.IDOpenCode:
		usage, statusCode, fetchErr := fetchOpenCodeGoUsage(reqCtx, client, key.apiKey)
		reading.HTTPStatus = statusCode
		if fetchErr != nil {
			reading.Status = "error"
			reading.Error = fetchErr.Error()
			return reading
		}
		reading.Status = "ok"
		reading.OpenCodeGo = usage
	default:
		reading.Status = "error"
		reading.Error = "unsupported provider"
	}
	return reading
}

var errProviderBalanceOutboundUnavailable = errors.New("outbound proxy settings unavailable")

func sanitizeBalanceClientError(err error) string {
	if errors.Is(err, errProviderBalanceInvalidProxy) {
		return err.Error()
	}
	if errors.Is(err, errProviderBalanceOutboundUnavailable) {
		return errProviderBalanceOutboundUnavailable.Error()
	}
	return "invalid proxy configuration"
}

func (h *Handler) balanceHTTPClient(key balanceKeySpec) (*http.Client, func(), error) {
	cleanup := func() {}
	var transport http.RoundTripper

	switch key.route.mode {
	case routeDirect:
		if base, ok := h.outboundTransport.(*http.Transport); ok && base != nil {
			custom := base.Clone()
			custom.Proxy = nil
			transport = custom
			cleanup = custom.CloseIdleConnections
		} else if h.outboundTransport != nil {
			transport = h.outboundTransport
		} else {
			directTransport := &http.Transport{Proxy: nil}
			transport = directTransport
			cleanup = directTransport.CloseIdleConnections
		}
	case routeExplicitProxy:
		pURL, err := parseProviderBalanceProxy(key.proxyURL)
		if err != nil {
			return nil, cleanup, err
		}
		var custom *http.Transport
		if base, ok := h.outboundTransport.(*http.Transport); ok && base != nil {
			custom = base.Clone()
		} else {
			custom = &http.Transport{}
		}
		custom.Proxy = http.ProxyURL(pURL)
		transport = custom
		cleanup = custom.CloseIdleConnections
	default:
		if key.route.inheritedErr != nil {
			return nil, cleanup, errProviderBalanceOutboundUnavailable
		}
		if base, ok := h.outboundTransport.(*http.Transport); ok && base != nil {
			custom := base.Clone()
			if key.route.inheritedProxy != nil {
				custom.Proxy = http.ProxyURL(key.route.inheritedProxy)
			} else {
				custom.Proxy = nil
			}
			transport = custom
			cleanup = custom.CloseIdleConnections
		} else if h.outboundTransport != nil {
			transport = h.outboundTransport
		} else {
			defaultTransport := &http.Transport{}
			if key.route.inheritedProxy != nil {
				defaultTransport.Proxy = http.ProxyURL(key.route.inheritedProxy)
			} else {
				defaultTransport.Proxy = nil
			}
			transport = defaultTransport
			cleanup = defaultTransport.CloseIdleConnections
		}
	}

	return &http.Client{
		Timeout:       providerBalanceTimeout,
		Transport:     transport,
		CheckRedirect: sameOriginRedirectGuard(errProviderBalanceRedirect, providerBalanceRedirects),
	}, cleanup, nil
}

func parseProviderBalanceProxy(raw string) (*url.URL, error) {
	pURL, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || pURL.Host == "" {
		return nil, fmt.Errorf("%w: proxy URL is not a valid URL", errProviderBalanceInvalidProxy)
	}
	switch strings.ToLower(pURL.Scheme) {
	case "http", "https", "socks5", "socks5h":
		return pURL, nil
	default:
		return nil, fmt.Errorf("%w: unsupported proxy protocol", errProviderBalanceInvalidProxy)
	}
}

func fetchDeepSeekBalance(ctx context.Context, client *http.Client, apiKey string) (*DeepSeekBalanceDTO, int, error) {
	body, statusCode, err := performOfficialBalanceGET(ctx, client, deepSeekBalanceEndpoint, apiKey)
	if err != nil {
		return nil, statusCode, err
	}
	var payload struct {
		IsAvailable  *bool `json:"is_available"`
		BalanceInfos []struct {
			Currency        string `json:"currency"`
			TotalBalance    string `json:"total_balance"`
			GrantedBalance  string `json:"granted_balance"`
			ToppedUpBalance string `json:"topped_up_balance"`
		} `json:"balance_infos"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, statusCode, errors.New("invalid DeepSeek balance response")
	}
	if payload.IsAvailable == nil {
		return nil, statusCode, errors.New("DeepSeek balance response missing is_available")
	}
	balances := make([]DeepSeekCurrencyBalanceDTO, 0, len(payload.BalanceInfos))
	for _, info := range payload.BalanceInfos {
		currency, ok := validateBalanceCurrency(info.Currency)
		if !ok {
			return nil, statusCode, errors.New("invalid DeepSeek balance response")
		}
		total, ok := validateBalanceDecimal(info.TotalBalance)
		if !ok {
			return nil, statusCode, errors.New("invalid DeepSeek balance response")
		}
		granted, ok := validateBalanceDecimal(info.GrantedBalance)
		if !ok {
			return nil, statusCode, errors.New("invalid DeepSeek balance response")
		}
		toppedUp, ok := validateBalanceDecimal(info.ToppedUpBalance)
		if !ok {
			return nil, statusCode, errors.New("invalid DeepSeek balance response")
		}
		balances = append(balances, DeepSeekCurrencyBalanceDTO{
			Currency:        currency,
			TotalBalance:    total,
			GrantedBalance:  granted,
			ToppedUpBalance: toppedUp,
		})
	}
	return &DeepSeekBalanceDTO{
		IsAvailable: *payload.IsAvailable,
		Balances:    balances,
	}, statusCode, nil
}

// fetchOpenRouterCredits reads the account's purchased and spent credits. The endpoint answers
// only a management key; an ordinary API key is refused with 403.
func fetchOpenRouterCredits(ctx context.Context, client *http.Client, managementKey string) (*OpenRouterCreditsDTO, int, error) {
	body, statusCode, err := performOfficialBalanceGET(ctx, client, openRouterCreditsURL, managementKey)
	if err != nil {
		return nil, statusCode, err
	}
	var payload struct {
		Data *struct {
			TotalCredits *float64 `json:"total_credits"`
			TotalUsage   *float64 `json:"total_usage"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil ||
		payload.Data == nil ||
		payload.Data.TotalCredits == nil ||
		payload.Data.TotalUsage == nil ||
		!allFiniteFloats(*payload.Data.TotalCredits, *payload.Data.TotalUsage) {
		return nil, statusCode, errors.New("invalid OpenRouter credits response")
	}
	// Finite totals can still overflow when subtracted; a non-finite figure cannot be encoded.
	remaining := *payload.Data.TotalCredits - *payload.Data.TotalUsage
	if !allFiniteFloats(remaining) {
		return nil, statusCode, errors.New("invalid OpenRouter credits response")
	}
	return &OpenRouterCreditsDTO{
		TotalCredits:     *payload.Data.TotalCredits,
		TotalUsage:       *payload.Data.TotalUsage,
		RemainingCredits: remaining,
	}, statusCode, nil
}

// fetchOpenCodeGoUsage reads the Go subscription's 5-hour (rolling), weekly and monthly limits.
// A key without a Go subscription is refused with 403.
func fetchOpenCodeGoUsage(ctx context.Context, client *http.Client, apiKey string) (*OpenCodeGoUsageDTO, int, error) {
	body, statusCode, err := performOfficialBalanceGET(ctx, client, openCodeGoUsageURL, apiKey)
	if err != nil {
		return nil, statusCode, err
	}
	type meter struct {
		Status   string   `json:"status"`
		Percent  *float64 `json:"percent"`
		ResetsAt string   `json:"resetsAt"`
	}
	var payload struct {
		Usage *struct {
			Rolling *meter `json:"rolling"`
			Weekly  *meter `json:"weekly"`
			Monthly *meter `json:"monthly"`
		} `json:"usage"`
	}
	invalid := errors.New("invalid OpenCode Go usage response")
	if err := json.Unmarshal(body, &payload); err != nil || payload.Usage == nil {
		return nil, statusCode, invalid
	}
	parse := func(m *meter) (OpenCodeGoMeterDTO, bool) {
		if m == nil || m.Percent == nil || !allFiniteFloats(*m.Percent) || *m.Percent < 0 || *m.Percent > 100 {
			return OpenCodeGoMeterDTO{}, false
		}
		if m.Status != "ok" && m.Status != "rate-limited" {
			return OpenCodeGoMeterDTO{}, false
		}
		resetsAt, err := time.Parse(time.RFC3339Nano, m.ResetsAt)
		if err != nil {
			return OpenCodeGoMeterDTO{}, false
		}
		return OpenCodeGoMeterDTO{
			UsedPercent: int(math.Round(*m.Percent)),
			IsLimited:   m.Status == "rate-limited",
			ResetsAtMS:  resetsAt.UnixMilli(),
		}, true
	}
	rolling, okRolling := parse(payload.Usage.Rolling)
	weekly, okWeekly := parse(payload.Usage.Weekly)
	monthly, okMonthly := parse(payload.Usage.Monthly)
	if !okRolling || !okWeekly || !okMonthly {
		return nil, statusCode, invalid
	}
	return &OpenCodeGoUsageDTO{Rolling: rolling, Weekly: weekly, Monthly: monthly}, statusCode, nil
}

func validateBalanceCurrency(raw string) (string, bool) {
	code := strings.ToUpper(strings.TrimSpace(raw))
	return code, balanceCurrencyPattern.MatchString(code)
}

func validateBalanceDecimal(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) == 0 || len(trimmed) > 32 || !balanceDecimalPattern.MatchString(trimmed) {
		return "", false
	}
	parsed, err := strconv.ParseFloat(trimmed, 64)
	if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) {
		return "", false
	}
	return trimmed, true
}

func allFiniteFloats(values ...float64) bool {
	for _, v := range values {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return false
		}
	}
	return true
}

func performOfficialBalanceGET(ctx context.Context, client *http.Client, targetURL, apiKey string) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, 0, errors.New("failed to build balance request")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)

	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, formatBalanceTransportError(err)
	}
	defer resp.Body.Close()

	data, readErr := io.ReadAll(io.LimitReader(resp.Body, providerBalanceMaxBytes+1))
	if readErr != nil {
		return nil, resp.StatusCode, errors.New("failed to read balance response")
	}
	if len(data) > providerBalanceMaxBytes {
		return nil, resp.StatusCode, errors.New("upstream balance response exceeds limit")
	}
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode, formatUpstreamBalanceError(resp.StatusCode)
	}
	return data, resp.StatusCode, nil
}

func formatBalanceTransportError(err error) error {
	switch {
	case errors.Is(err, errProviderBalanceRedirect):
		return errProviderBalanceRedirect
	case errors.Is(err, context.DeadlineExceeded):
		return errors.New("balance request timed out")
	case errors.Is(err, context.Canceled):
		return errors.New("balance request canceled")
	default:
		return errors.New("upstream balance request failed")
	}
}

func formatUpstreamBalanceError(statusCode int) error {
	switch statusCode {
	case http.StatusUnauthorized:
		return fmt.Errorf("HTTP %d: unauthorized", statusCode)
	case http.StatusForbidden:
		return fmt.Errorf("HTTP %d: forbidden", statusCode)
	case http.StatusNotFound:
		return fmt.Errorf("HTTP %d: endpoint not found", statusCode)
	case http.StatusTooManyRequests:
		return fmt.Errorf("HTTP %d: rate limited", statusCode)
	default:
		if statusCode >= 500 && statusCode <= 599 {
			return fmt.Errorf("HTTP %d: upstream server error", statusCode)
		}
		return fmt.Errorf("HTTP %d: upstream request failed", statusCode)
	}
}
