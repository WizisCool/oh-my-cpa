package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
)

const SIWC_BINDING_LIMIT = 128
const SIWC_BINDING_TTL = 5 * time.Minute
const SIWC_CALLBACK_INCOMPLETE_CODE = "siwc_callback_incomplete"
const SIWC_DYNAMIC_CLIENT_ID = "dynamic_agent_client"

var SIWC_STATE_PATTERN = regexp.MustCompile(`^[A-Za-z0-9_-]{1,512}$`)

// Sessions retain identity, not credential snapshots or callback values. They
// are intentionally process-local, like CPA's binding sessions.
type siwcBinding struct {
	mu               sync.Mutex
	gateway          string
	name             string
	authIndex        string
	targetID         string
	requiresClientID bool
	expiresAt        time.Time
	retainUntil      time.Time
	isCompleted      bool
	isCancelled      bool
}
type siwcBindingStore struct {
	mu       sync.Mutex
	startMu  sync.Mutex
	sessions map[string]*siwcBinding
}

// SIWCBindRequestDTO identifies a Codex auth file to bind via Sign in with ChatGPT.
type SIWCBindRequestDTO struct {
	Name      string `json:"name"`
	AuthIndex string `json:"auth_index"`
	Rebind    bool   `json:"rebind,omitempty"`
}

// SIWCBindResponseDTO returns the ChatGPT authorization URL and state token.
type SIWCBindResponseDTO struct {
	URL       string `json:"url"`
	State     string `json:"state"`
	Flow      string `json:"flow"`
	ExpiresIn int    `json:"expires_in"`
}

// SIWCStatusResponseDTO reports credential-scoped SIWC binding completion and updated auth file projection.
type SIWCStatusResponseDTO struct {
	Status    string                      `json:"status"`
	Completed bool                        `json:"completed,omitempty"`
	File      *managementAuthFileResponse `json:"file,omitempty"`
}

// SIWCCallbackRequestDTO carries the local redirect URL captured during SIWC binding.
type SIWCCallbackRequestDTO struct {
	RedirectURL string `json:"redirect_url"`
}

// @Summary Start Codex SIWC binding
// @Description Initiate a credential-scoped Sign-in-with-ChatGPT binding flow for a Codex auth file.
// @Tags OAuth
// @Accept json
// @Produce json
// @Security CookieAuth
// @Param body body SIWCBindRequestDTO true "Target Codex credential selector"
// @Success 200 {object} SIWCBindResponseDTO
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 409 {object} ErrorResponseDTO
// @Failure 413 {object} ErrorResponseDTO
// @Failure 429 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Router /v1/management/oauth/siwc/bind [post]
func (h *Handler) startSIWCBinding(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	var payload SIWCBindRequestDTO
	if err := decodeManagementJSON(writer, request, 8*1024, &payload); err != nil {
		return
	}
	name, err := validateAuthSelector(payload.Name)
	if err != nil || len(payload.AuthIndex) > managementAuthFileNameLimit {
		writeError(writer, http.StatusBadRequest, "invalid credential selector")
		return
	}
	client, ok := h.managementClientOrError(writer, request)
	if !ok {
		return
	}
	files, err := client.AuthFiles(management.WithFreshAuthFiles(request.Context()))
	if err != nil {
		writeSIWCError(writer, err)
		return
	}
	file, ok := resolveSIWCBindingTarget(files.Files, name, strings.TrimSpace(payload.AuthIndex))
	if !ok {
		writeError(writer, http.StatusConflict, "credential identity changed or is ambiguous")
		return
	}
	if !file.SIWCBindSupported || file.RuntimeOnly || !strings.EqualFold(file.Provider, "codex") {
		writeError(writer, http.StatusBadRequest, "SIWC binding is unavailable for this credential")
		return
	}
	if file.SIWCBound && !payload.Rebind {
		writeError(writer, http.StatusConflict, "existing SIWC partition requires explicit rebinding")
		return
	}
	managedName := firstNonEmpty(file.Name, file.ID)
	// Admission is bounded before the upstream mutation, including concurrent starts.
	h.siwcBindings.startMu.Lock()
	defer h.siwcBindings.startMu.Unlock()
	h.siwcBindings.mu.Lock()
	now := h.now()
	for state, session := range h.siwcBindings.sessions {
		if !now.Before(session.retainUntil) {
			delete(h.siwcBindings.sessions, state)
		}
	}
	if len(h.siwcBindings.sessions) >= SIWC_BINDING_LIMIT {
		h.siwcBindings.mu.Unlock()
		writeError(writer, http.StatusTooManyRequests, "too many binding sessions")
		return
	}
	h.siwcBindings.mu.Unlock()
	if err := h.recordAudit(request, "oauth.siwc.bind", "auth_file", managedName, "attempt", nil); err != nil {
		writeError(writer, http.StatusInternalServerError, "audit failure; binding aborted")
		return
	}
	result, err := client.BindSIWC(request.Context(), firstNonEmpty(file.ID, file.Name))
	if err != nil {
		_ = h.recordAudit(request, "oauth.siwc.bind", "auth_file", managedName, "failure", nil)
		writeSIWCError(writer, err)
		return
	}
	if result.Flow != "siwc_bind" || !SIWC_STATE_PATTERN.MatchString(result.State) || result.ExpiresIn != 300 || !isSIWCAuthorizationURL(result.URL) {
		h.discardSIWCBindingStart(request, client, managedName, result.State)
		_ = h.recordAudit(request, "oauth.siwc.bind", "auth_file", managedName, "failure", map[string]any{"reason": "invalid_start_response"})
		writeError(writer, http.StatusBadGateway, "invalid SIWC start response")
		return
	}
	h.siwcBindings.mu.Lock()
	if h.siwcBindings.sessions == nil {
		h.siwcBindings.sessions = make(map[string]*siwcBinding)
	}
	h.siwcBindings.sessions[result.State] = &siwcBinding{
		gateway:          client.BaseURL(),
		name:             managedName,
		authIndex:        file.AuthIndex,
		targetID:         firstNonEmpty(file.ID, file.Name),
		requiresClientID: siwcCallbackRequiresClientID(result.URL, payload.Rebind),
		expiresAt:        now.Add(SIWC_BINDING_TTL),
		retainUntil:      now.Add(2 * SIWC_BINDING_TTL),
	}
	h.siwcBindings.mu.Unlock()
	_ = h.recordAudit(request, "oauth.siwc.bind", "auth_file", managedName, "success", nil)
	writeJSON(writer, http.StatusOK, SIWCBindResponseDTO{URL: result.URL, State: result.State, Flow: "siwc_bind", ExpiresIn: 300})
}

// Match the browser's exact identity, then ensure CPA's ID-first resolver cannot
// select a different entry with the same name. No caller-supplied path is forwarded.
func resolveSIWCBindingTarget(files []management.AuthFile, name, authIndex string) (management.AuthFile, bool) {
	var found management.AuthFile
	matches := 0
	for _, file := range files {
		if firstNonEmpty(file.Name, file.ID) == name && file.AuthIndex == authIndex {
			found = file
			matches++
		}
	}
	if matches != 1 {
		return management.AuthFile{}, false
	}
	selector := firstNonEmpty(found.ID, found.Name)
	matches = 0
	for _, file := range files {
		if file.ID == selector || file.Name == selector {
			matches++
		}
	}
	return found, matches == 1
}

func isSIWCAuthorizationURL(raw string) bool {
	parsed, err := url.Parse(raw)
	return err == nil && parsed.Scheme == "https" && parsed.Host == "auth.openai.com" && parsed.User == nil && parsed.Path == "/api/accounts/authorize"
}

// siwcCallbackRequiresClientID decides whether OMC should require client_id in the callback
// before forwarding to CPA. CPA v8.1.32+ sets an issued client_id (not dynamic_agent_client)
// on the authorization URL when reusing a saved registration and accepts callbacks omitting
// client_id; dynamic_agent_client means initial registration and still requires an issued
// client_id. When the authorization URL omits client_id (minimal fixtures or older shapes),
// fall back to requiring client_id only for non-rebind sessions.
func siwcCallbackRequiresClientID(authURL string, isRebind bool) bool {
	parsed, err := url.Parse(authURL)
	if err == nil {
		if authClientID := strings.TrimSpace(parsed.Query().Get("client_id")); authClientID != "" {
			return authClientID == SIWC_DYNAMIC_CLIENT_ID
		}
	}
	return !isRebind
}

// Serialize callback, cancellation and readback for one attempt, without
// blocking other credentials behind that attempt's network requests.
func (h *Handler) withSIWCBinding(writer http.ResponseWriter, request *http.Request, action func(*siwcBinding, *management.Client)) {
	writer.Header().Set("Cache-Control", "no-store")
	state := request.URL.Query().Get("state")
	if state == "" || len(state) > 512 {
		writeError(writer, http.StatusBadRequest, "state is required")
		return
	}
	client, ok := h.managementClientOrError(writer, request)
	if !ok {
		return
	}
	h.siwcBindings.mu.Lock()
	session := h.siwcBindings.sessions[state]
	h.siwcBindings.mu.Unlock()
	if session == nil || !h.now().Before(session.retainUntil) {
		writeError(writer, http.StatusNotFound, "binding session is unavailable")
		return
	}
	session.mu.Lock()
	defer session.mu.Unlock()
	if session.gateway != client.BaseURL() {
		writeError(writer, http.StatusConflict, "binding belongs to a different gateway")
		return
	}
	if session.isCancelled {
		writeError(writer, http.StatusConflict, "binding session was cancelled")
		return
	}
	if !session.isCompleted && !h.now().Before(session.expiresAt) {
		writeError(writer, http.StatusGone, "binding session expired")
		return
	}
	action(session, client)
}

// @Summary Poll Codex SIWC binding status
// @Description Check the status of a credential-scoped SIWC binding session and confirm credential update.
// @Tags OAuth
// @Produce json
// @Security CookieAuth
// @Param state query string true "SIWC binding state token"
// @Success 200 {object} SIWCStatusResponseDTO
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 404 {object} ErrorResponseDTO
// @Failure 409 {object} ErrorResponseDTO
// @Failure 410 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Router /v1/management/oauth/siwc/status [get]
func (h *Handler) getSIWCBindingStatus(writer http.ResponseWriter, request *http.Request) {
	h.withSIWCBinding(writer, request, func(session *siwcBinding, client *management.Client) {
		if !session.isCompleted {
			result, err := client.OAuthStatus(request.Context(), request.URL.Query().Get("state"))
			if err != nil {
				writeSIWCError(writer, err)
				return
			}
			switch normalizeOAuthStatus(result.Status) {
			case "error":
				writeJSON(writer, http.StatusOK, SIWCStatusResponseDTO{Status: "error"})
				return
			case "wait":
				writeJSON(writer, http.StatusOK, SIWCStatusResponseDTO{Status: "wait"})
				return
			}
			session.isCompleted = true
		}
		// A completed mutation is never retried because its subsequent read failed.
		files, err := client.AuthFiles(management.WithFreshAuthFiles(request.Context()))
		if err != nil {
			writeJSON(writer, http.StatusOK, SIWCStatusResponseDTO{Status: "wait", Completed: true})
			return
		}
		file, ok := resolveSIWCBindingTarget(files.Files, session.name, session.authIndex)
		if !ok || firstNonEmpty(file.ID, file.Name) != session.targetID || !file.UseSIWC || !file.SIWCBound {
			writeJSON(writer, http.StatusOK, SIWCStatusResponseDTO{Status: "error", Completed: true})
			return
		}
		h.invalidateCoordinator("management-auth-files", "management-quota")
		projected := projectManagementAuthFile(file)
		writeJSON(writer, http.StatusOK, SIWCStatusResponseDTO{Status: "ok", Completed: true, File: &projected})
	})
}

// @Summary Submit Codex SIWC callback URL
// @Description Forward the localhost SIWC callback URL to CPA for the active binding state.
// @Tags OAuth
// @Accept json
// @Produce json
// @Security CookieAuth
// @Param state query string true "SIWC binding state token"
// @Param body body SIWCCallbackRequestDTO true "Callback URL payload"
// @Success 200 {object} StatusOKResponseDTO
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 404 {object} ErrorResponseDTO
// @Failure 409 {object} ErrorResponseDTO
// @Failure 410 {object} ErrorResponseDTO
// @Failure 413 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Router /v1/management/oauth/siwc/callback [post]
func (h *Handler) submitSIWCBindingCallback(writer http.ResponseWriter, request *http.Request) {
	var payload SIWCCallbackRequestDTO
	if err := decodeManagementJSON(writer, request, 16*1024, &payload); err != nil {
		return
	}
	h.withSIWCBinding(writer, request, func(session *siwcBinding, client *management.Client) {
		if session.isCompleted {
			writeError(writer, http.StatusConflict, "binding already completed")
			return
		}
		parsed, err := url.Parse(payload.RedirectURL)
		if err != nil || parsed.Scheme != "http" || parsed.Host != "127.0.0.1:1455" || parsed.Path != "/auth/callback" || parsed.User != nil || parsed.Fragment != "" {
			writeError(writer, http.StatusBadRequest, "invalid SIWC callback URL")
			return
		}
		query, err := url.ParseQuery(parsed.RawQuery)
		if err != nil || len(query["state"]) != 1 || query.Get("state") != request.URL.Query().Get("state") {
			writeError(writer, http.StatusBadRequest, "callback does not match this binding")
			return
		}
		// Initial dynamic registration requires an issued client_id from the callback. When CPA
		// reuses a saved siwc.client_id during reauthorization (CPA v8.1.32+), callbacks may omit
		// client_id; require only code (or error) locally and let CPA validate any client_id.
		if strings.TrimSpace(query.Get("error")) == "" {
			hasCode := strings.TrimSpace(query.Get("code")) != ""
			hasClientID := strings.TrimSpace(query.Get("client_id")) != ""
			if !hasCode || (session.requiresClientID && !hasClientID) {
				message := "SIWC callback requires code"
				if session.requiresClientID {
					message = "SIWC callback requires code and client_id"
				}
				writeJSON(writer, http.StatusBadRequest, map[string]string{"error": message, "code": SIWC_CALLBACK_INCOMPLETE_CODE})
				return
			}
		}
		if err := h.recordAudit(request, "oauth.siwc.callback", "auth_file", session.name, "attempt", nil); err != nil {
			writeError(writer, http.StatusInternalServerError, "audit failure; callback aborted")
			return
		}
		if err := client.SubmitSIWCCallback(request.Context(), payload.RedirectURL); err != nil {
			_ = h.recordAudit(request, "oauth.siwc.callback", "auth_file", session.name, "failure", nil)
			writeSIWCError(writer, err)
			return
		}
		_ = h.recordAudit(request, "oauth.siwc.callback", "auth_file", session.name, "success", nil)
		writeJSON(writer, http.StatusOK, StatusOKResponseDTO{Status: "ok"})
	})
}

// @Summary Cancel Codex SIWC binding session
// @Description Cancel an active credential-scoped SIWC binding session by state token.
// @Tags OAuth
// @Produce json
// @Security CookieAuth
// @Param state query string true "SIWC binding state token"
// @Success 200 {object} OAuthCancelResponseDTO
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 404 {object} ErrorResponseDTO
// @Failure 409 {object} ErrorResponseDTO
// @Failure 410 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Router /v1/management/oauth/siwc/session [delete]
func (h *Handler) cancelSIWCBinding(writer http.ResponseWriter, request *http.Request) {
	h.withSIWCBinding(writer, request, func(session *siwcBinding, client *management.Client) {
		if err := h.recordAudit(request, "oauth.siwc.cancel", "auth_file", session.name, "attempt", nil); err != nil {
			writeError(writer, http.StatusInternalServerError, "audit failure; cancellation aborted")
			return
		}
		result, err := client.CancelOAuthSession(request.Context(), request.URL.Query().Get("state"))
		if err != nil {
			_ = h.recordAudit(request, "oauth.siwc.cancel", "auth_file", session.name, "failure", nil)
			writeSIWCError(writer, err)
			return
		}
		session.isCancelled = result.Cancelled
		_ = h.recordAudit(request, "oauth.siwc.cancel", "auth_file", session.name, "success", map[string]any{"cancelled": result.Cancelled})
		writeJSON(writer, http.StatusOK, OAuthCancelResponseDTO{Status: "ok", Cancelled: result.Cancelled})
	})
}

// Upstream callback errors can quote codes and token-endpoint bodies. Preserve
// useful status classes, but never their free-form text in responses or audits.
func writeSIWCError(writer http.ResponseWriter, err error) {
	status := http.StatusBadGateway
	var upstream *management.HTTPError
	if errors.As(err, &upstream) {
		switch upstream.StatusCode {
		case 400, 404, 409, 429, 503:
			status = upstream.StatusCode
		}
	}
	writeError(writer, status, "SIWC operation failed")
}

func (h *Handler) isSIWCBindingState(state string) bool {
	h.siwcBindings.mu.Lock()
	defer h.siwcBindings.mu.Unlock()
	return h.siwcBindings.sessions[state] != nil
}

// A rejected start still created a CPA session. Cleanup is a separate sensitive
// mutation with its own audit gate; a cancelled HTTP request must not strand it.
func (h *Handler) discardSIWCBindingStart(request *http.Request, client *management.Client, name, state string) {
	if !SIWC_STATE_PATTERN.MatchString(state) {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(request.Context()), 5*time.Second)
	defer cancel()
	cleanupRequest := request.Clone(ctx)
	if err := h.recordAudit(cleanupRequest, "oauth.siwc.cancel", "auth_file", name, "attempt", nil); err != nil {
		return
	}
	result, err := client.CancelOAuthSession(ctx, state)
	if err != nil {
		_ = h.recordAudit(cleanupRequest, "oauth.siwc.cancel", "auth_file", name, "failure", nil)
		return
	}
	_ = h.recordAudit(cleanupRequest, "oauth.siwc.cancel", "auth_file", name, "success", map[string]any{"cancelled": result.Cancelled})
}
