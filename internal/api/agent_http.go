package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/oh-my-cpa/oh-my-cpa/internal/agent"
	"github.com/oh-my-cpa/oh-my-cpa/internal/agui"
	"github.com/oh-my-cpa/oh-my-cpa/internal/capability"
)

// mcpPrincipal is the authority of a caller holding the management key: every capability
// declared for the mcp adapter, and never approval.
func (h *Handler) mcpPrincipal() capability.Principal {
	return capability.Principal{ID: h.auth.CapabilityIdentity(), Adapter: "mcp", Allowed: h.agent.mcpAllowed}
}
func (h *Handler) capabilityPrincipal(request *http.Request) (capability.Principal, bool) {
	if authorization := request.Header.Get("Authorization"); authorization != "" {
		if h.cfg.IsDemoMode || !strings.HasPrefix(authorization, "Bearer ") || len(authorization) > 8192 || h.auth == nil || !h.auth.KeyMatches(strings.TrimPrefix(authorization, "Bearer ")) {
			return capability.Principal{}, false
		}
		if h.ensureAgent() != nil {
			return capability.Principal{}, false
		}
		return h.mcpPrincipal(), true
	}
	return agent.PRINCIPAL, h.auth != nil && h.auth.Valid(request)
}

// authenticateBearer admits a request that presents the management key as a bearer token,
// spending the sign-in throttle on a wrong one so the key cannot be guessed faster here than
// on the login form.
func (h *Handler) authenticateBearer(writer http.ResponseWriter, request *http.Request) bool {
	ip := resolveClientIP(request, h.trustedProxies)
	if h.limiter != nil && h.limiter.isLocked(ip) {
		writePlaygroundError(writer, 429, "authentication_rate_limited")
		return false
	}
	if _, ok := h.capabilityPrincipal(request); !ok {
		if h.limiter != nil {
			h.limiter.recordFailure(ip)
		}
		writePlaygroundError(writer, 401, "authentication_required")
		return false
	}
	return true
}
func (h *Handler) requireConsoleOrCapability(next http.Handler) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		prefix := strings.TrimRight(h.cfg.BasePath, "/") + "/api/v1/capabilities"
		if request.Header.Get("Authorization") != "" && (request.URL.Path == prefix || strings.HasPrefix(request.URL.Path, prefix+"/")) {
			if h.authenticateBearer(writer, request) {
				next.ServeHTTP(writer, request)
			}
			return
		}
		h.requireAuthentication(next).ServeHTTP(writer, request)
	})
}
func readAgentInput(writer http.ResponseWriter, request *http.Request, value any) bool {
	request.Body = http.MaxBytesReader(writer, request.Body, 64<<10)
	decoder := json.NewDecoder(request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		if maxBytes, tooLarge := isRequestBodyTooLarge(err); tooLarge {
			writeRequestBodyTooLarge(writer, maxBytes)
			return false
		}
		writePlaygroundError(writer, 400, "invalid_parameters")
		return false
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		if maxBytes, tooLarge := isRequestBodyTooLarge(err); tooLarge {
			writeRequestBodyTooLarge(writer, maxBytes)
			return false
		}
		writePlaygroundError(writer, 400, "invalid_parameters")
		return false
	}
	return true
}
func (h *Handler) readyAgent(writer http.ResponseWriter) bool {
	writer.Header().Set("Cache-Control", "no-store")
	if err := h.ensureAgent(); err != nil {
		writePlaygroundError(writer, 503, "capability_unavailable")
		return false
	}
	return true
}

// CapabilityDefinitionDTO is the API-owned projection of an agent/MCP capability definition.
type CapabilityDefinitionDTO struct {
	Name         string   `json:"name"`
	Description  string   `json:"description"`
	Version      int      `json:"version"`
	Permission   string   `json:"permission"`
	Risk         string   `json:"risk"`
	Adapters     []string `json:"adapters"`
	Invalidates  []string `json:"invalidates,omitempty"`
	HumanInput   string   `json:"human_input,omitempty"`
	InputSchema  any      `json:"input_schema"`
	OutputSchema any      `json:"output_schema"`
}

func projectCapabilityDefinitions(defs []*capability.Definition) []CapabilityDefinitionDTO {
	out := make([]CapabilityDefinitionDTO, 0, len(defs))
	for _, def := range defs {
		if def == nil {
			continue
		}
		out = append(out, CapabilityDefinitionDTO{
			Name:         def.Name,
			Description:  def.Description,
			Version:      def.Version,
			Permission:   def.Permission,
			Risk:         def.Risk,
			Adapters:     def.Adapters,
			Invalidates:  def.Invalidates,
			HumanInput:   def.HumanInput,
			InputSchema:  def.InputSchema,
			OutputSchema: def.OutputSchema,
		})
	}
	return out
}

// CapabilityListResponseDTO lists the capabilities visible to the caller principal.
type CapabilityListResponseDTO struct {
	Capabilities []CapabilityDefinitionDTO `json:"capabilities"`
}

// InvokeCapabilityRequestDTO specifies a capability name and JSON argument payload.
type InvokeCapabilityRequestDTO struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

// DecideAgentOperationRequestDTO carries operator approval or denial for a pending operation.
type DecideAgentOperationRequestDTO struct {
	Approve bool            `json:"approve"`
	Secret  string          `json:"secret,omitempty"`
	Answer  json.RawMessage `json:"answer,omitempty"`
}

// ResetAgentRequestDTO carries the expected conversation revision for resetting the Agent session.
type ResetAgentRequestDTO struct {
	Revision int64 `json:"revision"`
}

// AgentDataRowsRequestDTO requests rows from a stored conversation data reference.
type AgentDataRowsRequestDTO struct {
	DataRef string `json:"data_ref"`
}

// @Summary List capabilities
// @Description Return the capability definitions authorized for the caller principal.
// @Tags Capabilities
// @Produce json
// @Security CookieAuth
// @Security BearerAuth
// @Success 200 {object} CapabilityListResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/capabilities [get]
func (h *Handler) listCapabilities(writer http.ResponseWriter, request *http.Request) {
	if !h.readyAgent(writer) {
		return
	}
	principal, ok := h.capabilityPrincipal(request)
	if !ok && !h.cfg.IsDemoMode {
		writePlaygroundError(writer, 401, "authentication_required")
		return
	}
	if h.cfg.IsDemoMode {
		principal = agent.PRINCIPAL
	}
	writeJSON(writer, 200, CapabilityListResponseDTO{Capabilities: projectCapabilityDefinitions(h.agent.executor.Registry.List(principal))})
}

// @Summary Invoke a capability
// @Description Execute an authorized capability synchronously or start an approval-gated operation.
// @Tags Capabilities
// @Accept json
// @Produce json
// @Security CookieAuth
// @Security BearerAuth
// @Param body body InvokeCapabilityRequestDTO true "Capability invocation"
// @Success 200 {object} capability.Result
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 413 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/capabilities/invoke [post]
func (h *Handler) invokeCapability(writer http.ResponseWriter, request *http.Request) {
	if !h.readyAgent(writer) {
		return
	}
	principal, ok := h.capabilityPrincipal(request)
	if !ok {
		writePlaygroundError(writer, 401, "authentication_required")
		return
	}
	var input InvokeCapabilityRequestDTO
	if !readAgentInput(writer, request, &input) {
		return
	}
	result, err := h.agent.executor.Invoke(request.Context(), principal, input.Name, input.Arguments, "")
	if err != nil {
		writePlaygroundError(writer, 400, capability.ErrorCode(err))
		return
	}
	writeJSON(writer, 200, result)
}

// @Summary Get capability operation status
// @Description Retrieve the current status of a pending or completed capability operation. Pass wait_seconds (0-30) to long-poll until a pending operation resolves.
// @Tags Capabilities
// @Produce json
// @Security CookieAuth
// @Security BearerAuth
// @Param id path string true "Operation ID"
// @Param wait_seconds query integer false "Seconds to wait for a pending operation to settle (0-30)"
// @Success 200 {object} capability.Operation
// @Failure 401 {object} ErrorResponseDTO
// @Failure 404 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/capabilities/operations/{id} [get]
// @Router /v1/agent/operations/{id} [get]
func (h *Handler) getCapabilityOperation(writer http.ResponseWriter, request *http.Request) {
	if !h.readyAgent(writer) {
		return
	}
	principal, ok := h.capabilityPrincipal(request)
	if !ok {
		writePlaygroundError(writer, 401, "authentication_required")
		return
	}
	var wait time.Duration
	if rawWait := strings.TrimSpace(request.URL.Query().Get("wait_seconds")); rawWait != "" {
		secs, err := strconv.Atoi(rawWait)
		if err != nil || secs < 0 {
			writePlaygroundError(writer, 400, "invalid_parameters")
			return
		}
		if secs > 30 {
			secs = 30
		}
		wait = time.Duration(secs) * time.Second
	}
	id := chi.URLParam(request, "id")
	var (
		operation capability.Operation
		err       error
	)
	if wait > 0 {
		// Long-poll waits up to 30s can exceed http.Server.WriteTimeout (30s) when settling near the limit.
		if rc := http.NewResponseController(writer); rc != nil {
			_ = rc.SetWriteDeadline(time.Now().Add(wait + 15*time.Second))
		}
		operation, err = h.agent.executor.Wait(request.Context(), principal, id, wait)
	} else {
		operation, err = h.agent.executor.Get(request.Context(), principal, id)
	}
	if err != nil {
		writePlaygroundError(writer, 404, "operation_not_found")
		return
	}
	writeJSON(writer, 200, operation)
}

// @Summary Decide a pending Agent operation
// @Description Approve or deny a pending human-in-the-loop capability operation from a browser origin.
// @Tags Agent
// @Accept json
// @Produce json
// @Security CookieAuth
// @Param id path string true "Operation ID"
// @Param body body DecideAgentOperationRequestDTO true "Decision payload"
// @Success 200 {object} capability.Operation
// @Failure 400 {object} ErrorResponseDTO
// @Failure 403 {object} ErrorResponseDTO
// @Failure 409 {object} ErrorResponseDTO
// @Failure 413 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/agent/operations/{id}/decision [post]
func (h *Handler) decideAgentOperation(writer http.ResponseWriter, request *http.Request) {
	// Approvals require an actual browser origin, unlike ordinary script-compatible APIs.
	if request.Header.Get("Origin") == "" || !sameOrigin(request) || request.Header.Get("Authorization") != "" {
		writePlaygroundError(writer, 403, "capability_forbidden")
		return
	}
	if !h.readyAgent(writer) {
		return
	}
	// One decision: allow or deny. A secret or an answer rides along only when the operation asks
	// for one, and never both.
	var input DecideAgentOperationRequestDTO
	if !readAgentInput(writer, request, &input) {
		return
	}
	humanInput := input.Secret
	if len(input.Answer) > 0 && string(input.Answer) != "null" {
		if humanInput != "" {
			writePlaygroundError(writer, 400, "invalid_parameters")
			return
		}
		humanInput = string(input.Answer)
	}
	operation, err := h.agent.executor.Decide(request.Context(), agent.PRINCIPAL, chi.URLParam(request, "id"), input.Approve, humanInput)
	if err != nil {
		writePlaygroundError(writer, 409, capability.ErrorCode(err))
		return
	}
	writeJSON(writer, 200, operation)
}

// @Summary Get current Agent session
// @Description Return the current Agent conversation transcript and active run identifier.
// @Tags Agent
// @Produce json
// @Security CookieAuth
// @Success 200 {object} agentConversationDTO
// @Failure 500 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/agent/session [get]
func (h *Handler) currentAgent(writer http.ResponseWriter, request *http.Request) {
	if !h.readyAgent(writer) {
		return
	}
	conversation, err := h.agent.runtime.Current(request.Context())
	if err != nil {
		writePlaygroundError(writer, 500, "session_unavailable")
		return
	}
	projected := agentConversationForConsole(&conversation)
	if run := h.browserRuns.find("agent", ""); run != nil {
		run.mu.Lock()
		if !run.isDone {
			projected.ActiveRunID = run.id
		}
		run.mu.Unlock()
	}
	writeJSON(writer, 200, projected)
}

// @Summary Reset Agent session
// @Description Start a fresh Agent conversation when the supplied revision matches the stored session.
// @Tags Agent
// @Accept json
// @Produce json
// @Security CookieAuth
// @Param body body ResetAgentRequestDTO true "Expected session revision"
// @Success 200 {object} agentConversationDTO
// @Failure 400 {object} ErrorResponseDTO
// @Failure 409 {object} ErrorResponseDTO
// @Failure 413 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/agent/session/reset [post]
func (h *Handler) resetAgent(writer http.ResponseWriter, request *http.Request) {
	if !h.readyAgent(writer) {
		return
	}
	var input ResetAgentRequestDTO
	if !readAgentInput(writer, request, &input) {
		return
	}
	if err := h.agent.runtime.Reset(request.Context(), input.Revision); err != nil {
		writePlaygroundError(writer, 409, capability.ErrorCode(err))
		return
	}
	h.currentAgent(writer, request)
}

// agentForwardedProps is the OMC part of a run request: the stored revision the client last saw,
// and the key, model and effort to run with. Decoded as strictly as the envelope around it.
type agentForwardedProps struct {
	Revision        int64  `json:"revision"`
	Model           string `json:"model"`
	Fingerprint     string `json:"client_key_fingerprint"`
	ReasoningEffort string `json:"reasoning_effort,omitempty"`
	// Endpoint names the inference endpoint a new message is sent to; absent is Chat Completions.
	Endpoint string `json:"endpoint,omitempty"`
	// ReplaceTurn is the newest turn a retried or edited message takes the place of.
	ReplaceTurn string `json:"replace_turn,omitempty"`
	// Present is the presentation a composer command asked this message's answer to take.
	Present string `json:"present,omitempty"`
}

// The context entries a run may carry: the console's reading language, which the prompt
// uses as the reply language's default, and how the console writes token counts, so an answer
// writes them the way the pages beside it do. Anything else is refused.
const (
	AGENT_CONTEXT_LANGUAGE    = "console_language"
	AGENT_CONTEXT_TOKEN_STYLE = "console_token_style"
)

// MAX_AGENT_RUN_BYTES bounds a run request: the message's text and its images.
const MAX_AGENT_RUN_BYTES = 128<<10 + agui.MAX_MESSAGE_IMAGES*(agui.MAX_IMAGE_BYTES/3*4+1024)

// agentImage serves one image of the current conversation to the page that shows it. The bytes
// are the operator's own upload, already validated as an image of the declared type; they are
// served as that type only, never sniffed, and sandboxed so opening one directly runs nothing.
// @Summary Serve Agent uploaded image
// @Description Fetch a sandboxed image attachment belonging to the current Agent conversation.
// @Tags Agent
// @Produce octet-stream
// @Security CookieAuth
// @Param id path string true "Image identifier"
// @Success 200 {file} binary
// @Failure 404 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/agent/images/{id} [get]
func (h *Handler) agentImage(writer http.ResponseWriter, request *http.Request) {
	if !h.readyAgent(writer) {
		return
	}
	url, err := h.agent.runtime.Image(request.Context(), chi.URLParam(request, "id"))
	header, encoded, _ := strings.Cut(url, ",")
	content, decodeErr := base64.StdEncoding.DecodeString(encoded)
	if err != nil || decodeErr != nil || len(content) == 0 {
		writePlaygroundError(writer, 404, "resource_not_found")
		return
	}
	writer.Header().Set("Content-Type", strings.TrimSuffix(strings.TrimPrefix(header, "data:"), ";base64"))
	writer.Header().Set("X-Content-Type-Options", "nosniff")
	// An image never changes under its identifier, and the identifier dies with its turn.
	writer.Header().Set("Cache-Control", "private, max-age=86400, immutable")
	writer.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'none'; sandbox")
	writer.Header().Set("Content-Length", strconv.Itoa(len(content)))
	writer.WriteHeader(200)
	_, _ = writer.Write(content)
}

// agentDataRows serves OpenUI's data_rows Query tool: the rows a data reference of the current
// conversation names, projected to the scalar fields its data_sources entry listed. It is a read of
// a result the console already received, so it needs nothing beyond the console session; a
// reference the conversation does not hold is refused with a detail the interface shows.
// @Summary Read OpenUI data rows
// @Description Resolve tabular data rows referenced by a data_ref in the current Agent conversation.
// @Tags Agent
// @Accept json
// @Produce json
// @Security CookieAuth
// @Param body body AgentDataRowsRequestDTO true "Data reference"
// @Success 200 {object} capability.Result
// @Failure 400 {object} ErrorResponseDTO
// @Failure 413 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/agent/data-rows [post]
func (h *Handler) agentDataRows(writer http.ResponseWriter, request *http.Request) {
	if !h.readyAgent(writer) {
		return
	}
	var input AgentDataRowsRequestDTO
	if !readAgentInput(writer, request, &input) {
		return
	}
	rows, err := h.agent.runtime.ReadDataRows(request.Context(), input.DataRef)
	if err != nil {
		writeJSON(writer, 200, capability.Result{Status: "error", Code: capability.ErrorCode(err), Detail: capability.ErrorDetail(err)})
		return
	}
	data, err := json.Marshal(rows)
	if err != nil {
		writePlaygroundError(writer, 500, "tool_result_too_large")
		return
	}
	writeJSON(writer, 200, capability.Result{Status: "success", Data: data})
}

// runAgent serves one Agent run as an AG-UI event stream.
//
// A request the runtime refuses before it persisted the turn still gets a stream, but one without
// RUN_STARTED: the browser reads that as "not accepted" and hands the message back to the
// composer, instead of losing it behind an HTTP 200 that looked like acceptance.
func (h *Handler) runAgent(writer http.ResponseWriter, request *http.Request) {
	if !h.readyAgent(writer) {
		return
	}
	// A message may be 48 KiB of text whose line breaks and quotes double in JSON, beside four
	// images of five megabytes each in base64.
	request.Body = http.MaxBytesReader(writer, request.Body, MAX_AGENT_RUN_BYTES)
	wire, err := agui.DecodeRunInput(request.Body, agui.Limits{Tools: agent.DisplayToolNames(), Context: map[string]bool{AGENT_CONTEXT_LANGUAGE: true, AGENT_CONTEXT_TOKEN_STYLE: true}})
	var props agentForwardedProps
	if err == nil {
		decoder := json.NewDecoder(bytes.NewReader(wire.ForwardedProps))
		decoder.DisallowUnknownFields()
		if len(wire.ForwardedProps) == 0 || decoder.Decode(&props) != nil || decoder.Decode(new(any)) != io.EOF {
			err = agui.ErrInvalidInput
		}
	}
	if err != nil {
		if errors.Is(err, agui.ErrRequestTooLarge) {
			writePlaygroundError(writer, http.StatusRequestEntityTooLarge, "request_too_large")
		} else {
			writePlaygroundError(writer, http.StatusBadRequest, "invalid_parameters")
		}
		return
	}
	input := agent.Input{
		ConversationID:  wire.ThreadID,
		Revision:        props.Revision,
		Message:         wire.Message,
		Fingerprint:     props.Fingerprint,
		Model:           props.Model,
		ReasoningEffort: props.ReasoningEffort,
		Endpoint:        props.Endpoint,
		Language:        wire.Context[AGENT_CONTEXT_LANGUAGE],
		ReplaceTurn:     props.ReplaceTurn,
		Present:         props.Present,
		TokenStyle:      wire.Context[AGENT_CONTEXT_TOKEN_STYLE],
		DisplayTools:    wire.Tools,
	}
	for _, image := range wire.Images {
		input.Images = append(input.Images, "data:"+image.MediaType+";base64,"+image.Data)
	}
	for _, entry := range wire.Resume {
		input.Resume = append(input.Resume, entry.InterruptID)
	}
	writer.Header().Set("Content-Type", "text/event-stream")
	writer.Header().Set("X-Accel-Buffering", "no")
	controller := http.NewResponseController(writer)
	streamCtx, cancel := context.WithCancel(request.Context())
	defer cancel()
	var streamMu sync.Mutex
	stop := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-request.Context().Done():
				return
			case <-ticker.C:
				streamMu.Lock()
				_ = controller.SetWriteDeadline(time.Now().Add(30 * time.Second))
				_, err := io.WriteString(writer, agui.KEEPALIVE)
				if err == nil {
					err = controller.Flush()
				}
				streamMu.Unlock()
				if err != nil {
					cancel()
					return
				}
			}
		}
	}()
	defer func() { close(stop); <-stopped }()
	translator := agui.NewTranslator(wire.RunID, func(event agui.Event) error {
		streamMu.Lock()
		defer streamMu.Unlock()
		_ = controller.SetWriteDeadline(time.Now().Add(30 * time.Second))
		if err := agui.WriteEvent(writer, event); err != nil {
			return err
		}
		return controller.Flush()
	})
	if err := h.agent.runtime.Run(streamCtx, input, func(event agent.Event) error {
		return translateAgentEvent(translator, input.Model, event)
	}); err != nil {
		_ = translator.Error(capability.ErrorCode(err), nil)
	}
}

// translateAgentEvent maps one runtime event onto the wire. It is the only code that knows both
// vocabularies, so the runtime stays free of any protocol and the protocol package free of OMC.
func translateAgentEvent(translator *agui.Translator, model string, event agent.Event) error {
	switch event.Type {
	case "started":
		return translator.Started(event.ConversationID, map[string]any{"turn_id": event.TurnID})
	case "retry":
		translator.ResetStreamedToolCalls()
		turn := event.Conversation.Turns[len(event.Conversation.Turns)-1]
		return translator.Custom("omc.upstream_retry", map[string]any{"retry": event.Attempt, "failure": event.Failure, "parts": turn.Parts})
	case "round":
		return translator.Step(event.Round)
	case "thought":
		return translator.Reasoning(event.Round, event.Content)
	case "text":
		return translator.Text(event.Round, event.Content)
	case "tool_call_start":
		return translator.ToolCallStart(event.ToolCallID, event.ToolCallName, map[string]any{"round": event.Round})
	case "tool_call_delta":
		return translator.ToolCallArgs(event.ToolCallID, event.Content)
	case "tool_call":
		meta := map[string]any{"started_at_ms": event.Trace.StartedMS}
		if event.Trace.Round > 0 {
			meta["round"] = event.Trace.Round
		}
		return translator.ToolCall(event.Trace.ID, event.Trace.Name, event.Trace.Arguments, meta)
	case "tool_result":
		metadata := map[string]any{}
		if event.Trace.Round > 0 {
			metadata["round"] = event.Trace.Round
		}
		if event.Trace.StartedMS > 0 {
			metadata["started_at_ms"] = event.Trace.StartedMS
		}
		if event.Trace.EndedMS > 0 {
			metadata["ended_at_ms"] = event.Trace.EndedMS
		}
		content := event.Content
		if event.Trace.Name == "database_query" {
			trace := agentTraceForConsole(*event.Trace)
			receipt, err := json.Marshal(trace.Result)
			if err != nil {
				return err
			}
			content = string(receipt)
		}
		return translator.ToolResult(event.Trace.ID, content, metadata)
	case "finished":
		conversation := event.Conversation
		if err := translator.Snapshot(agentConversationForConsole(conversation)); err != nil {
			return err
		}
		turn := conversation.Turns[len(conversation.Turns)-1]
		var usage []agui.TokenUsage
		if turn.Usage != nil {
			usage = []agui.TokenUsage{{Model: model, InputTokens: turn.Usage.InputTokens, OutputTokens: turn.Usage.OutputTokens, TotalTokens: turn.Usage.TotalTokens}}
		}
		if turn.Status == "error" {
			return translator.Error(turn.Code, usage)
		}
		interrupts := make([]agui.Interrupt, 0, len(event.Interrupts))
		for _, pending := range event.Interrupts {
			interrupt := agui.Interrupt{ID: pending.OperationID, Reason: pending.Reason, ToolCallID: pending.TraceID, Metadata: map[string]any{"capability": pending.Capability}}
			if pending.Permission != "" {
				interrupt.Metadata["permission"] = pending.Permission
			}
			if pending.ExpiresAtMS > 0 {
				interrupt.ExpiresAt = time.UnixMilli(pending.ExpiresAtMS).UTC().Format(time.RFC3339)
			}
			interrupts = append(interrupts, interrupt)
		}
		return translator.Finished(interrupts, usage)
	}
	return nil
}
