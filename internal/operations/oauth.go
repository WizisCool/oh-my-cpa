package operations

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/capability"
	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
)

// StartOAuth leaves exchange, session routing, and credential persistence in CPA.
func (s *Service) StartOAuth(ctx context.Context, provider string, options management.OAuthStartOptions) (management.OAuthAuthURLResponse, error) {
	client, err := s.Client(ctx)
	if err != nil {
		return management.OAuthAuthURLResponse{}, err
	}
	expectedTargetID := ""
	if options.Name != "" || options.AuthIndex != "" {
		file, err := s.recoveryAuthFile(ctx, CredentialTarget{Name: options.Name, AuthIndex: options.AuthIndex})
		if err != nil {
			return management.OAuthAuthURLResponse{}, err
		}
		// A multi-entry plugin files its credentials under one family; the login
		// entry that issued the credential is an equally valid recovery provider.
		if !sameOAuthProvider(provider, file.Provider) && !sameOAuthProvider(provider, file.OAuthProvider) {
			return management.OAuthAuthURLResponse{}, management.ErrInvalidOAuthTarget
		}
		if !file.RecoverySupported() {
			return management.OAuthAuthURLResponse{}, management.ErrOAuthRecoveryUpgradeRequired
		}
		options.Name, options.AuthIndex = file.Name, file.AuthIndex
		expectedTargetID = file.ID
		if expectedTargetID == "" {
			expectedTargetID = file.Name
		}
	}
	response, err := client.OAuthAuthURL(ctx, provider, options)
	if err != nil {
		return management.OAuthAuthURLResponse{}, err
	}
	// Lifecycle fields alone do not prove that this provider's auth-url handler
	// honored account pinning. Never release a login URL for a different target.
	if expectedTargetID != "" && response.TargetAuthID != expectedTargetID {
		return management.OAuthAuthURLResponse{}, management.ErrInvalidOAuthTarget
	}
	return response, nil
}

type Credential struct {
	management.CredentialRecoverySummary
	RecoverySupported bool   `json:"recovery_supported,omitempty"`
	SIWCStatus        string `json:"siwc_status,omitempty"`
	SIWCBindSupported bool   `json:"siwc_bind_supported"`
	UseSIWC           bool   `json:"use_siwc"`
	SIWCBound         bool   `json:"siwc_bound"`
	SIWCExpiresAt     string `json:"siwc_expires_at,omitempty"`
	Name              string `json:"name"`
	AuthIndex         string `json:"auth_index"`
	Provider          string `json:"provider"`
	Status            string `json:"status"`
	IsDisabled        bool   `json:"is_disabled"`
	Revision          string `json:"revision"`
}
type Credentials struct {
	Items []Credential `json:"items"`
}
type OAuthModelAlias struct {
	OpenAPI      *bool  `json:"openapi,omitempty"`
	Name         string `json:"name"`
	Alias        string `json:"alias"`
	Fork         bool   `json:"fork,omitempty"`
	DisplayName  string `json:"display_name,omitempty"`
	ForceMapping bool   `json:"force_mapping,omitempty"`
}
type OAuthModelAliasView struct {
	Aliases  map[string][]OAuthModelAlias `json:"aliases"`
	Revision string                       `json:"revision"`
}
type OAuthExcludedModelsView struct {
	ExcludedModels map[string][]string `json:"excluded_models"`
	Revision       string              `json:"revision"`
}
type CredentialTarget struct {
	Name      string `json:"name"`
	AuthIndex string `json:"auth_index"`
}

func (s *Service) authFile(ctx context.Context, target CredentialTarget) (management.AuthFile, error) {
	client, err := s.Client(ctx)
	if err != nil {
		return management.AuthFile{}, err
	}
	files, err := client.AuthFiles(management.WithFreshAuthFiles(ctx))
	if err != nil {
		return management.AuthFile{}, err
	}
	var found management.AuthFile
	matches := 0
	for _, file := range files.Files {
		if file.Name == target.Name && file.AuthIndex == target.AuthIndex {
			found = file
			matches++
		}
	}
	if matches != 1 {
		return management.AuthFile{}, errors.New("resource_conflict")
	}
	return found, nil
}
func (s *Service) credentialPreview(ctx context.Context, target CredentialTarget, changes any) (capability.Preview, error) {
	file, err := s.authFile(ctx, target)
	return capability.Preview{Target: target.Name, Revision: s.revision(file), Changes: changes}, err
}

func resolveAuthFileForStatus(ctx context.Context, client *management.Client, target CredentialTarget, isExact bool) (management.AuthFile, error) {
	files, err := client.AuthFiles(management.WithFreshAuthFiles(ctx))
	if err != nil {
		return management.AuthFile{}, err
	}
	var found management.AuthFile
	matches := 0
	for _, file := range files.Files {
		if file.Name != target.Name && (isExact || file.ID != target.Name) {
			continue
		}
		if (isExact || target.AuthIndex != "") && strings.TrimSpace(file.AuthIndex) != target.AuthIndex {
			continue
		}
		found = file
		matches++
	}
	if matches != 1 {
		return management.AuthFile{}, errors.New("resource_conflict")
	}
	if index := strings.TrimSpace(found.AuthIndex); index != "" {
		claims := 0
		for _, file := range files.Files {
			if strings.TrimSpace(file.AuthIndex) == index {
				claims++
			}
		}
		if claims != 1 {
			return management.AuthFile{}, errors.New("resource_conflict")
		}
	}
	return found, nil
}

// IsCredentialStatusRejected distinguishes a refusal from an uncertain write.
func IsCredentialStatusRejected(err error) bool {
	if errors.Is(err, management.ErrManagementDisabled) || errors.Is(err, management.ErrManagementV8Required) ||
		errors.Is(err, management.ErrConfigBackupUnavailable) {
		return true
	}
	var httpErr *management.HTTPError
	return errors.As(err, &httpErr) && httpErr.StatusCode >= 400 && httpErr.StatusCode < 500
}

// SetCredentialStatus shares the same write gate with console updates and provider writes.
func (s *Service) SetCredentialStatus(ctx context.Context, target CredentialTarget, isDisabled bool, revision string) error {
	release, err := s.lock(ctx)
	if err != nil {
		return err
	}
	defer release()
	client, err := s.Client(ctx)
	if err != nil {
		return err
	}
	if err := s.SetManualCredentialStatusUnderGate(ctx, client, target, isDisabled, revision); err != nil {
		return err
	}
	if s.Notify != nil {
		s.Notify()
	}
	return nil
}

// SetManualCredentialStatusUnderGate also serves coordinator flushes, which
// already own the provider write gate. Persist manual disable intent before CPA
// so a failed cleanup or restart cannot transfer ownership back to automation.
func (s *Service) SetManualCredentialStatusUnderGate(ctx context.Context, client *management.Client, target CredentialTarget, isDisabled bool, revision string) error {
	file, err := resolveAuthFileForStatus(ctx, client, target, false)
	if err != nil {
		return err
	}
	if err := s.checkRevision(file, revision); err != nil {
		return err
	}
	name := strings.TrimSpace(file.Name)
	if name == "" {
		name = strings.TrimSpace(file.ID)
	}
	authIndex := strings.TrimSpace(file.AuthIndex)
	shouldSync := !s.SkipQuotaAutoPause && s.Repo != nil && authIndex != ""
	nowMS := s.now().UnixMilli()
	var hasNewIntent bool
	if isDisabled && shouldSync {
		hasNewIntent, err = s.Repo.MarkQuotaAutoPauseManualDisablePending(ctx, authIndex, nowMS)
		if err != nil {
			return err
		}
	}
	if _, err := client.PatchAuthFileStatus(ctx, name, authIndex, isDisabled); err != nil {
		if hasNewIntent && IsCredentialStatusRejected(err) {
			rollbackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			_ = s.Repo.ClearQuotaAutoPauseManualDisablePending(rollbackCtx, authIndex, nowMS)
		}
		// If the write might have landed, keep the intent. The next authoritative
		// listing can retire it without ever re-enabling the credential.
		return err
	}
	if shouldSync {
		var syncErr error
		if isDisabled {
			syncErr = s.Repo.ClearActiveQuotaAutoPause(ctx, authIndex)
		} else {
			syncErr = s.Repo.SuppressActiveQuotaAutoPause(ctx, authIndex, nowMS)
		}
		if s.OnQuotaAutoPauseSync != nil {
			s.OnQuotaAutoPauseSync(authIndex, isDisabled, syncErr)
		}
	}
	return nil
}

// SetCredentialStatusChecked acquires the shared provider write gate and
// verifies live credential identity and preconditions before patching CPA.
func (s *Service) SetCredentialStatusChecked(ctx context.Context, target CredentialTarget, isDisabled bool, verify func(management.AuthFile) error) error {
	release, err := s.lock(ctx)
	if err != nil {
		return err
	}
	defer release()
	client, err := s.Client(ctx)
	if err != nil {
		return err
	}
	if err := SetCredentialStatusCheckedUnderGate(ctx, client, target, isDisabled, verify, nil); err != nil {
		return err
	}
	if s.Notify != nil {
		s.Notify()
	}
	return nil
}

// SetCredentialStatusCheckedUnderGate is the checked status write for callers
// already holding the provider write gate.
func SetCredentialStatusCheckedUnderGate(ctx context.Context, client *management.Client, target CredentialTarget, isDisabled bool, verify func(management.AuthFile) error, admit func() error) error {
	file, err := resolveAuthFileForStatus(ctx, client, target, true)
	if err != nil {
		return err
	}
	if verify != nil {
		if err := verify(file); err != nil {
			return err
		}
	}
	_, err = client.PatchAuthFileStatusWithAdmission(ctx, file.Name, file.AuthIndex, isDisabled, admit)
	return err
}

// RefreshCredential renews one credential's tokens now. The target is resolved
// first so a stale or ambiguous selector never reaches CPA, which matches by
// name alone when the index is empty.
func (s *Service) RefreshCredential(ctx context.Context, target CredentialTarget, revision string) error {
	release, err := s.lock(ctx)
	if err != nil {
		return err
	}
	defer release()
	file, err := s.authFile(ctx, target)
	if err != nil {
		return err
	}
	if revision != "" {
		if err := s.checkRevision(file, revision); err != nil {
			return err
		}
	}
	client, err := s.Client(ctx)
	if err != nil {
		return err
	}
	if err := client.RefreshAuthFile(ctx, file.Name, file.AuthIndex); err != nil {
		return err
	}
	if s.Notify != nil {
		s.Notify()
	}
	return nil
}

// AGENT_CREDENTIAL_FIELDS is the agent-facing subset of the console's auth-file field
// allowlist. headers and proxy_url are excluded because both can carry credential material.
var AGENT_CREDENTIAL_FIELDS = map[string]bool{"prefix": true, "priority": true, "weight": true, "note": true, "excluded_models": true, "expired": true, "disable_cooling": true, "websockets": true, "http_to_websockets": true, "using_api": true, "use_siwc": true, "request_retry": true, "request_scoped_errors": true, "model_aliases": true, "openapi": true, "openapi_location": true, "openapi_models": true}

func hasVertexOpenAPIField(fields map[string]any) bool {
	for _, key := range management.VERTEX_OPENAPI_FIELDS {
		if _, ok := fields[key]; ok {
			return true
		}
	}
	return false
}

func (s *Service) normalizeAgentCredentialFields(fields map[string]any) (map[string]any, error) {
	if len(fields) == 0 || len(fields) > 16 {
		return nil, errors.New("invalid_parameters")
	}
	for key := range fields {
		if !AGENT_CREDENTIAL_FIELDS[key] {
			return nil, errors.New("capability_forbidden")
		}
	}
	if s.NormalizeCredentialFields == nil {
		return nil, errors.New("capability_unavailable")
	}
	return s.NormalizeCredentialFields(fields)
}

func (s *Service) registerOAuth(registry *capability.Registry) error {
	if err := read(registry, "oauth_credentials_list", "List OAuth credential identities, status and sanitized renewal/recovery evidence without tokens, emails, account metadata or raw errors. Missing evidence is unknown, not healthy. Quota availability, SIWC, runtime adoption, inference verification and automatic renewal verification are separate; requires_sign_in can be true while quota remains readable. Recovery and token-consuming inference verification are operator-driven browser actions.", func(ctx context.Context, _ Empty) (Credentials, error) {
		client, err := s.Client(ctx)
		if err != nil {
			return Credentials{}, err
		}
		files, err := client.AuthFiles(ctx)
		output := Credentials{Items: []Credential{}}
		if len(files.Files) > 100 {
			return output, errors.New("tool_result_too_large")
		}
		for _, file := range files.Files {
			output.Items = append(output.Items, Credential{CredentialRecoverySummary: file.SafeRecoverySummary(), RecoverySupported: file.RecoverySupported(), SIWCStatus: file.SafeSIWCSummary().SIWCStatus, SIWCBindSupported: file.SIWCBindSupported, UseSIWC: file.UseSIWC, SIWCBound: file.SIWCBound, SIWCExpiresAt: file.SafeSIWCSummary().SIWCExpiresAt, Name: safeLabel(file.Name), AuthIndex: file.AuthIndex, Provider: file.Provider, Status: file.Status, IsDisabled: file.Disabled, Revision: s.revision(file)})
		}
		return output, err
	}); err != nil {
		return err
	}
	type StatusInput struct {
		Name       string `json:"name"`
		AuthIndex  string `json:"auth_index"`
		IsDisabled bool   `json:"is_disabled"`
	}
	metadata := Meta("oauth_set_status", "Enable or disable one OAuth credential after confirming its identity.", "write", "high")
	metadata.Invalidates = []string{"management-auth-files", "management-quota"}
	if err := capability.Register(registry, metadata, func(ctx context.Context, input StatusInput) (capability.Preview, error) {
		return s.credentialPreview(ctx, CredentialTarget{input.Name, input.AuthIndex}, input)
	}, func(ctx context.Context, input StatusInput, revision, _ string) (Done, error) {
		err := s.SetCredentialStatus(ctx, CredentialTarget{input.Name, input.AuthIndex}, input.IsDisabled, revision)
		return Done{err == nil}, err
	}); err != nil {
		return err
	}
	metadata = Meta("oauth_refresh_credential", "Renew one OAuth credential's tokens now instead of waiting for its scheduled refresh. Reports only whether it succeeded.", "write", "high")
	metadata.Invalidates = []string{"management-auth-files", "management-quota"}
	if err := capability.Register(registry, metadata, func(ctx context.Context, input CredentialTarget) (capability.Preview, error) {
		return s.credentialPreview(ctx, input, input)
	}, func(ctx context.Context, input CredentialTarget, revision, _ string) (Done, error) {
		err := s.RefreshCredential(ctx, input, revision)
		return Done{err == nil}, err
	}); err != nil {
		return err
	}
	metadata = Meta("oauth_delete", "Permanently delete one OAuth credential. Its authorization will no longer be available.", "destructive", "high")
	metadata.Invalidates = []string{"management-auth-files", "management-quota"}
	if err := capability.Register(registry, metadata, func(ctx context.Context, input CredentialTarget) (capability.Preview, error) {
		return s.credentialPreview(ctx, input, input)
	}, func(ctx context.Context, input CredentialTarget, revision, _ string) (Done, error) {
		release, err := s.lock(ctx)
		if err != nil {
			return Done{}, err
		}
		defer release()
		file, err := s.authFile(ctx, input)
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
		_, err = client.DeleteAuthFiles(ctx, []string{file.Name})
		if err != nil {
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
	}); err != nil {
		return err
	}
	// The console allowlist also carries headers and proxy_url, which can transport
	// credentials. The agent-facing capability deliberately exposes only fields that
	// cannot hold a secret, so a value can never enter the model context through a preview.
	type FieldsInput struct {
		Name      string         `json:"name"`
		AuthIndex string         `json:"auth_index"`
		Fields    map[string]any `json:"fields"`
	}
	metadata = Meta("oauth_set_credential_fields", "Edit allowlisted routing metadata of one OAuth credential: prefix, priority, weight, note, excluded_models (a non-empty list replaces provider exclusions, including *; a missing, empty or null list inherits the current provider rules, so clearing restores inheritance; this precedence requires CPA v8.0.33 or later, so upgrade older gateways before relying on overrides; CPA determines availability), expired, disable_cooling, websockets, http_to_websockets (Codex only; converts plain HTTP /v1/responses calls onto the upstream WebSocket transport), using_api, request_retry (null inherits), request_scoped_errors (rules of status, match, match_regex and action; an empty list clears them), use_siwc (Codex only; uses an already bound SIWC partition; false preserves both partitions; neither binds nor verifies validity; since CPA v8.0.38 Alpha Search uses the ordinary partition regardless of this switch; since v8.0.40 Codex-client requests do too), model_aliases (entries of name, alias and optional fork, display_name, force_mapping and Vertex-only openapi; explicit openapi overrides credential defaults; omit or null to inherit; an empty list clears them); for a Vertex service account only: openapi (true or false forces or disables the OpenAPI route for partner and open models; null follows CPA's model-name detection), openapi_location (a Vertex location such as global for that route; null uses the credential's location) and openapi_models (model IDs to register from the credential; null clears them; provider-wide aliases can supply the same names). Credential secrets, headers and proxy URLs are not accepted here.", "write", "high")
	metadata.Invalidates = []string{"management-auth-files", "management-quota", "pricing"}
	if err := capability.Register(registry, metadata, func(ctx context.Context, input FieldsInput) (capability.Preview, error) {
		fields, err := s.normalizeAgentCredentialFields(input.Fields)
		if err != nil {
			return capability.Preview{}, err
		}
		target := CredentialTarget{Name: input.Name, AuthIndex: input.AuthIndex}
		file, err := s.authFile(ctx, target)
		if err != nil {
			return capability.Preview{}, err
		}
		// Refused at preview too, so a confirmation is never asked for a write
		// the credential's kind would ignore.
		if !management.CredentialPolicyFieldsApplicable(file, fields) || (hasVertexOpenAPIField(fields) && !file.IsVertexServiceAccount()) {
			return capability.Preview{}, errors.New("invalid_parameters")
		}
		return capability.Preview{Target: target.Name, Revision: s.revision(file), Changes: map[string]any{"credential": target, "fields": fields}}, nil
	}, func(ctx context.Context, input FieldsInput, revision, _ string) (Done, error) {
		if s.UpdateCredentialFields == nil {
			return Done{}, errors.New("capability_unavailable")
		}
		fields, err := s.normalizeAgentCredentialFields(input.Fields)
		if err != nil {
			return Done{}, err
		}
		err = s.UpdateCredentialFields(ctx, CredentialTarget{Name: input.Name, AuthIndex: input.AuthIndex}, fields, revision)
		return Done{err == nil}, err
	}); err != nil {
		return err
	}
	if err := read(registry, "oauth_model_aliases_list", "Read the global per-provider OAuth model alias mappings without credential material.", func(ctx context.Context, _ Empty) (OAuthModelAliasView, error) {
		if s.OAuthModelAliases == nil {
			return OAuthModelAliasView{}, errors.New("capability_unavailable")
		}
		aliases, revision, err := s.OAuthModelAliases(ctx)
		if aliases == nil {
			aliases = map[string][]OAuthModelAlias{}
		}
		return OAuthModelAliasView{Aliases: aliases, Revision: revision}, err
	}); err != nil {
		return err
	}
	type SetAliasesInput struct {
		Provider string            `json:"provider"`
		Aliases  []OAuthModelAlias `json:"aliases"`
	}
	metadata = Meta("oauth_set_model_aliases", "Replace one provider's OAuth model alias mapping after confirmation. Vertex-only optional openapi is a boolean override; omit or null to inherit credential defaults and then CPA model-name detection. Aliases of the same model may differ. Empty aliases delete the mapping.", "write", "high")
	metadata.Invalidates = []string{"management-oauth-model-aliases", "auth-file-models", "model-square", "pricing"}
	if err := capability.Register(registry, metadata, func(ctx context.Context, input SetAliasesInput) (capability.Preview, error) {
		if s.NormalizeOAuthModelAliases == nil {
			return capability.Preview{}, errors.New("capability_unavailable")
		}
		provider, aliases, err := s.NormalizeOAuthModelAliases(input.Provider, input.Aliases)
		if err != nil {
			return capability.Preview{}, errors.New("invalid_parameters")
		}
		view, revision, err := s.OAuthModelAliases(ctx)
		if err != nil {
			return capability.Preview{}, err
		}
		before := view[provider]
		if before == nil {
			before = []OAuthModelAlias{}
		}
		return capability.Preview{Target: provider, Revision: revision, Changes: map[string]any{"provider": provider, "before": before, "after": aliases}}, nil
	}, func(ctx context.Context, input SetAliasesInput, revision, _ string) (Done, error) {
		if s.SetOAuthModelAliases == nil {
			return Done{}, errors.New("capability_unavailable")
		}
		provider, aliases, err := s.NormalizeOAuthModelAliases(input.Provider, input.Aliases)
		if err != nil {
			return Done{}, errors.New("invalid_parameters")
		}
		if err := s.SetOAuthModelAliases(ctx, provider, aliases, revision); err != nil {
			return Done{}, err
		}
		return Done{true}, nil
	}); err != nil {
		return err
	}
	if err := read(registry, "oauth_excluded_models_list", "Read provider OAuth/file-backed model exclusion defaults. A non-empty credential excluded_models list replaces, rather than extends, these defaults; a missing, empty or null list inherits the current provider rules. A rule is a model ID or a pattern where * matches any characters; provider * blocks all models only for inheriting credentials. This precedence requires CPA v8.0.33 or later; upgrade older gateways before relying on credential overrides. CPA determines availability; check its per-credential model list.", func(ctx context.Context, _ Empty) (OAuthExcludedModelsView, error) {
		if s.OAuthExcludedModels == nil {
			return OAuthExcludedModelsView{}, errors.New("capability_unavailable")
		}
		excluded, revision, err := s.OAuthExcludedModels(ctx)
		if excluded == nil {
			excluded = map[string][]string{}
		}
		return OAuthExcludedModelsView{ExcludedModels: excluded, Revision: revision}, err
	}); err != nil {
		return err
	}
	type SetExcludedModelsInput struct {
		Provider string   `json:"provider"`
		Models   []string `json:"models"`
	}
	metadata = Meta("oauth_set_excluded_models", "Replace one provider's OAuth/file-backed model exclusion defaults after confirmation. A non-empty credential excluded_models list replaces, rather than extends, these defaults; a missing, empty or null list inherits the current provider rules. Provider * blocks all models only for inheriting credentials. Empty models delete only the provider defaults, leaving non-empty credential overrides unchanged. Clearing a credential list restores inheritance, not unrestricted access. This precedence requires CPA v8.0.33 or later; upgrade older gateways before relying on credential overrides. CPA determines availability; check its per-credential model list.", "write", "high")
	metadata.Invalidates = []string{"management-oauth-excluded-models", "auth-file-models", "model-square", "pricing"}
	if err := capability.Register(registry, metadata, func(ctx context.Context, input SetExcludedModelsInput) (capability.Preview, error) {
		if s.NormalizeOAuthExclusions == nil || s.OAuthExcludedModels == nil {
			return capability.Preview{}, errors.New("capability_unavailable")
		}
		provider, rules, err := s.NormalizeOAuthExclusions(input.Provider, input.Models)
		if err != nil {
			return capability.Preview{}, errors.New("invalid_parameters")
		}
		view, revision, err := s.OAuthExcludedModels(ctx)
		if err != nil {
			return capability.Preview{}, err
		}
		before := view[provider]
		if before == nil {
			before = []string{}
		}
		return capability.Preview{Target: provider, Revision: revision, Changes: map[string]any{"provider": provider, "before": before, "after": rules}}, nil
	}, func(ctx context.Context, input SetExcludedModelsInput, revision, _ string) (Done, error) {
		if s.NormalizeOAuthExclusions == nil || s.SetOAuthExcludedModels == nil {
			return Done{}, errors.New("capability_unavailable")
		}
		provider, rules, err := s.NormalizeOAuthExclusions(input.Provider, input.Models)
		if err != nil {
			return Done{}, errors.New("invalid_parameters")
		}
		if err := s.SetOAuthExcludedModels(ctx, provider, rules, revision); err != nil {
			return Done{}, err
		}
		return Done{true}, nil
	}); err != nil {
		return err
	}
	type ProviderList struct {
		Providers []string `json:"providers"`
	}
	if err := read(registry, "oauth_providers", "List supported OAuth login provider identifiers.", func(context.Context, Empty) (ProviderList, error) {
		result := ProviderList{Providers: []string{}}
		for _, provider := range management.OAuthProviders {
			result.Providers = append(result.Providers, provider.ID)
		}
		return result, nil
	}); err != nil {
		return err
	}
	// Login is a browser-only handoff. The capability never receives the OAuth state or URL.
	metadata = Meta("oauth_connect", "Ask the operator to connect an OAuth account privately in OMC.", "write", "high")
	metadata.HumanInput = "oauth"
	type ConnectInput struct {
		Provider string `json:"provider"`
	}
	return capability.Register(registry, metadata, func(_ context.Context, input ConnectInput) (capability.Preview, error) {
		if _, ok := management.LookupOAuthProvider(input.Provider); !ok {
			return capability.Preview{}, errors.New("invalid_parameters")
		}
		return capability.Preview{Target: input.Provider, Revision: input.Provider, Changes: input}, nil
	}, func(_ context.Context, input ConnectInput, revision, _ string) (Done, error) {
		if input.Provider != revision {
			return Done{}, errors.New("resource_conflict")
		}
		return Done{true}, nil
	})
}
