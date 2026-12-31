package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
)

type modelCatalogRefreshRequest struct {
	IncludePlugins bool   `json:"include_plugins,omitempty"`
	PluginID       string `json:"plugin_id,omitempty"`
}

type modelCatalogRefreshDTO struct {
	OK               bool                           `json:"ok"`
	Catalogs         []modelCatalogOutcomeDTO       `json:"catalogs"`
	ChangedProviders []string                       `json:"changed_providers"`
	Plugins          *[]PluginModelRefreshResultDTO `json:"plugins,omitempty"`
	PluginErrorCode  string                         `json:"plugin_error_code,omitempty"`
	Code             string                         `json:"code,omitempty"`
	Error            string                         `json:"error,omitempty"`
}

// ModelCatalogRefreshErrorResponseDTO describes a 502 catalog refresh failure, covering both
// early CPA/network errors and partial-completion catalog outcomes.
type ModelCatalogRefreshErrorResponseDTO struct {
	OK               *bool                          `json:"ok,omitempty"`
	Catalogs         []modelCatalogOutcomeDTO       `json:"catalogs,omitempty"`
	ChangedProviders []string                       `json:"changed_providers,omitempty"`
	Plugins          *[]PluginModelRefreshResultDTO `json:"plugins,omitempty"`
	PluginErrorCode  string                         `json:"plugin_error_code,omitempty"`
	Code             string                         `json:"code,omitempty"`
	Error            string                         `json:"error,omitempty"`
}

type modelCatalogOutcomeDTO struct {
	Catalog          string   `json:"catalog"`
	Status           string   `json:"status"`
	ChangedProviders []string `json:"changed_providers"`
	ErrorCode        string   `json:"error_code,omitempty"`
}

// refreshModelSquareCatalogs updates CPA catalogs and provenance before the page re-reads.
//
// @Summary Refresh Model Square upstream catalogs
// @Description Trigger CPA model catalog refresh (optionally including runtime plugin model registrations on CPA v8.1.42+) and update local model provenance cache.
// @Tags ModelSquare
// @Accept json
// @Produce json
// @Security CookieAuth
// @Param body body modelCatalogRefreshRequest false "Optional plugin model refresh options"
// @Success 200 {object} modelCatalogRefreshDTO
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 404 {object} ErrorResponseDTO
// @Failure 409 {object} ErrorResponseDTO
// @Failure 413 {object} ErrorResponseDTO
// @Failure 422 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Failure 501 {object} ErrorResponseDTO
// @Failure 502 {object} ModelCatalogRefreshErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/management/model-square/refresh-catalogs [post]
func (h *Handler) refreshModelSquareCatalogs(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	var req modelCatalogRefreshRequest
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
	req.PluginID = strings.TrimSpace(req.PluginID)
	if req.PluginID != "" && (len(req.PluginID) > 256 || strings.ContainsAny(req.PluginID, "/\\")) {
		writeError(writer, http.StatusBadRequest, "invalid plugin_id")
		return
	}

	client, isReady := h.managementClientOrError(writer, request)
	if !isReady {
		return
	}
	if err := h.recordAudit(request, "model_catalog.refresh", "model_catalog", "all", "attempt", nil); err != nil {
		writeAuditFailure(writer, "audit log failure; model catalog refresh aborted")
		return
	}
	result, meta, err := client.RefreshModelCatalogs(request.Context(), management.ModelCatalogRefreshRequest{
		IncludePlugins: req.IncludePlugins,
		PluginID:       req.PluginID,
	})
	if req.IncludePlugins || req.PluginID != "" {
		h.invalidateReadCachesForScopes("management-plugins")
	}
	if h.readCaches != nil {
		h.readCaches.staticModelDefs.Invalidate()
		h.readCaches.oauthChannelDefs.Invalidate()
		h.readCaches.gatewayModels.Invalidate()
		h.readCaches.routingModels.Invalidate()
	}
	// A partial or unreadable catalog response can still have changed membership.
	// Publish refreshed provenance before returning so the button's re-read sees it.
	provenanceErr := h.RefreshModelSquareProvenance(request.Context())
	if provenanceErr != nil {
		// Preserve the last good cache and retry independently of this request.
		h.requestModelSquareProvenanceRefresh()
	}
	if err != nil {
		status, code, message := classifyModelCatalogRefreshError(err)
		h.recordModelCatalogRefreshOutcome(request, "failure", map[string]any{"code": code, "provenance_refreshed": provenanceErr == nil})
		writeJSON(writer, status, map[string]string{"error": message, "code": code})
		return
	}
	dto := projectModelCatalogRefresh(result, meta.StatusCode)
	if provenanceErr != nil && dto.OK {
		dto.OK = false
		dto.Code = "catalog_refresh_failed"
		dto.Error = "Model provenance cache refresh failed"
	}
	outcome := "success"
	status := http.StatusOK
	if !dto.OK {
		outcome = "failure"
		status = http.StatusBadGateway
	}
	auditDetails := map[string]any{
		"catalogs": dto.Catalogs, "changed_providers": dto.ChangedProviders, "provenance_refreshed": provenanceErr == nil,
	}
	if dto.Plugins != nil {
		auditDetails["plugins"] = *dto.Plugins
	}
	if dto.PluginErrorCode != "" {
		auditDetails["plugin_error_code"] = dto.PluginErrorCode
	}
	h.recordModelCatalogRefreshOutcome(request, outcome, auditDetails)
	writeJSON(writer, status, dto)
}

func classifyModelCatalogRefreshError(err error) (status int, code string, message string) {
	var httpErr *management.HTTPError
	if errors.As(err, &httpErr) && httpErr.Body != "" {
		var body struct {
			Error string `json:"error"`
		}
		if json.Unmarshal([]byte(httpErr.Body), &body) == nil {
			switch body.Error {
			case "plugin_not_found":
				return http.StatusNotFound, "plugin_not_found", "plugin not found or disabled"
			case "plugin_fused":
				return http.StatusConflict, "plugin_fused", "plugin is fused"
			case "plugin_model_refresh_unavailable":
				return http.StatusServiceUnavailable, "plugin_model_refresh_unavailable", "plugin model refresh is unavailable"
			case "invalid_plugin_id":
				return http.StatusUnprocessableEntity, "invalid_plugin_id", "invalid plugin id"
			case "plugin_model_refresh_failed":
				return http.StatusBadGateway, "plugin_model_refresh_failed", "CPA plugin model refresh failed"
			}
		}
	}
	if management.IsMissingCapability(err) {
		return http.StatusNotImplemented, "catalog_refresh_unsupported", "CPA does not support model catalog refresh"
	}
	return http.StatusBadGateway, "catalog_refresh_failed", "CPA model catalog refresh failed"
}

func (h *Handler) recordModelCatalogRefreshOutcome(request *http.Request, outcome string, details map[string]any) {
	// Disconnecting after the POST must not prevent recording its known outcome.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(request.Context()), 5*time.Second)
	defer cancel()
	// CPA may already have published providers. An audit failure cannot undo it
	// and must not invite a duplicate mutation by replacing the refresh result.
	_ = h.recordAudit(request.WithContext(ctx), "model_catalog.refresh", "model_catalog", "all", outcome, details)
}

func projectModelCatalogRefresh(result management.ModelCatalogRefreshResult, upstreamStatus int) modelCatalogRefreshDTO {
	dto := modelCatalogRefreshDTO{
		OK:               result.OK != nil && *result.OK && upstreamStatus == http.StatusOK,
		Catalogs:         make([]modelCatalogOutcomeDTO, 0, 3),
		ChangedProviders: []string{},
		Plugins:          projectPluginModelRefreshResults(result.Plugins),
	}
	if result.Error != "" {
		dto.PluginErrorCode = result.Error
		dto.OK = false
	}
	for _, catalog := range []string{"catalog", "codex-catalog", "devin-catalog"} {
		outcome, hasOutcome := result.Catalogs[catalog]
		projected := modelCatalogOutcomeDTO{Catalog: catalog, Status: "error", ChangedProviders: []string{}}
		switch {
		case hasOutcome && outcome.Refreshed && !outcome.Skipped && outcome.Error == "":
			projected.Status = "refreshed"
			projected.ChangedProviders = safeModelCatalogProviders(outcome.ChangedProviders)
		case hasOutcome && outcome.Skipped && !outcome.Refreshed && outcome.Error == "":
			projected.Status = "skipped"
		case hasOutcome && !outcome.Refreshed && !outcome.Skipped && outcome.Error != "":
			projected.ErrorCode = "refresh_failed"
		default:
			projected.ErrorCode = "invalid_response"
		}
		if projected.Status == "error" {
			dto.OK = false
		}
		dto.Catalogs = append(dto.Catalogs, projected)
		dto.ChangedProviders = append(dto.ChangedProviders, projected.ChangedProviders...)
	}
	slices.Sort(dto.ChangedProviders)
	dto.ChangedProviders = slices.Compact(dto.ChangedProviders)
	if !dto.OK {
		dto.Code = "catalog_refresh_failed"
		dto.Error = "CPA model catalog refresh failed"
	}
	return dto
}

func projectPluginModelRefreshResults(plugins *[]management.PluginModelRefreshResult) *[]PluginModelRefreshResultDTO {
	if plugins == nil {
		return nil
	}
	projected := make([]PluginModelRefreshResultDTO, 0, min(len(*plugins), pluginListLimit))
	for _, entry := range *plugins {
		if len(projected) >= pluginListLimit {
			break
		}
		pluginID := boundedText(entry.PluginID, pluginTextLimit)
		if pluginID == "" {
			continue
		}
		projected = append(projected, PluginModelRefreshResultDTO{
			PluginID:         pluginID,
			RefreshedAuths:   max(0, entry.RefreshedAuths),
			RegisteredModels: max(0, entry.RegisteredModels),
		})
	}
	return &projected
}

func safeModelCatalogProviders(providers []string) []string {
	projected := []string{}
	for _, provider := range providers {
		// These are the finite identifiers CPA's three native catalogs publish,
		// not arbitrary labels from its source document or plugin registry.
		switch provider {
		case "claude", "gemini", "gemini-interactions", "vertex", "aistudio", "codex", "kimi", "kimi-ai", "kimi.ai", "kimi.com", "antigravity", "xai", "devin", "meta", "copilot", "google-ultra":
			projected = append(projected, provider)
		}
	}
	slices.Sort(projected)
	return slices.Compact(projected)
}
