package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/security"
)

/**
 * The plugin management facade: the installed list, each plugin's switch and
 * settings document, removal, the store catalog and installation.
 *
 * Every route maps to one fixed CPA plugin route. Responses are projected into this
 * package's DTOs; publisher-owned logos are rendered as isolated browser images.
 */

// pluginConfigBodyLimit bounds one plugin settings document.
const pluginConfigBodyLimit = 1024 * 1024

// pluginIDFromRequest reads the `{id}` segment. CPA validates the id's shape itself;
// this only refuses what cannot be one path segment.
func pluginIDFromRequest(writer http.ResponseWriter, request *http.Request) (string, bool) {
	pluginID := strings.TrimSpace(chi.URLParam(request, "id"))
	if pluginID == "" || len(pluginID) > 256 || strings.ContainsAny(pluginID, "/\\") {
		writeError(writer, http.StatusBadRequest, "plugin id is required")
		return "", false
	}
	return pluginID, true
}

// writePluginFacadeError keeps the outcome CPA's plugin routes report. Those routes
// answer with a stable `error` code (a plugin that is not installed, an update that
// needs a restart, a rate-limited registry), and the console has something specific
// to say for each; folding them into the generic facade error would turn "not found"
// into "CPA does not support this operation". The message is CPA's own (the client
// has already scrubbed the management key from it) and bounded, because an install failure's reason (no artifact
// for this platform, a checksum mismatch) is what the operator needs to act on.
func writePluginFacadeError(writer http.ResponseWriter, err error) {
	var httpErr *management.HTTPError
	if !errors.As(err, &httpErr) {
		writeCPAFacadeError(writer, err)
		return
	}
	var body struct {
		Error      string `json:"error"`
		Message    string `json:"message"`
		RetryAfter int64  `json:"retry_after"`
	}
	if json.Unmarshal([]byte(httpErr.Body), &body) != nil || !isPluginErrorCode(body.Error) {
		writeCPAFacadeError(writer, err)
		return
	}
	status := http.StatusBadGateway
	switch httpErr.StatusCode {
	case http.StatusNotFound, http.StatusConflict, http.StatusTooManyRequests, http.StatusServiceUnavailable:
		status = httpErr.StatusCode
	case http.StatusBadRequest:
		status = http.StatusUnprocessableEntity
	}
	payload := map[string]any{
		"error": boundedText(security.RedactText(body.Message), 1024),
		"code":  body.Error,
	}
	if payload["error"] == "" {
		payload["error"] = "CPA rejected the plugin operation"
	}
	if status == http.StatusTooManyRequests && body.RetryAfter > 0 {
		writer.Header().Set("Retry-After", strconv.FormatInt(body.RetryAfter, 10))
		payload["retry_after"] = body.RetryAfter
	}
	writeJSON(writer, status, payload)
}

func isPluginErrorCode(code string) bool {
	switch code {
	case "invalid_plugin_id", "invalid_config", "invalid_body", "invalid_request":
		return true
	}
	return strings.HasPrefix(code, "plugin_")
}

// PluginListResponseDTO lists installed plugins and global plugin settings.
type PluginListResponseDTO struct {
	PluginsEnabled bool            `json:"plugins_enabled"`
	PluginsDir     string          `json:"plugins_dir"`
	Plugins        []PluginItemDTO `json:"plugins"`
	Total          int             `json:"total"`
}

// SetPluginEnabledResponseDTO reports the updated plugin enabled state.
type SetPluginEnabledResponseDTO struct {
	Status  string `json:"status"`
	ID      string `json:"id"`
	Enabled bool   `json:"enabled"`
}

// PluginModelRefreshResultDTO summarizes one plugin's runtime model registration refresh.
type PluginModelRefreshResultDTO struct {
	PluginID         string `json:"plugin_id"`
	RefreshedAuths   int    `json:"refreshed_auths"`
	RegisteredModels int    `json:"registered_models"`
}

// RefreshPluginModelsResponseDTO reports the outcome of refreshing one plugin's runtime model registrations.
type RefreshPluginModelsResponseDTO struct {
	Status           string `json:"status"`
	PluginID         string `json:"plugin_id"`
	RefreshedAuths   int    `json:"refreshed_auths"`
	RegisteredModels int    `json:"registered_models"`
}

// PluginConfigResponseDTO wraps a plugin's configuration object.
type PluginConfigResponseDTO struct {
	ID     string         `json:"id"`
	Config map[string]any `json:"config"`
}

// SetPluginConfigResponseDTO confirms a plugin config save.
type SetPluginConfigResponseDTO struct {
	Status string `json:"status"`
	ID     string `json:"id"`
}

// DeletePluginResponseDTO reports plugin removal and whether a gateway restart is required.
type DeletePluginResponseDTO struct {
	Status            string `json:"status"`
	ID                string `json:"id"`
	FileDeleted       bool   `json:"file_deleted"`
	ConfiguredRemoved bool   `json:"configured_removed"`
	RestartRequired   bool   `json:"restart_required"`
}

// PluginStoreResponseDTO lists store plugins, configured registries, and per-source errors.
type PluginStoreResponseDTO struct {
	PluginsEnabled bool                        `json:"plugins_enabled"`
	PluginsDir     string                      `json:"plugins_dir"`
	Sources        []PluginStoreSourceDTO      `json:"sources"`
	SourceErrors   []PluginStoreSourceErrorDTO `json:"source_errors"`
	Plugins        []StorePluginItemDTO        `json:"plugins"`
	Total          int                         `json:"total"`
}

// InstallPluginResponseDTO summarizes a plugin installation or update from the store.
type InstallPluginResponseDTO struct {
	Status          string `json:"status"`
	ID              string `json:"id"`
	Version         string `json:"version"`
	SourceName      string `json:"source_name"`
	PluginsEnabled  bool   `json:"plugins_enabled"`
	RestartRequired bool   `json:"restart_required"`
}

// listPlugins is the installed list with the global plugin switch it depends on.
//
// @Summary List installed plugins
// @Description Return installed CPA plugins joined with store display metadata.
// @Tags Plugins
// @Produce json
// @Security CookieAuth
// @Param If-None-Match header string false "ETag from a previous response"
// @Success 200 {object} PluginListResponseDTO
// @Success 304 "Not Modified"
// @Failure 401 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Router /v1/management/plugins [get]
func (h *Handler) loadPluginsSnapshotWithClient(ctx context.Context, client *management.Client) (PluginListResponseDTO, error) {
	loader := func(loadCtx context.Context) (PluginListResponseDTO, error) {
		list, err := h.readCachedPluginList(loadCtx, client)
		if err != nil {
			return PluginListResponseDTO{}, err
		}
		// An installed plugin the host has not loaded reports no name or logo of its own;
		// the store's listing of it supplies them. Notify update listeners if the identity
		// refresh changed whether a plugin update is pending.
		hadPendingUpdate := h.pluginIdentities.hasPendingUpdates()
		h.pluginIdentities.fill(loadCtx, client, list.Plugins)
		if h.pluginIdentities.hasPendingUpdates() != hadPendingUpdate {
			h.NotifyUpdateObservations()
		}
		projected := projectPluginItems(list.Plugins, h.cfg.IsDemoMode)
		_ = h.observePluginIdentities(loadCtx, projected)
		return PluginListResponseDTO{
			PluginsEnabled: list.PluginsEnabled,
			PluginsDir:     boundedText(list.PluginsDir, pluginTextLimit),
			Plugins:        projected,
			Total:          len(projected),
		}, nil
	}
	if h.readCaches != nil {
		key := h.readCacheStateKey(h.readCaches.pluginGen.Load())
		return h.readCaches.plugins.GetOrLoad(ctx, key, h.readCacheTTL(2*time.Second), loader)
	}
	return loader(ctx)
}

func (h *Handler) listPlugins(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	client, ok := h.managementClientOrError(writer, request)
	if !ok {
		return
	}
	dto, err := h.loadPluginsSnapshotWithClient(request.Context(), client)
	if err != nil {
		writePluginFacadeError(writer, err)
		return
	}
	h.writePrivateCachedJSON(writer, request, "management-plugins", dto)
}

// enterConfigWrite takes the gate and mutex a configuration save holds. A
// plugin's switch and settings are keys of the configuration document, so a
// source save that passed its revision check must not be able to overwrite
// one landing in between. The order matches the save's.
func (h *Handler) enterConfigWrite(writer http.ResponseWriter, request *http.Request) bool {
	if err := h.providerWrites.acquire(request.Context()); err != nil {
		writeProviderWriteError(writer, err)
		return false
	}
	h.configMu.Lock()
	if err := h.flushCoordinatorWithinGate(request.Context()); err != nil {
		h.configMu.Unlock()
		h.providerWrites.release()
		writeCPAFacadeError(writer, err)
		return false
	}
	return true
}

func (h *Handler) leaveConfigWrite() {
	h.configMu.Unlock()
	h.providerWrites.release()
}

type setPluginEnabledRequest struct {
	Enabled *bool `json:"enabled"`
}

// @Summary Enable or disable a plugin
// @Description Toggle the enabled flag for an installed CPA plugin under config write lock.
// @Tags Plugins
// @Accept json
// @Produce json
// @Security CookieAuth
// @Param id path string true "Plugin ID"
// @Param body body setPluginEnabledRequest true "Plugin enabled flag"
// @Success 200 {object} SetPluginEnabledResponseDTO
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 404 {object} ErrorResponseDTO
// @Failure 413 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/management/plugins/{id}/enabled [patch]
func (h *Handler) setPluginEnabled(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	pluginID, ok := pluginIDFromRequest(writer, request)
	if !ok {
		return
	}

	var req setPluginEnabledRequest
	if err := decodeManagementJSON(writer, request, 4*1024, &req); err != nil {
		return
	}
	if req.Enabled == nil {
		writeError(writer, http.StatusBadRequest, "enabled is required")
		return
	}

	client, ok := h.managementClientOrError(writer, request)
	if !ok {
		return
	}
	if !h.enterConfigWrite(writer, request) {
		return
	}
	defer h.leaveConfigWrite()

	action := "plugin.enable"
	if !*req.Enabled {
		action = "plugin.disable"
	}
	target := security.RedactText(pluginID)
	if auditErr := h.recordAudit(request, action, "plugin", target, "attempt", nil); auditErr != nil {
		writeError(writer, http.StatusInternalServerError, "audit failure; plugin operation aborted")
		return
	}

	if err := client.SetPluginEnabled(request.Context(), pluginID, *req.Enabled); err != nil {
		_ = h.recordAudit(request, action, "plugin", target, "failure", map[string]any{"error": err.Error()})
		writePluginFacadeError(writer, err)
		return
	}

	_ = h.recordAudit(request, action, "plugin", target, "success", nil)
	h.invalidateReadCachesForScopes("management-plugins")

	writeJSON(writer, http.StatusOK, SetPluginEnabledResponseDTO{
		Status:  "ok",
		ID:      pluginID,
		Enabled: *req.Enabled,
	})
}

// refreshPluginModels triggers CPA v8.1.42+'s runtime-only model registration refresh
// for one running plugin. It is a runtime action, not a configuration write: it takes
// no config write lock, writes no backup, and does not modify plugins.configs.<id>.
//
// @Summary Refresh a plugin's model registrations
// @Description Re-register static and per-auth models for a running CPA plugin without editing config.yaml.
// @Tags Plugins
// @Produce json
// @Security CookieAuth
// @Param id path string true "Plugin ID"
// @Success 200 {object} RefreshPluginModelsResponseDTO
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 404 {object} ErrorResponseDTO
// @Failure 409 {object} ErrorResponseDTO
// @Failure 422 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Failure 501 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/management/plugins/{id}/models/refresh [post]
func (h *Handler) refreshPluginModels(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	pluginID, ok := pluginIDFromRequest(writer, request)
	if !ok {
		return
	}

	client, ok := h.managementClientOrError(writer, request)
	if !ok {
		return
	}

	target := security.RedactText(pluginID)
	if auditErr := h.recordAudit(request, "plugin.refresh_models", "plugin", target, "attempt", nil); auditErr != nil {
		writeError(writer, http.StatusInternalServerError, "audit failure; plugin model refresh aborted")
		return
	}

	result, err := client.RefreshPluginModels(request.Context(), pluginID)
	// Invalidate handler read caches and schedule provenance refresh even on error:
	// an ambiguous failure (timeout, dropped connection, undecodable 2xx body) may
	// follow a completed registration update, and state errors (404/409) benefit
	// from converging immediately instead of serving a stale read-cache entry.
	h.invalidateReadCachesForScopes("management-plugins")
	if h.readCaches != nil {
		h.readCaches.gatewayModels.Invalidate()
		h.readCaches.routingModels.Invalidate()
	}
	h.requestModelSquareProvenanceRefresh()
	if err != nil {
		h.recordPluginAuditOutcome(request, "plugin.refresh_models", target, "failure", map[string]any{"error": security.RedactText(err.Error())})
		writePluginFacadeError(writer, err)
		return
	}

	resolvedID := boundedText(result.PluginID, pluginTextLimit)
	if resolvedID == "" {
		resolvedID = pluginID
	}
	refreshedAuths := max(0, result.RefreshedAuths)
	registeredModels := max(0, result.RegisteredModels)

	h.recordPluginAuditOutcome(request, "plugin.refresh_models", target, "success", map[string]any{
		"refreshed_auths":   refreshedAuths,
		"registered_models": registeredModels,
	})

	writeJSON(writer, http.StatusOK, RefreshPluginModelsResponseDTO{
		Status:           "ok",
		PluginID:         resolvedID,
		RefreshedAuths:   refreshedAuths,
		RegisteredModels: registeredModels,
	})
}

func (h *Handler) recordPluginAuditOutcome(request *http.Request, action, target, outcome string, details map[string]any) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(request.Context()), 5*time.Second)
	defer cancel()
	_ = h.recordAudit(request.WithContext(ctx), action, "plugin", target, outcome, details)
}

// getPluginConfig reads one plugin's settings document.
//
// The document passes through unprojected on purpose. It is the plugin's own settings,
// its shape belongs to the plugin rather than to this contract, and the editor reads
// and writes exactly this object - so projecting it would remove the capability rather
// than protect anything. It is not a place this project keeps a secret: nothing OMC or
// CPA holds is written into it, and the route is management-authenticated.
//
// @Summary Get plugin configuration
// @Description Return the plugin-owned JSON configuration document for an installed plugin.
// @Tags Plugins
// @Produce json
// @Security CookieAuth
// @Param id path string true "Plugin ID"
// @Success 200 {object} PluginConfigResponseDTO
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 404 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Router /v1/management/plugins/{id}/config [get]
func (h *Handler) getPluginConfig(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	pluginID, ok := pluginIDFromRequest(writer, request)
	if !ok {
		return
	}
	client, ok := h.managementClientOrError(writer, request)
	if !ok {
		return
	}
	config, err := client.PluginConfig(request.Context(), pluginID)
	if err != nil {
		writePluginFacadeError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, PluginConfigResponseDTO{
		ID:     pluginID,
		Config: config,
	})
}

type setPluginConfigRequest struct {
	Config json.RawMessage `json:"config"`
}

// @Summary Update plugin configuration
// @Description Save a plugin's configuration object under config write serialization.
// @Tags Plugins
// @Accept json
// @Produce json
// @Security CookieAuth
// @Param id path string true "Plugin ID"
// @Param body body setPluginConfigRequest true "Plugin configuration object"
// @Success 200 {object} SetPluginConfigResponseDTO
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 404 {object} ErrorResponseDTO
// @Failure 413 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/management/plugins/{id}/config [put]
func (h *Handler) setPluginConfig(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	pluginID, ok := pluginIDFromRequest(writer, request)
	if !ok {
		return
	}

	var req setPluginConfigRequest
	if err := decodeManagementJSON(writer, request, pluginConfigBodyLimit, &req); err != nil {
		return
	}
	var config map[string]any
	if len(req.Config) == 0 || string(req.Config) == "null" || json.Unmarshal(req.Config, &config) != nil || config == nil {
		writeError(writer, http.StatusBadRequest, "config must be an object")
		return
	}

	client, ok := h.managementClientOrError(writer, request)
	if !ok {
		return
	}
	if !h.enterConfigWrite(writer, request) {
		return
	}
	defer h.leaveConfigWrite()

	target := security.RedactText(pluginID)
	if auditErr := h.recordAudit(request, "plugin.config", "plugin", target, "attempt", nil); auditErr != nil {
		writeError(writer, http.StatusInternalServerError, "audit failure; config update aborted")
		return
	}

	if err := client.SetPluginConfig(request.Context(), pluginID, config); err != nil {
		_ = h.recordAudit(request, "plugin.config", "plugin", target, "failure", map[string]any{"error": err.Error()})
		writePluginFacadeError(writer, err)
		return
	}

	_ = h.recordAudit(request, "plugin.config", "plugin", target, "success", nil)

	writeJSON(writer, http.StatusOK, SetPluginConfigResponseDTO{
		Status: "ok",
		ID:     pluginID,
	})
}

// @Summary Delete an installed plugin
// @Description Archive plugin identity metadata and uninstall a plugin from CPA.
// @Tags Plugins
// @Produce json
// @Security CookieAuth
// @Param id path string true "Plugin ID"
// @Success 200 {object} DeletePluginResponseDTO
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 404 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Router /v1/management/plugins/{id} [delete]
func (h *Handler) deletePlugin(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	pluginID, ok := pluginIDFromRequest(writer, request)
	if !ok {
		return
	}

	client, ok := h.managementClientOrError(writer, request)
	if !ok {
		return
	}

	target := security.RedactText(pluginID)
	if auditErr := h.recordAudit(request, "plugin.delete", "plugin", target, "attempt", nil); auditErr != nil {
		writeError(writer, http.StatusInternalServerError, "audit failure; plugin deletion aborted")
		return
	}

	if snapErr := h.snapshotPluginsBeforeDelete(request.Context(), client); snapErr != nil {
		_ = h.recordAudit(request, "plugin.delete", "plugin", target, "failure", map[string]any{"error": snapErr.Error()})
		var persistErr *archivePersistError
		if errors.As(snapErr, &persistErr) {
			writeInternalError(writer, persistErr)
			return
		}
		writePluginFacadeError(writer, snapErr)
		return
	}
	result, err := client.DeletePlugin(request.Context(), pluginID)
	if err != nil {
		_ = h.recordAudit(request, "plugin.delete", "plugin", target, "failure", map[string]any{"error": err.Error()})
		writePluginFacadeError(writer, err)
		return
	}

	h.pluginIdentities.forget(pluginID)
	h.publishStateSync(stateScopeIdentityDirectory)

	_ = h.recordAudit(request, "plugin.delete", "plugin", target, "success", map[string]any{
		"file_deleted":       result.FileDeleted,
		"configured_removed": result.ConfiguredRemoved,
	})

	writeJSON(writer, http.StatusOK, DeletePluginResponseDTO{
		Status:            "ok",
		ID:                pluginID,
		FileDeleted:       result.FileDeleted,
		ConfiguredRemoved: result.ConfiguredRemoved,
		RestartRequired:   result.RestartRequired,
	})
}

// listPluginStore is the catalog every configured registry offers, joined by CPA
// with what is installed. A registry that failed is reported beside the entries the
// others returned rather than failing the page.
//
// @Summary List plugin store catalog
// @Description Return available plugins across configured store registries alongside installed state and per-source errors.
// @Tags Plugins
// @Produce json
// @Security CookieAuth
// @Param refresh query boolean false "Force refresh of remote plugin store registries"
// @Param If-None-Match header string false "ETag from a previous response (when no source errors are present)"
// @Success 200 {object} PluginStoreResponseDTO
// @Success 304 "Not Modified"
// @Failure 401 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Router /v1/management/plugin-store [get]
func (h *Handler) listPluginStore(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	client, ok := h.managementClientOrError(writer, request)
	if !ok {
		return
	}

	// Oh My CPA's own registry is part of what this console ships, so the source is
	// put in place before CPA is asked: a source CPA does not list is a source whose
	// entries cannot be installed.
	isOMCSourceEnabled, err := h.reconcileOMCPluginSource(request.Context(), request, client)
	if err != nil {
		writePluginSourceError(writer, err, false)
		return
	}

	refresh := strings.TrimSpace(request.URL.Query().Get("refresh"))
	shouldRefresh := strings.EqualFold(refresh, "true") || refresh == "1"
	store, err := h.readPluginStore(request.Context(), client, isOMCSourceEnabled, shouldRefresh)
	if err != nil {
		writePluginFacadeError(writer, err)
		return
	}

	projected := projectStorePlugins(store.Plugins, h.cfg.IsDemoMode)
	dto := PluginStoreResponseDTO{
		PluginsEnabled: store.PluginsEnabled,
		PluginsDir:     boundedText(store.PluginsDir, pluginTextLimit),
		Sources:        projectPluginStoreSources(store.Sources),
		SourceErrors:   projectPluginStoreSourceErrors(store.SourceErrors),
		Plugins:        projected,
		Total:          len(projected),
	}
	if len(dto.SourceErrors) > 0 {
		writeJSON(writer, http.StatusOK, dto)
		return
	}
	h.writePrivateCachedJSON(writer, request, "management-plugin-store", dto)
}

type installPluginRequest struct {
	SourceID string `json:"source_id"`
	Version  string `json:"version"`
}

// installPlugin installs a store plugin, or updates an installed one to the newest
// (or a named) release. The body is optional: without it the newest release from the
// only registry listing the id is installed.
//
// @Summary Install or update a store plugin
// @Description Install a plugin from the configured plugin store registries, optionally pinning source_id and version.
// @Tags Plugins
// @Accept json
// @Produce json
// @Security CookieAuth
// @Param id path string true "Plugin ID"
// @Param body body installPluginRequest false "Optional source_id and version"
// @Success 200 {object} InstallPluginResponseDTO
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 404 {object} ErrorResponseDTO
// @Failure 409 {object} ErrorResponseDTO
// @Failure 413 {object} ErrorResponseDTO
// @Failure 429 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Router /v1/management/plugin-store/{id}/install [post]
func (h *Handler) installPlugin(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	pluginID, ok := pluginIDFromRequest(writer, request)
	if !ok {
		return
	}

	var req installPluginRequest
	if request.Body != nil && request.ContentLength != 0 {
		request.Body = http.MaxBytesReader(writer, request.Body, 4*1024)
		raw, err := io.ReadAll(request.Body)
		if err != nil {
			if maxBytes, tooLarge := isRequestBodyTooLarge(err); tooLarge {
				writeRequestBodyTooLarge(writer, maxBytes)
				return
			}
			writeError(writer, http.StatusBadRequest, "invalid request body")
			return
		}
		if strings.TrimSpace(string(raw)) != "" {
			decoder := json.NewDecoder(strings.NewReader(string(raw)))
			decoder.DisallowUnknownFields()
			if err := decoder.Decode(&req); err != nil {
				writeError(writer, http.StatusBadRequest, "invalid request body")
				return
			}
			if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
				writeError(writer, http.StatusBadRequest, "invalid request body")
				return
			}
		}
	}
	req.SourceID = strings.TrimSpace(req.SourceID)
	req.Version = strings.TrimSpace(req.Version)
	if len(req.SourceID) > 128 || len(req.Version) > 128 {
		writeError(writer, http.StatusBadRequest, "source_id and version must be at most 128 characters")
		return
	}

	client, ok := h.managementClientOrError(writer, request)
	if !ok {
		return
	}

	// An install names a source, so the managed registry has to be in CPA's list
	// before the request reaches it - including after a configuration edit that
	// removed it.
	if _, err := h.reconcileOMCPluginSource(request.Context(), request, client); err != nil {
		writePluginSourceError(writer, err, false)
		return
	}

	target := security.RedactText(pluginID)
	details := map[string]any{}
	if req.SourceID != "" {
		details["source_id"] = req.SourceID
	}
	if req.Version != "" {
		details["version"] = req.Version
	}
	if auditErr := h.recordAudit(request, "plugin.install", "plugin_store", target, "attempt", details); auditErr != nil {
		writeError(writer, http.StatusInternalServerError, "audit failure; install aborted")
		return
	}

	result, err := client.InstallPlugin(request.Context(), pluginID, req.SourceID, req.Version)
	if err != nil {
		_ = h.recordAudit(request, "plugin.install", "plugin_store", target, "failure", map[string]any{"error": err.Error()})
		writePluginFacadeError(writer, err)
		return
	}

	h.pluginIdentities.forget(pluginID)
	h.identityArchive.reset()
	h.publishStateSync(stateScopeIdentityDirectory)

	_ = h.recordAudit(request, "plugin.install", "plugin_store", target, "success", map[string]any{"version": boundedText(result.Version, 128)})

	writeJSON(writer, http.StatusOK, InstallPluginResponseDTO{
		Status:          "ok",
		ID:              pluginID,
		Version:         boundedText(result.Version, pluginTextLimit),
		SourceName:      boundedText(result.SourceName, pluginTextLimit),
		PluginsEnabled:  result.PluginsEnabled,
		RestartRequired: result.RestartRequired,
	})
}

// CheckPluginUpdates observes CPA's store on the shared release-check schedule.
// It only reads: source reconciliation remains an audited, request-owned operation.
func (h *Handler) CheckPluginUpdates(ctx context.Context) {
	if err := h.observePluginUpdates(ctx); err != nil && ctx.Err() == nil {
		h.logger.Warn("plugin update check failed", "error", security.RedactText(err.Error()))
	}
	// The reminder is derived from this observation, so an open console re-reads it even when
	// the store could not be read: a failure changes the answer too.
	h.NotifyUpdateObservations()
}

func (h *Handler) observePluginUpdates(ctx context.Context) error {
	instance, err := h.repo.GetInstance(ctx, defaultInstanceID())
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	client, err := h.clientForInstance(ctx, instance)
	if err != nil {
		return err
	}
	isSourceEnabled, err := h.pluginSourceEnabled(ctx)
	if err != nil {
		return err
	}
	_, err = h.readPluginStore(ctx, client, isSourceEnabled, false)
	return err
}

// readPluginStore shares manual and scheduled observation. The installed list is
// read first so removal stays authoritative even when registry reads fail.
func (h *Handler) readPluginStore(ctx context.Context, client *management.Client, isSourceEnabled, shouldRefresh bool) (management.PluginStore, error) {
	list, err := client.PluginList(ctx)
	if err != nil {
		return management.PluginStore{}, err
	}
	h.pluginIdentities.retainInstalled(list.Plugins)
	store, err := client.PluginStore(ctx, shouldRefresh)
	if err != nil {
		return management.PluginStore{}, err
	}
	if !isSourceEnabled {
		dropOMCPluginSource(&store)
	}
	h.pluginIdentities.remember(store)
	return store, nil
}
