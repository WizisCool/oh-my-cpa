package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/oh-my-cpa/oh-my-cpa/internal/exchangerate"
	"github.com/oh-my-cpa/oh-my-cpa/internal/quota"
	"github.com/oh-my-cpa/oh-my-cpa/internal/release"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
	"github.com/oh-my-cpa/oh-my-cpa/internal/timezone"
)

// knownPreferences is the whole public surface of the preferences API. The
// endpoint stores UI state, not application data, so a key has to be listed
// here before a browser can write it — otherwise this becomes an arbitrary
// blob store reachable through the session.
var knownPreferences = map[string]bool{
	repository.PreferenceDashboardRange:         true,
	repository.PreferenceInsightsRange:          true,
	repository.PreferenceLogFilters:             true,
	repository.PreferenceServiceLogFilters:      true,
	repository.PreferenceProviderIcons:          true,
	repository.PreferenceModelIcons:             true,
	repository.PreferenceProviderNames:          true,
	repository.PreferenceProviderWebsites:       true,
	repository.PreferenceUsageEventsView:        true,
	repository.PreferenceUsageEventsColumns:     true,
	repository.PreferenceOAuthManagementView:    true,
	repository.PreferenceProviderOrder:          true,
	repository.PreferenceProviderListView:       true,
	repository.PreferenceProviderBalancePins:    true,
	repository.PreferenceRoutingCardOrder:       true,
	repository.PreferenceCredentialOrder:        true,
	repository.PreferenceOAuthSectionOrder:      true,
	repository.PreferencePluginOrder:            true,
	repository.PreferenceWarmupTaskOrder:        true,
	repository.PreferenceTimezone:               true,
	repository.PreferenceDisplayCurrency:        true,
	repository.PreferenceTokenStyle:             true,
	repository.PreferenceTpsCalculationMode:     true,
	repository.PreferenceModelView:              true,
	repository.PreferenceHeatmapView:            true,
	repository.PreferenceRequestModelIcons:      true,
	repository.PreferenceDashboardComparison:    true,
	repository.PreferenceTheme:                  true,
	repository.PreferenceReducedMotion:          true,
	repository.PreferenceFonts:                  true,
	repository.PreferenceNavHidden:              true,
	repository.PreferenceNavOrder:               true,
	repository.PreferenceNavFolded:              true,
	repository.PreferenceSidebarCollapsed:       true,
	repository.PreferenceSidebarWidth:           true,
	repository.PreferenceDrawerWidths:           true,
	repository.PreferenceDashboardLayout:        true,
	repository.PreferenceDashboardOrder:         true,
	repository.PreferenceDashboardProviderOrder: true,
	repository.PreferencePlaygroundSession:      true,
	repository.PreferencePlaygroundPresets:      true,
	repository.PreferenceAgentTarget:            true,
	repository.PreferenceUpdateDismissals:       true,
	repository.PreferenceQuotaAutoRefresh:       true,
	repository.PreferenceQuotaAutoPause:         true,
	repository.PreferenceUpdateCheck:            true,
	repository.PreferenceExchangeRateRefresh:    true,
	repository.PreferenceOMCPluginSource:        true,
}

// heavyPreferenceKeys are large per-workspace documents (up to 1 MiB) that must
// never be read from SQLite or serialized into HTML bootstrap snapshots or hot
// cross-page preference reconciliations. They are loaded on demand via
// GET /api/v1/preferences/{key}.
var heavyPreferenceKeys = []string{
	repository.PreferencePlaygroundSession,
	repository.PreferencePlaygroundPresets,
}

// PreferenceListResponseDTO returns all allowlisted console UI preferences and the configured timezone.
// Each stored JSON document is kept as the client sent it; the console owns each key's shape while
// the server checks only that it parses.
type PreferenceListResponseDTO struct {
	Preferences map[string]any          `json:"preferences"`
	TimeZone    repository.TimezoneInfo `json:"time_zone"`
}

// PreferenceGetResponseDTO returns a single allowlisted console preference key and its JSON value.
type PreferenceGetResponseDTO struct {
	Key   string `json:"key"`
	Found bool   `json:"found"`
	Value any    `json:"value,omitempty"`
}

// PreferencePutResponseDTO returns the persisted preference key and JSON value.
type PreferencePutResponseDTO struct {
	Key   string `json:"key"`
	Value any    `json:"value"`
}

func parseExcludedPreferenceKeys(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var excluded []string
	seen := map[string]struct{}{}
	for _, part := range strings.Split(raw, ",") {
		key := strings.TrimSpace(part)
		if key == "" || !knownPreferences[key] {
			continue
		}
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		excluded = append(excluded, key)
	}
	return excluded
}

// @Summary List console preferences
// @Description Return allowlisted server-persisted UI preferences and the configured OMC timezone, optionally excluding large keys via comma-separated exclude query parameter.
// @Tags Preferences
// @Produce json
// @Security CookieAuth
// @Param exclude query string false "Comma-separated allowlisted preference keys to omit from the response"
// @Param If-None-Match header string false "ETag from a previous response"
// @Success 200 {object} PreferenceListResponseDTO
// @Success 304 "Not Modified"
// @Failure 401 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/preferences [get]
func (h *Handler) listPreferences(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	if h.repo == nil {
		writeError(writer, http.StatusServiceUnavailable, "database is unavailable")
		return
	}
	ctx, cancel := context.WithTimeout(request.Context(), h.queryTimeout())
	defer cancel()

	excluded := parseExcludedPreferenceKeys(request.URL.Query().Get("exclude"))
	dto, layoutRevision, err := h.loadPreferencesSnapshotExcluding(ctx, excluded...)
	if err != nil {
		writeInternalError(writer, fmt.Errorf("list preferences: %w", err))
		return
	}
	setProviderLayoutRevisionHeader(writer, layoutRevision)
	// Keep responses carrying user-authored Playground transcripts/prompts/custom bodies
	// strictly no-store; core preference reads that exclude heavyPreferenceKeys use
	// private ETag revalidation.
	for _, heavyKey := range heavyPreferenceKeys {
		if _, hasHeavy := dto.Preferences[heavyKey]; hasHeavy {
			writeJSON(writer, http.StatusOK, dto)
			return
		}
	}
	h.writePrivateCachedJSON(writer, request, "preferences", dto)
}

// @Summary Get a single console preference
// @Description Return a single allowlisted server-persisted console preference JSON document.
// @Tags Preferences
// @Produce json
// @Security CookieAuth
// @Param key path string true "Allowlisted preference key"
// @Param If-None-Match header string false "ETag from a previous response"
// @Success 200 {object} PreferenceGetResponseDTO
// @Success 304 "Not Modified"
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/preferences/{key} [get]
func (h *Handler) getPreference(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	key := chi.URLParam(request, "key")
	if !knownPreferences[key] {
		writeError(writer, http.StatusBadRequest, "unsupported preference key")
		return
	}
	if h.repo == nil {
		writeError(writer, http.StatusServiceUnavailable, "database is unavailable")
		return
	}
	ctx, cancel := context.WithTimeout(request.Context(), h.queryTimeout())
	defer cancel()

	var (
		raw            string
		found          bool
		layoutRevision uint64
		err            error
	)
	if isPositionalProviderOverlay(key) {
		// Read the positional overlay and provider layout revision in one SQLite
		// snapshot so a concurrent provider reorder cannot pair an old mapping
		// with a newer revision.
		rows, snapErr := h.repo.GetPreferencesByKeys(ctx, key, repository.PreferenceProviderLayoutRevision)
		if snapErr != nil {
			writeInternalError(writer, fmt.Errorf("get preference %q: %w", key, snapErr))
			return
		}
		raw, found = rows[key]
		layoutRevision = parseProviderLayoutRevision(rows[repository.PreferenceProviderLayoutRevision])
	} else {
		raw, found, err = h.repo.GetPreference(ctx, key)
		if err != nil {
			writeInternalError(writer, fmt.Errorf("get preference %q: %w", key, err))
			return
		}
	}
	dto := PreferenceGetResponseDTO{Key: key}
	if found && json.Valid([]byte(raw)) {
		dto.Found = true
		dto.Value = json.RawMessage(raw)
	}
	if isPositionalProviderOverlay(key) {
		setProviderLayoutRevisionHeader(writer, layoutRevision)
	}
	if slices.Contains(heavyPreferenceKeys, key) {
		writeJSON(writer, http.StatusOK, dto)
		return
	}
	h.writePrivateCachedJSON(writer, request, "preferences:"+key, dto)
}

// loadPreferencesSnapshotExcluding derives allowlisted preferences (omitting
// excludedKeys) and the provider layout revision from one ListPreferencesExcluding
// snapshot so positional overlays and revision headers cannot skew across concurrent
// provider reorders.
func (h *Handler) loadPreferencesSnapshotExcluding(ctx context.Context, excludedKeys ...string) (PreferenceListResponseDTO, uint64, error) {
	stored, err := h.repo.ListPreferencesExcluding(ctx, excludedKeys...)
	if err != nil {
		return PreferenceListResponseDTO{}, 0, err
	}
	preferences := map[string]any{}
	for key, raw := range stored {
		if !knownPreferences[key] || !json.Valid([]byte(raw)) {
			continue
		}
		preferences[key] = json.RawMessage(raw)
	}
	layoutRevision := parseProviderLayoutRevision(stored[repository.PreferenceProviderLayoutRevision])
	zone, err := h.repo.ReadTimezone(ctx)
	if err != nil {
		return PreferenceListResponseDTO{}, 0, err
	}
	return PreferenceListResponseDTO{Preferences: preferences, TimeZone: zone}, layoutRevision, nil
}

// @Summary Update a console preference
// @Description Validate and persist an allowlisted console UI preference JSON document.
// @Tags Preferences
// @Accept json
// @Produce json
// @Security CookieAuth
// @Param key path string true "Allowlisted preference key"
// @Param expected_layout_revision query string false "Optional provider layout revision required when updating a positional provider overlay"
// @Param body body any true "Valid JSON value (object, array, string, number, boolean, or null) for the preference key"
// @Success 200 {object} PreferencePutResponseDTO
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 404 {object} ErrorResponseDTO
// @Failure 409 {object} ErrorResponseDTO
// @Failure 413 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/preferences/{key} [put]
func (h *Handler) putPreference(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	key := chi.URLParam(request, "key")
	if !knownPreferences[key] {
		writeError(writer, http.StatusBadRequest, "unsupported preference key")
		return
	}
	if h.repo == nil {
		writeError(writer, http.StatusServiceUnavailable, "database is unavailable")
		return
	}

	body, err := io.ReadAll(http.MaxBytesReader(writer, request.Body, repository.MaxPreferenceValueBytes))
	if err != nil {
		if maxBytes, tooLarge := isRequestBodyTooLarge(err); tooLarge {
			writeRequestBodyTooLarge(writer, maxBytes)
			return
		}
		writeError(writer, http.StatusBadRequest, "unreadable preference body")
		return
	}
	// Validating the document here is what lets every reader skip the parse
	// check: nothing unparseable can be in the table.
	if !json.Valid(body) {
		writeError(writer, http.StatusBadRequest, "preference value must be a JSON document")
		return
	}
	if key == repository.PreferenceDisplayCurrency {
		var code string
		if json.Unmarshal(body, &code) != nil || !exchangerate.IsDisplayCurrency(code) {
			writeError(writer, http.StatusBadRequest, "invalid_display_currency")
			return
		}
		if code != "USD" {
			snapshot, err := h.repo.ReadExchangeRates(request.Context())
			if err != nil {
				writeInternalError(writer, err)
				return
			}
			isAvailable := false
			for _, rate := range snapshot.Rates {
				if rate.Currency == code {
					isAvailable = true
					break
				}
			}
			if !isAvailable {
				writeError(writer, http.StatusBadRequest, "display_currency_unavailable")
				return
			}
		}
	}
	// The automatic quota refresh policy decides when the server makes provider requests on
	// its own, so its shape is enforced on the way in rather than guessed at by the loop.
	if key == repository.PreferenceQuotaAutoRefresh {
		if _, err := quota.ParseAutoRefreshSettings(body); err != nil {
			writeError(writer, http.StatusBadRequest, quota.ErrInvalidAutoRefreshSettings.Error())
			return
		}
	}
	if key == repository.PreferenceQuotaAutoPause {
		if _, err := quota.ParseAutoPauseSettings(body); err != nil {
			writeError(writer, http.StatusBadRequest, quota.ErrInvalidAutoPauseSettings.Error())
			return
		}
	}
	// The update check intervals decide how often the background sweeps read GitHub and
	// the plugin store, so they are validated strictly on write.
	if key == repository.PreferenceUpdateCheck {
		if _, err := release.ParseUpdateCheckSettings(body); err != nil {
			writeError(writer, http.StatusBadRequest, release.ErrInvalidUpdateCheckSettings.Error())
			return
		}
	}
	// The exchange-rate refresh schedule controls how often display FX rates are fetched.
	if key == repository.PreferenceExchangeRateRefresh {
		if _, err := exchangerate.ParseRefreshSettings(body); err != nil {
			writeError(writer, http.StatusBadRequest, exchangerate.ErrInvalidRefreshSettings.Error())
			return
		}
	}
	// The plugin source preference is read by the server when it reconciles CPA's
	// store sources, so it is a switch and nothing else.
	if key == repository.PreferenceOMCPluginSource {
		var enabled *bool
		if json.Unmarshal(body, &enabled) != nil || enabled == nil {
			writeError(writer, http.StatusBadRequest, "the plugin source preference must be true or false")
			return
		}
	}
	// Every save, move and delete of a provider re-keys the positional overlays, so one that is
	// not an object of strings would fail each of those writes until someone replaced it.
	if slices.Contains(positionalProviderOverlays, key) {
		var values map[string]string
		if json.Unmarshal(body, &values) != nil {
			writeError(writer, http.StatusBadRequest, "a provider overlay preference must be an object of strings")
			return
		}
	}
	if key == repository.PreferenceModelIcons {
		var values map[string]*string
		if json.Unmarshal(body, &values) != nil || values == nil {
			writeError(writer, http.StatusBadRequest, "a model icon preference must be an object of strings")
			return
		}
		for _, value := range values {
			if value == nil {
				writeError(writer, http.StatusBadRequest, "a model icon preference must be an object of strings")
				return
			}
		}
	}
	if key == repository.PreferenceSidebarWidth {
		var width *float64
		if json.Unmarshal(body, &width) != nil || width == nil {
			writeError(writer, http.StatusBadRequest, "the sidebar width preference must be a number")
			return
		}
	}
	if key == repository.PreferenceSidebarCollapsed {
		var isCollapsed *bool
		if json.Unmarshal(body, &isCollapsed) != nil || isCollapsed == nil {
			writeError(writer, http.StatusBadRequest, "the sidebar collapsed preference must be true or false")
			return
		}
	}
	var releaseProviderGate func()
	var currentLayoutRevision uint64
	if isPositionalProviderOverlay(key) {
		if err := h.providerWrites.acquire(request.Context()); err != nil {
			writeProviderWriteError(writer, err)
			return
		}
		didReconcile, reconcileErr := h.reconcilePendingConnectionRemapsWithStatusLocked(request.Context())
		if reconcileErr != nil {
			h.providerWrites.release()
			writeProviderWriteError(writer, reconcileErr)
			return
		}
		if didReconcile {
			h.providerWrites.release()
			writeProviderWriteError(writer, newProviderWriteErrorWithCode(
				http.StatusConflict,
				"provider positions changed after reconciliation; reload and retry",
				providerStaleIdentityCode,
			))
			return
		}
		currentLayoutRevision = h.loadProviderLayoutRevision(request.Context())
		expectedRev := strings.TrimSpace(firstNonEmpty(
			request.URL.Query().Get("expected_layout_revision"),
			request.Header.Get(providerLayoutRevisionHeader),
		))
		if expectedRev != "" && expectedRev != strconv.FormatUint(currentLayoutRevision, 10) {
			h.providerWrites.release()
			writeProviderWriteError(writer, newProviderWriteErrorWithCode(
				http.StatusConflict,
				"provider positions changed; reload preferences and retry",
				providerStaleIdentityCode,
			))
			return
		}
		releaseProviderGate = h.providerWrites.release
	}
	if key == repository.PreferenceQuotaAutoPause {
		h.quotaAutoPause.policyMu.Lock()
		err := h.repo.PutPreference(request.Context(), key, string(body))
		h.quotaAutoPause.policyMu.Unlock()
		if err != nil {
			if releaseProviderGate != nil {
				releaseProviderGate()
			}
			if errors.Is(err, context.Canceled) {
				return
			}
			writeInternalError(writer, fmt.Errorf("write preference: %w", err))
			return
		}
	} else if err := h.repo.PutPreference(request.Context(), key, string(body)); err != nil {
		if releaseProviderGate != nil {
			releaseProviderGate()
		}
		if errors.Is(err, repository.ErrCustomIconMissing) || errors.Is(err, repository.ErrCustomIconName) {
			writeCustomIconError(writer, err)
			return
		}
		if errors.Is(err, repository.ErrFontMissing) || errors.Is(err, repository.ErrFontReference) {
			writeFontError(writer, err)
			return
		}
		if errors.Is(err, timezone.ErrInvalid) {
			writeError(writer, http.StatusBadRequest, "invalid_timezone")
			return
		}
		if errors.Is(err, context.Canceled) {
			return
		}
		writeInternalError(writer, fmt.Errorf("write preference: %w", err))
		return
	}
	if releaseProviderGate != nil {
		releaseProviderGate()
	}
	if key == repository.PreferenceProviderIcons || key == repository.PreferenceProviderNames {
		h.identityArchive.reset()
		if client, clientErr := h.capabilityClient(request.Context()); clientErr == nil {
			_ = h.readProviderItems(request.Context(), client)
		}
		h.publishStateSync("management-providers", "management-providers-sanitized", stateScopeIdentityDirectory)
	} else if key == repository.PreferenceModelIcons {
		h.publishStateSync(stateScopeIdentityDirectory)
	} else if key == repository.PreferenceUpdateCheck {
		h.wakeRefresh("release_updates", "plugin_updates")
	} else if key == repository.PreferenceExchangeRateRefresh {
		h.wakeRefresh("exchange_rates")
		if h.exchangeRates != nil {
			h.exchangeRates.Wake()
		}
	} else if key == repository.PreferenceQuotaAutoPause {
		h.wakeRefresh("quota_auto_refresh")
	}
	if isPositionalProviderOverlay(key) {
		setProviderLayoutRevisionHeader(writer, currentLayoutRevision)
	}
	writeJSON(writer, http.StatusOK, PreferencePutResponseDTO{Key: key, Value: json.RawMessage(body)})
}
