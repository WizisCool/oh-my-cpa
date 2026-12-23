package api

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/configyaml"
	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/outbound"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
	"github.com/oh-my-cpa/oh-my-cpa/internal/statecoord"
)

type outboundProxyDTO struct {
	Mode           string `json:"mode"`
	Address        string `json:"address"`
	HasCredentials bool   `json:"has_credentials"`
	NoProxy        string `json:"no_proxy"`
	Revision       int64  `json:"revision"`
	CPARevision    string `json:"cpa_revision"`
	CPAInSync      bool   `json:"cpa_in_sync"`
}

func projectOutboundProxy(settings repository.OutboundProxySettings, revision int64, cpaRevision string, cpaInSync bool) outboundProxyDTO {
	result := outboundProxyDTO{Mode: settings.Mode, NoProxy: settings.NoProxy, Revision: revision, CPARevision: cpaRevision, CPAInSync: cpaInSync}
	if parsed, err := url.Parse(settings.URL); err == nil && parsed.Host != "" {
		result.HasCredentials = parsed.User != nil
		parsed.User = nil
		result.Address = parsed.String()
	}
	return result
}

func cpaProxyMatches(settings repository.OutboundProxySettings, view map[string]any) bool {
	// The deployment default leaves CPA's own configuration alone, so OMC has no
	// value of its own to compare and none of CPA's to dispute.
	if settings.Mode == outbound.ModeEnvironment {
		return true
	}
	actual, found := management.ValueAt(view, []string{"requests", "proxy-url"})
	actualProxy, isString := actual.(string)
	if found && actual != nil && !isString {
		return false
	}
	expectedProxy := ""
	switch settings.Mode {
	case outbound.ModeDirect:
		expectedProxy = "direct"
	case outbound.ModeProxy:
		expectedProxy = settings.URL
	}
	return strings.TrimSpace(actualProxy) == expectedProxy
}

// cpaProxyRemoved reports whether CPA no longer carries requests.proxy-url.
func cpaProxyRemoved(view map[string]any) bool {
	actual, found := management.ValueAt(view, []string{"requests", "proxy-url"})
	if !found || actual == nil {
		return true
	}
	value, isString := actual.(string)
	return isString && strings.TrimSpace(value) == ""
}

// @Summary Get outbound proxy settings
// @Description Return OMC's outbound proxy mode, redacted address, and CPA synchronization state.
// @Tags Config
// @Produce json
// @Security CookieAuth
// @Success 200 {object} outboundProxyDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/management/outbound-proxy [get]
func cpaProxyMatchesString(settings repository.OutboundProxySettings, actualProxy string) bool {
	if settings.Mode == outbound.ModeEnvironment {
		return true
	}
	expectedProxy := ""
	switch settings.Mode {
	case outbound.ModeDirect:
		expectedProxy = "direct"
	case outbound.ModeProxy:
		expectedProxy = settings.URL
	}
	return strings.TrimSpace(actualProxy) == expectedProxy
}

func (h *Handler) getOutboundProxy(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	store := repository.OutboundProxyStore{Repo: h.repo, Cipher: h.cipher}
	settings, revision, err := store.Load(request.Context())
	if err != nil {
		writeError(writer, http.StatusServiceUnavailable, "outbound proxy settings are unavailable")
		return
	}
	client, ok := h.managementClientOrError(writer, request)
	if !ok {
		return
	}
	if h.stateCoord != nil {
		if env, coordErr := statecoord.ProjectTyped(request.Context(), h.stateCoord, func(state projectedConfigState, _ uint64) (outboundProxyDTO, error) {
			if state.IsBaselineUnknown || state.Revision == "" {
				return outboundProxyDTO{}, errStateSliceUnavailable
			}
			inSync := true
			if revision > 0 {
				inSync = cpaProxyMatchesString(settings, state.RawProxyURL)
			}
			return projectOutboundProxy(settings, revision, state.Revision, inSync), nil
		}); coordErr == nil {
			setStateVersionHeader(writer, env.Version)
			writeJSON(writer, http.StatusOK, env.Data)
			return
		}
	}
	var (
		yamlDoc string
		yamlErr error
		view    map[string]any
		viewErr error
	)
	if revision > 0 {
		var wg sync.WaitGroup
		wg.Go(func() {
			yamlDoc, yamlErr = client.ConfigYAML(request.Context())
		})
		wg.Go(func() {
			view, _, viewErr = client.ConfigView(request.Context())
		})
		wg.Wait()
		if yamlErr != nil {
			writeCPAFacadeError(writer, yamlErr)
			return
		}
		if viewErr != nil {
			writeCPAFacadeError(writer, viewErr)
			return
		}
	} else {
		yamlDoc, yamlErr = client.ConfigYAML(request.Context())
		if yamlErr != nil {
			writeCPAFacadeError(writer, yamlErr)
			return
		}
	}
	inSync := true
	if revision > 0 {
		inSync = cpaProxyMatches(settings, view)
	}
	writeJSON(writer, http.StatusOK, projectOutboundProxy(settings, revision, configyaml.ComputeRevision(yamlDoc), inSync))
}

type outboundProxyInput struct {
	Mode        string  `json:"mode"`
	URL         *string `json:"url"`
	NoProxy     string  `json:"no_proxy"`
	Revision    int64   `json:"revision"`
	CPARevision string  `json:"cpa_revision"`
}

// managementOutboundProxyBodyLimit covers outbound.Validate's 2048-byte URL and
// 4096-byte no_proxy ceilings plus JSON escaping and framing.
const managementOutboundProxyBodyLimit = 16 * 1024

// @Summary Update outbound proxy settings
// @Description Update OMC outbound proxy mode/URL and apply matching requests.proxy-url changes to CPA under revision check.
// @Tags Config
// @Accept json
// @Produce json
// @Security CookieAuth
// @Param body body outboundProxyInput true "Outbound proxy settings"
// @Success 200 {object} outboundProxyDTO
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 409 {object} ErrorResponseDTO
// @Failure 413 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/management/outbound-proxy [put]
func (h *Handler) putOutboundProxy(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	var input outboundProxyInput
	if err := decodeManagementJSON(writer, request, managementOutboundProxyBodyLimit, &input); err != nil {
		return
	}
	store := repository.OutboundProxyStore{Repo: h.repo, Cipher: h.cipher}
	// Everything that decides the CPA write is read under the same gate that orders
	// it, so a concurrent save cannot strand OMC's settings behind a CPA change.
	if err := h.providerWrites.acquire(request.Context()); err != nil {
		writeProviderWriteError(writer, err)
		return
	}
	defer h.providerWrites.release()
	h.configMu.Lock()
	defer h.configMu.Unlock()
	current, revision, err := store.Load(request.Context())
	if err != nil {
		writeError(writer, http.StatusServiceUnavailable, "outbound proxy settings are unavailable")
		return
	}
	if input.Revision != revision {
		writeError(writer, http.StatusConflict, "outbound proxy settings changed; reload and retry")
		return
	}
	settings := repository.OutboundProxySettings{Mode: input.Mode, NoProxy: strings.TrimSpace(input.NoProxy)}
	if input.URL != nil {
		settings.URL = strings.TrimSpace(*input.URL)
	} else if input.Mode == outbound.ModeProxy {
		settings.URL = current.URL
	}
	if err := outbound.Validate(settings); err != nil {
		writeError(writer, http.StatusBadRequest, "invalid outbound proxy settings")
		return
	}
	if input.CPARevision == "" {
		writeMissingRevision(writer)
		return
	}
	client, ok := h.managementClientOrError(writer, request)
	if !ok {
		return
	}
	currentYAML, ok := h.currentConfigAtRevision(writer, request, client, input.CPARevision)
	if !ok {
		return
	}
	cpaRevision := configyaml.ComputeRevision(currentYAML)
	if err := h.recordAudit(request, "outbound_proxy.save", "config", "outbound_proxy", "attempt", map[string]any{"mode": settings.Mode}); err != nil {
		writeError(writer, http.StatusInternalServerError, "audit log failure; proxy save aborted")
		return
	}
	// Selecting the deployment default withdraws only a value OMC wrote earlier. A
	// proxy the operator configured in CPA belongs to CPA and stays untouched.
	ownsCPAProxy := revision > 0 && current.Mode != outbound.ModeEnvironment
	shouldWriteCPA := settings.Mode != outbound.ModeEnvironment || ownsCPAProxy
	if shouldWriteCPA {
		change := management.ConfigChange{Path: []string{"requests", "proxy-url"}}
		switch settings.Mode {
		case outbound.ModeEnvironment:
			change.Remove = true
		case outbound.ModeDirect:
			change.Value = "direct"
		case outbound.ModeProxy:
			change.Value = settings.URL
		}
		if err := client.ApplyConfigChanges(request.Context(), []management.ConfigChange{change}); err != nil {
			_ = h.recordAudit(request, "outbound_proxy.save", "config", "outbound_proxy", "failure", map[string]any{"mode": settings.Mode})
			writeJSON(writer, http.StatusBadGateway, map[string]string{"error": "CPA proxy update could not be confirmed; reload settings", "code": "outbound_proxy_cpa_failed"})
			return
		}
		h.afterConfigWrite()
		view, _, err := client.ConfigView(request.Context())
		if err != nil {
			_ = h.recordAudit(request, "outbound_proxy.save", "config", "outbound_proxy", "failure", map[string]any{"mode": settings.Mode, "cpa_applied": true})
			writeJSON(writer, http.StatusBadGateway, map[string]string{"error": "CPA proxy readback failed; reload settings", "code": "outbound_proxy_cpa_unconfirmed"})
			return
		}
		if settings.Mode == outbound.ModeEnvironment {
			// The default route has no value of OMC's to compare, so the readback
			// only proves the withdrawal OMC asked for took effect.
			if !cpaProxyRemoved(view) {
				_ = h.recordAudit(request, "outbound_proxy.save", "config", "outbound_proxy", "failure", map[string]any{"mode": settings.Mode, "cpa_applied": true})
				writeJSON(writer, http.StatusConflict, map[string]string{"error": "CPA kept the previous proxy; reload settings", "code": "outbound_proxy_cpa_mismatch"})
				return
			}
		} else if !cpaProxyMatches(settings, view) {
			_ = h.recordAudit(request, "outbound_proxy.save", "config", "outbound_proxy", "failure", map[string]any{"mode": settings.Mode, "cpa_applied": true})
			writeJSON(writer, http.StatusConflict, map[string]string{"error": "CPA did not retain the selected route; reload settings", "code": "outbound_proxy_cpa_mismatch"})
			return
		}
	}
	newRevision, err := store.Save(request.Context(), revision, settings)
	if err != nil {
		_ = h.recordAudit(request, "outbound_proxy.save", "config", "outbound_proxy", "failure", map[string]any{"mode": settings.Mode, "cpa_applied": shouldWriteCPA})
		code := "outbound_proxy_partial"
		if errors.Is(err, repository.ErrOutboundProxyConflict) {
			code = "outbound_proxy_partial_conflict"
		}
		message := "OMC settings were not saved; reload and retry"
		if shouldWriteCPA {
			message = "CPA was updated but OMC settings were not saved; reload and retry"
		}
		writeJSON(writer, http.StatusConflict, map[string]string{"error": message, "code": code})
		return
	}
	h.resetReleaseCheckFloor()
	_ = h.recordAudit(request, "outbound_proxy.save", "config", "outbound_proxy", "success", map[string]any{"mode": settings.Mode})
	if shouldWriteCPA {
		if yaml, err := client.ConfigYAML(request.Context()); err == nil {
			cpaRevision = configyaml.ComputeRevision(yaml)
		} else {
			cpaRevision = ""
		}
	}
	writeJSON(writer, http.StatusOK, projectOutboundProxy(settings, newRevision, cpaRevision, true))
}
