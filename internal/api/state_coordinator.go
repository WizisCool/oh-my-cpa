package api

import (
	"context"
	"encoding/json"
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
	// lightweight ETag probes instead of full ConfigYAML + RuntimeConfigRevision fetches.
	// Set to "false" or "0" to force the legacy full two-request check.
	envStateConditionalRefresh = "OMCPA_STATE_CONDITIONAL_REFRESH"

	// delayedRuntimeReloadMaxChecks bounds how many fast 5s ticks poll RuntimeConfigRevision
	// alongside ETag checks after a stored-config change before returning to single-request cadence.
	delayedRuntimeReloadMaxChecks = 6

	// steadyRuntimeAuditEveryTicks schedules one runtime-only fingerprint check every N
	// steady-state ticks (default 12 = 60s at 5s cadence) instead of an ETag check on that
	// tick, keeping every steady tick at <=1 CPA call and 0 YAML bytes while ensuring late
	// runtime-only hot reloads cannot remain hidden indefinitely behind an unchanged ETag.
	steadyRuntimeAuditEveryTicks = 12
)

// StateCoordinatorOptions allows tests to tune worker timing while production uses defaults.
type StateCoordinatorOptions struct {
	DebounceWindow            time.Duration
	MaxBatchWait              time.Duration
	RefreshInterval           time.Duration
	DisableConditionalRefresh bool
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
	revision        string
	runtimeRevision string
	storedETag      string
	needsReload     bool
}

func extractStateRefreshProbe(state projectedConfigState) stateRefreshProbe {
	return stateRefreshProbe{
		revision:        state.Revision,
		runtimeRevision: state.RuntimeRevision,
		storedETag:      state.StoredETag,
		needsReload: state.RuntimeRevision == "" ||
			state.ProviderSliceFailed ||
			state.OAuthAliasesUnavailable ||
			state.OAuthExcludedUnavailable ||
			state.OAuthErrorRulesUnavailable ||
			state.AuthFilesUnavailable,
	}
}

type runtimeCheckMode uint8

const (
	// runtimeCheckModeETagOnly issues only the 1-byte ETag probe (steady-state fast tick).
	runtimeCheckModeETagOnly runtimeCheckMode = iota
	// runtimeCheckModeFastWatch issues the ETag probe plus RuntimeConfigRevision during
	// the bounded post-save transition window.
	runtimeCheckModeFastWatch
	// runtimeCheckModeSlowAudit issues only RuntimeConfigRevision on the slower periodic
	// cadence, avoiding full projection loads when unchanged while keeping every steady
	// tick at <=1 CPA request and 0 YAML bytes.
	runtimeCheckModeSlowAudit
)

// runtimeReloadWatch tracks whether a persisted config change may still be awaiting
// CPA's asynchronous runtime hot reload and schedules a slower runtime-only audit tick
// in steady state so neither fast nor late runtime hot reloads remain hidden behind an
// unchanged stored-file ETag.
type runtimeReloadWatch struct {
	mu                  sync.Mutex
	initialized         bool
	hasPolled           bool
	seededVersion       uint64
	lastRevision        string
	lastStoredETag      string
	lastRuntimeRevision string
	remainingChecks     int
	steadyETagTicks     int
}

func newRuntimeReloadWatch() *runtimeReloadWatch {
	return &runtimeReloadWatch{}
}

func (w *runtimeReloadWatch) seedInitial(state projectedConfigState, version uint64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	// Seed only before the first refresh poll, preferring the earliest committed version
	// if concurrent OnCommit callbacks arrive out of order.
	if w.hasPolled || (w.initialized && version >= w.seededVersion) {
		return
	}
	w.initialized = true
	w.seededVersion = version
	w.lastRevision = state.Revision
	w.lastStoredETag = state.StoredETag
	w.lastRuntimeRevision = state.RuntimeRevision
	w.remainingChecks = 0
	w.steadyETagTicks = 0
}

func (w *runtimeReloadWatch) nextCheckMode(probe stateRefreshProbe) runtimeCheckMode {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.hasPolled = true
	if !w.initialized {
		w.initialized = true
		w.lastRevision = probe.revision
		w.lastStoredETag = probe.storedETag
		w.lastRuntimeRevision = probe.runtimeRevision
		w.remainingChecks = 0
		w.steadyETagTicks = 0
		return runtimeCheckModeETagOnly
	}
	fileChanged := probe.revision != w.lastRevision || probe.storedETag != w.lastStoredETag
	runtimeChanged := probe.runtimeRevision != w.lastRuntimeRevision
	if fileChanged {
		// Arm the fast watch whenever the stored file changes, even if RuntimeRevision
		// also changed: the observed runtime revision may correspond to an earlier save
		// while the newest file is still hot-reloading asynchronously.
		w.lastRevision = probe.revision
		w.lastStoredETag = probe.storedETag
		w.lastRuntimeRevision = probe.runtimeRevision
		w.remainingChecks = delayedRuntimeReloadMaxChecks
		w.steadyETagTicks = 0
	} else if runtimeChanged {
		// A runtime-only advance against the same file identity confirms the reload settled.
		w.lastRuntimeRevision = probe.runtimeRevision
		w.remainingChecks = 0
		w.steadyETagTicks = 0
	}
	if w.remainingChecks > 0 {
		return runtimeCheckModeFastWatch
	}
	if w.steadyETagTicks >= steadyRuntimeAuditEveryTicks-1 {
		return runtimeCheckModeSlowAudit
	}
	return runtimeCheckModeETagOnly
}

func (w *runtimeReloadWatch) recordUnchanged(probe stateRefreshProbe, mode runtimeCheckMode) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.lastRevision != probe.revision ||
		w.lastStoredETag != probe.storedETag ||
		w.lastRuntimeRevision != probe.runtimeRevision {
		return
	}
	switch mode {
	case runtimeCheckModeFastWatch:
		if w.remainingChecks > 0 {
			w.remainingChecks--
		}
		w.steadyETagTicks = 0
	case runtimeCheckModeSlowAudit:
		w.steadyETagTicks = 0
	case runtimeCheckModeETagOnly:
		w.steadyETagTicks++
	}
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
	PendingScalars             map[string]pendingScalarEntry                                   `json:"pending_scalars,omitempty"`
	ScalarSeq                  uint64                                                          `json:"scalar_seq"`
	ViewYAML                   string                                                          `json:"view_yaml"`
	SafeYAML                   string                                                          `json:"safe_yaml"`
	RuntimeRevision            string                                                          `json:"-"`
	StoredETag                 string                                                          `json:"-"`
	CommittedETag              string                                                          `json:"-"`
	IsBaselineUnknown          bool                                                            `json:"-"`
	Revision                   string                                                          `json:"revision"`
	StoredLayout               string                                                          `json:"stored_layout"`
	ClientKeys                 []string                                                        `json:"client_keys"`
	ConfigFamilies             map[management.ConfigKeyFamily][]management.ConfigAPIKey        `json:"config_families"`
	RuntimeOnlyFam             map[management.ConfigKeyFamily]bool                             `json:"runtime_only_fam,omitempty"`
	FailedProviderFamilies     map[management.ConfigKeyFamily]bool                             `json:"failed_provider_families,omitempty"`
	ProviderSliceFailed        bool                                                            `json:"provider_slice_failed,omitempty"`
	OpenAICompat               []management.OpenAICompatibility                                `json:"openai_compat"`
	OpenAIRuntime              bool                                                            `json:"openai_runtime,omitempty"`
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

// cloneViaJSON preserves unexported wireExtras on management.ConfigAPIKey and
// management.OpenAICompatibility through their custom MarshalJSON/UnmarshalJSON methods.
func cloneViaJSON[T any](value T) T {
	encoded, err := json.Marshal(value)
	if err != nil {
		return value
	}
	var cloned T
	if err := json.Unmarshal(encoded, &cloned); err != nil {
		return value
	}
	return cloned
}

func cloneConfigAPIKeys(src []management.ConfigAPIKey) []management.ConfigAPIKey {
	cloned := cloneViaJSON(src)
	if len(cloned) == len(src) {
		for i := range cloned {
			cloned[i].CopyRuntimeMetadataFrom(src[i])
		}
	}
	return cloned
}

func cloneOpenAICompatEntries(src []management.OpenAICompatibility) []management.OpenAICompatibility {
	cloned := cloneViaJSON(src)
	if len(cloned) == len(src) {
		for i := range cloned {
			cloned[i].CopyRuntimeMetadataFrom(src[i])
		}
	}
	return cloned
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
		PendingScalars:             maps.Clone(src.PendingScalars),
		ScalarSeq:                  src.ScalarSeq,
		ViewYAML:                   src.ViewYAML,
		SafeYAML:                   src.SafeYAML,
		Revision:                   src.Revision,
		RuntimeRevision:            src.RuntimeRevision,
		StoredETag:                 src.StoredETag,
		CommittedETag:              src.CommittedETag,
		IsBaselineUnknown:          src.IsBaselineUnknown,
		StoredLayout:               src.StoredLayout,
		ClientKeys:                 slices.Clone(src.ClientKeys),
		ConfigFamilies:             families,
		RuntimeOnlyFam:             maps.Clone(src.RuntimeOnlyFam),
		FailedProviderFamilies:     maps.Clone(src.FailedProviderFamilies),
		ProviderSliceFailed:        src.ProviderSliceFailed,
		OpenAICompat:               cloneOpenAICompatEntries(src.OpenAICompat),
		OpenAIRuntime:              src.OpenAIRuntime,
		OpenAISliceFailed:          src.OpenAISliceFailed,
		OAuthAliases:               aliases,
		OAuthAliasesUnavailable:    src.OAuthAliasesUnavailable,
		OAuthExcluded:              excluded,
		OAuthExcludedUnavailable:   src.OAuthExcludedUnavailable,
		OAuthErrorRules:            errorRules,
		OAuthErrorRulesUnavailable: src.OAuthErrorRulesUnavailable,
		AuthFiles:                  cloneViaJSON(src.AuthFiles),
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
	reloadWatch := newRuntimeReloadWatch()

	fullConfigCheck := func(ctx context.Context, client *management.Client, probe stateRefreshProbe) (bool, error) {
		yamlDoc, err := client.ConfigYAML(ctx)
		if err != nil {
			return false, err
		}
		runtimeRevision, err := client.RuntimeConfigRevision(ctx)
		if err != nil {
			return false, err
		}
		return configyaml.ComputeRevision(yamlDoc) != probe.revision ||
			runtimeRevision != probe.runtimeRevision ||
			runtimeRevision == "" ||
			probe.needsReload, nil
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

	coord := statecoord.New(statecoord.Options[projectedConfigState]{
		DebounceWindow:  opts.DebounceWindow,
		MaxBatchWait:    opts.MaxBatchWait,
		RefreshInterval: opts.RefreshInterval,
		RefreshScopes:   slices.Clone(stateConfigScopes),
		Logger:          h.logger,
		Load: func(loadCtx context.Context) (projectedConfigState, error) {
			return h.loadUpstreamProjectedState(loadCtx)
		},
		OnCommit: func(committed projectedConfigState, version uint64) {
			reloadWatch.seedInitial(committed, version)
			secrets := collectSecrets(committed)
			stateSecretsMu.Lock()
			if version >= lastSecretVersion {
				lastSecretVersion = version
				lastViewYAML = committed.ViewYAML
				knownSecrets = secrets
			}
			stateSecretsMu.Unlock()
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
			return len(h.providerWrites.permits) > 0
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
			client, err := h.capabilityClient(ctx)
			if err != nil {
				return err
			}
			return h.ensureSnapshotRevisionMatchesUpstream(ctx, client, snapshot.Revision)
		},
		AfterFlush: func(ctx context.Context, _ []statecoord.DomainKey) {
			h.afterConfigWriteSideEffects()
			h.refreshCoordinatorBaseline(ctx)
		},
		PrepareHasChanged: func(state projectedConfigState) func(context.Context) (bool, error) {
			probe := extractStateRefreshProbe(state)
			if !conditionalRefresh {
				return func(ctx context.Context) (bool, error) {
					client, err := h.capabilityClient(ctx)
					if err != nil {
						return false, err
					}
					return fullConfigCheck(ctx, client, probe)
				}
			}
			checkMode := reloadWatch.nextCheckMode(probe)
			return func(ctx context.Context) (bool, error) {
				if probe.needsReload {
					return true, nil
				}
				client, err := h.capabilityClient(ctx)
				if err != nil {
					return false, err
				}
				if !management.IsStrongETag(probe.storedETag) {
					changed, checkErr := fullConfigCheck(ctx, client, probe)
					if checkErr == nil && !changed {
						reloadWatch.recordUnchanged(probe, checkMode)
					}
					return changed, checkErr
				}
				if checkMode == runtimeCheckModeSlowAudit {
					runtimeRevision, err := client.RuntimeConfigRevision(ctx)
					if err != nil {
						return false, err
					}
					if runtimeRevision == "" || runtimeRevision != probe.runtimeRevision {
						return true, nil
					}
					reloadWatch.recordUnchanged(probe, checkMode)
					return false, nil
				}
				etagResult, err := client.ConfigETagCheck(ctx, probe.storedETag)
				if err != nil {
					return false, err
				}
				if !etagResult.Reliable {
					changed, checkErr := fullConfigCheck(ctx, client, probe)
					if checkErr == nil && !changed {
						reloadWatch.recordUnchanged(probe, checkMode)
					}
					return changed, checkErr
				}
				if etagResult.Changed {
					return true, nil
				}
				if checkMode == runtimeCheckModeFastWatch {
					runtimeRevision, err := client.RuntimeConfigRevision(ctx)
					if err != nil {
						return false, err
					}
					if runtimeRevision == "" || runtimeRevision != probe.runtimeRevision {
						return true, nil
					}
				}
				reloadWatch.recordUnchanged(probe, checkMode)
				return false, nil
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
			for targetKey, toggle := range pendingMap {
				idx, ok := familyToggleTarget(snapshot.ConfigFamilies[family], liveEntries, targetKey)
				if !ok {
					return management.ErrConfigChanged
				}
				liveEntries[idx].ExcludedModels = management.SetExcludedAll(liveEntries[idx].ExcludedModels, toggle.Disabled)
			}
			if err := client.UpdateConfigAPIKeys(ctx, family, liveEntries); err != nil {
				return err
			}
			h.providerKeyMasks.invalidate()
			h.identityArchive.reset()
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
			return h.operationsService().SetManualCredentialStatusUnderGate(ctx, client,
				operations.CredentialTarget{Name: pending.Name, AuthIndex: pending.AuthIndex}, pending.Disabled, "")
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

// refreshCoordinatorBaseline publishes the complete upstream baseline, not
// just its YAML/revision. Newer mutations queued during the flush remain explicit
// overlays; unrelated projections must never keep data from an older revision.
func (h *Handler) refreshCoordinatorBaseline(ctx context.Context) {
	if h.stateCoord == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	fresh, err := h.loadUpstreamProjectedState(ctx)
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
			}
		case domain == stateDomainClientKeys:
			fresh.ClientKeys = slices.Clone(pending.ClientKeys)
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
				idx, ok := familyToggleTarget(pending.ConfigFamilies[family], fresh.ConfigFamilies[family], selector)
				if !ok {
					fresh.PendingFamilyToggles[family][selector] = toggle
					continue
				}
				entry := &fresh.ConfigFamilies[family][idx]
				fresh.PendingFamilyToggles[family][familyToggleSelector(idx, entry.AuthIndex, entry.APIKey)] = toggle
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
	client, err := h.capabilityClient(ctx)
	if err != nil {
		return projectedConfigState{}, err
	}

	runtimeRevision, err := client.RuntimeConfigRevision(ctx)
	if err != nil {
		return projectedConfigState{}, err
	}
	baselineYAML, meta, err := client.ConfigYAMLWithMeta(ctx)
	if err != nil {
		return projectedConfigState{}, err
	}
	scalars, err := client.ConfigScalars(ctx)
	if err != nil {
		return projectedConfigState{}, err
	}

	var (
		wg                         sync.WaitGroup
		viewYAML                   = baselineYAML
		storedLayout               = storedConfigLayoutUnknown
		clientKeys                 []string
		keysErr                    error
		openAICompat               []management.OpenAICompatibility
		openAIRuntime              bool
		openAIFailed               bool
		oauthAliases               = map[string][]managementOAuthModelAlias{}
		oauthAliasesUnavailable    bool
		oauthExcluded              = map[string][]string{}
		oauthExcludedUnavailable   bool
		oauthErrorRules            = map[string][]ProviderErrorRuleDTO{}
		oauthErrorRulesUnavailable bool
		authFiles                  []management.AuthFile
		authFilesUnavailable       bool
		familyEntries              = make([][]management.ConfigAPIKey, len(providerConfigFamilies))
		familyFallback             = make([]bool, len(providerConfigFamilies))
		familyFailed               = make([]bool, len(providerConfigFamilies))
	)

	wg.Go(func() {
		if isV8, _, errLayout := client.IsStoredConfigV8(ctx); errLayout == nil {
			storedLayout = storedConfigLayoutLegacy
			if isV8 {
				storedLayout = storedConfigLayoutV8
			}
		}
	})

	wg.Go(func() {
		clientKeys, keysErr = client.ClientAPIKeys(ctx)
	})

	wg.Go(func() {
		entries, errCompat := client.EditableOpenAICompatibility(ctx)
		if errCompat != nil {
			openAIFailed = !management.IsMissingCapability(errCompat)
			if runtime, runtimeErr := client.OpenAICompatibility(ctx); runtimeErr == nil {
				for i := range runtime.Entries {
					runtime.Entries[i].ConnectionPool = nil
					for ki := range runtime.Entries[i].APIKeyEntries {
						runtime.Entries[i].APIKeyEntries[ki].ConnectionPool = nil
					}
				}
				openAICompat = runtime.Entries
				openAIRuntime = true
				return
			} else if !management.IsMissingCapability(runtimeErr) {
				openAIFailed = true
			}
		} else {
			openAICompat = entries
		}
	})

	for idx, spec := range providerConfigFamilies {
		wg.Go(func() {
			entries, errFam := client.EditableConfigAPIKeys(ctx, spec.Family)
			if errFam != nil {
				familyFailed[idx] = !management.IsMissingCapability(errFam)
				if runtimeEntries, runtimeErr := client.ConfigAPIKeys(ctx, spec.Family); runtimeErr == nil {
					for i := range runtimeEntries {
						runtimeEntries[i].ConnectionPool = nil
					}
					familyEntries[idx] = runtimeEntries
					familyFallback[idx] = true
					return
				} else if !management.IsMissingCapability(runtimeErr) {
					familyFailed[idx] = true
				}
				return
			}
			familyEntries[idx] = entries
		})
	}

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

	wg.Go(func() {
		filesResp, errFiles := client.AuthFiles(ctx)
		if errFiles != nil {
			authFilesUnavailable = true
			return
		}
		authFiles = filesResp.Files
	})

	wg.Wait()

	currentYAML, currentMeta, err := client.ConfigYAMLWithMeta(ctx)
	if err != nil {
		return projectedConfigState{}, err
	}
	if currentYAML != baselineYAML || currentMeta.Header.Get("ETag") != meta.Header.Get("ETag") {
		return projectedConfigState{}, management.ErrConfigChanged
	}
	currentRuntimeRevision, err := client.RuntimeConfigRevision(ctx)
	if err != nil {
		return projectedConfigState{}, err
	}
	if currentRuntimeRevision != runtimeRevision {
		return projectedConfigState{}, management.ErrConfigChanged
	}
	if keysErr != nil && !management.IsMissingCapability(keysErr) {
		return projectedConfigState{}, keysErr
	}

	configFamilies := make(map[management.ConfigKeyFamily][]management.ConfigAPIKey, len(providerConfigFamilies))
	runtimeOnlyFam := make(map[management.ConfigKeyFamily]bool)
	failedFamilies := make(map[management.ConfigKeyFamily]bool)
	anyProviderSliceFailed := openAIFailed
	for idx, spec := range providerConfigFamilies {
		if familyEntries[idx] != nil {
			configFamilies[spec.Family] = familyEntries[idx]
		} else {
			configFamilies[spec.Family] = []management.ConfigAPIKey{}
		}
		if familyFallback[idx] || familyFailed[idx] {
			runtimeOnlyFam[spec.Family] = true
		}
		if familyFailed[idx] {
			failedFamilies[spec.Family] = true
			anyProviderSliceFailed = true
		}
	}
	if openAIFailed {
		openAIRuntime = true
	}
	if openAICompat == nil {
		openAICompat = []management.OpenAICompatibility{}
	}
	if clientKeys == nil {
		clientKeys = []string{}
	}

	safeYAML, err := configyaml.SanitizeSafeYAML(viewYAML)
	if err != nil {
		safeYAML = ""
	}
	if authFiles == nil {
		authFiles = []management.AuthFile{}
	}
	return projectedConfigState{
		Scalars:                    scalars,
		PendingScalars:             make(map[string]pendingScalarEntry),
		ViewYAML:                   viewYAML,
		SafeYAML:                   safeYAML,
		Revision:                   configyaml.ComputeRevision(viewYAML),
		RuntimeRevision:            runtimeRevision,
		StoredETag:                 meta.Header.Get("ETag"),
		StoredLayout:               storedLayout,
		ClientKeys:                 clientKeys,
		ConfigFamilies:             configFamilies,
		RuntimeOnlyFam:             runtimeOnlyFam,
		FailedProviderFamilies:     failedFamilies,
		ProviderSliceFailed:        anyProviderSliceFailed,
		OpenAICompat:               openAICompat,
		OpenAIRuntime:              openAIRuntime,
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
	if h == nil || h.stateCoord == nil {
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
	return management.WithConfigWriteObserver(ctx, func(etag string) {
		h.stateCoord.UpdateBaseline(func(state *projectedConfigState, _ []statecoord.DomainKey) {
			state.CommittedETag = etag
		})
	})
}

// Runtime auth indexes are regenerated by CPA. A queued toggle follows its
// unique credential identity, never the first credential sharing a key.
func familyToggleTarget(previous, current []management.ConfigAPIKey, selector string) (int, bool) {
	var target *management.ConfigAPIKey
	for idx := range previous {
		entry := &previous[idx]
		if familyToggleSelector(idx, entry.AuthIndex, entry.APIKey) == selector {
			if target != nil {
				return 0, false
			}
			target = entry
		}
	}
	if target == nil || target.APIKey == "" {
		return 0, false
	}
	match := -1
	for idx, entry := range current {
		if entry.APIKey == target.APIKey && entry.BaseURL == target.BaseURL && entry.Prefix == target.Prefix {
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
	ctx := request.Context()
	rec := h.buildPendingAuditRecord(request, action, targetType, targetID, details)
	isSync := isSyncWriteRequested(request)
	if !isSync && shouldFlushUnderGate == nil {
		return h.stateCoord.MutateWithAudit(ctx, domain, &rec, mutateFn)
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
			return h.stateCoord.MutateWithAudit(ctx, domain, &rec, mutateFn)
		}
	}
	h.configMu.Lock()
	defer h.configMu.Unlock()
	// Drain any pre-existing dirty domains before publishing this synchronous mutation so
	// an unrelated earlier domain's flush failure is never misreported as this write failing.
	_ = h.stateCoord.FlushWithinGate(h.trackCoordinatorWrites(request.Context()))
	version, err := h.stateCoord.MutateWithAudit(request.Context(), domain, &rec, mutateFn)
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
		entry = entry.ProviderRuntimeView()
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
				proxyURL:      k.ProxyURL,
				weight:        k.Weight,
			})
			keyEntries = append(keyEntries, ProviderKeyEntryDTO{
				ConnectionPool:          providerPoolSettingsDTO(k.ConnectionPool),
				EffectiveConnectionPool: providerPoolSettingsDTO(management.MergeConnectionPools(entry.ConnectionPool, k.ConnectionPool)),
				Index:                   ki,
				APIKey:                  k.APIKey,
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

		isPromptCacheKeySupported := entry.SupportPromptCacheKey
		items = append(items, ProviderItemDTO{
			ConnectionPool:  providerPoolGroupDTO(entry.Name, len(keyEntries), entry.ConnectionPool),
			ID:              id,
			Family:          openAICompatibilityFamily,
			Name:            name,
			UpstreamName:    entry.Name,
			Protocol:        "OpenAI Chat Completions",
			BaseURL:         entry.BaseURL,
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

var errRuntimeOnlyProviderSlice = errors.New("provider group ownership is unavailable from CPA; refusing uneditable status write")
