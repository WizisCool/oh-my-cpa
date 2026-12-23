package api

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/configyaml"
	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/operations"
	"github.com/oh-my-cpa/oh-my-cpa/internal/statecoord"
)

type configPutScalarRequest struct {
	Value any `json:"value"`
}

type configSourcePutRequest struct {
	YAML     string `json:"yaml"`
	Revision string `json:"revision,omitempty"`
}

// ManagementConfigResponseDTO represents the redacted CPA v8 configuration editor view.
type ManagementConfigResponseDTO struct {
	Version       uint64                      `json:"version,omitempty"`
	Scalars       management.ConfigScalarsDTO `json:"scalars"`
	SupportedKeys []string                    `json:"supported_keys"`
	Revision      string                      `json:"revision"`
	SafeYAML      string                      `json:"safe_yaml"`
	StoredLayout  string                      `json:"stored_layout"`
}

// ManagementConfigPatchResponseDTO reports a saved config patch and the refreshed safe YAML baseline.
type ManagementConfigPatchResponseDTO struct {
	Status   string `json:"status"`
	Revision string `json:"revision,omitempty"`
	SafeYAML string `json:"safe_yaml,omitempty"`
}

// ManagementConfigScalarResponseDTO reports the saved scalar config key, value, and optional state version.
type ManagementConfigScalarResponseDTO struct {
	Status  string `json:"status"`
	Key     string `json:"key"`
	Value   any    `json:"value"`
	Version uint64 `json:"version,omitempty"`
}

// ManagementConfigSourceResponseDTO returns the raw CPA v8 YAML configuration source.
type ManagementConfigSourceResponseDTO struct {
	YAML      string `json:"yaml"`
	SizeBytes int    `json:"size_bytes"`
	Revision  string `json:"revision"`
}

// ManagementConfigSourcePutResponseDTO confirms a whole-document YAML save and returns the stored rendering.
type ManagementConfigSourcePutResponseDTO struct {
	Status    string `json:"status"`
	Revision  string `json:"revision,omitempty"`
	YAML      string `json:"yaml,omitempty"`
	SizeBytes int    `json:"size_bytes,omitempty"`
}

// managementConfigGet serves the configuration editor: CPA's v8 view of the
// stored file with secrets masked, the revision every save is checked against,
// and whether the stored file is still in the pre-v8 layout (its first save
// converts it, after a backup).
//
// @Summary Get sanitized CPA configuration
// @Description Return redacted CPA v8 configuration scalars, supported keys, safe YAML, revision, and stored layout.
// @Tags Config
// @Produce json
// @Security CookieAuth
// @Success 200 {object} ManagementConfigResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Router /v1/management/config [get]
func (h *Handler) managementConfigGet(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	if h.stateCoord != nil {
		if _, ok := h.managementClientOrError(writer, request); !ok {
			return
		}
		envelope, err := statecoord.ProjectTyped(request.Context(), h.stateCoord, func(state projectedConfigState, version uint64) (ManagementConfigResponseDTO, error) {
			return ManagementConfigResponseDTO{
				Version:       version,
				Scalars:       state.Scalars,
				SupportedKeys: management.KnownScalarKeys(),
				Revision:      state.Revision,
				SafeYAML:      state.SafeYAML,
				StoredLayout:  state.StoredLayout,
			}, nil
		})
		if err != nil {
			writeCPAFacadeError(writer, err)
			return
		}
		if envelope.Data.Revision != "" {
			writer.Header().Set("ETag", fmt.Sprintf("%q", envelope.Data.Revision))
		}
		setStateVersionHeader(writer, envelope.Version)
		writeJSON(writer, http.StatusOK, envelope.Data)
		return
	}

	client, ok := h.managementClientOrError(writer, request)
	if !ok {
		return
	}

	scalars, err := client.ConfigScalars(request.Context())
	if err != nil {
		writeCPAFacadeError(writer, err)
		return
	}
	viewYAML, err := client.ConfigYAML(request.Context())
	if err != nil {
		writeCPAFacadeError(writer, err)
		return
	}
	storedLayout := storedConfigLayoutUnknown
	if isV8, _, err := client.IsStoredConfigV8(request.Context()); err == nil {
		storedLayout = storedConfigLayoutLegacy
		if isV8 {
			storedLayout = storedConfigLayoutV8
		}
	}

	rev := configyaml.ComputeRevision(viewYAML)
	safeYAML, err := configyaml.SanitizeSafeYAML(viewYAML)
	if err != nil {
		safeYAML = ""
	}

	writer.Header().Set("ETag", fmt.Sprintf("%q", rev))
	writeJSON(writer, http.StatusOK, ManagementConfigResponseDTO{
		Scalars:       scalars,
		SupportedKeys: management.KnownScalarKeys(),
		Revision:      rev,
		SafeYAML:      safeYAML,
		StoredLayout:  storedLayout,
	})
}

// The layout of the stored file, which only decides whether the next save
// converts it. Every read and write of the editor is in the v8 layout either way.
const (
	storedConfigLayoutV8      = "v8"
	storedConfigLayoutLegacy  = "legacy"
	storedConfigLayoutUnknown = "unknown"
)

type configPatchRequest struct {
	Revision string                    `json:"revision"`
	Changes  []management.ConfigChange `json:"changes"`
}

// MAX_CONFIG_CHANGES bounds one save. The editor sends one change per edited
// setting, so a larger set is not something it produces.
const MAX_CONFIG_CHANGES = 256

// managementConfigSourceBodyLimit leaves room for JSON string escaping and framing
// around a full CONFIG_YAML_LIMIT document on PUT /config/source; the handler
// and UpdateConfigYAML enforce CONFIG_YAML_LIMIT on the decoded YAML itself.
const managementConfigSourceBodyLimit = 2 * management.CONFIG_YAML_LIMIT

// managementConfigPatch saves only the settings the operator changed.
//
// @Summary Patch CPA configuration fields
// @Description Apply selective CPA v8 config path updates under If-Match/revision check with sentinel restoration and pre-write backup.
// @Tags Config
// @Accept json
// @Produce json
// @Security CookieAuth
// @Param If-Match header string false "Expected configuration revision"
// @Param body body configPatchRequest true "Config patch payload"
// @Success 200 {object} ManagementConfigPatchResponseDTO
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 409 {object} ErrorResponseDTO
// @Failure 413 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/management/config [patch]
func (h *Handler) managementConfigPatch(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")

	var req configPatchRequest
	if err := decodeManagementJSON(writer, request, management.CONFIG_YAML_LIMIT, &req); err != nil {
		return
	}
	defer request.Body.Close()
	if len(req.Changes) == 0 {
		writeJSON(writer, http.StatusBadRequest, map[string]any{"error": "no configuration changes to save", "code": "config_no_changes"})
		return
	}
	if len(req.Changes) > MAX_CONFIG_CHANGES {
		writeError(writer, http.StatusBadRequest, "too many configuration changes in one save")
		return
	}
	expectedRev := requestedConfigRevision(request, req.Revision)
	if expectedRev == "" {
		writeMissingRevision(writer)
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
	h.configMu.Lock()
	defer h.configMu.Unlock()

	currentYAML, expectedStoredETag, ok := h.currentConfigAtRevisionFast(writer, request, client, expectedRev)
	if !ok {
		return
	}
	paths := make([]string, 0, len(req.Changes))
	for index, change := range req.Changes {
		paths = append(paths, strings.Join(change.Path, "."))
		if change.Remove {
			continue
		}
		restored, err := configyaml.RestoreSentinelsAt(change.Value, change.Path, currentYAML)
		if err != nil {
			writeJSON(writer, http.StatusBadRequest, map[string]any{"error": "failed to process configuration sentinels: " + err.Error(), "code": "config_sentinel_unrestorable"})
			return
		}
		req.Changes[index].Value = restored
	}

	if auditErr := h.recordAudit(request, "config.save_changes", "config", "config_changes", "attempt", map[string]any{"revision": expectedRev, "paths": paths}); auditErr != nil {
		writeError(writer, http.StatusInternalServerError, "audit log failure; config save aborted")
		return
	}
	applyCtx := request.Context()
	if expectedStoredETag != "" {
		applyCtx = management.WithExpectedStoredETag(applyCtx, expectedStoredETag)
	}
	if err := client.ApplyConfigChanges(applyCtx, req.Changes); err != nil {
		if expectedStoredETag != "" && errors.Is(err, management.ErrConfigChanged) && !errors.Is(err, management.ErrConfigPartiallyApplied) {
			_ = h.recordAudit(request, "config.save_changes", "config", "config_changes", "failure", configWriteFailureDetail(err, map[string]any{"paths": paths}))
			h.writeConfigRevisionConflict(writer, request, client)
			return
		}
		_ = h.recordAudit(request, "config.save_changes", "config", "config_changes", "failure", configWriteFailureDetail(err, map[string]any{"paths": paths}))
		if errors.Is(err, management.ErrConfigPartiallyApplied) {
			h.afterConfigWrite()
			if touchesGitHubTokenPath(paths) {
				h.resetReleaseCheckFloor()
			}
		}
		if errors.Is(err, management.ErrInvalidConfigChange) {
			writeJSON(writer, http.StatusBadRequest, map[string]any{"error": err.Error(), "code": "config_invalid_change"})
			return
		}
		writeCPAFacadeError(writer, scrubConfigRejection(err, currentYAML))
		return
	}
	h.afterConfigWriteSideEffects()
	if touchesGitHubTokenPath(paths) {
		h.resetReleaseCheckFloor()
	}
	// The managed plugin source is a key of this document. A save that removed it is
	// repaired here, inside the save's own lock scope, so the revision read below is
	// the document the editor compares its next save against.
	_, savedYAML, savedMeta, reconcileErr := h.reconcileOMCPluginSourceLockedWithYAML(request.Context(), request, client)
	if reconcileErr != nil {
		h.invalidateCoordinator(stateConfigScopes...)
		_ = h.recordAudit(request, "config.save_changes", "config", "config_changes", "success", map[string]any{"paths": paths})
		writePluginSourceError(writer, reconcileErr, true)
		return
	}
	// The write landed. CPA renders what it stored in its own layout, so the
	// editor's next baseline is read back rather than assumed; when no plugin
	// source repair was needed, reuse the YAML already read during reconcile.
	response := ManagementConfigPatchResponseDTO{Status: "ok"}
	auditDetail := map[string]any{"paths": paths}
	var readbackErr error
	if savedYAML == "" {
		savedYAML, savedMeta, readbackErr = client.ConfigYAMLWithMeta(request.Context())
	}
	if readbackErr == nil && savedYAML != "" {
		newRev := configyaml.ComputeRevision(savedYAML)
		safeYAML, _ := configyaml.SanitizeSafeYAML(savedYAML)
		response.Revision = newRev
		response.SafeYAML = safeYAML
		auditDetail["revision"] = newRev
		writer.Header().Set("ETag", fmt.Sprintf("%q", newRev))
		h.refreshCoordinatorAfterDirectWrite(request.Context(), savedYAML, savedMeta)
	} else {
		h.invalidateCoordinator(stateConfigScopes...)
	}
	// The configuration is already stored; recordAudit logs failures, and the
	// editor still needs the saved baseline to prepare its next change.
	_ = h.recordAudit(request, "config.save_changes", "config", "config_changes", "success", auditDetail)
	writeJSON(writer, http.StatusOK, response)
}

// requestedConfigRevision reads the revision a save was prepared against.
func requestedConfigRevision(request *http.Request, bodyRevision string) string {
	expected := strings.Trim(strings.TrimSpace(request.Header.Get("If-Match")), `"`)
	if expected == "" {
		expected = strings.Trim(strings.TrimSpace(bodyRevision), `"`)
	}
	return expected
}

func writeMissingRevision(writer http.ResponseWriter) {
	writeJSON(writer, http.StatusBadRequest, map[string]any{
		"error": "config revision or If-Match header is required for conflict protection",
		"code":  "missing_revision",
	})
}

// currentConfigAtRevisionFast reuses the clean StateCoordinator YAML and strong
// stored-file ETag when the caller's expectedRev matches, deferring upstream
// freshness verification to the write's pre-write StoredConfigYAML (?raw=true)
// check via management.WithExpectedStoredETag. When StateCoordinator is absent,
// unready, lacks a verified ?raw=true ETag, or disagrees on expectedRev, it
// falls back to live currentConfigAtRevision.
func (h *Handler) currentConfigAtRevisionFast(writer http.ResponseWriter, request *http.Request, client *management.Client, expectedRev string) (string, string, bool) {
	if err := h.flushCoordinatorWithinGate(request.Context()); err != nil {
		writeCPAFacadeError(writer, err)
		return "", "", false
	}
	if h.stateCoord != nil && !h.stateCoord.IsDirty() {
		type fastConfigBaseline struct {
			yaml       string
			storedETag string
		}
		if env, ready, err := statecoord.PeekTyped(h.stateCoord, func(state projectedConfigState, _ uint64) (fastConfigBaseline, error) {
			if state.IsBaselineUnknown || !state.RawMatchesStoredETag || !management.IsStrongETag(state.StoredETag) || state.ViewYAML == "" {
				return fastConfigBaseline{}, errStateSliceUnavailable
			}
			if !strings.EqualFold(expectedRev, state.Revision) {
				return fastConfigBaseline{}, errStateSliceUnavailable
			}
			return fastConfigBaseline{yaml: state.ViewYAML, storedETag: state.StoredETag}, nil
		}); err == nil && ready {
			return env.Data.yaml, env.Data.storedETag, true
		}
	}
	currentYAML, ok := h.currentConfigAtRevision(writer, request, client, expectedRev)
	return currentYAML, "", ok
}

func (h *Handler) writeConfigRevisionConflict(writer http.ResponseWriter, request *http.Request, client *management.Client) {
	h.invalidateCoordinator("management-config")
	payload := map[string]any{
		"error": "configuration has been modified by another session",
		"code":  "config_conflict",
	}
	if latestYAML, err := client.ConfigYAML(request.Context()); err == nil {
		payload["current_revision"] = configyaml.ComputeRevision(latestYAML)
	}
	writeJSON(writer, http.StatusConflict, payload)
}

// currentConfigAtRevision reads the v8 view a save is based on and refuses the
// save when it is no longer the revision the operator edited.
func (h *Handler) currentConfigAtRevision(writer http.ResponseWriter, request *http.Request, client *management.Client, expectedRev string) (string, bool) {
	if err := h.flushCoordinatorWithinGate(request.Context()); err != nil {
		writeCPAFacadeError(writer, err)
		return "", false
	}
	currentYAML, err := client.ConfigYAML(request.Context())
	if err != nil {
		writeCPAFacadeError(writer, err)
		return "", false
	}
	currentRev := configyaml.ComputeRevision(currentYAML)
	if !strings.EqualFold(expectedRev, currentRev) {
		h.invalidateCoordinator("management-config")
		writeJSON(writer, http.StatusConflict, map[string]any{
			"error":            "configuration has been modified by another session",
			"code":             "config_conflict",
			"current_revision": currentRev,
		})
		return "", false
	}
	return currentYAML, true
}

func (h *Handler) afterConfigWriteSideEffects() {
	h.releaseToken.invalidate()
	h.notifyModelCatalogChanged()
	// The saved document may have re-keyed a provider, so the masks resolved from
	// the credential lists it contains are no longer known to be current.
	h.providerKeyMasks.invalidate()
	h.invalidateClientKeyCatalog()
}

// afterConfigWrite drops what a configuration write may have made stale.
func (h *Handler) afterConfigWrite() {
	h.afterConfigWriteSideEffects()
	h.invalidateCoordinator(stateConfigScopes...)
}

func (h *Handler) resetReleaseCheckFloor() {
	if h == nil || h.release == nil {
		return
	}
	h.release.ResetCheckFloor()
}

func touchesGitHubTokenPath(paths []string) bool {
	return slices.Contains(paths, "server") || slices.Contains(paths, "server.github-token")
}

func githubTokenChangedInYAML(beforeYAML, afterYAML string) bool {
	beforeToken, beforeErr := extractGitHubTokenFromYAML(beforeYAML)
	afterToken, afterErr := extractGitHubTokenFromYAML(afterYAML)
	if beforeErr != nil || afterErr != nil {
		return true
	}
	return beforeToken != afterToken
}

// @Summary Set a scalar CPA configuration setting
// @Description Validate and update a single scalar CPA configuration key.
// @Tags Config
// @Accept json
// @Produce json
// @Security CookieAuth
// @Param key path string true "Scalar configuration key"
// @Param body body configPutScalarRequest true "New scalar value"
// @Success 200 {object} ManagementConfigScalarResponseDTO
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 413 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/management/config/{key} [put]
func (h *Handler) managementConfigPutScalar(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	key := chi.URLParam(request, "key")
	if key == "" {
		writeError(writer, http.StatusBadRequest, "config key is required")
		return
	}

	_, ok := h.managementClientOrError(writer, request)
	if !ok {
		return
	}

	var req configPutScalarRequest
	if err := decodeManagementJSON(writer, request, 64*1024, &req); err != nil {
		return
	}
	defer request.Body.Close()

	validatedVal, err := validateScalarValue(key, req.Value)
	if err != nil {
		writeError(writer, http.StatusBadRequest, err.Error())
		return
	}

	if auditErr := h.recordAudit(request, "config.save_scalar", "config", key, "attempt", nil); auditErr != nil {
		writeError(writer, http.StatusInternalServerError, "audit log failure; config save aborted")
		return
	}

	if h.stateCoord != nil {
		version, mutErr := h.mutateCoordinatorWithAudit(request, stateDomainScalars, "config.save_scalar", "config", key, map[string]any{"key": key}, func(state *projectedConfigState) error {
			if _, changeErr := management.ScalarConfigChange(key, validatedVal); changeErr != nil {
				return changeErr
			}
			management.ApplyScalarToDTO(&state.Scalars, key, validatedVal)
			management.ApplyScalarToRoutingSettings(&state.RoutingSettings, key, validatedVal)
			if state.PendingScalars == nil {
				state.PendingScalars = make(map[string]pendingScalarEntry)
			}
			state.ScalarSeq++
			state.PendingScalars[key] = pendingScalarEntry{Value: validatedVal, Seq: state.ScalarSeq}
			return nil
		})
		if mutErr != nil {
			_ = h.recordAudit(request, "config.save_scalar", "config", key, "failure", map[string]any{"error": mutErr.Error()})
			writeProviderWriteError(writer, mutErr)
			return
		}
		setStateVersionHeader(writer, version)
		writeJSON(writer, http.StatusOK, ManagementConfigScalarResponseDTO{
			Status:  "ok",
			Key:     key,
			Value:   validatedVal,
			Version: version,
		})
		return
	}

	if err := h.operationsService().SetScalar(request.Context(), key, validatedVal, ""); err != nil {
		_ = h.recordAudit(request, "config.save_scalar", "config", key, "failure", map[string]any{"error": err.Error()})
		if err.Error() == "write_busy" {
			writeProviderWriteError(writer, errProviderWriteBusy)
		} else {
			writeCPAFacadeError(writer, err)
		}
		return
	}
	h.notifyModelCatalogChanged()
	if auditErr := h.recordAudit(request, "config.save_scalar", "config", key, "success", map[string]any{"key": key}); auditErr != nil {
		writeError(writer, http.StatusInternalServerError, "audit log failure; operation aborted")
		return
	}

	writeJSON(writer, http.StatusOK, ManagementConfigScalarResponseDTO{
		Status: "ok",
		Key:    key,
		Value:  validatedVal,
	})
}

func validateScalarValue(key string, value any) (any, error) {
	return operations.ValidateScalarValue(key, value)
}

// managementConfigSourceGet returns CPA's v8 view of config.yaml, secrets
// included.
//
// @Summary Reveal raw CPA config.yaml source
// @Description Return the unredacted CPA v8 config.yaml source after recording a fail-closed audit event.
// @Tags Config
// @Produce json
// @Security CookieAuth
// @Success 200 {object} ManagementConfigSourceResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Router /v1/management/config/source [get]
func (h *Handler) managementConfigSourceGet(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")

	client, ok := h.managementClientOrError(writer, request)
	if !ok {
		return
	}
	if h.stateCoord != nil && h.stateCoord.IsDirty() {
		if flushErr := h.stateCoord.FlushNow(request.Context()); flushErr != nil {
			writeCPAFacadeError(writer, flushErr)
			return
		}
	}

	yamlStr, err := client.ConfigYAML(request.Context())
	if err != nil {
		_ = h.recordAudit(request, "config.reveal_source", "config", "config_source_yaml", "failure", map[string]any{"error": err.Error()})
		writeCPAFacadeError(writer, err)
		return
	}
	rev := configyaml.ComputeRevision(yamlStr)
	if auditErr := h.recordAudit(request, "config.reveal_source", "config", "config_source_yaml", "success", map[string]any{"revision": rev, "size_bytes": len(yamlStr)}); auditErr != nil {
		writeError(writer, http.StatusInternalServerError, "audit log failure; config reveal aborted")
		return
	}

	writer.Header().Set("ETag", fmt.Sprintf("%q", rev))
	writeJSON(writer, http.StatusOK, ManagementConfigSourceResponseDTO{
		YAML:      yamlStr,
		SizeBytes: len(yamlStr),
		Revision:  rev,
	})
}

// managementConfigSourcePut replaces the whole document from source mode. CPA
// validates it as a v8 document and refuses legacy field names itself, so a
// document it accepts is fully effective. The answer carries CPA's rendering of
// what it stored, which is the text the next save is compared against.
//
// @Summary Replace raw CPA config.yaml source
// @Description Replace the entire CPA v8 configuration YAML under revision guard and return the stored YAML and new revision.
// @Tags Config
// @Accept json
// @Produce json
// @Security CookieAuth
// @Param If-Match header string false "Expected configuration revision"
// @Param body body configSourcePutRequest true "Full YAML configuration payload"
// @Success 200 {object} ManagementConfigSourcePutResponseDTO
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 409 {object} ErrorResponseDTO
// @Failure 413 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/management/config/source [put]
func (h *Handler) managementConfigSourcePut(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")

	var req configSourcePutRequest
	if err := decodeManagementJSON(writer, request, managementConfigSourceBodyLimit, &req); err != nil {
		return
	}
	defer request.Body.Close()

	if strings.TrimSpace(req.YAML) == "" {
		writeError(writer, http.StatusBadRequest, "configuration YAML cannot be empty")
		return
	}
	if len(req.YAML) > management.CONFIG_YAML_LIMIT {
		writeRequestBodyTooLarge(writer, management.CONFIG_YAML_LIMIT)
		return
	}

	if synErr := configyaml.ValidateSyntax([]byte(req.YAML)); synErr != nil {
		writeJSON(writer, http.StatusBadRequest, map[string]any{
			"error":  "invalid YAML syntax: " + synErr.Error(),
			"code":   "yaml_syntax_error",
			"line":   synErr.Line,
			"column": synErr.Column,
		})
		return
	}

	expectedRev := requestedConfigRevision(request, req.Revision)
	if expectedRev == "" {
		writeMissingRevision(writer)
		return
	}

	client, ok := h.managementClientOrError(writer, request)
	if !ok {
		return
	}

	// The provider write gate covers this whole read-check-write as well. The
	// revision check below detects a change that already landed, but it cannot
	// detect one landing between the read and the PUT; a provider handler writing
	// the same configuration document in that gap would be silently overwritten
	// even though the revision check passed. Acquired before configMu so that
	// mutex, which serialises config saves against each other, is not held while
	// waiting for a provider write to finish.
	if err := h.providerWrites.acquire(request.Context()); err != nil {
		writeProviderWriteError(writer, err)
		return
	}
	defer h.providerWrites.release()

	h.configMu.Lock()
	defer h.configMu.Unlock()

	currentYAML, expectedStoredETag, ok := h.currentConfigAtRevisionFast(writer, request, client, expectedRev)
	if !ok {
		return
	}

	finalYAML, err := configyaml.RestoreSentinels(req.YAML, currentYAML)
	if err != nil {
		writeError(writer, http.StatusBadRequest, "failed to process configuration sentinels: "+err.Error())
		return
	}

	if auditErr := h.recordAudit(request, "config.save_source", "config", "config_source_yaml", "attempt", map[string]any{"revision": expectedRev, "size_bytes": len(finalYAML)}); auditErr != nil {
		writeError(writer, http.StatusInternalServerError, "audit log failure; config save aborted")
		return
	}
	updateCtx := request.Context()
	if expectedStoredETag != "" {
		updateCtx = management.WithExpectedStoredETag(updateCtx, expectedStoredETag)
	}
	if err := client.UpdateConfigYAML(updateCtx, finalYAML); err != nil {
		if expectedStoredETag != "" && errors.Is(err, management.ErrConfigChanged) {
			_ = h.recordAudit(request, "config.save_source", "config", "config_source_yaml", "failure", map[string]any{"error": publicCPAErrorMessage(err)})
			h.writeConfigRevisionConflict(writer, request, client)
			return
		}
		_ = h.recordAudit(request, "config.save_source", "config", "config_source_yaml", "failure", map[string]any{"error": publicCPAErrorMessage(err)})
		writeCPAFacadeError(writer, scrubConfigRejection(err, currentYAML))
		return
	}

	h.afterConfigWriteSideEffects()
	if githubTokenChangedInYAML(currentYAML, finalYAML) {
		h.resetReleaseCheckFloor()
	}
	// A whole-document save can drop the managed plugin source too; restore it inside
	// the save's lock scope so the baseline returned here already contains it.
	_, savedYAML, savedMeta, reconcileErr := h.reconcileOMCPluginSourceLockedWithYAML(request.Context(), request, client)
	if reconcileErr != nil {
		h.invalidateCoordinator(stateConfigScopes...)
		_ = h.recordAudit(request, "config.save_source", "config", "config_source_yaml", "success", map[string]any{"size_bytes": len(finalYAML)})
		writePluginSourceError(writer, reconcileErr, true)
		return
	}
	response := ManagementConfigSourcePutResponseDTO{Status: "ok"}
	auditDetail := map[string]any{"size_bytes": len(finalYAML)}
	var readbackErr error
	if savedYAML == "" {
		savedYAML, savedMeta, readbackErr = client.ConfigYAMLWithMeta(request.Context())
	}
	if readbackErr == nil && savedYAML != "" {
		newRev := configyaml.ComputeRevision(savedYAML)
		response.Revision = newRev
		response.YAML = savedYAML
		response.SizeBytes = len(savedYAML)
		auditDetail["revision"] = newRev
		writer.Header().Set("ETag", fmt.Sprintf("%q", newRev))
		h.refreshCoordinatorAfterDirectWrite(request.Context(), savedYAML, savedMeta)
	} else {
		h.invalidateCoordinator(stateConfigScopes...)
	}
	// The configuration is already stored; recordAudit logs failures, and the
	// editor still needs the saved baseline to prepare its next change.
	_ = h.recordAudit(request, "config.save_source", "config", "config_source_yaml", "success", auditDetail)
	writeJSON(writer, http.StatusOK, response)
}
