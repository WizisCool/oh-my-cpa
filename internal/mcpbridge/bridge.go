// Package mcpbridge maps the capability registry to MCP tools, resources and prompts for
// external agents.
//
// One server definition serves two transports: OMC's own Streamable HTTP endpoint, which
// reaches the executor in-process, and the `oh-my-cpa mcp` stdio process, which reaches it
// through the capability HTTP endpoints. Neither carries business logic or approval policy.
package mcpbridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/oh-my-cpa/oh-my-cpa/internal/capability"
)

// OPERATION_STATUS_TOOL is the one tool the bridge adds to the registry's own; the registry
// reserves the name.
const OPERATION_STATUS_TOOL = "omc_operation_status"

// MAX_STATUS_WAIT_SECONDS stays under the idle timeout reverse proxies apply by default (60s),
// so a wait for the operator ends as an answer rather than as a dropped connection.
const MAX_STATUS_WAIT_SECONDS = 30

// Profile names control how many tools an MCP connection loads into its context window.
const (
	ProfileStandard = "standard"
	ProfileCore     = "core"
	ProfileReadOnly = "readonly"
)

// statusPollInterval is a variable so the wait fallback test does not sleep for real seconds.
var statusPollInterval = 2 * time.Second

const SERVER_INSTRUCTIONS = `Oh My CPA (OMC) is the control plane for a CLIProxyAPI (CPA) deployment.

Start with omc_overview (or read resource omc://overview) for system health, KPIs and alerts. Use usage_analyze for traffic/cost/latency/error/anomaly analysis, quota_analyze for subscription burn rates and forecasts, inventory_read for paginated providers/credentials/keys/models/balances, routing_inspect for routing board and audits, and pricing_inspect for rates. Static docs live at omc://docs/credential-fields and omc://docs/pricing-tiers.

Results are JSON envelopes with a "status":
- "success": "data" holds the result.
- "error": "code" names the refusal and "detail", when present, says what to change.
- "pending": the change is prepared but not applied. Show the operator "approval_url" as a clickable link, then call omc_operation_status with operation_id (wait_seconds waits up to 30s and wakes immediately on decision). Never report a pending change as done.
- "rejected": the operator denied it. Do not prepare it again unless asked.
- "uncertain": the change may or may not have been applied. Read current state before deciding anything; never retry blindly.

Secrets and OAuth sign-ins are entered by the operator in the console while approving. Never ask for a credential in conversation or put one in tool arguments. Lists are paginated; follow next_offset/next_cursor instead of assuming completeness.`

// Backend is where a tool call goes: the executor in-process, or OMC's capability endpoints.
// Errors are stable snake_case codes, returned to the agent as the tool's error text.
type Backend interface {
	Catalog(ctx context.Context) ([]*capability.Definition, error)
	Invoke(ctx context.Context, name string, arguments json.RawMessage) (capability.Result, error)
	Operation(ctx context.Context, id string) (capability.Operation, error)
}

// WaitBackend is optionally implemented by backends that support event-driven operation waits
// without fixed-interval polling.
type WaitBackend interface {
	WaitOperation(ctx context.Context, id string, wait time.Duration) (capability.Operation, error)
}

type Options struct {
	// Version is the OMC build the server reports to the client.
	Version string
	// Profile restricts the exposed toolset: standard (default), core, or readonly.
	Profile string
	// ConsoleURL returns the console address, base path included, that the operator opens to
	// decide an operation. An empty value leaves the link out of a pending result.
	ConsoleURL func(*mcp.CallToolRequest) string
}

// NormalizeProfile validates and normalizes an MCP profile name. Empty defaults to standard.
func NormalizeProfile(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", ProfileStandard:
		return ProfileStandard, nil
	case ProfileCore:
		return ProfileCore, nil
	case ProfileReadOnly:
		return ProfileReadOnly, nil
	default:
		return "", errors.New("invalid_parameters")
	}
}

// ProfileAllows reports whether a capability definition belongs to the given normalized profile.
func ProfileAllows(profile string, def *capability.Definition) bool {
	if def == nil {
		return false
	}
	switch profile {
	case ProfileReadOnly:
		return def.Permission == "read"
	case ProfileCore:
		if def.Permission == "read" {
			return true
		}
		switch def.Name {
		case "omc_settings_update", "quota_refresh", "routing_mutate":
			return true
		}
		return false
	default:
		return true
	}
}

// pendingReceipt is a tool result with the address the operator opens to decide it.
//
// The address is a field of the structured result rather than only a text block of its own:
// clients that receive structured content (Claude Code, Codex) hand the model that object
// alone, so a link outside it never reaches the agent that has to show it.
type pendingReceipt struct {
	capability.Result
	ApprovalURL string `json:"approval_url,omitempty"`
}

type pendingOperation struct {
	capability.Operation
	ApprovalURL string `json:"approval_url,omitempty"`
}

// operationStatusSchema declares what omc_operation_status answers with. The handler builds its
// structured content itself, so without a declared schema the catalog would advertise none.
var operationStatusSchema = map[string]any{"type": "object", "required": []string{"id", "status"}, "properties": map[string]any{
	"id":            map[string]any{"type": "string"},
	"capability":    map[string]any{"type": "string"},
	"status":        map[string]any{"type": "string", "description": "pending, or the outcome once the operator has decided"},
	"expires_at_ms": map[string]any{"type": "integer"},
	"result":        map[string]any{"type": "object", "description": "the capability result envelope once the operation has run"},
	"approval_url":  map[string]any{"type": "string", "format": "uri", "description": "while pending: the console page where the operator decides"},
}}

type operationStatusInput struct {
	OperationID string `json:"operation_id" jsonschema:"the operation_id of a pending result"`
	WaitSeconds int    `json:"wait_seconds,omitempty" jsonschema:"seconds to wait for the operator's decision before answering, 0 to 30; 0 answers immediately"`
}

var operationIDPattern = regexp.MustCompile(`^[0-9a-f]{48}$`)

// NewServer declares every capability in the selected profile as an MCP tool, plus OMC's
// resources, resource templates, and operational prompts.
//
// The catalog is read once: the registry is fixed at OMC startup, so a server built from it is
// valid for the life of the process that serves it.
func NewServer(ctx context.Context, backend Backend, options Options) (*mcp.Server, error) {
	profile, err := NormalizeProfile(options.Profile)
	if err != nil {
		return nil, err
	}
	catalog, err := backend.Catalog(ctx)
	if err != nil {
		return nil, err
	}
	server := mcp.NewServer(
		&mcp.Implementation{Name: "oh-my-cpa", Title: "Oh My CPA", Version: options.Version},
		&mcp.ServerOptions{Instructions: SERVER_INSTRUCTIONS},
	)
	approvalLink := func(request *mcp.CallToolRequest, operationID string) string {
		if options.ConsoleURL == nil {
			return ""
		}
		base := strings.TrimRight(options.ConsoleURL(request), "/")
		if base == "" {
			return ""
		}
		return base + "/authorize/" + operationID
	}
	// OMC is a closed system: no tool reaches an arbitrary external target.
	isOpenWorld := false
	available := map[string]bool{}
	for _, definition := range catalog {
		if !ProfileAllows(profile, definition) {
			continue
		}
		available[definition.Name] = true
		def := definition
		isDestructive := def.Permission == "destructive"
		isIdempotent := def.Permission == "read"
		annotations := &mcp.ToolAnnotations{
			ReadOnlyHint:    def.Permission == "read",
			DestructiveHint: &isDestructive,
			IdempotentHint:  isIdempotent,
			OpenWorldHint:   &isOpenWorld,
		}
		server.AddTool(&mcp.Tool{
			Name:         def.Name,
			Description:  def.Description,
			InputSchema:  def.InputSchema,
			OutputSchema: def.MCPResultSchema(),
			Annotations:  annotations,
		}, func(ctx context.Context, request *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			arguments := request.Params.Arguments
			// A client may omit the arguments of a tool that takes none.
			if len(arguments) == 0 {
				arguments = json.RawMessage(`{}`)
			}
			notifyProgress(ctx, request, 0, 1, "Executing "+def.Name)
			result, err := backend.Invoke(ctx, def.Name, arguments)
			notifyProgress(ctx, request, 1, 1, "Completed "+def.Name)
			if err != nil {
				return failure(err), nil
			}
			return receipt(result, approvalLink(request, result.OperationID)), nil
		})
	}
	if profile != ProfileReadOnly {
		mcp.AddTool(server, &mcp.Tool{
			Name:         OPERATION_STATUS_TOOL,
			Description:  "Read or wait for the outcome of a pending operation (wakes immediately on operator decision). Approval itself happens only in the OMC console.",
			OutputSchema: operationStatusSchema,
			Annotations:  &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &isOpenWorld},
		}, func(ctx context.Context, request *mcp.CallToolRequest, input operationStatusInput) (*mcp.CallToolResult, any, error) {
			if !operationIDPattern.MatchString(input.OperationID) {
				return failure(errors.New("invalid_operation_id")), nil, nil
			}
			if input.WaitSeconds < 0 || input.WaitSeconds > MAX_STATUS_WAIT_SECONDS {
				return failure(errors.New("invalid_wait_seconds")), nil, nil
			}
			if input.WaitSeconds > 0 {
				notifyProgress(ctx, request, 0, float64(input.WaitSeconds), "Waiting for operator approval")
			}
			operation, err := awaitOperation(ctx, backend, input.OperationID, time.Duration(input.WaitSeconds)*time.Second)
			if input.WaitSeconds > 0 {
				notifyProgress(ctx, request, float64(input.WaitSeconds), float64(input.WaitSeconds), "Operation status: "+operation.Status)
			}
			if err != nil {
				return failure(err), nil, nil
			}
			value := pendingOperation{Operation: operation}
			if operation.Status == "pending" {
				value.ApprovalURL = approvalLink(request, operation.ID)
			}
			return withApprovalText(value, value.ApprovalURL), nil, nil
		})
	}
	registerResourcesAndPrompts(server, backend, available)
	return server, nil
}

func notifyProgress(ctx context.Context, request *mcp.CallToolRequest, progress, total float64, message string) {
	if request == nil || request.Params == nil || request.Session == nil {
		return
	}
	token := request.Params.GetProgressToken()
	if token == nil {
		return
	}
	_ = request.Session.NotifyProgress(ctx, &mcp.ProgressNotificationParams{
		ProgressToken: token,
		Progress:      progress,
		Total:         total,
		Message:       message,
	})
}

// awaitOperation reads an operation, using event-driven WaitOperation when available and falling
// back to polling only for backends that do not implement WaitBackend.
func awaitOperation(ctx context.Context, backend Backend, id string, wait time.Duration) (capability.Operation, error) {
	if wait > 0 {
		if wb, ok := backend.(WaitBackend); ok {
			return wb.WaitOperation(ctx, id, wait)
		}
	}
	deadline := time.Now().Add(wait)
	for {
		operation, err := backend.Operation(ctx, id)
		if err != nil || operation.Status != "pending" || time.Until(deadline) < statusPollInterval {
			return operation, err
		}
		select {
		case <-ctx.Done():
			return operation, nil
		case <-time.After(statusPollInterval):
		}
	}
}

func failure(err error) *mcp.CallToolResult {
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}}}
}

func receipt(value capability.Result, approvalLink string) *mcp.CallToolResult {
	structured := pendingReceipt{Result: value}
	if value.Status == "pending" {
		structured.ApprovalURL = approvalLink
	}
	result := withApprovalText(structured, structured.ApprovalURL)
	result.IsError = value.Status == "error" || value.Status == "uncertain"
	return result
}

// withApprovalText answers with the value as structured content and as its JSON text, plus the
// approval link as a line of its own for clients that show the text blocks instead.
func withApprovalText(value any, approvalLink string) *mcp.CallToolResult {
	raw, _ := json.Marshal(value)
	result := &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(raw)}}, StructuredContent: value}
	if approvalLink != "" {
		result.Content = append(result.Content, &mcp.TextContent{Text: "Operator approval: " + approvalLink})
	}
	return result
}

// NewHTTPHandler serves a server over MCP's Streamable HTTP transport in stateless JSON mode.
//
// The SDK's DNS-rebinding guard is off because it refuses every request a same-host reverse
// proxy forwards under the public hostname - the documented deployment - and the caller's
// bearer credential, which a rebound browser page does not hold, is what protects the endpoint.
func NewHTTPHandler(getServer func(*http.Request) *mcp.Server) http.Handler {
	return mcp.NewStreamableHTTPHandler(getServer, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true, DisableLocalhostProtection: true})
}

// NewStreamingHTTPHandler serves MCP Streamable HTTP in stateless SSE mode so tool calls that
// supply _meta.progressToken receive live notifications/progress events before completion.
func NewStreamingHTTPHandler(getServer func(*http.Request) *mcp.Server) http.Handler {
	return mcp.NewStreamableHTTPHandler(getServer, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: false, DisableLocalhostProtection: true})
}

// Bridge is the Backend of the stdio process: OMC's capability endpoints, authenticated with
// the management key.
type Bridge struct {
	base          string
	managementKey string
	client        *http.Client
}

func New(serverURL, managementKey string) (*Bridge, error) {
	parsed, err := url.Parse(serverURL)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || managementKey == "" || strings.ContainsAny(managementKey, "\r\n") {
		return nil, errors.New("invalid_mcp_configuration")
	}
	address := net.ParseIP(parsed.Hostname())
	isLoopback := strings.EqualFold(parsed.Hostname(), "localhost") || address != nil && address.IsLoopback()
	if parsed.Scheme != "https" && !(parsed.Scheme == "http" && isLoopback) {
		return nil, errors.New("mcp_requires_https")
	}
	var transport *http.Transport
	if base, ok := http.DefaultTransport.(*http.Transport); ok {
		transport = base.Clone()
	} else {
		transport = &http.Transport{}
	}
	transport.MaxIdleConns = 32
	transport.MaxIdleConnsPerHost = 16
	transport.ForceAttemptHTTP2 = true
	return &Bridge{
		base:          strings.TrimRight(serverURL, "/"),
		managementKey: managementKey,
		client: &http.Client{
			Timeout:       125 * time.Second,
			Transport:     transport,
			CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("redirect_forbidden") },
		},
	}, nil
}

var errorCodePattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

func (bridge *Bridge) request(ctx context.Context, method, path string, input, output any) error {
	var body io.Reader = http.NoBody
	hasBody := input != nil
	if hasBody {
		raw, err := json.Marshal(input)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	request, err := http.NewRequestWithContext(ctx, method, bridge.base+"/api/v1"+path, body)
	if err != nil {
		return errors.New("invalid_request")
	}
	request.Header.Set("Authorization", "Bearer "+bridge.managementKey)
	if hasBody {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := bridge.client.Do(request)
	if err != nil {
		return errors.New("omc_unavailable")
	}
	defer response.Body.Close()
	payload, err := io.ReadAll(io.LimitReader(response.Body, 1<<20+1))
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		// OMC's refusals carry a stable code the agent can act on. Anything else in the body
		// - a proxy's error page, say - is not repeated to the model.
		var refusal struct {
			Code string `json:"code"`
		}
		if err == nil && json.Unmarshal(payload, &refusal) == nil && errorCodePattern.MatchString(refusal.Code) {
			return errors.New(refusal.Code)
		}
		return errors.New("omc_request_refused")
	}
	if err != nil || len(payload) > 1<<20 {
		return errors.New("response_too_large")
	}
	if json.Unmarshal(payload, output) != nil {
		return errors.New("invalid_response")
	}
	return nil
}

func (bridge *Bridge) Catalog(ctx context.Context) ([]*capability.Definition, error) {
	var catalog struct {
		Capabilities []*capability.Definition `json:"capabilities"`
	}
	err := bridge.request(ctx, http.MethodGet, "/capabilities", nil, &catalog)
	return catalog.Capabilities, err
}

func (bridge *Bridge) Invoke(ctx context.Context, name string, arguments json.RawMessage) (capability.Result, error) {
	var result capability.Result
	err := bridge.request(ctx, http.MethodPost, "/capabilities/invoke", map[string]any{"name": name, "arguments": arguments}, &result)
	return result, err
}

func (bridge *Bridge) Operation(ctx context.Context, id string) (capability.Operation, error) {
	var operation capability.Operation
	err := bridge.request(ctx, http.MethodGet, "/capabilities/operations/"+id, nil, &operation)
	return operation, err
}

func (bridge *Bridge) WaitOperation(ctx context.Context, id string, wait time.Duration) (capability.Operation, error) {
	secs := int(wait / time.Second)
	if secs <= 0 {
		return bridge.Operation(ctx, id)
	}
	if secs > MAX_STATUS_WAIT_SECONDS {
		secs = MAX_STATUS_WAIT_SECONDS
	}
	var operation capability.Operation
	err := bridge.request(ctx, http.MethodGet, "/capabilities/operations/"+id+"?wait_seconds="+strconv.Itoa(secs), nil, &operation)
	return operation, err
}

// Server builds the MCP server the stdio process serves.
func (bridge *Bridge) Server(ctx context.Context, version string) (*mcp.Server, error) {
	return NewServer(ctx, bridge, Options{
		Version:    version,
		Profile:    os.Getenv("OMCPA_MCP_PROFILE"),
		ConsoleURL: func(*mcp.CallToolRequest) string { return bridge.base },
	})
}

func Run(ctx context.Context, serverURL, managementKey, version string) error {
	bridge, err := New(serverURL, managementKey)
	if err != nil {
		return err
	}
	server, err := bridge.Server(ctx, version)
	if err != nil {
		return err
	}
	return server.Run(ctx, &mcp.StdioTransport{})
}
