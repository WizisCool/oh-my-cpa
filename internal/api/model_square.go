package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/config"
	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/gateway"
	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/operations"
	"github.com/oh-my-cpa/oh-my-cpa/internal/pricing"
	"github.com/oh-my-cpa/oh-my-cpa/internal/statecoord"
)

// modelSquareCache retains only projected provenance, never credential material.
type modelSquareCache struct {
	// refreshMu serializes manual and scheduled sweeps through cache publication.
	refreshMu sync.Mutex
	// mu protects publication and isolates each reader's mutable projection.
	mu sync.RWMutex
	// baseURL prevents a newly selected gateway from using the old one's routes.
	baseURL string
	// directory is replaced atomically after a successful full sweep.
	directory operations.ModelSquareDirectory
	// isIncomplete reports a failed refresh while preserving the last good entry.
	isIncomplete bool
	// lastRefreshAt records when the last sweep completed so burst refresh signals
	// honour the minimum cooldown window.
	lastRefreshAt time.Time
	// optional test overrides for RunModelSquareProvenance timing.
	intervalOverride *time.Duration
	debounceOverride *time.Duration
	cooldownOverride *time.Duration
	// once initializes the coalescing wake channel for zero-value handlers too.
	once sync.Once
	// refresh queues a background sweep after a model configuration change.
	refresh chan struct{}
}

// modelSquareRefreshSignal returns the shared, lazily initialized wake channel.
func (h *Handler) modelSquareRefreshSignal() chan struct{} {
	h.modelSquare.once.Do(func() { h.modelSquare.refresh = make(chan struct{}, 1) })
	return h.modelSquare.refresh
}

// RequestModelSquareProvenanceRefresh queues a debounced background provenance
// refresh without blocking callers.
func (h *Handler) RequestModelSquareProvenanceRefresh() {
	if h == nil {
		return
	}
	h.requestModelSquareProvenanceRefresh()
}

// requestModelSquareProvenanceRefresh coalesces changes without blocking writes.
func (h *Handler) requestModelSquareProvenanceRefresh() {
	select {
	case h.modelSquareRefreshSignal() <- struct{}{}:
	default:
	}
}

// notifyModelCatalogChanged tells both readers of the configured catalog, the price book and
// Model Square, that a write may have changed which models exist or who serves them.
func (h *Handler) notifyModelCatalogChanged() {
	if h.pricing != nil {
		h.pricing.NotifyModelsChanged()
	}
	h.requestModelSquareProvenanceRefresh()
}

// modelSquareConnectionKey names a connection by what CPA knows it by. An id is a place in CPA's
// configuration, which a neighbour moves into when an earlier connection is deleted, so it names
// only a connection that has nothing else to go by.
func modelSquareConnectionKey(id, family, knownBy, prefix string) string {
	if knownBy == "" {
		return id
	}
	return strings.Join([]string{family, knownBy, prefix}, "\x00")
}

// switchedOffModelSquareConnections names the connections that are off right now. The published
// sweep trails a switch by its debounce and cooldown, while the coordinator holds the new state as
// soon as the write is accepted. It is only read here, never loaded: a page request must not wait
// for the gateway's whole configuration, and a sweep follows whatever made the coordinator reload.
func (h *Handler) switchedOffModelSquareConnections() map[string]bool {
	if h.stateCoord == nil {
		return nil
	}
	envelope, isLoaded, err := statecoord.PeekTyped(h.stateCoord, func(state projectedConfigState, _ uint64) (map[string]bool, error) {
		return switchedOffConnections(state), nil
	})
	if err != nil || !isLoaded {
		return nil
	}
	return envelope.Data
}

// switchedOffConnections spells each connection the way the provenance sweep does. What shares a
// key, such as the accounts of one OAuth family, is one connection there, so it is off only when
// all of it is.
func switchedOffConnections(state projectedConfigState) map[string]bool {
	isOff := map[string]bool{}
	note := func(key string, isDisabled bool) {
		isRestOff, isKnown := isOff[key]
		isOff[key] = isDisabled && (isRestOff || !isKnown)
	}
	for family, entries := range state.ConfigFamilies {
		for index, entry := range entries {
			note(modelSquareConnectionKey(fmt.Sprintf("%s-%d", family, index), string(family), entry.AuthIndex, entry.Prefix), management.IsExcludedAll(entry.ExcludedModels))
		}
	}
	for index, entry := range state.OpenAICompat {
		note(modelSquareConnectionKey(fmt.Sprintf("openai-compat-%d", index), openAICompatibilityFamily, entry.Name, entry.Prefix), entry.Disabled)
	}
	if !state.AuthFilesUnavailable {
		for _, file := range state.AuthFiles {
			note("oauth:"+management.ModelAliasFamily(file), file.Disabled)
		}
	}
	return isOff
}

// cachedModelSquareProvenance gives callers their own slices for filtering and branding, less the
// routes of connections that have been switched off since the sweep. A provider left without a
// route is dropped with them once the advertised models are matched.
func (h *Handler) cachedModelSquareProvenance(baseURL string) operations.ModelSquareDirectory {
	switchedOff := h.switchedOffModelSquareConnections()
	h.modelSquare.mu.RLock()
	defer h.modelSquare.mu.RUnlock()
	if h.modelSquare.baseURL != baseURL {
		return operations.ModelSquareDirectory{Providers: []operations.ModelSquareProvider{}, Routes: []operations.ModelSquareRoute{}, Partial: []string{"routes"}}
	}
	directory := h.modelSquare.directory
	directory.Providers = append([]operations.ModelSquareProvider{}, directory.Providers...)
	isOff := map[string]bool{}
	for _, provider := range directory.Providers {
		knownBy := provider.AuthIndex
		if provider.Family == openAICompatibilityFamily {
			knownBy = provider.Name
		}
		isOff[provider.ID] = switchedOff[modelSquareConnectionKey(provider.ID, provider.Family, knownBy, provider.Prefix)]
	}
	routes := make([]operations.ModelSquareRoute, 0, len(directory.Routes))
	for _, route := range directory.Routes {
		if !isOff[route.ProviderID] {
			routes = append(routes, route)
		}
	}
	directory.Routes = routes
	directory.Partial = append([]string{}, directory.Partial...)
	if h.modelSquare.isIncomplete {
		directory.Partial = append(directory.Partial, "routes")
	}
	return directory
}

func (h *Handler) modelSquareRefreshPolicy() (interval, debounce, cooldown time.Duration) {
	if h.cfg.Catalog.IsConfigured {
		interval = h.cfg.Catalog.ModelProvenanceInterval
		cooldown = h.cfg.Catalog.RefreshCooldown
	} else {
		interval = config.DefaultModelProvenanceInterval
		cooldown = config.DefaultCatalogRefreshCooldown
	}
	debounce = config.DefaultCatalogRefreshDebounce
	h.modelSquare.mu.RLock()
	if h.modelSquare.intervalOverride != nil {
		interval = *h.modelSquare.intervalOverride
	}
	if h.modelSquare.debounceOverride != nil {
		debounce = *h.modelSquare.debounceOverride
	}
	if h.modelSquare.cooldownOverride != nil {
		cooldown = *h.modelSquare.cooldownOverride
	}
	h.modelSquare.mu.RUnlock()
	if debounce <= 0 {
		debounce = 150 * time.Millisecond
	}
	if cooldown < 0 {
		cooldown = 0
	}
	return interval, debounce, cooldown
}

func (h *Handler) lastModelSquareRefreshAt() time.Time {
	h.modelSquare.mu.RLock()
	defer h.modelSquare.mu.RUnlock()
	return h.modelSquare.lastRefreshAt
}

// RunModelSquareProvenance refreshes provenance at startup, on debounced/rate-limited
// change signals, and on a relaxed fallback interval. Page requests only read
// the last published cache entry.
func (h *Handler) RunModelSquareProvenance(ctx context.Context) error {
	interval, debounce, cooldown := h.modelSquareRefreshPolicy()
	var ticker *time.Ticker
	var tickerC <-chan time.Time
	if interval > 0 {
		ticker = time.NewTicker(interval)
		tickerC = ticker.C
		defer ticker.Stop()
	}
	refresh := h.modelSquareRefreshSignal()

	// Initial startup sweep runs immediately before entering the event loop.
	_ = h.RefreshModelSquareProvenance(ctx)
	if ctx.Err() != nil {
		return ctx.Err()
	}

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tickerC:
			_ = h.RefreshModelSquareProvenance(ctx)
		case <-refresh:
			for {
				if !h.waitForModelSquareRefreshWindow(ctx, refresh, tickerC, debounce, cooldown) {
					return ctx.Err()
				}
				ran, err := h.refreshModelSquareProvenanceScheduled(ctx, cooldown)
				if err != nil && ctx.Err() != nil {
					return ctx.Err()
				}
				if ran {
					break
				}
			}
		}
	}
}

// waitForModelSquareRefreshWindow coalesces rapid change notifications behind a
// trailing debounce (capped so sustained traffic still converges) and minimum
// cooldown since the previous completed refresh.
func (h *Handler) waitForModelSquareRefreshWindow(
	ctx context.Context,
	refresh <-chan struct{},
	tickerC <-chan time.Time,
	debounce, cooldown time.Duration,
) bool {
	now := h.now()
	firstSignalAt := now
	lastSignalAt := now
	maxDebounce := debounce * 5
	if debounce >= 500*time.Millisecond && maxDebounce < 10*time.Second {
		maxDebounce = 10 * time.Second
	}
	nextWait := func(cur time.Time) time.Duration {
		due := lastSignalAt.Add(debounce)
		if capDue := firstSignalAt.Add(maxDebounce); due.After(capDue) {
			due = capDue
		}
		if cooldown > 0 {
			if lastRefresh := h.lastModelSquareRefreshAt(); !lastRefresh.IsZero() {
				if cooldownDue := lastRefresh.Add(cooldown); cooldownDue.After(due) {
					due = cooldownDue
				}
			}
		}
		return due.Sub(cur)
	}
	for {
		wait := nextWait(h.now())
		if wait <= 0 {
			// Fold an already-pending periodic tick into the sweep that is about to
			// run while leaving ticks that arrive during the sweep eligible later.
			select {
			case <-tickerC:
			default:
			}
			return ctx.Err() == nil
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return false
		case <-refresh:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			lastSignalAt = h.now()
		case <-tickerC:
			// Fold an arriving periodic tick into the pending refresh rather than
			// triggering a second back-to-back sweep afterwards.
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
		case <-timer.C:
			// Loop to recheck cooldown in case a manual sweep finished while waiting.
		}
	}
}

// refreshModelSquareProvenanceScheduled enforces the cooldown atomically under
// refreshMu so a manual sweep completing just before admission postpones the
// scheduled change-triggered sweep rather than running back-to-back.
func (h *Handler) refreshModelSquareProvenanceScheduled(ctx context.Context, cooldown time.Duration) (bool, error) {
	h.modelSquare.refreshMu.Lock()
	defer h.modelSquare.refreshMu.Unlock()
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if cooldown > 0 {
		if lastRefresh := h.lastModelSquareRefreshAt(); !lastRefresh.IsZero() && h.now().Sub(lastRefresh) < cooldown {
			return false, nil
		}
	}
	return true, h.refreshModelSquareProvenanceLocked(ctx)
}

// RefreshModelSquareProvenance publishes a full sweep or retains the last good entry.
// Demo startup also uses this once against its local fixture, without starting a loop.
func (h *Handler) RefreshModelSquareProvenance(ctx context.Context) error {
	h.modelSquare.refreshMu.Lock()
	defer h.modelSquare.refreshMu.Unlock()
	return h.refreshModelSquareProvenanceLocked(ctx)
}

func (h *Handler) refreshModelSquareProvenanceLocked(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	client, err := h.capabilityClient(ctx)
	var directory operations.ModelSquareDirectory
	if err == nil {
		directory, err = operations.LoadModelSquareProvenanceWithDefs(ctx, client, h.readCachedStaticModelDefinitions)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	h.modelSquare.mu.Lock()
	defer h.modelSquare.mu.Unlock()
	if err != nil && !h.modelSquare.isIncomplete && h.logger != nil {
		// Upstream error text can include credential identities; keep the log non-secret.
		h.logger.Warn("model provenance refresh failed; keeping cached sources")
	}
	h.modelSquare.lastRefreshAt = h.now()
	h.modelSquare.isIncomplete = err != nil
	if err == nil {
		h.modelSquare.baseURL = client.BaseURL()
		h.modelSquare.directory = directory
	}
	return err
}

// @Summary List Model Square catalog and routes
// @Description Return merged model metadata, provider provenance, and call routes for Model Square.
// @Tags ModelSquare
// @Produce json
// @Security CookieAuth
// @Param If-None-Match header string false "ETag from a previous response"
// @Success 200 {object} modelSquareDTO
// @Success 304 "Not Modified"
// @Failure 401 {object} ErrorResponseDTO
// @Failure 409 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Router /v1/management/model-square [get]
func (h *Handler) listModelSquare(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	directory, err := h.operationsService().ListModelSquare(request.Context(), operations.ModelSquareQuery{})
	if err != nil {
		writeModelSquareError(writer, err)
		return
	}
	dto := projectModelSquareDTO(directory)
	if len(directory.Partial) > 0 {
		writeJSON(writer, http.StatusOK, dto)
		return
	}
	h.writePrivateCachedJSON(writer, request, "model-square", dto)
}

func writeModelSquareError(writer http.ResponseWriter, err error) {
	var gatewayErr *gateway.Error
	switch {
	case errors.Is(err, operations.ErrClientKeyRequired):
		writePlaygroundError(writer, http.StatusConflict, operations.ErrClientKeyRequired.Error())
	case errors.As(err, &gatewayErr):
		writeJSON(writer, http.StatusBadGateway, gateway.ErrorEvent(err))
	default:
		writeCPAFacadeError(writer, err)
	}
}

// Keep the HTTP allowlist independent of internal operation and catalog expansion.
type modelSquareDTO struct {
	Models    []modelSquareModelDTO              `json:"models"`
	Providers []modelSquareProviderDTO           `json:"providers"`
	Routes    []modelSquareRouteDTO              `json:"routes"`
	Partial   []string                           `json:"partial"`
	ModelInfo map[string]modelSquareReferenceDTO `json:"model_info"`
}
type modelSquareModelDTO struct {
	ID        string `json:"id"`
	CallPoint string `json:"call_point"`
	Vision    string `json:"vision"`
}
type modelSquareProviderDTO struct {
	ID           string `json:"id"`
	Family       string `json:"family"`
	Name         string `json:"name"`
	EndpointHost string `json:"endpoint_host,omitempty"`
	IsOAuth      bool   `json:"is_oauth"`
	IconID       string `json:"icon_id,omitempty"`
}
type modelSquareRouteDTO struct {
	ProviderID    string `json:"provider_id"`
	UpstreamModel string `json:"upstream_model"`
	CallPoint     string `json:"call_point"`
}
type modelSquareReasoningDTO struct {
	Mandatory        bool     `json:"mandatory"`
	DefaultEnabled   bool     `json:"default_enabled"`
	SupportedEfforts []string `json:"supported_efforts"`
	DefaultEffort    string   `json:"default_effort,omitempty"`
}
type modelSquareReferenceDTO struct {
	ID                  string                   `json:"id"`
	Name                string                   `json:"name"`
	Description         string                   `json:"description,omitempty"`
	Author              string                   `json:"author,omitempty"`
	ContextLength       int64                    `json:"context_length,omitempty"`
	MaxCompletionTokens int64                    `json:"max_completion_tokens,omitempty"`
	InputModalities     []string                 `json:"input_modalities"`
	OutputModalities    []string                 `json:"output_modalities"`
	SupportedParameters []string                 `json:"supported_parameters"`
	Reasoning           *modelSquareReasoningDTO `json:"reasoning,omitempty"`
	KnowledgeCutoff     string                   `json:"knowledge_cutoff,omitempty"`
	HuggingFaceID       string                   `json:"hugging_face_id,omitempty"`
}

func projectModelSquareDTO(directory operations.ModelSquareDirectory) modelSquareDTO {
	result := modelSquareDTO{
		Models:    make([]modelSquareModelDTO, 0, len(directory.Models)),
		Providers: make([]modelSquareProviderDTO, 0, len(directory.Providers)),
		Routes:    make([]modelSquareRouteDTO, 0, len(directory.Routes)),
		Partial:   append([]string{}, directory.Partial...),
		ModelInfo: make(map[string]modelSquareReferenceDTO, len(directory.ModelInfo)),
	}
	for _, model := range directory.Models {
		result.Models = append(result.Models, modelSquareModelDTO{ID: model.ID, CallPoint: model.CallPoint, Vision: model.Vision})
	}
	for _, provider := range directory.Providers {
		result.Providers = append(result.Providers, modelSquareProviderDTO{ID: provider.ID, Family: provider.Family, Name: provider.Name, EndpointHost: provider.EndpointHost, IsOAuth: provider.IsOAuth, IconID: provider.IconID})
	}
	for _, route := range directory.Routes {
		result.Routes = append(result.Routes, modelSquareRouteDTO{ProviderID: route.ProviderID, UpstreamModel: route.UpstreamModel, CallPoint: route.CallPoint})
	}
	for identity, model := range directory.ModelInfo {
		var reasoning *modelSquareReasoningDTO
		if model.Reasoning != nil {
			reasoning = &modelSquareReasoningDTO{
				Mandatory:        model.Reasoning.Mandatory,
				DefaultEnabled:   model.Reasoning.DefaultEnabled,
				SupportedEfforts: nonNilStrings(model.Reasoning.SupportedEfforts),
				DefaultEffort:    model.Reasoning.DefaultEffort,
			}
		}
		result.ModelInfo[identity] = modelSquareReferenceDTO{
			ID:                  model.ID,
			Name:                model.Name,
			Description:         model.Description,
			Author:              model.Author,
			ContextLength:       model.ContextLength,
			MaxCompletionTokens: model.MaxCompletionTokens,
			InputModalities:     nonNilStrings(model.InputModalities),
			OutputModalities:    nonNilStrings(model.OutputModalities),
			SupportedParameters: nonNilStrings(model.SupportedParameters),
			Reasoning:           reasoning,
			KnowledgeCutoff:     model.KnowledgeCutoff,
			HuggingFaceID:       pricing.SanitizeHuggingFaceID(model.HuggingFaceID),
		}
	}
	return result
}

func nonNilStrings(values []string) []string {
	if len(values) == 0 {
		return []string{}
	}
	copied := make([]string, len(values))
	copy(copied, values)
	return copied
}
