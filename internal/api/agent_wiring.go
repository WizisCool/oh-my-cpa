package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/agent"
	"github.com/oh-my-cpa/oh-my-cpa/internal/capability"
	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/gateway"
	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/operations"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
)

type agentState struct {
	once        sync.Once
	err         error
	runtime     *agent.Runtime
	executor    *capability.Executor
	oauthMu     sync.Mutex
	oauth       map[string]management.OAuthAuthURLResponse
	refreshMu   sync.Mutex
	lastRefresh map[string]time.Time
	cleanupMu   sync.Mutex
	lastCleanup time.Time
	catalogMu   sync.Mutex
	catalog     *clientKeyCatalog
	mcpAllowed  map[string]bool
	mcpMu       sync.Mutex
	mcp         http.Handler
	mcpStream   http.Handler
	mcpServers  map[string]any
}

// clientKeyCatalog is the fingerprint-to-key join, held for a moment.
//
// Resolving a fingerprint used to cost one CPA key list per call, and one Agent run resolves it
// once per model round: a five-round turn read the same list five times, on a client that the
// whole console shares. The results are key material, so the cache holds them in memory only,
// expires after a short window, and is never written to the database or to a log.
type clientKeyCatalog struct {
	baseURL string
	expires time.Time
	keys    map[string]string
}

const clientKeyCatalogTTL = 30 * time.Second

// boundCachedKeys caps the catalog by key count rather than by byte size: a deployment with
// thousands of client keys is better served by one extra CPA read than by holding all of them.
const boundCachedKeys = 256

func (h *Handler) cachedClientKeyForResolution(ctx context.Context, client *management.Client, fingerprint string) (string, error) {
	now := time.Now()
	h.agent.catalogMu.Lock()
	if catalog := h.agent.catalog; catalog != nil && catalog.baseURL == client.BaseURL() && now.Before(catalog.expires) {
		if key, ok := catalog.keys[fingerprint]; ok {
			h.agent.catalogMu.Unlock()
			return key, nil
		}
		h.agent.catalogMu.Unlock()
		// A miss against a warm catalog is still authoritative for its window: the key list was
		// read moments ago, and re-reading it per round is the cost this exists to remove.
		return "", errClientKeyMissing
	}
	h.agent.catalogMu.Unlock()

	keys, err := h.readClientAPIKeys(ctx, client)
	if err != nil {
		return "", err
	}
	index := make(map[string]string, len(keys))
	for _, key := range keys {
		key = strings.TrimSpace(key)
		identity, err := h.repo.UsageClientKeyFingerprint(key)
		if err != nil {
			return "", err
		}
		index[identity] = key
	}
	if len(index) <= boundCachedKeys {
		h.agent.catalogMu.Lock()
		h.agent.catalog = &clientKeyCatalog{baseURL: client.BaseURL(), expires: now.Add(clientKeyCatalogTTL), keys: index}
		h.agent.catalogMu.Unlock()
	}
	key, ok := index[fingerprint]
	if !ok {
		return "", errClientKeyMissing
	}
	return key, nil
}

// DefaultManagementClient returns the cached CPA management client for the
// default instance, sharing transport pools, v8 gate state, passive header
// observations, and credential/config singleflight caches across subsystems.
func (h *Handler) DefaultManagementClient(ctx context.Context) (*management.Client, error) {
	return h.capabilityClient(ctx)
}

func (h *Handler) capabilityClient(ctx context.Context) (*management.Client, error) {
	instance, err := h.repo.GetInstance(ctx, defaultInstanceID())
	if err != nil {
		return nil, err
	}
	return h.clientForInstance(ctx, instance)
}
func (h *Handler) inferenceClient(ctx context.Context, fingerprint string) (*gateway.Client, error) {
	if fingerprint == "" || len(fingerprint) > 256 {
		return nil, errors.New("invalid_parameters")
	}
	client, err := h.capabilityClient(ctx)
	if err != nil {
		return nil, err
	}
	key, err := h.cachedClientKeyForResolution(ctx, client, fingerprint)
	if err != nil {
		if errors.Is(err, errClientKeyMissing) {
			return nil, errors.New("resource_missing")
		}
		return nil, err
	}
	return gateway.NewClient(client.BaseURL(), key, h.cfg.TLSSkipVerify)
}
func (h *Handler) operationsService() *operations.Service {
	service := &operations.Service{TLSSkipVerify: h.cfg.TLSSkipVerify, Pricing: h.pricing, Repo: h.repo, Cipher: h.cipher, Client: h.capabilityClient, Now: h.now, Acquire: func(ctx context.Context) error {
		if err := h.providerWrites.acquire(ctx); err != nil {
			return errors.New("write_busy")
		}
		if err := h.flushCoordinatorUnderProviderGate(ctx); err != nil {
			h.providerWrites.release()
			return mapAgentProviderError(err)
		}
		return nil
	}, Release: h.providerWrites.release, Notify: func() {
		h.notifyModelCatalogChanged()
		h.invalidateCoordinator(
			"management-config",
			"management-providers",
			"management-providers-sanitized",
			"management-auth-files",
			"management-client-keys",
			"management-routing",
			"management-oauth-model-aliases",
			"management-oauth-excluded-models",
		)
	}}
	service.SkipQuotaAutoPause = h.cfg.IsDemoMode
	if !h.cfg.IsDemoMode {
		service.OnQuotaAutoPauseSync = h.recordOperationsAutoPauseSync
	}
	service.ModelSquareProvenance = h.cachedModelSquareProvenance
	service.ClientAPIKeys = h.readClientAPIKeys
	service.ListGatewayModels = func(ctx context.Context, client *management.Client, rawKey string) ([]gateway.Model, error) {
		return h.readCachedGatewayModels(ctx, client, "", rawKey)
	}
	service.ListProviders = func(ctx context.Context) ([]operations.Provider, error) {
		client, err := h.capabilityClient(ctx)
		if err != nil {
			return nil, err
		}
		items := h.readProviderItems(ctx, client)
		h.attachProviderMembershipTokens(items)
		_ = h.persistSharedAuthIndexes(ctx)
		result := []operations.Provider{}
		for _, item := range items {
			separator := strings.LastIndex(item.ID, "-")
			index := 0
			if separator >= 0 {
				index, _ = strconv.Atoi(item.ID[separator+1:])
			}
			models := item.Models
			if models == nil {
				models = []string{}
			}
			provider := operations.Provider{ID: item.ID, Family: item.Family, Index: index, Name: item.Name, UpstreamName: item.UpstreamName, AuthIndex: item.AuthIndex, IsDisabled: item.Disabled, Models: models}
			if item.Family == "vertex" {
				if item.Behavior != nil {
					provider.OpenAPI = item.Behavior.OpenAPI
					provider.OpenAPILocation = item.Behavior.OpenAPILocation
				}
				for _, model := range item.ModelEntries {
					override := providerOverrideInherit
					if model.Options != nil {
						override = openAPIOverrideState(model.Options.OpenAPI)
					}
					provider.ModelEntries = append(provider.ModelEntries, operations.ProviderModel{Name: model.Name, Alias: model.Alias, OpenAPI: override})
				}
			}
			provider.Revision, _ = h.providerOperationRevision(item)
			result = append(result, provider)
		}
		return result, nil
	}
	service.SetProviderStatus = func(ctx context.Context, input operations.ProviderStatus, revision string) error {
		client, err := h.capabilityClient(ctx)
		if err != nil {
			return err
		}
		items := h.readProviderItems(ctx, client)
		h.attachProviderMembershipTokens(items)
		_ = h.persistSharedAuthIndexes(ctx)
		var matched *ProviderItemDTO
		for i := range items {
			if items[i].ID == input.ID {
				matched = &items[i]
				break
			}
		}
		if matched == nil {
			return errors.New("resource_missing")
		}
		currentRev, err := h.providerOperationRevision(*matched)
		if err != nil || currentRev != revision {
			return errors.New("resource_conflict")
		}
		separator := strings.LastIndex(matched.ID, "-")
		index := 0
		if separator >= 0 {
			index, _ = strconv.Atoi(matched.ID[separator+1:])
		}
		req := patchProviderStatusRequest{
			Family:              matched.Family,
			Index:               index,
			Disabled:            input.IsDisabled,
			ExpectedAuthIndex:   matched.AuthIndex,
			ExpectedAuthIndexes: slices.Clone(matched.MembershipTokens),
			ExpectedName:        matched.UpstreamName,
			beforeWrite: func(ctx context.Context) error {
				current, err := service.FindProvider(ctx, input.ID)
				if err != nil {
					return err
				}
				if current.Revision != revision {
					return errors.New("resource_conflict")
				}
				return nil
			},
		}
		err = h.writeProviderStatus(ctx, client, req)
		if err == nil {
			service.Notify()
		}
		return err
	}
	service.Quotas = func(ctx context.Context) ([]operations.Quota, error) {
		client, err := h.capabilityClient(ctx)
		if err != nil {
			return nil, err
		}
		overview, err := h.buildQuotaOverview(ctx, client)
		if err != nil {
			return nil, err
		}
		result := []operations.Quota{}
		for _, item := range overview.Quotas {
			result = append(result, operations.SafeQuota(&item.NormalizedQuota))
		}
		return result, nil
	}
	service.RefreshQuota = func(ctx context.Context, authIndex string) (operations.Quota, error) {
		targetIndex := strings.TrimSpace(authIndex)
		client, err := h.capabilityClient(ctx)
		if err != nil {
			return operations.Quota{}, err
		}
		files, err := client.AuthFiles(ctx)
		if err != nil {
			return operations.Quota{}, err
		}
		for _, file := range files.Files {
			if strings.TrimSpace(file.AuthIndex) == targetIndex {
				h.agent.refreshMu.Lock()
				if time.Since(h.agent.lastRefresh[targetIndex]) < 30*time.Second {
					h.agent.refreshMu.Unlock()
					return operations.Quota{}, errors.New("write_busy")
				}
				if h.agent.lastRefresh == nil {
					h.agent.lastRefresh = map[string]time.Time{}
				}
				h.agent.lastRefresh[targetIndex] = time.Now()
				h.agent.refreshMu.Unlock()

				route := h.resolvePluginQuotaRoute(ctx, client.Plugins, file)
				if err := h.auditQuotaReadWithoutRequestForRoute(ctx, file, &route, "capability"); err != nil {
					return operations.Quota{}, errors.New(auditWriteFailedCode)
				}
				svc := h.newQuotaService(client)
				value, attemptedAtMS, err := h.refreshQuotaReadingWithAttemptAndRoute(ctx, svc, file, h.loadPriorNormalizedQuota(ctx, file), &route)
				if auditErr := h.recordQuotaReadOutcomeWithoutRequestForRoute(ctx, file, &route, "capability", value, err); auditErr != nil {
					return operations.Quota{}, errors.New(auditWriteFailedCode)
				}
				if err != nil {
					return operations.Quota{}, err
				}
				if err = h.commitQuotaReadAfterAuditForRoute(ctx, svc, file, value, attemptedAtMS, &route); err != nil {
					h.recordQuotaReadAttempt(ctx, file, attemptedAtMS, nil, errQuotaSnapshotPersistFailed)
					h.invalidateReadCachesForScopes("management-quota")
					h.publishStateSync("management-quota")
					return operations.Quota{}, err
				}
				h.attachQuotaCapacity(ctx, value, h.now().UnixMilli())
				h.invalidateCoordinator("management-auth-files", "management-quota")
				return operations.SafeQuota(value), nil
			}
		}
		return operations.Quota{}, errors.New("resource_missing")
	}
	service.ActOnQuota = func(ctx context.Context, target operations.CredentialTarget, action, revision string) error {
		if err := h.providerWrites.acquire(ctx); err != nil {
			return errors.New("write_busy")
		}
		defer h.providerWrites.release()
		if err := h.flushCoordinatorUnderProviderGate(ctx); err != nil {
			return mapAgentProviderError(err)
		}
		if err := service.CheckCredential(ctx, target, revision); err != nil {
			return err
		}
		client, err := h.capabilityClient(ctx)
		if err != nil {
			return err
		}
		audited := func(string, string, string, string, map[string]any) error { return nil }
		if action == "redeem" {
			_, err = h.redeemQuotaCredit(ctx, client, target.AuthIndex, "", audited)
		} else {
			_, err = h.clearQuotaCooldown(ctx, client, target.AuthIndex, "quota.clear_cooldown", audited)
		}
		if err == nil {
			h.invalidateCoordinator("management-auth-files", "management-quota")
		}
		return mapAgentProviderError(err)
	}
	service.OAuthModelAliases = func(ctx context.Context) (map[string][]operations.OAuthModelAlias, string, error) {
		client, err := h.capabilityClient(ctx)
		if err != nil {
			return nil, "", err
		}
		raw, err := client.OAuthModelAliases(ctx)
		if err != nil {
			return nil, "", err
		}
		projected, err := projectManagementOAuthModelAliases(raw)
		if err != nil {
			return nil, "", err
		}
		result := make(map[string][]operations.OAuthModelAlias, len(projected))
		for provider, entries := range projected {
			converted := make([]operations.OAuthModelAlias, 0, len(entries))
			for _, entry := range entries {
				converted = append(converted, operations.OAuthModelAlias{Name: entry.Name, Alias: entry.Alias, Fork: entry.Fork, DisplayName: entry.DisplayName, ForceMapping: entry.ForceMapping, OpenAPI: entry.OpenAPI})
			}
			result[provider] = converted
		}
		encoded, err := json.Marshal(projected)
		if err != nil {
			return nil, "", err
		}
		revision, err := h.cipher.Fingerprint("oauth-model-alias-operation", string(encoded))
		if err != nil {
			return nil, "", err
		}
		return result, revision, nil
	}
	service.NormalizeOAuthModelAliases = func(provider string, aliases []operations.OAuthModelAlias) (string, []operations.OAuthModelAlias, error) {
		normalizedProvider, err := normalizeManagementOAuthModelAliasProvider(provider)
		if err != nil {
			return "", nil, errors.New("invalid_parameters")
		}
		converted := make([]managementOAuthModelAlias, 0, len(aliases))
		for _, entry := range aliases {
			converted = append(converted, managementOAuthModelAlias{Name: entry.Name, Alias: entry.Alias, Fork: entry.Fork, DisplayName: entry.DisplayName, ForceMapping: entry.ForceMapping, OpenAPI: entry.OpenAPI})
		}
		if err := validateOAuthAliasFamily(normalizedProvider, converted); err != nil {
			return "", nil, err
		}
		normalized, err := normalizeManagementOAuthModelAliases(converted)
		if err != nil {
			return "", nil, errors.New("invalid_parameters")
		}
		result := make([]operations.OAuthModelAlias, 0, len(normalized))
		for _, entry := range normalized {
			result = append(result, operations.OAuthModelAlias{Name: entry.Name, Alias: entry.Alias, Fork: entry.Fork, DisplayName: entry.DisplayName, ForceMapping: entry.ForceMapping, OpenAPI: entry.OpenAPI})
		}
		return normalizedProvider, result, nil
	}
	service.SetOAuthModelAliases = func(ctx context.Context, provider string, aliases []operations.OAuthModelAlias, revision string) error {
		client, err := h.capabilityClient(ctx)
		if err != nil {
			return err
		}
		converted := make([]managementOAuthModelAlias, 0, len(aliases))
		for _, entry := range aliases {
			converted = append(converted, managementOAuthModelAlias{Name: entry.Name, Alias: entry.Alias, Fork: entry.Fork, DisplayName: entry.DisplayName, ForceMapping: entry.ForceMapping, OpenAPI: entry.OpenAPI})
		}
		_, err = h.applyManagementOAuthModelAliases(ctx, client, provider, converted, func(ctx context.Context) error {
			_, current, err := service.OAuthModelAliases(ctx)
			if err != nil {
				return err
			}
			if current != revision {
				return errors.New("resource_conflict")
			}
			return nil
		})
		return mapAgentProviderError(err)
	}
	service.OAuthExcludedModels = func(ctx context.Context) (map[string][]string, string, error) {
		client, err := h.capabilityClient(ctx)
		if err != nil {
			return nil, "", err
		}
		raw, err := client.OAuthExcludedModels(ctx)
		if err != nil {
			return nil, "", err
		}
		projected, err := projectManagementOAuthExcludedModels(raw)
		if err != nil {
			return nil, "", err
		}
		encoded, err := json.Marshal(projected)
		if err != nil {
			return nil, "", err
		}
		revision, err := h.cipher.Fingerprint("oauth-excluded-models-operation", string(encoded))
		if err != nil {
			return nil, "", err
		}
		return projected, revision, nil
	}
	service.NormalizeOAuthExclusions = func(provider string, rules []string) (string, []string, error) {
		normalizedProvider, err := normalizeManagementOAuthModelAliasProvider(provider)
		if err != nil {
			return "", nil, errors.New("invalid_parameters")
		}
		normalized, err := normalizeManagementOAuthExcludedModels(rules)
		if err != nil {
			return "", nil, errors.New("invalid_parameters")
		}
		return normalizedProvider, normalized, nil
	}
	service.SetOAuthExcludedModels = func(ctx context.Context, provider string, rules []string, revision string) error {
		client, err := h.capabilityClient(ctx)
		if err != nil {
			return err
		}
		_, err = h.applyManagementOAuthExcludedModels(ctx, client, provider, rules, func(ctx context.Context) error {
			_, current, err := service.OAuthExcludedModels(ctx)
			if err != nil {
				return err
			}
			if current != revision {
				return errors.New("resource_conflict")
			}
			return nil
		})
		return mapAgentProviderError(err)
	}
	service.NormalizeCredentialFields = func(fields map[string]any) (map[string]any, error) {
		raw := make(map[string]json.RawMessage, len(fields))
		for key, value := range fields {
			encoded, err := json.Marshal(value)
			if err != nil {
				return nil, errors.New("invalid_parameters")
			}
			raw[key] = encoded
		}
		normalized, err := normalizeManagementAuthFileFields(raw)
		if err != nil {
			return nil, errors.New("invalid_parameters")
		}
		return normalized, nil
	}
	service.UpdateCredentialFields = func(ctx context.Context, target operations.CredentialTarget, fields map[string]any, revision string) error {
		client, err := h.capabilityClient(ctx)
		if err != nil {
			return err
		}
		if err := h.providerWrites.acquire(ctx); err != nil {
			return errors.New("write_busy")
		}
		defer h.providerWrites.release()
		if err := h.flushCoordinatorUnderProviderGate(ctx); err != nil {
			return mapAgentProviderError(err)
		}
		if err := service.CheckCredential(ctx, target, revision); err != nil {
			return err
		}
		_, err = h.applyManagementAuthFileFields(ctx, client, target.Name, target.AuthIndex, fields)
		if errors.Is(err, errAuthFileFieldNotApplicable) {
			return errors.New("invalid_parameters")
		}
		if err == nil {
			h.invalidateCoordinator("management-auth-files", "management-routing", "management-quota")
		}
		return mapAgentProviderError(err)
	}
	service.ReadRouting = func(ctx context.Context) (operations.RoutingBoard, error) {
		client, err := h.capabilityClient(ctx)
		if err != nil {
			return operations.RoutingBoard{}, err
		}
		return h.readRoutingBoard(ctx, client)
	}
	service.ApplyRouting = func(ctx context.Context, plan operations.NormalizedRoutingPlan) (operations.RoutingOutcome, error) {
		client, err := h.capabilityClient(ctx)
		if err != nil {
			return operations.RoutingOutcome{}, err
		}
		// The capability executor owns the audit of an Agent operation.
		outcome, err := h.applyRoutingPlan(ctx, client, plan, func(string, string, string, string, map[string]any) error { return nil })
		var refusal *providerWriteError
		if errors.As(err, &refusal) && refusal.status == http.StatusBadRequest {
			return outcome, errors.New("invalid_parameters")
		}
		// Every other error is a refusal before anything was written.
		if errors.Is(err, errProviderWriteBusy) {
			return outcome, errors.New("write_busy")
		}
		return outcome, err
	}
	service.ReleaseSessionAffinity = func(ctx context.Context, selector management.SessionAffinityReleaseSelector) (operations.SessionAffinityReleaseOutcome, error) {
		client, err := h.capabilityClient(ctx)
		if err != nil {
			return operations.SessionAffinityReleaseOutcome{}, err
		}
		// The capability executor owns the audit of an Agent operation.
		outcome, err := h.releaseSessionAffinity(ctx, client, selector, func(string, string, string, string, map[string]any) error { return nil })
		if err != nil {
			var refusal *providerWriteError
			if errors.As(err, &refusal) {
				switch refusal.code {
				case "invalid_parameters":
					return operations.SessionAffinityReleaseOutcome{}, errors.New("invalid_parameters")
				case sessionAffinityCredentialNotFoundCode:
					return operations.SessionAffinityReleaseOutcome{}, errors.New("resource_missing")
				case sessionAffinityUnsupportedCode:
					return operations.SessionAffinityReleaseOutcome{}, errors.New("capability_unavailable")
				}
			}
			if errors.Is(err, errProviderWriteBusy) {
				return operations.SessionAffinityReleaseOutcome{}, errors.New("write_busy")
			}
			return operations.SessionAffinityReleaseOutcome{}, mapAgentProviderError(err)
		}
		return outcome, nil
	}
	h.bindProviderOperations(service)
	h.bindWarmupOperations(service)
	h.bindAnalyticsOperations(service)
	return service
}
func (h *Handler) ensureAgent() error {
	h.agent.once.Do(func() {
		registry := capability.NewRegistry()
		h.agent.err = h.operationsService().Register(registry)
		if h.agent.err == nil {
			h.agent.err = agent.RegisterPromptOpenUI(registry)
		}
		if h.agent.err == nil {
			h.agent.err = agent.RegisterAskQuestion(registry)
		}
		if h.agent.err != nil {
			return
		}
		store := repository.AgentStore{Repo: h.repo, Cipher: h.cipher}
		executor := &capability.Executor{Registry: registry, Store: store, Authorize: func(_ context.Context, id, _ string) bool { return h.auth != nil && id == h.auth.CapabilityIdentity() }, VerifyHuman: h.verifyAgentOAuth}
		h.agent.executor = executor
		allowed := map[string]bool{}
		for _, def := range registry.List(capability.Principal{Adapter: "mcp", IsAdmin: true}) {
			allowed[def.Name] = true
		}
		h.agent.mcpAllowed = allowed
		h.agent.runtime = &agent.Runtime{Executor: executor, Store: store, Location: h.repo.Timezone().Location, Slots: h.playgroundSlots, Client: func(ctx context.Context, fingerprint string) (agent.ModelClient, error) {
			return h.inferenceClient(ctx, fingerprint)
		}}
		h.agent.oauth = map[string]management.OAuthAuthURLResponse{}
	})
	if h.agent.err == nil && h.agent.cleanupMu.TryLock() {
		defer h.agent.cleanupMu.Unlock()
		if time.Since(h.agent.lastCleanup) > time.Minute {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if h.agent.executor.Store.Purge(ctx) == nil {
				h.agent.lastCleanup = time.Now()
			}
			// The key catalog is the one place this console holds client keys in memory. It is
			// dropped on a cadence of its own rather than trusted to expire in place, so a
			// suspended or idle process does not keep credentials it is not using.
			h.agent.catalogMu.Lock()
			if catalog := h.agent.catalog; catalog != nil && time.Now().After(catalog.expires) {
				h.agent.catalog = nil
			}
			h.agent.catalogMu.Unlock()
			h.agent.oauthMu.Lock()
			for id := range h.agent.oauth {
				operation, err := h.agent.executor.Get(ctx, agent.PRINCIPAL, id)
				if err != nil || operation.Status != "pending" {
					delete(h.agent.oauth, id)
				}
			}
			h.agent.oauthMu.Unlock()
		}
	}
	return h.agent.err
}
