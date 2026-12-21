package management

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
)

// ProviderFamilyEntry is the configuration a protocol conversion reads or
// produces. A source has one provider row (or one whole stored v8 group in
// connection mode); a destination carries either a Compatibility provider, a
// single native Group, or a flat list of Keys for legacy ungrouped callers.
type ProviderFamilyEntry struct {
	Compatibility *OpenAICompatibility
	Keys          []ConfigAPIKey
	Group         *StoredConfigKeyGroup
	OtherKeys     []ConfigAPIKey
}

var ErrProviderNotFound = errors.New("provider index out of bounds")
var ErrProviderDestinationConflict = errors.New("the destination already contains this provider")
var ErrProviderSourceConflict = errors.New("the source provider identity is duplicated in the stored configuration")
var ErrProviderHiddenDuplicateConflict = errors.New("this credential has a hidden duplicate in CPA's stored configuration; remove the duplicate in config.yaml before making this change")

// MoveProviderFamily replaces only the selected stored group or key and appends
// its converted entries to the destination. When isConnection is true, a native
// source moves its entire CPA v8 configuration group as one unit. The caller
// holds the provider write gate. Both family arrays, including an emptied
// source, travel in one PATCH: separate append/delete requests could leave
// duplicate or missing credentials.
func (c *Client) MoveProviderFamily(ctx context.Context, sourceFamily, targetFamily string, index int, isConnection bool, convert func(ProviderFamilyEntry) (ProviderFamilyEntry, error), beforePatch ...func(baseConfigVersion string, source, converted ProviderFamilyEntry) error) (int, int, error) {
	ctx = WithBackupReason(ctx, BackupReasonProviderKeys)
	stored, err := c.keepStoredConfig(ctx)
	if err != nil {
		return 0, 0, err
	}
	source, err := c.storedKeyGroups(ctx, ConfigKeyFamily(sourceFamily).GroupsPath())
	if err != nil {
		return 0, 0, err
	}
	entry, groupIndex, keyIndex, err := providerMoveSource(sourceFamily, index, isConnection, source)
	if err != nil {
		return 0, 0, err
	}
	converted, err := convert(entry)
	if err != nil {
		return 0, 0, err
	}
	target, err := c.storedKeyGroups(ctx, ConfigKeyFamily(targetFamily).GroupsPath())
	if err != nil {
		return 0, 0, err
	}
	start, err := providerFamilySize(targetFamily, target)
	if err != nil {
		return 0, 0, err
	}
	var added []map[string]any
	count := len(converted.Keys)
	switch {
	case converted.Compatibility != nil:
		count = 1
		for _, group := range target {
			name, _ := group["name"].(string)
			if strings.EqualFold(strings.TrimSpace(name), strings.TrimSpace(converted.Compatibility.Name)) {
				return 0, 0, ErrProviderDestinationConflict
			}
		}
		added, err = openAICompatibilityGroups([]OpenAICompatibility{*converted.Compatibility})
	case converted.Group != nil:
		count = len(converted.Group.RawKeys)
		targetFam := ConfigKeyFamily(targetFamily)
		existingKeys, decodeErr := decodeFlattenedStoredKeys(flattenKeyGroups(target))
		if decodeErr != nil {
			return 0, 0, decodeErr
		}
		for _, rawKey := range converted.Group.RawKeys {
			candidate, effErr := EffectiveConfigAPIKeyFromRaw(converted.Group.RawGroup, rawKey)
			if effErr != nil {
				return 0, 0, effErr
			}
			for _, existing := range existingKeys {
				if ConfigKeysCollide(targetFam, existing, candidate) {
					return 0, 0, ErrProviderDestinationConflict
				}
			}
		}
		destGroup := converted.Group.ToMap()
		destGroup["name"] = uniqueGroupName(target, targetFamily, stringField(destGroup["name"]))
		added = []map[string]any{destGroup}
	default:
		targetFam := ConfigKeyFamily(targetFamily)
		existingKeys, decodeErr := decodeFlattenedStoredKeys(flattenKeyGroups(target))
		if decodeErr != nil {
			return 0, 0, decodeErr
		}
		for _, key := range converted.Keys {
			for _, existing := range existingKeys {
				if ConfigKeysCollide(targetFam, existing, key) {
					return 0, 0, ErrProviderDestinationConflict
				}
			}
		}
		added, err = regroupConfigKeys(targetFamily, converted.Keys)
		// Generated group names must not collide with operator-owned groups.
		names := map[string]bool{}
		for _, group := range target {
			name, _ := group["name"].(string)
			names[name] = true
		}
		for _, group := range added {
			for n := 1; ; n++ {
				name := fmt.Sprintf("%s-%d", targetFamily, n)
				if !names[name] {
					group["name"] = name
					names[name] = true
					break
				}
			}
		}
	}
	if err != nil {
		return 0, 0, err
	}
	if keyIndex >= 0 {
		keys := source[groupIndex]["keys"].([]any)
		keys = slices.Delete(slices.Clone(keys), keyIndex, keyIndex+1)
		if len(keys) > 0 {
			source[groupIndex]["keys"] = keys
		} else {
			source = slices.Delete(source, groupIndex, groupIndex+1)
		}
	} else {
		source = slices.Delete(source, groupIndex, groupIndex+1)
	}
	if source == nil {
		source = []map[string]any{}
	}
	changes := []ConfigChange{
		{Path: ConfigKeyFamily(sourceFamily).GroupsPath(), Value: stripAuthIndexesFromGroups(source)},
		{Path: ConfigKeyFamily(targetFamily).GroupsPath(), Value: stripAuthIndexesFromGroups(append(target, added...))},
	}
	merge := map[string]any{}
	for _, change := range changes {
		setAt(merge, change.Path, change.Value)
	}
	data, err := json.Marshal(merge)
	if err != nil {
		return 0, 0, err
	}
	version := storedConfigVersion(stored)
	for _, fn := range beforePatch {
		if fn != nil {
			if err := fn(version, entry, converted); err != nil {
				return 0, 0, err
			}
		}
	}
	_, err = c.writeConfigAt(ctx, http.MethodPatch, "/config", data, "application/json", &version)
	if err != nil {
		scrubWriteRejection(err, stored, changes)
	}
	return start, count, err
}

func providerFamilySize(family string, groups []map[string]any) (int, error) {
	if family == "openai-compatibility" {
		entries, err := editableOpenAICompatibilityFromGroups(groups)
		return len(entries), err
	}
	entries, err := editableConfigAPIKeysFromGroups(ConfigKeyFamily(family), groups)
	return len(entries), err
}

// providerMoveSource resolves the source group or flattened key entry directly
// from CPA's v8 stored groups while rejecting ambiguous duplicate identities.
func providerMoveSource(family string, index int, isConnection bool, groups []map[string]any) (ProviderFamilyEntry, int, int, error) {
	var entry ProviderFamilyEntry
	if family == "openai-compatibility" {
		compat, err := editableOpenAICompatibilityFromGroups(groups)
		if err != nil {
			return entry, 0, 0, err
		}
		if index < 0 || index >= len(compat) {
			return entry, 0, 0, ErrProviderNotFound
		}
		groupPos := compat[index].storedGroupIndexPlus1 - 1
		if groupPos < 0 || groupPos >= len(groups) {
			return entry, 0, 0, ErrProviderSourceConflict
		}
		name, _ := groups[groupPos]["name"].(string)
		for otherIndex, group := range groups {
			otherName, _ := group["name"].(string)
			if otherIndex != groupPos && strings.EqualFold(strings.TrimSpace(otherName), strings.TrimSpace(name)) {
				return entry, 0, 0, ErrProviderSourceConflict
			}
		}
		provider := compat[index]
		entry.Compatibility = &provider
		return entry, groupPos, -1, nil
	}
	entries, beforeSnapshot, err := splitStoredKeyGroups(ConfigKeyFamily(family), groups)
	if err != nil {
		return entry, 0, 0, err
	}
	if index < 0 || index >= len(entries) {
		return entry, 0, 0, ErrProviderNotFound
	}
	if isConnection {
		start, end, complete := ConfigKeyGroupSpan(entries, index)
		if start != index || !complete {
			return entry, 0, 0, ErrProviderSourceConflict
		}
		groupPos := entries[start].origin.index
		nextGroups := slices.Delete(slices.Clone(groups), groupPos, groupPos+1)
		if err := verifyGroupMutationProjection(ConfigKeyFamily(family), entries, beforeSnapshot, start, end, groupPos, nextGroups, 0); err != nil {
			return entry, 0, 0, err
		}
		storedGroup := StoredConfigKeyGroupFromMap(groups[groupPos])
		entry.Keys = entries[start:end]
		entry.OtherKeys = append(slices.Clone(entries[:start]), entries[end:]...)
		entry.Group = &storedGroup
		return entry, groupPos, -1, nil
	}
	stored := flattenKeyGroups(groups)
	target := entries[index]
	if target.origin == nil || !target.origin.hasIndex || target.groupKeyIndexPlus1 <= 0 {
		return entry, 0, 0, ErrProviderSourceConflict
	}
	sourceFam := ConfigKeyFamily(family)
	if HasHiddenDuplicateTwin(sourceFam, target) {
		return entry, 0, 0, ErrProviderHiddenDuplicateConflict
	}
	targetGroupIdx := target.origin.index
	targetKeyIdx := target.groupKeyIndexPlus1 - 1
	// Removing an indistinguishable duplicate key would shift or activate its
	// twin, invalidating positional metadata overlays.
	for _, other := range stored {
		if other.groupIndex == targetGroupIdx && other.keyIndex == targetKeyIdx {
			continue
		}
		otherKey, err := decodeStoredKeyFields(other.fields)
		if err != nil {
			return entry, 0, 0, err
		}
		if ConfigKeysCollide(sourceFam, otherKey, target) {
			return entry, 0, 0, ErrProviderSourceConflict
		}
	}
	entry.Keys = []ConfigAPIKey{target}
	entry.OtherKeys = append(slices.Clone(entries[:index]), entries[index+1:]...)
	return entry, targetGroupIdx, targetKeyIdx, nil
}

func decodeFlattenedStoredKeys(stored []storedKey) ([]ConfigAPIKey, error) {
	out := make([]ConfigAPIKey, 0, len(stored))
	for _, item := range stored {
		decoded, err := decodeStoredKeyFields(item.fields)
		if err != nil {
			return nil, err
		}
		out = append(out, decoded)
	}
	return out, nil
}
