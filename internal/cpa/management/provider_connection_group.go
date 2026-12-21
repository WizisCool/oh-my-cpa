package management

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
)

// StoredConfigKeyGroup represents one CPA v8 credential group in its raw stored
// wire layout: group-level defaults in RawGroup (excluding "keys") and per-key
// entries in RawKeys in order. Operating directly on the stored layout keeps
// group defaults, per-key overrides (including explicit empty lists and overrides
// equal to the group default), and unmodelled CPA fields lossless without
// attempting to infer group ownership from flattened runtime entries.
type StoredConfigKeyGroup struct {
	RawGroup map[string]any
	RawKeys  []map[string]any
}

// StoredConfigKeyGroupFromMap deep-clones a raw stored group map into a
// StoredConfigKeyGroup value safe to mutate independently of cached snapshots.
func StoredConfigKeyGroupFromMap(group map[string]any) StoredConfigKeyGroup {
	rawGroup := DeepCloneJSONMap(group)
	if rawGroup == nil {
		rawGroup = map[string]any{}
	}
	rawKeysList, _ := rawGroup["keys"].([]any)
	delete(rawGroup, "keys")
	delete(rawGroup, "auth_index")
	delete(rawGroup, "auth-index")
	rawKeys := make([]map[string]any, 0, len(rawKeysList))
	for _, item := range rawKeysList {
		if m, ok := item.(map[string]any); ok {
			clonedKey := DeepCloneJSONMap(m)
			delete(clonedKey, "auth_index")
			delete(clonedKey, "auth-index")
			rawKeys = append(rawKeys, clonedKey)
		}
	}
	return StoredConfigKeyGroup{
		RawGroup: rawGroup,
		RawKeys:  rawKeys,
	}
}

// ToMap renders the group back into CPA's v8 group object shape, stripping
// runtime-only fields such as auth-index from every key.
func (g StoredConfigKeyGroup) ToMap() map[string]any {
	out := DeepCloneJSONMap(g.RawGroup)
	if out == nil {
		out = map[string]any{}
	}
	delete(out, "auth-index")
	delete(out, "auth_index")
	keys := make([]any, 0, len(g.RawKeys))
	for _, key := range g.RawKeys {
		cloned := DeepCloneJSONMap(key)
		if cloned == nil {
			cloned = map[string]any{}
		}
		delete(cloned, "auth-index")
		delete(cloned, "auth_index")
		keys = append(keys, cloned)
	}
	out["keys"] = keys
	return out
}

// DeepCloneJSONMap returns a deep copy of a JSON-shaped map[string]any.
func DeepCloneJSONMap(src map[string]any) map[string]any {
	if src == nil {
		return nil
	}
	dst := make(map[string]any, len(src))
	for k, v := range src {
		dst[k] = deepCloneJSONValue(v)
	}
	return dst
}

func deepCloneJSONValue(v any) any {
	switch typed := v.(type) {
	case map[string]any:
		return DeepCloneJSONMap(typed)
	case []any:
		out := make([]any, len(typed))
		for i, elem := range typed {
			out[i] = deepCloneJSONValue(elem)
		}
		return out
	case []string:
		return slices.Clone(typed)
	default:
		return v
	}
}

// WireObject encodes a value into its generic JSON map representation using the
// same wire marshalling rules CPA consumes.
func WireObject(value any) (map[string]any, error) {
	return wireObject(value)
}

// WireValue encodes a value into generic JSON values (maps, slices, scalars).
func WireValue(value any) (any, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var out any
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// SameConfigKeyGroup reports whether two editable entries come from the same
// stored CPA v8 configuration group.
func SameConfigKeyGroup(a, b ConfigAPIKey) bool {
	return a.origin != nil && a.origin == b.origin
}

// ConfigKeyGroupSpan returns the contiguous runtime slice [start, end) belonging
// to the same stored v8 group as entries[index], and whether every key in that
// stored group mapped 1:1 in order onto [start, end). A partial, non-contiguous,
// out-of-bounds, or unmatched span reports complete == false so callers refuse
// to mutate a group whose hidden or inactive keys could shift silently.
func ConfigKeyGroupSpan(entries []ConfigAPIKey, index int) (start, end int, complete bool) {
	if index < 0 || index >= len(entries) {
		return 0, 0, false
	}
	origin := entries[index].origin
	if origin == nil || !origin.hasIndex {
		return index, index + 1, false
	}
	start = index
	for start > 0 && entries[start-1].origin == origin {
		start--
	}
	end = index + 1
	for end < len(entries) && entries[end].origin == origin {
		end++
	}
	rawKeys, _ := origin.group["keys"].([]any)
	if len(rawKeys) == 0 || end-start != len(rawKeys) {
		return start, end, false
	}
	for pos := 0; pos < len(entries); pos++ {
		if pos >= start && pos < end {
			if entries[pos].groupKeyIndexPlus1 != pos-start+1 {
				return start, end, false
			}
			continue
		}
		if entries[pos].origin == origin {
			return start, end, false
		}
	}
	return start, end, true
}

// StoredGroupDefaults decodes only the group-level defaults of the stored v8
// group this entry belongs to, never mixing in key-level overrides from key 0.
func (e ConfigAPIKey) StoredGroupDefaults() (ConfigAPIKey, bool, error) {
	if e.origin == nil {
		return ConfigAPIKey{}, false, nil
	}
	fields := make(map[string]any, len(e.origin.group))
	for field, value := range e.origin.group {
		if field == "name" || field == "keys" || field == "auth_index" || field == "auth-index" {
			continue
		}
		fields[field] = value
	}
	data, err := json.Marshal(fields)
	if err != nil {
		return ConfigAPIKey{}, false, err
	}
	var defaults ConfigAPIKey
	if err := json.Unmarshal(data, &defaults); err != nil {
		return ConfigAPIKey{}, false, err
	}
	defaults.origin = e.origin
	defaults.runtimeBaseURL = e.runtimeBaseURL
	defaults.pool, err = storedConfigKeyPool(e.origin.group, nil)
	if err != nil {
		return ConfigAPIKey{}, false, err
	}
	return defaults, true, nil
}

// StoredGroup returns a deep clone of the full stored v8 group object this
// entry belongs to, or nil when unmatched.
func (e ConfigAPIKey) StoredGroup() *StoredConfigKeyGroup {
	if e.origin == nil {
		return nil
	}
	group := StoredConfigKeyGroupFromMap(e.origin.group)
	return &group
}

// StoredGroupRaw returns a deep clone of the stored group object (excluding
// "keys") that this entry belongs to, or nil when unmatched.
func (e ConfigAPIKey) StoredGroupRaw() map[string]any {
	if e.origin == nil {
		return nil
	}
	cloned := DeepCloneJSONMap(e.origin.group)
	delete(cloned, "keys")
	delete(cloned, "auth_index")
	delete(cloned, "auth-index")
	return cloned
}

// StoredKeyRaw returns a deep clone of this entry's raw key object inside its
// stored group, or nil when unmatched.
func (e ConfigAPIKey) StoredKeyRaw() map[string]any {
	if e.origin == nil || e.groupKeyIndexPlus1 <= 0 {
		return nil
	}
	idx := e.groupKeyIndexPlus1 - 1
	rawKeys, _ := e.origin.group["keys"].([]any)
	if idx < 0 || idx >= len(rawKeys) {
		return nil
	}
	keyMap, _ := rawKeys[idx].(map[string]any)
	cloned := DeepCloneJSONMap(keyMap)
	delete(cloned, "auth_index")
	delete(cloned, "auth-index")
	return cloned
}

// ApplyGroupDisabledState toggles ONLY the excluded-all ("*") marker on a stored
// v8 configuration group and its keys, preserving every group default, every
// per-key override (including overrides equal to the group default and explicit
// empty exclusion lists), and every unmodelled field.
func ApplyGroupDisabledState(group *StoredConfigKeyGroup, disabled bool) {
	if group == nil {
		return
	}
	if group.RawGroup == nil {
		group.RawGroup = map[string]any{}
	}
	_, groupHasExcl := rawExcludedModels(group.RawGroup["excluded-models"])
	anyKeyInherits := false
	for _, rawKey := range group.RawKeys {
		if rawKey == nil {
			continue
		}
		if _, owns := rawExcludedModels(rawKey["excluded-models"]); !owns {
			anyKeyInherits = true
			break
		}
	}
	if disabled {
		if groupHasExcl || anyKeyInherits {
			curGroup, _ := rawExcludedModels(group.RawGroup["excluded-models"])
			group.RawGroup["excluded-models"] = stringsToAnySlice(SetExcludedAll(curGroup, true))
		}
		for _, rawKey := range group.RawKeys {
			if rawKey == nil {
				continue
			}
			curKey, owns := rawExcludedModels(rawKey["excluded-models"])
			if !owns {
				// Inheriting keys pick up "*" from the group without gaining a key override.
				continue
			}
			rawKey["excluded-models"] = stringsToAnySlice(SetExcludedAll(curKey, true))
		}
		return
	}

	if groupHasExcl {
		curGroup, _ := rawExcludedModels(group.RawGroup["excluded-models"])
		nextGroup := SetExcludedAll(curGroup, false)
		if len(nextGroup) > 0 {
			group.RawGroup["excluded-models"] = stringsToAnySlice(nextGroup)
		} else {
			delete(group.RawGroup, "excluded-models")
		}
	}

	for _, rawKey := range group.RawKeys {
		if rawKey == nil {
			continue
		}
		curKey, owns := rawExcludedModels(rawKey["excluded-models"])
		if !owns {
			continue
		}
		nextKey := SetExcludedAll(curKey, false)
		// Preserve explicit key ownership even when removing "*" leaves an empty
		// slice, so enabling never causes this key to inherit group exclusions.
		rawKey["excluded-models"] = stringsToAnySlice(nextKey)
	}
}

func rawExcludedModels(value any) ([]string, bool) {
	switch typed := value.(type) {
	case nil:
		return nil, false
	case []string:
		return slices.Clone(typed), true
	case []any:
		out := make([]string, 0, len(typed))
		for _, elem := range typed {
			if s, ok := elem.(string); ok {
				out = append(out, s)
			}
		}
		return out, true
	default:
		return nil, false
	}
}

func stringsToAnySlice(values []string) []any {
	out := make([]any, len(values))
	for i, v := range values {
		out[i] = v
	}
	return out
}

// StoredKeyGroups returns the raw stored CPA v8 configuration groups for
// family (including "openai-compatibility"). An absent family returns an empty
// slice and nil error.
func (c *Client) StoredKeyGroups(ctx context.Context, family ConfigKeyFamily) ([]StoredConfigKeyGroup, error) {
	groups, _, err := c.StoredKeyGroupsWithETag(ctx, family)
	return groups, err
}

// StoredKeyGroupsWithETag returns the raw stored CPA v8 configuration groups
// for family alongside the strong ETag reported by CPA (empty when absent).
func (c *Client) StoredKeyGroupsWithETag(ctx context.Context, family ConfigKeyFamily) ([]StoredConfigKeyGroup, string, error) {
	raw, _, meta, err := c.storedKeyGroupsWithMeta(ctx, family.GroupsPath())
	if err != nil {
		return nil, "", err
	}
	out := make([]StoredConfigKeyGroup, len(raw))
	for i, group := range raw {
		out[i] = StoredConfigKeyGroupFromMap(group)
	}
	etag := strings.TrimSpace(meta.Header.Get("ETag"))
	if !IsStrongETag(etag) {
		etag = ""
	}
	return out, etag, nil
}

// AppendConfigKeyGroup appends one new v8 credential group to a native family
// without rewriting or dropping any existing stored groups (including inactive
// credentials). The caller holds the provider write gate. When beforePatch is
// non-nil, it runs immediately before CPA PATCH with the exact If-Match config
// version after all validation has succeeded.
func (c *Client) AppendConfigKeyGroup(
	ctx context.Context,
	family ConfigKeyFamily,
	group StoredConfigKeyGroup,
	verify func(existing []ConfigAPIKey) error,
	beforePatch ...func(baseConfigVersion string) error,
) (int, error) {
	ctx = WithBackupReason(ctx, BackupReasonProviderKeys)
	stored, err := c.keepStoredConfig(ctx)
	if err != nil {
		return 0, err
	}
	groups, err := c.storedKeyGroups(ctx, family.GroupsPath())
	if err != nil {
		return 0, err
	}
	entries, err := editableConfigAPIKeysFromGroups(family, groups)
	if err != nil {
		return 0, err
	}
	if verify != nil {
		if err := verify(slices.Clone(entries)); err != nil {
			return 0, err
		}
	}
	if len(group.RawKeys) == 0 {
		return 0, ErrProviderSourceConflict
	}
	writtenGroup := group.ToMap()
	writtenGroup["name"] = uniqueGroupName(groups, string(family), stringField(writtenGroup["name"]))
	nextGroups := append(groups, writtenGroup)
	baseVersion := storedConfigVersion(stored)
	for _, fn := range beforePatch {
		if fn != nil {
			if err := fn(baseVersion); err != nil {
				return 0, err
			}
		}
	}
	if err := c.writeProviderGroups(ctx, stored, family.GroupsPath(), nextGroups); err != nil {
		return 0, err
	}
	return len(entries), nil
}

// MutateConfigKeyGroup mutates or deletes the single stored v8 group anchored
// at runtime position index, passing every neighbouring stored group through
// verbatim. The caller holds the provider write gate.
func (c *Client) MutateConfigKeyGroup(
	ctx context.Context,
	family ConfigKeyFamily,
	index int,
	mutate func(liveGroup []ConfigAPIKey, storedGroup StoredConfigKeyGroup, others []ConfigAPIKey, nextNeighbor *ConfigAPIKey, baseConfigVersion string) (*StoredConfigKeyGroup, error),
) error {
	ctx = WithBackupReason(ctx, BackupReasonProviderKeys)
	stored, err := c.keepStoredConfig(ctx)
	if err != nil {
		return err
	}
	groups, err := c.storedKeyGroups(ctx, family.GroupsPath())
	if err != nil {
		return err
	}
	entries, beforeSnapshot, err := splitStoredKeyGroups(family, groups)
	if err != nil {
		return err
	}
	if index < 0 || index >= len(entries) {
		return ErrProviderNotFound
	}
	start, end, complete := ConfigKeyGroupSpan(entries, index)
	if start != index || !complete {
		return ErrProviderSourceConflict
	}
	groupPos := entries[start].origin.index
	storedGroup := StoredConfigKeyGroupFromMap(groups[groupPos])
	originalName := stringField(storedGroup.RawGroup["name"])
	others := append(slices.Clone(entries[:start]), entries[end:]...)

	var nextNeighbor *ConfigAPIKey
	if end < len(entries) {
		neighbor := entries[end]
		nextNeighbor = &neighbor
	}

	replacement, err := mutate(entries[start:end], storedGroup, others, nextNeighbor, storedConfigVersion(stored))
	if err != nil {
		return err
	}
	var nextGroups []map[string]any
	replacementLen := 0
	if replacement == nil || len(replacement.RawKeys) == 0 {
		nextGroups = slices.Delete(slices.Clone(groups), groupPos, groupPos+1)
	} else {
		nextGroup := replacement.ToMap()
		if strings.TrimSpace(stringField(nextGroup["name"])) == "" {
			if originalName != "" {
				nextGroup["name"] = originalName
			} else {
				nextGroup["name"] = uniqueGroupName(groups, string(family), "")
			}
		}
		nextGroups = slices.Clone(groups)
		nextGroups[groupPos] = nextGroup
		replacementLen = len(replacement.RawKeys)
	}
	if err := verifyGroupMutationProjection(family, entries, beforeSnapshot, start, end, groupPos, nextGroups, replacementLen); err != nil {
		return err
	}
	return c.writeProviderGroups(ctx, stored, family.GroupsPath(), nextGroups)
}

func uniqueGroupName(existing []map[string]any, family, preferred string) string {
	used := make(map[string]bool, len(existing))
	for _, g := range existing {
		if name := strings.TrimSpace(stringField(g["name"])); name != "" {
			used[name] = true
		}
	}
	base := strings.TrimSpace(preferred)
	if base != "" && !used[base] {
		return base
	}
	if base == "" {
		base = family
	}
	for n := 1; ; n++ {
		candidate := fmt.Sprintf("%s-%d", base, n)
		if !used[candidate] {
			return candidate
		}
	}
}

func stringField(value any) string {
	s, _ := value.(string)
	return s
}

// verifyGroupMutationProjection simulates CPA's runtime sanitization on
// nextGroups and ensures mutating or deleting stored group groupPos:
//  1. does not resurrect any previously runtime-hidden stored duplicate
//     (ErrProviderHiddenDuplicateConflict);
//  2. keeps every surviving visible entry before start at its exact position;
//  3. projects every replacement key contiguously at [start, start+replacementLen);
//  4. shifts every surviving visible entry after end cleanly without shadowing
//     or dropping any sibling (ErrProviderSourceConflict).
func verifyGroupMutationProjection(
	family ConfigKeyFamily,
	beforeEntries []ConfigAPIKey,
	beforeSnapshot *storedFamilySnapshot,
	start, end, groupPos int,
	nextGroups []map[string]any,
	replacementLen int,
) error {
	projected, _, err := splitStoredKeyGroups(family, nextGroups)
	if err != nil {
		return err
	}
	if beforeSnapshot.hasHiddenEntries() {
		for _, entry := range projected {
			if entry.origin == nil || !entry.origin.hasIndex {
				continue
			}
			if replacementLen > 0 && entry.origin.index == groupPos {
				continue
			}
			origGroupIdx := entry.origin.index
			if replacementLen == 0 && origGroupIdx >= groupPos {
				origGroupIdx++
			}
			if beforeSnapshot.hiddenGroups[origGroupIdx] {
				return ErrProviderHiddenDuplicateConflict
			}
			keyIdx := entry.groupKeyIndexPlus1 - 1
			for _, hk := range beforeSnapshot.hiddenKeys[origGroupIdx] {
				if hk.keyIndex == keyIdx {
					return ErrProviderHiddenDuplicateConflict
				}
			}
		}
	}
	wantLen := len(beforeEntries) - (end - start) + replacementLen
	if len(projected) != wantLen {
		return ErrProviderSourceConflict
	}
	for i := 0; i < start; i++ {
		if !sameProjectedOrigin(projected[i], beforeEntries[i].origin.index, beforeEntries[i].groupKeyIndexPlus1) {
			return ErrProviderSourceConflict
		}
	}
	for k := 0; k < replacementLen; k++ {
		if !sameProjectedOrigin(projected[start+k], groupPos, k+1) {
			return ErrProviderSourceConflict
		}
	}
	groupShift := 0
	if replacementLen == 0 {
		groupShift = -1
	}
	for i := end; i < len(beforeEntries); i++ {
		dstPos := start + replacementLen + (i - end)
		wantGroup := beforeEntries[i].origin.index + groupShift
		if !sameProjectedOrigin(projected[dstPos], wantGroup, beforeEntries[i].groupKeyIndexPlus1) {
			return ErrProviderSourceConflict
		}
	}
	return nil
}

func sameProjectedOrigin(entry ConfigAPIKey, wantGroupIndex, wantKeyIndexPlus1 int) bool {
	return entry.origin != nil &&
		entry.origin.hasIndex &&
		entry.origin.index == wantGroupIndex &&
		entry.groupKeyIndexPlus1 == wantKeyIndexPlus1
}

func stripAuthIndexesFromGroups(groups []map[string]any) []map[string]any {
	out := make([]map[string]any, len(groups))
	for i, group := range groups {
		cloned := DeepCloneJSONMap(group)
		delete(cloned, "auth_index")
		delete(cloned, "auth-index")
		if rawKeys, ok := cloned["keys"].([]any); ok {
			for _, rawKey := range rawKeys {
				if keyMap, ok := rawKey.(map[string]any); ok {
					delete(keyMap, "auth_index")
					delete(keyMap, "auth-index")
				}
			}
		}
		out[i] = cloned
	}
	return out
}

func (c *Client) writeProviderGroups(ctx context.Context, stored string, path []string, groups []map[string]any) error {
	version := storedConfigVersion(stored)
	if len(groups) == 0 {
		change := ConfigChange{Path: path, Remove: true}
		_, err := c.writeConfigAt(ctx, http.MethodDelete, configPathEndpoint(path), nil, "", &version)
		if err != nil {
			if isConfigPathMissing(err) {
				return nil
			}
			scrubWriteRejection(err, stored, []ConfigChange{change})
		}
		return err
	}
	cleaned := stripAuthIndexesFromGroups(groups)
	change := ConfigChange{Path: path, Value: cleaned}
	merge := map[string]any{}
	setAt(merge, path, cleaned)
	data, err := json.Marshal(merge)
	if err != nil {
		return err
	}
	_, err = c.writeConfigAt(ctx, http.MethodPatch, "/config", data, "application/json", &version)
	if err != nil {
		scrubWriteRejection(err, stored, []ConfigChange{change})
	}
	return err
}
