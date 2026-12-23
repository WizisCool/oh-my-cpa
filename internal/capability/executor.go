package capability

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
)

type Result struct {
	Status      string          `json:"status"`
	Data        json.RawMessage `json:"data,omitempty"`
	Code        string          `json:"code,omitempty"`
	Detail      string          `json:"detail,omitempty"`
	OperationID string          `json:"operation_id,omitempty"`
	Invalidates []string        `json:"invalidates,omitempty"`
}
type Operation struct {
	ID          string          `json:"id"`
	PrincipalID string          `json:"principal_id"`
	Adapter     string          `json:"adapter"`
	SessionID   string          `json:"session_id,omitempty"`
	Capability  string          `json:"capability"`
	Permission  string          `json:"permission,omitempty"`
	Version     int             `json:"version"`
	Arguments   json.RawMessage `json:"arguments"`
	Preview     Preview         `json:"preview"`
	Status      string          `json:"status"`
	ExpiresAtMS int64           `json:"expires_at_ms"`
	HumanInput  string          `json:"human_input,omitempty"`
	Result      Result          `json:"result"`
	revision    int64
}
type Executor struct {
	Registry    *Registry
	Store       repository.AgentStore
	Authorize   func(context.Context, string, string) bool
	VerifyHuman func(context.Context, Operation, bool) error
	inflightMu  sync.Mutex
	inflight    map[string]struct{}
	waitersMu   sync.Mutex
	waiters     map[string][]chan struct{}
	// live holds the operations this process is executing right now, so a concurrent read can
	// tell work in progress from a record a crash left behind.
	live          sync.Map
	admissionOnce sync.Once
	admission     chan struct{}
}

func (e *Executor) acquireDecision(id string) bool {
	e.inflightMu.Lock()
	defer e.inflightMu.Unlock()
	if e.inflight == nil {
		e.inflight = map[string]struct{}{}
	}
	if _, busy := e.inflight[id]; busy {
		return false
	}
	e.inflight[id] = struct{}{}
	return true
}

func (e *Executor) releaseDecision(id string) {
	e.inflightMu.Lock()
	delete(e.inflight, id)
	e.inflightMu.Unlock()
}

func (e *Executor) subscribeOperation(id string) (chan struct{}, func()) {
	ch := make(chan struct{})
	e.waitersMu.Lock()
	if e.waiters == nil {
		e.waiters = map[string][]chan struct{}{}
	}
	e.waiters[id] = append(e.waiters[id], ch)
	e.waitersMu.Unlock()
	var once sync.Once
	unsubscribe := func() {
		once.Do(func() {
			e.waitersMu.Lock()
			list := e.waiters[id]
			for i, candidate := range list {
				if candidate == ch {
					list = append(list[:i], list[i+1:]...)
					break
				}
			}
			if len(list) == 0 {
				delete(e.waiters, id)
			} else {
				e.waiters[id] = list
			}
			e.waitersMu.Unlock()
		})
	}
	return ch, unsubscribe
}

func (e *Executor) notifyOperation(id string) {
	e.waitersMu.Lock()
	list := e.waiters[id]
	delete(e.waiters, id)
	e.waitersMu.Unlock()
	for _, ch := range list {
		close(ch)
	}
}

// Wait reads an operation and, while it remains pending and wait > 0, blocks until the operator
// decides it, it expires, wait elapses, or ctx is cancelled.
func (e *Executor) Wait(ctx context.Context, p Principal, id string, wait time.Duration) (Operation, error) {
	if wait <= 0 {
		return e.Get(ctx, p, id)
	}
	ch, unsubscribe := e.subscribeOperation(id)
	defer unsubscribe()
	operation, err := e.Get(ctx, p, id)
	if err != nil || operation.Status != "pending" {
		return operation, err
	}
	effectiveWait := wait
	if untilExpiry := time.Until(time.UnixMilli(operation.ExpiresAtMS)); untilExpiry <= 0 {
		operation.Status = "expired"
		return operation, nil
	} else if untilExpiry < effectiveWait {
		effectiveWait = untilExpiry
	}
	timer := time.NewTimer(effectiveWait)
	defer timer.Stop()
	select {
	case <-ch:
	case <-timer.C:
	case <-ctx.Done():
		return operation, nil
	}
	return e.Get(ctx, p, id)
}

// PendingOperationIDs returns up to limit pending operation IDs created by the given adapter, newest first.
func (e *Executor) PendingOperationIDs(ctx context.Context, adapter string, limit int) []string {
	if limit <= 0 || e.Store.Repo == nil {
		return []string{}
	}
	ids, err := e.Store.ListRecentIDs(ctx, "operation", 32)
	if err != nil {
		return []string{}
	}
	nowMS := time.Now().UnixMilli()
	pending := make([]string, 0, min(limit, len(ids)))
	for _, id := range ids {
		var op Operation
		if _, err := e.Store.Load(ctx, "operation", id, &op); err != nil {
			continue
		}
		if op.Adapter == adapter && op.Status == "pending" && op.ExpiresAtMS > nowMS {
			pending = append(pending, op.ID)
			if len(pending) >= limit {
				break
			}
		}
	}
	return pending
}

func NewID() string {
	var value [24]byte
	if _, err := rand.Read(value[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(value[:])
}
func (e *Executor) isAllowed(ctx context.Context, p Principal, name string) bool {
	return p.Allows(name) && (p.IsAdmin || e.Authorize != nil && e.Authorize(ctx, p.ID, name))
}
func (e *Executor) Invoke(ctx context.Context, p Principal, name string, raw json.RawMessage, sessionID string) (Result, error) {
	e.admissionOnce.Do(func() { e.admission = make(chan struct{}, 16) })
	select {
	case e.admission <- struct{}{}:
		defer func() { <-e.admission }()
	default:
		return Result{}, errors.New("agent_busy")
	}
	ctx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	definition, err := e.Registry.Lookup(name, p)
	if err != nil || !e.isAllowed(ctx, p, name) {
		return Result{}, errors.New("capability_forbidden")
	}
	canonical, err := definition.Validate(raw)
	if err != nil {
		return Result{}, err
	}
	if definition.Risk == "high" || definition.HumanInput == "answer" {
		preview, err := definition.Prepare(ctx, canonical)
		if err != nil {
			// A refusal that says what to change is a result, not a transport failure:
			// nothing was prepared, and the caller needs the detail to correct the call.
			if detail := ErrorDetail(err); detail != "" {
				return Result{Status: "error", Code: ErrorCode(err), Detail: detail}, nil
			}
			return Result{}, err
		}
		previewJSON, err := json.Marshal(preview)
		if err != nil || len(previewJSON) > MAX_PAYLOAD_BYTES {
			return Result{}, errors.New("tool_result_too_large")
		}
		operation := Operation{ID: NewID(), PrincipalID: p.ID, Adapter: p.Adapter, SessionID: sessionID, Capability: name, Permission: definition.Permission, Version: definition.Version, Arguments: canonical, Preview: preview, Status: "pending", ExpiresAtMS: time.Now().Add(pendingLifetime(definition)).UnixMilli(), HumanInput: definition.HumanInput}
		if err := e.auditDetails(ctx, p, name, operation.ID, "prepared", auditDiscriminators(canonical)); err != nil {
			return Result{}, err
		}
		if _, err := e.Store.Save(ctx, "operation", operation.ID, 0, time.Now().Add(7*24*time.Hour), operation); err != nil {
			return Result{}, err
		}
		return Result{Status: "pending", OperationID: operation.ID}, nil
	}
	if definition.Permission == "read" {
		return e.execute(ctx, p, definition, canonical, "", "", NewID()), nil
	}
	operation := Operation{ID: NewID(), PrincipalID: p.ID, Adapter: p.Adapter, SessionID: sessionID, Capability: name, Permission: definition.Permission, Version: definition.Version, Arguments: canonical, Status: "executing", ExpiresAtMS: time.Now().Add(7 * 24 * time.Hour).UnixMilli()}
	e.live.Store(operation.ID, struct{}{})
	defer e.live.Delete(operation.ID)
	revision, err := e.Store.Save(ctx, "operation", operation.ID, 0, time.Now().Add(7*24*time.Hour), operation)
	if err != nil {
		return Result{}, err
	}
	finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 120*time.Second)
	defer cancel()
	operation.Result = e.execute(finishCtx, p, definition, canonical, "", "", operation.ID)
	operation.Status = operation.Result.Status
	if _, err = e.Store.Save(finishCtx, "operation", operation.ID, revision, time.Now().Add(7*24*time.Hour), operation); err != nil {
		return Result{Status: "uncertain", Code: "operation_outcome_unknown", OperationID: operation.ID}, nil
	}
	return operation.Result, nil
}
func (e *Executor) Get(ctx context.Context, p Principal, id string) (Operation, error) {
	var operation Operation
	revision, err := e.Store.Load(ctx, "operation", id, &operation)
	if err != nil {
		return operation, errors.New("operation_not_found")
	}
	if !p.IsAdmin && operation.PrincipalID != p.ID {
		return Operation{}, errors.New("operation_not_found")
	}
	if !p.IsAdmin && !e.isAllowed(ctx, p, operation.Capability) {
		return Operation{}, errors.New("capability_forbidden")
	}
	operation.revision = revision
	if operation.Status == "pending" && operation.ExpiresAtMS <= time.Now().UnixMilli() {
		operation.Status = "expired"
	}
	if operation.Status == "executing" {
		if _, isLive := e.live.Load(id); isLive {
			return operation, nil
		}
		// The executor leaves live only after recording the outcome, so a record that still says
		// executing on a second read was orphaned rather than caught between the two steps.
		if revision, err = e.Store.Load(ctx, "operation", id, &operation); err != nil {
			return operation, errors.New("operation_not_found")
		}
		operation.revision = revision
	}
	// An executing record is never replayed after a crash: its remote commit may have succeeded.
	if operation.Status == "executing" {
		operation.Status = "uncertain"
		operation.Result = Result{Status: "uncertain", Code: "operation_outcome_unknown", OperationID: id}
	}
	return operation, nil
}

// pendingLifetime is how long a prepared operation waits for the operator. An approval is bound to
// a revision the operator saw moments ago, so it expires quickly; a question changes nothing and
// may reasonably wait until the operator is back.
func pendingLifetime(definition *Definition) time.Duration {
	if definition.HumanInput == "answer" {
		return 24 * time.Hour
	}
	return 10 * time.Minute
}

// Decide records the operator's one decision on a pending operation: allow or deny. humanInput is
// the value the operation's HumanInput asks for - a secret, or the JSON answer to a question - and
// is empty otherwise.
func (e *Executor) Decide(ctx context.Context, admin Principal, id string, approve bool, humanInput string) (Operation, error) {
	if !admin.IsAdmin || admin.Adapter != "agent" {
		return Operation{}, errors.New("capability_forbidden")
	}
	if !e.acquireDecision(id) {
		return Operation{}, errors.New("agent_busy")
	}
	defer e.releaseDecision(id)
	operation, err := e.Get(ctx, admin, id)
	if err != nil {
		return operation, err
	}
	if operation.Status != "pending" {
		return operation, nil
	}
	caller := Principal{ID: operation.PrincipalID, Adapter: operation.Adapter, IsAdmin: operation.Adapter == "agent", Allowed: map[string]bool{operation.Capability: true}}
	definition, err := e.Registry.Lookup(operation.Capability, caller)
	if err != nil || definition.Version != operation.Version || !e.isAllowed(ctx, caller, operation.Capability) {
		return operation, errors.New("capability_forbidden")
	}
	if approve && definition.HumanInput == "secret" && (len(humanInput) == 0 || len(humanInput) > 8192) {
		return operation, errors.New("secret_required")
	}
	// An answer is checked before the operation is claimed, so a malformed one leaves the question
	// open for the operator to correct instead of consuming it. Answering executes nothing but the
	// read that validates the answer against the question, so running it twice is harmless.
	if approve && definition.HumanInput == "answer" {
		if len(humanInput) == 0 || len(humanInput) > MAX_PAYLOAD_BYTES {
			return operation, errors.New("answer_required")
		}
		if _, err := definition.Execute(ctx, operation.Arguments, "", humanInput); err != nil {
			return operation, errors.New("invalid_answer")
		}
	}
	if definition.HumanInput == "oauth" && e.VerifyHuman == nil {
		return operation, errors.New("capability_unavailable")
	}
	if err := e.auditDetails(ctx, admin, operation.Capability, id, "decision", map[string]any{"operation_principal_id": operation.PrincipalID, "operation_adapter": operation.Adapter}); err != nil {
		return operation, err
	}
	// Approval verification is read-only and leaves an unfinished flow pending.
	// Cancellation can mutate CPA, so it runs only after the operation is claimed.
	if approve && definition.HumanInput == "oauth" {
		if err := e.VerifyHuman(ctx, operation, true); err != nil {
			return operation, err
		}
	}
	e.live.Store(id, struct{}{})
	defer e.live.Delete(id)
	operation.Status = "executing"
	operation.revision, err = e.Store.Save(ctx, "operation", id, operation.revision, time.Now().Add(7*24*time.Hour), operation)
	if err != nil {
		return operation, err
	}
	// A disconnected approval tab cannot interrupt recording a claimed mutation.
	finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 120*time.Second)
	defer cancel()
	if approve {
		operation.Result = e.execute(finishCtx, caller, definition, operation.Arguments, operation.Preview.Revision, humanInput, id)
	} else {
		operation.Result = Result{Status: "rejected", OperationID: id}
		if definition.HumanInput == "oauth" {
			if err := e.VerifyHuman(finishCtx, operation, false); err != nil {
				operation.Result = Result{Status: "uncertain", Code: "operation_outcome_unknown", OperationID: id}
			}
		}
		if err := e.audit(finishCtx, admin, operation.Capability, id, operation.Result.Status); err != nil {
			operation.Result = Result{Status: "uncertain", Code: "audit_write_failed", OperationID: id}
		}
	}
	operation.Status = operation.Result.Status
	if _, err = e.Store.Save(finishCtx, "operation", id, operation.revision, time.Now().Add(7*24*time.Hour), operation); err != nil {
		e.notifyOperation(id)
		return operation, errors.New("operation_outcome_unknown")
	}
	e.notifyOperation(id)
	return operation, nil
}
func (e *Executor) execute(ctx context.Context, p Principal, definition *Definition, args json.RawMessage, revision, humanInput, id string) Result {
	result := Result{Status: "error", OperationID: id}
	extra := auditDiscriminators(args)
	if err := e.auditDetails(ctx, p, definition.Name, id, "attempt", extra); err != nil {
		result.Code = "audit_write_failed"
		return result
	}
	value, err := definition.Execute(ctx, args, revision, humanInput)
	if err != nil {
		result.Code = ErrorCode(err)
		result.Detail = ErrorDetail(err)
		if definition.Permission != "read" && (result.Code == "operation_failed" || result.Code == "cancelled" || result.Code == "timeout") {
			result.Code = "operation_outcome_unknown"
		}
		if result.Code == "provider_commit_partial" {
			result.Status = "partial"
		}
		if result.Code == "operation_outcome_unknown" {
			result.Status = "uncertain"
		}
	} else {
		result.Data, err = definition.ValidateOutput(value)
		if err != nil {
			result.Code = ErrorCode(err)
			if definition.Permission != "read" {
				result.Status = "uncertain"
			}
		} else {
			result.Status = "success"
			result.Invalidates = definition.Invalidates
		}
	}
	if err := e.auditDetails(ctx, p, definition.Name, id, result.Status, extra); err != nil {
		result.Status = "uncertain"
		result.Code = "audit_write_failed"
	}
	return result
}

// auditDiscriminators extracts safe, closed-vocabulary discriminator tokens (action, resource_type,
// setting, target, view, mode, resource) from canonical arguments so consolidated capabilities
// retain granular audit visibility without ever recording business payloads or secrets.
func auditDiscriminators(raw json.RawMessage) map[string]any {
	if len(raw) == 0 {
		return nil
	}
	var obj map[string]any
	if json.Unmarshal(raw, &obj) != nil {
		return nil
	}
	var extra map[string]any
	for _, key := range []string{"action", "resource_type", "setting", "target", "view", "mode", "resource"} {
		val, ok := obj[key].(string)
		if !ok || !namePattern.MatchString(val) {
			continue
		}
		if extra == nil {
			extra = map[string]any{}
		}
		extra[key] = val
	}
	return extra
}
func (e *Executor) audit(ctx context.Context, p Principal, name, id, status string) error {
	return e.auditDetails(ctx, p, name, id, status, nil)
}

// auditDetails records who acted and, for a decision, which request it decided.
// Arguments and results are never recorded: they can carry business data or secrets.
func (e *Executor) auditDetails(ctx context.Context, p Principal, name, id, status string, extra map[string]any) error {
	details := map[string]any{"principal_id": p.ID, "adapter": p.Adapter}
	for key, value := range extra {
		details[key] = value
	}
	_, err := e.Store.Repo.RecordAuditEvent(ctx, repository.AuditEvent{Action: "capability." + name, TargetType: "capability_operation", TargetID: id, Result: status, SourceSummary: p.Adapter, Details: details})
	if err != nil {
		return errors.New("audit_write_failed")
	}
	return nil
}

// DetailedError is a failure whose caller can act on more than its code - a query's author
// learning which column the engine did not recognise. The detail must be safe to show the model
// and the operator: it describes the request, and any stored value it quotes is held to the same
// masking as the result it replaces.
type DetailedError interface {
	error
	FailureDetail() string
}

func ErrorDetail(err error) string {
	var detailed DetailedError
	if errors.As(err, &detailed) {
		return detailed.FailureDetail()
	}
	return ""
}
func ErrorCode(err error) string {
	if err == nil {
		return ""
	}
	code := err.Error()
	switch code {
	case "custom_icon_too_large", "custom_icon_invalid_image", "custom_icon_not_found", "custom_icon_limit", "custom_icon_invalid_name", "invalid_timezone", "provider_commit_partial", "agent_busy", "agent_revision_conflict", "confirmation_pending", "invalid_tool_arguments", "invalid_tool_result", "tool_input_too_large", "tool_result_too_large", "request_too_large", "invalid_image", "agent_document_too_large", "capability_forbidden", "resource_conflict", "resource_missing", "invalid_window", "invalid_parameters", "operation_outcome_unknown", "capability_unavailable", "audit_write_failed", "write_busy", "secret_required", "answer_required", "invalid_answer", "query_forbidden", "query_invalid", "query_timeout":
		return code
	}
	if errors.Is(err, context.Canceled) {
		return "cancelled"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	return "operation_failed"
}
