package management

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"sort"
	"strconv"
	"strings"
)

// CPA v8 stores upstream credentials as groups: `api-keys.<family>` is a list
// of {name, base-url, shared settings, keys: [...]}, and each key may override
// a shared setting. Since CPA v8.1.7, v8 JSON reads of `/v8/management/config/api-keys/<family>`
// inject each synthesized credential's runtime `auth_index` directly on each key
// (and on keyless `openai-compatibility` groups). The console flattens groups
// in order for positional reads and writes the family back as groups, keeping
// the operator's grouping wherever an edit can still be expressed in it.

// keyGroupOrigin ties an editable entry to the stored group it was read from.
type keyGroupOrigin struct {
	group    map[string]any
	index    int
	hasIndex bool
	snapshot *storedFamilySnapshot
}

// storedFamilySnapshot captures read-side provenance for a whole-family read:
// the stored-file strong ETag observed on GET /v8/management/config/api-keys/<family>
// plus an immutable, auth_index-stripped copy of any stored groups or keys
// omitted from the runtime-aligned editable list so whole-family writes
// preserve them verbatim and reject concurrent external changes.
type storedFamilySnapshot struct {
	groups          []map[string]any
	hiddenGroups    map[int]bool
	hiddenKeys      map[int][]hiddenStoredKey
	revision        string
	fromGatewayRead bool
}

func (s *storedFamilySnapshot) hasHiddenEntries() bool {
	return s != nil && (len(s.hiddenGroups) > 0 || len(s.hiddenKeys) > 0)
}

type hiddenStoredKey struct {
	keyIndex int
	rawKey   map[string]any
	fields   map[string]any
	dedupKey string
}

type storedOpenAICompatSnapshot struct {
	groups          []map[string]any
	hiddenGroups    map[int]bool
	revision        string
	fromGatewayRead bool
}

type preservedWriteGuard struct {
	path     []string
	revision string
}

// ConfigAPIKeyFamilyGuard binds a whole-family write to the stored revision and
// hidden-entry snapshot observed by an earlier EditableConfigAPIKeys read, even
// when the edited slice becomes empty (such as deleting the last visible entry).
type ConfigAPIKeyFamilyGuard struct {
	family   ConfigKeyFamily
	snapshot *storedFamilySnapshot
}

// ExtractConfigAPIKeyFamilyGuard captures the read-side revision and hidden
// stored-entry snapshot from entries before a mutation or deletion can empty
// the slice.
func ExtractConfigAPIKeyFamilyGuard(family ConfigKeyFamily, entries []ConfigAPIKey) ConfigAPIKeyFamilyGuard {
	for _, entry := range entries {
		if entry.origin != nil && entry.origin.snapshot != nil {
			return ConfigAPIKeyFamilyGuard{family: family, snapshot: entry.origin.snapshot}
		}
	}
	return ConfigAPIKeyFamilyGuard{family: family}
}

// OpenAICompatibilityGuard binds an openai-compatibility whole-family write to
// the stored revision and hidden-entry snapshot observed by an earlier
// EditableOpenAICompatibility read, even when the edited slice becomes empty.
type OpenAICompatibilityGuard struct {
	snapshot *storedOpenAICompatSnapshot
}

// ExtractOpenAICompatibilityGuard captures the read-side revision and hidden
// stored-entry snapshot from entries before a mutation or deletion can empty
// the slice.
func ExtractOpenAICompatibilityGuard(entries []OpenAICompatibility) OpenAICompatibilityGuard {
	for _, entry := range entries {
		if entry.storedSnapshot != nil {
			return OpenAICompatibilityGuard{snapshot: entry.storedSnapshot}
		}
	}
	return OpenAICompatibilityGuard{}
}

// groupSharedFields use whole-value inheritance. Nested connection-pool blocks
// keep their own provenance instead; base-url may live only on the group.
var groupSharedFields = []string{
	"base-url", "priority", "prefix", "proxy-url", "headers", "models",
	"excluded-models", "disable-cooling", "request-retry", "request-scoped-errors",
	"allow-vertex-signatures", "stream-function-call-arguments", "disable-image-generation",
}

// keyZeroOverrides are the shared settings whose absence CPA reads as the zero
// value, so a key can clear its group's value by stating that zero. The other
// shared settings (disable-cooling, request-retry, disable-image-generation)
// are pointers in CPA, where absent means "inherit the global setting" and no
// key-level value says that; a key that clears one of them is moved into a
// group of its own instead.
var keyZeroOverrides = map[string]any{
	"priority":                       float64(0),
	"prefix":                         "",
	"proxy-url":                      "",
	"headers":                        map[string]any{},
	"models":                         []any{},
	"excluded-models":                []any{},
	"request-scoped-errors":          []any{},
	"allow-vertex-signatures":        false,
	"stream-function-call-arguments": false,
}

// GroupsPath is the v8 configuration path of the family's credential groups.
func (f ConfigKeyFamily) GroupsPath() []string {
	return []string{"api-keys", string(f)}
}

// OPENAI_COMPATIBILITY_GROUPS_PATH is where v8 keeps the OpenAI-compatible
// providers, one group per provider.
var OPENAI_COMPATIBILITY_GROUPS_PATH = []string{"api-keys", "openai-compatibility"}

// configValueAt reads one path of the v8 configuration view into output. An
// absent path is not an error: it reports false.
func (c *Client) configValueAt(ctx context.Context, path []string, output any) (bool, error) {
	found, _, err := c.configValueAtWithMeta(ctx, path, output)
	return found, err
}

func (c *Client) configValueAtWithMeta(ctx context.Context, path []string, output any) (bool, ResponseMeta, error) {
	if c == nil {
		return false, ResponseMeta{}, errors.New("CPA client is not initialized")
	}
	request, err := c.newRequest(ctx, http.MethodGet, configPathEndpoint(path), nil, "")
	if err != nil {
		return false, ResponseMeta{}, err
	}
	meta, err := c.do(request, output)
	if err != nil {
		if isConfigPathMissing(err) {
			return false, meta, nil
		}
		return false, meta, err
	}
	return true, meta, nil
}

func isConfigPathMissing(err error) bool {
	var httpErr *HTTPError
	return errors.As(err, &httpErr) && httpErr.StatusCode == http.StatusNotFound && strings.Contains(httpErr.Body, "not_found")
}

// storedKeyGroups reads one credential group list as stored.
func (c *Client) storedKeyGroups(ctx context.Context, path []string) ([]map[string]any, error) {
	groups, _, _, err := c.storedKeyGroupsWithMeta(ctx, path)
	return groups, err
}

func (c *Client) storedKeyGroupsWithMeta(ctx context.Context, path []string) ([]map[string]any, bool, ResponseMeta, error) {
	var groups []map[string]any
	found, meta, err := c.configValueAtWithMeta(ctx, path, &groups)
	if err != nil {
		return nil, false, meta, err
	}
	return groups, found, meta, nil
}

// storedKey is one key of a stored group, flattened the way CPA flattens it.
type storedKey struct {
	fields     map[string]any
	authIndex  string
	origin     *keyGroupOrigin
	groupIndex int
	keyIndex   int
}

func extractRawAuthIndex(fields map[string]any) string {
	if fields == nil {
		return ""
	}
	if idx, ok := fields["auth_index"].(string); ok && strings.TrimSpace(idx) != "" {
		return strings.TrimSpace(idx)
	}
	if idx, ok := fields["auth-index"].(string); ok && strings.TrimSpace(idx) != "" {
		return strings.TrimSpace(idx)
	}
	return ""
}

func mergeStoredKeyFields(group, key map[string]any) map[string]any {
	fields := map[string]any{}
	for name, value := range group {
		if name != "name" && name != "keys" && name != "auth_index" && name != "auth-index" {
			fields[name] = value
		}
	}
	for name, value := range key {
		if name == "auth_index" || name == "auth-index" {
			continue
		}
		if value != nil {
			if name == "connection-pool" {
				value = mergePoolValues(group[name], value)
			}
			fields[name] = value
		}
	}
	return fields
}

func decodeStoredKeyFields(fields map[string]any) (ConfigAPIKey, error) {
	data, err := json.Marshal(fields)
	if err != nil {
		return ConfigAPIKey{}, err
	}
	var entry ConfigAPIKey
	if err := json.Unmarshal(data, &entry); err != nil {
		return ConfigAPIKey{}, err
	}
	return entry, nil
}

// EffectiveConfigAPIKeyFromRaw merges one raw v8 stored group and key map into
// the effective ConfigAPIKey CPA synthesizes, using the same field and
// connection-pool inheritance rules as stored-group reads.
func EffectiveConfigAPIKeyFromRaw(rawGroup, rawKey map[string]any) (ConfigAPIKey, error) {
	return decodeStoredKeyFields(mergeStoredKeyFields(rawGroup, rawKey))
}

func flattenKeyGroups(groups []map[string]any) []storedKey {
	var out []storedKey
	for groupIndex, group := range groups {
		origin := &keyGroupOrigin{group: group, index: groupIndex, hasIndex: true}
		keys, _ := group["keys"].([]any)
		for keyIndex, rawKey := range keys {
			key, ok := rawKey.(map[string]any)
			if !ok {
				continue
			}
			fields := mergeStoredKeyFields(group, key)
			out = append(out, storedKey{
				fields:     fields,
				authIndex:  extractRawAuthIndex(key),
				origin:     origin,
				groupIndex: groupIndex,
				keyIndex:   keyIndex,
			})
		}
	}
	return out
}

// EditableConfigAPIKeys reads one family's credentials from CPA's v8
// `/v8/management/config/api-keys/<family>` tree, flattening each stored group
// in order with its v8-injected `auth_index`, group provenance, and connection
// pool ownership.
func (c *Client) EditableConfigAPIKeys(ctx context.Context, family ConfigKeyFamily) ([]ConfigAPIKey, error) {
	groups, found, meta, err := c.storedKeyGroupsWithMeta(ctx, family.GroupsPath())
	if err != nil {
		return nil, err
	}
	entries, snapshot, err := splitStoredKeyGroups(family, groups)
	if err != nil {
		return nil, err
	}
	if snapshot != nil && found {
		snapshot.fromGatewayRead = true
		if etag := strings.TrimSpace(meta.Header.Get("ETag")); IsStrongETag(etag) {
			snapshot.revision = etag
		}
	}
	return entries, nil
}

func editableConfigAPIKeysFromGroups(family ConfigKeyFamily, groups []map[string]any) ([]ConfigAPIKey, error) {
	entries, _, err := splitStoredKeyGroups(family, groups)
	return entries, err
}

// EditableConfigAPIKeysFromStoredGroups projects stored v8 provider groups into
// CPA's visible editable credential list without performing network I/O.
func EditableConfigAPIKeysFromStoredGroups(family ConfigKeyFamily, groups []StoredConfigKeyGroup) ([]ConfigAPIKey, error) {
	raw := make([]map[string]any, len(groups))
	for i, group := range groups {
		raw[i] = group.ToMap()
	}
	return editableConfigAPIKeysFromGroups(family, raw)
}

func splitStoredKeyGroups(family ConfigKeyFamily, groups []map[string]any) ([]ConfigAPIKey, *storedFamilySnapshot, error) {
	stored := flattenKeyGroups(groups)
	entries := make([]ConfigAPIKey, 0, len(stored))
	seen := make(map[string]struct{}, len(stored))
	visibleInGroup := make([]bool, len(groups))
	type hiddenItem struct {
		item     storedKey
		dedupKey string
	}
	var hiddenItems []hiddenItem
	for _, item := range stored {
		data, err := json.Marshal(item.fields)
		if err != nil {
			return nil, nil, err
		}
		var entry ConfigAPIKey
		if err := json.Unmarshal(data, &entry); err != nil {
			return nil, nil, fmt.Errorf("decode %s: %w", strings.Join(family.GroupsPath(), "."), err)
		}
		// Match CPA's runtime sanitization and deduplication so positional
		// provider IDs and console overlays stay aligned with active runtime
		// rows when stored groups contain duplicate or unusable entries.
		included, dedupKey := includeRuntimeConfigKey(family, entry, seen)
		if !included {
			hiddenItems = append(hiddenItems, hiddenItem{item: item, dedupKey: dedupKey})
			continue
		}
		visibleInGroup[item.groupIndex] = true
		entry.AuthIndex = item.authIndex
		entry.origin = item.origin
		entry.groupKeyIndexPlus1 = item.keyIndex + 1
		keys := entry.origin.group["keys"].([]any)
		rawKey := keys[item.keyIndex].(map[string]any)
		if rawVal, has := rawKey["allow-vertex-signatures"]; has {
			if allow, ok := rawVal.(bool); ok && !allow {
				entry.explicitAllowVertexSignaturesFalse = true
			}
		}
		if rawVal, has := rawKey["stream-function-call-arguments"]; has {
			if streamArgs, ok := rawVal.(bool); ok && !streamArgs {
				entry.explicitStreamFunctionCallArgumentsFalse = true
			}
		}
		if rawVal, has := rawKey["http-to-websockets"]; has {
			if httpToWS, ok := rawVal.(bool); ok && !httpToWS {
				entry.explicitHTTPToWebsocketsFalse = true
			}
		}
		entry.pool, err = storedConfigKeyPool(entry.origin.group, rawKey)
		if err != nil {
			return nil, nil, fmt.Errorf("decode connection pool: %w", err)
		}
		if strings.TrimSpace(entry.BaseURL) != "" {
			entry.runtimeBaseURL = strings.TrimSpace(entry.BaseURL)
		} else {
			entry.runtimeBaseURL = defaultEndpointForFamily(family)
		}
		entries = append(entries, entry)
	}
	hasHiddenGroup := false
	for _, visible := range visibleInGroup {
		if !visible {
			hasHiddenGroup = true
			break
		}
	}
	snapshot := &storedFamilySnapshot{}
	if len(hiddenItems) > 0 || hasHiddenGroup {
		cleanGroups := stripAuthIndexesFromGroups(groups)
		snapshot.groups = cleanGroups
		snapshot.hiddenGroups = make(map[int]bool)
		snapshot.hiddenKeys = make(map[int][]hiddenStoredKey)
		for gIdx, visible := range visibleInGroup {
			if !visible {
				snapshot.hiddenGroups[gIdx] = true
			}
		}
		for _, hidden := range hiddenItems {
			item := hidden.item
			rawKeys, _ := cleanGroups[item.groupIndex]["keys"].([]any)
			if item.keyIndex < 0 || item.keyIndex >= len(rawKeys) {
				continue
			}
			rawKey, ok := rawKeys[item.keyIndex].(map[string]any)
			if !ok {
				continue
			}
			fieldsCopy := DeepCloneJSONMap(item.fields)
			delete(fieldsCopy, "auth-index")
			delete(fieldsCopy, "auth_index")
			delete(fieldsCopy, "connection-pool")
			snapshot.hiddenKeys[item.groupIndex] = append(snapshot.hiddenKeys[item.groupIndex], hiddenStoredKey{
				keyIndex: item.keyIndex,
				rawKey:   rawKey,
				fields:   fieldsCopy,
				dedupKey: hidden.dedupKey,
			})
		}
	}
	for i := range entries {
		if entries[i].origin != nil {
			entries[i].origin.snapshot = snapshot
		}
	}
	return entries, snapshot, nil
}

// includeRuntimeConfigKey mirrors CPA v8.1.29's runtime sanitization and
// synthesis omission rules across every managed API-key family (SanitizeGeminiKeys,
// SanitizeInteractionsKeys, SanitizeVertexCompatKeys, SanitizeCodexKeys,
// SanitizeXAIKeys, SanitizeMetaKeys, and synthesizeClaudeKeys) so positional
// indices stay aligned with active runtime rows while omitted stored entries
// are preserved verbatim on whole-family writes. When a family deduplicates
// keys, it also returns the entry's normalized deduplication key so deletion
// paths can refuse to remove a visible winner whose hidden twin would resurrect.
func includeRuntimeConfigKey(family ConfigKeyFamily, entry ConfigAPIKey, seen map[string]struct{}) (bool, string) {
	apiKey := strings.TrimSpace(entry.APIKey)
	baseURL := strings.TrimSpace(entry.BaseURL)
	switch family {
	case ConfigFamilyGemini, ConfigFamilyInteractions:
		if apiKey == "" && baseURL == "" {
			return false, ""
		}
		uniqueKey := runtimeConfigKeyDedupKey(family, entry)
		if _, exists := seen[uniqueKey]; exists {
			return false, uniqueKey
		}
		seen[uniqueKey] = struct{}{}
		return true, uniqueKey
	case ConfigFamilyVertex:
		if apiKey == "" {
			return false, ""
		}
		uniqueKey := runtimeConfigKeyDedupKey(family, entry)
		if _, exists := seen[uniqueKey]; exists {
			return false, uniqueKey
		}
		seen[uniqueKey] = struct{}{}
		return true, uniqueKey
	case ConfigFamilyClaude:
		return apiKey != "" || baseURL != "", ""
	case ConfigFamilyCodex, ConfigFamilyXAI:
		return baseURL != "", ""
	case ConfigFamilyMeta:
		return apiKey != "" && !strings.HasPrefix(apiKey, "dca:"), ""
	default:
		return true, ""
	}
}

func runtimeConfigKeyDedupKey(family ConfigKeyFamily, entry ConfigAPIKey) string {
	apiKey := strings.TrimSpace(entry.APIKey)
	baseURL := strings.TrimSpace(entry.BaseURL)
	switch family {
	case ConfigFamilyGemini, ConfigFamilyInteractions:
		if apiKey == "" && baseURL == "" {
			return ""
		}
		var b strings.Builder
		b.WriteString(apiKey)
		b.WriteByte(0)
		b.WriteString(baseURL)
		b.WriteByte(0)
		b.WriteString(strings.TrimSpace(entry.ProxyURL))
		b.WriteByte(0)
		b.WriteString(normalizeCPAPrefix(entry.Prefix))
		b.WriteByte(0)
		b.WriteString(formatCPASortedHeaders(entry.Headers))
		b.WriteByte(0)
		b.WriteString(formatCPAConnectionPoolDedupID(entry.ConnectionPool))
		return b.String()
	case ConfigFamilyVertex:
		if apiKey == "" {
			return ""
		}
		return apiKey + "|" + baseURL + "\x00" + formatCPAConnectionPoolDedupID(entry.ConnectionPool)
	default:
		return ""
	}
}

// ConfigKeyIdentityScope returns the normalized deduplication-identity tuple
// for one native credential.
//
// For families whose CPA runtime deduplicates by additional routing attributes
// (Gemini and Interactions: api-key + canonical endpoint + proxy + prefix +
// headers + connection-pool; Vertex: api-key + canonical endpoint +
// connection-pool), those discriminators distinguish legitimate sibling groups
// sharing one API key. For non-deduplicating native families (Codex, Claude,
// Meta, xAI), identity remains (api-key, canonical endpoint).
func ConfigKeyIdentityScope(family ConfigKeyFamily, entry ConfigAPIKey) string {
	apiKey := strings.TrimSpace(entry.APIKey)
	endpoint := CanonicalFamilyEndpoint(family, entry.BaseURL)
	if apiKey == "" && endpoint == "" {
		return ""
	}
	var b strings.Builder
	b.WriteString(apiKey)
	b.WriteByte(0)
	b.WriteString(endpoint)
	switch family {
	case ConfigFamilyGemini, ConfigFamilyInteractions:
		b.WriteByte(0)
		b.WriteString(strings.TrimSpace(entry.ProxyURL))
		b.WriteByte(0)
		b.WriteString(normalizeCPAPrefix(entry.Prefix))
		b.WriteByte(0)
		b.WriteString(formatCPASortedHeaders(entry.Headers))
		b.WriteByte(0)
		b.WriteString(formatCPAConnectionPoolDedupID(entry.ConnectionPool))
	case ConfigFamilyVertex:
		b.WriteByte(0)
		b.WriteString(formatCPAConnectionPoolDedupID(entry.ConnectionPool))
	}
	return b.String()
}

// ConfigKeyReadbackScope returns the normalized full routing-identity tuple
// (API key, canonical endpoint, proxy, normalized prefix, sorted headers, and
// connection pool) for one native credential across every family so readback
// and delete/update verification never confuse sibling groups that share an
// API key and endpoint with different routing attributes.
func ConfigKeyReadbackScope(family ConfigKeyFamily, entry ConfigAPIKey) string {
	apiKey := strings.TrimSpace(entry.APIKey)
	endpoint := CanonicalFamilyEndpoint(family, entry.BaseURL)
	if apiKey == "" && endpoint == "" {
		return ""
	}
	var b strings.Builder
	b.WriteString(apiKey)
	b.WriteByte(0)
	b.WriteString(endpoint)
	b.WriteByte(0)
	b.WriteString(strings.TrimSpace(entry.ProxyURL))
	b.WriteByte(0)
	b.WriteString(normalizeCPAPrefix(entry.Prefix))
	b.WriteByte(0)
	b.WriteString(formatCPASortedHeaders(entry.Headers))
	b.WriteByte(0)
	b.WriteString(formatCPAConnectionPoolDedupID(entry.ConnectionPool))
	return b.String()
}

// ConfigKeyMemberIdentityScope returns the exact runtime-distinguishing
// membership tuple for one native credential. Unlike ConfigKeyReadbackScope
// (which canonicalizes equivalent default endpoints for post-write readback),
// this preserves raw trimmed base-url distinctions that CPA's runtime
// projection keeps separate (such as trailing-slash or implicit-vs-explicit
// default endpoints) and serializes every retained ConfigAPIKey field
// (including full ModelAlias entries, ExcludedModels, priority, weight,
// policies, behavior flags, OpenAPI settings, and unmodelled wire extras) so
// visible siblings differing in any retained setting always receive distinct
// secret-free membership tokens and readback fingerprints.
func ConfigKeyMemberIdentityScope(family ConfigKeyFamily, entry ConfigAPIKey) string {
	apiKey := strings.TrimSpace(entry.APIKey)
	if apiKey == "" && CanonicalFamilyEndpoint(family, entry.BaseURL) == "" {
		return ""
	}
	normalized := entry.Clone()
	normalized.AuthIndex = ""
	normalized.AccountID = strings.TrimSpace(entry.AccountID)
	normalized.APIKey = apiKey
	normalized.BaseURL = strings.TrimSpace(entry.BaseURL)
	normalized.ProxyURL = strings.TrimSpace(entry.ProxyURL)
	normalized.Prefix = normalizeCPAPrefix(entry.Prefix)
	normalized.Headers = nil
	normalized.ConnectionPool = nil
	if len(normalized.Models) == 0 {
		normalized.Models = nil
	}
	if len(normalized.RequestScopedErrors) == 0 {
		normalized.RequestScopedErrors = nil
	}
	if len(normalized.ExcludedModels) > 0 {
		exclusions := make([]string, 0, len(normalized.ExcludedModels))
		for _, item := range normalized.ExcludedModels {
			if trimmed := strings.TrimSpace(item); trimmed != "" {
				exclusions = append(exclusions, trimmed)
			}
		}
		sort.Strings(exclusions)
		if len(exclusions) == 0 {
			normalized.ExcludedModels = nil
		} else {
			normalized.ExcludedModels = exclusions
		}
	} else {
		normalized.ExcludedModels = nil
	}
	encoded, err := json.Marshal(normalized)
	if err != nil {
		return ""
	}
	var b strings.Builder
	b.WriteString(formatCPASortedHeaders(entry.Headers))
	b.WriteByte(0)
	b.WriteString(formatCPAConnectionPoolDedupID(entry.ConnectionPool))
	b.WriteByte(0)
	b.Write(encoded)
	return b.String()
}

// ConfigKeysCollide reports whether two native credentials share the same
// effective routing identity in family and would either duplicate or shadow
// each other in CPA.
func ConfigKeysCollide(family ConfigKeyFamily, a, b ConfigAPIKey) bool {
	keyA := strings.TrimSpace(a.APIKey)
	keyB := strings.TrimSpace(b.APIKey)
	if keyA != keyB {
		return false
	}
	if keyA == "" {
		// Gemini and Interactions allow keyless URL-only credentials and
		// deduplicate them by (base-url, proxy, prefix, headers, pool).
		switch family {
		case ConfigFamilyGemini, ConfigFamilyInteractions:
			if strings.TrimSpace(a.BaseURL) == "" || strings.TrimSpace(b.BaseURL) == "" {
				return false
			}
		default:
			return false
		}
	}
	scopeA := ConfigKeyIdentityScope(family, a)
	return scopeA != "" && scopeA == ConfigKeyIdentityScope(family, b)
}

// GroupHasHiddenDuplicateTwin reports whether deleting or moving any visible
// credential in keys would cause a runtime-hidden duplicate stored key in
// family to resurrect and shift positional identities unexpectedly.
func GroupHasHiddenDuplicateTwin(family ConfigKeyFamily, keys []ConfigAPIKey) bool {
	for _, key := range keys {
		if HasHiddenDuplicateTwin(family, key) {
			return true
		}
	}
	return false
}

// GroupWouldRevealHiddenDuplicateTwin reports whether replacing liveGroup with
// replacement would uncover a runtime-hidden duplicate stored key in family.
func GroupWouldRevealHiddenDuplicateTwin(family ConfigKeyFamily, liveGroup, replacement []ConfigAPIKey) bool {
	if len(liveGroup) == 0 {
		return false
	}
	replacementKeys := make(map[string]struct{}, len(replacement))
	for _, key := range replacement {
		if dk := runtimeConfigKeyDedupKey(family, key); dk != "" {
			replacementKeys[dk] = struct{}{}
		}
	}
	for _, before := range liveGroup {
		if !HasHiddenDuplicateTwin(family, before) {
			continue
		}
		beforeKey := runtimeConfigKeyDedupKey(family, before)
		if _, stillShadowed := replacementKeys[beforeKey]; !stillShadowed {
			return true
		}
	}
	return false
}

// HasHiddenDuplicateTwin reports whether deleting entry from family would cause
// a runtime-hidden duplicate stored key to become active in its place, shifting
// positional identities unexpectedly.
func HasHiddenDuplicateTwin(family ConfigKeyFamily, entry ConfigAPIKey) bool {
	if entry.origin == nil || entry.origin.snapshot == nil {
		return false
	}
	dedupKey := runtimeConfigKeyDedupKey(family, entry)
	if dedupKey == "" {
		return false
	}
	for _, hiddenList := range entry.origin.snapshot.hiddenKeys {
		for _, hk := range hiddenList {
			if hk.dedupKey != "" && hk.dedupKey == dedupKey {
				return true
			}
		}
	}
	return false
}

// WouldRevealHiddenDuplicateTwin reports whether replacing before with after
// in family would cause a runtime-hidden duplicate twin of before to become
// active — either because after changes the family's runtime deduplication
// identity or because after itself would be omitted from runtime by CPA.
func WouldRevealHiddenDuplicateTwin(family ConfigKeyFamily, before, after ConfigAPIKey) bool {
	if !HasHiddenDuplicateTwin(family, before) {
		return false
	}
	beforeKey := runtimeConfigKeyDedupKey(family, before)
	afterKey := runtimeConfigKeyDedupKey(family, after)
	return afterKey == "" || afterKey != beforeKey
}

// WouldAlterHiddenDuplicateProjection reports whether mutating list at index
// (replacing list[index] with replacement[0] and appending replacement[1:])
// would cause a runtime-hidden duplicate to become active, shift positional
// indices, or shadow the edited credential once regrouped into stored v8 groups.
func WouldAlterHiddenDuplicateProjection(family ConfigKeyFamily, list []ConfigAPIKey, index int, replacement []ConfigAPIKey) (bool, error) {
	if index < 0 || index >= len(list) {
		return false, nil
	}
	original := list[index]
	if len(replacement) == 0 {
		return HasHiddenDuplicateTwin(family, original), nil
	}
	var snapshot *storedFamilySnapshot
	for _, entry := range list {
		if entry.origin != nil && entry.origin.snapshot != nil {
			snapshot = entry.origin.snapshot
			break
		}
	}
	if !snapshot.hasHiddenEntries() {
		return false, nil
	}
	candidate := make([]ConfigAPIKey, 0, len(list)+len(replacement)-1)
	candidate = append(candidate, list[:index]...)
	candidate = append(candidate, replacement[0])
	candidate = append(candidate, list[index+1:]...)
	candidate = append(candidate, replacement[1:]...)

	candidateGroups, emittedPos, err := regroupConfigKeysTracked(string(family), candidate, nil, snapshot)
	if err != nil {
		return false, err
	}
	projected, _, err := splitStoredKeyGroups(family, candidateGroups)
	if err != nil {
		return false, err
	}
	if len(projected) != len(candidate) {
		return true, nil
	}
	for i := range candidate {
		if projected[i].origin == nil || !projected[i].origin.hasIndex ||
			projected[i].origin.index != emittedPos[i][0] ||
			projected[i].groupKeyIndexPlus1-1 != emittedPos[i][1] {
			return true, nil
		}
	}
	return false, nil
}

func normalizeCPAPrefix(prefix string) string {
	trimmed := strings.Trim(strings.TrimSpace(prefix), "/")
	if trimmed == "" || strings.Contains(trimmed, "/") {
		return ""
	}
	return trimmed
}

func formatCPASortedHeaders(headers map[string]string) string {
	if len(headers) == 0 {
		return ""
	}
	clean := make(map[string]string, len(headers))
	for k, v := range headers {
		key := strings.TrimSpace(k)
		val := strings.TrimSpace(v)
		if key == "" || val == "" {
			continue
		}
		clean[key] = val
	}
	if len(clean) == 0 {
		return ""
	}
	keys := make([]string, 0, len(clean))
	for k := range clean {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k)
		b.WriteByte(0)
		b.WriteString(clean[k])
		b.WriteByte(0)
	}
	return b.String()
}

func formatCPAConnectionPoolDedupID(pool *ConnectionPoolConfig) string {
	if pool == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString("pool:")
	if pool.Enabled != nil {
		b.WriteString(strconv.FormatBool(*pool.Enabled))
	}
	b.WriteByte(0)
	if pool.IdleConnTimeout != nil {
		b.WriteString(strings.TrimSpace(*pool.IdleConnTimeout))
	}
	b.WriteByte(0)
	if pool.MaxIdleConnsPerHost != nil {
		b.WriteString(strconv.Itoa(*pool.MaxIdleConnsPerHost))
	}
	return b.String()
}

// UpdateConfigAPIKeys writes the whole family as v8 groups while preserving any
// stored-only or runtime-filtered entries/groups verbatim. When entries carry no
// read-side origin provenance, the pre-write stored backup revision is captured
// before reading hidden groups so one If-Match revision guards the whole write.
func (c *Client) UpdateConfigAPIKeys(ctx context.Context, family ConfigKeyFamily, entries []ConfigAPIKey) error {
	return c.UpdateConfigAPIKeysWithReadGuard(ctx, family, entries, ConfigAPIKeyFamilyGuard{family: family})
}

// UpdateConfigAPIKeysWithReadGuard writes the whole family as v8 groups while
// keeping readGuard's stored revision and hidden-entry snapshot bound to
// If-Match even when entries is empty (e.g. after deleting the last visible
// credential).
func (c *Client) UpdateConfigAPIKeysWithReadGuard(ctx context.Context, family ConfigKeyFamily, entries []ConfigAPIKey, readGuard ConfigAPIKeyFamilyGuard) error {
	ctx = WithBackupReason(ctx, BackupReasonProviderKeys)
	if readGuard.snapshot == nil && !hasOriginProvenance(entries) {
		stored, err := c.keepStoredConfig(ctx)
		if err != nil {
			return err
		}
		storedVersion := storedConfigVersion(stored)
		storedGroups, found, meta, err := c.storedKeyGroupsWithMeta(ctx, family.GroupsPath())
		if err != nil {
			return err
		}
		if found {
			etag := strings.TrimSpace(meta.Header.Get("ETag"))
			if !IsStrongETag(etag) {
				return fmt.Errorf("%w: %s lacks a strong ETag, so the read cannot be bound to If-Match", ErrConfigRevisionProofMissing, strings.Join(family.GroupsPath(), "."))
			}
			if !strings.EqualFold(etag, storedVersion) {
				return ErrConfigChanged
			}
		}
		preserved, err := preservedOnlyGroups(family, storedGroups)
		if err != nil {
			return err
		}
		var groups []map[string]any
		if len(preserved) > 0 {
			reserved := map[string]bool{}
			for _, group := range preserved {
				if name, _ := group["name"].(string); name != "" {
					reserved[name] = true
				}
			}
			added, _, err := regroupConfigKeysTracked(string(family), entries, reserved, nil)
			if err != nil {
				return err
			}
			groups = append(preserved, added...)
		} else {
			groups, err = regroupConfigKeys(string(family), entries)
			if err != nil {
				return err
			}
		}
		return c.writeProviderGroups(ctx, stored, family.GroupsPath(), groups)
	}
	change, err := configAPIKeysChangeWithSnapshot(family, entries, readGuard.snapshot)
	if err != nil {
		return err
	}
	return c.ApplyConfigChanges(ctx, []ConfigChange{change})
}

func hasOriginProvenance(entries []ConfigAPIKey) bool {
	for _, entry := range entries {
		if entry.origin != nil {
			return true
		}
	}
	return false
}

func preservedHiddenGroupsOfSnapshot(snapshot *storedFamilySnapshot) []map[string]any {
	if snapshot == nil {
		return nil
	}
	var preserved []map[string]any
	for gIdx := range snapshot.groups {
		if snapshot.hiddenGroups[gIdx] || len(snapshot.hiddenKeys[gIdx]) > 0 {
			preserved = append(preserved, buildPreservedHiddenGroup(snapshot, gIdx))
		}
	}
	return preserved
}

func preservedOnlyGroups(family ConfigKeyFamily, storedGroups []map[string]any) ([]map[string]any, error) {
	if len(storedGroups) == 0 {
		return nil, nil
	}
	_, snapshot, err := splitStoredKeyGroups(family, storedGroups)
	if err != nil || snapshot == nil {
		return nil, err
	}
	return preservedHiddenGroupsOfSnapshot(snapshot), nil
}

func configAPIKeysPreservedGuard(family ConfigKeyFamily, entries []ConfigAPIKey, explicitSnapshot *storedFamilySnapshot) *preservedWriteGuard {
	snapshot := explicitSnapshot
	for _, entry := range entries {
		if entry.origin != nil && entry.origin.snapshot != nil {
			snapshot = entry.origin.snapshot
			break
		}
	}
	if snapshot == nil || !snapshot.fromGatewayRead {
		return nil
	}
	return &preservedWriteGuard{
		path:     family.GroupsPath(),
		revision: snapshot.revision,
	}
}

func verifyPreservedWriteGuards(storedVersion string, guards []*preservedWriteGuard) error {
	for _, guard := range guards {
		if guard == nil {
			continue
		}
		if !IsStrongETag(guard.revision) {
			return fmt.Errorf("%w: %s lacks a strong ETag, so the read cannot be bound to If-Match", ErrConfigRevisionProofMissing, strings.Join(guard.path, "."))
		}
		if !strings.EqualFold(guard.revision, storedVersion) {
			return ErrConfigChanged
		}
	}
	return nil
}

func buildPreservedHiddenGroup(snapshot *storedFamilySnapshot, gIdx int) map[string]any {
	if snapshot.hiddenGroups[gIdx] {
		return DeepCloneJSONMap(snapshot.groups[gIdx])
	}
	group := DeepCloneJSONMap(snapshot.groups[gIdx])
	hidden := snapshot.hiddenKeys[gIdx]
	keys := make([]any, 0, len(hidden))
	for _, hk := range hidden {
		keys = append(keys, DeepCloneJSONMap(hk.rawKey))
	}
	group["keys"] = keys
	return group
}

// ConfigAPIKeysChange is the change that writes the edited family as v8 groups.
// It lets a caller that edits several families send them as one change set.
func ConfigAPIKeysChange(family ConfigKeyFamily, entries []ConfigAPIKey) (ConfigChange, error) {
	return configAPIKeysChangeWithSnapshot(family, entries, nil)
}

func configAPIKeysChangeWithSnapshot(family ConfigKeyFamily, entries []ConfigAPIKey, explicitSnapshot *storedFamilySnapshot) (ConfigChange, error) {
	groups, _, err := regroupConfigKeysTracked(string(family), entries, nil, explicitSnapshot)
	if err != nil {
		return ConfigChange{}, err
	}
	change := keyGroupsChange(family.GroupsPath(), groups)
	change.preservedGuard = configAPIKeysPreservedGuard(family, entries, explicitSnapshot)
	return change, nil
}

func keyGroupsChange(path []string, groups []map[string]any) ConfigChange {
	if len(groups) == 0 {
		return ConfigChange{Path: path, Remove: true}
	}
	return ConfigChange{Path: path, Value: groups}
}

// regroupConfigKeys turns the edited flat list back into groups.
//
// The output keeps the list's order exactly, because the console's provider ids
// are positions in the flattened list. Each entry returns to the group it came
// from while it still fits: a setting every member of a group agrees on is the
// group's, and a key that differs states its own value. An entry that cannot be
// expressed in its group (another base URL, or a pointer setting it cleared) and
// a new entry each become a group of their own, and the keys of a group that
// follow such an entry continue in a group with the same settings. Any stored
// groups or keys omitted from the editable runtime list are preserved verbatim
// at their original positions so whole-family writes never delete them.
func regroupConfigKeys(family string, entries []ConfigAPIKey) ([]map[string]any, error) {
	groups, _, err := regroupConfigKeysTracked(family, entries, nil, nil)
	return groups, err
}

func regroupConfigKeysTracked(family string, entries []ConfigAPIKey, reservedNames map[string]bool, explicitSnapshot *storedFamilySnapshot) ([]map[string]any, [][2]int, error) {
	snapshot := explicitSnapshot
	for _, entry := range entries {
		if entry.origin != nil && entry.origin.snapshot != nil {
			snapshot = entry.origin.snapshot
			break
		}
	}

	fields := make([]map[string]any, len(entries))
	emittedPos := make([][2]int, len(entries))
	members := map[*keyGroupOrigin][]map[string]any{}
	names := map[string]bool{}
	for name := range reservedNames {
		if name != "" {
			names[name] = true
		}
	}
	if snapshot != nil {
		for gIdx, g := range snapshot.groups {
			if snapshot.hiddenGroups[gIdx] || len(snapshot.hiddenKeys[gIdx]) > 0 {
				if name, _ := g["name"].(string); name != "" {
					names[name] = true
				}
			}
		}
	}
	for i, entry := range entries {
		entryFields, err := wireObject(entry)
		if err != nil {
			return nil, nil, err
		}
		// Runtime fields, never part of the stored configuration.
		delete(entryFields, "auth-index")
		delete(entryFields, "auth_index")
		// Pool ownership cannot be inferred from equal effective values.
		delete(entryFields, "connection-pool")
		fields[i] = entryFields
		if entry.origin != nil {
			members[entry.origin] = append(members[entry.origin], entryFields)
			if name, _ := entry.origin.group["name"].(string); name != "" {
				names[name] = true
			}
		}
	}
	settled := map[*keyGroupOrigin]map[string]any{}
	for origin, groupMembers := range members {
		if snapshot != nil && origin.snapshot == snapshot && origin.hasIndex {
			for _, hk := range snapshot.hiddenKeys[origin.index] {
				groupMembers = append(groupMembers, hk.fields)
			}
		}
		settled[origin] = settleGroupFields(origin.group, groupMembers)
	}

	for _, entry := range entries {
		if entry.origin != nil && entry.pool != nil && entry.pool.isGroupEdited {
			if entry.pool.hasGroup {
				settled[entry.origin]["connection-pool"] = entry.pool.rawGroup
			} else {
				delete(settled[entry.origin], "connection-pool")
			}
		}
	}

	fitsOrigin := make([]bool, len(entries))
	fittedKeys := make([]map[string]any, len(entries))
	groupHasFittingVisible := map[int]bool{}
	lastFittingEntry := map[int]int{}
	for i, entryFields := range fields {
		origin := entries[i].origin
		if origin == nil {
			continue
		}
		if key, fits := keyWithinGroup(entryFields, settled[origin]); fits {
			fitsOrigin[i] = true
			fittedKeys[i] = key
			if snapshot != nil && origin.snapshot == snapshot && origin.hasIndex {
				groupHasFittingVisible[origin.index] = true
				lastFittingEntry[origin.index] = i
			}
		}
	}

	standaloneHiddenGroup := map[int]bool{}
	hiddenKeyCursor := map[int]int{}
	if snapshot != nil {
		for gIdx := range snapshot.groups {
			if !groupHasFittingVisible[gIdx] && (snapshot.hiddenGroups[gIdx] || len(snapshot.hiddenKeys[gIdx]) > 0) {
				standaloneHiddenGroup[gIdx] = true
			}
		}
	}

	uniqueName := func(base string, first int) string {
		for n := first; ; n++ {
			candidate := fmt.Sprintf("%s-%d", base, n)
			if !names[candidate] {
				names[candidate] = true
				return candidate
			}
		}
	}
	namedOrigins := map[*keyGroupOrigin]bool{}
	var out []map[string]any
	var openOrigin *keyGroupOrigin
	var openGroup map[string]any
	nextStandaloneHidden := 0
	emitStandaloneHiddenBefore := func(limit int) {
		if snapshot == nil {
			return
		}
		for nextStandaloneHidden < limit {
			if standaloneHiddenGroup[nextStandaloneHidden] {
				openOrigin, openGroup = nil, nil
				out = append(out, buildPreservedHiddenGroup(snapshot, nextStandaloneHidden))
			}
			nextStandaloneHidden++
		}
	}
	for i, entryFields := range fields {
		origin := entries[i].origin
		if origin != nil && snapshot != nil && origin.snapshot == snapshot && origin.hasIndex {
			emitStandaloneHiddenBefore(origin.index)
		}
		if origin != nil && fitsOrigin[i] {
			key := fittedKeys[i]
			if !entries[i].AllowVertexSignatures && entries[i].explicitAllowVertexSignaturesFalse {
				key["allow-vertex-signatures"] = false
			}
			if !entries[i].StreamFunctionCallArguments && entries[i].explicitStreamFunctionCallArgumentsFalse {
				key["stream-function-call-arguments"] = false
			}
			if !entries[i].HTTPToWebsockets && entries[i].explicitHTTPToWebsocketsFalse {
				key["http-to-websockets"] = false
			}
			if err := entries[i].writeKeyPool(key); err != nil {
				return nil, nil, err
			}
			if openOrigin != origin {
				name, _ := origin.group["name"].(string)
				if name == "" || namedOrigins[origin] {
					name = uniqueName(fallbackGroupName(name, family), 2)
				}
				namedOrigins[origin] = true
				openGroup = newKeyGroup(name, settled[origin])
				out = append(out, openGroup)
				openOrigin = origin
			}
			if snapshot != nil && origin.snapshot == snapshot && origin.hasIndex {
				hidden := snapshot.hiddenKeys[origin.index]
				if entries[i].groupKeyIndexPlus1 > 0 {
					entryKeyIdx := entries[i].groupKeyIndexPlus1 - 1
					for hiddenKeyCursor[origin.index] < len(hidden) && hidden[hiddenKeyCursor[origin.index]].keyIndex < entryKeyIdx {
						openGroup["keys"] = append(openGroup["keys"].([]any), DeepCloneJSONMap(hidden[hiddenKeyCursor[origin.index]].rawKey))
						hiddenKeyCursor[origin.index]++
					}
				}
			}
			emittedPos[i] = [2]int{len(out) - 1, len(openGroup["keys"].([]any))}
			openGroup["keys"] = append(openGroup["keys"].([]any), key)
			if snapshot != nil && origin.snapshot == snapshot && origin.hasIndex && i == lastFittingEntry[origin.index] {
				hidden := snapshot.hiddenKeys[origin.index]
				for hiddenKeyCursor[origin.index] < len(hidden) {
					openGroup["keys"] = append(openGroup["keys"].([]any), DeepCloneJSONMap(hidden[hiddenKeyCursor[origin.index]].rawKey))
					hiddenKeyCursor[origin.index]++
				}
			}
			continue
		}
		openOrigin, openGroup = nil, nil
		base, first := family, 1
		if origin != nil {
			name, _ := origin.group["name"].(string)
			base, first = fallbackGroupName(name, family), 2
		}
		standalone := standaloneKeyGroup(uniqueName(base, first), entryFields)
		if origin != nil {
			if pool, hasPool := settled[origin]["connection-pool"]; hasPool {
				standalone["connection-pool"] = pool
			}
		} else if entries[i].pool != nil && entries[i].pool.hasGroup {
			standalone["connection-pool"] = entries[i].pool.rawGroup
		}
		standaloneKey := standalone["keys"].([]any)[0].(map[string]any)
		if !entries[i].AllowVertexSignatures && entries[i].explicitAllowVertexSignaturesFalse {
			standaloneKey["allow-vertex-signatures"] = false
		}
		if !entries[i].StreamFunctionCallArguments && entries[i].explicitStreamFunctionCallArgumentsFalse {
			standaloneKey["stream-function-call-arguments"] = false
		}
		if !entries[i].HTTPToWebsockets && entries[i].explicitHTTPToWebsocketsFalse {
			standaloneKey["http-to-websockets"] = false
		}
		if err := entries[i].writeKeyPool(standaloneKey); err != nil {
			return nil, nil, err
		}
		emittedPos[i] = [2]int{len(out), 0}
		out = append(out, standalone)
	}
	if snapshot != nil {
		emitStandaloneHiddenBefore(len(snapshot.groups))
	}
	return out, emittedPos, nil
}

func fallbackGroupName(name, family string) string {
	if name == "" {
		return family
	}
	return name
}

func newKeyGroup(name string, shared map[string]any) map[string]any {
	group := map[string]any{"name": name, "keys": []any{}}
	for field, value := range shared {
		group[field] = value
	}
	return group
}

func standaloneKeyGroup(name string, entryFields map[string]any) map[string]any {
	group := map[string]any{"name": name}
	key := map[string]any{}
	for field, value := range entryFields {
		if isGroupSharedField(field) {
			group[field] = value
		} else {
			key[field] = value
		}
	}
	group["keys"] = []any{key}
	return group
}

// settleGroupFields decides the group's own settings. A setting the group
// stores takes the value every member now states, or keeps its stored value
// when the members disagree, and the members that differ state their own; a
// setting every member dropped leaves the group. base-url, which only a group
// may carry, is the group's whenever the members agree on it.
func settleGroupFields(group map[string]any, members []map[string]any) map[string]any {
	settled := map[string]any{}
	for _, field := range groupSharedFields {
		first, firstHas := members[0][field]
		isAgreed := true
		for _, member := range members[1:] {
			value, has := member[field]
			if has != firstHas || !reflect.DeepEqual(value, first) {
				isAgreed = false
				break
			}
		}
		_, isStored := group[field]
		if isAgreed {
			// Only base-url must live on the group; any other agreed value stays
			// where the operator put it, so a write does not reshape the file.
			if firstHas && !isEmptyWireValue(first) && (isStored || field == "base-url") {
				settled[field] = first
			}
			continue
		}
		if isStored {
			settled[field] = group[field]
		}
	}
	// A group field outside the shared settings (a newer CPA setting) stays on
	// the group while every member still has its value, rather than being
	// copied onto each key.
	for field, value := range group {
		if field == "name" || field == "keys" || field == "auth_index" || field == "auth-index" || isGroupSharedField(field) {
			continue
		}
		if field == "connection-pool" {
			settled[field] = value
			continue
		}
		isAgreed := true
		for _, member := range members {
			if memberValue, has := member[field]; !has || !reflect.DeepEqual(memberValue, value) {
				isAgreed = false
				break
			}
		}
		if isAgreed {
			settled[field] = value
		}
	}
	return settled
}

// keyWithinGroup returns the key object that expresses entryFields inside a
// group with the given settings, or false when no key can.
func keyWithinGroup(entryFields map[string]any, shared map[string]any) (map[string]any, bool) {
	key := map[string]any{}
	for field, value := range entryFields {
		if isGroupSharedField(field) {
			continue
		}
		if sharedValue, isShared := shared[field]; isShared && reflect.DeepEqual(value, sharedValue) {
			continue
		}
		key[field] = value
	}
	for _, field := range groupSharedFields {
		value, has := entryFields[field]
		sharedValue, sharedHas := shared[field]
		switch {
		case has && sharedHas && reflect.DeepEqual(value, sharedValue):
		case has && !sharedHas && isEmptyWireValue(value):
		case !has && (!sharedHas || isEmptyWireValue(sharedValue)):
		case field == "base-url":
			return nil, false
		case has:
			key[field] = value
		default:
			zero, canClear := keyZeroOverrides[field]
			if !canClear {
				return nil, false
			}
			if !reflect.DeepEqual(sharedValue, zero) {
				key[field] = zero
			}
		}
	}
	return key, true
}

func isGroupSharedField(field string) bool {
	for _, shared := range groupSharedFields {
		if field == shared {
			return true
		}
	}
	return false
}

// isEmptyWireValue reports a value CPA reads the same as an absent one: an
// empty string, list or object. False and zero are not empty, because a
// pointer setting distinguishes them from absence.
func isEmptyWireValue(value any) bool {
	switch typed := value.(type) {
	case nil:
		return true
	case string:
		return typed == ""
	case []any:
		return len(typed) == 0
	case map[string]any:
		return len(typed) == 0
	default:
		return false
	}
}

// wireObject is value's JSON encoding as a generic object, the form the group
// comparison works on.
func wireObject(value any) (map[string]any, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var object map[string]any
	if err := json.Unmarshal(data, &object); err != nil {
		return nil, err
	}
	return object, nil
}

// EditableOpenAICompatibility reads the OpenAI-compatible providers from CPA's
// v8 `/v8/management/config/api-keys/openai-compatibility` tree, preserving
// stored fields and v8-injected key/group `auth_index` values.
func (c *Client) EditableOpenAICompatibility(ctx context.Context) ([]OpenAICompatibility, error) {
	groups, found, meta, err := c.storedKeyGroupsWithMeta(ctx, OPENAI_COMPATIBILITY_GROUPS_PATH)
	if err != nil {
		return nil, err
	}
	entries, snapshot, err := splitStoredOpenAICompatGroups(groups)
	if err != nil {
		return nil, err
	}
	if snapshot != nil && found {
		snapshot.fromGatewayRead = true
		if etag := strings.TrimSpace(meta.Header.Get("ETag")); IsStrongETag(etag) {
			snapshot.revision = etag
		}
	}
	return entries, nil
}

func editableOpenAICompatibilityFromGroups(groups []map[string]any) ([]OpenAICompatibility, error) {
	entries, _, err := splitStoredOpenAICompatGroups(groups)
	return entries, err
}

// EditableOpenAICompatibilityFromStoredGroups projects stored v8
// openai-compatibility groups into CPA's visible editable list without
// performing network I/O.
func EditableOpenAICompatibilityFromStoredGroups(groups []StoredConfigKeyGroup) ([]OpenAICompatibility, error) {
	raw := make([]map[string]any, len(groups))
	for i, group := range groups {
		raw[i] = group.ToMap()
	}
	return editableOpenAICompatibilityFromGroups(raw)
}

func splitStoredOpenAICompatGroups(groups []map[string]any) ([]OpenAICompatibility, *storedOpenAICompatSnapshot, error) {
	entries := make([]OpenAICompatibility, 0, len(groups))
	hiddenGroups := map[int]bool{}
	for groupIndex, group := range groups {
		entry, err := decodeOpenAICompatibilityGroup(group)
		if err != nil {
			return nil, nil, err
		}
		// Match CPA's SanitizeOpenAICompatibility, which drops entries missing
		// a base-url from active runtime while keeping them preserved on writes.
		if strings.TrimSpace(entry.BaseURL) == "" {
			hiddenGroups[groupIndex] = true
			continue
		}
		entry.storedGroupIndexPlus1 = groupIndex + 1
		entries = append(entries, entry)
	}
	snapshot := &storedOpenAICompatSnapshot{}
	if len(hiddenGroups) > 0 {
		snapshot.groups = stripAuthIndexesFromGroups(groups)
		snapshot.hiddenGroups = hiddenGroups
	}
	for i := range entries {
		entries[i].storedSnapshot = snapshot
	}
	return entries, snapshot, nil
}

func decodeOpenAICompatibilityGroup(group map[string]any) (OpenAICompatibility, error) {
	provider := make(map[string]any, len(group))
	for field, value := range group {
		switch field {
		case "auth_index", "auth-index":
			continue
		case "keys":
			provider["api-key-entries"] = value
		default:
			provider[field] = value
		}
	}
	data, err := json.Marshal(provider)
	if err != nil {
		return OpenAICompatibility{}, err
	}
	var entry OpenAICompatibility
	if err := json.Unmarshal(data, &entry); err != nil {
		return OpenAICompatibility{}, fmt.Errorf("decode %s: %w", strings.Join(OPENAI_COMPATIBILITY_GROUPS_PATH, "."), err)
	}
	if entry.AuthIndex == "" {
		entry.AuthIndex = extractRawAuthIndex(group)
	}
	return entry, nil
}

func canonicalProviderEndpoint(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return strings.TrimRight(trimmed, "/")
	}
	parsed.Scheme = strings.ToLower(parsed.Scheme)
	parsed.Host = strings.ToLower(parsed.Host)
	parsed.Path = strings.TrimRight(parsed.Path, "/")
	parsed.RawPath = strings.TrimRight(parsed.RawPath, "/")
	return parsed.String()
}

// defaultEndpointForFamily returns the canonical official endpoint CPA uses
// when a stored config group omits base-url. Families without an implicit
// upstream default return "".
func defaultEndpointForFamily(family ConfigKeyFamily) string {
	switch family {
	case ConfigFamilyClaude:
		return "https://api.anthropic.com"
	case ConfigFamilyGemini, ConfigFamilyInteractions:
		return "https://generativelanguage.googleapis.com"
	default:
		return ""
	}
}

// CanonicalFamilyEndpoint resolves a stored or submitted base URL for family to
// its canonical effective endpoint, substituting the family's implicit default
// when raw is blank.
func CanonicalFamilyEndpoint(family ConfigKeyFamily, raw string) string {
	if canonical := canonicalProviderEndpoint(raw); canonical != "" {
		return canonical
	}
	return defaultEndpointForFamily(family)
}

// UpdateOpenAICompatibility writes the edited OpenAI-compatible providers as v8
// groups, one per provider, preserving any stored-only entries omitted from
// runtime. When entries carry no read-side provenance, it delegates to
// UpdateOpenAICompatibilityWithGuard so one If-Match revision guards both the
// hidden-group read and the replacement write.
func (c *Client) UpdateOpenAICompatibility(ctx context.Context, entries []OpenAICompatibility) error {
	if !hasOpenAICompatProvenance(entries) {
		return c.UpdateOpenAICompatibilityWithGuard(ctx, entries, nil)
	}
	change, err := OpenAICompatibilityChange(entries)
	if err != nil {
		return err
	}
	return c.ApplyConfigChanges(WithBackupReason(ctx, BackupReasonProviderKeys), []ConfigChange{change})
}

// UpdateOpenAICompatibilityWithGuard writes the edited OpenAI-compatible
// providers as v8 groups, invoking beforePatch(baseConfigVersion) immediately
// before the CPA PATCH so callers can durably record a write-ahead intent bound
// to the exact If-Match revision.
func (c *Client) UpdateOpenAICompatibilityWithGuard(ctx context.Context, entries []OpenAICompatibility, beforePatch func(baseConfigVersion string) error) error {
	return c.UpdateOpenAICompatibilityWithReadGuard(ctx, entries, OpenAICompatibilityGuard{}, beforePatch)
}

// UpdateOpenAICompatibilityWithReadGuard writes the edited OpenAI-compatible
// providers as v8 groups while keeping readGuard's stored revision and
// hidden-entry snapshot bound to If-Match even when entries is empty.
func (c *Client) UpdateOpenAICompatibilityWithReadGuard(ctx context.Context, entries []OpenAICompatibility, readGuard OpenAICompatibilityGuard, beforePatch func(baseConfigVersion string) error) error {
	ctx = WithBackupReason(ctx, BackupReasonProviderKeys)
	guard := openAICompatPreservedGuard(entries, readGuard.snapshot)
	stored, err := c.keepStoredConfigChecked(ctx, func(stored string) error {
		if guard == nil {
			return nil
		}
		return verifyPreservedWriteGuards(storedConfigVersion(stored), []*preservedWriteGuard{guard})
	})
	if err != nil {
		return err
	}
	storedVersion := storedConfigVersion(stored)
	groups, err := openAICompatibilityGroupsWithSnapshot(entries, readGuard.snapshot)
	if err != nil {
		return err
	}
	if readGuard.snapshot == nil && !hasOpenAICompatProvenance(entries) {
		storedGroups, found, meta, err := c.storedKeyGroupsWithMeta(ctx, OPENAI_COMPATIBILITY_GROUPS_PATH)
		if err != nil {
			return err
		}
		if found {
			etag := strings.TrimSpace(meta.Header.Get("ETag"))
			if !IsStrongETag(etag) {
				return fmt.Errorf("%w: %s lacks a strong ETag, so the read cannot be bound to If-Match", ErrConfigRevisionProofMissing, strings.Join(OPENAI_COMPATIBILITY_GROUPS_PATH, "."))
			}
			if !strings.EqualFold(etag, storedVersion) {
				return ErrConfigChanged
			}
		}
		preserved, err := preservedOnlyOpenAICompatGroups(storedGroups)
		if err != nil {
			return err
		}
		if len(preserved) > 0 {
			groups = append(preserved, groups...)
		}
	}
	if beforePatch != nil {
		if err := beforePatch(storedVersion); err != nil {
			return err
		}
	}
	return c.writeProviderGroups(ctx, stored, OPENAI_COMPATIBILITY_GROUPS_PATH, groups)
}

func hasOpenAICompatProvenance(entries []OpenAICompatibility) bool {
	for _, entry := range entries {
		if entry.storedGroupIndexPlus1 > 0 {
			return true
		}
	}
	return false
}

func preservedHiddenOpenAICompatGroupsOfSnapshot(snapshot *storedOpenAICompatSnapshot) []map[string]any {
	if snapshot == nil {
		return nil
	}
	var preserved []map[string]any
	for gIdx := range snapshot.groups {
		if snapshot.hiddenGroups[gIdx] {
			preserved = append(preserved, DeepCloneJSONMap(snapshot.groups[gIdx]))
		}
	}
	return preserved
}

func preservedOnlyOpenAICompatGroups(storedGroups []map[string]any) ([]map[string]any, error) {
	if len(storedGroups) == 0 {
		return nil, nil
	}
	_, snapshot, err := splitStoredOpenAICompatGroups(storedGroups)
	if err != nil || snapshot == nil {
		return nil, err
	}
	return preservedHiddenOpenAICompatGroupsOfSnapshot(snapshot), nil
}

func openAICompatPreservedGuard(entries []OpenAICompatibility, explicitSnapshot *storedOpenAICompatSnapshot) *preservedWriteGuard {
	snapshot := explicitSnapshot
	for _, entry := range entries {
		if entry.storedSnapshot != nil {
			snapshot = entry.storedSnapshot
			break
		}
	}
	if snapshot == nil || !snapshot.fromGatewayRead {
		return nil
	}
	return &preservedWriteGuard{
		path:     OPENAI_COMPATIBILITY_GROUPS_PATH,
		revision: snapshot.revision,
	}
}

// StoredOpenAICompatibilityGroup converts one OpenAICompatibility value into
// the exact stored v8 group map shape written to CPA, excluding any family-level
// hidden sibling groups attached for whole-family write preservation.
func StoredOpenAICompatibilityGroup(entry OpenAICompatibility) (StoredConfigKeyGroup, error) {
	entry.storedSnapshot = nil
	groups, err := openAICompatibilityGroups([]OpenAICompatibility{entry})
	if err != nil || len(groups) == 0 {
		return StoredConfigKeyGroup{}, err
	}
	return StoredConfigKeyGroupFromMap(groups[0]), nil
}

// OpenAICompatibilityChange is the change that writes the edited providers as
// v8 groups, for a caller composing it into a larger change set.
func OpenAICompatibilityChange(entries []OpenAICompatibility) (ConfigChange, error) {
	groups, err := openAICompatibilityGroups(entries)
	if err != nil {
		return ConfigChange{}, err
	}
	change := keyGroupsChange(OPENAI_COMPATIBILITY_GROUPS_PATH, groups)
	change.preservedGuard = openAICompatPreservedGuard(entries, nil)
	return change, nil
}

func openAICompatibilityGroups(entries []OpenAICompatibility) ([]map[string]any, error) {
	return openAICompatibilityGroupsWithSnapshot(entries, nil)
}

func openAICompatibilityGroupsWithSnapshot(entries []OpenAICompatibility, explicitSnapshot *storedOpenAICompatSnapshot) ([]map[string]any, error) {
	snapshot := explicitSnapshot
	for _, entry := range entries {
		if entry.storedSnapshot != nil {
			snapshot = entry.storedSnapshot
			break
		}
	}
	nextHidden := 0
	groups := make([]map[string]any, 0, len(entries))
	emitHiddenBefore := func(limit int) {
		if snapshot == nil {
			return
		}
		for nextHidden < limit {
			if snapshot.hiddenGroups[nextHidden] {
				groups = append(groups, DeepCloneJSONMap(snapshot.groups[nextHidden]))
			}
			nextHidden++
		}
	}
	for _, entry := range entries {
		if snapshot != nil && entry.storedSnapshot == snapshot && entry.storedGroupIndexPlus1 > 0 {
			emitHiddenBefore(entry.storedGroupIndexPlus1 - 1)
		}
		group, err := wireObject(entry)
		if err != nil {
			return nil, err
		}
		keys := []any{}
		if rawKeys, ok := group["api-key-entries"].([]any); ok {
			for _, rawKey := range rawKeys {
				if key, ok := rawKey.(map[string]any); ok {
					delete(key, "auth-index")
					delete(key, "auth_index")
					keys = append(keys, key)
				}
			}
		}
		// The pre-v8 spelling of a provider's keys; v8 has only the key list.
		if legacy, ok := group["api-keys"].([]any); ok {
			for _, apiKey := range legacy {
				keys = append(keys, map[string]any{"api-key": apiKey})
			}
		}
		delete(group, "auth-index")
		delete(group, "auth_index")
		delete(group, "api-key-entries")
		delete(group, "api-keys")
		group["keys"] = keys
		if disabled, _ := group["disabled"].(bool); !disabled {
			delete(group, "disabled")
		}
		groups = append(groups, group)
	}
	if snapshot != nil {
		emitHiddenBefore(len(snapshot.groups))
	}
	return groups, nil
}
