package api

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"strings"
	"sync"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
	"github.com/oh-my-cpa/oh-my-cpa/internal/security"
	"github.com/oh-my-cpa/oh-my-cpa/internal/statecoord"
)

type ProviderKeyEntryDTO struct {
	ConnectionPool          *ProviderConnectionPoolSettingsDTO `json:"connection_pool"`
	EffectiveConnectionPool *ProviderConnectionPoolSettingsDTO `json:"effective_connection_pool"`
	// DisableImageGeneration is codex-only: stored per-key override ("inherit",
	// "false", "true", "chat", "passthrough"). Omitted for non-Codex families or
	// runtime-only fallback reads where stored key ownership is unavailable.
	DisableImageGeneration string `json:"disable_image_generation,omitempty"`
	Index                  int    `json:"index"`
	APIKey                 string `json:"api_key"`
	AccountID              string `json:"account_id,omitempty"`
	ProxyURL               string `json:"proxy_url,omitempty"`
	Weight                 *int   `json:"weight,omitempty"`
}

type ThinkingDTO struct {
	Levels []string `json:"levels,omitempty"`
}

type ProviderModelDTO struct {
	Name     string       `json:"name"`
	Alias    string       `json:"alias,omitempty"`
	Image    bool         `json:"image,omitempty"`
	Thinking *ThinkingDTO `json:"thinking,omitempty"`
	// Options is absent for a model with none of the advanced settings.
	Options *ProviderModelOptionsDTO `json:"options,omitempty"`
}

type ProviderItemDTO struct {
	ConnectionPool *ProviderConnectionPoolGroupDTO `json:"connection_pool,omitempty"`
	ID             string                          `json:"id"`
	Family         string                          `json:"family"`
	Name           string                          `json:"name"`
	// UpstreamName is the name the provider carries in CPA's own configuration,
	// recorded before a local custom name replaces it.
	//
	// It is not a secret - it is a label the operator wrote in config.yaml - and it
	// is the only sound way to join a stored request record back to the provider
	// that served it: CPA labels the usage queue with "openai-compatible-<name>",
	// so once Name has been overridden by a custom name the original is
	// unrecoverable and the join could only be guessed. Only the
	// openai-compatibility family names its entries upstream, so this stays empty
	// for the positional families, which CPA labels by family instead.
	UpstreamName string `json:"upstream_name,omitempty"`
	Protocol     string `json:"protocol"`
	BaseURL      string `json:"base_url,omitempty"`
	// AccountID is the openai-compatibility provider-level default account-id
	// inherited by keys without their own override.
	AccountID string `json:"account_id,omitempty"`
	// KeyAccountIDs lists the distinct non-empty effective account-ids configured
	// across this connection's keys. It is non-secret operator metadata so
	// sanitized provider projections still render account attribution without
	// exposing plaintext keys.
	KeyAccountIDs  []string `json:"key_account_ids,omitempty"`
	Prefix         string   `json:"prefix,omitempty"`
	Priority       *int     `json:"priority,omitempty"`
	DisableCooling bool     `json:"disable_cooling"`
	AuthIndex      string   `json:"auth_index,omitempty"`
	// AuthIndexes are the runtime auth indexes of every key the provider holds. A request
	// record names the index of the key that served it, which is the only sound way to credit
	// traffic to a provider: CPA labels a family's keys by the family alone.
	AuthIndexes []string `json:"auth_indexes,omitempty"`
	// MembershipTokens carries one secret-free write-precondition identity per
	// stored credential in order: the key's live CPA runtime auth_index when
	// present and unique within its family, its keyed-HMAC identity fingerprint
	// when CPA omits a live index or assigns the same runtime auth_index to
	// multiple sibling credentials, or an empty string in that credential's
	// position when the credential cannot provide an unambiguous write
	// confirmation (e.g. identical visible siblings or unavailable
	// fingerprinting). Never populated with archived auth_indexes or plaintext
	// secrets.
	MembershipTokens []string `json:"membership_tokens,omitempty"`
	// ConnectionMemberIDs lists every runtime positional ID that belongs to this
	// CPA configuration group when queried with connection=true.
	ConnectionMemberIDs []string                  `json:"connection_member_ids,omitempty"`
	Models              []string                  `json:"models,omitempty"`
	ModelEntries        []ProviderModelDTO        `json:"model_entries,omitempty"`
	Disabled            bool                      `json:"disabled"`
	KeyConfigured       bool                      `json:"key_configured"`
	APIKey              string                    `json:"api_key,omitempty"`
	KeyEntries          []ProviderKeyEntryDTO     `json:"key_entries,omitempty"`
	Headers             map[string]string         `json:"headers,omitempty"`
	ProxyConfigured     bool                      `json:"proxy_configured"`
	RuntimePolicy       *ProviderRuntimePolicyDTO `json:"runtime_policy,omitempty"`
	// Behavior is nil for a family with no request-behaviour switches.
	Behavior *ProviderBehaviorDTO `json:"behavior,omitempty"`

	// Website is the provider's own homepage. It is Oh My CPA management metadata
	// rather than a CPA configuration field - CPA has nowhere to put it - so it is
	// stored beside the display name and joined on the same positional id. Only an
	// absolute http/https URL is ever reported, because the list renders it as a
	// link.
	Website   string `json:"website,omitempty"`
	TestModel string `json:"test_model,omitempty"`

	// BalanceKeyConfigured reports a stored account key the provider's balance is read with
	// (OpenRouter's management key). The key is write-only: a save sets or clears it, and a
	// read reports only that it exists and, in the key-management projection, its mask.
	BalanceKeyConfigured bool   `json:"balance_key_configured,omitempty"`
	BalanceKeyMask       string `json:"balance_key_mask,omitempty"`

	// runtimeKeys stays internal so non-reveal projections can recover disabled
	// auth_indexes and record key masks without exposing plaintext keys in JSON.
	runtimeKeys          []providerRuntimeKey
	recoveredAuthIndexes map[string]bool
	// isGroupContinuation marks runtime keys after the first key of the same
	// stored CPA v8 configuration group so connection=true folds them into one
	// connection without affecting flat runtime projections.
	isGroupContinuation bool
	// connectionDefaults holds the stored group's own defaults for the anchor
	// row of a stored CPA v8 group so connection=true never promotes key 0's
	// overrides into group-level form fields.
	connectionDefaults *providerConnectionDefaults
}

type providerConnectionDefaults struct {
	BaseURL        string
	Prefix         string
	Priority       *int
	Headers        map[string]string
	Models         []string
	ModelEntries   []ProviderModelDTO
	DisableCooling bool
	RuntimePolicy  *ProviderRuntimePolicyDTO
	Behavior       *ProviderBehaviorDTO
}

// providerConfigFamilySpec describes one of CPA's config API-key credential
// families as the console presents and manages it.
//
// The families differ only in constants: which CPA list carries them, the
// positional id their rows get, and the name and protocol a row falls back to.
// They share one credential schema and one whole-list write, so they are data
// here instead of one copy of every code path per family - adding a provider whose
// credentials CPA stores this way is a row in providerConfigFamilies plus its
// console-side presentation.
type providerConfigFamilySpec struct {
	Family      management.ConfigKeyFamily
	IDPrefix    string
	DefaultName string
	// PrefixLabel names the family inside a derived row name, e.g. "Codex (team)"
	// for an entry whose configured prefix is "team".
	PrefixLabel string
	Protocol    string
	// RequiresBaseURL marks a family whose entries CPA discards when they carry
	// no base URL. CPA does so silently and still answers the write with 200, so
	// the console refuses such an entry up front instead of reporting a save
	// whose row then never appears.
	RequiresBaseURL bool
	// PullProtocol is the auth dialect the family's upstream expects on a
	// model-list request; empty means the OpenAI bearer dialect.
	PullProtocol string
}

// providerConfigFamilies is the ordered registry of config API-key families the
// console manages. The declared order is the provider list's row order.
var providerConfigFamilies = []providerConfigFamilySpec{
	{Family: management.ConfigFamilyCodex, IDPrefix: "codex-", DefaultName: "Codex / Responses", PrefixLabel: "Codex", Protocol: "OpenAI Responses", RequiresBaseURL: true},
	{Family: management.ConfigFamilyClaude, IDPrefix: "claude-", DefaultName: "Anthropic Claude", PrefixLabel: "Claude", Protocol: "Anthropic Messages", PullProtocol: "anthropic"},
	{Family: management.ConfigFamilyGemini, IDPrefix: "gemini-", DefaultName: "Google Gemini", PrefixLabel: "Gemini", Protocol: "Gemini Generate Content", PullProtocol: "gemini"},
	{Family: management.ConfigFamilyMeta, IDPrefix: "meta-", DefaultName: "Meta Muse", PrefixLabel: "Meta", Protocol: "Meta Muse"},
	{Family: management.ConfigFamilyXAI, IDPrefix: "xai-", DefaultName: "xAI Grok", PrefixLabel: "xAI", Protocol: "xAI Grok", RequiresBaseURL: true},
	{Family: management.ConfigFamilyVertex, IDPrefix: "vertex-", DefaultName: "Vertex AI", PrefixLabel: "Vertex", Protocol: "Vertex Generate Content", PullProtocol: "gemini"},
	{Family: management.ConfigFamilyInteractions, IDPrefix: "interactions-", DefaultName: "Gemini Interactions", PrefixLabel: "Interactions", Protocol: "Interactions API", PullProtocol: "gemini"},
}

// lookupProviderConfigFamily resolves a provider family name to its registry row.
func lookupProviderConfigFamily(family string) (providerConfigFamilySpec, bool) {
	normalized := strings.ToLower(strings.TrimSpace(family))
	for _, spec := range providerConfigFamilies {
		if string(spec.Family) == normalized {
			return spec, true
		}
	}
	return providerConfigFamilySpec{}, false
}

// configKeyProviderItems projects one family's credential list into provider rows.
func configKeyProviderItems(spec providerConfigFamilySpec, entries []management.ConfigAPIKey, customNames map[string]string) []ProviderItemDTO {
	items := make([]ProviderItemDTO, 0, len(entries))
	capabilities := providerPolicyCapabilitiesFor(string(spec.Family))
	anchorCustomName := ""
	for i, entry := range entries {
		isGroupContinuation := i > 0 && management.SameConfigKeyGroup(entries[i-1], entry)
		rawAnchorKey := entry.StoredKeyRaw()
		var defaults *providerConnectionDefaults
		if !isGroupContinuation {
			if groupDefaults, ok, err := entry.StoredGroupDefaults(); err == nil && ok {
				groupBaseURL := strings.TrimSpace(groupDefaults.BaseURL)
				if groupBaseURL == "" {
					if !rawKeyHasBaseURLOverride(rawAnchorKey) {
						groupBaseURL = strings.TrimSpace(entry.ProviderRuntimeView().BaseURL)
					} else {
						groupBaseURL = management.CanonicalFamilyEndpoint(spec.Family, "")
					}
				}
				groupModels, groupModelEntries := configProviderModels(groupDefaults.Models)
				defaults = &providerConnectionDefaults{
					BaseURL:        groupBaseURL,
					Prefix:         groupDefaults.Prefix,
					Priority:       groupDefaults.Priority,
					Headers:        maps.Clone(groupDefaults.Headers),
					Models:         groupModels,
					ModelEntries:   groupModelEntries,
					DisableCooling: groupDefaults.DisableCooling != nil && *groupDefaults.DisableCooling,
					RuntimePolicy:  providerRuntimePolicyDTO(groupDefaults.DisableCooling, groupDefaults.RequestRetry, groupDefaults.RequestScopedErrors, capabilities),
					Behavior:       configKeyBehaviorDTO(groupDefaults, capabilities),
				}
			}
		}

		// Capture the exact stored-endpoint membership scope before
		// ProviderRuntimeView substitutes an implicit default base URL so
		// membership tokens preserve every distinction CPA's runtime keeps.
		memberScope := management.ConfigKeyMemberIdentityScope(spec.Family, entry)
		entry = entry.ProviderRuntimeView()
		id := fmt.Sprintf("%s%d", spec.IDPrefix, i)
		ownCustomName := ""
		if customNames != nil {
			ownCustomName = customNames[id]
		}
		if !isGroupContinuation {
			anchorCustomName = ownCustomName
		}
		name := spec.DefaultName
		if ownCustomName != "" {
			name = ownCustomName
		} else if isGroupContinuation && anchorCustomName != "" {
			name = anchorCustomName
		} else if entry.Prefix != "" {
			name = fmt.Sprintf("%s (%s)", spec.PrefixLabel, entry.Prefix)
		}

		models, modelEntries := configProviderModels(entry.Models)

		keyDisableImageGen := rawKeyDisableImageGenerationState(rawAnchorKey, capabilities)
		keyEntries := make([]ProviderKeyEntryDTO, 0)
		var runtimeKeys []providerRuntimeKey
		if strings.TrimSpace(entry.APIKey) != "" {
			pool := entry.ConnectionPoolContext()
			keyEntries = append(keyEntries, ProviderKeyEntryDTO{
				ConnectionPool:          providerPoolSettingsDTO(pool.Override),
				EffectiveConnectionPool: providerPoolSettingsDTO(pool.Effective),
				DisableImageGeneration:  keyDisableImageGen,
				Index:                   0,
				APIKey:                  entry.APIKey,
				AccountID:               strings.TrimSpace(entry.AccountID),
				ProxyURL:                entry.ProxyURL,
				Weight:                  entry.Weight,
			})
		}
		if memberScope != "" {
			runtimeKeys = []providerRuntimeKey{{
				authIndex:     entry.AuthIndex,
				liveAuthIndex: entry.AuthIndex,
				apiKey:        entry.APIKey,
				baseURL:       entry.BaseURL,
				memberScope:   memberScope,
			}}
		}

		var disableCoolingVal bool
		if entry.DisableCooling != nil {
			disableCoolingVal = *entry.DisableCooling
		}

		// CPA disables config API-key credentials through the excluded-all marker
		// in excluded-models; the UI state must follow that truth.
		pool := entry.ConnectionPoolContext()
		items = append(items, ProviderItemDTO{
			ConnectionPool:      providerPoolGroupDTO(pool.GroupName, pool.GroupSize, pool.Group),
			ID:                  id,
			Family:              string(spec.Family),
			Name:                name,
			Protocol:            spec.Protocol,
			BaseURL:             entry.BaseURL,
			KeyAccountIDs:       nonEmptyStrings(entry.AccountID),
			Prefix:              entry.Prefix,
			Priority:            entry.Priority,
			DisableCooling:      disableCoolingVal,
			AuthIndex:           entry.AuthIndex,
			AuthIndexes:         nonEmptyStrings(entry.AuthIndex),
			Models:              models,
			ModelEntries:        modelEntries,
			Disabled:            management.IsExcludedAll(entry.ExcludedModels),
			KeyConfigured:       strings.TrimSpace(entry.APIKey) != "",
			APIKey:              entry.APIKey,
			KeyEntries:          keyEntries,
			Headers:             entry.Headers,
			ProxyConfigured:     strings.TrimSpace(entry.ProxyURL) != "",
			RuntimePolicy:       providerRuntimePolicyDTO(entry.DisableCooling, entry.RequestRetry, entry.RequestScopedErrors, capabilities),
			Behavior:            configKeyBehaviorDTO(entry, capabilities),
			runtimeKeys:         runtimeKeys,
			isGroupContinuation: isGroupContinuation,
			connectionDefaults:  defaults,
		})
	}
	return items
}

func configProviderModels(aliases []management.ModelAlias) ([]string, []ProviderModelDTO) {
	models := make([]string, 0, len(aliases))
	modelEntries := make([]ProviderModelDTO, 0, len(aliases))
	for _, m := range aliases {
		if m.Name != "" {
			models = append(models, m.Name)
		}
		var thinking *ThinkingDTO
		if m.Thinking != nil && len(m.Thinking.Levels) > 0 {
			thinking = &ThinkingDTO{Levels: m.Thinking.Levels}
		}
		modelEntries = append(modelEntries, ProviderModelDTO{
			Name:     m.Name,
			Alias:    m.Alias,
			Image:    m.Image,
			Thinking: thinking,
			Options:  providerModelOptionsDTO(m),
		})
	}
	return models, modelEntries
}

// nonEmptyStrings keeps the values that carry text, trimmed.
func nonEmptyStrings(values ...string) []string {
	kept := make([]string, 0, len(values))
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			kept = append(kept, trimmed)
		}
	}
	return kept
}

func appendUniqueAccountIDs(dst []string, values ...string) []string {
	for _, value := range values {
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			continue
		}
		exists := false
		for _, existing := range dst {
			if existing == trimmed {
				exists = true
				break
			}
		}
		if !exists {
			dst = append(dst, trimmed)
		}
	}
	return dst
}

// collectCompatKeyAccountIDs returns the distinct non-empty effective
// account-ids across an openai-compatibility provider's keys (falling back to
// the provider-level default when a key omits its own override, or when the
// provider has no key entries yet).
func collectCompatKeyAccountIDs(providerAccountID string, entries []management.APIKeyEntry, legacyCount int) []string {
	defaultID := strings.TrimSpace(providerAccountID)
	var ids []string
	for _, entry := range entries {
		effective := strings.TrimSpace(entry.AccountID)
		if effective == "" {
			effective = defaultID
		}
		ids = appendUniqueAccountIDs(ids, effective)
	}
	if legacyCount > 0 && defaultID != "" {
		ids = appendUniqueAccountIDs(ids, defaultID)
	}
	if len(entries) == 0 && legacyCount == 0 && defaultID != "" {
		ids = appendUniqueAccountIDs(ids, defaultID)
	}
	return ids
}

// revealedProviderKeyCount counts the distinct credential entries in a provider
// response. KeyEntries is the complete list for both provider shapes, while a
// legacy response may carry only the first APIKey; counting both would report the
// compatibility providers' first key twice.
func revealedProviderKeyCount(items []ProviderItemDTO) int {
	count := 0
	for _, item := range items {
		if len(item.KeyEntries) > 0 {
			count += len(item.KeyEntries)
		} else if item.APIKey != "" {
			count++
		}
	}
	return count
}

// ManagementProviderListResponseDTO lists configured provider entries and optional state version.
type ManagementProviderListResponseDTO struct {
	Providers []ProviderItemDTO `json:"providers"`
	Total     int               `json:"total"`
	Version   uint64            `json:"version,omitempty"`
}

// @Summary List configured AI providers
// @Description Return configured AI providers with optional raw API key reveal (audited fail-closed when include_keys=true).
// @Tags Providers
// @Produce json
// @Security CookieAuth
// @Param include_keys query boolean false "Include raw API keys (audited fail-closed; refused in demo)"
// @Param connection query boolean false "List one API connection per CPA configuration group"
// @Param If-None-Match header string false "ETag from a previous response (applies when include_keys is false)"
// @Success 200 {object} ManagementProviderListResponseDTO
// @Success 304 "Not Modified"
// @Failure 401 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Router /v1/management/providers [get]
func (h *Handler) listManagementProviders(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	client, ok := h.managementClientOrError(writer, request)
	if !ok {
		return
	}
	// Downstream provider keys are plaintext only for the page whose contract
	// includes key management. Every other consumer (icon resolution, usage
	// pages) must request the sanitized projection; the secret never reaches
	// responses those pages receive.
	includeKeys := h.revealKeysAllowed(request)
	isConnection := isConnectionRequest(request)

	var items []ProviderItemDTO
	var version uint64
	var layoutRev uint64
	var isComplete bool
	for attempt := 0; attempt < 3; attempt++ {
		revBefore := h.loadProviderLayoutRevision(request.Context())
		items, version, isComplete = h.readProviderItemsCore(request.Context(), client)
		if isConnection {
			items = h.groupProviderConnections(items, includeKeys)
		} else {
			h.attachProviderMembershipTokens(items)
		}
		_ = h.persistSharedAuthIndexes(request.Context())
		balanceKeys, _ := h.loadProviderBalanceKeys(request.Context())
		attachProviderBalanceKeyMasks(items, balanceKeys)
		layoutRev = revBefore
		if h.loadProviderLayoutRevision(request.Context()) == revBefore {
			break
		}
	}

	if !includeKeys {
		// The sanitized projection keeps the configured/absent signal but
		// strips plaintext key material, custom request headers (which may carry
		// authorization tokens), and URL userinfo/query credentials across both
		// flat and grouped connection responses.
		for index := range items {
			items[index].APIKey = ""
			items[index].KeyEntries = nil
			items[index].BalanceKeyMask = ""
			items[index].Headers = nil
			items[index].BaseURL = security.PublicURL(items[index].BaseURL)
		}
	} else {
		// The reveal is the audit boundary: a masked response carries no credential,
		// so it is not a credential read and must not fill the log on every poll.
		if auditErr := h.recordAudit(request, "provider.reveal_keys", "provider", "list", "success", map[string]any{
			"provider_count": len(items),
			"key_count":      revealedProviderKeyCount(items),
		}); auditErr != nil {
			writeAuditFailure(writer, "audit log failure; provider key reveal aborted")
			return
		}
	}
	setStateVersionHeader(writer, version)
	setProviderLayoutRevisionHeader(writer, layoutRev)
	responseDTO := ManagementProviderListResponseDTO{
		Providers: items,
		Total:     len(items),
		Version:   version,
	}
	// Revealed plaintext provider keys and incomplete/degraded provider reads remain strictly
	// no-store; complete sanitized lists support private ETag revalidation.
	if includeKeys || !isComplete {
		writeJSON(writer, http.StatusOK, responseDTO)
		return
	}
	h.writePrivateCachedJSON(writer, request, "management-providers", responseDTO)
}

func isConnectionRequest(request *http.Request) bool {
	return request != nil && strings.EqualFold(request.URL.Query().Get("connection"), "true")
}

// groupProviderConnections folds contiguous runtime rows belonging to the same
// stored CPA v8 configuration group into one API connection anchored at its
// first runtime credential ID.
//
// Group-level headers are exposed only on the audited reveal path
// (includeKeys == true); ordinary responses withhold header values so group
// default headers (which can carry Authorization tokens) are never newly
// exposed when the anchor key overrides them.
func (h *Handler) groupProviderConnections(items []ProviderItemDTO, includeKeys bool) []ProviderItemDTO {
	connections := make([]ProviderItemDTO, 0, len(items))
	for _, item := range items {
		if !item.isGroupContinuation {
			if item.Family != openAICompatibilityFamily && len(item.KeyEntries) > 0 && len(item.ConnectionMemberIDs) == 0 {
				item.ConnectionMemberIDs = []string{item.ID}
			}
			if shared := item.connectionDefaults; shared != nil {
				if includeKeys {
					item.BaseURL = shared.BaseURL
				} else {
					item.BaseURL = security.PublicURL(shared.BaseURL)
				}
				item.Prefix = shared.Prefix
				item.Priority = shared.Priority
				item.Models = shared.Models
				item.ModelEntries = shared.ModelEntries
				item.DisableCooling = shared.DisableCooling
				item.RuntimePolicy = shared.RuntimePolicy
				if includeKeys {
					item.Headers = maps.Clone(shared.Headers)
				} else {
					item.Headers = nil
				}
				if shared.Behavior != nil && item.Behavior != nil {
					behavior := *item.Behavior
					changed := false
					if shared.Behavior.AllowVertexSignatures != nil {
						behavior.AllowVertexSignatures = shared.Behavior.AllowVertexSignatures
						changed = true
					}
					if shared.Behavior.StreamFunctionCallArguments != nil {
						behavior.StreamFunctionCallArguments = shared.Behavior.StreamFunctionCallArguments
						changed = true
					}
					if shared.Behavior.DisableImageGeneration != "" {
						behavior.DisableImageGeneration = shared.Behavior.DisableImageGeneration
						changed = true
					}
					if changed {
						item.Behavior = &behavior
					}
				}
			} else if !includeKeys && item.Family != openAICompatibilityFamily {
				item.BaseURL = security.PublicURL(item.BaseURL)
				item.Headers = nil
			} else if !includeKeys {
				item.BaseURL = security.PublicURL(item.BaseURL)
			}
			connections = append(connections, item)
			continue
		}
		if len(connections) == 0 {
			connections = append(connections, item)
			continue
		}
		connection := &connections[len(connections)-1]
		if len(connection.ConnectionMemberIDs) == 0 {
			connection.ConnectionMemberIDs = []string{connection.ID}
		}
		connection.ConnectionMemberIDs = append(connection.ConnectionMemberIDs, item.ID)
		for _, key := range item.KeyEntries {
			key.Index = len(connection.KeyEntries)
			connection.KeyEntries = append(connection.KeyEntries, key)
		}
		connection.AuthIndexes = append(connection.AuthIndexes, item.AuthIndexes...)
		connection.KeyAccountIDs = appendUniqueAccountIDs(connection.KeyAccountIDs, item.KeyAccountIDs...)
		connection.runtimeKeys = append(connection.runtimeKeys, item.runtimeKeys...)
		connection.Disabled = connection.Disabled && item.Disabled
		connection.ProxyConfigured = connection.ProxyConfigured || item.ProxyConfigured
	}
	h.attachProviderMembershipTokens(connections)
	return connections
}

func (h *Handler) attachProviderMembershipTokens(items []ProviderItemDTO) {
	// If persisted shared-index history could not be loaded (e.g. transient
	// SQLite read failure), fall back to routing-scoped HMAC tokens for all
	// native items instead of issuing raw auth_indexes from an empty history.
	// Scoped HMAC tokens remain valid for the exact same credential once
	// storage recovers, while rejecting any shifted sibling.
	historyUnavailable := h.ensureSharedProviderAuthIndexesLoaded() != nil
	var cipher security.Fingerprinter
	if h != nil {
		cipher = h.cipher
	}
	nativeAuthIndexCounts := make(map[string]map[string]int)
	nativeScopeOwner := make(map[string]map[string]int)
	ambiguousNativeScopes := make(map[string]map[string]bool)
	for i := range items {
		if items[i].Family == openAICompatibilityFamily {
			continue
		}
		counts := nativeAuthIndexCounts[items[i].Family]
		if counts == nil {
			counts = make(map[string]int)
			nativeAuthIndexCounts[items[i].Family] = counts
		}
		owners := nativeScopeOwner[items[i].Family]
		if owners == nil {
			owners = make(map[string]int)
			nativeScopeOwner[items[i].Family] = owners
		}
		for _, rk := range items[i].runtimeKeys {
			if idx := strings.TrimSpace(rk.liveAuthIndex); idx != "" {
				counts[idx]++
			}
			if rk.memberScope == "" {
				continue
			}
			if firstOwner, seen := owners[rk.memberScope]; !seen {
				owners[rk.memberScope] = i
			} else if firstOwner != i {
				if ambiguousNativeScopes[items[i].Family] == nil {
					ambiguousNativeScopes[items[i].Family] = make(map[string]bool)
				}
				ambiguousNativeScopes[items[i].Family][rk.memberScope] = true
			}
		}
	}
	for family, counts := range nativeAuthIndexCounts {
		fam := management.ConfigKeyFamily(family)
		for idx, count := range counts {
			if count > 1 {
				h.recordSharedAuthIndex(fam, idx)
			}
		}
	}
	for i := range items {
		if len(items[i].runtimeKeys) == 0 {
			continue
		}
		tokens := make([]string, len(items[i].runtimeKeys))
		for k, rk := range items[i].runtimeKeys {
			if items[i].Family == openAICompatibilityFamily {
				tokens[k] = providerCompatMemberToken(cipher, items[i].UpstreamName, rk.liveAuthIndex, rk.apiKey, rk.proxyURL, rk.weight, rk.accountID)
			} else {
				if ambiguousNativeScopes[items[i].Family][rk.memberScope] {
					// Never issue a reusable confirmation token for visible siblings
					// whose complete member scope is currently identical; even if one
					// sibling is later edited and reordered, a stale pre-edit capture
					// must not authorize deleting or mutating the other.
					tokens[k] = ""
					continue
				}
				idx := strings.TrimSpace(rk.liveAuthIndex)
				fam := management.ConfigKeyFamily(items[i].Family)
				disambiguateShared := idx != "" && (historyUnavailable || nativeAuthIndexCounts[items[i].Family][idx] > 1 || h.wasSharedAuthIndex(fam, idx))
				tokens[k] = providerNativeScopedMemberToken(cipher, fam, idx, rk.memberScope, disambiguateShared)
			}
		}
		items[i].MembershipTokens = tokens
	}
}

func (h *Handler) readProviderItems(ctx context.Context, client *management.Client) []ProviderItemDTO {
	items, _ := h.readProviderItemsWithVersion(ctx, client)
	return items
}

func (h *Handler) readProviderItemsWithStatus(ctx context.Context, client *management.Client) ([]ProviderItemDTO, bool) {
	items, _, known := h.readProviderItemsCore(ctx, client)
	return items, known
}

func (h *Handler) readProviderItemsWithVersion(ctx context.Context, client *management.Client) ([]ProviderItemDTO, uint64) {
	items, version, _ := h.readProviderItemsCore(ctx, client)
	return items, version
}

func (h *Handler) readProviderItemsCore(ctx context.Context, client *management.Client) ([]ProviderItemDTO, uint64, bool) {
	h.tryReconcilePendingConnectionRemaps(ctx, client)
	if h.stateCoord != nil {
		// Load local SQLite metadata overlays BEFORE acquiring stateCoord.RLock so
		// the coordinator lock stays strictly I/O-free.
		customNames := h.loadProviderNames(ctx)
		customWebsites := h.loadProviderWebsites(ctx)
		testModels, _ := h.loadStringPreference(ctx, repository.PreferenceProviderTestModels)
		type projectedProviderInput struct {
			families      map[management.ConfigKeyFamily][]management.ConfigAPIKey
			failedFam     map[management.ConfigKeyFamily]bool
			openAI        []management.OpenAICompatibility
			openAIFailed  bool
			hasAnyFailure bool
		}
		projectInput := func(state projectedConfigState, _ uint64) (projectedProviderInput, error) {
			fams := make(map[management.ConfigKeyFamily][]management.ConfigAPIKey, len(state.ConfigFamilies))
			for fam, list := range state.ConfigFamilies {
				fams[fam] = cloneConfigAPIKeys(list)
			}
			return projectedProviderInput{
				families:      fams,
				failedFam:     maps.Clone(state.FailedProviderFamilies),
				openAI:        cloneOpenAICompatEntries(state.OpenAICompat),
				openAIFailed:  state.OpenAISliceFailed,
				hasAnyFailure: state.ProviderSliceFailed,
			}, nil
		}
		env, err := statecoord.ProjectTyped(ctx, h.stateCoord, projectInput)
		if err == nil {
			input := env.Data
			stillAnyFailure := false
			if input.hasAnyFailure {
				recoveredFamilies := make(map[management.ConfigKeyFamily][]management.ConfigAPIKey)
				for fam := range input.failedFam {
					if entries, editErr := client.EditableConfigAPIKeys(ctx, fam); editErr == nil {
						input.families[fam] = entries
						recoveredFamilies[fam] = entries
					} else {
						stillAnyFailure = true
					}
				}
				var recoveredOpenAI []management.OpenAICompatibility
				var didRecoverOpenAI bool
				if input.openAIFailed {
					if entries, editErr := client.EditableOpenAICompatibility(ctx); editErr == nil {
						input.openAI = entries
						recoveredOpenAI = entries
						didRecoverOpenAI = true
					} else {
						stillAnyFailure = true
					}
				}
				if len(recoveredFamilies) > 0 || didRecoverOpenAI {
					h.stateCoord.RefreshCleanBaseline(env.Version, func(state *projectedConfigState) {
						for fam, entries := range recoveredFamilies {
							state.ConfigFamilies[fam] = cloneConfigAPIKeys(entries)
							delete(state.FailedProviderFamilies, fam)
						}
						if didRecoverOpenAI {
							state.OpenAICompat = cloneOpenAICompatEntries(recoveredOpenAI)
							state.OpenAISliceFailed = false
						}
						state.ProviderSliceFailed = state.OpenAISliceFailed || len(state.FailedProviderFamilies) > 0
					}, "management-providers", "management-providers-sanitized", "management-routing", stateScopeIdentityDirectory)
					// Return the accepted generation, never a discarded recovery result.
					stillAnyFailure = true
					if latest, err := statecoord.ProjectTyped(ctx, h.stateCoord, projectInput); err == nil {
						env, input = latest, latest.Data
						stillAnyFailure = input.hasAnyFailure
					}
				}
			}
			items := projectProviderItemsFromRaw(input.families, input.openAI, customNames, customWebsites, testModels)
			complete := !stillAnyFailure
			h.enrichAndArchiveProviders(ctx, items, complete)
			return items, env.Version, complete
		}
	}
	items, known := h.readProviderItemsUpstreamWithStatus(ctx, client)
	h.enrichAndArchiveProviders(ctx, items, known)
	return items, 0, known
}

func (h *Handler) readProviderItemsUpstreamWithStatus(ctx context.Context, client *management.Client) ([]ProviderItemDTO, bool) {
	customNames := h.loadProviderNames(ctx)
	customWebsites := h.loadProviderWebsites(ctx)
	testModels, _ := h.loadStringPreference(ctx, repository.PreferenceProviderTestModels)

	// On real CPA v8 gateways, one root ConfigView contains all 7 native API-key
	// families plus openai-compatibility with runtime auth_index injected under a
	// single ConfigV8 lock, replacing 8 parallel subpath requests.
	if client.HasStrongConfigViewETag() {
		if view, meta, viewErr := client.ConfigView(ctx); viewErr == nil {
			if apiKeysView, etag, ok := client.ResolveAuthoritativeAPIKeysView(ctx, view, meta.Header.Get("ETag")); ok {
				configFamilies := make(map[management.ConfigKeyFamily][]management.ConfigAPIKey, len(providerConfigFamilies))
				allOK := true
				for _, spec := range providerConfigFamilies {
					entries, famErr := management.EditableConfigAPIKeysFromView(apiKeysView, etag, spec.Family)
					if famErr != nil {
						allOK = false
						break
					}
					configFamilies[spec.Family] = entries
				}
				if allOK {
					if compat, compatErr := management.EditableOpenAICompatibilityFromView(apiKeysView, etag); compatErr == nil {
						return projectProviderItemsFromRaw(configFamilies, compat, customNames, customWebsites, testModels), true
					}
				}
			}
		}
	}
	return h.readProviderItemsUpstreamSubpathsWithOverlays(ctx, client, customNames, customWebsites, testModels)
}

// readProviderItemsUpstreamSubpaths reads every dedicated provider family and
// openai-compatibility subpath directly without relying on root ConfigView
// section coverage. Pre-delete identity archiving calls this path so an
// ambiguous partial root document can never skip archiving a live provider.
func (h *Handler) readProviderItemsUpstreamSubpaths(ctx context.Context, client *management.Client) ([]ProviderItemDTO, bool) {
	customNames := h.loadProviderNames(ctx)
	customWebsites := h.loadProviderWebsites(ctx)
	testModels, _ := h.loadStringPreference(ctx, repository.PreferenceProviderTestModels)
	return h.readProviderItemsUpstreamSubpathsWithOverlays(ctx, client, customNames, customWebsites, testModels)
}

func (h *Handler) readProviderItemsUpstreamSubpathsWithOverlays(
	ctx context.Context,
	client *management.Client,
	customNames map[string]string,
	customWebsites map[string]string,
	testModels map[string]string,
) ([]ProviderItemDTO, bool) {

	items := make([]ProviderItemDTO, 0)
	// Each family is independent. Read them alongside the compatibility list,
	// then join by registry position so gateway latency does not accumulate and
	// completion order cannot reorder positional ids.
	familyItems := make([][]ProviderItemDTO, len(providerConfigFamilies))
	familyFailed := make([]bool, len(providerConfigFamilies))
	var reads sync.WaitGroup
	for index, spec := range providerConfigFamilies {
		reads.Go(func() {
			entries, err := client.EditableConfigAPIKeys(ctx, spec.Family)
			if err != nil {
				familyFailed[index] = true
				return
			}
			familyItems[index] = configKeyProviderItems(spec, entries, customNames)
		})
	}

	entries, err := client.EditableOpenAICompatibility(ctx)
	reads.Wait()
	for _, family := range familyItems {
		items = append(items, family...)
	}
	if err == nil {
		for i, entry := range entries {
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
					thinking = &ThinkingDTO{Levels: m.Thinking.Levels}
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
			compatCapabilities := providerPolicyCapabilitiesFor(openAICompatibilityFamily)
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
				Headers:         entry.Headers,
				ProxyConfigured: false,
				RuntimePolicy:   providerRuntimePolicyDTO(entry.DisableCooling, entry.RequestRetry, entry.RequestScopedErrors, compatCapabilities),
				Behavior:        &ProviderBehaviorDTO{SupportPromptCacheKey: &isPromptCacheKeySupported},
				runtimeKeys:     runtimeKeys,
			})
		}
	}

	// Websites are management metadata keyed by the same positional id the names
	// use, so they are attached once here rather than in each family branch.
	for index := range items {
		if website := customWebsites[items[index].ID]; website != "" {
			items[index].Website = website
		}
		items[index].TestModel = testModels[items[index].ID]
	}

	allKnown := err == nil
	for _, failed := range familyFailed {
		if failed {
			allKnown = false
			break
		}
	}
	return items, allKnown
}
