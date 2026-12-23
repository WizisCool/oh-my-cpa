package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/oh-my-cpa/oh-my-cpa/internal/capability"
	"github.com/oh-my-cpa/oh-my-cpa/internal/mcpbridge"
)

// MCP_CONSOLE_URL_HEADER carries the console address of the request being served to the tool
// handlers, which see the request's headers but not its host. serveMCP overwrites whatever the
// caller sent under this name.
const MCP_CONSOLE_URL_HEADER = "X-Omc-Console-Url"

// executorBackend is the in-process side of the MCP endpoint: the same executor calls the
// capability HTTP endpoints make, without a second HTTP hop.
type executorBackend struct{ handler *Handler }

func (backend executorBackend) Catalog(context.Context) ([]*capability.Definition, error) {
	h := backend.handler
	return h.agent.executor.Registry.List(capability.Principal{Adapter: "mcp", IsAdmin: true}), nil
}
func (backend executorBackend) Invoke(ctx context.Context, name string, arguments json.RawMessage) (capability.Result, error) {
	h := backend.handler
	result, err := h.agent.executor.Invoke(ctx, h.mcpPrincipal(), name, arguments, "")
	if err != nil {
		return result, errors.New(capability.ErrorCode(err))
	}
	return result, nil
}
func (backend executorBackend) Operation(ctx context.Context, id string) (capability.Operation, error) {
	h := backend.handler
	operation, err := h.agent.executor.Get(ctx, h.mcpPrincipal(), id)
	if err != nil {
		return operation, errors.New("operation_not_found")
	}
	return operation, nil
}
func (backend executorBackend) WaitOperation(ctx context.Context, id string, wait time.Duration) (capability.Operation, error) {
	h := backend.handler
	operation, err := h.agent.executor.Wait(ctx, h.mcpPrincipal(), id, wait)
	if err != nil {
		return operation, errors.New("operation_not_found")
	}
	return operation, nil
}

// consoleURL is the console address the approval link opens, base path included: the configured
// public address when there is one, since an agent often reaches OMC by an address (loopback, a
// container name) the operator's browser cannot open, and otherwise the address the caller
// reached. It is only ever returned to that same authenticated caller.
func (h *Handler) consoleURL(request *http.Request) string {
	basePath := strings.TrimRight(h.cfg.BasePath, "/")
	if public, err := url.Parse(h.cfg.PublicURL); err == nil && (public.Scheme == "https" || public.Scheme == "http") && public.Host != "" {
		return public.Scheme + "://" + public.Host + basePath
	}
	scheme := "http"
	if request.TLS != nil {
		scheme = "https"
	} else if forwarded := strings.TrimSpace(strings.Split(request.Header.Get("X-Forwarded-Proto"), ",")[0]); forwarded == "https" {
		scheme = forwarded
	}
	return scheme + "://" + request.Host + basePath
}

func requestedMCPProfile(request *http.Request) (string, error) {
	raw := strings.TrimSpace(request.URL.Query().Get("profile"))
	if raw == "" {
		raw = strings.TrimSpace(request.Header.Get("X-OMC-MCP-Profile"))
	}
	return mcpbridge.NormalizeProfile(raw)
}

func (h *Handler) mcpHandlers() (jsonHandler, streamHandler http.Handler, err error) {
	h.agent.mcpMu.Lock()
	defer h.agent.mcpMu.Unlock()
	if h.agent.mcp != nil && h.agent.mcpStream != nil {
		return h.agent.mcp, h.agent.mcpStream, nil
	}
	if h.agent.mcpServers == nil {
		h.agent.mcpServers = map[string]any{}
	}
	consoleURLFn := func(request *mcp.CallToolRequest) string {
		if request.Extra == nil {
			return ""
		}
		return request.Extra.Header.Get(MCP_CONSOLE_URL_HEADER)
	}
	for _, profile := range []string{mcpbridge.ProfileStandard, mcpbridge.ProfileCore, mcpbridge.ProfileReadOnly} {
		server, buildErr := mcpbridge.NewServer(context.Background(), executorBackend{handler: h}, mcpbridge.Options{
			Version:    h.cfg.Version,
			Profile:    profile,
			ConsoleURL: consoleURLFn,
		})
		if buildErr != nil {
			return nil, nil, buildErr
		}
		h.agent.mcpServers[profile] = server
	}
	selectServer := func(req *http.Request) *mcp.Server {
		profile, err := requestedMCPProfile(req)
		if err != nil {
			profile = mcpbridge.ProfileStandard
		}
		if srv, ok := h.agent.mcpServers[profile].(*mcp.Server); ok {
			return srv
		}
		return h.agent.mcpServers[mcpbridge.ProfileStandard].(*mcp.Server)
	}
	h.agent.mcp = mcpbridge.NewHTTPHandler(selectServer)
	h.agent.mcpStream = mcpbridge.NewStreamingHTTPHandler(selectServer)
	return h.agent.mcp, h.agent.mcpStream, nil
}

// MCPJSONRPCRequestDTO describes a JSON-RPC 2.0 request or notification sent to the Streamable HTTP MCP endpoint.
type MCPJSONRPCRequestDTO struct {
	JSONRPC string `json:"jsonrpc"`
	ID      any    `json:"id,omitempty"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

// MCPJSONRPCErrorDTO describes a JSON-RPC 2.0 error object returned by the MCP endpoint.
type MCPJSONRPCErrorDTO struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

// MCPJSONRPCResponseDTO describes a JSON-RPC 2.0 response envelope returned by POST /mcp.
type MCPJSONRPCResponseDTO struct {
	JSONRPC string              `json:"jsonrpc"`
	ID      any                 `json:"id,omitempty"`
	Result  any                 `json:"result,omitempty"`
	Error   *MCPJSONRPCErrorDTO `json:"error,omitempty"`
}

// @Summary Call Streamable HTTP MCP endpoint
// @Description Invoke Oh My CPA capabilities via JSON-RPC 2.0 over Streamable HTTP. Accepts optional ?profile=standard|core|readonly query parameter. Clients must send Content-Type: application/json (optional charset=utf-8) and Accept: application/json, text/event-stream; notifications return 202 with an empty body.
// @Tags MCP
// @Accept json
// @Produce json,text/event-stream
// @Security BearerAuth
// @Param profile query string false "Tool exposure profile (standard, core, readonly)"
// @Param body body MCPJSONRPCRequestDTO true "JSON-RPC 2.0 request or notification"
// @Success 200 {object} MCPJSONRPCResponseDTO
// @Success 202 {string} string "Accepted (JSON-RPC notification or response)"
// @Failure 400 {string} string "Missing or invalid Accept header, profile, or malformed JSON-RPC payload"
// @Failure 401 {object} ErrorResponseDTO
// @Failure 415 {string} string "Unsupported Media Type (Content-Type must be application/json)"
// @Failure 429 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /mcp [post]
func (h *Handler) serveMCPPost(writer http.ResponseWriter, request *http.Request) {
	h.serveMCP(writer, request)
}

// @Summary Open Streamable HTTP MCP event stream
// @Description Stateless Streamable HTTP MCP endpoint; SSE GET streams are disabled and authenticated requests with Accept: text/event-stream receive 405 Method Not Allowed (Allow: POST).
// @Tags MCP
// @Produce text/event-stream
// @Security BearerAuth
// @Failure 400 {string} string "Missing text/event-stream in Accept header"
// @Failure 401 {object} ErrorResponseDTO
// @Failure 405 {string} string "Method not allowed in stateless MCP mode (Allow: POST)"
// @Failure 429 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /mcp [get]
func (h *Handler) serveMCPGet(writer http.ResponseWriter, request *http.Request) {
	h.serveMCP(writer, request)
}

// @Summary Close Streamable HTTP MCP session
// @Description Terminate a Streamable HTTP MCP session when an Mcp-Session-Id header is provided (no-op 204 in stateless mode).
// @Tags MCP
// @Produce json
// @Security BearerAuth
// @Param Mcp-Session-Id header string true "MCP session identifier"
// @Success 204 {string} string "Session closed"
// @Failure 400 {string} string "Missing Mcp-Session-Id header"
// @Failure 401 {object} ErrorResponseDTO
// @Failure 429 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /mcp [delete]
func (h *Handler) serveMCPDelete(writer http.ResponseWriter, request *http.Request) {
	h.serveMCP(writer, request)
}

// MCPProfileSummaryDTO summarizes one MCP exposure profile (?profile=standard|core|readonly).
type MCPProfileSummaryDTO struct {
	Name              string `json:"name"`
	ToolCount         int    `json:"tool_count"`
	ApproxSchemaBytes int    `json:"approx_schema_bytes"`
	ReadOnly          bool   `json:"read_only"`
}

// AgentMCPOverviewDTO exposes live MCP server status, endpoint URL, profiles, pending approvals,
// and recent external MCP activity for the Agent console's MCP Connect drawer.
type AgentMCPOverviewDTO struct {
	HTTPEndpoint        string                 `json:"http_endpoint"`
	BaseURL             string                 `json:"base_url"`
	AuthScheme          string                 `json:"auth_scheme"`
	Profiles            []MCPProfileSummaryDTO `json:"profiles"`
	ResourceCount       int                    `json:"resource_count"`
	ResourceTemplates   int                    `json:"resource_templates"`
	PromptCount         int                    `json:"prompt_count"`
	PendingApprovals    int                    `json:"pending_approvals"`
	LastMCPActivityAtMS *int64                 `json:"last_mcp_activity_at_ms,omitempty"`
	LastMCPAction       string                 `json:"last_mcp_action,omitempty"`
	IsDemoMode          bool                   `json:"is_demo_mode"`
}

// @Summary Get MCP server status and connection overview
// @Description Return the Streamable HTTP endpoint, available tool profiles, resource/prompt counts, pending MCP approval count, and latest MCP audit activity for the console's Connect drawer.
// @Tags Agent
// @Produce json
// @Security CookieAuth
// @Success 200 {object} AgentMCPOverviewDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/agent/mcp [get]
func (h *Handler) agentMCPOverview(writer http.ResponseWriter, request *http.Request) {
	if !h.readyAgent(writer) {
		return
	}
	baseURL := h.consoleURL(request)
	defs := h.agent.executor.Registry.List(capability.Principal{Adapter: "mcp", IsAdmin: true})
	profileSpecs := []struct {
		name     string
		readOnly bool
	}{
		{mcpbridge.ProfileStandard, false},
		{mcpbridge.ProfileCore, false},
		{mcpbridge.ProfileReadOnly, true},
	}
	profiles := make([]MCPProfileSummaryDTO, 0, len(profileSpecs))
	for _, spec := range profileSpecs {
		count, approx := 0, 0
		for _, def := range defs {
			if !mcpbridge.ProfileAllows(spec.name, def) {
				continue
			}
			rawIn, _ := json.Marshal(def.InputSchema)
			rawOut, _ := json.Marshal(def.MCPResultSchema())
			count++
			approx += len(def.Name) + len(def.Description) + len(rawIn) + len(rawOut) + 96
		}
		if !spec.readOnly {
			count++ // omc_operation_status
			approx += 420
		}
		profiles = append(profiles, MCPProfileSummaryDTO{
			Name:              spec.name,
			ToolCount:         count,
			ApproxSchemaBytes: approx,
			ReadOnly:          spec.readOnly,
		})
	}

	dto := AgentMCPOverviewDTO{
		HTTPEndpoint:      baseURL + "/api/mcp",
		BaseURL:           baseURL,
		AuthScheme:        "bearer",
		Profiles:          profiles,
		ResourceCount:     5,
		ResourceTemplates: 3,
		PromptCount:       5,
		IsDemoMode:        h.cfg.IsDemoMode,
	}
	if !h.cfg.IsDemoMode && h.agent.executor != nil {
		dto.PendingApprovals = len(h.agent.executor.PendingOperationIDs(request.Context(), "mcp", 50))
	}
	if h.repo != nil {
		if action, occurredAtMS, found, err := h.repo.LatestAuditEventBySource(request.Context(), "mcp"); err == nil && found {
			at := occurredAtMS
			dto.LastMCPActivityAtMS = &at
			dto.LastMCPAction = action
		}
	}
	writeJSON(writer, http.StatusOK, dto)
}

func normalizeMCPContentType(request *http.Request) {
	ct := strings.TrimSpace(request.Header.Get("Content-Type"))
	if ct == "" || ct == "application/json" {
		return
	}
	mediaType, params, err := mime.ParseMediaType(ct)
	if err != nil || mediaType != "application/json" {
		return
	}
	if charset, ok := params["charset"]; ok && !strings.EqualFold(strings.TrimSpace(charset), "utf-8") && !strings.EqualFold(strings.TrimSpace(charset), "utf8") {
		return
	}
	request.Header.Set("Content-Type", "application/json")
}

type compositeReadCloser struct {
	io.Reader
	io.Closer
}

func requestHasProgressToken(request *http.Request) bool {
	if request.Method != http.MethodPost || request.Body == nil {
		return false
	}
	origBody := request.Body
	const maxPeek = 1 << 20
	body, err := io.ReadAll(io.LimitReader(origBody, maxPeek+1))
	if err != nil {
		request.Body = compositeReadCloser{Reader: bytes.NewReader(body), Closer: origBody}
		return false
	}
	if len(body) > maxPeek {
		// Reconstruct uncut stream while preserving original Body.Close().
		request.Body = compositeReadCloser{Reader: io.MultiReader(bytes.NewReader(body), origBody), Closer: origBody}
		return false
	}
	request.Body = compositeReadCloser{Reader: bytes.NewReader(body), Closer: origBody}
	if !bytes.Contains(body, []byte("progressToken")) {
		return false
	}
	var envelope struct {
		Params struct {
			Meta struct {
				ProgressToken any `json:"progressToken"`
			} `json:"_meta"`
		} `json:"params"`
	}
	return json.Unmarshal(body, &envelope) == nil && envelope.Params.Meta.ProgressToken != nil
}

// serveMCP is the capability registry as a Streamable HTTP MCP endpoint.
//
// It accepts the management key as a bearer token and nothing else: a session cookie is not
// an MCP credential, so a page open in the operator's browser cannot drive the endpoint.
func (h *Handler) serveMCP(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	if request.Header.Get("Authorization") == "" {
		writer.Header().Set("WWW-Authenticate", `Bearer realm="oh-my-cpa"`)
		writePlaygroundError(writer, 401, "authentication_required")
		return
	}
	if !h.authenticateBearer(writer, request) {
		return
	}
	if _, err := requestedMCPProfile(request); err != nil {
		writePlaygroundError(writer, 400, "invalid_parameters")
		return
	}
	jsonHandler, streamHandler, err := h.mcpHandlers()
	if err != nil {
		writePlaygroundError(writer, 503, "capability_unavailable")
		return
	}
	normalizeMCPContentType(request)
	request.Header.Set(MCP_CONSOLE_URL_HEADER, h.consoleURL(request))
	if request.Body != nil {
		request.Body = http.MaxBytesReader(writer, request.Body, 4<<20)
	}
	// omc_operation_status long-polls up to MAX_STATUS_WAIT_SECONDS (30s), which can exceed
	// http.Server.WriteTimeout (30s) unless the connection write deadline is extended.
	if rc := http.NewResponseController(writer); rc != nil {
		_ = rc.SetWriteDeadline(time.Now().Add(time.Duration(mcpbridge.MAX_STATUS_WAIT_SECONDS)*time.Second + 30*time.Second))
	}
	if requestHasProgressToken(request) {
		streamHandler.ServeHTTP(writer, request)
		return
	}
	jsonHandler.ServeHTTP(writer, request)
}
