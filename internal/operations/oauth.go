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
