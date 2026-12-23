package operations

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/oh-my-cpa/oh-my-cpa/internal/capability"
	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	appcrypto "github.com/oh-my-cpa/oh-my-cpa/internal/crypto"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
)

// The Agent arranges routing through a preview of the exact changes, bound to the
// board revision it was prepared on; approval applies that plan and nothing else.
func TestRoutingApplyPreviewsAndAppliesThePreparedPlan(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	database, err := repository.Open(ctx, filepath.Join(t.TempDir(), "routing.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	repo := repository.New(database)
	cipher, err := appcrypto.New(strings.Repeat("r", 32))
	if err != nil {
		t.Fatal(err)
	}

	board := NewRoutingBoard(management.RoutingSettings{Strategy: "rr"}, []RoutingMember{
		{Key: "credential:a.json", Kind: ROUTING_MEMBER_CREDENTIAL, ID: "a.json", Name: "Primary", Priority: 0, Weights: []RoutingWeight{{Index: 0}}, KeyCount: 1},
		{Key: "credential:b.json", Kind: ROUTING_MEMBER_CREDENTIAL, ID: "b.json", Name: "Runtime", Priority: 0, Weights: []RoutingWeight{{Index: 0}}, KeyCount: 1, IsRuntimeOnly: true},
	}, nil)
	var applied []NormalizedRoutingPlan
	service := &Service{
		ReadRouting: func(context.Context) (RoutingBoard, error) { return board, nil },
		ApplyRouting: func(_ context.Context, plan NormalizedRoutingPlan) (RoutingOutcome, error) {
			applied = append(applied, plan)
			return RoutingOutcome{IsComplete: true, Results: []RoutingResult{{Key: "credential:a.json", Status: ROUTING_APPLIED}}}, nil
		},
	}
	registry := capability.NewRegistry()
	if err := service.registerRoutingCapabilities(registry); err != nil {
		t.Fatal(err)
	}
	executor := &capability.Executor{Registry: registry, Store: repository.AgentStore{Repo: repo, Cipher: cipher}}
	principal := capability.Principal{ID: "administrator", Adapter: "agent", IsAdmin: true}
	plan := func(revision string, priority int) json.RawMessage {
		raw, _ := json.Marshal(map[string]any{"action": "apply_plan", "plan": map[string]any{"revision": revision, "members": []any{map[string]any{"key": "credential:a.json", "priority": priority}}}})
		return raw
	}

	result, err := executor.Invoke(ctx, principal, "routing_inspect", json.RawMessage(`{"view":"board"}`), "")
	if err != nil || result.Status != "success" || !strings.Contains(string(result.Data), `"strategy":"round-robin"`) {
		t.Fatalf("read: %+v %v", result, err)
	}

	// A plan that cannot be prepared is refused before anything awaits approval.
	if _, err := executor.Invoke(ctx, principal, "routing_mutate", plan("stale", 10), ""); capability.ErrorCode(err) != "resource_conflict" {
		t.Fatalf("stale plan: %v", err)
	}
	if _, err := executor.Invoke(ctx, principal, "routing_mutate", plan(board.Revision, 0), ""); capability.ErrorCode(err) != "invalid_parameters" {
		t.Fatalf("no-op plan: %v", err)
	}

	// Effective runtime-only edits must be refused before asking for approval.
	weight, changedWeight, excludedWeight, priority := int64(2), int64(3), int64(0), 10
	for _, test := range []struct {
		name    string
		current *int64
		edit    RoutingMemberEdit
	}{
		{name: "priority", edit: RoutingMemberEdit{Priority: &priority}},
		{name: "set weight", edit: RoutingMemberEdit{Weights: []RoutingWeightEdit{{Index: 0, Weight: &weight}}}},
		{name: "exclude by weight", edit: RoutingMemberEdit{Weights: []RoutingWeightEdit{{Index: 0, Weight: &excludedWeight}}}},
		{name: "change weight", current: &weight, edit: RoutingMemberEdit{Weights: []RoutingWeightEdit{{Index: 0, Weight: &changedWeight}}}},
		{name: "clear weight", current: &weight, edit: RoutingMemberEdit{Weights: []RoutingWeightEdit{{Index: 0}}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			board.Members[1].Weights[0].Weight = test.current
			board.Seal()
			test.edit.Key = "credential:b.json"
			runtimePlan, err := json.Marshal(RoutingMutateInput{Action: "apply_plan", Plan: &RoutingPlan{Revision: board.Revision, Members: []RoutingMemberEdit{test.edit}}})
			if err != nil {
				t.Fatal(err)
			}
			if res, err := executor.Invoke(ctx, principal, "routing_mutate", runtimePlan, ""); err != nil || res.Code != "invalid_parameters" || res.OperationID != "" {
				t.Fatalf("runtime member edit must not await approval: res=%+v err=%v", res, err)
			}
		})
	}
	board.Members[1].Weights[0].Weight = nil
	board.Seal()

	// Unchanged runtime-only values do not block edits on a writable member.
	unchangedPriority := 0
	preparedPlan, err := json.Marshal(RoutingMutateInput{Action: "apply_plan", Plan: &RoutingPlan{Revision: board.Revision, Members: []RoutingMemberEdit{
		{Key: "credential:a.json", Priority: &priority, Weights: []RoutingWeightEdit{{Index: 0, Weight: &weight}}},
		{Key: "credential:b.json", Priority: &unchangedPriority, Weights: []RoutingWeightEdit{{Index: 0}}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	result, err = executor.Invoke(ctx, principal, "routing_mutate", preparedPlan, "")
	if err != nil || result.Status != "pending" {
		t.Fatalf("plan: %+v %v", result, err)
	}
	if len(applied) != 0 {
		t.Fatal("applied before approval")
	}
	pending, err := executor.Get(ctx, principal, result.OperationID)
	preview, _ := json.Marshal(pending.Preview)
	if err != nil || !strings.Contains(string(preview), `{"field":"priority","from":0,"key":"credential:a.json","name":"Primary","to":10}`) {
		t.Fatalf("preview must name the change: %s %v", preview, err)
	}
	operation, err := executor.Decide(ctx, principal, result.OperationID, true, "")
	if err != nil || operation.Result.Status != "success" {
		t.Fatalf("approval: %+v %v", operation, err)
	}
	if len(applied) != 1 || applied[0].Revision != board.Revision || *applied[0].Members[0].Priority != 10 {
		t.Fatalf("applied = %+v", applied)
	}
}

func TestRoutingReleaseSessionAffinityCapability(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	database, err := repository.Open(ctx, filepath.Join(t.TempDir(), "routing-affinity.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	repo := repository.New(database)
	cipher, err := appcrypto.New(strings.Repeat("r", 32))
	if err != nil {
		t.Fatal(err)
	}

	var seen []management.SessionAffinityReleaseSelector
	service := &Service{
		ReleaseSessionAffinity: func(_ context.Context, selector management.SessionAffinityReleaseSelector) (SessionAffinityReleaseOutcome, error) {
			seen = append(seen, selector)
			return SessionAffinityReleaseOutcome{
				SessionID:    selector.SessionID,
				AuthIndex:    selector.AuthIndex,
				Removed:      3,
				CacheRemoved: 2,
				LCPRemoved:   1,
				Active:       true,
			}, nil
		},
	}
	registry := capability.NewRegistry()
	if err := service.registerRoutingCapabilities(registry); err != nil {
		t.Fatal(err)
	}
	executor := &capability.Executor{Registry: registry, Store: repository.AgentStore{Repo: repo, Cipher: cipher}}
	principal := capability.Principal{ID: "administrator", Adapter: "agent", IsAdmin: true}

	// Empty and mutually exclusive selectors are rejected before preparing a pending operation.
	for _, bad := range []string{
		`{"action":"release_session_affinity","release":{}}`,
		`{"action":"release_session_affinity","release":{"session_id":"s1","auth_index":"a1"}}`,
		`{"action":"release_session_affinity","release":{"session_id":"s1","name":"cred.json"}}`,
	} {
		if res, err := executor.Invoke(ctx, principal, "routing_mutate", json.RawMessage(bad), ""); err != nil || res.Code != "invalid_parameters" || res.OperationID != "" {
			t.Fatalf("invalid %s: res=%+v err=%v", bad, res, err)
		}
	}

	// Valid credential selector prepares a preview and runs only after approval.
	res, err := executor.Invoke(ctx, principal, "routing_mutate", json.RawMessage(`{"action":"release_session_affinity","release":{"auth_index":"idx-1","name":"a.json"}}`), "")
	if err != nil || res.Status != "pending" || res.OperationID == "" {
		t.Fatalf("prepare: res=%+v err=%v", res, err)
	}
	if len(seen) != 0 {
		t.Fatal("released before operator approval")
	}
	op, err := executor.Decide(ctx, principal, res.OperationID, true, "")
	if err != nil || op.Result.Status != "success" {
		t.Fatalf("approve: op=%+v err=%v", op, err)
	}
	if len(seen) != 1 || seen[0].AuthIndex != "idx-1" || seen[0].Name != "a.json" {
		t.Fatalf("seen = %+v", seen)
	}

	// Unsupported CPA refusal stays a definite capability_unavailable error rather than an uncertain write outcome.
	service.ReleaseSessionAffinity = func(context.Context, management.SessionAffinityReleaseSelector) (SessionAffinityReleaseOutcome, error) {
		return SessionAffinityReleaseOutcome{}, errors.New("capability_unavailable")
	}
	unsupportedRes, err := executor.Invoke(ctx, principal, "routing_mutate", json.RawMessage(`{"action":"release_session_affinity","release":{"session_id":"sess-old-cpa"}}`), "")
	if err != nil || unsupportedRes.Status != "pending" {
		t.Fatalf("prepare unsupported: res=%+v err=%v", unsupportedRes, err)
	}
	unsupportedOp, err := executor.Decide(ctx, principal, unsupportedRes.OperationID, true, "")
	if err != nil || unsupportedOp.Result.Status != "error" || unsupportedOp.Result.Code != "capability_unavailable" {
		t.Fatalf("unsupported refusal became uncertain: op=%+v err=%v", unsupportedOp, err)
	}

	// Missing wiring fails during preview with capability_unavailable so operators cannot approve an unrunnable op.
	service.ReleaseSessionAffinity = nil
	if res, err := executor.Invoke(ctx, principal, "routing_mutate", json.RawMessage(`{"action":"release_session_affinity","release":{"session_id":"sess-1"}}`), ""); capability.ErrorCode(err) != "capability_unavailable" || res.OperationID != "" {
		t.Fatalf("nil handler preview: res=%+v err=%v", res, err)
	}
}

func TestRoutingCooldownStatusCodeValidationAndPreview(t *testing.T) {
	t.Parallel()

	for _, valid := range []int64{0, 400, 429, 529, 599} {
		code := valid
		normalized, err := NormalizeRoutingPlan(RoutingPlan{
			Revision: "rev-1",
			Settings: RoutingSettingsEdit{CooldownStatusCode: &code},
		})
		if err != nil {
			t.Fatalf("valid cooldown_status_code %d rejected: %v", valid, err)
		}
		if got := normalized.Settings["cooldown_status_code"]; got != valid {
			t.Fatalf("normalized cooldown_status_code = %v, want %d", got, valid)
		}
	}

	for _, invalid := range []int64{-1, 1, 200, 399, 600, 999} {
		code := invalid
		_, err := NormalizeRoutingPlan(RoutingPlan{
			Revision: "rev-1",
			Settings: RoutingSettingsEdit{CooldownStatusCode: &code},
		})
		if capability.ErrorCode(err) != "invalid_parameters" {
			t.Fatalf("invalid cooldown_status_code %d: got err=%v, want invalid_parameters", invalid, err)
		}
	}

	board := NewRoutingBoard(management.RoutingSettings{Strategy: "round-robin", CooldownStatusCode: 0}, nil, nil)
	if got := RoutingSettingValue(board.Settings, "cooldown_status_code"); got != int64(0) {
		t.Fatalf("RoutingSettingValue(0) = %v, want 0", got)
	}

	// Unchanged value produces no changes.
	zero := int64(0)
	samePlan, err := NormalizeRoutingPlan(RoutingPlan{Revision: board.Revision, Settings: RoutingSettingsEdit{CooldownStatusCode: &zero}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := previewRoutingPlan(board, samePlan); !errors.Is(err, ErrRoutingNoChanges) {
		t.Fatalf("unchanged cooldown_status_code preview err = %v, want ErrRoutingNoChanges", err)
	}

	// Changing 0 -> 529 surfaces one settings preview entry.
	overloaded := int64(529)
	updatePlan, err := NormalizeRoutingPlan(RoutingPlan{Revision: board.Revision, Settings: RoutingSettingsEdit{CooldownStatusCode: &overloaded}})
	if err != nil {
		t.Fatal(err)
	}
	changes, err := previewRoutingPlan(board, updatePlan)
	if err != nil {
		t.Fatalf("preview 0->529 failed: %v", err)
	}
	if len(changes) != 1 || changes[0].Key != ROUTING_SETTINGS_KEY || changes[0].Field != "cooldown_status_code" || changes[0].From != int64(0) || changes[0].To != int64(529) {
		t.Fatalf("preview changes = %+v", changes)
	}
}
