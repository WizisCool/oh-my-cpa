// Package operations owns business operations shared by console and capability adapters.
package operations

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/capability"
	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/gateway"
	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	appcrypto "github.com/oh-my-cpa/oh-my-cpa/internal/crypto"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
	"github.com/oh-my-cpa/oh-my-cpa/internal/warmup"
)

type Service struct {
	WarmupSettings       func(context.Context) (warmup.StateView, error)
	SaveWarmupTask       func(context.Context, warmup.TaskSaveInput) (warmup.StateView, error)
	DeleteWarmupTask     func(context.Context, string) (warmup.StateView, error)
	RunWarmupTask        func(context.Context, string) (warmup.RunResponse, error)
	TLSSkipVerify        bool
	Pricing              Pricing
	Repo                 *repository.Repository
	Cipher               *appcrypto.Cipher
	Client               func(context.Context) (*management.Client, error)
	Now                  func() time.Time
	Acquire              func(context.Context) error
	Release              func()
	Notify               func()
	SkipQuotaAutoPause   bool
	OnQuotaAutoPauseSync func(authIndex string, isDisabled bool, syncErr error)

	// ModelSquareProvenance reads the background cache for the current gateway, without the
	// connections that are switched off.
	ModelSquareProvenance func(string) ModelSquareDirectory
	// ClientAPIKeys optionally resolves configured client keys from an in-memory
	// projection before falling back to client.ClientAPIKeys.
	ClientAPIKeys func(context.Context, *management.Client) ([]string, error)
	// ListGatewayModels optionally deduplicates/caches CPA /v1/models reads per
	// (gateway, caller key).
	ListGatewayModels func(context.Context, *management.Client, string) ([]gateway.Model, error)

	// Existing normalized projections remain shared while HTTP adapters are narrowed.
	SaveProvider               func(context.Context, ProviderMutation, string, string) (ProviderMutationResult, error)
	DeleteProvider             func(context.Context, string, string) error
	RenameProvider             func(context.Context, string, string, string) error
	ListProviders              func(context.Context) ([]Provider, error)
	SetProviderStatus          func(context.Context, ProviderStatus, string) error
	Quotas                     func(context.Context) ([]Quota, error)
	ActOnQuota                 func(context.Context, CredentialTarget, string, string) error
	RefreshQuota               func(context.Context, string) (Quota, error)
	OAuthModelAliases          func(context.Context) (map[string][]OAuthModelAlias, string, error)
	NormalizeOAuthModelAliases func(string, []OAuthModelAlias) (string, []OAuthModelAlias, error)
	SetOAuthModelAliases       func(context.Context, string, []OAuthModelAlias, string) error
	OAuthExcludedModels        func(context.Context) (map[string][]string, string, error)
	NormalizeOAuthExclusions   func(string, []string) (string, []string, error)
	SetOAuthExcludedModels     func(context.Context, string, []string, string) error
	NormalizeCredentialFields  func(map[string]any) (map[string]any, error)
	NormalizeWarmupTask        func(warmup.TaskInput) warmup.TaskInput
	UpdateCredentialFields     func(context.Context, CredentialTarget, map[string]any, string) error
	ReadRouting                func(context.Context) (RoutingBoard, error)
	ApplyRouting               func(context.Context, NormalizedRoutingPlan) (RoutingOutcome, error)
	ReleaseSessionAffinity     func(context.Context, management.SessionAffinityReleaseSelector) (SessionAffinityReleaseOutcome, error)

	// Consolidated server-side analytics hooks wired from internal/api so Agent and MCP reuse
	// the console's exact rollup, trends, telemetry, quota forecast, balance, and live-routing engines.
	ReadOverview         func(context.Context, OverviewInput) (OverviewOutput, error)
	AnalyzeUsageAdvanced func(context.Context, UsageAnalyzeInput) (UsageAnalyzeOutput, error)
	AnalyzeQuotaAdvanced func(context.Context, QuotaAnalyzeInput) (QuotaAnalyzeOutput, error)
	ReadLiveRouting      func(context.Context) (LiveRoutingSnapshot, error)
	ReadProviderBalances func(context.Context) ([]ProviderBalanceSummary, error)
}
type Empty struct{}
type Done struct {
	IsUpdated bool `json:"is_updated"`
}

// invalidParameters is a refusal the caller can correct. The code stays the stable
// invalid_parameters; the detail names what to change, so an agent can repair its own
// call instead of guessing which field was wrong.
type invalidParameters struct{ detail string }

func (e invalidParameters) Error() string         { return "invalid_parameters" }
func (e invalidParameters) FailureDetail() string { return e.detail }

func (s *Service) Revision(value any) string { return s.revision(value) }
func (s *Service) revision(value any) string {
	raw, _ := json.Marshal(value)
	digest, _ := s.Cipher.Fingerprint("capability-revision", string(raw))
	return digest
}
func (s *Service) checkRevision(value any, expected string) error {
	if expected != "" && s.revision(value) != expected {
		return errors.New("resource_conflict")
	}
	return nil
}
func (s *Service) now() time.Time {
	if s != nil && s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) lock(ctx context.Context) (func(), error) {
	if s.Acquire == nil {
		return func() {}, nil
	}
	if err := s.Acquire(ctx); err != nil {
		return nil, err
	}
	return s.Release, nil
}
func Meta(name, description, permission, risk string) capability.Metadata {
	return capability.Metadata{Name: name, Description: description, Version: 1, Permission: permission, Risk: risk, Adapters: []string{"agent", "mcp"}}
}
func read[I, O any](registry *capability.Registry, name, description string, handler func(context.Context, I) (O, error)) error {
	return capability.Register(registry, Meta(name, description, "read", "low"), nil, func(ctx context.Context, input I, _, _ string) (O, error) { return handler(ctx, input) })
}
func (s *Service) Register(registry *capability.Registry) error {
	registrations := []func(*capability.Registry) error{
		s.registerOverview,
		s.registerUsageAnalytics,
		s.registerQuotaAnalytics,
		s.registerInventory,
		s.registerRoutingCapabilities,
		s.registerPricingCapabilities,
		s.registerSettingsUpdate,
		s.registerCredentialsMutate,
		s.registerHumanHandoffs,
		s.registerResourceDelete,
		s.registerDatabase,
	}
	for _, register := range registrations {
		if err := register(registry); err != nil {
			return err
		}
	}
	return nil
}
func safeLabel(value string) string {
	value = strings.TrimSpace(value)
	if len(value) > 256 {
		value = value[:256]
	}
	return value
}
func queryContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, 10*time.Second)
}
