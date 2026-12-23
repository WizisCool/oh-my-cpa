package capability

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appcrypto "github.com/oh-my-cpa/oh-my-cpa/internal/crypto"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
)

func newTestExecutor(t *testing.T) *Executor {
	t.Helper()
	database, err := repository.Open(context.Background(), filepath.Join(t.TempDir(), "agent.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	cipher, err := appcrypto.New("01234567890123456789012345678901")
	if err != nil {
		t.Fatal(err)
	}
	return &Executor{Registry: NewRegistry(), Store: repository.AgentStore{Repo: repository.New(database), Cipher: cipher}}
}

func TestWriteFailureAfterCommitIsUncertain(t *testing.T) {
	t.Parallel()
	for _, failure := range []string{"output_limit", "timeout", "cancelled"} {
		t.Run(failure, func(t *testing.T) {
			executor := newTestExecutor(t)
			metadata := Metadata{Name: "test_write", Description: "Write", Version: 1, Permission: "write", Risk: "low", Adapters: []string{"agent"}}
			calls := 0
			err := Register(executor.Registry, metadata, nil, func(context.Context, testInput, string, string) (string, error) {
				calls++
				switch failure {
				case "timeout":
					return "", context.DeadlineExceeded
				case "cancelled":
					return "", context.Canceled
				default:
					return strings.Repeat("x", MAX_PAYLOAD_BYTES+1), nil
				}
			})
			if err != nil {
				t.Fatal(err)
			}
			principal := Principal{ID: "console", Adapter: "agent", IsAdmin: true}
			result, err := executor.Invoke(context.Background(), principal, "test_write", json.RawMessage(`{"target":"resource"}`), "")
			if err != nil || result.Status != "uncertain" || calls != 1 || len(result.Data) != 0 {
				t.Fatalf("result: %+v %v", result, err)
			}
			operation, err := executor.Get(context.Background(), principal, result.OperationID)
			if err != nil || operation.Status != "uncertain" {
				t.Fatalf("receipt: %+v %v", operation, err)
			}
		})
	}
}

func TestOAuthDecisionClaimsBeforeCancelAndPreservesPending(t *testing.T) {
	t.Parallel()
	executor := newTestExecutor(t)
	ctx := context.Background()
	principal := Principal{ID: "console", Adapter: "agent", IsAdmin: true}
	metadata := Metadata{Name: "oauth_test", Description: "Connect", Version: 1, Permission: "write", Risk: "high", HumanInput: "oauth", Adapters: []string{"agent"}}
	err := Register(executor.Registry, metadata, func(context.Context, testInput) (Preview, error) { return Preview{Target: "provider"}, nil }, func(context.Context, testInput, string, string) (testOutput, error) { return testOutput{true}, nil })
	if err != nil {
		t.Fatal(err)
	}
	result, err := executor.Invoke(ctx, principal, "oauth_test", json.RawMessage(`{"target":"provider"}`), "")
	if err != nil {
		t.Fatal(err)
	}
	cancellations := 0
	executor.VerifyHuman = func(ctx context.Context, operation Operation, approve bool) error {
		if approve {
			return errors.New("confirmation_pending")
		}
		var stored Operation
		if _, err := executor.Store.Load(ctx, "operation", operation.ID, &stored); err != nil {
			t.Fatal(err)
		}
		if stored.Status != "executing" {
			t.Fatalf("cancel ran before claim: %s", stored.Status)
		}
		cancellations++
		return errors.New("remote outcome unknown")
	}
	if _, err := executor.Decide(ctx, principal, result.OperationID, true, ""); err == nil || err.Error() != "confirmation_pending" {
		t.Fatalf("approval: %v", err)
	}
	pending, err := executor.Get(ctx, principal, result.OperationID)
	if err != nil || pending.Status != "pending" {
		t.Fatalf("lost pending: %+v %v", pending, err)
	}
	operation, err := executor.Decide(ctx, principal, result.OperationID, false, "")
	if err != nil || operation.Status != "uncertain" {
		t.Fatalf("cancel: %+v %v", operation, err)
	}
	if _, err := executor.Decide(ctx, principal, result.OperationID, false, ""); err != nil || cancellations != 1 {
		t.Fatalf("replayed cancellation: %d %v", cancellations, err)
	}
}

func TestDecisionAuditFailureDoesNotVerifyOAuth(t *testing.T) {
	t.Parallel()
	executor := newTestExecutor(t)
	ctx := context.Background()
	principal := Principal{ID: "console", Adapter: "agent", IsAdmin: true}
	metadata := Metadata{Name: "oauth_test", Description: "Connect", Version: 1, Permission: "write", Risk: "high", HumanInput: "oauth", Adapters: []string{"agent"}}
	if err := Register(executor.Registry, metadata, func(context.Context, testInput) (Preview, error) { return Preview{Target: "provider"}, nil }, func(context.Context, testInput, string, string) (testOutput, error) { return testOutput{true}, nil }); err != nil {
		t.Fatal(err)
	}
	result, err := executor.Invoke(ctx, principal, "oauth_test", json.RawMessage(`{"target":"provider"}`), "")
	if err != nil {
		t.Fatal(err)
	}
	executor.VerifyHuman = func(context.Context, Operation, bool) error { t.Fatal("OAuth callback ran without audit"); return nil }
	// Keep operation storage valid while failing just the write-ahead audit.
	if _, err := executor.Store.Repo.SQL().ExecContext(ctx, `CREATE TRIGGER fail_agent_audit BEFORE INSERT ON audit_events BEGIN SELECT RAISE(FAIL, 'audit unavailable'); END`); err != nil {
		t.Fatal(err)
	}
	_, err = executor.Decide(ctx, principal, result.OperationID, true, "")
	if err == nil || err.Error() != "audit_write_failed" {
		t.Fatalf("decision: %v", err)
	}
}

func TestInvocationAdmissionBound(t *testing.T) {
	t.Parallel()
	executor := newTestExecutor(t)
	executor.admissionOnce.Do(func() { executor.admission = make(chan struct{}, 16) })
	for i := 0; i < 16; i++ {
		executor.admission <- struct{}{}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := executor.Invoke(ctx, Principal{}, "unused", json.RawMessage(`{}`), ""); err == nil || err.Error() != "agent_busy" {
		t.Fatalf("admission: %v", err)
	}
}

func TestExecutorWaitWakesImmediatelyOnDecision(t *testing.T) {
	t.Parallel()
	executor := newTestExecutor(t)
	ctx := context.Background()
	principal := Principal{ID: "console", Adapter: "agent", IsAdmin: true}
	metadata := Metadata{Name: "wait_write", Description: "Write", Version: 1, Permission: "write", Risk: "high", Adapters: []string{"agent", "mcp"}}
	if err := Register(executor.Registry, metadata,
		func(context.Context, testInput) (Preview, error) { return Preview{Target: "t"}, nil },
		func(context.Context, testInput, string, string) (testOutput, error) { return testOutput{true}, nil },
	); err != nil {
		t.Fatal(err)
	}
	prepared, err := executor.Invoke(ctx, principal, "wait_write", json.RawMessage(`{"target":"t"}`), "")
	if err != nil || prepared.Status != "pending" {
		t.Fatalf("prepare: %+v %v", prepared, err)
	}
	go func() {
		time.Sleep(40 * time.Millisecond)
		_, _ = executor.Decide(ctx, principal, prepared.OperationID, true, "")
	}()
	start := time.Now()
	op, err := executor.Wait(ctx, principal, prepared.OperationID, 3*time.Second)
	elapsed := time.Since(start)
	if err != nil || op.Status != "success" {
		t.Fatalf("wait result: %+v %v", op, err)
	}
	if elapsed > time.Second {
		t.Fatalf("wait did not wake promptly: %v", elapsed)
	}
}

func TestExecutorDecideDoesNotBlockDistinctOperations(t *testing.T) {
	t.Parallel()
	executor := newTestExecutor(t)
	ctx := context.Background()
	principal := Principal{ID: "console", Adapter: "agent", IsAdmin: true}
	startedFirst := make(chan struct{})
	releaseFirst := make(chan struct{})
	if err := Register(executor.Registry, Metadata{Name: "slow_write", Description: "Slow", Version: 1, Permission: "write", Risk: "high", Adapters: []string{"agent"}},
		func(context.Context, testInput) (Preview, error) { return Preview{Target: "slow"}, nil },
		func(context.Context, testInput, string, string) (testOutput, error) {
			close(startedFirst)
			<-releaseFirst
			return testOutput{true}, nil
		},
	); err != nil {
		t.Fatal(err)
	}
	if err := Register(executor.Registry, Metadata{Name: "fast_write", Description: "Fast", Version: 1, Permission: "write", Risk: "high", Adapters: []string{"agent"}},
		func(context.Context, testInput) (Preview, error) { return Preview{Target: "fast"}, nil },
		func(context.Context, testInput, string, string) (testOutput, error) { return testOutput{true}, nil },
	); err != nil {
		t.Fatal(err)
	}
	op1, err := executor.Invoke(ctx, principal, "slow_write", json.RawMessage(`{"target":"slow"}`), "")
	if err != nil {
		t.Fatal(err)
	}
	op2, err := executor.Invoke(ctx, principal, "fast_write", json.RawMessage(`{"target":"fast"}`), "")
	if err != nil {
		t.Fatal(err)
	}
	firstDone := make(chan error, 1)
	go func() {
		_, err := executor.Decide(ctx, principal, op1.OperationID, true, "")
		firstDone <- err
	}()
	<-startedFirst
	op2Res, err := executor.Decide(ctx, principal, op2.OperationID, true, "")
	if err != nil || op2Res.Status != "success" {
		close(releaseFirst)
		t.Fatalf("fast op blocked or failed: %+v %v", op2Res, err)
	}
	close(releaseFirst)
	if err := <-firstDone; err != nil {
		t.Fatalf("slow op failed: %v", err)
	}
}

func TestMCPResultSchemaLeanVsFull(t *testing.T) {
	t.Parallel()
	reg := NewRegistry()
	if err := Register(reg, Metadata{Name: "r", Description: "Read", Version: 1, Permission: "read", Risk: "low", Adapters: []string{"mcp"}}, nil, func(context.Context, testInput, string, string) (testOutput, error) { return testOutput{true}, nil }); err != nil {
		t.Fatal(err)
	}
	if err := Register(reg, Metadata{Name: "w", Description: "Write", Version: 1, Permission: "write", Risk: "high", Adapters: []string{"mcp"}}, func(context.Context, testInput) (Preview, error) { return Preview{}, nil }, func(context.Context, testInput, string, string) (testOutput, error) { return testOutput{true}, nil }); err != nil {
		t.Fatal(err)
	}
	defs := reg.List(Principal{Adapter: "mcp", IsAdmin: true})
	for _, d := range defs {
		if d.Name == "r" && d.MCPResultSchema() != nil {
			t.Fatalf("read tool should omit MCP OutputSchema, got %+v", d.MCPResultSchema())
		}
		if d.Name == "w" {
			raw, _ := json.Marshal(d.MCPResultSchema())
			if !strings.Contains(string(raw), `"approval_url"`) || len(raw) > 512 {
				t.Fatalf("high-risk MCP OutputSchema unexpected (%d B): %s", len(raw), raw)
			}
		}
	}
}
