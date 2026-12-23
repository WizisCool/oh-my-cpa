package operations

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/oh-my-cpa/oh-my-cpa/internal/capability"
	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/pricing"
	"github.com/oh-my-cpa/oh-my-cpa/internal/quota"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
	"github.com/oh-my-cpa/oh-my-cpa/internal/warmup"
)

// ── 7. omc_settings_update (write / low) ─────────────────────────────────────

type SettingsUpdateInput struct {
	Setting string `json:"setting" jsonschema:"timezone, tps_calculation, quota_auto_refresh, client_key_alias, provider_display_name, custom_icon_create, custom_icon_update"`

	// timezone
	Timezone *string `json:"timezone,omitempty" jsonschema:"IANA timezone; empty restores server default"`
	// tps_calculation
	TPSMode repository.TpsCalculationMode `json:"tps_mode,omitempty" jsonschema:"exclude_ttft or include_ttft"`
	// quota_auto_refresh
	IntervalMinutes *int  `json:"interval_minutes,omitempty" jsonschema:"0 = off, or 5-1440"`
	RefreshOnReset  *bool `json:"refresh_on_reset,omitempty"`
	// client_key_alias
	Fingerprint string `json:"fingerprint,omitempty"`
	Alias       string `json:"alias,omitempty"`
	Version     int64  `json:"version,omitempty"`
	// provider_display_name / custom_icon_update
	ID       string  `json:"id,omitempty"`
	Revision string  `json:"revision,omitempty"`
	Name     *string `json:"name,omitempty"`
	Data     *string `json:"data,omitempty" jsonschema:"Static image Base64 or data URL (<=32 KiB)"`
}

type SettingsUpdateOutput struct {
	Setting          string                     `json:"setting"`
	IsUpdated        bool                       `json:"is_updated"`
	Timezone         *repository.TimezoneInfo   `json:"timezone,omitempty"`
	TPSMode          string                     `json:"tps_mode,omitempty"`
	QuotaAutoRefresh *quota.AutoRefreshSettings `json:"quota_auto_refresh,omitempty"`
	ClientKeyAlias   *repository.ClientKeyAlias `json:"client_key_alias,omitempty"`
	CustomIcon       *repository.CustomIcon     `json:"custom_icon,omitempty"`
}

func (s *Service) registerSettingsUpdate(registry *capability.Registry) error {
	metadata := Meta("omc_settings_update", "Update a reversible OMC display or policy setting: timezone, tps_calculation, quota_auto_refresh, client_key_alias, provider_display_name, custom_icon_create, or custom_icon_update.", "write", "low")
	metadata.Invalidates = []string{"preferences", "timezone", "providers", "management-providers", "client-key-aliases", "management-client-keys", "custom-icons"}
	return capability.Register(registry, metadata, nil, func(ctx context.Context, input SettingsUpdateInput, _, _ string) (SettingsUpdateOutput, error) {
		switch strings.ToLower(strings.TrimSpace(input.Setting)) {
		case "timezone":
			if input.Timezone == nil {
				return SettingsUpdateOutput{}, invalidParameters{"timezone is required"}
			}
			raw, _ := json.Marshal(*input.Timezone)
			if err := s.Repo.PutPreference(ctx, repository.PreferenceTimezone, string(raw)); err != nil {
				return SettingsUpdateOutput{}, err
			}
			info, err := s.Repo.ReadTimezone(ctx)
			return SettingsUpdateOutput{Setting: "timezone", IsUpdated: err == nil, Timezone: &info}, err

		case "tps_calculation":
			if input.TPSMode != repository.TpsExcludeTTFT && input.TPSMode != repository.TpsIncludeTTFT {
				return SettingsUpdateOutput{}, invalidParameters{"tps_mode must be exclude_ttft or include_ttft"}
			}
			raw, _ := json.Marshal(input.TPSMode)
			if err := s.Repo.PutPreference(ctx, repository.PreferenceTpsCalculationMode, string(raw)); err != nil {
				return SettingsUpdateOutput{}, err
			}
			return SettingsUpdateOutput{Setting: "tps_calculation", IsUpdated: true, TPSMode: string(input.TPSMode)}, nil

		case "quota_auto_refresh":
			if input.IntervalMinutes == nil || input.RefreshOnReset == nil {
				return SettingsUpdateOutput{}, invalidParameters{"interval_minutes and refresh_on_reset are required"}
			}
			settings := quota.AutoRefreshSettings{IntervalMinutes: *input.IntervalMinutes, IsRefreshOnResetEnabled: *input.RefreshOnReset}
			if settings.Validate() != nil {
				return SettingsUpdateOutput{}, invalidParameters{"interval_minutes must be 0 or 5-1440"}
			}
			raw, _ := json.Marshal(settings)
			if err := s.Repo.PutPreference(ctx, repository.PreferenceQuotaAutoRefresh, string(raw)); err != nil {
				return SettingsUpdateOutput{}, err
			}
			return SettingsUpdateOutput{Setting: "quota_auto_refresh", IsUpdated: true, QuotaAutoRefresh: &settings}, nil

		case "client_key_alias":
			if strings.TrimSpace(input.Fingerprint) == "" {
				return SettingsUpdateOutput{}, invalidParameters{"fingerprint is required"}
			}
			updated, err := s.Repo.SetClientKeyAlias(ctx, "default", input.Fingerprint, input.Alias, input.Version)
			return SettingsUpdateOutput{Setting: "client_key_alias", IsUpdated: err == nil, ClientKeyAlias: &updated}, err

		case "provider_display_name":
			if s.RenameProvider == nil {
				return SettingsUpdateOutput{}, errors.New("capability_unavailable")
			}
			if input.ID == "" || input.Revision == "" || input.Name == nil || strings.TrimSpace(*input.Name) == "" || len(*input.Name) > 256 {
				return SettingsUpdateOutput{}, invalidParameters{"id, revision and non-empty name are required"}
			}
			err := s.RenameProvider(ctx, input.ID, *input.Name, input.Revision)
			return SettingsUpdateOutput{Setting: "provider_display_name", IsUpdated: err == nil}, err

		case "custom_icon_create":
			if input.Name == nil || input.Data == nil {
				return SettingsUpdateOutput{}, invalidParameters{"name and data are required"}
			}
			icon, err := s.Repo.CreateCustomIcon(ctx, *input.Name, *input.Data)
			return SettingsUpdateOutput{Setting: "custom_icon_create", IsUpdated: err == nil, CustomIcon: &icon}, err

		case "custom_icon_update":
			if input.ID == "" {
				return SettingsUpdateOutput{}, invalidParameters{"id is required"}
			}
			icon, err := s.Repo.UpdateCustomIcon(ctx, input.ID, input.Name, input.Data)
			return SettingsUpdateOutput{Setting: "custom_icon_update", IsUpdated: err == nil, CustomIcon: &icon}, err

		default:
			return SettingsUpdateOutput{}, invalidParameters{"unsupported setting: " + input.Setting}
		}
	})
}

// ── 8. quota_refresh (write / low, batch 1-5) ────────────────────────────────

type QuotaRefreshInput struct {
	AuthIndex   string   `json:"auth_index,omitempty" jsonschema:"Single credential auth_index to refresh"`
	AuthIndexes []string `json:"auth_indexes,omitempty" jsonschema:"1-5 credential auth_indexes to refresh"`
}

type QuotaRefreshItem struct {
	AuthIndex string `json:"auth_index"`
	Status    string `json:"status"`
	Code      string `json:"code,omitempty"`
	Quota     *Quota `json:"quota,omitempty"`
}

type QuotaRefreshOutput struct {
	Items []QuotaRefreshItem `json:"items"`
}

func (s *Service) registerQuotaRefresh(registry *capability.Registry) error {
	metadata := Meta("quota_refresh", "Refresh upstream quota observations for 1 to 5 credentials (does not reset or spend credits; 30s per-credential cooldown applies).", "write", "low")
	metadata.Invalidates = []string{"management-quota"}
	return capability.Register(registry, metadata, nil, func(ctx context.Context, input QuotaRefreshInput, _, _ string) (QuotaRefreshOutput, error) {
		if s.RefreshQuota == nil {
			return QuotaRefreshOutput{}, errors.New("capability_unavailable")
		}
		targets := make([]string, 0, len(input.AuthIndexes)+1)
		seen := map[string]bool{}
		add := func(id string) {
			id = strings.TrimSpace(id)
			if id != "" && !seen[id] {
				seen[id] = true
				targets = append(targets, id)
			}
		}
		add(input.AuthIndex)
		for _, id := range input.AuthIndexes {
			add(id)
		}
		if len(targets) == 0 || len(targets) > 5 {
			return QuotaRefreshOutput{}, invalidParameters{"provide 1 to 5 unique auth_indexes"}
		}
		items := make([]QuotaRefreshItem, 0, len(targets))
		for _, id := range targets {
			q, err := s.RefreshQuota(ctx, id)
			if err != nil {
				items = append(items, QuotaRefreshItem{AuthIndex: id, Status: "error", Code: capability.ErrorCode(err)})
				continue
			}
			qCopy := q
			items = append(items, QuotaRefreshItem{AuthIndex: id, Status: "success", Quota: &qCopy})
		}
		return QuotaRefreshOutput{Items: items}, nil
	})
}

// ── 9. routing_mutate (write / high) ─────────────────────────────────────────

type ConfigScalarInput struct {
	Key   string `json:"key" jsonschema:"request_retry, max_retry_interval, max_retry_credentials, routing_strategy, or force_model_prefix"`
	Value any    `json:"value"`
}

type RoutingMutateInput struct {
	Action  string                       `json:"action" jsonschema:"apply_plan, set_config_scalar, or release_session_affinity"`
	Plan    *RoutingPlan                 `json:"plan,omitempty" jsonschema:"For apply_plan: routing plan quoting board revision"`
	Scalar  *ConfigScalarInput           `json:"scalar,omitempty" jsonschema:"For set_config_scalar"`
	Release *SessionAffinityReleaseInput `json:"release,omitempty" jsonschema:"For release_session_affinity"`
}

type RoutingMutateOutput struct {
	Action  string                         `json:"action"`
	Done    bool                           `json:"is_updated"`
	Routing *RoutingOutcome                `json:"routing,omitempty"`
	Release *SessionAffinityReleaseOutcome `json:"release,omitempty"`
}

func (s *Service) registerRoutingMutate(registry *capability.Registry) error {
	metadata := Meta("routing_mutate", "Apply an approval-gated CPA routing change: apply_plan (priorities, weights, routing settings against board revision), set_config_scalar (allowlisted retry/routing/prefix scalar), or release_session_affinity.", "write", "high")
	metadata.Invalidates = []string{"management-routing", "management-config", "management-config-source", "management-providers", "management-auth-files", "providers"}
	return capability.Register(registry, metadata, func(ctx context.Context, input RoutingMutateInput) (capability.Preview, error) {
		switch strings.ToLower(strings.TrimSpace(input.Action)) {
		case "apply_plan":
			if input.Plan == nil {
				return capability.Preview{}, invalidParameters{"plan is required for apply_plan"}
			}
			plan, err := NormalizeRoutingPlan(*input.Plan)
			if err != nil {
				return capability.Preview{}, err
			}
			if s.ReadRouting == nil {
				return capability.Preview{}, errors.New("capability_unavailable")
			}
			board, err := s.ReadRouting(ctx)
			if err != nil {
				return capability.Preview{}, err
			}
			if board.Revision != plan.Revision {
				return capability.Preview{}, ErrRoutingConflict
			}
			changes, err := previewRoutingPlan(board, plan)
			if err != nil {
				return capability.Preview{}, err
			}
			return capability.Preview{Target: "routing", Revision: board.Revision, Changes: map[string]any{"action": "apply_plan", "changes": changes}}, nil

		case "set_config_scalar":
			if input.Scalar == nil {
				return capability.Preview{}, invalidParameters{"scalar is required for set_config_scalar"}
			}
			if !AGENT_CONFIG_KEYS[input.Scalar.Key] {
				return capability.Preview{}, errors.New("capability_forbidden")
			}
			if _, err := ValidateScalarValue(input.Scalar.Key, input.Scalar.Value); err != nil {
				return capability.Preview{}, invalidParameters{"invalid scalar value for " + input.Scalar.Key}
			}
			current, err := s.ReadConfig(ctx, Empty{})
			if err != nil {
				return capability.Preview{}, err
			}
			return capability.Preview{
				Target:   input.Scalar.Key,
				Revision: current.Revision,
				Changes:  map[string]any{"action": "set_config_scalar", "key": input.Scalar.Key, "before": current.Values[input.Scalar.Key], "after": input.Scalar.Value},
			}, nil

		case "release_session_affinity":
			if input.Release == nil {
				return capability.Preview{}, invalidParameters{"release selector is required"}
			}
			selector, err := NormalizeSessionAffinityRelease(*input.Release)
			if err != nil {
				return capability.Preview{}, err
			}
			if s.ReleaseSessionAffinity == nil {
				return capability.Preview{}, errors.New("capability_unavailable")
			}
			target := "credential:" + selector.AuthIndex
			if selector.SessionID != "" {
				target = "session:" + safeLabel(selector.SessionID)
			} else if selector.AuthIndex == "" {
				target = "credential:" + safeLabel(selector.Name)
			}
			return capability.Preview{Target: target, Changes: map[string]any{"action": "release_session_affinity", "selector": selector}}, nil

		default:
			return capability.Preview{}, invalidParameters{"action must be apply_plan, set_config_scalar, or release_session_affinity"}
		}
	}, func(ctx context.Context, input RoutingMutateInput, revision, _ string) (RoutingMutateOutput, error) {
		switch strings.ToLower(strings.TrimSpace(input.Action)) {
		case "apply_plan":
			if input.Plan == nil || s.ApplyRouting == nil {
				return RoutingMutateOutput{}, errors.New("capability_unavailable")
			}
			planInput := *input.Plan
			planInput.Revision = revision
			plan, err := NormalizeRoutingPlan(planInput)
			if err != nil {
				return RoutingMutateOutput{}, err
			}
			outcome, err := s.ApplyRouting(ctx, plan)
			return RoutingMutateOutput{Action: "apply_plan", Done: err == nil && outcome.IsComplete, Routing: &outcome}, err

		case "set_config_scalar":
			if input.Scalar == nil || !AGENT_CONFIG_KEYS[input.Scalar.Key] {
				return RoutingMutateOutput{}, errors.New("capability_forbidden")
			}
			err := s.SetScalar(ctx, input.Scalar.Key, input.Scalar.Value, revision)
			return RoutingMutateOutput{Action: "set_config_scalar", Done: err == nil}, err

		case "release_session_affinity":
			if input.Release == nil || s.ReleaseSessionAffinity == nil {
				return RoutingMutateOutput{}, errors.New("capability_unavailable")
			}
			selector, err := NormalizeSessionAffinityRelease(*input.Release)
			if err != nil {
				return RoutingMutateOutput{}, err
			}
			outcome, err := s.ReleaseSessionAffinity(ctx, selector)
			return RoutingMutateOutput{Action: "release_session_affinity", Done: err == nil, Release: &outcome}, err

		default:
			return RoutingMutateOutput{}, invalidParameters{"unsupported action"}
		}
	})
}

// ── 10. credentials_mutate (write / high) ────────────────────────────────────

type CredentialsMutateInput struct {
	Action string `json:"action" jsonschema:"provider_set_status, provider_update, oauth_set_status, oauth_refresh, oauth_set_fields, oauth_set_aliases, oauth_set_exclusions"`

	// Provider actions
	ID             string            `json:"id,omitempty" jsonschema:"Provider id for provider_* actions"`
	IsDisabled     *bool             `json:"is_disabled,omitempty" jsonschema:"Target disabled state for *_set_status"`
	ProviderUpdate *ProviderMutation `json:"provider_update,omitempty" jsonschema:"Payload for provider_update"`

	// OAuth credential actions
	Name      string         `json:"name,omitempty" jsonschema:"OAuth credential file name"`
	AuthIndex string         `json:"auth_index,omitempty" jsonschema:"OAuth credential auth_index"`
	Fields    map[string]any `json:"fields,omitempty" jsonschema:"Allowlisted routing/policy fields for oauth_set_fields (no headers/proxy_url)"`

	// Provider-wide OAuth policy actions
	Provider string            `json:"provider,omitempty" jsonschema:"OAuth provider family for oauth_set_aliases / oauth_set_exclusions"`
	Aliases  []OAuthModelAlias `json:"aliases,omitempty"`
	Models   []string          `json:"models,omitempty"`
}

func (s *Service) registerCredentialsMutate(registry *capability.Registry) error {
	metadata := Meta("credentials_mutate", "Approval-gated edits to API providers or OAuth credentials (no raw secrets/headers/proxy URLs): provider_set_status, provider_update, oauth_set_status, oauth_refresh, oauth_set_fields, oauth_set_aliases, oauth_set_exclusions.", "write", "high")
	metadata.Invalidates = []string{"providers", "management-providers", "management-auth-files", "management-quota", "management-oauth-model-aliases", "management-oauth-excluded-models", "model-square", "pricing"}
	return capability.Register(registry, metadata, func(ctx context.Context, input CredentialsMutateInput) (capability.Preview, error) {
		switch strings.ToLower(strings.TrimSpace(input.Action)) {
		case "provider_set_status":
			if input.ID == "" || input.IsDisabled == nil {
				return capability.Preview{}, invalidParameters{"id and is_disabled are required"}
			}
			current, err := s.FindProvider(ctx, input.ID)
			if err != nil {
				return capability.Preview{}, err
			}
			return capability.Preview{
				Target:   input.ID,
				Revision: current.Revision,
				Changes:  map[string]any{"action": "provider_set_status", "provider": current.Name, "before": current.IsDisabled, "after": *input.IsDisabled, "is_disabled": *input.IsDisabled},
			}, nil

		case "provider_update":
			if input.ProviderUpdate == nil {
				return capability.Preview{}, invalidParameters{"provider_update payload is required"}
			}
			update := *input.ProviderUpdate
			if update.ID == "" {
				update.ID = input.ID
			}
			if err := update.Validate(false); err != nil {
				return capability.Preview{}, err
			}
			current, err := s.FindProvider(ctx, update.ID)
			if err != nil {
				return capability.Preview{}, err
			}
			if !update.openapiApplicable(current.Family) {
				return capability.Preview{}, invalidParameters{"openapi fields apply only to vertex providers"}
			}
			return capability.Preview{
				Target:   update.ID,
				Revision: current.Revision,
				Changes:  map[string]any{"action": "provider_update", "changes": update, "reuses_existing_credentials": update.BaseURL != nil, "current_provider": current},
			}, nil

		case "oauth_set_status":
			if input.Name == "" || input.AuthIndex == "" || input.IsDisabled == nil {
				return capability.Preview{}, invalidParameters{"name, auth_index and is_disabled are required"}
			}
			file, err := s.authFile(ctx, CredentialTarget{Name: input.Name, AuthIndex: input.AuthIndex})
			if err != nil {
				return capability.Preview{}, err
			}
			return capability.Preview{
				Target:   input.Name,
				Revision: s.revision(file),
				Changes:  map[string]any{"action": "oauth_set_status", "name": input.Name, "auth_index": input.AuthIndex, "before": file.Disabled, "after": *input.IsDisabled, "is_disabled": *input.IsDisabled},
			}, nil

		case "oauth_refresh":
			if input.Name == "" || input.AuthIndex == "" {
				return capability.Preview{}, invalidParameters{"name and auth_index are required"}
			}
			target := CredentialTarget{Name: input.Name, AuthIndex: input.AuthIndex}
			return s.credentialPreview(ctx, target, map[string]any{"action": "oauth_refresh", "name": target.Name, "auth_index": target.AuthIndex})

		case "oauth_set_fields":
			if input.Name == "" || input.AuthIndex == "" {
				return capability.Preview{}, invalidParameters{"name and auth_index are required"}
			}
			fields, err := s.normalizeAgentCredentialFields(input.Fields)
			if err != nil {
				return capability.Preview{}, err
			}
			target := CredentialTarget{Name: input.Name, AuthIndex: input.AuthIndex}
			file, err := s.authFile(ctx, target)
			if err != nil {
				return capability.Preview{}, err
			}
			if !management.CredentialPolicyFieldsApplicable(file, fields) || (hasVertexOpenAPIField(fields) && !file.IsVertexServiceAccount()) {
				return capability.Preview{}, invalidParameters{"one or more fields do not apply to this credential"}
			}
			return capability.Preview{Target: target.Name, Revision: s.revision(file), Changes: map[string]any{"action": "oauth_set_fields", "credential": target, "fields": fields}}, nil

		case "oauth_set_aliases":
			if s.NormalizeOAuthModelAliases == nil || s.OAuthModelAliases == nil {
				return capability.Preview{}, errors.New("capability_unavailable")
			}
			provider, aliases, err := s.NormalizeOAuthModelAliases(input.Provider, input.Aliases)
			if err != nil {
				return capability.Preview{}, invalidParameters{"invalid provider or aliases"}
			}
			view, revision, err := s.OAuthModelAliases(ctx)
			if err != nil {
				return capability.Preview{}, err
			}
			before := view[provider]
			if before == nil {
				before = []OAuthModelAlias{}
			}
			return capability.Preview{Target: provider, Revision: revision, Changes: map[string]any{"action": "oauth_set_aliases", "provider": provider, "before": before, "after": aliases}}, nil

		case "oauth_set_exclusions":
			if s.NormalizeOAuthExclusions == nil || s.OAuthExcludedModels == nil {
				return capability.Preview{}, errors.New("capability_unavailable")
			}
			provider, rules, err := s.NormalizeOAuthExclusions(input.Provider, input.Models)
			if err != nil {
				return capability.Preview{}, invalidParameters{"invalid provider or exclusion rules"}
			}
			view, revision, err := s.OAuthExcludedModels(ctx)
			if err != nil {
				return capability.Preview{}, err
			}
			before := view[provider]
			if before == nil {
				before = []string{}
			}
			return capability.Preview{Target: provider, Revision: revision, Changes: map[string]any{"action": "oauth_set_exclusions", "provider": provider, "before": before, "after": rules}}, nil

		default:
			return capability.Preview{}, invalidParameters{"unsupported action: " + input.Action}
		}
	}, func(ctx context.Context, input CredentialsMutateInput, revision, _ string) (Done, error) {
		switch strings.ToLower(strings.TrimSpace(input.Action)) {
		case "provider_set_status":
			if s.SetProviderStatus == nil || input.IsDisabled == nil {
				return Done{}, errors.New("capability_unavailable")
			}
			err := s.SetProviderStatus(ctx, ProviderStatus{ID: input.ID, IsDisabled: *input.IsDisabled}, revision)
			return Done{err == nil}, err

		case "provider_update":
			if s.SaveProvider == nil || input.ProviderUpdate == nil {
				return Done{}, errors.New("capability_unavailable")
			}
			update := *input.ProviderUpdate
			if update.ID == "" {
				update.ID = input.ID
			}
			if err := update.Validate(false); err != nil {
				return Done{}, err
			}
			_, err := s.SaveProvider(ctx, update, revision, "")
			return Done{err == nil}, err

		case "oauth_set_status":
			if input.IsDisabled == nil {
				return Done{}, errors.New("invalid_parameters")
			}
			err := s.SetCredentialStatus(ctx, CredentialTarget{Name: input.Name, AuthIndex: input.AuthIndex}, *input.IsDisabled, revision)
			return Done{err == nil}, err

		case "oauth_refresh":
			err := s.RefreshCredential(ctx, CredentialTarget{Name: input.Name, AuthIndex: input.AuthIndex}, revision)
			return Done{err == nil}, err

		case "oauth_set_fields":
			if s.UpdateCredentialFields == nil {
				return Done{}, errors.New("capability_unavailable")
			}
			fields, err := s.normalizeAgentCredentialFields(input.Fields)
			if err != nil {
				return Done{}, err
			}
			err = s.UpdateCredentialFields(ctx, CredentialTarget{Name: input.Name, AuthIndex: input.AuthIndex}, fields, revision)
			return Done{err == nil}, err

		case "oauth_set_aliases":
			if s.NormalizeOAuthModelAliases == nil || s.SetOAuthModelAliases == nil {
				return Done{}, errors.New("capability_unavailable")
			}
			provider, aliases, err := s.NormalizeOAuthModelAliases(input.Provider, input.Aliases)
			if err != nil {
				return Done{}, errors.New("invalid_parameters")
			}
			err = s.SetOAuthModelAliases(ctx, provider, aliases, revision)
			return Done{err == nil}, err

		case "oauth_set_exclusions":
			if s.NormalizeOAuthExclusions == nil || s.SetOAuthExcludedModels == nil {
				return Done{}, errors.New("capability_unavailable")
			}
			provider, rules, err := s.NormalizeOAuthExclusions(input.Provider, input.Models)
			if err != nil {
				return Done{}, errors.New("invalid_parameters")
			}
			err = s.SetOAuthExcludedModels(ctx, provider, rules, revision)
			return Done{err == nil}, err

		default:
			return Done{}, invalidParameters{"unsupported action"}
		}
	})
}

// ── 11. pricing_mutate (write / high) ────────────────────────────────────────

type PricingMutateInput struct {
	Action     string        `json:"action" jsonschema:"set_model, set_channel, or sync"`
	ModelPrice *PriceInput   `json:"model_price,omitempty" jsonschema:"For set_model (mode: auto, linked, or custom)"`
	Channel    *ChannelInput `json:"channel,omitempty" jsonschema:"For set_channel"`
}

func (s *Service) storedPriceRevision(ctx context.Context) (string, error) {
	if s.Pricing == nil {
		return "", errors.New("capability_unavailable")
	}
	var rows []pricing.ModelPrice
	var err error
	if stored, ok := s.Pricing.(interface {
		ListStoredPrices(context.Context) ([]pricing.ModelPrice, error)
	}); ok {
		rows, err = stored.ListStoredPrices(ctx)
	} else {
		rows, err = s.Pricing.ListPrices(ctx)
	}
	if err != nil {
		return "", err
	}
	return s.revision(rows), nil
}

func (s *Service) registerPricingMutate(registry *capability.Registry) error {
	metadata := Meta("pricing_mutate", "Approval-gated pricing changes: set_model (auto, linked, or custom rates/tiers; verify with pricing_inspect quote first), set_channel (multiplier), or sync (OpenRouter refresh). Historical snapshots never change.", "write", "high")
	metadata.Invalidates = []string{"pricing"}
	return capability.Register(registry, metadata, func(ctx context.Context, input PricingMutateInput) (capability.Preview, error) {
		if s.Pricing == nil {
			return capability.Preview{}, errors.New("capability_unavailable")
		}
		switch strings.ToLower(strings.TrimSpace(input.Action)) {
		case "sync":
			return capability.Preview{Target: "pricing", Revision: "sync", Changes: map[string]string{"action": "sync"}}, nil
		case "set_model":
			if input.ModelPrice == nil {
				return capability.Preview{}, invalidParameters{"model_price is required for set_model"}
			}
			change, err := input.ModelPrice.modeChange()
			if err != nil {
				return capability.Preview{}, err
			}
			if _, err := s.Pricing.PreviewModeChange(ctx, change); err != nil {
				return capability.Preview{}, pricingRefusal(err)
			}
			rev, err := s.storedPriceRevision(ctx)
			return capability.Preview{Target: change.Model, Revision: rev, Changes: input.ModelPrice}, err
		case "set_channel":
			if input.Channel == nil {
				return capability.Preview{}, invalidParameters{"channel is required for set_channel"}
			}
			channel := pricing.ChannelMultiplier{Channel: input.Channel.Channel, Multiplier: input.Channel.Multiplier, Note: input.Channel.Note}
			if channel.Validate() != nil {
				return capability.Preview{}, invalidParameters{"invalid channel multiplier"}
			}
			channels, err := s.Pricing.ListChannels(ctx)
			if err != nil {
				return capability.Preview{}, err
			}
			return capability.Preview{Target: channel.Channel, Revision: s.revision(channels), Changes: channel}, nil
		default:
			return capability.Preview{}, invalidParameters{"action must be set_model, set_channel, or sync"}
		}
	}, func(ctx context.Context, input PricingMutateInput, revision, _ string) (Done, error) {
		if s.Pricing == nil {
			return Done{}, errors.New("capability_unavailable")
		}
		switch strings.ToLower(strings.TrimSpace(input.Action)) {
		case "sync":
			return Done{s.Pricing.TriggerSync()}, nil
		case "set_model":
			if input.ModelPrice == nil {
				return Done{}, errors.New("invalid_parameters")
			}
			change, err := input.ModelPrice.modeChange()
			if err != nil {
				return Done{}, err
			}
			_, err = s.Pricing.SetModelModeChecked(ctx, change, func(current []pricing.ModelPrice) error { return s.checkRevision(current, revision) })
			return Done{err == nil}, pricingRefusal(err)
		case "set_channel":
			if input.Channel == nil {
				return Done{}, errors.New("invalid_parameters")
			}
			channel := pricing.ChannelMultiplier{Channel: input.Channel.Channel, Multiplier: input.Channel.Multiplier, Note: input.Channel.Note}
			_, err := s.Pricing.SetChannelChecked(ctx, channel, func(current []pricing.ChannelMultiplier) error { return s.checkRevision(current, revision) })
			return Done{err == nil}, err
		default:
			return Done{}, invalidParameters{"unsupported action"}
		}
	})
}

// ── 12. quota_mutate (write / high — fixes missing Invalidates & revision!) ─

type QuotaMutateInput struct {
	Action     string                `json:"action" jsonschema:"clear_cooldown, redeem_credit, warmup_save, or warmup_run"`
	Credential *CredentialTarget     `json:"credential,omitempty" jsonschema:"For clear_cooldown / redeem_credit"`
	WarmupTask *warmup.TaskSaveInput `json:"warmup_task,omitempty" jsonschema:"For warmup_save"`
	TaskID     string                `json:"task_id,omitempty" jsonschema:"For warmup_run"`
}

type QuotaMutateOutput struct {
	Action     string              `json:"action"`
	IsUpdated  bool                `json:"is_updated"`
	WarmupRun  *warmup.RunResponse `json:"warmup_run,omitempty"`
	TasksCount int                 `json:"tasks_count,omitempty"`
}

func (s *Service) warmupTaskRevision(ctx context.Context, id string) (string, error) {
	id = strings.TrimSpace(id)
	if id == "" || s.Repo == nil {
		return "create", nil
	}
	existing, err := s.Repo.ReadWarmupTask(ctx, "default", id)
	if err != nil {
		return "", err
	}
	if existing == nil {
		return "", errors.New("resource_missing")
	}
	return s.revision(existing), nil
}

func (s *Service) registerQuotaMutate(registry *capability.Registry) error {
	metadata := Meta("quota_mutate", "Approval-gated quota & warmup operations: clear_cooldown, redeem_credit (Codex), warmup_save (create/update warmup schedule), or warmup_run (trigger probe now).", "write", "high")
	metadata.Invalidates = []string{"management-quota", "management-auth-files", "warmup"}
	return capability.Register(registry, metadata, func(ctx context.Context, input QuotaMutateInput) (capability.Preview, error) {
		action := strings.ToLower(strings.TrimSpace(input.Action))
		switch action {
		case "clear_cooldown", "redeem_credit":
			if input.Credential == nil || input.Credential.Name == "" || input.Credential.AuthIndex == "" {
				return capability.Preview{}, invalidParameters{"credential.name and credential.auth_index are required"}
			}
			act := "clear"
			if action == "redeem_credit" {
				act = "redeem"
			}
			return s.credentialPreview(ctx, *input.Credential, map[string]any{"credential": *input.Credential, "action": act})

		case "warmup_save":
			if input.WarmupTask == nil {
				return capability.Preview{}, invalidParameters{"warmup_task is required for warmup_save"}
			}
			if s.NormalizeWarmupTask == nil {
				return capability.Preview{}, errors.New("capability_unavailable")
			}
			task := *input.WarmupTask
			task.TaskInput = s.NormalizeWarmupTask(task.TaskInput)
			if err := warmup.ValidateTaskStructure(task.TaskInput); err != nil {
				return capability.Preview{}, invalidParameters{detail: err.Error()}
			}
			rev, err := s.warmupTaskRevision(ctx, task.ID)
			if err != nil {
				return capability.Preview{}, err
			}
			isPureDisable := false
			if id := strings.TrimSpace(task.ID); id != "" && !task.Enabled && s.Repo != nil {
				existing, err := s.Repo.ReadWarmupTask(ctx, "default", id)
				if err != nil {
					return capability.Preview{}, err
				}
				if existing != nil {
					candidate := task.TaskInput
					if candidate.Account == "" && existing.AuthIndex != "" && existing.AuthIndex == candidate.AuthIndex {
						candidate.Account = existing.Account
					}
					if warmup.IsPureTaskDisable(existing, candidate) {
						task.TaskInput = candidate
						isPureDisable = true
					}
				}
			}
			if !isPureDisable {
				if err := warmup.ValidateTask(task.TaskInput); err != nil {
					return capability.Preview{}, invalidParameters{detail: err.Error()}
				}
			}
			target := strings.TrimSpace(task.ID)
			if target == "" {
				target = warmup.DefaultTaskName(task.TaskInput)
			}
			return capability.Preview{Target: target, Revision: rev, Changes: task}, nil

		case "warmup_run":
			id := strings.TrimSpace(input.TaskID)
			if id == "" {
				return capability.Preview{}, invalidParameters{"task_id is required for warmup_run"}
			}
			rev, err := s.warmupTaskRevision(ctx, id)
			if err != nil {
				return capability.Preview{}, err
			}
			return capability.Preview{Target: id, Revision: rev, Changes: map[string]string{"action": "warmup_run", "task_id": id}}, nil

		default:
			return capability.Preview{}, invalidParameters{"action must be clear_cooldown, redeem_credit, warmup_save, or warmup_run"}
		}
	}, func(ctx context.Context, input QuotaMutateInput, revision, _ string) (QuotaMutateOutput, error) {
		switch strings.ToLower(strings.TrimSpace(input.Action)) {
		case "clear_cooldown":
			if s.ActOnQuota == nil || input.Credential == nil {
				return QuotaMutateOutput{}, errors.New("capability_unavailable")
			}
			err := s.ActOnQuota(ctx, *input.Credential, "clear", revision)
			return QuotaMutateOutput{Action: "clear_cooldown", IsUpdated: err == nil}, err

		case "redeem_credit":
			if s.ActOnQuota == nil || input.Credential == nil {
				return QuotaMutateOutput{}, errors.New("capability_unavailable")
			}
			err := s.ActOnQuota(ctx, *input.Credential, "redeem", revision)
			return QuotaMutateOutput{Action: "redeem_credit", IsUpdated: err == nil}, err

		case "warmup_save":
			if s.SaveWarmupTask == nil || input.WarmupTask == nil {
				return QuotaMutateOutput{}, errors.New("capability_unavailable")
			}
			if strings.TrimSpace(input.WarmupTask.ID) != "" {
				currentRev, err := s.warmupTaskRevision(ctx, input.WarmupTask.ID)
				if err != nil {
					return QuotaMutateOutput{}, err
				}
				if revision != "" && currentRev != revision {
					return QuotaMutateOutput{}, errors.New("resource_conflict")
				}
			}
			view, err := s.SaveWarmupTask(ctx, *input.WarmupTask)
			return QuotaMutateOutput{Action: "warmup_save", IsUpdated: err == nil, TasksCount: len(view.Tasks)}, err

		case "warmup_run":
			if s.RunWarmupTask == nil {
				return QuotaMutateOutput{}, errors.New("capability_unavailable")
			}
			id := strings.TrimSpace(input.TaskID)
			currentRev, err := s.warmupTaskRevision(ctx, id)
			if err != nil {
				return QuotaMutateOutput{}, err
			}
			if revision != "" && currentRev != revision {
				return QuotaMutateOutput{}, errors.New("resource_conflict")
			}
			runResp, err := s.RunWarmupTask(ctx, id)
			return QuotaMutateOutput{Action: "warmup_run", IsUpdated: err == nil, WarmupRun: &runResp}, err

		default:
			return QuotaMutateOutput{}, invalidParameters{"unsupported action"}
		}
	})
}

// ── 13 & 14. secret_provision & oauth_connect (HumanInput secret / oauth) ───

type SecretProvisionInput struct {
	Target   string            `json:"target" jsonschema:"client_key or provider"`
	Provider *ProviderMutation `json:"provider,omitempty" jsonschema:"Required when target=provider (family, name, base_url, optional prefix/models/priority)"`
}

type SecretProvisionOutput struct {
	Target    string `json:"target"`
	IsCreated bool   `json:"is_created"`
	ID        string `json:"id,omitempty"`
}

func (s *Service) registerHumanHandoffs(registry *capability.Registry) error {
	secretMeta := Meta("secret_provision", "Create a new client API key or API provider. The operator enters the secret key privately in OMC; never ask for a key in conversation.", "write", "high")
	secretMeta.HumanInput = "secret"
	secretMeta.Invalidates = []string{"client-api-keys", "playground-keys", "management-client-keys", "management-config", "providers", "management-providers", "pricing"}
	if err := capability.Register(registry, secretMeta, func(ctx context.Context, input SecretProvisionInput) (capability.Preview, error) {
		switch strings.ToLower(strings.TrimSpace(input.Target)) {
		case "client_key":
			keys, err := s.ListKeys(ctx, Empty{})
			if err != nil {
				return capability.Preview{}, err
			}
			return capability.Preview{Target: "client_api_keys", Revision: keys.Revision, Changes: map[string]string{"action": "create_client_key"}}, nil
		case "provider":
			if input.Provider == nil {
				return capability.Preview{}, invalidParameters{"provider spec is required when target=provider"}
			}
			if !input.Provider.openapiApplicable(input.Provider.Family) {
				return capability.Preview{}, invalidParameters{"openapi fields apply only to vertex providers"}
			}
			if err := input.Provider.Validate(true); err != nil {
				return capability.Preview{}, err
			}
			return capability.Preview{Target: input.Provider.Family, Revision: "create", Changes: input.Provider}, nil
		default:
			return capability.Preview{}, invalidParameters{"target must be client_key or provider"}
		}
	}, func(ctx context.Context, input SecretProvisionInput, revision, secret string) (SecretProvisionOutput, error) {
		switch strings.ToLower(strings.TrimSpace(input.Target)) {
		case "client_key":
			_, err := s.CreateKey(ctx, secret, revision)
			return SecretProvisionOutput{Target: "client_key", IsCreated: err == nil}, err
		case "provider":
			if s.SaveProvider == nil || input.Provider == nil {
				return SecretProvisionOutput{}, errors.New("capability_unavailable")
			}
			if !input.Provider.openapiApplicable(input.Provider.Family) {
				return SecretProvisionOutput{}, errors.New("invalid_parameters")
			}
			if err := input.Provider.Validate(true); err != nil {
				return SecretProvisionOutput{}, err
			}
			res, err := s.SaveProvider(ctx, *input.Provider, revision, secret)
			return SecretProvisionOutput{Target: "provider", IsCreated: err == nil, ID: res.ID}, err
		default:
			return SecretProvisionOutput{}, invalidParameters{"unsupported target"}
		}
	}); err != nil {
		return err
	}

	oauthMeta := Meta("oauth_connect", "Ask the operator to connect an OAuth account privately in OMC.", "write", "high")
	oauthMeta.HumanInput = "oauth"
	type ConnectInput struct {
		Provider string `json:"provider"`
	}
	return capability.Register(registry, oauthMeta, func(_ context.Context, input ConnectInput) (capability.Preview, error) {
		if _, ok := management.LookupOAuthProvider(input.Provider); !ok {
			return capability.Preview{}, invalidParameters{"unknown OAuth provider: " + input.Provider}
		}
		return capability.Preview{Target: input.Provider, Revision: input.Provider, Changes: input}, nil
	}, func(_ context.Context, input ConnectInput, revision, _ string) (Done, error) {
		if input.Provider != revision {
			return Done{}, errors.New("resource_conflict")
		}
		return Done{true}, nil
	})
}

// ── 15. resource_delete (destructive / high) ─────────────────────────────────

type ResourceDeleteInput struct {
	ResourceType string `json:"resource_type" jsonschema:"client_key, provider, oauth_credential, model_price, pricing_channel, warmup_task, or custom_icon"`
	ID           string `json:"id,omitempty" jsonschema:"For provider, warmup_task, or custom_icon"`
	Index        *int   `json:"index,omitempty" jsonschema:"For client_key"`
	Fingerprint  string `json:"fingerprint,omitempty" jsonschema:"For client_key"`
	Name         string `json:"name,omitempty" jsonschema:"For oauth_credential"`
	AuthIndex    string `json:"auth_index,omitempty" jsonschema:"For oauth_credential"`
	Model        string `json:"model,omitempty" jsonschema:"For model_price"`
	Channel      string `json:"channel,omitempty" jsonschema:"For pricing_channel"`
}

func (s *Service) registerResourceDelete(registry *capability.Registry) error {
	metadata := Meta("resource_delete", "Permanently delete one named OMC/CPA resource after operator confirmation: client_key, provider, oauth_credential, model_price, pricing_channel, warmup_task, or custom_icon.", "destructive", "high")
	metadata.Invalidates = []string{"client-api-keys", "playground-keys", "management-client-keys", "management-config", "providers", "management-providers", "management-auth-files", "management-quota", "pricing", "warmup", "custom-icons", "preferences"}
	return capability.Register(registry, metadata, func(ctx context.Context, input ResourceDeleteInput) (capability.Preview, error) {
		switch strings.ToLower(strings.TrimSpace(input.ResourceType)) {
		case "client_key":
			if input.Index == nil || input.Fingerprint == "" {
				return capability.Preview{}, invalidParameters{"index and fingerprint are required for client_key"}
			}
			keys, err := s.ListKeys(ctx, Empty{})
			if err != nil {
				return capability.Preview{}, err
			}
			for _, key := range keys.Items {
				if key.Index == *input.Index && key.Fingerprint == input.Fingerprint {
					return capability.Preview{Target: key.Fingerprint, Revision: keys.Revision, Changes: key}, nil
				}
			}
			return capability.Preview{}, errors.New("resource_conflict")

		case "provider":
			if input.ID == "" {
				return capability.Preview{}, invalidParameters{"id is required for provider"}
			}
			current, err := s.FindProvider(ctx, input.ID)
			return capability.Preview{Target: input.ID, Revision: current.Revision, Changes: current}, err

		case "oauth_credential":
			if input.Name == "" || input.AuthIndex == "" {
				return capability.Preview{}, invalidParameters{"name and auth_index are required for oauth_credential"}
			}
			target := CredentialTarget{Name: input.Name, AuthIndex: input.AuthIndex}
			return s.credentialPreview(ctx, target, target)

		case "model_price":
			if strings.TrimSpace(input.Model) == "" {
				return capability.Preview{}, invalidParameters{"model is required for model_price"}
			}
			rev, err := s.storedPriceRevision(ctx)
			return capability.Preview{Target: input.Model, Revision: rev, Changes: map[string]string{"model": input.Model}}, err

		case "pricing_channel":
			if strings.TrimSpace(input.Channel) == "" {
				return capability.Preview{}, invalidParameters{"channel is required for pricing_channel"}
			}
			if s.Pricing == nil {
				return capability.Preview{}, errors.New("capability_unavailable")
			}
			channels, err := s.Pricing.ListChannels(ctx)
			if err != nil {
				return capability.Preview{}, err
			}
			return capability.Preview{Target: input.Channel, Revision: s.revision(channels), Changes: map[string]string{"channel": input.Channel}}, nil

		case "warmup_task":
			id := strings.TrimSpace(input.ID)
			if id == "" {
				return capability.Preview{}, invalidParameters{"id is required for warmup_task"}
			}
			rev, err := s.warmupTaskRevision(ctx, id)
			if err != nil {
				return capability.Preview{}, err
			}
			return capability.Preview{Target: id, Revision: rev, Changes: map[string]string{"id": id}}, nil

		case "custom_icon":
			if input.ID == "" {
				return capability.Preview{}, invalidParameters{"id is required for custom_icon"}
			}
			icon, err := s.Repo.GetCustomIcon(ctx, input.ID)
			if err != nil {
				return capability.Preview{}, err
			}
			icons, err := s.Repo.ListCustomIcons(ctx)
			if err != nil {
				return capability.Preview{}, err
			}
			for _, listed := range icons {
				if listed.ID == icon.ID {
					icon.ReferenceCount = listed.ReferenceCount
				}
			}
			return capability.Preview{
				Target:   icon.ID,
				Revision: strconv.FormatInt(icon.Revision, 10),
				Changes: map[string]string{
					"name": icon.Name, "reference_count": strconv.Itoa(icon.ReferenceCount),
					"provider_icons": "restore_defaults", "model_icons": "restore_defaults",
				},
			}, nil

		default:
			return capability.Preview{}, invalidParameters{"unsupported resource_type: " + input.ResourceType}
		}
	}, func(ctx context.Context, input ResourceDeleteInput, revision, _ string) (Done, error) {
		switch strings.ToLower(strings.TrimSpace(input.ResourceType)) {
		case "client_key":
			if input.Index == nil {
				return Done{}, errors.New("invalid_parameters")
			}
			err := s.DeleteKey(ctx, *input.Index, input.Fingerprint, revision)
			return Done{err == nil}, err

		case "provider":
			if s.DeleteProvider == nil {
				return Done{}, errors.New("capability_unavailable")
			}
			err := s.DeleteProvider(ctx, input.ID, revision)
			return Done{err == nil}, err

		case "oauth_credential":
			release, err := s.lock(ctx)
			if err != nil {
				return Done{}, err
			}
			defer release()
			file, err := s.authFile(ctx, CredentialTarget{Name: input.Name, AuthIndex: input.AuthIndex})
			if err != nil {
				return Done{}, err
			}
			if err = s.checkRevision(file, revision); err != nil {
				return Done{}, err
			}
			client, err := s.Client(ctx)
			if err != nil {
				return Done{}, err
			}
			if _, err = client.DeleteAuthFiles(ctx, []string{file.Name}); err != nil {
				return Done{}, errors.New("operation_outcome_unknown")
			}
			remaining, err := client.AuthFiles(management.WithFreshAuthFiles(ctx))
			if err != nil {
				return Done{}, errors.New("operation_outcome_unknown")
			}
			for _, entry := range remaining.Files {
				if entry.Name == file.Name {
					return Done{}, errors.New("operation_outcome_unknown")
				}
			}
			return Done{true}, nil

		case "model_price":
			if s.Pricing == nil {
				return Done{}, errors.New("capability_unavailable")
			}
			deleted, err := s.Pricing.DeletePriceChecked(ctx, input.Model, func(current []pricing.ModelPrice) error { return s.checkRevision(current, revision) })
			return Done{deleted}, err

		case "pricing_channel":
			if s.Pricing == nil {
				return Done{}, errors.New("capability_unavailable")
			}
			deleted, err := s.Pricing.DeleteChannelChecked(ctx, input.Channel, func(current []pricing.ChannelMultiplier) error { return s.checkRevision(current, revision) })
			return Done{deleted}, err

		case "warmup_task":
			if s.DeleteWarmupTask == nil {
				return Done{}, errors.New("capability_unavailable")
			}
			id := strings.TrimSpace(input.ID)
			currentRev, err := s.warmupTaskRevision(ctx, id)
			if err != nil {
				return Done{}, err
			}
			if revision != "" && currentRev != revision {
				return Done{}, errors.New("resource_conflict")
			}
			_, err = s.DeleteWarmupTask(ctx, id)
			return Done{err == nil}, err

		case "custom_icon":
			expected, err := strconv.ParseInt(revision, 10, 64)
			if err != nil {
				return Done{}, errors.New("resource_conflict")
			}
			err = s.Repo.DeleteCustomIconChecked(ctx, input.ID, expected)
			return Done{IsUpdated: err == nil}, err

		default:
			return Done{}, invalidParameters{"unsupported resource_type"}
		}
	})
}
