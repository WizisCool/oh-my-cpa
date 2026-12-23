package operations

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/capability"
	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	appcrypto "github.com/oh-my-cpa/oh-my-cpa/internal/crypto"
	"github.com/oh-my-cpa/oh-my-cpa/internal/domain"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
	"github.com/oh-my-cpa/oh-my-cpa/internal/warmup"
)

func TestAuditRoutingBoardDetectsStructuralAnomalies(t *testing.T) {
	t.Parallel()
	w3 := int64(3)
	board := RoutingBoard{
		Settings: management.RoutingSettings{Strategy: "fill-first"},
		Members: []RoutingMember{
			{Key: "p1", ID: "p1", Name: "Primary", Priority: 10, Weights: []RoutingWeight{{Weight: &w3}}, IsDisabled: false},
			{Key: "p2", ID: "p2", Name: "Fallback", Priority: 1, IsDisabled: false},
			{Key: "p3", ID: "p3", Name: "Disabled", Priority: 10, IsDisabled: true},
		},
	}
	cooldowns := []LiveCooldown{{AuthIndex: "p1", Provider: "codex", StatusCode: 429, QuotaExceeded: true}}
	findings := AuditRoutingBoard(board, cooldowns)
	codes := map[string]bool{}
	for _, f := range findings {
		codes[f.Code] = true
	}
	if !codes["weights_ignored_under_strategy"] {
		t.Fatalf("expected weights_ignored_under_strategy, got %+v", findings)
	}
	if !codes["top_tier_unhealthy"] {
		t.Fatalf("expected top_tier_unhealthy, got %+v", findings)
	}
	if !codes["shadowed_tier"] {
		t.Fatalf("expected shadowed_tier, got %+v", findings)
	}
}

func TestResolveUsageWindowCalendarPresets(t *testing.T) {
	t.Parallel()
	shanghai, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	// Anchor at 2026-04-15 14:30:00 +08:00
	anchor := time.Date(2026, 4, 15, 14, 30, 0, 0, shanghai)
	ctx := capability.WithAnchor(context.Background(), anchor.UnixMilli())

	fromMS, toMS, err := ResolveUsageWindow(ctx, "today", 0, 0, shanghai)
	if err != nil {
		t.Fatal(err)
	}
	wantStart := time.Date(2026, 4, 15, 0, 0, 0, 0, shanghai).UnixMilli()
	if fromMS != wantStart || toMS != anchor.UnixMilli() {
		t.Fatalf("today window = [%d, %d), want [%d, %d)", fromMS, toMS, wantStart, anchor.UnixMilli())
	}

	fromMS, toMS, err = ResolveUsageWindow(ctx, "yesterday", 0, 0, shanghai)
	if err != nil {
		t.Fatal(err)
	}
	wantYest := time.Date(2026, 4, 14, 0, 0, 0, 0, shanghai).UnixMilli()
	if fromMS != wantYest || toMS != wantStart {
		t.Fatalf("yesterday window = [%d, %d), want [%d, %d)", fromMS, toMS, wantYest, wantStart)
	}

	if _, _, err := ResolveUsageWindow(ctx, "not_a_preset", 0, 0, shanghai); err == nil {
		t.Fatal("accepted unknown preset")
	}
}

func TestInventoryReadPaginationAndFilter(t *testing.T) {
	t.Parallel()
	providers := make([]Provider, 0, 120)
	for i := 0; i < 120; i++ {
		providers = append(providers, Provider{
			ID:     "openai-" + string(rune('a'+(i%26))) + "-" + time.Duration(i).String(),
			Family: "openai",
			Name:   "Provider",
		})
	}
	svc := &Service{
		ListProviders: func(context.Context) ([]Provider, error) { return providers, nil },
	}
	reg := capability.NewRegistry()
	if err := svc.registerInventory(reg); err != nil {
		t.Fatal(err)
	}
	def, err := reg.Lookup("inventory_read", capability.Principal{Adapter: "mcp", IsAdmin: true})
	if err != nil {
		t.Fatal(err)
	}
	res, err := def.Execute(context.Background(), json.RawMessage(`{"resource":"providers","limit":30,"offset":0}`), "", "")
	if err != nil {
		t.Fatalf("inventory_read (>100 items must paginate, not crash): %v", err)
	}
	out, ok := res.(InventoryOutput)
	if !ok {
		t.Fatalf("expected InventoryOutput, got %T", res)
	}
	if out.Total != 120 || len(out.Providers) != 30 || !out.HasMore || out.NextOffset != 30 {
		t.Fatalf("unexpected page: total=%d len=%d hasMore=%v next=%d", out.Total, len(out.Providers), out.HasMore, out.NextOffset)
	}
}

func TestQuotaMutateHasInvalidatesAndRealWarmupRevision(t *testing.T) {
	t.Parallel()
	db, err := repository.Open(context.Background(), filepath.Join(t.TempDir(), "warmup.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	repo := repository.New(db)
	if err := repo.UpsertInstance(context.Background(), domain.CPAInstance{
		ID: "default", Name: "Default", BaseURL: "http://127.0.0.1:8317",
		ManagementKeyCiphertext: []byte{0}, ManagementKeyNonce: []byte{0}, Status: "unknown",
	}); err != nil {
		t.Fatal(err)
	}
	cipher, err := appcrypto.New("01234567890123456789012345678901")
	if err != nil {
		t.Fatal(err)
	}
	storedTask := warmup.Task{
		ID: "t1", Name: "Morning", AuthIndex: "a1", Model: "gpt-5", Provider: "codex",
		Account: "acct.json", Enabled: true, Trigger: warmup.Trigger{Kind: "window", Window: "primary"},
	}
	if err := repo.WriteWarmupTask(context.Background(), "default", storedTask, 1000); err != nil {
		t.Fatal(err)
	}
	svc := &Service{
		Repo:                repo,
		Cipher:              cipher,
		NormalizeWarmupTask: func(in warmup.TaskInput) warmup.TaskInput { return in },
		SaveWarmupTask: func(_ context.Context, input warmup.TaskSaveInput) (warmup.StateView, error) {
			return warmup.StateView{Tasks: []warmup.Task{storedTask}}, nil
		},
	}
	reg := capability.NewRegistry()
	if err := svc.registerQuotaMutate(reg); err != nil {
		t.Fatal(err)
	}
	def, err := reg.Lookup("quota_mutate", capability.Principal{Adapter: "mcp", IsAdmin: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(def.Invalidates) == 0 {
		t.Fatal("quota_mutate must declare Invalidates")
	}
	args := json.RawMessage(`{"action":"warmup_save","warmup_task":{"id":"t1","name":"Evening","auth_index":"a1","account":"acct.json","provider":"codex","model":"gpt-5","enabled":true,"trigger":{"kind":"window","window":"primary"}}}`)
	preview, err := def.Prepare(context.Background(), args)
	if err != nil || preview.Revision == "" || preview.Revision == "create" {
		t.Fatalf("prepare: %+v %v", preview, err)
	}
	if _, err := def.Execute(context.Background(), args, "stale-revision", ""); err == nil || err.Error() != "resource_conflict" {
		t.Fatalf("stale warmup revision accepted: %v", err)
	}
	if _, err := def.Execute(context.Background(), args, preview.Revision, ""); err != nil {
		t.Fatalf("valid warmup revision rejected: %v", err)
	}
}

func TestQuotaMutatePreviewUsesNormalizedRedeemAction(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v8/management/config/config-version" {
			fmt.Fprint(w, "8")
			return
		}
		fmt.Fprint(w, `{"files":[{"name":"codex-a.json","auth_index":"idx-1","provider":"codex"}]}`)
	}))
	defer server.Close()
	client, err := management.NewClient(server.URL, "synthetic-management", time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	cipher, err := appcrypto.New("01234567890123456789012345678901")
	if err != nil {
		t.Fatal(err)
	}
	svc := &Service{
		Cipher: cipher,
		Client: func(context.Context) (*management.Client, error) { return client, nil },
	}
	reg := capability.NewRegistry()
	if err := svc.Register(reg); err != nil {
		t.Fatal(err)
	}
	for _, adapter := range []string{"agent", "mcp"} {
		def, err := reg.Lookup("quota_mutate", capability.Principal{Adapter: adapter, IsAdmin: true})
		if err != nil {
			t.Fatalf("Service.Register must expose quota_mutate for %s: %v", adapter, err)
		}
		for _, rawAction := range []string{"REDEEM_CREDIT", " redeem_credit "} {
			args, _ := json.Marshal(QuotaMutateInput{
				Action:     rawAction,
				Credential: &CredentialTarget{Name: "codex-a.json", AuthIndex: "idx-1"},
			})
			preview, err := def.Prepare(context.Background(), args)
			if err != nil {
				t.Fatalf("prepare %q: %v", rawAction, err)
			}
			changes, ok := preview.Changes.(map[string]any)
			if !ok || changes["action"] != "redeem" {
				t.Fatalf("preview for %q = %#v, want action=redeem", rawAction, preview.Changes)
			}
		}
	}
}

func TestTrimInventoryPayloadRecomputesNextOffset(t *testing.T) {
	t.Parallel()
	pad := string(make([]byte, 1400))
	makeProviders := func(n int) []Provider {
		out := make([]Provider, n)
		for i := range out {
			out[i] = Provider{ID: pad, Family: "openai", Name: "Provider"}
		}
		return out
	}

	// Untrimmed payload keeps original pagination metadata.
	small := InventoryOutput{Resource: "providers", Total: 40, Providers: []Provider{{ID: "p1"}}, HasMore: true, NextOffset: 11}
	gotSmall := trimInventoryPayload(small, 10)
	if !gotSmall.HasMore || gotSmall.NextOffset != 11 {
		t.Fatalf("untrimmed continuation changed: %+v", gotSmall)
	}

	// Oversized middle page recomputes NextOffset relative to offset.
	mid := InventoryOutput{Resource: "providers", Total: 100, Providers: makeProviders(30), HasMore: true, NextOffset: 40}
	gotMid := trimInventoryPayload(mid, 10)
	if len(gotMid.Providers) >= 30 || !gotMid.HasMore || gotMid.NextOffset != 10+len(gotMid.Providers) {
		t.Fatalf("mid-page trim continuation wrong: len=%d hasMore=%v next=%d", len(gotMid.Providers), gotMid.HasMore, gotMid.NextOffset)
	}

	// Oversized final page sets HasMore=true and non-zero NextOffset.
	last := InventoryOutput{Resource: "providers", Total: 50, Providers: makeProviders(30), HasMore: false, NextOffset: 0}
	gotLast := trimInventoryPayload(last, 20)
	if len(gotLast.Providers) >= 30 || !gotLast.HasMore || gotLast.NextOffset != 20+len(gotLast.Providers) {
		t.Fatalf("final-page trim continuation wrong: len=%d hasMore=%v next=%d", len(gotLast.Providers), gotLast.HasMore, gotLast.NextOffset)
	}
}

func TestInventoryClientKeysUsesSecurityMaskSecret(t *testing.T) {
	t.Parallel()
	cipher, err := appcrypto.New("01234567890123456789012345678901")
	if err != nil {
		t.Fatal(err)
	}
	db, err := repository.Open(context.Background(), filepath.Join(t.TempDir(), "keys.db"), repository.WithCipher(cipher))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	repo := repository.New(db)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v8/management/config/config-version" {
			fmt.Fprint(w, "8")
			return
		}
		fmt.Fprint(w, `{"access":{"api-keys":["short10key","omc-client-0123456789abcdef"]}}`)
	}))
	defer server.Close()
	client, err := management.NewClient(server.URL, "synthetic-management", time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	svc := &Service{
		Repo:   repo,
		Cipher: cipher,
		Client: func(context.Context) (*management.Client, error) { return client, nil },
	}
	reg := capability.NewRegistry()
	if err := svc.registerInventory(reg); err != nil {
		t.Fatal(err)
	}
	def, err := reg.Lookup("inventory_read", capability.Principal{Adapter: "mcp", IsAdmin: true})
	if err != nil {
		t.Fatal(err)
	}
	res, err := def.Execute(context.Background(), json.RawMessage(`{"resource":"client_keys"}`), "", "")
	if err != nil {
		t.Fatalf("inventory_read client_keys: %v", err)
	}
	out := res.(InventoryOutput)
	if len(out.Keys) != 2 {
		t.Fatalf("keys = %d, want 2", len(out.Keys))
	}
	// Keys shorter than 12 runes must be completely masked without leaking prefix/suffix.
	if out.Keys[0].Mask != "••••••••" {
		t.Fatalf("short 10-rune key mask = %q, want fully masked ••••••••", out.Keys[0].Mask)
	}
	if out.Keys[1].Mask == "omc-client-0123456789abcdef" || out.Keys[1].Mask == "omc-...cdef" {
		t.Fatalf("long key mask did not use security.MaskSecret: %q", out.Keys[1].Mask)
	}
}
