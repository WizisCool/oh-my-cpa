package operations

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/oh-my-cpa/oh-my-cpa/internal/capability"
	appcrypto "github.com/oh-my-cpa/oh-my-cpa/internal/crypto"
	"github.com/oh-my-cpa/oh-my-cpa/internal/domain"
	"github.com/oh-my-cpa/oh-my-cpa/internal/quota"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
	"github.com/oh-my-cpa/oh-my-cpa/internal/warmup"
)

func TestSafeQuotaIncludesSubscriptionWithoutRawSignals(t *testing.T) {
	t.Parallel()
	isActive := false
	for _, plan := range []*quota.QuotaPlan{
		{PlanType: "meta", PlanLabel: "Muse Pro", Tier: "unknown", IsSubscriptionActive: &isActive},
		{PlanType: "standard", PlanLabel: "Kimi For Coding", Tier: "standard"},
		{PlanType: "pro_max", PlanLabel: "Pro 500", Tier: "elite"},
	} {
		t.Run(plan.PlanLabel, func(t *testing.T) {
			value := &quota.NormalizedQuota{AuthIndex: "fixture-plan", Plan: plan, Windows: []quota.QuotaWindow{{ID: "five_hour", Scope: "standard", Capacity: &quota.WindowCapacity{Basis: quota.CapacityBasisCurrentWindow, SampleRequests: 10, Requests: 100, Tokens: 10000}}}, RawSignals: map[string]string{"dca_token": "synthetic-private-token"}}
			safe := SafeQuota(value)
			if safe.Plan == nil || safe.Plan.PlanType != plan.PlanType || safe.Plan.PlanLabel != plan.PlanLabel || safe.Plan.Tier != plan.Tier {
				t.Fatalf("subscription missing: %+v", safe)
			}
			if plan.IsSubscriptionActive == nil {
				if safe.Plan.IsSubscriptionActive != nil {
					t.Fatal("subscription activity was inferred")
				}
			} else if safe.Plan.IsSubscriptionActive == nil || *safe.Plan.IsSubscriptionActive != *plan.IsSubscriptionActive {
				t.Fatal("subscription activity was not preserved")
			}
			encoded, err := json.Marshal(safe)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(encoded), `"capacity":`) || strings.Contains(string(encoded), `"model_forecasts"`) {
				t.Fatalf("invalid agent quota projection: %s", encoded)
			}
			if strings.Contains(string(encoded), "synthetic-private-token") || strings.Contains(string(encoded), "raw_signals") {
				t.Fatalf("unsafe agent result: %s", encoded)
			}
		})
	}
	if SafeQuota(&quota.NormalizedQuota{}).Plan != nil {
		t.Fatal("fabricated plan for unobserved credential")
	}
}

func TestWarmupTaskSavePreviewAllowsPureDisableOfLegacyCopilotPremium(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	database, err := repository.Open(ctx, filepath.Join(t.TempDir(), "warmup.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	repo := repository.New(database)
	if err := repo.UpsertInstance(ctx, domain.CPAInstance{
		ID: "default", Name: "Fixture", BaseURL: "http://127.0.0.1:8317",
		ManagementKeyCiphertext: []byte{0}, ManagementKeyNonce: []byte{0}, Status: "unknown",
	}); err != nil {
		t.Fatal(err)
	}
	legacyTask := warmup.Task{
		ID:        "legacy-copilot-premium",
		Name:      "Legacy Copilot",
		Enabled:   true,
		Provider:  "copilot",
		AuthIndex: "exact-copilot",
		Account:   "copilot.json",
		Trigger:   warmup.Trigger{Kind: "window", Window: "copilot_premium"},
	}
	if err := repo.WriteWarmupTask(ctx, "default", legacyTask, 1000); err != nil {
		t.Fatal(err)
	}

	cipher, err := appcrypto.New(strings.Repeat("w", 32))
	if err != nil {
		t.Fatal(err)
	}
	svc := &Service{
		Repo:   repo,
		Cipher: cipher,
		NormalizeWarmupTask: func(in warmup.TaskInput) warmup.TaskInput {
			in.Provider = strings.ToLower(strings.TrimSpace(in.Provider))
			in.AuthIndex = strings.TrimSpace(in.AuthIndex)
			in.Account = strings.TrimSpace(in.Account)
			in.Trigger.Kind = strings.ToLower(strings.TrimSpace(in.Trigger.Kind))
			in.Trigger.Window = strings.TrimSpace(in.Trigger.Window)
			return in
		},
		SaveWarmupTask: func(context.Context, warmup.TaskSaveInput) (warmup.StateView, error) {
			return warmup.StateView{}, nil
		},
	}
	registry := capability.NewRegistry()
	if err := svc.registerQuotaMutate(registry); err != nil {
		t.Fatal(err)
	}
	executor := &capability.Executor{
		Registry:  registry,
		Store:     repository.AgentStore{Repo: repo, Cipher: cipher},
		Authorize: func(_ context.Context, id, _ string) bool { return id == "administrator" },
	}
	principal := capability.Principal{ID: "administrator", Adapter: "agent", IsAdmin: true}

	// 1. Pure disable (with explicit account or empty account matching auth_index) succeeds preview
	//    and shows the inherited Account label in Preview.Changes.
	for _, body := range []string{
		`{"action":"warmup_save","warmup_task":{"id":"legacy-copilot-premium","name":"","enabled":false,"provider":"copilot","auth_index":"exact-copilot","account":"copilot.json","model":"","trigger":{"kind":"window","window":"copilot_premium"}}}`,
		`{"action":"warmup_save","warmup_task":{"id":"legacy-copilot-premium","name":"","enabled":false,"provider":"copilot","auth_index":"exact-copilot","account":"","model":"","trigger":{"kind":"window","window":"copilot_premium"}}}`,
	} {
		res, err := executor.Invoke(ctx, principal, "quota_mutate", json.RawMessage(body), "")
		if err != nil || res.Status != "pending" || res.OperationID == "" {
			t.Fatalf("expected pure disable preview to produce pending confirmation, body=%s res=%+v err=%v", body, res, err)
		}
		op, err := executor.Get(ctx, principal, res.OperationID)
		if err != nil {
			t.Fatal(err)
		}
		changesRaw, _ := json.Marshal(op.Preview.Changes)
		if !strings.Contains(string(changesRaw), `"account":"copilot.json"`) {
			t.Fatalf("expected preview changes to carry stored account label, got %s", changesRaw)
		}
	}

	// 2. Create, re-enable, or retarget while disabled must be rejected at preview time with invalid_window.
	for _, tc := range []struct {
		name string
		body string
	}{
		{"create disabled copilot_premium", `{"action":"warmup_save","warmup_task":{"name":"","enabled":false,"provider":"copilot","auth_index":"exact-copilot","account":"copilot.json","model":"","trigger":{"kind":"window","window":"copilot_premium"}}}`},
		{"create plugin-window copilot task", `{"action":"warmup_save","warmup_task":{"name":"","enabled":true,"provider":"copilot","auth_index":"exact-copilot","account":"copilot.json","model":"","trigger":{"kind":"window","window":"ag_Copilot_premium"}}}`},
		{"re-enable legacy copilot_premium", `{"action":"warmup_save","warmup_task":{"id":"legacy-copilot-premium","name":"","enabled":true,"provider":"copilot","auth_index":"exact-copilot","account":"copilot.json","model":"","trigger":{"kind":"window","window":"copilot_premium"}}}`},
		{"retarget legacy copilot_premium while disabled", `{"action":"warmup_save","warmup_task":{"id":"legacy-copilot-premium","name":"","enabled":false,"provider":"copilot","auth_index":"exact-copilot","account":"other.json","model":"","trigger":{"kind":"window","window":"copilot_premium"}}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, err := executor.Invoke(ctx, principal, "quota_mutate", json.RawMessage(tc.body), "")
			if err != nil || res.Status != "error" || res.Code != "invalid_parameters" || res.Detail != "invalid_window" {
				t.Fatalf("expected invalid_parameters/invalid_window preview rejection for %s, got res=%+v err=%v", tc.name, res, err)
			}
		})
	}
}
