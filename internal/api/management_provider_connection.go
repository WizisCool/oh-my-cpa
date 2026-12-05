package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strconv"
	"strings"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
)

func providerConnectionError(err error) error {
	switch {
	case errors.Is(err, management.ErrProviderNotFound):
		return newProviderWriteError(http.StatusNotFound, err.Error())
	case errors.Is(err, management.ErrProviderSourceConflict):
		return newProviderWriteErrorWithCode(http.StatusConflict, "the full provider group could not be matched to its stored keys", providerStaleIdentityCode)
	default:
		return err
	}
}

func (h *Handler) mutateConfigKeyConnection(ctx context.Context, client *management.Client, spec providerConfigFamilySpec, index int,
	mutate func([]management.ConfigAPIKey, []management.ConfigAPIKey) ([]management.ConfigAPIKey, error), afterUpdate func(context.Context) error) error {
	return gatedProviderListWrite(h, ctx,
		func(context.Context) (struct{}, error) { return struct{}{}, nil },
		func(ctx context.Context, _ struct{}) error {
			return providerConnectionError(client.MutateConfigKeyGroup(ctx, spec.Family, index, mutate))
		},
		func(*struct{}) error { return nil },
		func(ctx context.Context, _ struct{}) error {
			if afterUpdate != nil {
				return afterUpdate(ctx)
			}
			return nil
		})
}

func verifyProviderConnectionKeys(group []management.ConfigAPIKey, expected []string) error {
	if len(expected) == 0 {
		return nil
	}
	if len(group) == len(expected) {
		matched := true
		for index, key := range group {
			matched = matched && key.AuthIndex == expected[index]
		}
		if matched {
			return nil
		}
	}
	return newProviderWriteErrorWithCode(http.StatusConflict, "the provider's credentials changed; reload the provider", providerStaleIdentityCode)
}

func (h *Handler) updateConfigKeyConnection(ctx context.Context, client *management.Client, spec providerConfigFamilySpec, index int,
	req SaveProviderRequest, meta providerMetadataEdit, models []editedProviderModel, policy providerPolicyEdit) ([]string, error) {
	var ids []string
	var oldSize int
	var sources map[int]int
	err := h.mutateConfigKeyConnection(ctx, client, spec, index, func(group, others []management.ConfigAPIKey) ([]management.ConfigAPIKey, error) {
		if err := (patchProviderStatusRequest{ExpectedAuthIndex: req.ExpectedAuthIndex}).verifyAuthIndex(group[0].AuthIndex); err != nil {
			return nil, err
		}
		if err := verifyProviderConnectionKeys(group, req.ExpectedAuthIndexes); err != nil {
			return nil, err
		}
		entries, positions, err := editedConfigKeyConnection(req, group, models, policy)
		if err != nil {
			return nil, err
		}
		if err := verifyConfigProviderKeys(others, entries, -1); err != nil {
			return nil, err
		}
		oldSize, sources = len(group), positions
		for position := range entries {
			ids = append(ids, fmt.Sprintf("%s%d", spec.IDPrefix, index+position))
		}
		return entries, nil
	}, func(ctx context.Context) error {
		applied := len(ids)
		// CPA can drop a key from its runtime list. Shift the positional overlays
		// by what it actually applied, not by what was submitted.
		if entries, err := client.EditableConfigAPIKeys(ctx, spec.Family); err == nil {
			if start, end, complete := management.ConfigKeyGroupSpan(entries, index); complete && start == index {
				applied = end - start
			}
		}
		if applied < len(ids) {
			ids = ids[:applied]
		}
		return h.rekeyProviderConnectionMetadata(ctx, spec.IDPrefix, index, oldSize, ids, sources, meta)
	})
	return ids, err
}

func editedConfigKeyConnection(req SaveProviderRequest, group []management.ConfigAPIKey, models []editedProviderModel, policy providerPolicyEdit) ([]management.ConfigAPIKey, map[int]int, error) {
	base, err := group[0].NewGroupKey()
	if err != nil {
		return nil, nil, err
	}
	mergedModels, err := mergeModelEdits(base.Models, models)
	if err != nil {
		return nil, nil, err
	}
	defaults, err := editConfigProviderKey(req, base, SaveProviderKeyEntry{ProxyURL: base.ProxyURL}, "", mergedModels, policy)
	if err != nil {
		return nil, nil, err
	}

	submitted := req.Keys
	if len(submitted) == 0 {
		// A metadata or settings-only save leaves the full credential list alone.
		for index, key := range group {
			submitted = append(submitted, SaveProviderKeyEntry{SourceIndex: &index, ProxyURL: key.ProxyURL, Weight: key.Weight})
		}
		submitted[0].APIKey = req.APIKey
	}
	allDisabled := true
	for _, key := range group {
		allDisabled = allDisabled && management.IsExcludedAll(key.ExcludedModels)
	}
	entries := make([]management.ConfigAPIKey, 0, len(submitted))
	positions := make(map[int]int, len(group))
	seen := make(map[string]bool, len(submitted))
	for position, item := range submitted {
		original := base
		source := -1
		key := strings.TrimSpace(item.APIKey)
		if item.SourceIndex != nil {
			source = *item.SourceIndex
			if source < 0 || source >= len(group) {
				return nil, nil, newProviderWriteErrorWithCode(http.StatusConflict, "the source key changed; reload the provider", providerStaleIdentityCode)
			}
		} else if len(group) == 1 && position == 0 {
			source = 0
		} else if key != "" {
			for index, stored := range group {
				if key == stored.APIKey {
					source = index
					break
				}
			}
		}
		if source >= 0 {
			if _, duplicate := positions[source]; duplicate {
				return nil, nil, newProviderWriteErrorWithCode(http.StatusBadRequest, "duplicate source keys are not allowed", providerDuplicateKeyCode)
			}
			original = group[source]
			positions[source] = len(entries)
		}
		if key == "" {
			key = original.APIKey
		}
		if key == "" {
			continue
		}
		if seen[key] {
			return nil, nil, newProviderWriteErrorWithCode(http.StatusBadRequest, "duplicate API keys are not allowed", providerDuplicateKeyCode)
		}
		seen[key] = true
		keyReq := req
		if source >= 0 && req.Disabled == allDisabled {
			keyReq.Disabled = management.IsExcludedAll(original.ExcludedModels)
		}
		entry, err := editConfigProviderKey(keyReq, original, item, key, mergedModels, policy)
		if err != nil {
			return nil, nil, err
		}
		if err := original.KeepGroupKeyOverrides(&entry); err != nil {
			return nil, nil, err
		}
		entries = append(entries, entry)
	}
	if len(entries) == 0 {
		return nil, nil, newProviderWriteErrorWithCode(http.StatusBadRequest, "an API key is required", providerKeyRequiredCode)
	}
	if err := management.SetConfigKeyGroupDefaults(entries, defaults); err != nil {
		return nil, nil, err
	}
	return entries, positions, nil
}

func (h *Handler) deleteConfigKeyConnection(ctx context.Context, client *management.Client, spec providerConfigFamilySpec, index int, id, expectedAuthIndex string, expectedAuthIndexes []string, audit providerAudit) (map[string]any, error) {
	if err := audit("provider.delete", "provider", id, "attempt", nil); err != nil {
		return nil, newProviderWriteError(http.StatusInternalServerError, "audit failure; provider deletion aborted")
	}
	var count int
	err := h.mutateConfigKeyConnection(ctx, client, spec, index, func(group, _ []management.ConfigAPIKey) ([]management.ConfigAPIKey, error) {
		if err := (patchProviderStatusRequest{ExpectedAuthIndex: expectedAuthIndex}).verifyAuthIndex(group[0].AuthIndex); err != nil {
			return nil, err
		}
		if len(expectedAuthIndexes) > 0 && !reflect.DeepEqual(connectionAuthIndexes(group), expectedAuthIndexes) {
			return nil, newProviderWriteErrorWithCode(http.StatusConflict, "the connection's credentials changed; reload the provider", providerStaleIdentityCode)
		}
		if err := h.snapshotProvidersBeforeDelete(ctx, client); err != nil {
			return nil, err
		}
		count = len(group)
		return nil, nil
	}, func(ctx context.Context) error {
		return h.rekeyProviderConnectionMetadata(ctx, spec.IDPrefix, index, count, nil, nil, providerMetadataEdit{})
	})
	if err != nil {
		h.notifyPricingAfterPartialCommit(err)
		_ = audit("provider.delete", "provider", id, "failure", map[string]any{"error": err.Error()})
		return nil, err
	}
	_ = audit("provider.delete", "provider", id, "success", nil)
	if h.pricing != nil {
		h.pricing.NotifyModelsChanged()
	}
	ids := make([]string, count)
	for offset := range ids {
		ids[offset] = fmt.Sprintf("%s%d", spec.IDPrefix, index+offset)
	}
	return map[string]any{"status": "ok", "deleted": id, "ids": ids}, nil
}

func connectionAuthIndexes(group []management.ConfigAPIKey) []string {
	indexes := make([]string, 0, len(group))
	for _, key := range group {
		if key.AuthIndex != "" {
			indexes = append(indexes, key.AuthIndex)
		}
	}
	return indexes
}

func (h *Handler) rekeyProviderConnectionMetadata(ctx context.Context, prefix string, start, oldSize int, ids []string, sources map[int]int, edit providerMetadataEdit) error {
	anchor := fmt.Sprintf("%s%d", prefix, start)
	remap := func(index int) (int, bool) {
		switch {
		case index < start:
			return index, true
		case index >= start+oldSize:
			return index + len(ids) - oldSize, true
		default:
			position, keep := sources[index-start]
			return start + position, keep
		}
	}
	documents := make(map[string]string, len(positionalProviderOverlays))
	for _, preference := range positionalProviderOverlays {
		values, err := h.loadStringPreference(ctx, preference)
		if err != nil {
			return err
		}
		keyPrefix := overlayKeyPrefix[preference]
		shifted := remapProviderPositions(values, keyPrefix+prefix, overlayRemap(preference, start, oldSize, len(ids), remap))
		if len(ids) != 0 && preference != repository.PreferenceRoutingCardOrder && preference != repository.PreferenceDashboardProviderOrder {
			value := edit.value(preference, values[keyPrefix+anchor])
			for _, id := range ids {
				if value == "" {
					delete(shifted, keyPrefix+id)
				} else {
					shifted[keyPrefix+id] = value
				}
			}
		}
		data, err := json.Marshal(shifted)
		if err != nil {
			return err
		}
		documents[preference] = string(data)
	}
	return h.repo.PutProviderPreferencesAfterRemap(ctx, documents, prefix, remap)
}

func overlayRemap(preference string, start, oldSize, newSize int, remap func(int) (int, bool)) func(int) (int, bool) {
	if preference != repository.PreferenceRoutingCardOrder && preference != repository.PreferenceDashboardProviderOrder {
		return remap
	}
	// These documents carry the connection's card, not its credentials: the card
	// stays on the anchor position while the keys inside it reorder.
	return func(index int) (int, bool) {
		switch {
		case index < start:
			return index, true
		case index >= start+oldSize:
			return index + newSize - oldSize, true
		default:
			return index, index == start
		}
	}
}

func remapProviderPositions(values map[string]string, prefix string, remap func(int) (int, bool)) map[string]string {
	shifted := make(map[string]string, len(values))
	for id, value := range values {
		if position, err := strconv.Atoi(strings.TrimPrefix(id, prefix)); strings.HasPrefix(id, prefix) && err == nil {
			if next, keep := remap(position); keep {
				shifted[fmt.Sprintf("%s%d", prefix, next)] = value
			}
		} else {
			shifted[id] = value
		}
	}
	return shifted
}
