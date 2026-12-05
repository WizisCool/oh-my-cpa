package management

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"sort"
	"strings"
)

// AppendConfigKeyGroup appends a connection without rebuilding existing groups
// from the runtime list, which may omit currently unusable credentials.
func (c *Client) AppendConfigKeyGroup(ctx context.Context, family ConfigKeyFamily, keys []ConfigAPIKey, verify func([]ConfigAPIKey) error) (int, error) {
	ctx = WithBackupReason(ctx, BackupReasonProviderKeys)
	stored, err := c.keepStoredConfig(ctx)
	if err != nil {
		return 0, err
	}
	groups, err := c.storedKeyGroups(ctx, family.GroupsPath())
	if err != nil {
		return 0, err
	}
	runtime, err := c.ConfigAPIKeys(ctx, family)
	if err != nil {
		return 0, err
	}
	if err := verify(append(runtime, storedConfigKeyIdentities(groups, -1)...)); err != nil {
		return 0, err
	}
	added, err := regroupConfigKeys(string(family), keys)
	if err != nil {
		return 0, err
	}
	if len(added) != 1 {
		return 0, ErrProviderSourceConflict
	}
	used := make(map[string]bool, len(groups))
	for _, group := range groups {
		name, _ := group["name"].(string)
		used[name] = true
	}
	name, _ := added[0]["name"].(string)
	for suffix := 2; used[name]; suffix++ {
		name = fmt.Sprintf("%s-%d", added[0]["name"], suffix)
	}
	added[0]["name"] = name
	return len(runtime), c.writeProviderGroups(ctx, stored, []ConfigChange{{Path: family.GroupsPath(), Value: append(groups, added[0])}})
}

// MutateConfigKeyGroup edits only the group named by its first runtime
// credential. The other stored groups (including inactive keys) are passed
// through verbatim. The caller holds the provider write gate.
func (c *Client) MutateConfigKeyGroup(ctx context.Context, family ConfigKeyFamily, index int, mutate func(group []ConfigAPIKey, others []ConfigAPIKey) ([]ConfigAPIKey, error)) error {
	ctx = WithBackupReason(ctx, BackupReasonProviderKeys)
	stored, err := c.keepStoredConfig(ctx)
	if err != nil {
		return err
	}
	groups, err := c.storedKeyGroups(ctx, family.GroupsPath())
	if err != nil {
		return err
	}
	runtime, err := c.ConfigAPIKeys(ctx, family)
	if err != nil {
		return err
	}
	if index < 0 || index >= len(runtime) {
		return ErrProviderNotFound
	}
	entries, err := editableConfigAPIKeys(family, runtime, groups)
	if err != nil {
		return err
	}
	start, end, complete := ConfigKeyGroupSpan(entries, index)
	if start != index || !complete {
		return ErrProviderSourceConflict
	}
	position := entries[start].origin.index
	if hasStoredKeyTwin(groups, position, entries[start:end]) {
		return ErrProviderSourceConflict
	}
	others := append(slices.Clone(runtime[:start]), runtime[end:]...)
	others = append(others, storedConfigKeyIdentities(groups, position)...)
	replacement, err := mutate(entries[start:end], others)
	if err != nil {
		return err
	}
	if len(replacement) == 0 {
		groups = slices.Delete(groups, position, position+1)
	} else {
		converted, err := regroupConfigKeys(string(family), replacement)
		if err != nil {
			return err
		}
		if len(converted) != 1 {
			return ErrProviderSourceConflict
		}
		groups[position] = converted[0]
	}
	return c.writeProviderGroups(ctx, stored, []ConfigChange{{Path: family.GroupsPath(), Value: groups}})
}

// A hidden duplicate could become active after rotation or removal and take
// the positional ID of an unrelated credential.
func hasStoredKeyTwin(groups []map[string]any, source int, keys []ConfigAPIKey) bool {
	for _, other := range flattenKeyGroups(groups) {
		if other.groupIndex == source {
			continue
		}
		for _, key := range keys {
			if isSameStoredKey(other.fields, key.APIKey, key.BaseURL) {
				return true
			}
		}
	}
	return false
}

func storedConfigKeyIdentities(groups []map[string]any, excludedGroup int) []ConfigAPIKey {
	var result []ConfigAPIKey
	for _, entry := range flattenKeyGroups(groups) {
		if entry.groupIndex == excludedGroup {
			continue
		}
		apiKey, _ := entry.fields["api-key"].(string)
		baseURL, _ := entry.fields["base-url"].(string)
		result = append(result, ConfigAPIKey{APIKey: apiKey, BaseURL: baseURL})
	}
	return result
}

func (c *Client) writeProviderGroups(ctx context.Context, stored string, changes []ConfigChange) error {
	merge := map[string]any{}
	for _, change := range changes {
		setAt(merge, change.Path, change.Value)
	}
	data, err := json.Marshal(merge)
	if err != nil {
		return err
	}
	version := storedConfigVersion(stored)
	_, err = c.writeConfigAt(ctx, http.MethodPatch, "/config", data, "application/json", &version)
	if err != nil {
		scrubWriteRejection(err, stored, changes)
	}
	return err
}

// configKeyOverrides reports fields that the key, rather than its group, owns.
func (e ConfigAPIKey) configKeyOverrides() map[string]any {
	if e.origin == nil || e.groupKeyIndex < 0 {
		return nil
	}
	keys, _ := e.origin.group["keys"].([]any)
	if e.groupKeyIndex >= len(keys) {
		return nil
	}
	raw, _ := keys[e.groupKeyIndex].(map[string]any)
	return maps.Clone(raw)
}

// StripConfigGroupFields prevents protocol migration from retaining fields
// that the destination family does not decode.
func (e *ConfigAPIKey) StripConfigGroupFields(fields ...string) {
	if e.stripGroupFields == nil {
		e.stripGroupFields = map[string]bool{}
	}
	for _, field := range fields {
		e.stripGroupFields[field] = true
		delete(e.groupKeyOverrides, field)
	}
}

// ConfigKeyProxyURL reports the proxy this key owns, not its group's default.
func (e ConfigAPIKey) ConfigKeyProxyURL() string {
	if raw := e.configKeyOverrides(); raw != nil {
		value, _ := raw["proxy-url"].(string)
		return value
	}
	return ""
}

// ConfigKeyOverrideFields names the settings this key, rather than its group, owns.
func (e ConfigAPIKey) ConfigKeyOverrideFields() []string {
	raw := e.configKeyOverrides()
	if len(raw) == 0 {
		return nil
	}
	fields := make([]string, 0, len(raw))
	for field := range raw {
		fields = append(fields, field)
	}
	sort.Strings(fields)
	return fields
}

// ProxyOverrideUnchanged reports whether a submitted proxy leaves this key's
// stored ownership alone: it names the override the file already holds, or the
// value the key inherits from its group. An unrelated save must neither turn an
// inherited default into an override nor drop one that equals the default.
func (e ConfigAPIKey) ProxyOverrideUnchanged(submitted string) bool {
	value := strings.TrimSpace(submitted)
	if owned := strings.TrimSpace(e.ConfigKeyProxyURL()); owned != "" {
		// A key that owns a proxy is unchanged only when the form repeats it: naming
		// the group's proxy instead is the operator asking to inherit again.
		return value == owned
	}
	// The key owns none, so the form shows the group's and repeating it is not an edit.
	if e.origin == nil {
		return false
	}
	group, _ := e.origin.group["proxy-url"].(string)
	return value == strings.TrimSpace(group)
}

// KeepGroupKeyOverrides retains the raw fields owned by this key when the
// editor changes group defaults. Proxy and enabled state have explicit edits.
func (e ConfigAPIKey) KeepGroupKeyOverrides(edited *ConfigAPIKey, keepProxy bool) error {
	raw := e.configKeyOverrides()
	if len(raw) == 0 {
		return nil
	}
	fields, err := wireObject(edited)
	if err != nil {
		return err
	}
	overrides := map[string]any{}
	for _, field := range groupSharedFields {
		if field == "excluded-models" || (field == "proxy-url" && !keepProxy) {
			continue
		}
		if raw[field] != nil {
			fields[field] = raw[field]
			overrides[field] = raw[field]
		}
	}
	data, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	var preserved ConfigAPIKey
	if err := json.Unmarshal(data, &preserved); err != nil {
		return err
	}
	preserved.origin, preserved.groupKeyIndex, preserved.pool = edited.origin, edited.groupKeyIndex, edited.pool
	preserved.explicitAllowVertexSignaturesFalse = edited.explicitAllowVertexSignaturesFalse
	preserved.groupKeyOverrides = overrides
	preserved.stripGroupFields = maps.Clone(edited.stripGroupFields)
	for field := range preserved.stripGroupFields {
		delete(overrides, field)
	}
	*edited = preserved
	return nil
}

// SetConfigKeyGroupDefaults records the edited defaults separately from the
// flattened keys, including defaults currently overridden by every key.
func SetConfigKeyGroupDefaults(entries []ConfigAPIKey, defaults ConfigAPIKey) error {
	return setConfigKeyGroupDefaults(entries, defaults, maps.Clone(defaults.origin.group))
}

func setConfigKeyGroupDefaults(entries []ConfigAPIKey, defaults ConfigAPIKey, group map[string]any) error {
	fields, err := wireObject(defaults)
	if err != nil {
		return err
	}
	for _, field := range groupSharedFields {
		if value, ok := fields[field]; ok {
			group[field] = value
		} else if field == "allow-vertex-signatures" && group[field] == false {
			// A stored false is an explicit group value, even though the typed key omits false.
			continue
		} else {
			delete(group, field)
		}
	}
	if defaults.pool != nil && defaults.pool.hasGroup {
		group["connection-pool"] = defaults.pool.rawGroup
	} else {
		delete(group, "connection-pool")
	}
	origin := &keyGroupOrigin{group: group, isExplicit: true}
	for i := range entries {
		entries[i].origin = origin
	}
	return nil
}
