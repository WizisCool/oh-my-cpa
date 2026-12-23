package management

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
)

// CLIENT_KEYS_PATH is where v8 keeps the client authentication keys.
var CLIENT_KEYS_PATH = []string{"access", "api-keys"}

// ClientAPIKeys reads the client authentication keys from the v8 view.
func (c *Client) ClientAPIKeys(ctx context.Context) ([]string, error) {
	view, _, err := c.ConfigView(ctx)
	if err != nil {
		return nil, err
	}
	return ClientAPIKeysFromView(view), nil
}

// ClientAPIKeysFromView extracts client authentication keys from an
// already-fetched v8 configuration view.
func ClientAPIKeysFromView(view map[string]any) []string {
	value, _ := ValueAt(view, CLIENT_KEYS_PATH)
	items, _ := value.([]any)
	keys := make([]string, 0, len(items))
	for _, item := range items {
		if key, ok := item.(string); ok {
			keys = append(keys, key)
		}
	}
	return keys
}

// UpdateClientAPIKeys replaces the client authentication keys.
func (c *Client) UpdateClientAPIKeys(ctx context.Context, keys []string) error {
	if keys == nil {
		keys = []string{}
	}
	return c.ApplyConfigChanges(WithBackupReason(ctx, BackupReasonClientKeys), []ConfigChange{{Path: CLIENT_KEYS_PATH, Value: keys}})
}

type OpenAICompatibility struct {
	ConnectionPool *ConnectionPoolConfig `json:"connection-pool,omitempty"`
	Name           string                `json:"name"`
	AuthIndex      string                `json:"auth-index,omitempty"`
	AccountID      string                `json:"account-id,omitempty"`
	Disabled       bool                  `json:"disabled"`
	Prefix         string                `json:"prefix,omitempty"`
	Priority       *int                  `json:"priority,omitempty"`
	DisableCooling *bool                 `json:"disable-cooling,omitempty"`
	BaseURL        string                `json:"base-url"`
	APIKeyEntries  []APIKeyEntry         `json:"api-key-entries,omitempty"`
	LegacyAPIKeys  []string              `json:"api-keys,omitempty"`
	Models         []ModelAlias          `json:"models,omitempty"`
	Headers        map[string]string     `json:"headers,omitempty"`
	// RequestRetry overrides the global retry count. CPA reads nil or a negative
	// value as "use the global setting" and 0 as "no additional retry rounds".
	RequestRetry          *int                     `json:"request-retry,omitempty"`
	RequestScopedErrors   []RequestScopedErrorRule `json:"request-scoped-errors,omitempty"`
	SupportPromptCacheKey bool                     `json:"support-prompt-cache-key,omitempty"`

	// extra keeps the settings the console does not model through a whole-list
	// write.
	extra wireExtras
	// storedGroupIndexPlus1 is 1 + the group's index in CPA's stored
	// api-keys.openai-compatibility list; 0 means unset.
	storedGroupIndexPlus1 int
	// storedSnapshot preserves stored-only (runtime-omitted) groups across
	// whole-family writes so editing or deleting active entries never drops them.
	storedSnapshot *storedOpenAICompatSnapshot
}

// RequestScopedErrorRule tells CPA how to treat one class of upstream error for
// the request that hit it. A rule applies only when its status is positive, at
// least one of its patterns is non-empty and its action is one CPA knows; CPA
// skips any other rule without reporting it.
type RequestScopedErrorRule struct {
	Status int      `json:"status,omitempty"`
	Match  []string `json:"match,omitempty"`
	// The wire name is CPA's own spelling.
	MatchRegex []string `json:"match-regexr,omitempty"`
	Action     string   `json:"action,omitempty"`

	extra wireExtras
}

type requestScopedErrorRuleFields RequestScopedErrorRule

var requestScopedErrorRuleModelledFields = modelledWireFields(reflect.TypeOf(requestScopedErrorRuleFields{}))

func (r *RequestScopedErrorRule) UnmarshalJSON(data []byte) error {
	var fields requestScopedErrorRuleFields
	extra, err := decodeWithExtras(data, &fields, requestScopedErrorRuleModelledFields)
	if err != nil {
		return err
	}
	*r = RequestScopedErrorRule(fields)
	r.extra = extra
	return nil
}

func (r RequestScopedErrorRule) MarshalJSON() ([]byte, error) {
	return encodeWithExtras(requestScopedErrorRuleFields(r), r.extra)
}

// IsSameRule reports whether two rules agree on every setting the console
// edits, so an unchanged rule can keep the settings it does not.
func (r RequestScopedErrorRule) IsSameRule(other RequestScopedErrorRule) bool {
	return r.Status == other.Status && r.Action == other.Action &&
		slices.Equal(r.Match, other.Match) && slices.Equal(r.MatchRegex, other.MatchRegex)
}

type openAICompatibilityFields OpenAICompatibility

var openAICompatibilityModelledFields = modelledWireFields(reflect.TypeOf(openAICompatibilityFields{}))

func (o *OpenAICompatibility) UnmarshalJSON(data []byte) error {
	var fields openAICompatibilityFields
	extra, err := decodeWithExtras(data, &fields, openAICompatibilityModelledFields)
	if err != nil {
		return err
	}
	extra = promoteAuthIndexExtra(extra, &fields.AuthIndex)
	*o = OpenAICompatibility(fields)
	o.extra = extra
	return nil
}

func (o OpenAICompatibility) MarshalJSON() ([]byte, error) {
	return encodeWithExtras(openAICompatibilityFields(o), o.extra)
}

// OpenAICompatibilityLabelPrefix is what CPA puts in front of a compatibility
// provider's own name when it labels a usage record that provider served, so a
// provider called "Cline Pass" labels its requests `openai-compatible-cline pass`.
//
// It is declared here, beside the configuration it is derived from, because several
// layers have to agree on it: the dashboard's provider grouping, the request list's
// resolution of which key answered, and any fixture that stands in for a gateway.
// A divergence between them would not fail loudly - it would silently stop matching.
const OpenAICompatibilityLabelPrefix = "openai-compatible-"

type APIKeyEntry struct {
	ConnectionPool *ConnectionPoolConfig `json:"connection-pool,omitempty"`
	APIKey         string                `json:"api-key"`
	AuthIndex      string                `json:"auth-index,omitempty"`
	AccountID      string                `json:"account-id,omitempty"`
	ProxyURL       string                `json:"proxy-url,omitempty"`
	Weight         *int                  `json:"weight,omitempty"`

	extra wireExtras
}

type apiKeyEntryFields APIKeyEntry

var apiKeyEntryModelledFields = modelledWireFields(reflect.TypeOf(apiKeyEntryFields{}))

func (e *APIKeyEntry) UnmarshalJSON(data []byte) error {
	var fields apiKeyEntryFields
	extra, err := decodeWithExtras(data, &fields, apiKeyEntryModelledFields)
	if err != nil {
		return err
	}
	extra = promoteAuthIndexExtra(extra, &fields.AuthIndex)
	*e = APIKeyEntry(fields)
	e.extra = extra
	return nil
}

func (e APIKeyEntry) MarshalJSON() ([]byte, error) {
	return encodeWithExtras(apiKeyEntryFields(e), e.extra)
}

type ThinkingSupport struct {
	Min            int      `json:"min,omitempty"`
	Max            int      `json:"max,omitempty"`
	ZeroAllowed    bool     `json:"zero_allowed,omitempty"`
	DynamicAllowed bool     `json:"dynamic_allowed,omitempty"`
	Levels         []string `json:"levels,omitempty"`
}

type ModelAlias struct {
	OpenAPI          *bool            `json:"openapi,omitempty"`
	Name             string           `json:"name"`
	Alias            string           `json:"alias,omitempty"`
	DisplayName      string           `json:"display-name,omitempty"`
	Image            bool             `json:"image,omitempty"`
	MaxContextLength int              `json:"max-context-length,omitempty"`
	ForceMapping     bool             `json:"force-mapping,omitempty"`
	IsCompat         bool             `json:"is-compat,omitempty"`
	Thinking         *ThinkingSupport `json:"thinking,omitempty"`
	// The settings below exist on some families' entries only (the first on
	// Codex-shaped ones, the rest on OpenAI-compatible ones); CPA refuses a
	// configuration that states one elsewhere.
	SupportConfigurationUpdate bool     `json:"support-configuration-update,omitempty"`
	InputModalities            []string `json:"input-modalities,omitempty"`
	OutputModalities           []string `json:"output-modalities,omitempty"`
	UseMaxCompletionTokens     bool     `json:"use-max-completion-tokens,omitempty"`

	// extra keeps the settings of a model this struct does not declare, which
	// every provider write sends back for every model of the family.
	extra wireExtras
}

type modelAliasFields ModelAlias

var modelAliasModelledFields = modelledWireFields(reflect.TypeOf(modelAliasFields{}))

func (m *ModelAlias) UnmarshalJSON(data []byte) error {
	var fields modelAliasFields
	extra, err := decodeWithExtras(data, &fields, modelAliasModelledFields)
	if err != nil {
		return err
	}
	*m = ModelAlias(fields)
	m.extra = extra
	return nil
}

func (m ModelAlias) MarshalJSON() ([]byte, error) {
	return encodeWithExtras(modelAliasFields(m), m.extra)
}

// WithUnmodelledFieldsOf returns the model carrying another's unmodelled
// settings, for an edit that restates every modelled field of a stored model.
func (m ModelAlias) WithUnmodelledFieldsOf(stored ModelAlias) ModelAlias {
	m.extra = stored.extra
	return m
}

// ConfiguredModelRoute keeps the configured upstream identity separate from its client label.
type ConfiguredModelRoute struct {
	UpstreamModel string
	CallPoint     string
}

func configuredModelRoutes(models []ModelAlias, prefix string) []ConfiguredModelRoute {
	prefix = strings.Trim(strings.TrimSpace(prefix), "/")
	routes := make([]ConfiguredModelRoute, 0, len(models))
	for _, model := range models {
		name := strings.TrimSpace(model.Name)
		if name == "" {
			continue
		}
		callPoint := strings.TrimSpace(model.Alias)
		if callPoint == "" {
			callPoint = name
		}
		if prefix != "" {
			callPoint = prefix + "/" + callPoint
		}
		routes = append(routes, ConfiguredModelRoute{UpstreamModel: name, CallPoint: callPoint})
	}
	return routes
}

// ConfiguredModelProvider is non-secret provenance captured alongside the model directory.
type ConfiguredModelProvider struct {
	EndpointHost   string
	ID             string
	AuthIndex      string
	Family         string
	Name           string
	Prefix         string
	Channel        string
	Priority       int
	IsOAuth        bool
	Models         []string
	Routes         []ConfiguredModelRoute
	ExcludedModels []string
}

// ModelAliasFamily names the family a credential belongs to, the key its provider-wide OAuth
// model aliases are stored under: CPA's own provider label when the gateway reports one, else
// its type.
func ModelAliasFamily(file AuthFile) string {
	family := strings.ToLower(strings.TrimSpace(file.Provider))
	if family == "" {
		family = strings.ToLower(strings.TrimSpace(file.Type))
	}
	if family == "" {
		family = "unknown"
	}
	return family
}

// ListPricingModelIDs includes the upstreams OAuth usage records are billed under,
// without adding those hidden names to the provider's client-visible Models.
func (provider ConfiguredModelProvider) ListPricingModelIDs() []string {
	models := slices.Clone(provider.Models)
	if provider.IsOAuth {
		for _, route := range provider.Routes {
			if route.UpstreamModel != "" {
				models = append(models, route.UpstreamModel)
			}
		}
	}
	sort.Strings(models)
	return slices.Compact(models)
}

// Only the hostname is needed to reuse provider icon inference; URL credentials,
// paths and query parameters never belong in pricing identity metadata.
func pricingEndpointHost(rawURL string) string {
	parsed, err := url.Parse(rawURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return ""
	}
	return parsed.Hostname()
}

type ConfiguredModelSnapshot struct {
	Models          map[string]string
	Providers       []ConfiguredModelProvider
	OAuthAliases    map[string][]OAuthModelAlias
	HasOAuthAliases bool
}

func (c *Client) ListConfiguredModelCatalog(ctx context.Context) (map[string]string, error) {
	snapshot, err := c.ListConfiguredModelSnapshot(ctx)
	return snapshot.Models, err
}

// ListConfiguredModelSnapshot is exhaustive and refuses partial results because
// pricing replaces persisted membership from it. A failed source must not prune rates.
func (c *Client) ListConfiguredModelSnapshot(ctx context.Context) (ConfiguredModelSnapshot, error) {
	snapshot, err := c.listConfiguredModelSnapshot(ctx, -1, true)
	if err != nil {
		return ConfiguredModelSnapshot{}, err
	}
	return snapshot, nil
}

// Two waves are enough to enrich small installations without a per-account
// network cost on larger ones; unknown membership remains explicitly partial.
const MODEL_PROVENANCE_READ_LIMIT = 8

// credentialCatalogSweepConcurrency bounds per-credential model/metadata reads
// during a catalog sweep (matching routing's concurrency limit).
const credentialCatalogSweepConcurrency = 12

// ListConfiguredModelProvenance bounds credential lookups for read-only enrichment.
// It returns known membership even on error; callers must mark it incomplete and
// must never use this snapshot to replace a persisted catalog. The caller owns
// the deadline shared with its other enrichment reads.
func (c *Client) ListConfiguredModelProvenance(ctx context.Context) (ConfiguredModelSnapshot, error) {
	return c.listConfiguredModelSnapshot(ctx, MODEL_PROVENANCE_READ_LIMIT, false)
}

// ListAllConfiguredModelProvenance visits every credential for background enrichment.
// It reads reported membership without downloading credential files for pricing aliases.
// Like the bounded display read, a failed sweep can return partial membership.
func (c *Client) ListAllConfiguredModelProvenance(ctx context.Context) (ConfiguredModelSnapshot, error) {
	return c.listConfiguredModelSnapshot(ctx, -1, false)
}

// listConfiguredModelSnapshot shares discovery while keeping pricing-only file reads optional.
func (c *Client) listConfiguredModelSnapshot(ctx context.Context, maxModelReads int, readCredentialAliases bool) (ConfiguredModelSnapshot, error) {
	if c == nil {
		return ConfiguredModelSnapshot{}, errors.New("CPA client is not initialized")
	}
	providers := make(map[string]*ConfiguredModelProvider)
	addProvider := func(provider ConfiguredModelProvider, models []string) {
		current := providers[provider.ID]
		if current == nil {
			providerCopy := provider
			current = &providerCopy
			current.Models = nil
			current.Routes = nil
			providers[provider.ID] = current
		}
		current.Routes = append(current.Routes, provider.Routes...)
		if provider.Priority > current.Priority {
			current.Priority = provider.Priority
		}
		for _, model := range models {
			if model = strings.TrimSpace(model); model != "" {
				current.Models = append(current.Models, model)
			}
		}
	}
	priorityOf := func(priority *int) int {
		if priority == nil {
			return 0
		}
		return *priority
	}
	modelSet := make(map[string]string)
	add := func(id, target string) {
		id = strings.TrimSpace(id)
		target = strings.TrimSpace(target)
		if id == "" {
			return
		}
		if old, ok := modelSet[id]; ok && old != target {
			modelSet[id] = ""
		} else if !ok {
			modelSet[id] = target
		}
	}
	var errs []error
	var oauthAliases map[string][]OAuthModelAlias
	hasOAuthAliases := false

	// Fetch AuthFiles and the root v8 ConfigView concurrently. On real CPA v8
	// gateways (where GET /v8/management/config returns "config-version": 8),
	// that single ConfigView supplies all 7 API-key families, OpenAI-compat,
	// and OAuth model aliases atomically — eliminating 9 redundant ConfigV8
	// lock+parse+auth-clone calls per sweep.
	// Ensure the v8 capability probe has run once so gateways emitting strong
	// SHA-256 ETags on /config-version immediately take the single-GET
	// ConfigView fast path (1 ConfigV8 lock instead of 9 subpath locks), while
	// partial mocks that do not implement /config keep using subpath reads.
	if !c.HasStrongConfigViewETag() {
		_ = c.ManagementAPI(ctx)
	}
	useRootConfigView := c.HasStrongConfigViewETag()

	var (
		authResp      AuthFilesResponse
		authErr       error
		configView    map[string]any
		configMeta    ResponseMeta
		configErr     error
		configReadSeq = c.configReadSeq()
		initWG        sync.WaitGroup
	)
	initWG.Add(1)
	go func() {
		defer initWG.Done()
		authResp, authErr = c.AuthFiles(ctx)
	}()
	if useRootConfigView {
		initWG.Add(1)
		go func() {
			defer initWG.Done()
			configView, configMeta, configErr = c.ConfigView(ctx)
		}()
	}
	initWG.Wait()

	familyEntries := make([][]ConfigAPIKey, len(ConfigKeyFamilies))
	familyErrs := make([]error, len(ConfigKeyFamilies))
	var oaiEntries []OpenAICompatibility
	var oaiErr error
	var configWG sync.WaitGroup
	var (
		apiKeysView map[string]any
		apiKeysETag string
		hasAPIKeys  bool
		oauthView   map[string]any
		hasOAuth    bool
	)
	if useRootConfigView && configErr == nil {
		etag := configMeta.Header.Get("ETag")
		apiKeysView, apiKeysETag, hasAPIKeys = c.ResolveAuthoritativeAPIKeysView(ctx, configView, etag)
		oauthView, hasOAuth = c.ResolveAuthoritativeOAuthView(ctx, configView, etag)
	}
	if hasAPIKeys {
		for idx, family := range ConfigKeyFamilies {
			familyEntries[idx], familyErrs[idx] = EditableConfigAPIKeysFromView(apiKeysView, apiKeysETag, family)
		}
		oaiEntries, oaiErr = EditableOpenAICompatibilityFromView(apiKeysView, apiKeysETag)
	} else {
		for idx, family := range ConfigKeyFamilies {
			configWG.Add(1)
			go func(i int, fam ConfigKeyFamily) {
				defer configWG.Done()
				familyEntries[i], familyErrs[i] = c.EditableConfigAPIKeys(ctx, fam)
			}(idx, family)
		}
		configWG.Add(1)
		go func() {
			defer configWG.Done()
			oaiEntries, oaiErr = c.EditableOpenAICompatibility(ctx)
		}()
	}

	if authErr != nil {
		errs = append(errs, fmt.Errorf("auth-files: %w", authErr))
	} else {
		liveNames := make(map[string]struct{}, len(authResp.Files))
		for _, file := range authResp.Files {
			if name := strings.TrimSpace(file.Name); name != "" {
				liveNames[name] = struct{}{}
			}
		}
		store := c.credentialCache()
		scope := c.cacheScope()
		store.prune(scope, liveNames)

		aliases := map[string][]OAuthModelAlias{}
		lookupConfigKey := ""
		if hasOAuth {
			stored, aliasErr := OAuthModelAliasesFromView(oauthView)
			if aliasErr != nil {
				errs = append(errs, fmt.Errorf("oauth model aliases: %w", aliasErr))
			} else {
				aliases = stored
				candidateKey := oauthAliasesConfigKey(configMeta, aliases)
				isCurrent := store.observeConfigKeyIfSeq(scope, candidateKey, configReadSeq)
				if isCurrent && !strings.HasPrefix(candidateKey, "etag:") {
					lookupConfigKey = candidateKey
				}
				hasOAuthAliases = true
			}
		} else {
			for _, file := range authResp.Files {
				if file.Disabled {
					continue
				}
				aliasReadSeq := c.configReadSeq()
				stored, aliasMeta, aliasErr := c.oauthModelAliasesWithMeta(ctx)
				if aliasErr != nil {
					errs = append(errs, fmt.Errorf("oauth model aliases: %w", aliasErr))
				} else {
					aliases = stored
					candidateKey := oauthAliasesConfigKey(aliasMeta, aliases)
					isCurrent := store.observeConfigKeyIfSeq(scope, candidateKey, aliasReadSeq)
					// When the alias response lacks a strong ETag (digest-only key)
					// and has not been superseded by a newer write, pass it through
					// so external alias edits are not masked by an older cached
					// strong ETag. When a strong ETag is present, keep lookupConfigKey
					// empty so lookups follow the write-sequence-guarded store key.
					if isCurrent && !strings.HasPrefix(candidateKey, "etag:") {
						lookupConfigKey = candidateKey
					}
				}
				hasOAuthAliases = aliasErr == nil
				break
			}
		}
		// Credential membership can vary with account tier and routing rules, so a
		// fetched list only describes that credential, never its entire family.
		resolved := make([][]AuthModel, len(authResp.Files))
		credentialRules := make([][]OAuthModelAlias, len(authResp.Files))
		credentialPrefixes := make([]string, len(authResp.Files))
		failures := make([]error, len(authResp.Files))
		aliasFailures := make([]error, len(authResp.Files))

		type credentialReadItem struct {
			index        int
			file         AuthFile
			needsModels  bool
			needsAliases bool
		}
		pending := make([]credentialReadItem, 0, len(authResp.Files))
		effectiveConfigKey, _ := store.resolveModelsConfigKey(scope, lookupConfigKey)

		for i, file := range authResp.Files {
			if file.Disabled {
				continue
			}
			needsModels := len(file.Models) == 0
			// Only pricing needs credential-local aliases; display provenance uses
			// gateway-reported membership without downloading credential material.
			needsAliases := readCredentialAliases && !file.RuntimeOnly && file.Name != ""
			// A reported list is membership the gateway already answered for, so it
			// survives a budget that has no room for the optional alias read.
			if !needsModels {
				resolved[i] = file.Models
			}
			if !needsModels && !needsAliases {
				continue
			}
			if needsModels && file.Name == "" {
				failures[i] = errors.New("auth file is missing its model identity")
				continue
			}
			name := strings.TrimSpace(file.Name)
			if needsModels {
				if wm, ok := credentialModelsWatermark(file); ok {
					if cached, hit := store.getModels(scope, name, wm, effectiveConfigKey); hit {
						resolved[i] = cached
						needsModels = false
					}
				}
			}
			if needsAliases {
				if wm, ok := credentialMetaWatermark(file); ok {
					if cachedMeta, hit := store.getMeta(scope, name, wm); hit {
						credentialRules[i] = cachedMeta.aliases
						credentialPrefixes[i] = cachedMeta.prefix
						needsAliases = false
					}
				}
			}
			if !needsModels && !needsAliases {
				continue
			}
			pending = append(pending, credentialReadItem{
				index:        i,
				file:         file,
				needsModels:  needsModels,
				needsAliases: needsAliases,
			})
		}

		hasSkippedReads := false
		if maxModelReads >= 0 && len(pending) > maxModelReads {
			hasSkippedReads = true
			pending = pending[:maxModelReads]
		}
		if len(pending) > 0 {
			var nextIdx atomic.Int64
			var skipped atomic.Bool
			workerCount := min(credentialCatalogSweepConcurrency, len(pending))
			var credWG sync.WaitGroup
			credWG.Add(workerCount)
			for range workerCount {
				go func() {
					defer credWG.Done()
					for {
						if ctx.Err() != nil {
							skipped.Store(true)
							return
						}
						pos := int(nextIdx.Add(1) - 1)
						if pos >= len(pending) {
							return
						}
						if ctx.Err() != nil {
							skipped.Store(true)
							return
						}
						item := pending[pos]
						if item.needsModels && item.needsAliases {
							var itemWG sync.WaitGroup
							itemWG.Add(2)
							go func() {
								defer itemWG.Done()
								models, _, err := c.cachedAuthFileModels(ctx, item.file, lookupConfigKey)
								if err != nil {
									// Named here rather than at the aggregate, because this is the only
									// place the file the failure belongs to is still in hand.
									failures[item.index] = fmt.Errorf("auth-file %q models: %w", item.file.Name, err)
									return
								}
								resolved[item.index] = models
							}()
							go func() {
								defer itemWG.Done()
								meta, _, err := c.cachedCredentialCatalogMeta(ctx, item.file)
								if err != nil {
									aliasFailures[item.index] = fmt.Errorf("auth-file %q model aliases: %w", item.file.Name, err)
									return
								}
								credentialRules[item.index] = meta.aliases
								credentialPrefixes[item.index] = meta.prefix
							}()
							itemWG.Wait()
							continue
						}
						if item.needsModels {
							models, _, err := c.cachedAuthFileModels(ctx, item.file, lookupConfigKey)
							if err != nil {
								failures[item.index] = fmt.Errorf("auth-file %q models: %w", item.file.Name, err)
								continue
							}
							resolved[item.index] = models
						}
						// A credential's own aliases are resolved before its provider's, and
						// they exist only in the credential file. A credential that cannot be
						// read is a failed source: publishing without it would prune the hidden
						// upstream and its rate, so the snapshot is refused instead.
						if item.needsAliases {
							meta, _, err := c.cachedCredentialCatalogMeta(ctx, item.file)
							if err != nil {
								aliasFailures[item.index] = fmt.Errorf("auth-file %q model aliases: %w", item.file.Name, err)
								continue
							}
							credentialRules[item.index] = meta.aliases
							credentialPrefixes[item.index] = meta.prefix
						}
					}
				}()
			}
			credWG.Wait()
			if skipped.Load() {
				hasSkippedReads = true
			}
		}
		if hasSkippedReads {
			// A skipped read leaves route provenance unknown, which is what the
			// partial snapshot reports. The pricing catalog never reaches this: its
			// exhaustive read has no budget and only cancels.
			if err := ctx.Err(); err != nil {
				errs = append(errs, err)
			} else {
				errs = append(errs, errors.New("credential discovery limit reached"))
			}
		}
		oauthAliases = aliases
		for i, models := range resolved {
			if failures[i] != nil {
				errs = append(errs, failures[i])
				continue
			}
			if aliasFailures[i] != nil {
				errs = append(errs, aliasFailures[i])
				continue
			}
			file := authResp.Files[i]
			family := ModelAliasFamily(file)
			if file.Disabled {
				continue
			}
			// Credential rules lead the provider's list because CPA resolves them first,
			// and they stay this credential's own: a rule another credential of the
			// family stores must not retarget this one's call point.
			rules := append(slices.Clone(credentialRules[i]), aliases[family]...)
			prefix := strings.Trim(strings.TrimSpace(file.Prefix), "/")
			if prefix == "" {
				prefix = credentialPrefixes[i]
			}
			identities := make([]string, 0, len(models))
			routes := make([]ConfiguredModelRoute, 0, len(models))
			for _, model := range models {
				callPoint := strings.TrimSpace(model.ID)
				if callPoint == "" {
					continue
				}
				unprefixed := callPoint
				if prefix != "" {
					if stripped, ok := StripModelPrefix(callPoint, prefix); ok {
						unprefixed = stripped
					}
				}
				target := ResolveOAuthModelAlias(unprefixed, rules)
				// The registered call point proves this rule is active. Its hidden
				// upstream is billable even when fork=false or force-model-prefix=true,
				// but is not a callable ID.
				if target != callPoint {
					add(target, target)
				}
				add(callPoint, target)
				identities = append(identities, callPoint)
				routes = append(routes, ConfiguredModelRoute{UpstreamModel: target, CallPoint: callPoint})
			}
			addProvider(ConfiguredModelProvider{ID: "oauth:" + family, Family: family, Name: family, Channel: family, Priority: file.Priority, IsOAuth: true, Routes: routes}, identities)
		}
	}

	configWG.Wait()

	// Every config API-key family contributes its models the same way, so the
	// families are walked rather than repeated. A family CPA cannot answer for
	// is reported per family, which keeps a newly added credential list from
	// silently disappearing out of the catalog.
	for idx, family := range ConfigKeyFamilies {
		entries, err := familyEntries[idx], familyErrs[idx]
		if err != nil {
			// CPA v8.1.29+ answers 404 {"error":"not_found"} for an unconfigured
			// family, which configValueAtWithMeta already normalizes to (nil, nil).
			// Any remaining error (including a plain 404/405/501 route failure)
			// must fail the snapshot rather than silently publishing an empty family.
			errs = append(errs, fmt.Errorf("%s: %w", family, err))
			continue
		}
		for entryIndex, entry := range entries {
			if IsExcludedAll(entry.ExcludedModels) {
				continue
			}
			identities := make([]string, 0, len(entry.Models)*2)
			for _, model := range entry.Models {
				identities = append(identities, model.Name, model.Alias)
			}
			addProvider(ConfiguredModelProvider{ID: fmt.Sprintf("%s-%d", family, entryIndex), AuthIndex: entry.AuthIndex, Family: string(family), Prefix: entry.Prefix, EndpointHost: pricingEndpointHost(entry.ProviderRuntimeView().BaseURL), Channel: string(family), Priority: priorityOf(entry.Priority), Routes: configuredModelRoutes(entry.Models, entry.Prefix), ExcludedModels: entry.ExcludedModels}, identities)
			for _, m := range entry.Models {
				name := strings.TrimSpace(m.Name)
				if name != "" {
					add(name, name)
				}
				alias := strings.TrimSpace(m.Alias)
				if alias != "" {
					add(alias, name)
				}
			}
		}
	}

	if oaiErr != nil {
		errs = append(errs, fmt.Errorf("openai-compatibility: %w", oaiErr))
	} else {
		for entryIndex, entry := range oaiEntries {
			if entry.Disabled {
				continue
			}
			identities := make([]string, 0, len(entry.Models)*2)
			for _, model := range entry.Models {
				identities = append(identities, model.Name, model.Alias)
			}
			addProvider(ConfiguredModelProvider{ID: fmt.Sprintf("openai-compat-%d", entryIndex), Family: "openai-compatibility", Name: entry.Name, Prefix: entry.Prefix, EndpointHost: pricingEndpointHost(entry.BaseURL), Channel: OpenAICompatibilityLabelPrefix + strings.ToLower(entry.Name), Priority: priorityOf(entry.Priority), Routes: configuredModelRoutes(entry.Models, entry.Prefix)}, identities)
			for _, m := range entry.Models {
				name := strings.TrimSpace(m.Name)
				if name != "" {
					add(name, name)
				}
				alias := strings.TrimSpace(m.Alias)
				if alias != "" {
					add(alias, name)
				}
			}
		}
	}

	snapshot := ConfiguredModelSnapshot{Models: modelSet, Providers: make([]ConfiguredModelProvider, 0, len(providers)), OAuthAliases: oauthAliases, HasOAuthAliases: hasOAuthAliases}
	for _, provider := range providers {
		sort.Strings(provider.Models)
		provider.Models = slices.Compact(provider.Models)
		if provider.Models == nil {
			provider.Models = []string{}
		}
		snapshot.Providers = append(snapshot.Providers, *provider)
	}
	sort.Slice(snapshot.Providers, func(i, j int) bool { return snapshot.Providers[i].ID < snapshot.Providers[j].ID })
	if len(errs) > 0 {
		return snapshot, &catalogError{failures: errs}
	}
	return snapshot, nil
}

// catalogError aggregates the failures of one catalog read.
//
// It exists so the message stays on a single line - this text is persisted as the
// pricing sync's last error and rendered in a one-line telemetry strip, where a
// list of sources run together reads as one sentence - while `Unwrap() []error`
// still lets `errors.Is` and `errors.As` reach the original failures. That is what
// lets a caller tell a gateway that does not have the endpoint apart from one that
// failed to answer (`IsMissingCapability`), which an aggregated string cannot
// express however carefully it is formatted.
type catalogError struct {
	failures []error
}

func (e *catalogError) Error() string {
	messages := make([]string, 0, len(e.failures))
	for _, failure := range e.failures {
		messages = append(messages, failure.Error())
	}
	return "incomplete CPA model catalog: " + strings.Join(messages, "; ")
}

func (e *catalogError) Unwrap() []error { return e.failures }

// ListAllConfiguredModels is the ID-only view of the authoritative catalog.
func (c *Client) ListAllConfiguredModels(ctx context.Context) ([]string, error) {
	models, err := c.ListConfiguredModelCatalog(ctx)
	if err != nil {
		return nil, err
	}
	result := make([]string, 0, len(models))
	for m := range models {
		result = append(result, m)
	}
	sort.Strings(result)
	return result, nil
}
