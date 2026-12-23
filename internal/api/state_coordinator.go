package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/configyaml"
	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/operations"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
	"github.com/oh-my-cpa/oh-my-cpa/internal/statecoord"
)

const (
	stateDomainScalars               statecoord.DomainKey = "scalars"
	stateDomainClientKeys            statecoord.DomainKey = "client_keys"
	stateDomainOpenAICompat          statecoord.DomainKey = "openai_compat"
	stateDomainProviderFamilyPrefix                       = "provider_family:"
	stateDomainOAuthAliasesPrefix                         = "oauth_aliases:"
	stateDomainOAuthExclusionsPrefix                      = "oauth_exclusions:"
	stateDomainOAuthErrorRulesPrefix                      = "oauth_error_rules:"
	stateDomainAuthFileStatusPrefix                       = "auth_file_status:"

	// envStateConditionalRefresh controls whether periodic state reconciliation uses
	// lightweight v8 ETag probes instead of full ConfigYAML fetches.
	// Set to "false" or "0" to force a full /v8/management/config.yaml check on every tick.
	envStateConditionalRefresh = "OMCPA_STATE_CONDITIONAL_REFRESH"

	// defaultStateReloadGrace bounds how long StateCoordinator checks v8 runtime
	// credential/API-key slices on an unchanged ETag/304 after a config ETag or
	// revision change so CPA's asynchronous post-save hot reload (which updates
	// runtime-derived auth_index values) converges via v8 reads alone.
	defaultStateReloadGrace = 30 * time.Second

	// defaultStateIdentityRecheckInterval bounds how long a steady-state coordinator
	// stays on pure config-version 304 checks after the 30s post-change reload grace
	// closes, so an unusually slow CPA hot reload still converges automatically.
	defaultStateIdentityRecheckInterval = 2 * time.Minute

	// defaultPushRefreshSafetyInterval bounds how long scheduled coordinator
	// ticks stay silent while CPA's live RESP usage subscription is active and
	// confirmed {"support_refresh":true}. Real-time {"refresh":true} pushes wake
	// reconciliation immediately; this timer is solely a defensive safety net.
	defaultPushRefreshSafetyInterval = 60 * time.Second
)

// StateCoordinatorOptions allows tests to tune worker timing while production uses defaults.
type StateCoordinatorOptions struct {
	DebounceWindow                 time.Duration
	MaxBatchWait                   time.Duration
	RefreshInterval                time.Duration
	ReloadGrace                    time.Duration
	RuntimeIdentityRecheckInterval time.Duration
	Now                            func() time.Time
	DisableConditionalRefresh      bool
}

func isConditionalStateRefreshEnabled(opts StateCoordinatorOptions) bool {
	if opts.DisableConditionalRefresh {
		return false
	}
	raw := strings.TrimSpace(os.Getenv(envStateConditionalRefresh))
	if raw == "" {
		return true
	}
	enabled, err := strconv.ParseBool(raw)
	if err != nil {
		return true
	}
	return enabled
}

type stateRefreshProbe struct {
	revision              string
	storedETag            string
	rawMatchesStoredETag  bool
	storedLayout          string
	viewYAML              string
	safeYAML              string
	runtimeIdentityDigest string
	needsReload           bool
}

type prefetchedConfigState struct {
	configView   map[string]any
	configMeta   management.ResponseMeta
	authFiles    []management.AuthFile
	hasAuthFiles bool
	yamlDoc      string
	yamlMeta     management.ResponseMeta
	hasYAML      bool
}

func extractStateRefreshProbe(state projectedConfigState) stateRefreshProbe {
	return stateRefreshProbe{
		revision:              state.Revision,
		storedETag:            state.StoredETag,
		rawMatchesStoredETag:  state.RawMatchesStoredETag,
		storedLayout:          state.StoredLayout,
		viewYAML:              state.ViewYAML,
		safeYAML:              state.SafeYAML,
		runtimeIdentityDigest: computeRuntimeIdentityDigest(state.ConfigFamilies, state.OpenAICompat, state.AuthFiles),
		needsReload: state.ProviderSliceFailed ||
			state.OAuthAliasesUnavailable ||
			state.OAuthExcludedUnavailable ||
			state.OAuthErrorRulesUnavailable ||
			state.AuthFilesUnavailable,
	}
}

// computeRuntimeIdentityDigest hashes non-secret runtime identity fields
// (auth_index values, enablement state, and counts) so bounded post-edit
// catchup checks detect CPA's asynchronous hot-reload completion via v8 reads
// without retaining secrets.
func computeRuntimeIdentityDigest(
	configFamilies map[management.ConfigKeyFamily][]management.ConfigAPIKey,
	openAICompat []management.OpenAICompatibility,
	authFiles []management.AuthFile,
) string {
	hasher := sha256.New()
	writeField := func(value string) {
		_, _ = hasher.Write([]byte(strconv.Itoa(len(value))))
		_, _ = hasher.Write([]byte{':'})
		_, _ = hasher.Write([]byte(value))
		_, _ = hasher.Write([]byte{'\n'})
	}
	for _, spec := range providerConfigFamilies {
		entries := configFamilies[spec.Family]
		writeField("family:" + string(spec.Family))
		writeField(strconv.Itoa(len(entries)))
		for _, entry := range entries {
			writeField(strings.TrimSpace(entry.AuthIndex))
			writeField(strings.TrimSpace(entry.Prefix))
			writeField(strconv.FormatBool(management.IsExcludedAll(entry.ExcludedModels)))
		}
	}
	writeField("openai-compatibility")
	writeField(strconv.Itoa(len(openAICompat)))
	for _, entry := range openAICompat {
		writeField(strings.TrimSpace(entry.Name))
		writeField(strings.TrimSpace(entry.AuthIndex))
		writeField(strconv.FormatBool(entry.Disabled))
		writeField(strconv.Itoa(len(entry.APIKeyEntries)))
		for _, keyEntry := range entry.APIKeyEntries {
			writeField(strings.TrimSpace(keyEntry.AuthIndex))
		}
	}
	writeField("auth-files")
	writeField(strconv.Itoa(len(authFiles)))
	for _, file := range authFiles {
		writeField(firstNonEmpty(file.Name, file.ID))
		writeField(strings.TrimSpace(file.AuthIndex))
		writeField(strconv.FormatBool(file.Disabled))
	}
	return hex.EncodeToString(hasher.Sum(nil))
}

func runtimeIdentityChanged(ctx context.Context, client *management.Client, probe stateRefreshProbe) (bool, *prefetchedConfigState, error) {
	var (
		wg         sync.WaitGroup
		configView map[string]any
		configMeta management.ResponseMeta
		configErr  error
		authResp   management.AuthFilesResponse
		authErr    error
	)
	wg.Go(func() {
		configView, configMeta, configErr = client.ConfigView(ctx)
	})
	wg.Go(func() {
		authResp, authErr = client.AuthFiles(management.WithFreshAuthFiles(ctx))
	})
	wg.Wait()
	if authErr != nil {
		return false, nil, authErr
	}
	if configErr == nil {
		if apiKeysView, configETag, ok := client.ResolveAuthoritativeAPIKeysView(ctx, configView, configMeta.Header.Get("ETag")); ok {
			families := make(map[management.ConfigKeyFamily][]management.ConfigAPIKey, len(providerConfigFamilies))
			decomposeOK := true
			for _, spec := range providerConfigFamilies {
				entries, err := management.EditableConfigAPIKeysFromView(apiKeysView, configETag, spec.Family)
				if err != nil {
					decomposeOK = false
					break
				}
				families[spec.Family] = entries
			}
			var openAICompat []management.OpenAICompatibility
			if decomposeOK {
				var err error
				openAICompat, err = management.EditableOpenAICompatibilityFromView(apiKeysView, configETag)
				if err != nil {
					decomposeOK = false
				}
			}
			if decomposeOK {
				etagChanged := management.IsStrongETag(probe.storedETag) && management.IsStrongETag(configETag) && configETag != probe.storedETag
				digestChanged := computeRuntimeIdentityDigest(families, openAICompat, authResp.Files) != probe.runtimeIdentityDigest
				return etagChanged || digestChanged, &prefetchedConfigState{
					configView:   configView,
					configMeta:   configMeta,
					authFiles:    authResp.Files,
					hasAuthFiles: true,
				}, nil
			}
		}
	}

	// Legacy or partial gateway response lacking config-version: 8: fall back
	// to subpath reads while reusing the auth files already fetched above.
	var (
		subWG         sync.WaitGroup
		mu            sync.Mutex
		firstErr      error
		familyEntries = make([][]management.ConfigAPIKey, len(providerConfigFamilies))
		openAICompat  []management.OpenAICompatibility
	)
	recordErr := func(err error) {
		if err == nil {
			return
		}
		mu.Lock()
		if firstErr == nil {
			firstErr = err
		}
		mu.Unlock()
	}
	for idx, spec := range providerConfigFamilies {
		subWG.Go(func() {
			entries, err := client.EditableConfigAPIKeys(ctx, spec.Family)
			if err != nil {
				recordErr(err)
				return
			}
			familyEntries[idx] = entries
		})
	}
	subWG.Go(func() {
		entries, err := client.EditableOpenAICompatibility(ctx)
		if err != nil {
			recordErr(err)
			return
		}
		openAICompat = entries
	})
	subWG.Wait()
	if firstErr != nil {
		return false, nil, firstErr
	}
	families := make(map[management.ConfigKeyFamily][]management.ConfigAPIKey, len(providerConfigFamilies))
	for idx, spec := range providerConfigFamilies {
		families[spec.Family] = familyEntries[idx]
	}
	return computeRuntimeIdentityDigest(families, openAICompat, authResp.Files) != probe.runtimeIdentityDigest, nil, nil
}

// Configuration changes can affect every projection derived from CPA, including
// identities whose runtime auth indexes are regenerated by a hot reload.
var stateConfigScopes = []string{
	"management-config", "management-providers", "management-providers-sanitized",
	"management-auth-files", "management-client-keys", "management-routing",
	"management-oauth-model-aliases", "management-oauth-excluded-models",
	"management-oauth-request-scoped-errors",
	"management-logs-status", "management-quota", stateScopeIdentityDirectory,
	"management-plugins", "management-plugin-settings", "management-plugin-store",
}

type pendingScalarEntry struct {
	Value any    `json:"value"`
	Seq   uint64 `json:"seq"`
}

// projectedConfigState holds the in-memory hot projection of CPA configuration slices.
// Instances stored inside statecoord.Coordinator are never mutated in place outside Coordinator.Mutate.
type projectedConfigState struct {
	Scalars                    management.ConfigScalarsDTO                                     `json:"scalars"`
	RoutingSettings            management.RoutingSettings                                      `json:"routing_settings"`
	RawProxyURL                string                                                          `json:"-"`
	RawGitHubToken             string                                                          `json:"-"`
	ManagementKeyCount         int                                                             `json:"-"`
	ProviderKeyCount           int                                                             `json:"-"`
	PendingScalars             map[string]pendingScalarEntry                                   `json:"pending_scalars,omitempty"`
	ScalarSeq                  uint64                                                          `json:"scalar_seq"`
	ViewYAML                   string                                                          `json:"view_yaml"`
	SafeYAML                   string                                                          `json:"safe_yaml"`
	StoredETag                 string                                                          `json:"-"`
	RawMatchesStoredETag       bool                                                            `json:"-"`
	CommittedETag              string                                                          `json:"-"`
	IsBaselineUnknown          bool                                                            `json:"-"`
	Revision                   string                                                          `json:"revision"`
	StoredLayout               string                                                          `json:"stored_layout"`
	ClientKeys                 []string                                                        `json:"client_keys"`
	ConfigFamilies             map[management.ConfigKeyFamily][]management.ConfigAPIKey        `json:"config_families"`
	FailedProviderFamilies     map[management.ConfigKeyFamily]bool                             `json:"failed_provider_families,omitempty"`
	ProviderSliceFailed        bool                                                            `json:"provider_slice_failed,omitempty"`
	OpenAICompat               []management.OpenAICompatibility                                `json:"openai_compat"`
	OpenAISliceFailed          bool                                                            `json:"openai_slice_failed,omitempty"`
	OAuthAliases               map[string][]managementOAuthModelAlias                          `json:"oauth_aliases"`
	OAuthAliasesUnavailable    bool                                                            `json:"oauth_aliases_unavailable,omitempty"`
	OAuthExcluded              map[string][]string                                             `json:"oauth_excluded"`
	OAuthExcludedUnavailable   bool                                                            `json:"oauth_excluded_unavailable,omitempty"`
	OAuthErrorRules            map[string][]ProviderErrorRuleDTO                               `json:"oauth_error_rules"`
	OAuthErrorRulesUnavailable bool                                                            `json:"oauth_error_rules_unavailable,omitempty"`
	AuthFiles                  []management.AuthFile                                           `json:"auth_files"`
	AuthFilesUnavailable       bool                                                            `json:"auth_files_unavailable,omitempty"`
	PendingAuthStatus          map[string]pendingAuthFileStatus                                `json:"pending_auth_status,omitempty"`
	AuthStatusSeq              uint64                                                          `json:"auth_status_seq"`
	PendingOpenAIToggles       map[string]pendingProviderToggle                                `json:"pending_openai_toggles,omitempty"`
	PendingFamilyToggles       map[management.ConfigKeyFamily]map[string]pendingProviderToggle `json:"pending_family_toggles,omitempty"`
	ProviderToggleSeq          uint64                                                          `json:"provider_toggle_seq"`
}

type pendingProviderToggle struct {
	Disabled                    bool     `json:"disabled"`
	Seq                         uint64   `json:"seq"`
	ExpectedMembers             []string `json:"expected_members,omitempty"`
	ExpectedKeyFingerprints     []string `json:"expected_key_fingerprints,omitempty"`
	ExpectedEndpointFingerprint string   `json:"expected_endpoint_fingerprint,omitempty"`
	// ExpectedMemberScope carries the toggle-invariant ConfigKeyMemberIdentityScope
	// (bound to exact raw BaseURL) captured when a native family toggle was
	// admitted (in-memory only, never persisted), so a positional "idx:N"
	// selector for a keyless credential or a replacement credential differing
	// in any field can never be matched on rebase or flush.
	ExpectedMemberScope string `json:"-"`
}

func clonePendingProviderToggles(src map[string]pendingProviderToggle) map[string]pendingProviderToggle {
	if src == nil {
		return nil
	}
	dst := make(map[string]pendingProviderToggle, len(src))
	for k, v := range src {
		v.ExpectedMembers = slices.Clone(v.ExpectedMembers)
		v.ExpectedKeyFingerprints = slices.Clone(v.ExpectedKeyFingerprints)
		dst[k] = v
	}
	return dst
}

type pendingAuthFileStatus struct {
	Name      string `json:"name"`
	AuthIndex string `json:"auth_index"`
	Disabled  bool   `json:"disabled"`
	Seq       uint64 `json:"seq"`
}

var errStateSliceUnavailable = errors.New("projected configuration slice is unavailable")

func encodeAuthFileSelector(name, authIndex string) string {
	return strconv.Itoa(len(name)) + ":" + name + "|" + authIndex
}

// SafeProviderStatusDTO exposes non-secret enablement state for reconciliation payloads.
type SafeProviderStatusDTO struct {
	ID        string `json:"id"`
	Family    string `json:"family"`
	Disabled  bool   `json:"disabled"`
	AuthIndex string `json:"auth_index,omitempty"`
}

// SafeAuthFileStatusDTO exposes non-secret OAuth credential enablement state for reconciliation payloads.
type SafeAuthFileStatusDTO struct {
	Name      string `json:"name"`
	AuthIndex string `json:"auth_index,omitempty"`
	Disabled  bool   `json:"disabled"`
}

// SafeProjectedStateDTO is the secret-free state projection returned by GET /api/v1/management/state
// and embedded inside SSE sync_error events for immediate authoritative reconciliation.
type SafeProjectedStateDTO struct {
	Revision                 string                                 `json:"revision"`
	StoredLayout             string                                 `json:"stored_layout"`
	Scalars                  management.ConfigScalarsDTO            `json:"scalars"`
	SupportedKeys            []string                               `json:"supported_keys"`
	ClientKeysTotal          int                                    `json:"client_keys_total"`
	ProviderStatuses         []SafeProviderStatusDTO                `json:"provider_statuses"`
	AuthFileStatuses         []SafeAuthFileStatusDTO                `json:"auth_file_statuses"`
	OAuthModelAliases        map[string][]managementOAuthModelAlias `json:"oauth_model_aliases"`
	OAuthExcludedModels      map[string][]string                    `json:"oauth_excluded_models"`
	OAuthRequestScopedErrors map[string][]ProviderErrorRuleDTO      `json:"oauth_request_scoped_errors"`
}

func cloneConfigAPIKeys(src []management.ConfigAPIKey) []management.ConfigAPIKey {
	return management.CloneConfigAPIKeys(src)
}

func cloneOpenAICompatEntries(src []management.OpenAICompatibility) []management.OpenAICompatibility {
	return management.CloneOpenAICompatibility(src)
}

func cloneProjectedConfigState(src projectedConfigState) projectedConfigState {
	families := make(map[management.ConfigKeyFamily][]management.ConfigAPIKey, len(src.ConfigFamilies))
	for family, list := range src.ConfigFamilies {
		families[family] = cloneConfigAPIKeys(list)
	}
	aliases := make(map[string][]managementOAuthModelAlias, len(src.OAuthAliases))
	for provider, list := range src.OAuthAliases {
		copied := make([]managementOAuthModelAlias, len(list))
		for i, item := range list {
			copied[i] = item
			if item.OpenAPI != nil {
				flag := *item.OpenAPI
				copied[i].OpenAPI = &flag
			}
		}
		aliases[provider] = copied
	}
	excluded := make(map[string][]string, len(src.OAuthExcluded))
	for provider, rules := range src.OAuthExcluded {
		excluded[provider] = slices.Clone(rules)
	}
	errorRules := cloneOAuthErrorRulesMap(src.OAuthErrorRules)
	familyToggles := make(map[management.ConfigKeyFamily]map[string]pendingProviderToggle, len(src.PendingFamilyToggles))
	for fam, m := range src.PendingFamilyToggles {
		familyToggles[fam] = clonePendingProviderToggles(m)
	}
	return projectedConfigState{
		Scalars:                    src.Scalars,
		RoutingSettings:            src.RoutingSettings,
		RawProxyURL:                src.RawProxyURL,
		RawGitHubToken:             src.RawGitHubToken,
		ManagementKeyCount:         src.ManagementKeyCount,
		ProviderKeyCount:           src.ProviderKeyCount,
		PendingScalars:             maps.Clone(src.PendingScalars),
		ScalarSeq:                  src.ScalarSeq,
		ViewYAML:                   src.ViewYAML,
		SafeYAML:                   src.SafeYAML,
		Revision:                   src.Revision,
		StoredETag:                 src.StoredETag,
		RawMatchesStoredETag:       src.RawMatchesStoredETag,
		CommittedETag:              src.CommittedETag,
		IsBaselineUnknown:          src.IsBaselineUnknown,
		StoredLayout:               src.StoredLayout,
		ClientKeys:                 slices.Clone(src.ClientKeys),
		ConfigFamilies:             families,
		FailedProviderFamilies:     maps.Clone(src.FailedProviderFamilies),
		ProviderSliceFailed:        src.ProviderSliceFailed,
		OpenAICompat:               cloneOpenAICompatEntries(src.OpenAICompat),
		OpenAISliceFailed:          src.OpenAISliceFailed,
		OAuthAliases:               aliases,
		OAuthAliasesUnavailable:    src.OAuthAliasesUnavailable,
		OAuthExcluded:              excluded,
		OAuthExcludedUnavailable:   src.OAuthExcludedUnavailable,
		OAuthErrorRules:            errorRules,
		OAuthErrorRulesUnavailable: src.OAuthErrorRulesUnavailable,
		AuthFiles:                  management.CloneAuthFiles(src.AuthFiles),
		AuthFilesUnavailable:       src.AuthFilesUnavailable,
		PendingAuthStatus:          maps.Clone(src.PendingAuthStatus),
		AuthStatusSeq:              src.AuthStatusSeq,
		PendingOpenAIToggles:       clonePendingProviderToggles(src.PendingOpenAIToggles),
		PendingFamilyToggles:       familyToggles,
		ProviderToggleSeq:          src.ProviderToggleSeq,
	}
}

func buildSafeProjectedStateDTO(state projectedConfigState) SafeProjectedStateDTO {
	statuses := make([]SafeProviderStatusDTO, 0)
	for _, spec := range providerConfigFamilies {
		for index, entry := range state.ConfigFamilies[spec.Family] {
			statuses = append(statuses, SafeProviderStatusDTO{
				ID:        fmt.Sprintf("%s%d", spec.IDPrefix, index),
				Family:    string(spec.Family),
				Disabled:  management.IsExcludedAll(entry.ExcludedModels),
				AuthIndex: entry.AuthIndex,
			})
		}
	}
	for index, entry := range state.OpenAICompat {
		statuses = append(statuses, SafeProviderStatusDTO{
			ID:       fmt.Sprintf("%s%d", openAICompatIDPrefix, index),
			Family:   openAICompatibilityFamily,
			Disabled: entry.Disabled,
		})
	}
	aliases := make(map[string][]managementOAuthModelAlias, len(state.OAuthAliases))
	for provider, list := range state.OAuthAliases {
		copied := make([]managementOAuthModelAlias, len(list))
		for i, item := range list {
			copied[i] = item
			if item.OpenAPI != nil {
				flag := *item.OpenAPI
				copied[i].OpenAPI = &flag
			}
		}
		aliases[provider] = copied
	}
	excluded := make(map[string][]string, len(state.OAuthExcluded))
	for provider, rules := range state.OAuthExcluded {
		excluded[provider] = slices.Clone(rules)
	}
	authStatuses := make([]SafeAuthFileStatusDTO, 0, len(state.AuthFiles))
	for _, file := range state.AuthFiles {
		name := firstNonEmpty(file.Name, file.ID)
		if name == "" {
			continue
		}
		authStatuses = append(authStatuses, SafeAuthFileStatusDTO{
			Name:      name,
			AuthIndex: file.AuthIndex,
			Disabled:  file.Disabled,
		})
	}
	var errorRules map[string][]ProviderErrorRuleDTO
	if !state.OAuthErrorRulesUnavailable {
		errorRules = cloneOAuthErrorRulesMap(state.OAuthErrorRules)
	}
	return SafeProjectedStateDTO{
		Revision:                 state.Revision,
		StoredLayout:             state.StoredLayout,
		Scalars:                  state.Scalars,
		SupportedKeys:            management.KnownScalarKeys(),
		ClientKeysTotal:          len(state.ClientKeys),
		ProviderStatuses:         statuses,
		AuthFileStatuses:         authStatuses,
		OAuthModelAliases:        aliases,
		OAuthExcludedModels:      excluded,
		OAuthRequestScopedErrors: errorRules,
	}
}

// EnableStateCoordinator initializes the in-memory state projection coordinator,
// registers all write-behind configuration domains, performs best-effort startup
// bootstrap, and starts the single serialized 250ms debounce flusher.
func (h *Handler) EnableStateCoordinator(ctx context.Context, opts StateCoordinatorOptions) error {
	if h == nil {
		return nil
	}
	var stateSecretsMu sync.Mutex
	var lastSecretVersion uint64
	var lastViewYAML string
	var knownSecrets []string
	conditionalRefresh := isConditionalStateRefreshEnabled(opts)
	reloadGrace := opts.ReloadGrace
	if reloadGrace <= 0 {
		reloadGrace = defaultStateReloadGrace
	}
	identityRecheckInterval := opts.RuntimeIdentityRecheckInterval
	if identityRecheckInterval == 0 {
		identityRecheckInterval = defaultStateIdentityRecheckInterval
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	var coord *statecoord.Coordinator[projectedConfigState]
	var reloadGraceMu sync.Mutex
	var hasBaseline bool
	var lastBaselineGen uint64
	var lastBaselineETag string
	var lastBaselineRevision string
	var lastCommittedETag string
	var reloadGraceUntil time.Time
	var lastIdentityCheckAt time.Time
	var lastPushSafetyCheckAt time.Time
	var identityCheckPending bool
	effectiveRefreshInterval := opts.RefreshInterval
	if effectiveRefreshInterval <= 0 {
		effectiveRefreshInterval = statecoord.DefaultRefreshInterval
	}
	useWallClock := opts.Now == nil
	checkRuntimeIdentity := func(ctx context.Context, client *management.Client, probe stateRefreshProbe, preparedBaselineGen uint64, force bool) (projectedConfigState, bool, error) {
		checkStartedAt := nowFn()
		reloadGraceMu.Lock()
		pending := identityCheckPending
		until := reloadGraceUntil
		lastCheck := lastIdentityCheckAt
		genMatches := lastBaselineGen == preparedBaselineGen && coord.BaselineGen() == preparedBaselineGen
		duePeriodic := !pending && identityRecheckInterval > 0 &&
			(lastCheck.IsZero() || !checkStartedAt.Before(lastCheck.Add(identityRecheckInterval)))
		shouldCheck := genMatches && (force || pending || duePeriodic)
		reloadGraceMu.Unlock()
		if !shouldCheck {
			return projectedConfigState{}, false, nil
		}
		changed, prefetched, err := runtimeIdentityChanged(ctx, client, probe)
		if err != nil {
			return projectedConfigState{}, false, err
		}
		// Atomically guard grace-window and periodic-recheck timestamp updates
		// against Coordinator's baseline generation (lock order: c.mu -> reloadGraceMu)
		// so a concurrent baseline commit cannot have its grace closed by a stale check.
		coord.DoIfBaselineGen(preparedBaselineGen, func() {
			reloadGraceMu.Lock()
			defer reloadGraceMu.Unlock()
			if lastBaselineGen != preparedBaselineGen {
				return
			}
			if !changed {
				lastIdentityCheckAt = checkStartedAt
				if pending && (force || until.IsZero() || !checkStartedAt.Before(until)) {
					reloadGraceUntil = time.Time{}
					identityCheckPending = false
				}
			}
		})
		if !changed {
			return projectedConfigState{}, false, nil
		}
		fresh, loadErr := h.loadUpstreamProjectedStateWithBase(ctx, &probe, prefetched, false)
		if loadErr != nil {
			return projectedConfigState{}, false, loadErr
		}
		return fresh, true, nil
	}

	fullConfigCheck := func(ctx context.Context, client *management.Client, probe stateRefreshProbe) (bool, error) {
		yamlDoc, meta, err := client.ConfigYAMLWithMeta(ctx)
		if err != nil {
			return false, err
		}
		if configyaml.ComputeRevision(yamlDoc) != probe.revision || probe.needsReload {
			return true, nil
		}
		respETag := strings.TrimSpace(meta.Header.Get("ETag"))
		if management.IsStrongETag(probe.storedETag) && management.IsStrongETag(respETag) && respETag != probe.storedETag {
			return true, nil
		}
		return false, nil
	}

	collectSecrets := func(s projectedConfigState) []string {
		seen := make(map[string]struct{})
		add := func(raw string) {
			trimmed := strings.TrimSpace(raw)
			if trimmed != "" {
				seen[trimmed] = struct{}{}
			}
		}
		if s.Scalars.ProxyURL != "" {
			add(s.Scalars.ProxyURL)
		}
		if entry, ok := s.PendingScalars["proxy_url"]; ok {
			if proxyStr, isStr := entry.Value.(string); isStr {
				add(proxyStr)
			}
		}
		for _, k := range s.ClientKeys {
			add(k)
		}
		for _, list := range s.ConfigFamilies {
			for _, entry := range list {
				add(entry.APIKey)
				add(entry.ProxyURL)
				for _, headerVal := range entry.Headers {
					add(headerVal)
				}
			}
		}
		for _, entry := range s.OpenAICompat {
			for _, k := range entry.LegacyAPIKeys {
				add(k)
			}
			for _, ke := range entry.APIKeyEntries {
				add(ke.APIKey)
				add(ke.ProxyURL)
			}
			for _, headerVal := range entry.Headers {
				add(headerVal)
			}
		}
		out := make([]string, 0, len(seen))
		for secret := range seen {
			out = append(out, secret)
		}
		// Replace longer secrets first so shared prefixes cannot leave suffixes exposed.
		sort.Slice(out, func(i, j int) bool { return len(out[i]) > len(out[j]) })
		return out
	}

	coord = statecoord.New(statecoord.Options[projectedConfigState]{
		DebounceWindow:  opts.DebounceWindow,
		MaxBatchWait:    opts.MaxBatchWait,
		RefreshInterval: opts.RefreshInterval,
		RefreshScopes:   slices.Clone(stateConfigScopes),
		Logger:          h.logger,
		Load: func(loadCtx context.Context) (projectedConfigState, error) {
			return h.loadUpstreamProjectedState(loadCtx)
		},
		OnCommit: func(committed projectedConfigState, baselineGen uint64) {
			secrets := collectSecrets(committed)
			stateSecretsMu.Lock()
			if baselineGen >= lastSecretVersion {
				lastSecretVersion = baselineGen
				lastViewYAML = committed.ViewYAML
				knownSecrets = secrets
			}
			stateSecretsMu.Unlock()

			reloadGraceMu.Lock()
			if baselineGen >= lastBaselineGen {
				now := nowFn()
				lastBaselineGen = baselineGen
				lastIdentityCheckAt = now
				lastPushSafetyCheckAt = now
				if !hasBaseline {
					hasBaseline = true
					lastBaselineETag = committed.StoredETag
					lastBaselineRevision = committed.Revision
					lastCommittedETag = committed.CommittedETag
					// Arm the bounded grace window on cold startup too, so OMC
					// still converges if it boots while CPA is mid-hot-reload.
					reloadGraceUntil = now.Add(reloadGrace)
					identityCheckPending = true
				} else {
					configTransitioned := committed.StoredETag != lastBaselineETag ||
						committed.Revision != lastBaselineRevision ||
						(committed.CommittedETag != "" && committed.CommittedETag != lastCommittedETag)
					if configTransitioned {
						lastBaselineETag = committed.StoredETag
						lastBaselineRevision = committed.Revision
						if committed.CommittedETag != "" {
							lastCommittedETag = committed.CommittedETag
						}
						reloadGraceUntil = now.Add(reloadGrace)
						identityCheckPending = true
					}
				}
			}
			reloadGraceMu.Unlock()
		},
		Clone: cloneProjectedConfigState,
		ProjectSafe: func(state projectedConfigState, _ uint64) any {
			return buildSafeProjectedStateDTO(state)
		},
		ScrubError: func(err error, snapshot projectedConfigState) (string, string) {
			stateSecretsMu.Lock()
			yamlCopy := lastViewYAML
			secretsCopy := slices.Clone(knownSecrets)
			stateSecretsMu.Unlock()
			if yamlCopy == "" {
				yamlCopy = snapshot.ViewYAML
			}
			snapshotSecrets := collectSecrets(snapshot)
			combinedSecrets := make([]string, 0, len(secretsCopy)+len(snapshotSecrets))
			seen := make(map[string]struct{}, len(secretsCopy)+len(snapshotSecrets))
			for _, sec := range append(secretsCopy, snapshotSecrets...) {
				if _, exists := seen[sec]; !exists {
					seen[sec] = struct{}{}
					combinedSecrets = append(combinedSecrets, sec)
				}
			}
			sort.Slice(combinedSecrets, func(i, j int) bool { return len(combinedSecrets[i]) > len(combinedSecrets[j]) })

			scrubbed := scrubConfigRejection(err, yamlCopy)
			_, code, message, _ := classifyCPAFacadeError(scrubbed)
			message = configyaml.ScrubStoredSecrets(message, yamlCopy)
			if snapshot.ViewYAML != "" && snapshot.ViewYAML != yamlCopy {
				message = configyaml.ScrubStoredSecrets(message, snapshot.ViewYAML)
			}
			for _, secret := range combinedSecrets {
				message = strings.ReplaceAll(message, secret, "[hidden]")
			}
			return code, message
		},
		WithWriteGate: func(gateCtx context.Context, fn func(context.Context) error) error {
			if err := h.providerWrites.acquire(gateCtx); err != nil {
				return err
			}
			defer h.providerWrites.release()
			h.configMu.Lock()
			defer h.configMu.Unlock()
			return fn(h.trackCoordinatorWrites(gateCtx))
		},
		IsWriteActive: func() bool {
			return h.providerWrites.isBusy()
		},
		OnDomainOutcome: func(rec statecoord.PendingAuditRecord, flushErr error, _ projectedConfigState) {
			h.recordDeferredDomainAudit(rec, flushErr)
		},
		BeforeFlush: func(ctx context.Context, snapshot *projectedConfigState, domains []statecoord.DomainKey) error {
			if snapshot.IsBaselineUnknown {
				fresh, err := h.loadUpstreamProjectedState(ctx)
				if err != nil {
					return err
				}
				// Only a receipt for our accepted save can distinguish recovery from
				// an intervening external write. Older gateways fail closed here.
				if snapshot.CommittedETag == "" || fresh.StoredETag != snapshot.CommittedETag {
					return management.ErrConfigChanged
				}
				h.stateCoord.UpdateBaseline(func(state *projectedConfigState, dirty []statecoord.DomainKey) {
					*state = rebaseProjectedConfigState(fresh, *state, dirty)
				})
				*snapshot = rebaseProjectedConfigState(fresh, *snapshot, domains)
			}
			// Every registered domain writer calls keepStoredConfigChecked before
			// mutating upstream state. When the baseline proved that ?raw=true
			// shares the exact same strong SHA-256 ETag as /config.yaml (always
			// true on real CPA v8.1.29+) and ctx carries a verification slot,
			// enforce exact SHA-256 ETag equality on that pre-write ?raw=true read
			// instead of spending a separate GET /v8/management/config.yaml round trip.
			if snapshot.RawMatchesStoredETag && management.IsStrongETag(snapshot.StoredETag) && management.SetExpectedStoredETag(ctx, snapshot.StoredETag) {
				return nil
			}
			client, err := h.capabilityClient(ctx)
			if err != nil {
				return err
			}
			return h.ensureSnapshotRevisionMatchesUpstream(ctx, client, snapshot.Revision)
		},
		AfterFlush: func(ctx context.Context, domains []statecoord.DomainKey) {
			h.afterConfigWriteSideEffects()
			if h.shouldRefreshAuthFilesOnlyAfterFlush(domains) {
				h.refreshCoordinatorAuthFilesBaseline(ctx)
				return
			}
			h.refreshCoordinatorBaseline(ctx)
		},
		PrepareRefresh: func(state projectedConfigState, preparedBaselineGen uint64) func(context.Context) (projectedConfigState, bool, error) {
			probe := extractStateRefreshProbe(state)
			return func(ctx context.Context) (projectedConfigState, bool, error) {
				isScheduled := statecoord.IsScheduledRefresh(ctx)
				isPush := statecoord.IsPushRefresh(ctx)
				pushActive := h.isCPAPushRefreshActive()

				// When CPA's live RESP subscription confirmed {"support_refresh":true},
				// real-time {"refresh":true} frames wake reconciliation immediately on
				// every reload or auth-file mutation; scheduled ticks drop to a 60s
				// defensive safety net so idle gateways receive zero 5s polls.
				if isScheduled && !probe.needsReload && pushActive {
					now := nowFn()
					reloadGraceMu.Lock()
					lastSafety := lastPushSafetyCheckAt
					reloadGraceMu.Unlock()
					if !lastSafety.IsZero() && now.Before(lastSafety.Add(defaultPushRefreshSafetyInterval)) {
						return projectedConfigState{}, false, nil
					}
				}

				if probe.needsReload {
					fresh, err := h.loadUpstreamProjectedStateWithBase(ctx, &probe, nil, false)
					if err != nil {
						return projectedConfigState{}, false, err
					}
					return fresh, true, nil
				}

				client, err := h.capabilityClient(ctx)
				if err != nil {
					return projectedConfigState{}, false, err
				}

				recordSafetyCheck := func() {
					if isScheduled && pushActive {
						reloadGraceMu.Lock()
						if lastBaselineGen == preparedBaselineGen {
							lastPushSafetyCheckAt = nowFn()
						}
						reloadGraceMu.Unlock()
					}
				}

				if !conditionalRefresh || !management.IsStrongETag(probe.storedETag) {
					changed, err := fullConfigCheck(ctx, client, probe)
					if err != nil {
						return projectedConfigState{}, false, err
					}
					if changed {
						fresh, loadErr := h.loadUpstreamProjectedStateWithBase(ctx, &probe, nil, false)
						if loadErr != nil {
							return projectedConfigState{}, false, loadErr
						}
						return fresh, true, nil
					}
					fresh, idChanged, idErr := checkRuntimeIdentity(ctx, client, probe, preparedBaselineGen, isPush)
					if idErr == nil && !idChanged {
						recordSafetyCheck()
					}
					return fresh, idChanged, idErr
				}

				// On scheduled ticks, if another organic config read (ConfigView /
				// ConfigYAML) already verified the exact same strong ETag within the
				// refresh interval, skip the redundant ConfigETagCheck probe.
				if isScheduled && useWallClock && !pushActive {
					if obsETag, obsAt := client.LastObservedConfigETag(); obsETag == probe.storedETag && !obsAt.IsZero() && time.Since(obsAt) < effectiveRefreshInterval {
						return checkRuntimeIdentity(ctx, client, probe, preparedBaselineGen, false)
					}
				}

				etagResult, err := client.ConfigETagCheck(ctx, probe.storedETag)
				if err != nil {
					return projectedConfigState{}, false, err
				}
				if !etagResult.Reliable {
					changed, err := fullConfigCheck(ctx, client, probe)
					if err != nil {
						return projectedConfigState{}, false, err
					}
					if changed {
						fresh, loadErr := h.loadUpstreamProjectedStateWithBase(ctx, &probe, nil, false)
						if loadErr != nil {
							return projectedConfigState{}, false, loadErr
						}
						return fresh, true, nil
					}
					fresh, idChanged, idErr := checkRuntimeIdentity(ctx, client, probe, preparedBaselineGen, isPush)
					if idErr == nil && !idChanged {
						recordSafetyCheck()
					}
					return fresh, idChanged, idErr
				}
				if etagResult.Changed {
					fresh, loadErr := h.loadUpstreamProjectedStateWithBase(ctx, &probe, nil, false)
					if loadErr != nil {
						return projectedConfigState{}, false, loadErr
					}
					return fresh, true, nil
				}
				fresh, idChanged, idErr := checkRuntimeIdentity(ctx, client, probe, preparedBaselineGen, isPush)
				if idErr == nil && !idChanged {
					recordSafetyCheck()
				}
				return fresh, idChanged, idErr
			}
		},
		AfterRefresh: h.afterConfigWriteSideEffects,
	})

	h.registerCoordinatorDomains(coord)
	h.stateCoord = coord

	var bootErr error
	if ctx != nil {
		bootErr = coord.Bootstrap(ctx)
		if bootErr != nil {
			h.logger.Debug("state coordinator cold bootstrap deferred to lazy singleflight load", "reason", bootErr.Error())
		}
	}
	coord.Start()
	return bootErr
}

func (h *Handler) ensureSnapshotRevisionMatchesUpstream(ctx context.Context, client *management.Client, expectedRevision string) error {
	if strings.TrimSpace(expectedRevision) == "" {
		return nil
	}
	currentYAML, err := client.ConfigYAML(ctx)
	if err != nil {
		return err
	}
	currentRev := configyaml.ComputeRevision(currentYAML)
	if !strings.EqualFold(expectedRevision, currentRev) {
		return management.ErrConfigChanged
	}
	return nil
}

func (h *Handler) registerCoordinatorDomains(coord *statecoord.Coordinator[projectedConfigState]) {
	// 1. Scalar settings: coalesces multiple scalar edits inside 250ms into a single ApplyConfigChanges write.
	coord.RegisterDomain(stateDomainScalars, statecoord.DomainSpec[projectedConfigState]{
		Order:  10,
		Scopes: []string{"management-config", "management-routing", "management-logs-status"},
		Flush: func(ctx context.Context, _ statecoord.DomainKey, snapshot projectedConfigState) error {
			if len(snapshot.PendingScalars) == 0 {
				return nil
			}
			client, err := h.capabilityClient(ctx)
			if err != nil {
				return err
			}
			keys := make([]string, 0, len(snapshot.PendingScalars))
			for key := range snapshot.PendingScalars {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			changes := make([]management.ConfigChange, 0, len(keys))
			for _, key := range keys {
				change, changeErr := management.ScalarConfigChange(key, snapshot.PendingScalars[key].Value)
				if changeErr != nil {
					return changeErr
				}
				changes = append(changes, change)
			}
			return client.ApplyConfigChanges(management.WithBackupReason(ctx, management.BackupReasonConfigChanges), changes)
		},
		CleanPending: func(state *projectedConfigState, _ statecoord.DomainKey, flushed projectedConfigState) {
			for key, flushedEntry := range flushed.PendingScalars {
				if cur, ok := state.PendingScalars[key]; ok && cur.Seq <= flushedEntry.Seq {
					// Apply committed overlapping scalars only when no newer edit superseded them.
					management.ApplyScalarToRoutingSettings(&state.RoutingSettings, key, flushedEntry.Value)
					delete(state.PendingScalars, key)
				}
			}
		},
	})

	// 2. Gateway caller API keys: coalesces rapid key creates/edits/deletes into one UpdateClientAPIKeys write.
	coord.RegisterDomain(stateDomainClientKeys, statecoord.DomainSpec[projectedConfigState]{
		Order:  20,
		Scopes: []string{"management-client-keys", "management-config"},
		Flush: func(ctx context.Context, _ statecoord.DomainKey, snapshot projectedConfigState) error {
			client, err := h.capabilityClient(ctx)
			if err != nil {
				return err
			}
			h.invalidateClientKeyCatalog()
			return client.UpdateClientAPIKeys(ctx, snapshot.ClientKeys)
		},
	})

	// 3. OpenAI-compatibility provider status toggles: reads fresh editable entries inside the gate
	// and overlays only pending status toggles so concurrent structural edits (BaseURL, routing priority/weights)
	// are never overwritten.
	coord.RegisterDomain(stateDomainOpenAICompat, statecoord.DomainSpec[projectedConfigState]{
		Order:  30,
		Scopes: []string{"management-providers", "management-providers-sanitized", "management-routing", "management-config", stateScopeIdentityDirectory},
		Flush: func(ctx context.Context, _ statecoord.DomainKey, snapshot projectedConfigState) error {
			if len(snapshot.PendingOpenAIToggles) == 0 {
				return nil
			}
			client, err := h.capabilityClient(ctx)
			if err != nil {
				return err
			}
			if err := h.reconcilePendingConnectionRemapsLocked(ctx, openAICompatibilityFamily); err != nil {
				return err
			}
			liveEntries, err := client.EditableOpenAICompatibility(ctx)
			if err != nil {
				return err
			}
			for targetKey, toggle := range snapshot.PendingOpenAIToggles {
				matches := 0
				var matchedIdx int
				for idx := range liveEntries {
					key := openAIToggleSelector(idx, liveEntries[idx].Name)
					if key == targetKey || (strings.HasPrefix(targetKey, "name:") && "name:"+strings.TrimSpace(liveEntries[idx].Name) == targetKey) {
						matchedIdx = idx
						matches++
					}
				}
				if matches != 1 {
					return management.ErrConfigChanged
				}
				if len(toggle.ExpectedMembers) > 0 || toggle.ExpectedEndpointFingerprint != "" {
					liveEndpointFP := providerEndpointFingerprint(h.cipher, management.ConfigKeyFamily(openAICompatibilityFamily), liveEntries[matchedIdx].BaseURL)
					if liveEndpointFP != toggle.ExpectedEndpointFingerprint {
						return newProviderWriteErrorWithCode(http.StatusConflict, "provider endpoint changed before toggle was applied", providerStaleIdentityCode)
					}
				}
				if len(toggle.ExpectedMembers) > 0 {
					actualTokens := h.openAICompatMemberTokens(liveEntries[matchedIdx])
					if err := verifyConnectionMembership(actualTokens, "", toggle.ExpectedMembers, false); err != nil {
						liveFPs := h.openAICompatStoredKeyFingerprints(liveEntries[matchedIdx])
						if len(toggle.ExpectedKeyFingerprints) == 0 ||
							!slices.Equal(liveFPs, toggle.ExpectedKeyFingerprints) ||
							!isSelfToggleTokenTransition(actualTokens, toggle.ExpectedMembers) {
							return err
						}
					}
				}
				liveEntries[matchedIdx].Disabled = toggle.Disabled
			}
			if err := client.UpdateOpenAICompatibility(ctx, liveEntries); err != nil {
				return err
			}
			h.providerKeyMasks.invalidate()
			h.identityArchive.reset()
			return nil
		},
		CleanPending: func(state *projectedConfigState, _ statecoord.DomainKey, flushed projectedConfigState) {
			for k, entry := range flushed.PendingOpenAIToggles {
				if cur, ok := state.PendingOpenAIToggles[k]; ok && cur.Seq <= entry.Seq {
					delete(state.PendingOpenAIToggles, k)
				}
			}
		},
	})

	// 4. Per-family config API-key provider status toggles (codex, claude, gemini, meta, xai, vertex, interactions):
	// reads fresh editable family entries inside the gate and overlays only ExcludedModels status toggles.
	coord.RegisterDomainPrefix(stateDomainProviderFamilyPrefix, statecoord.DomainSpec[projectedConfigState]{
		Order:  35,
		Scopes: []string{"management-providers", "management-providers-sanitized", "management-routing", "management-config", stateScopeIdentityDirectory},
		Flush: func(ctx context.Context, key statecoord.DomainKey, snapshot projectedConfigState) error {
			family := management.ConfigKeyFamily(strings.TrimPrefix(string(key), stateDomainProviderFamilyPrefix))
			pendingMap := snapshot.PendingFamilyToggles[family]
			if len(pendingMap) == 0 {
				return nil
			}
			client, err := h.capabilityClient(ctx)
			if err != nil {
				return err
			}
			if err := h.reconcilePendingConnectionRemapsLocked(ctx, string(family)); err != nil {
				return err
			}
			liveEntries, err := client.EditableConfigAPIKeys(ctx, family)
			if err != nil {
				return err
			}
			targetKeys := make([]string, 0, len(pendingMap))
			for targetKey := range pendingMap {
				targetKeys = append(targetKeys, targetKey)
			}
			sort.Slice(targetKeys, func(i, j int) bool {
				left, right := pendingMap[targetKeys[i]], pendingMap[targetKeys[j]]
				if left.Seq != right.Seq {
					return left.Seq < right.Seq
				}
				return targetKeys[i] < targetKeys[j]
			})
			succeededMembers := make(map[string]bool, len(targetKeys))
			failedMembers := make(map[string]error)
			appliedCount := 0
			for _, targetKey := range targetKeys {
				toggle := pendingMap[targetKey]
				memberScope := toggle.ExpectedMemberScope
				if memberScope == "" {
					memberScope = familyToggleTargetScope(family, snapshot.ConfigFamilies[family], targetKey)
				}
				memberKey := ""
				if memberScope != "" {
					memberKey = familyToggleScopeKey(memberScope)
				}
				idx, ok := familyToggleTarget(family, snapshot.ConfigFamilies[family], liveEntries, targetKey, toggle.ExpectedMemberScope)
				if !ok {
					if memberKey != "" {
						failedMembers[memberKey] = management.ErrConfigChanged
					} else {
						failedMembers[targetKey] = management.ErrConfigChanged
					}
					continue
				}
				candidate := liveEntries[idx].Clone()
				candidate.ExcludedModels = management.SetExcludedAll(candidate.ExcludedModels, toggle.Disabled)
				others := make([]management.ConfigAPIKey, 0, len(liveEntries)-1)
				others = append(others, liveEntries[:idx]...)
				others = append(others, liveEntries[idx+1:]...)
				if hasIndistinguishableVisibleSibling(family, []management.ConfigAPIKey{candidate}, others) {
					if memberKey != "" {
						failedMembers[memberKey] = management.ErrConfigChanged
					} else {
						failedMembers[targetKey] = management.ErrConfigChanged
					}
					continue
				}
				liveEntries[idx].ExcludedModels = candidate.ExcludedModels
				if memberKey != "" {
					succeededMembers[memberKey] = true
				}
				appliedCount++
			}
			if appliedCount > 0 {
				if err := client.UpdateConfigAPIKeys(ctx, family, liveEntries); err != nil {
					return err
				}
				h.providerKeyMasks.invalidate()
				h.identityArchive.reset()
			}
			if len(failedMembers) > 0 {
				if appliedCount > 0 {
					return &statecoord.PartialFlushError{
						Err:              management.ErrConfigChanged,
						SucceededMembers: succeededMembers,
						FailedMembers:    failedMembers,
					}
				}
				return management.ErrConfigChanged
			}
			return nil
		},
		CleanPending: func(state *projectedConfigState, key statecoord.DomainKey, flushed projectedConfigState) {
			family := management.ConfigKeyFamily(strings.TrimPrefix(string(key), stateDomainProviderFamilyPrefix))
			flushedMap := flushed.PendingFamilyToggles[family]
			curMap := state.PendingFamilyToggles[family]
			if curMap == nil {
				return
			}
			for k, entry := range flushedMap {
				if cur, ok := curMap[k]; ok && cur.Seq <= entry.Seq {
					delete(curMap, k)
				}
			}
		},
	})

	// 5. Global OAuth model alias rules per provider.
	coord.RegisterDomainPrefix(stateDomainOAuthAliasesPrefix, statecoord.DomainSpec[projectedConfigState]{
		Order:  40,
		Scopes: []string{"management-oauth-model-aliases", "management-config"},
		Flush: func(ctx context.Context, key statecoord.DomainKey, snapshot projectedConfigState) error {
			provider := strings.TrimPrefix(string(key), stateDomainOAuthAliasesPrefix)
			client, err := h.capabilityClient(ctx)
			if err != nil {
				return err
			}
			aliases := snapshot.OAuthAliases[provider]
			if err := client.PatchOAuthModelAliases(ctx, provider, managementOAuthModelAliasesToCPA(aliases)); err != nil {
				return err
			}
			serverAliases, err := client.OAuthModelAliases(ctx)
			if err != nil {
				return err
			}
			projected, err := projectManagementOAuthModelAliases(serverAliases)
			if err != nil {
				return err
			}
			current, exists := projected[provider]
			if len(aliases) == 0 {
				if exists {
					return errOAuthModelAliasMismatch
				}
				return nil
			}
			if !exists || !managementOAuthModelAliasesEqual(current, aliases) {
				return errOAuthModelAliasMismatch
			}
			return nil
		},
	})

	// 6. Global OAuth excluded model rules per provider.
	coord.RegisterDomainPrefix(stateDomainOAuthExclusionsPrefix, statecoord.DomainSpec[projectedConfigState]{
		Order:  45,
		Scopes: []string{"management-oauth-excluded-models", "management-config"},
		Flush: func(ctx context.Context, key statecoord.DomainKey, snapshot projectedConfigState) error {
			provider := strings.TrimPrefix(string(key), stateDomainOAuthExclusionsPrefix)
			client, err := h.capabilityClient(ctx)
			if err != nil {
				return err
			}
			rules := snapshot.OAuthExcluded[provider]
			if err := client.PatchOAuthExcludedModels(ctx, provider, rules); err != nil {
				return err
			}
			stored, err := client.OAuthExcludedModels(ctx)
			if err != nil {
				return err
			}
			projected, err := projectManagementOAuthExcludedModels(stored)
			if err != nil {
				return err
			}
			current := projected[provider]
			if current == nil {
				current = []string{}
			}
			if !equalStringSlices(current, rules) {
				return errOAuthExcludedModelsMismatch
			}
			return nil
		},
	})

	// 6b. Global OAuth request-scoped error rules per provider.
	coord.RegisterDomainPrefix(stateDomainOAuthErrorRulesPrefix, statecoord.DomainSpec[projectedConfigState]{
		Order:  46,
		Scopes: []string{"management-oauth-request-scoped-errors", "management-config"},
		Flush: func(ctx context.Context, key statecoord.DomainKey, snapshot projectedConfigState) error {
			provider := strings.TrimPrefix(string(key), stateDomainOAuthErrorRulesPrefix)
			client, err := h.capabilityClient(ctx)
			if err != nil {
				return err
			}
			rules := snapshot.OAuthErrorRules[provider]
			if err := client.PatchOAuthRequestScopedErrors(ctx, provider, providerErrorRulesToManagement(rules)); err != nil {
				return err
			}
			stored, err := client.OAuthRequestScopedErrors(ctx)
			if err != nil {
				return err
			}
			projected, err := projectManagementOAuthRequestScopedErrors(stored)
			if err != nil {
				return err
			}
			current := projected[provider]
			if !equalErrorRules(current, rules) {
				return errOAuthRequestScopedErrorsMismatch
			}
			return nil
		},
	})

	// 7. OAuth / credential auth-file enablement toggles: coalesces rapid per-credential
	// and multi-credential switches inside 250ms under a single write-gate acquisition.
	coord.RegisterDomainPrefix(stateDomainAuthFileStatusPrefix, statecoord.DomainSpec[projectedConfigState]{
		Order:  50,
		Scopes: []string{"management-auth-files", "management-routing", "management-quota", stateScopeIdentityDirectory},
		Flush: func(ctx context.Context, key statecoord.DomainKey, snapshot projectedConfigState) error {
			selector := strings.TrimPrefix(string(key), stateDomainAuthFileStatusPrefix)
			pending, exists := snapshot.PendingAuthStatus[selector]
			if !exists {
				return nil
			}
			client, err := h.capabilityClient(ctx)
			if err != nil {
				return err
			}
			// This operational endpoint does not certify a stored-file ETag.
			h.stateCoord.UpdateBaseline(func(state *projectedConfigState, _ []statecoord.DomainKey) {
				state.CommittedETag = ""
			})
			patchErr := h.operationsService().SetManualCredentialStatusUnderGate(ctx, client,
				operations.CredentialTarget{Name: pending.Name, AuthIndex: pending.AuthIndex}, pending.Disabled, "")
			// Advance read-cache generations on both outcomes: a failed PATCH response can
			// still follow an applied upstream change, and invalidating on rejection is harmless.
			h.invalidateReadCachesForScopes("management-auth-files", "management-quota")
			return patchErr
		},
		CleanPending: func(state *projectedConfigState, key statecoord.DomainKey, flushed projectedConfigState) {
			selector := strings.TrimPrefix(string(key), stateDomainAuthFileStatusPrefix)
			if flushedEntry, exists := flushed.PendingAuthStatus[selector]; exists {
				if cur, ok := state.PendingAuthStatus[selector]; ok && cur.Seq <= flushedEntry.Seq {
					delete(state.PendingAuthStatus, selector)
				}
			}
		},
	})
}

func (h *Handler) invalidateClientKeyCatalog() {
	h.agent.catalogMu.Lock()
	h.agent.catalog = nil
	h.agent.catalogMu.Unlock()
}

// SetCPAPushRefreshStatus registers a callback reporting whether CPA's live
// RESP usage subscription is active and confirmed {"support_refresh":true}.
func (h *Handler) SetCPAPushRefreshStatus(fn func() bool) {
	if h == nil {
		return
	}
	if fn == nil {
		h.cpaPushRefreshActive.Store(nil)
		return
	}
	h.cpaPushRefreshActive.Store(&fn)
}

func (h *Handler) isCPAPushRefreshActive() bool {
	if h == nil {
		return false
	}
	fnPtr := h.cpaPushRefreshActive.Load()
	return fnPtr != nil && *fnPtr != nil && (*fnPtr)()
}

// OnCPARefreshSignal handles a real-time {"refresh":true} control frame emitted
// by CPA after finishing a config hot reload or auth-file mutation. It closes
// any pending credential-model reload grace window, advances read caches, and
// wakes StateCoordinator reconciliation immediately.
func (h *Handler) OnCPARefreshSignal() {
	if h == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if client, err := h.capabilityClient(ctx); err == nil && client != nil {
		client.NotifyCPAReloadCompleted()
	}
	h.invalidateReadCachesForScopes("management-auth-files")
	if h.readCaches != nil {
		h.readCaches.healthz.Invalidate()
	}
	if h.stateCoord != nil {
		h.stateCoord.TriggerRefresh()
	}
}

func (h *Handler) shouldRefreshAuthFilesOnlyAfterFlush(domains []statecoord.DomainKey) bool {
	if h == nil || h.stateCoord == nil || len(domains) == 0 {
		return false
	}
	selectors := make([]string, 0, len(domains))
	for _, domain := range domains {
		raw := string(domain)
		if !strings.HasPrefix(raw, stateDomainAuthFileStatusPrefix) {
			return false
		}
		selectors = append(selectors, strings.TrimPrefix(raw, stateDomainAuthFileStatusPrefix))
	}
	env, ready, err := statecoord.PeekTyped(h.stateCoord, func(state projectedConfigState, _ uint64) (bool, error) {
		if state.AuthFilesUnavailable || state.IsBaselineUnknown {
			return false, nil
		}
		for _, sel := range selectors {
			matched := false
			for _, file := range state.AuthFiles {
				if encodeAuthFileSelector(file.Name, file.AuthIndex) == sel ||
					(file.AuthIndex != "" && encodeAuthFileSelector(file.Name, "") == sel) {
					if file.RuntimeOnly {
						return false, nil
					}
					matched = true
					break
				}
			}
			if !matched {
				return false, nil
			}
		}
		return true, nil
	})
	return err == nil && ready && env.Data
}

func (h *Handler) refreshCoordinatorAuthFilesBaseline(ctx context.Context) {
	if h.stateCoord == nil {
		return
	}
	readCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	client, err := h.capabilityClient(readCtx)
	if err != nil {
		h.refreshCoordinatorBaseline(ctx)
		return
	}
	resp, err := client.AuthFiles(management.WithFreshAuthFiles(readCtx))
	if err != nil {
		h.refreshCoordinatorBaseline(ctx)
		return
	}
	freshFiles := resp.Files
	if freshFiles == nil {
		freshFiles = []management.AuthFile{}
	}
	h.stateCoord.UpdateBaseline(func(state *projectedConfigState, dirty []statecoord.DomainKey) {
		state.AuthFiles = management.CloneAuthFiles(freshFiles)
		state.AuthFilesUnavailable = false
		for _, domain := range dirty {
			if !strings.HasPrefix(string(domain), stateDomainAuthFileStatusPrefix) {
				continue
			}
			selector := strings.TrimPrefix(string(domain), stateDomainAuthFileStatusPrefix)
			entry, ok := state.PendingAuthStatus[selector]
			if !ok {
				continue
			}
			for idx := range state.AuthFiles {
				file := &state.AuthFiles[idx]
				if file.Name == entry.Name && (entry.AuthIndex == "" || file.AuthIndex == entry.AuthIndex) {
					file.Disabled = entry.Disabled
				}
			}
		}
	})
}

// refreshCoordinatorAfterDirectWrite reloads and installs a warm baseline in
// StateCoordinator after a direct synchronous config/routing write under the
// write gate. When savedYAML/savedMeta were already read back by the writer,
// they are reused directly so no duplicate GET /config.yaml or ?raw=true occurs.
// Returns true only when ReplaceBaseline installed the fresh baseline; on any
// failure or concurrent dirty mutation it invalidates StateCoordinator and
// returns false.
func (h *Handler) refreshCoordinatorAfterDirectWrite(ctx context.Context, savedYAML string, savedMeta management.ResponseMeta) bool {
	if h == nil || h.stateCoord == nil {
		return false
	}
	knownV8 := false
	prevRawMatches := false
	if env, ready, err := statecoord.PeekTyped(h.stateCoord, func(state projectedConfigState, _ uint64) ([2]bool, error) {
		return [2]bool{state.StoredLayout == storedConfigLayoutV8, state.RawMatchesStoredETag}, nil
	}); err == nil && ready {
		knownV8 = env.Data[0]
		prevRawMatches = env.Data[1]
	}
	var prevHint *stateRefreshProbe
	if prevRawMatches {
		prevHint = &stateRefreshProbe{rawMatchesStoredETag: true}
	}
	var prefetched *prefetchedConfigState
	if savedYAML != "" {
		prefetched = &prefetchedConfigState{
			yamlDoc:  savedYAML,
			yamlMeta: savedMeta,
			hasYAML:  true,
		}
	}
	reloadCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	fresh, err := h.loadUpstreamProjectedStateWithBase(reloadCtx, prevHint, prefetched, knownV8)
	if err != nil {
		h.invalidateCoordinator(stateConfigScopes...)
		return false
	}
	h.invalidateReadCachesForScopes(stateConfigScopes...)
	return h.stateCoord.ReplaceBaseline(fresh, stateConfigScopes...)
}

// updateCoordinatorAuthFile patches a single verified credential entry in
// StateCoordinator's warm AuthFiles slice without discarding the rest of the
// projected configuration state, and broadcasts a scoped state_sync event.
// When expectedBaseGen is non-zero and no longer matches the current baseline
// generation, or when the entry is absent or changed auth_index, it invalidates
// the affected scopes instead of writing older metadata over a newer baseline.
func (h *Handler) updateCoordinatorAuthFile(updated management.AuthFile, expectedBaseGen uint64) {
	scopes := []string{"management-auth-files", "management-routing", "management-quota", stateScopeIdentityDirectory}
	if h == nil {
		return
	}
	h.invalidateReadCachesForScopes(scopes...)
	if h.stateCoord == nil {
		return
	}
	if expectedBaseGen > 0 && h.stateCoord.BaselineGen() != expectedBaseGen {
		h.stateCoord.Invalidate(scopes...)
		return
	}
	replaced := false
	staleOrConflict := false
	applied := h.stateCoord.UpdateBaseline(func(state *projectedConfigState, dirty []statecoord.DomainKey) {
		if state.AuthFilesUnavailable {
			staleOrConflict = true
			return
		}
		if expectedBaseGen > 0 && h.stateCoord.BaselineGen() != expectedBaseGen {
			staleOrConflict = true
			return
		}
		cloned := management.CloneAuthFiles([]management.AuthFile{updated})[0]
		for _, domain := range dirty {
			if !strings.HasPrefix(string(domain), stateDomainAuthFileStatusPrefix) {
				continue
			}
			selector := strings.TrimPrefix(string(domain), stateDomainAuthFileStatusPrefix)
			entry, ok := state.PendingAuthStatus[selector]
			if !ok {
				continue
			}
			if cloned.Name == entry.Name && (entry.AuthIndex == "" || cloned.AuthIndex == entry.AuthIndex) {
				cloned.Disabled = entry.Disabled
			}
		}
		for idx := range state.AuthFiles {
			cur := state.AuthFiles[idx]
			if cur.Name != cloned.Name {
				continue
			}
			if cloned.AuthIndex != "" && cur.AuthIndex != "" && cur.AuthIndex != cloned.AuthIndex {
				// Same file name now carries a different runtime auth_index;
				// invalidate so consoles never observe a duplicate stale identity.
				staleOrConflict = true
				return
			}
			state.AuthFiles[idx] = cloned
			replaced = true
			break
		}
		if !replaced {
			// Entry is no longer present in the current baseline; invalidate
			// rather than resurrecting a removed credential.
			staleOrConflict = true
		}
	})
	if applied && replaced && !staleOrConflict {
		h.stateCoord.Notify(scopes...)
		return
	}
	h.stateCoord.Invalidate(scopes...)
}

// refreshCoordinatorBaseline publishes the complete upstream baseline, not
// just its YAML/revision. Newer mutations queued during the flush remain explicit
// overlays; unrelated projections must never keep data from an older revision.
func (h *Handler) refreshCoordinatorBaseline(ctx context.Context) {
	if h.stateCoord == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	knownV8 := false
	prevRawMatches := false
	if env, ready, err := statecoord.PeekTyped(h.stateCoord, func(state projectedConfigState, _ uint64) ([2]bool, error) {
		return [2]bool{state.StoredLayout == storedConfigLayoutV8, state.RawMatchesStoredETag}, nil
	}); err == nil && ready {
		knownV8 = env.Data[0]
		prevRawMatches = env.Data[1]
	}
	var prevHint *stateRefreshProbe
	if prevRawMatches {
		prevHint = &stateRefreshProbe{rawMatchesStoredETag: true}
	}
	fresh, err := h.loadUpstreamProjectedStateWithBase(ctx, prevHint, nil, knownV8)
	if err != nil {
		// Do not validate newer intents against the revision from before our own
		// accepted save. Recover its certified baseline before the next batch.
		isDirty := false
		h.stateCoord.UpdateBaseline(func(state *projectedConfigState, dirty []statecoord.DomainKey) {
			isDirty = len(dirty) > 0
			state.IsBaselineUnknown = true
		})
		if !isDirty {
			h.invalidateCoordinator(stateConfigScopes...)
		}
		return
	}
	h.stateCoord.UpdateBaseline(func(state *projectedConfigState, dirty []statecoord.DomainKey) {
		// Without a receipt, pending intents may retain an unchanged revision,
		// but cannot safely adopt a newer document that may be an external write.
		hasUncertifiedRevision := state.CommittedETag == "" && fresh.Revision != state.Revision
		hasConflictingReceipt := state.CommittedETag != "" && fresh.StoredETag != state.CommittedETag
		if len(dirty) > 0 && (hasUncertifiedRevision || hasConflictingReceipt) {
			state.IsBaselineUnknown = true
			return
		}
		*state = rebaseProjectedConfigState(fresh, *state, dirty)
	})
	if client, err := h.capabilityClient(ctx); err == nil {
		_, _ = h.readProviderItemsWithVersion(ctx, client)
	}
}

// rebaseProjectedConfigState retains only pending domains over a full persisted
// baseline. Revision and YAML always describe that baseline, not optimistic edits.
func rebaseProjectedConfigState(fresh, pending projectedConfigState, dirty []statecoord.DomainKey) projectedConfigState {
	fresh = cloneProjectedConfigState(fresh)
	fresh.ScalarSeq = pending.ScalarSeq
	fresh.AuthStatusSeq = pending.AuthStatusSeq
	fresh.ProviderToggleSeq = pending.ProviderToggleSeq
	for _, domain := range dirty {
		switch {
		case domain == stateDomainScalars:
			fresh.PendingScalars = maps.Clone(pending.PendingScalars)
			for key, entry := range fresh.PendingScalars {
				management.ApplyScalarToDTO(&fresh.Scalars, key, entry.Value)
				management.ApplyScalarToRoutingSettings(&fresh.RoutingSettings, key, entry.Value)
			}
		case domain == stateDomainClientKeys:
			fresh.ClientKeys = slices.Clone(pending.ClientKeys)
			fresh.ManagementKeyCount = len(fresh.ClientKeys)
		case domain == stateDomainOpenAICompat:
			fresh.PendingOpenAIToggles = clonePendingProviderToggles(pending.PendingOpenAIToggles)
			for idx := range fresh.OpenAICompat {
				entry := &fresh.OpenAICompat[idx]
				if toggle, ok := fresh.PendingOpenAIToggles[openAIToggleSelector(idx, entry.Name)]; ok {
					entry.Disabled = toggle.Disabled
				}
			}
		case strings.HasPrefix(string(domain), stateDomainProviderFamilyPrefix):
			family := management.ConfigKeyFamily(strings.TrimPrefix(string(domain), stateDomainProviderFamilyPrefix))
			if fresh.PendingFamilyToggles == nil {
				fresh.PendingFamilyToggles = make(map[management.ConfigKeyFamily]map[string]pendingProviderToggle)
			}
			fresh.PendingFamilyToggles[family] = make(map[string]pendingProviderToggle, len(pending.PendingFamilyToggles[family]))
			for selector, toggle := range pending.PendingFamilyToggles[family] {
				if toggle.ExpectedMemberScope == "" {
					toggle.ExpectedMemberScope = familyToggleTargetScope(family, pending.ConfigFamilies[family], selector)
				}
				idx, ok := familyToggleTarget(family, pending.ConfigFamilies[family], fresh.ConfigFamilies[family], selector, toggle.ExpectedMemberScope)
				if !ok {
					nextKey := selector
					if _, collision := fresh.PendingFamilyToggles[family][nextKey]; collision && toggle.ExpectedMemberScope != "" {
						nextKey = familyToggleScopeKey(toggle.ExpectedMemberScope)
					}
					fresh.PendingFamilyToggles[family][nextKey] = toggle
					continue
				}
				entry := &fresh.ConfigFamilies[family][idx]
				nextKey := familyToggleSelector(idx, entry.AuthIndex, entry.APIKey)
				if _, collision := fresh.PendingFamilyToggles[family][nextKey]; collision && toggle.ExpectedMemberScope != "" {
					nextKey = familyToggleScopeKey(toggle.ExpectedMemberScope)
				}
				fresh.PendingFamilyToggles[family][nextKey] = toggle
				entry.ExcludedModels = management.SetExcludedAll(entry.ExcludedModels, toggle.Disabled)
			}
		case strings.HasPrefix(string(domain), stateDomainOAuthAliasesPrefix):
			provider := strings.TrimPrefix(string(domain), stateDomainOAuthAliasesPrefix)
			if aliases, exists := pending.OAuthAliases[provider]; exists {
				fresh.OAuthAliases[provider] = slices.Clone(aliases)
			} else {
				delete(fresh.OAuthAliases, provider)
			}
		case strings.HasPrefix(string(domain), stateDomainOAuthExclusionsPrefix):
			provider := strings.TrimPrefix(string(domain), stateDomainOAuthExclusionsPrefix)
			if rules, exists := pending.OAuthExcluded[provider]; exists {
				fresh.OAuthExcluded[provider] = slices.Clone(rules)
			} else {
				delete(fresh.OAuthExcluded, provider)
			}
		case strings.HasPrefix(string(domain), stateDomainOAuthErrorRulesPrefix):
			provider := strings.TrimPrefix(string(domain), stateDomainOAuthErrorRulesPrefix)
			if rules, exists := pending.OAuthErrorRules[provider]; exists {
				fresh.OAuthErrorRules[provider] = cloneErrorRuleDTOs(rules)
			} else {
				delete(fresh.OAuthErrorRules, provider)
			}
		case strings.HasPrefix(string(domain), stateDomainAuthFileStatusPrefix):
			selector := strings.TrimPrefix(string(domain), stateDomainAuthFileStatusPrefix)
			entry, ok := pending.PendingAuthStatus[selector]
			if !ok {
				continue
			}
			fresh.PendingAuthStatus[selector] = entry
			for idx := range fresh.AuthFiles {
				file := &fresh.AuthFiles[idx]
				if file.Name == entry.Name && (entry.AuthIndex == "" || file.AuthIndex == entry.AuthIndex) {
					file.Disabled = entry.Disabled
				}
			}
		}
	}
	return fresh
}

func (h *Handler) loadUpstreamProjectedState(ctx context.Context) (projectedConfigState, error) {
	return h.loadUpstreamProjectedStateWithBase(ctx, nil, nil, false)
}

func (h *Handler) loadUpstreamProjectedStateWithBase(
	ctx context.Context,
	prev *stateRefreshProbe,
	prefetched *prefetchedConfigState,
	knownV8Layout bool,
) (projectedConfigState, error) {
	client, err := h.capabilityClient(ctx)
	if err != nil {
		return projectedConfigState{}, err
	}

	var (
		baselineYAML           string
		yamlMeta               management.ResponseMeta
		hasYAML                bool
		configView             map[string]any
		configMeta             management.ResponseMeta
		storedLayout           = storedConfigLayoutUnknown
		storedRawYAML          string
		hasStoredLayout        bool
		authFiles              []management.AuthFile
		authFilesUnavailable   bool
		hasAuthFiles           bool
		reusePrevYAML          bool
		verifiedStrongETagPair bool
	)

	if knownV8Layout {
		storedLayout = storedConfigLayoutV8
		hasStoredLayout = true
	}
	if prefetched != nil {
		if prefetched.configView != nil {
			configView = prefetched.configView
			configMeta = prefetched.configMeta
		}
		if prefetched.hasAuthFiles {
			authFiles = prefetched.authFiles
			hasAuthFiles = true
		}
		if prefetched.hasYAML {
			baselineYAML = prefetched.yamlDoc
			yamlMeta = prefetched.yamlMeta
			hasYAML = true
		}
	}

	if configView != nil && prev != nil {
		prefetchedETag := strings.TrimSpace(configMeta.Header.Get("ETag"))
		if management.IsStrongETag(prefetchedETag) && prefetchedETag == prev.storedETag && prev.viewYAML != "" && prev.storedLayout != storedConfigLayoutUnknown {
			baselineYAML = prev.viewYAML
			yamlMeta = configMeta
			storedLayout = prev.storedLayout
			hasStoredLayout = true
			hasYAML = true
			reusePrevYAML = true
		}
	}

	if !reusePrevYAML {
		if configView == nil {
			// Ensure v8 capability probe has run once on cold clients so gateways
			// emitting strong SHA-256 ETags on /config and /config-version
			// immediately take the 1-RTT parallel path.
			if !client.HasStrongConfigViewETag() {
				_ = client.ManagementAPI(ctx)
			}
			if client.HasStrongConfigViewETag() {
				var (
					fetchWG   sync.WaitGroup
					yamlErr   error
					configErr error
				)
				if !hasYAML {
					fetchWG.Go(func() {
						baselineYAML, yamlMeta, yamlErr = client.ConfigYAMLWithMeta(ctx)
					})
				}
				fetchWG.Go(func() {
					configView, configMeta, configErr = client.ConfigView(ctx)
				})
				if !hasStoredLayout {
					fetchWG.Go(func() {
						if isV8, rawDoc, errLayout := client.IsStoredConfigV8(ctx); errLayout == nil {
							storedRawYAML = rawDoc
							storedLayout = storedConfigLayoutLegacy
							if isV8 {
								storedLayout = storedConfigLayoutV8
							}
						}
						hasStoredLayout = true
					})
				}
				if !hasAuthFiles {
					fetchWG.Go(func() {
						filesResp, errFiles := client.AuthFiles(management.WithFreshAuthFiles(ctx))
						if errFiles != nil {
							authFilesUnavailable = true
						} else {
							authFiles = filesResp.Files
						}
						hasAuthFiles = true
					})
				}
				fetchWG.Wait()
				if yamlErr != nil {
					return projectedConfigState{}, yamlErr
				}
				if configErr != nil {
					return projectedConfigState{}, configErr
				}
			} else {
				// Gateways without strong ETags keep the sequential baseline-YAML
				// bracket so mid-flight edits are detected by comparing before/after YAML.
				if !hasYAML {
					baselineYAML, yamlMeta, err = client.ConfigYAMLWithMeta(ctx)
					if err != nil {
						return projectedConfigState{}, err
					}
				}
				configView, configMeta, err = client.ConfigView(ctx)
				if err != nil {
					return projectedConfigState{}, err
				}
			}
		} else {
			var (
				fetchWG sync.WaitGroup
				yamlErr error
			)
			if !hasYAML {
				fetchWG.Go(func() {
					baselineYAML, yamlMeta, yamlErr = client.ConfigYAMLWithMeta(ctx)
				})
			}
			if !hasStoredLayout {
				fetchWG.Go(func() {
					if isV8, rawDoc, errLayout := client.IsStoredConfigV8(ctx); errLayout == nil {
						storedRawYAML = rawDoc
						storedLayout = storedConfigLayoutLegacy
						if isV8 {
							storedLayout = storedConfigLayoutV8
						}
					}
					hasStoredLayout = true
				})
			}
			if !hasAuthFiles {
				fetchWG.Go(func() {
					filesResp, errFiles := client.AuthFiles(management.WithFreshAuthFiles(ctx))
					if errFiles != nil {
						authFilesUnavailable = true
					} else {
						authFiles = filesResp.Files
					}
					hasAuthFiles = true
				})
			}
			fetchWG.Wait()
			if yamlErr != nil {
				return projectedConfigState{}, yamlErr
			}
		}
		configETag := strings.TrimSpace(configMeta.Header.Get("ETag"))
		yamlETag := strings.TrimSpace(yamlMeta.Header.Get("ETag"))
		if management.IsStrongETag(configETag) && management.IsStrongETag(yamlETag) {
			if configETag != yamlETag {
				return projectedConfigState{}, management.ErrConfigChanged
			}
			verifiedStrongETagPair = true
		}
	}

	scalars := management.ConfigScalarsFromView(configView)
	routingSettings := management.RoutingSettingsFromView(configView)
	clientKeys := management.ClientAPIKeysFromView(configView)
	managementKeyCount, providerKeyCount := countConfiguredKeys(configView)
	rawProxyURL := ""
	if rawProxy, ok := management.ValueAt(configView, []string{"requests", "proxy-url"}); ok && rawProxy != nil {
		if str, isStr := rawProxy.(string); isStr {
			rawProxyURL = strings.TrimSpace(str)
		}
	}
	rawGitHubToken := management.GitHubTokenFromView(configView)
	if rawGitHubToken == "" && baselineYAML != "" {
		if parsedToken, parseErr := extractGitHubTokenFromYAML(baselineYAML); parseErr == nil {
			rawGitHubToken = parsedToken
		}
	}

	var (
		viewYAML                   = baselineYAML
		openAICompat               []management.OpenAICompatibility
		openAIFailed               bool
		oauthAliases               = map[string][]managementOAuthModelAlias{}
		oauthAliasesUnavailable    bool
		oauthExcluded              = map[string][]string{}
		oauthExcludedUnavailable   bool
		oauthErrorRules            = map[string][]ProviderErrorRuleDTO{}
		oauthErrorRulesUnavailable bool
		familyEntries              = make([][]management.ConfigAPIKey, len(providerConfigFamilies))
		familyFailed               = make([]bool, len(providerConfigFamilies))
	)

	configETag := strings.TrimSpace(configMeta.Header.Get("ETag"))
	directRootComplete := management.IsAuthoritativeV8ConfigView(configView, configETag) &&
		management.HasAPIKeysSection(configView) &&
		management.HasOAuthSection(configView)
	apiKeysView, apiKeysETag, hasAPIKeysView := client.ResolveAuthoritativeAPIKeysView(ctx, configView, configETag)
	oauthView, hasOAuthView := client.ResolveAuthoritativeOAuthView(ctx, configView, configETag)
	completeView := directRootComplete && hasAPIKeysView && hasOAuthView

	if hasAPIKeysView {
		// Real CPA v8 root GET /v8/management/config includes all API-key families
		// with runtime auth_index injected under one ConfigV8 lock, eliminating 8
		// redundant subpath round trips.
		if entries, errCompat := management.EditableOpenAICompatibilityFromView(apiKeysView, apiKeysETag); errCompat != nil {
			openAIFailed = true
		} else {
			openAICompat = entries
		}
		for idx, spec := range providerConfigFamilies {
			if entries, errFam := management.EditableConfigAPIKeysFromView(apiKeysView, apiKeysETag, spec.Family); errFam != nil {
				familyFailed[idx] = true
			} else {
				familyEntries[idx] = entries
			}
		}
	}
	if hasOAuthView {
		if rawAliases, errAlias := management.OAuthModelAliasesFromView(oauthView); errAlias != nil {
			oauthAliasesUnavailable = true
		} else if projected, projErr := projectManagementOAuthModelAliases(rawAliases); projErr != nil {
			oauthAliasesUnavailable = true
		} else {
			oauthAliases = projected
		}
		if rawExcluded, errExcl := management.OAuthExcludedModelsFromView(oauthView); errExcl != nil {
			oauthExcludedUnavailable = true
		} else if projected, projErr := projectManagementOAuthExcludedModels(rawExcluded); projErr != nil {
			oauthExcludedUnavailable = true
		} else {
			oauthExcluded = projected
		}
		if rawRules, errRules := management.OAuthRequestScopedErrorsFromView(oauthView); errRules != nil {
			oauthErrorRulesUnavailable = true
		} else if projected, projErr := projectManagementOAuthRequestScopedErrors(rawRules); projErr != nil {
			oauthErrorRulesUnavailable = true
		} else {
			oauthErrorRules = projected
		}
	}

	if !hasAPIKeysView || !hasOAuthView || !hasStoredLayout || !hasAuthFiles {
		var wg sync.WaitGroup
		if !hasStoredLayout {
			wg.Go(func() {
				if isV8, rawDoc, errLayout := client.IsStoredConfigV8(ctx); errLayout == nil {
					storedRawYAML = rawDoc
					storedLayout = storedConfigLayoutLegacy
					if isV8 {
						storedLayout = storedConfigLayoutV8
					}
				}
			})
		}
		if !hasAuthFiles {
			wg.Go(func() {
				filesResp, errFiles := client.AuthFiles(management.WithFreshAuthFiles(ctx))
				if errFiles != nil {
					authFilesUnavailable = true
					return
				}
				authFiles = filesResp.Files
			})
		}
		if !hasAPIKeysView {
			wg.Go(func() {
				entries, errCompat := client.EditableOpenAICompatibility(ctx)
				if errCompat != nil {
					// An unconfigured family is normalized to (nil, nil) inside
					// configValueAtWithMeta on CPA's 404 {"error":"not_found"} marker;
					// any returned error (including a plain 404/405/501 route failure)
					// must mark the slice degraded so callers never archive live rows.
					openAIFailed = true
					return
				}
				openAICompat = entries
			})

			for idx, spec := range providerConfigFamilies {
				wg.Go(func() {
					entries, errFam := client.EditableConfigAPIKeys(ctx, spec.Family)
					if errFam != nil {
						familyFailed[idx] = true
						return
					}
					familyEntries[idx] = entries
				})
			}
		}
		if !hasOAuthView {
			wg.Go(func() {
				rawAliases, errAlias := client.OAuthModelAliases(ctx)
				if errAlias != nil {
					if !management.IsMissingCapability(errAlias) {
						oauthAliasesUnavailable = true
					}
					return
				}
				projected, projErr := projectManagementOAuthModelAliases(rawAliases)
				if projErr != nil {
					oauthAliasesUnavailable = true
					return
				}
				oauthAliases = projected
			})

			wg.Go(func() {
				rawExcluded, errExcl := client.OAuthExcludedModels(ctx)
				if errExcl != nil {
					if !management.IsMissingCapability(errExcl) {
						oauthExcludedUnavailable = true
					}
					return
				}
				projected, projErr := projectManagementOAuthExcludedModels(rawExcluded)
				if projErr != nil {
					oauthExcludedUnavailable = true
					return
				}
				oauthExcluded = projected
			})

			wg.Go(func() {
				rawRules, errRules := client.OAuthRequestScopedErrors(ctx)
				if errRules != nil {
					if !management.IsMissingCapability(errRules) {
						oauthErrorRulesUnavailable = true
					}
					return
				}
				projected, projErr := projectManagementOAuthRequestScopedErrors(rawRules)
				if projErr != nil {
					oauthErrorRulesUnavailable = true
					return
				}
				oauthErrorRules = projected
			})
		}
		wg.Wait()
	}

	if !(completeView && (reusePrevYAML || verifiedStrongETagPair)) {
		currentYAML, currentMeta, err := client.ConfigYAMLWithMeta(management.WithFreshConfig(ctx))
		if err != nil {
			return projectedConfigState{}, err
		}
		if currentYAML != baselineYAML || currentMeta.Header.Get("ETag") != yamlMeta.Header.Get("ETag") {
			return projectedConfigState{}, management.ErrConfigChanged
		}
	}

	configFamilies := make(map[management.ConfigKeyFamily][]management.ConfigAPIKey, len(providerConfigFamilies))
	failedFamilies := make(map[management.ConfigKeyFamily]bool)
	anyProviderSliceFailed := openAIFailed
	for idx, spec := range providerConfigFamilies {
		if familyEntries[idx] != nil {
			configFamilies[spec.Family] = familyEntries[idx]
		} else {
			configFamilies[spec.Family] = []management.ConfigAPIKey{}
		}
		if familyFailed[idx] {
			failedFamilies[spec.Family] = true
			anyProviderSliceFailed = true
		}
	}
	if openAICompat == nil {
		openAICompat = []management.OpenAICompatibility{}
	}
	if clientKeys == nil {
		clientKeys = []string{}
	}

	var safeYAML, revision string
	if reusePrevYAML && prev != nil {
		safeYAML = prev.safeYAML
		revision = prev.revision
	} else {
		var sanitizeErr error
		safeYAML, sanitizeErr = configyaml.SanitizeSafeYAML(viewYAML)
		if sanitizeErr != nil {
			safeYAML = ""
		}
		revision = configyaml.ComputeRevision(viewYAML)
	}
	if authFiles == nil {
		authFiles = []management.AuthFile{}
	}
	storedETag := yamlMeta.Header.Get("ETag")
	rawMatchesStoredETag := false
	if storedRawYAML != "" && management.IsStrongETag(storedETag) {
		rawMatchesStoredETag = strings.EqualFold(strings.TrimSpace(storedETag), management.StoredConfigETag(storedRawYAML))
	} else if (reusePrevYAML || knownV8Layout) && prev != nil {
		rawMatchesStoredETag = prev.rawMatchesStoredETag
	}
	return projectedConfigState{
		Scalars:                    scalars,
		RoutingSettings:            routingSettings,
		RawProxyURL:                rawProxyURL,
		RawGitHubToken:             rawGitHubToken,
		ManagementKeyCount:         managementKeyCount,
		ProviderKeyCount:           providerKeyCount,
		PendingScalars:             make(map[string]pendingScalarEntry),
		ViewYAML:                   viewYAML,
		SafeYAML:                   safeYAML,
		Revision:                   revision,
		StoredETag:                 storedETag,
		RawMatchesStoredETag:       rawMatchesStoredETag,
		StoredLayout:               storedLayout,
		ClientKeys:                 clientKeys,
		ConfigFamilies:             configFamilies,
		FailedProviderFamilies:     failedFamilies,
		ProviderSliceFailed:        anyProviderSliceFailed,
		OpenAICompat:               openAICompat,
		OpenAISliceFailed:          openAIFailed,
		OAuthAliases:               oauthAliases,
		OAuthAliasesUnavailable:    oauthAliasesUnavailable,
		OAuthExcluded:              oauthExcluded,
		OAuthExcludedUnavailable:   oauthExcludedUnavailable,
		OAuthErrorRules:            oauthErrorRules,
		OAuthErrorRulesUnavailable: oauthErrorRulesUnavailable,
		AuthFiles:                  authFiles,
		AuthFilesUnavailable:       authFilesUnavailable,
		PendingAuthStatus:          make(map[string]pendingAuthFileStatus),
	}, nil
}

// CloseStateCoordinator flushes pending write-behind mutations and terminates SSE streams.
func (h *Handler) CloseStateCoordinator(ctx context.Context) {
	if h == nil || h.stateCoord == nil {
		return
	}
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
	}
	if err := h.stateCoord.Close(ctx); err != nil && h.logger != nil {
		h.logger.Warn("state coordinator close flush failed", "error", publicCPAErrorMessage(err))
	}
}

// flushCoordinatorWithinGate drains pending write-behind state when the caller already
// holds providerWrites + configMu so synchronous structural writes read fresh CPA state.
func (h *Handler) flushCoordinatorWithinGate(ctx context.Context) error {
	if h == nil || h.stateCoord == nil {
		return nil
	}
	return h.stateCoord.FlushWithinGate(h.trackCoordinatorWrites(ctx))
}

// flushCoordinatorUnderProviderGate drains pending write-behind state when the caller
// holds providerWrites but has not yet acquired configMu, preserving strict lock order.
func (h *Handler) flushCoordinatorUnderProviderGate(ctx context.Context) error {
	if h == nil || h.stateCoord == nil {
		return nil
	}
	h.configMu.Lock()
	defer h.configMu.Unlock()
	return h.stateCoord.FlushWithinGate(h.trackCoordinatorWrites(ctx))
}

func (h *Handler) invalidateCoordinator(scopes ...string) {
	if h == nil {
		return
	}
	h.invalidateReadCachesForScopes(scopes...)
	if h.stateCoord == nil {
		return
	}
	h.stateCoord.Invalidate(scopes...)
}

func setStateVersionHeader(writer http.ResponseWriter, version uint64) {
	if version > 0 {
		writer.Header().Set("X-State-Version", strconv.FormatUint(version, 10))
	}
}

func isSyncWriteRequested(request *http.Request) bool {
	val := strings.TrimSpace(request.Header.Get("X-OMC-Sync"))
	return val == "1" || strings.EqualFold(val, "true")
}

func (h *Handler) buildPendingAuditRecord(request *http.Request, action, targetType, targetID string, details map[string]any) statecoord.PendingAuditRecord {
	clonedDetails := maps.Clone(details)
	if clientID := clientRequestID(request); clientID != "" {
		if clonedDetails == nil {
			clonedDetails = make(map[string]any, 1)
		}
		clonedDetails["client_request_id"] = clientID
	}
	return statecoord.PendingAuditRecord{
		Action:        action,
		TargetType:    targetType,
		TargetID:      targetID,
		RequestID:     getOrGenerateRequestID(request),
		SourceSummary: requestSourceSummary(request),
		Details:       clonedDetails,
	}
}

func (h *Handler) recordDeferredDomainAudit(rec statecoord.PendingAuditRecord, flushErr error) {
	if h == nil || h.repo == nil || rec.Action == "" {
		return
	}
	result := "success"
	details := maps.Clone(rec.Details)
	if flushErr != nil {
		result = "failure"
		if details == nil {
			details = make(map[string]any, 1)
		}
		details["error"] = publicCPAErrorMessage(flushErr)
	}
	auditCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _ = h.repo.RecordAuditEvent(auditCtx, repository.AuditEvent{
		OccurredAtMS:  time.Now().UnixMilli(),
		Action:        rec.Action,
		TargetType:    rec.TargetType,
		TargetID:      rec.TargetID,
		Result:        result,
		RequestID:     rec.RequestID,
		SourceSummary: rec.SourceSummary,
		Details:       details,
	})
}

func (h *Handler) trackCoordinatorWrites(ctx context.Context) context.Context {
	ctx = management.WithExpectedStoredETagSlot(ctx)
	return management.WithConfigWriteObserver(ctx, func(etag string) {
		h.stateCoord.UpdateBaseline(func(state *projectedConfigState, _ []statecoord.DomainKey) {
			state.CommittedETag = etag
		})
	})
}

func familyToggleScopeKey(memberScope string) string {
	sum := sha256.Sum256([]byte(memberScope))
	return "scope:" + hex.EncodeToString(sum[:16])
}

func familyToggleMemberScope(family management.ConfigKeyFamily, entry management.ConfigAPIKey) string {
	normalized := entry.Clone()
	normalized.ExcludedModels = management.SetExcludedAll(normalized.ExcludedModels, false)
	scope := management.ConfigKeyMemberIdentityScope(family, normalized)
	if scope == "" {
		return ""
	}
	return scope + "\x00" + entry.BaseURL
}

func familyToggleTargetScope(family management.ConfigKeyFamily, previous []management.ConfigAPIKey, selector string) string {
	var target *management.ConfigAPIKey
	for idx := range previous {
		entry := &previous[idx]
		if familyToggleSelector(idx, entry.AuthIndex, entry.APIKey) == selector {
			if target != nil {
				return ""
			}
			target = entry
		}
	}
	if target == nil {
		return ""
	}
	return familyToggleMemberScope(family, *target)
}

// Runtime auth indexes are regenerated by CPA. A queued toggle follows only its
// exact unique toggle-invariant member identity (ignoring only the "*" toggle
// marker and preserving exact raw BaseURL), never a surviving sibling, a
// replacement credential differing in priority or any other field, or a
// recycled positional "idx:N" selector after a baseline rebase.
func familyToggleTarget(family management.ConfigKeyFamily, previous, current []management.ConfigAPIKey, selector, expectedMemberScope string) (int, bool) {
	targetScope := expectedMemberScope
	if targetScope == "" {
		targetScope = familyToggleTargetScope(family, previous, selector)
	}
	if targetScope == "" {
		return 0, false
	}
	match := -1
	for idx, entry := range current {
		if familyToggleMemberScope(family, entry) == targetScope {
			if match >= 0 {
				return 0, false
			}
			match = idx
		}
	}
	return match, match >= 0
}

func openAIToggleSelector(index int, name string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed != "" {
		return "name:" + trimmed
	}
	return fmt.Sprintf("idx:%d", index)
}

func familyToggleSelector(index int, authIndex, apiKey string) string {
	if trimmedAuth := strings.TrimSpace(authIndex); trimmedAuth != "" {
		return "auth:" + trimmedAuth
	}
	if trimmedKey := strings.TrimSpace(apiKey); trimmedKey != "" {
		return "key:" + trimmedKey
	}
	return fmt.Sprintf("idx:%d", index)
}

// mutateCoordinatorWithAudit atomically publishes an in-memory mutation together with its
// request-scoped deferred audit record, and for explicit X-OMC-Sync callers acquires the
// write gate BEFORE publishing the mutation so a gate timeout never leaves a rejected sync
// write queued in memory.
func (h *Handler) mutateCoordinatorWithAudit(
	request *http.Request,
	domain statecoord.DomainKey,
	action, targetType, targetID string,
	details map[string]any,
	mutateFn func(state *projectedConfigState) error,
) (uint64, error) {
	return h.mutateCoordinatorWithAuditAndFlushCheck(request, domain, action, targetType, targetID, details, nil, mutateFn)
}

func (h *Handler) mutateCoordinatorWithAuditAndFlushCheck(
	request *http.Request,
	domain statecoord.DomainKey,
	action, targetType, targetID string,
	details map[string]any,
	shouldFlushUnderGate func(context.Context) (bool, error),
	mutateFn func(state *projectedConfigState) error,
) (uint64, error) {
	return h.mutateCoordinatorWithAuditRecord(request, domain, action, targetType, targetID, details, shouldFlushUnderGate, func(state *projectedConfigState, _ *statecoord.PendingAuditRecord) error {
		return mutateFn(state)
	})
}

func (h *Handler) mutateCoordinatorWithAuditRecord(
	request *http.Request,
	domain statecoord.DomainKey,
	action, targetType, targetID string,
	details map[string]any,
	shouldFlushUnderGate func(context.Context) (bool, error),
	mutateFn func(state *projectedConfigState, audit *statecoord.PendingAuditRecord) error,
) (uint64, error) {
	ctx := request.Context()
	rec := h.buildPendingAuditRecord(request, action, targetType, targetID, details)
	wrappedMutate := func(state *projectedConfigState) error {
		return mutateFn(state, &rec)
	}
	isSync := isSyncWriteRequested(request)
	if !isSync && shouldFlushUnderGate == nil {
		return h.stateCoord.MutateWithAudit(ctx, domain, &rec, wrappedMutate)
	}
	if err := h.providerWrites.acquire(ctx); err != nil {
		return 0, err
	}
	defer h.providerWrites.release()
	if !isSync {
		shouldFlush, err := shouldFlushUnderGate(ctx)
		if err != nil {
			return 0, err
		}
		if !shouldFlush {
			return h.stateCoord.MutateWithAudit(ctx, domain, &rec, wrappedMutate)
		}
	}
	h.configMu.Lock()
	defer h.configMu.Unlock()
	// Drain any pre-existing dirty domains before publishing this synchronous mutation so
	// an unrelated earlier domain's flush failure is never misreported as this write failing.
	_ = h.stateCoord.FlushWithinGate(h.trackCoordinatorWrites(request.Context()))
	version, err := h.stateCoord.MutateWithAudit(request.Context(), domain, &rec, wrappedMutate)
	if err != nil {
		return 0, err
	}
	if flushErr := h.stateCoord.FlushWithinGate(h.trackCoordinatorWrites(request.Context())); flushErr != nil {
		return 0, flushErr
	}
	return version, nil
}

// projectProviderItemsFromRaw builds ProviderItemDTO rows from raw family slices and SQLite metadata overlays.
func projectProviderItemsFromRaw(
	configFamilies map[management.ConfigKeyFamily][]management.ConfigAPIKey,
	openAICompat []management.OpenAICompatibility,
	customNames map[string]string,
	customWebsites map[string]string,
	testModels map[string]string,
) []ProviderItemDTO {
	items := make([]ProviderItemDTO, 0)
	for _, spec := range providerConfigFamilies {
		if entries := configFamilies[spec.Family]; len(entries) > 0 {
			items = append(items, configKeyProviderItems(spec, entries, customNames)...)
		}
	}

	compatCapabilities := providerPolicyCapabilitiesFor(openAICompatibilityFamily)
	for i, entry := range openAICompat {
		id := fmt.Sprintf("%s%d", openAICompatIDPrefix, i)
		name := firstNonEmpty(entry.Name, "OpenAI Compatible")
		if customNames != nil && customNames[id] != "" {
			name = customNames[id]
		}

		models := make([]string, 0, len(entry.Models))
		modelEntries := make([]ProviderModelDTO, 0, len(entry.Models))
		for _, m := range entry.Models {
			if m.Name != "" {
				models = append(models, m.Name)
			}
			var thinking *ThinkingDTO
			if m.Thinking != nil && len(m.Thinking.Levels) > 0 {
				thinking = &ThinkingDTO{Levels: slices.Clone(m.Thinking.Levels)}
			}
			modelEntries = append(modelEntries, ProviderModelDTO{
				Name:     m.Name,
				Alias:    m.Alias,
				Image:    m.Image,
				Thinking: thinking,
				Options:  providerModelOptionsDTO(m),
			})
		}

		hasKey := len(entry.LegacyAPIKeys) > 0 || len(entry.APIKeyEntries) > 0
		var firstKey string
		if len(entry.LegacyAPIKeys) > 0 {
			firstKey = entry.LegacyAPIKeys[0]
		} else if len(entry.APIKeyEntries) > 0 {
			firstKey = entry.APIKeyEntries[0].APIKey
		}
		keyEntries := make([]ProviderKeyEntryDTO, 0, len(entry.APIKeyEntries)+len(entry.LegacyAPIKeys))
		authIndexes := make([]string, 0, len(entry.APIKeyEntries))
		runtimeKeys := make([]providerRuntimeKey, 0, len(entry.APIKeyEntries)+len(entry.LegacyAPIKeys))
		for ki, k := range entry.APIKeyEntries {
			authIndexes = append(authIndexes, nonEmptyStrings(k.AuthIndex)...)
			runtimeKeys = append(runtimeKeys, providerRuntimeKey{
				authIndex:     k.AuthIndex,
				liveAuthIndex: k.AuthIndex,
				apiKey:        k.APIKey,
				accountID:     k.AccountID,
				proxyURL:      k.ProxyURL,
				weight:        k.Weight,
			})
			keyEntries = append(keyEntries, ProviderKeyEntryDTO{
				ConnectionPool:          providerPoolSettingsDTO(k.ConnectionPool),
				EffectiveConnectionPool: providerPoolSettingsDTO(management.MergeConnectionPools(entry.ConnectionPool, k.ConnectionPool)),
				Index:                   ki,
				APIKey:                  k.APIKey,
				AccountID:               strings.TrimSpace(k.AccountID),
				ProxyURL:                k.ProxyURL,
				Weight:                  k.Weight,
			})
		}
		for ki, k := range entry.LegacyAPIKeys {
			runtimeKeys = append(runtimeKeys, providerRuntimeKey{apiKey: k})
			keyEntries = append(keyEntries, ProviderKeyEntryDTO{
				Index:  len(entry.APIKeyEntries) + ki,
				APIKey: k,
			})
		}
		if len(authIndexes) == 0 && strings.TrimSpace(entry.AuthIndex) != "" {
			authIndexes = append(authIndexes, strings.TrimSpace(entry.AuthIndex))
		}

		isPromptCacheKeySupported := entry.SupportPromptCacheKey
		items = append(items, ProviderItemDTO{
			ConnectionPool:  providerPoolGroupDTO(entry.Name, len(keyEntries), entry.ConnectionPool),
			ID:              id,
			Family:          openAICompatibilityFamily,
			Name:            name,
			UpstreamName:    entry.Name,
			Protocol:        "OpenAI Chat Completions",
			BaseURL:         entry.BaseURL,
			AccountID:       strings.TrimSpace(entry.AccountID),
			KeyAccountIDs:   collectCompatKeyAccountIDs(entry.AccountID, entry.APIKeyEntries, len(entry.LegacyAPIKeys)),
			Prefix:          entry.Prefix,
			Priority:        entry.Priority,
			DisableCooling:  entry.DisableCooling != nil && *entry.DisableCooling,
			AuthIndexes:     authIndexes,
			Models:          models,
			ModelEntries:    modelEntries,
			Disabled:        entry.Disabled,
			KeyConfigured:   hasKey,
			APIKey:          firstKey,
			KeyEntries:      keyEntries,
			Headers:         maps.Clone(entry.Headers),
			ProxyConfigured: false,
			RuntimePolicy:   providerRuntimePolicyDTO(entry.DisableCooling, entry.RequestRetry, entry.RequestScopedErrors, compatCapabilities),
			Behavior:        &ProviderBehaviorDTO{SupportPromptCacheKey: &isPromptCacheKeySupported},
			runtimeKeys:     runtimeKeys,
		})
	}

	for index := range items {
		if website := customWebsites[items[index].ID]; website != "" {
			items[index].Website = website
		}
		items[index].TestModel = testModels[items[index].ID]
	}
	return items
}

var errProviderToggleFallbackSync = errors.New("provider slice requires synchronous toggle write")
