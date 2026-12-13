package management

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"strings"
)

// CPA v8 stores upstream credentials as groups: `api-keys.<family>` is a list
// of {name, base-url, shared settings, keys: [...]}, and each key may override
// a shared setting. The v0 per-family lists are those groups flattened, one
// entry per key, in order, with each key's runtime `auth-index`. The console
// edits the flattened list (its positions are the provider ids it shows) and
// writes the family back as groups, keeping the operator's grouping wherever an
// edit can still be expressed in it.

// keyGroupOrigin ties an editable entry to the stored group it was read from.
type keyGroupOrigin struct {
	group    map[string]any
	index    int
	hasIndex bool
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
	var groups []map[string]any
	if _, err := c.configValueAt(ctx, path, &groups); err != nil {
		return nil, err
	}
	return groups, nil
}

// storedKey is one key of a stored group, flattened the way CPA flattens it.
type storedKey struct {
	fields     map[string]any
	origin     *keyGroupOrigin
	groupIndex int
	keyIndex   int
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
			fields := map[string]any{}
			for name, value := range group {
				if name != "name" && name != "keys" {
					fields[name] = value
				}
			}
			for name, value := range key {
				if value != nil {
					if name == "connection-pool" {
						value = mergePoolValues(group[name], value)
					}
					fields[name] = value
				}
			}
			out = append(out, storedKey{fields: fields, origin: origin, groupIndex: groupIndex, keyIndex: keyIndex})
		}
	}
	return out
}

// EditableConfigAPIKeys reads one family's credentials for a write: the v0
// list's positions and auth indexes, with each entry's settings as the
// configuration file stores them and the group it belongs to.
//
// The v0 list is CPA's runtime view, which normalizes values and leaves out
// keys it cannot use (a duplicate, a key without the base URL its family
// requires). The stored keys are matched to it in order by API key and base
// URL. A stored key the runtime left out is not part of the list, so a write
// drops it, as a whole-list write through v0 did. An entry with no stored match
// keeps its runtime settings and is written as a group of its own.
func (c *Client) EditableConfigAPIKeys(ctx context.Context, family ConfigKeyFamily) ([]ConfigAPIKey, error) {
	runtime, err := c.ConfigAPIKeys(ctx, family)
	if err != nil {
		return nil, err
	}
	groups, err := c.storedKeyGroups(ctx, family.GroupsPath())
	if err != nil {
		return nil, err
	}
	return editableConfigAPIKeys(family, runtime, groups)
}

func editableConfigAPIKeys(family ConfigKeyFamily, runtime []ConfigAPIKey, groups []map[string]any) ([]ConfigAPIKey, error) {
	stored := flattenKeyGroups(groups)
	entries := make([]ConfigAPIKey, len(runtime))
	// Matching moves forward only, so of two stored keys with the same API key
	// and base URL the first is matched and the later one, which the runtime
	// dropped as a duplicate, is not.
	next := 0
	for i, live := range runtime {
		entries[i] = live
		for j := next; j < len(stored); j++ {
			if !isSameStoredKey(stored[j].fields, live.APIKey, live.BaseURL) {
				continue
			}
			data, err := json.Marshal(stored[j].fields)
			if err != nil {
				return nil, err
			}
			var entry ConfigAPIKey
			if err := json.Unmarshal(data, &entry); err != nil {
				return nil, fmt.Errorf("decode %s: %w", strings.Join(family.GroupsPath(), "."), err)
			}
			entry.AuthIndex = live.AuthIndex
			entry.origin = stored[j].origin
			entry.groupKeyIndexPlus1 = stored[j].keyIndex + 1
			keys := entry.origin.group["keys"].([]any)
			rawKey := keys[stored[j].keyIndex].(map[string]any)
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
				return nil, fmt.Errorf("decode connection pool: %w", err)
			}
			entry.runtimeBaseURL = live.BaseURL
			entry.runtimeView = &runtime[i]
			entries[i] = entry
			next = j + 1
			break
		}
	}
	return entries, nil
}

// isSameStoredKey compares a stored key with a runtime entry. The base URL is
// compared only when both have one, because the runtime fills in a family's
// default endpoint where the file has none.
func isSameStoredKey(fields map[string]any, apiKey, baseURL string) bool {
	storedKey, _ := fields["api-key"].(string)
	if strings.TrimSpace(storedKey) != strings.TrimSpace(apiKey) {
		return false
	}
	storedURL, _ := fields["base-url"].(string)
	storedURL, baseURL = strings.TrimSpace(storedURL), strings.TrimSpace(baseURL)
	return storedURL == "" || baseURL == "" || storedURL == baseURL
}

// UpdateConfigAPIKeys writes the whole family as v8 groups.
func (c *Client) UpdateConfigAPIKeys(ctx context.Context, family ConfigKeyFamily, entries []ConfigAPIKey) error {
	change, err := ConfigAPIKeysChange(family, entries)
	if err != nil {
		return err
	}
	return c.ApplyConfigChanges(WithBackupReason(ctx, BackupReasonProviderKeys), []ConfigChange{change})
}

// ConfigAPIKeysChange is the change that writes the edited family as v8 groups.
// It lets a caller that edits several families send them as one change set.
func ConfigAPIKeysChange(family ConfigKeyFamily, entries []ConfigAPIKey) (ConfigChange, error) {
	groups, err := regroupConfigKeys(string(family), entries)
	if err != nil {
		return ConfigChange{}, err
	}
	return keyGroupsChange(family.GroupsPath(), groups), nil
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
// follow such an entry continue in a group with the same settings.
func regroupConfigKeys(family string, entries []ConfigAPIKey) ([]map[string]any, error) {
	fields := make([]map[string]any, len(entries))
	members := map[*keyGroupOrigin][]map[string]any{}
	names := map[string]bool{}
	for i, entry := range entries {
		entryFields, err := wireObject(entry)
		if err != nil {
			return nil, err
		}
		// A runtime field, never part of the configuration.
		delete(entryFields, "auth-index")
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
	for i, entryFields := range fields {
		origin := entries[i].origin
		if origin != nil {
			if key, fits := keyWithinGroup(entryFields, settled[origin]); fits {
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
					return nil, err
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
				openGroup["keys"] = append(openGroup["keys"].([]any), key)
				continue
			}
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
			return nil, err
		}
		out = append(out, standalone)
	}
	return out, nil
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
		if field == "name" || field == "keys" || isGroupSharedField(field) {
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

// EditableOpenAICompatibility reads the OpenAI-compatible providers for a
// write: the v0 list's positions and key auth indexes, with each provider's
// settings as the configuration file stores them. v8 keeps one group per
// provider, so providers are matched to the stored groups in order by name,
// and a stored provider the runtime left out is dropped by a write, as a
// whole-list write through v0 did.
func (c *Client) EditableOpenAICompatibility(ctx context.Context) ([]OpenAICompatibility, error) {
	runtime, err := c.OpenAICompatibility(ctx)
	if err != nil {
		return nil, err
	}
	groups, err := c.storedKeyGroups(ctx, OPENAI_COMPATIBILITY_GROUPS_PATH)
	if err != nil {
		return nil, err
	}
	entries := make([]OpenAICompatibility, len(runtime.Entries))
	next := 0
	for i, live := range runtime.Entries {
		entries[i] = live
		matchedIdx := -1
		for j := next; j < len(groups); j++ {
			name, _ := groups[j]["name"].(string)
			if strings.TrimSpace(name) == strings.TrimSpace(live.Name) {
				matchedIdx = j
				break
			}
		}
		if matchedIdx < 0 {
			for j := next; j < len(groups); j++ {
				name, _ := groups[j]["name"].(string)
				if strings.EqualFold(strings.TrimSpace(name), strings.TrimSpace(live.Name)) &&
					openAICompatStoredGroupMatchesLive(groups[j], live) {
					matchedIdx = j
					break
				}
			}
		}
		if matchedIdx >= 0 {
			provider := map[string]any{}
			for field, value := range groups[matchedIdx] {
				if field == "keys" {
					field = "api-key-entries"
				}
				provider[field] = value
			}
			data, err := json.Marshal(provider)
			if err != nil {
				return nil, err
			}
			var entry OpenAICompatibility
			if err := json.Unmarshal(data, &entry); err != nil {
				return nil, fmt.Errorf("decode %s: %w", strings.Join(OPENAI_COMPATIBILITY_GROUPS_PATH, "."), err)
			}
			attachOpenAICompatRuntimeAuthIndexes(&entry, live)
			// Preserve CPA's live Disabled state when runtime and stored views share the entry,
			// while retaining the runtime projection for normalized endpoints and key indexes.
			liveCopy := live
			entry.runtimeView = &liveCopy
			entries[i] = entry
			next = matchedIdx + 1
		}
	}
	return entries, nil
}

// attachOpenAICompatRuntimeAuthIndexes matches stored key entries to live
// runtime auth indexes in forward order so duplicate stored keys never borrow
// an earlier key's runtime identity.
func attachOpenAICompatRuntimeAuthIndexes(entry *OpenAICompatibility, live OpenAICompatibility) {
	nextLive := 0
	for k := range entry.APIKeyEntries {
		target := strings.TrimSpace(entry.APIKeyEntries[k].APIKey)
		entry.APIKeyEntries[k].AuthIndex = ""
		for j := nextLive; j < len(live.APIKeyEntries); j++ {
			if strings.TrimSpace(live.APIKeyEntries[j].APIKey) == target {
				entry.APIKeyEntries[k].AuthIndex = live.APIKeyEntries[j].AuthIndex
				nextLive = j + 1
				break
			}
		}
	}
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

// isSameResolvedStoredKey compares a stored key against an explicit (apiKey,
// baseURL) pair using resolved effective endpoints so an implicit family
// endpoint never acts as a wildcard against a distinct explicit relay URL.
func isSameResolvedStoredKey(family ConfigKeyFamily, fields map[string]any, apiKey, baseURL, observedDefault string) bool {
	storedKey, _ := fields["api-key"].(string)
	if strings.TrimSpace(storedKey) != strings.TrimSpace(apiKey) {
		return false
	}
	resolve := func(raw string) string {
		if canonical := canonicalProviderEndpoint(raw); canonical != "" {
			return canonical
		}
		if observedDefault != "" {
			return observedDefault
		}
		return defaultEndpointForFamily(family)
	}
	storedURL, _ := fields["base-url"].(string)
	return resolve(storedURL) == resolve(baseURL)
}

func openAICompatStoredGroupMatchesLive(group map[string]any, live OpenAICompatibility) bool {
	storedURLRaw, _ := group["base-url"].(string)
	storedURL := canonicalProviderEndpoint(storedURLRaw)
	liveURL := canonicalProviderEndpoint(live.BaseURL)
	if storedURL != "" && liveURL != "" && storedURL != liveURL {
		return false
	}
	liveKeys := make(map[string]struct{}, len(live.APIKeyEntries)+len(live.LegacyAPIKeys))
	for _, entry := range live.APIKeyEntries {
		if k := strings.TrimSpace(entry.APIKey); k != "" {
			liveKeys[k] = struct{}{}
		}
	}
	for _, k := range live.LegacyAPIKeys {
		if trimmed := strings.TrimSpace(k); trimmed != "" {
			liveKeys[trimmed] = struct{}{}
		}
	}
	if len(liveKeys) == 0 {
		return storedURL != "" && storedURL == liveURL
	}
	for _, rawKey := range []string{"keys", "api-key-entries"} {
		list, ok := group[rawKey].([]any)
		if !ok {
			continue
		}
		for _, elem := range list {
			obj, ok := elem.(map[string]any)
			if !ok {
				continue
			}
			keyStr, _ := obj["api-key"].(string)
			if _, match := liveKeys[strings.TrimSpace(keyStr)]; match {
				return true
			}
		}
	}
	return false
}

// UpdateOpenAICompatibility writes the OpenAI-compatible providers as v8
// UpdateOpenAICompatibility writes the edited OpenAI-compatible providers as v8
// groups, one per provider.
func (c *Client) UpdateOpenAICompatibility(ctx context.Context, entries []OpenAICompatibility) error {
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
	ctx = WithBackupReason(ctx, BackupReasonProviderKeys)
	stored, err := c.keepStoredConfig(ctx)
	if err != nil {
		return err
	}
	groups, err := openAICompatibilityGroups(entries)
	if err != nil {
		return err
	}
	if beforePatch != nil {
		if err := beforePatch(storedConfigVersion(stored)); err != nil {
			return err
		}
	}
	return c.writeProviderGroups(ctx, stored, OPENAI_COMPATIBILITY_GROUPS_PATH, groups)
}

// StoredOpenAICompatibilityGroup converts one OpenAICompatibility value into
// the exact stored v8 group map shape written to CPA.
func StoredOpenAICompatibilityGroup(entry OpenAICompatibility) (StoredConfigKeyGroup, error) {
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
	return keyGroupsChange(OPENAI_COMPATIBILITY_GROUPS_PATH, groups), nil
}

func openAICompatibilityGroups(entries []OpenAICompatibility) ([]map[string]any, error) {
	groups := make([]map[string]any, 0, len(entries))
	for _, entry := range entries {
		group, err := wireObject(entry)
		if err != nil {
			return nil, err
		}
		keys := []any{}
		if rawKeys, ok := group["api-key-entries"].([]any); ok {
			for _, rawKey := range rawKeys {
				if key, ok := rawKey.(map[string]any); ok {
					delete(key, "auth-index")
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
		delete(group, "api-key-entries")
		delete(group, "api-keys")
		group["keys"] = keys
		if disabled, _ := group["disabled"].(bool); !disabled {
			delete(group, "disabled")
		}
		groups = append(groups, group)
	}
	return groups, nil
}
