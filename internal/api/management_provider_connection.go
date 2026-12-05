package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
)

type pendingConnectionRemap struct {
	spec         providerConfigFamilySpec
	index        int
	oldSize      int
	expectedKeys []string
	positions    map[int]int
	edit         providerMetadataEdit
}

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

// verifyConnectionMembership is the single identity-precondition check shared
// by connection-mode updates, deletes, family moves, status toggles, and renames.
//
// actualAuthIndexes carries one entry per stored credential in group order,
// preserving empty entries. Whenever requireFullList is true or the caller
// supplied expectedAuthIndexes, every stored credential must have a non-empty
// runtime auth_index matching expectedAuthIndexes in order; an unindexed stored
// key is never skipped, so an unconfirmed credential cannot be mutated or
// deleted silently.
func verifyConnectionMembership(actualAuthIndexes []string, expectedAuthIndex string, expectedAuthIndexes []string, requireFullList bool) error {
	stale := func() error {
		return newProviderWriteErrorWithCode(
			http.StatusConflict,
			"the connection's credentials changed; reload the provider",
			providerStaleIdentityCode,
		)
	}
	if expected := strings.TrimSpace(expectedAuthIndex); expected != "" {
		if len(actualAuthIndexes) == 0 || strings.TrimSpace(actualAuthIndexes[0]) != expected {
			return stale()
		}
	}
	if !requireFullList && len(expectedAuthIndexes) == 0 {
		return nil
	}
	if len(expectedAuthIndexes) == 0 || len(actualAuthIndexes) != len(expectedAuthIndexes) {
		return stale()
	}
	for i, actual := range actualAuthIndexes {
		actualTrimmed := strings.TrimSpace(actual)
		expectedTrimmed := strings.TrimSpace(expectedAuthIndexes[i])
		if actualTrimmed == "" || expectedTrimmed == "" || actualTrimmed != expectedTrimmed {
			return stale()
		}
	}
	return nil
}

func configKeysAuthIndexes(keys []management.ConfigAPIKey) []string {
	indexes := make([]string, len(keys))
	for i, key := range keys {
		indexes[i] = strings.TrimSpace(key.AuthIndex)
	}
	return indexes
}

func openAICompatAuthIndexes(entry management.OpenAICompatibility) []string {
	indexes := make([]string, 0, len(entry.APIKeyEntries)+len(entry.LegacyAPIKeys))
	for _, key := range entry.APIKeyEntries {
		indexes = append(indexes, strings.TrimSpace(key.AuthIndex))
	}
	for range entry.LegacyAPIKeys {
		indexes = append(indexes, "")
	}
	return indexes
}

func (h *Handler) mutateConfigKeyConnection(
	ctx context.Context,
	client *management.Client,
	spec providerConfigFamilySpec,
	index int,
	mutate func([]management.ConfigAPIKey, management.StoredConfigKeyGroup, []management.ConfigAPIKey) (*management.StoredConfigKeyGroup, error),
	afterUpdate func(context.Context) error,
) error {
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

func (h *Handler) updateConfigKeyConnection(
	ctx context.Context,
	client *management.Client,
	spec providerConfigFamilySpec,
	index int,
	req SaveProviderRequest,
	meta providerMetadataEdit,
	models []editedProviderModel,
	policy providerPolicyEdit,
) ([]string, error) {
	var ids []string
	var expectedEntries []management.ConfigAPIKey
	var expectedKeys []string
	var oldSize int
	var positions map[int]int

	err := h.mutateConfigKeyConnection(ctx, client, spec, index, func(liveGroup []management.ConfigAPIKey, storedGroup management.StoredConfigKeyGroup, others []management.ConfigAPIKey) (*management.StoredConfigKeyGroup, error) {
		actualAuthIndexes := configKeysAuthIndexes(liveGroup)
		if err := verifyConnectionMembership(actualAuthIndexes, req.ExpectedAuthIndex, req.ExpectedAuthIndexes, false); err != nil {
			return nil, err
		}
		nextGroup, builtEntries, builtPositions, requiresConfirmation, err := editStoredConfigKeyGroup(string(spec.Family), req, liveGroup, storedGroup, models, policy)
		if err != nil {
			return nil, err
		}
		if requiresConfirmation {
			if err := verifyConnectionMembership(actualAuthIndexes, req.ExpectedAuthIndex, req.ExpectedAuthIndexes, true); err != nil {
				return nil, err
			}
		}
		if err := verifyConfigProviderKeys(others, builtEntries, -1); err != nil {
			return nil, err
		}
		oldSize = len(liveGroup)
		expectedEntries = builtEntries
		positions = builtPositions
		expectedKeys = make([]string, len(builtEntries))
		ids = make([]string, len(builtEntries))
		for pos, entry := range builtEntries {
			expectedKeys[pos] = strings.TrimSpace(entry.APIKey)
			ids[pos] = fmt.Sprintf("%s%d", spec.IDPrefix, index+pos)
		}
		return &nextGroup, nil
	}, func(ctx context.Context) error {
		if err := verifyVertexConnectionSettings(ctx, client, spec.Family, index, expectedEntries, false); err != nil {
			return err
		}
		applied, isReadErr, matched := verifyConnectionReadback(ctx, client, spec, index, expectedKeys)
		if !matched && isReadErr {
			applied, isReadErr, matched = verifyConnectionReadback(ctx, client, spec, index, expectedKeys)
		}
		if !matched {
			if isReadErr {
				h.recordPendingConnectionRemap(pendingConnectionRemap{
					spec:         spec,
					index:        index,
					oldSize:      oldSize,
					expectedKeys: expectedKeys,
					positions:    positions,
					edit:         meta,
				})
			}
			return newProviderWriteErrorWithCode(http.StatusBadGateway, "the saved connection could not be matched to the credentials CPA reports; reload before retrying", providerMetadataUnverifiedCode)
		}
		ids = make([]string, len(applied))
		for pos := range ids {
			ids[pos] = fmt.Sprintf("%s%d", spec.IDPrefix, index+pos)
		}
		sources := composeSourceMoves(positions, invertIndexMap(applied))
		return h.rekeyProviderConnectionMetadata(ctx, spec.IDPrefix, index, oldSize, ids, sources, meta)
	})
	return ids, err
}

func (h *Handler) deleteConfigKeyConnection(
	ctx context.Context,
	client *management.Client,
	spec providerConfigFamilySpec,
	index int,
	id, expectedAuthIndex string,
	expectedAuthIndexes []string,
	audit providerAudit,
) (map[string]any, error) {
	if err := audit("provider.delete", "provider", id, "attempt", nil); err != nil {
		return nil, newProviderWriteError(http.StatusInternalServerError, "audit failure; provider deletion aborted")
	}
	var count int
	err := h.mutateConfigKeyConnection(ctx, client, spec, index, func(liveGroup []management.ConfigAPIKey, _ management.StoredConfigKeyGroup, _ []management.ConfigAPIKey) (*management.StoredConfigKeyGroup, error) {
		if err := verifyConnectionMembership(configKeysAuthIndexes(liveGroup), expectedAuthIndex, expectedAuthIndexes, true); err != nil {
			return nil, err
		}
		if err := h.snapshotProvidersBeforeDelete(ctx, client); err != nil {
			return nil, err
		}
		count = len(liveGroup)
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

// verifyConnectionReadback reads the family back from CPA after a committed
// group edit and verifies that the complete group anchored at index matches the
// exact API keys written, returning appliedOffset -> submittedIndex.
func verifyConnectionReadback(
	ctx context.Context,
	client *management.Client,
	spec providerConfigFamilySpec,
	index int,
	expectedKeys []string,
) (applied map[int]int, isReadErr bool, matched bool) {
	stored, err := client.EditableConfigAPIKeys(ctx, spec.Family)
	if err != nil {
		return nil, true, false
	}
	start, end, complete := management.ConfigKeyGroupSpan(stored, index)
	if !complete || start != index || end-start != len(expectedKeys) {
		return nil, false, false
	}
	used := make([]bool, len(expectedKeys))
	applied = make(map[int]int, len(expectedKeys))
	for pos := start; pos < end; pos++ {
		apiKey := strings.TrimSpace(stored[pos].APIKey)
		found := -1
		for candidate, wantKey := range expectedKeys {
			if !used[candidate] && wantKey == apiKey {
				found = candidate
				used[candidate] = true
				break
			}
		}
		if found < 0 {
			return nil, false, false
		}
		applied[pos-start] = found
	}
	return applied, false, true
}

func (h *Handler) recordPendingConnectionRemap(remap pendingConnectionRemap) {
	h.pendingRemapMu.Lock()
	h.pendingRemaps = append(h.pendingRemaps, remap)
	h.pendingRemapMu.Unlock()
}

func (h *Handler) hasPendingConnectionRemaps() bool {
	h.pendingRemapMu.Lock()
	has := len(h.pendingRemaps) > 0
	h.pendingRemapMu.Unlock()
	return has
}

// tryReconcilePendingConnectionRemaps retries any pending metadata remap once
// CPA is readable again, serialized under the provider write gate without
// blocking a caller that already holds the gate.
func (h *Handler) tryReconcilePendingConnectionRemaps(ctx context.Context, client *management.Client) {
	if client == nil || !h.hasPendingConnectionRemaps() {
		return
	}
	if !h.providerWrites.tryAcquire() {
		return
	}
	defer h.providerWrites.release()
	h.reconcilePendingConnectionRemapsWithClient(ctx, client)
}

func (h *Handler) reconcilePendingConnectionRemapsLocked(ctx context.Context) {
	if !h.hasPendingConnectionRemaps() {
		return
	}
	client, err := h.capabilityClient(ctx)
	if err != nil || client == nil {
		return
	}
	h.reconcilePendingConnectionRemapsWithClient(ctx, client)
}

func (h *Handler) reconcilePendingConnectionRemapsWithClient(ctx context.Context, client *management.Client) {
	h.pendingRemapMu.Lock()
	if len(h.pendingRemaps) == 0 {
		h.pendingRemapMu.Unlock()
		return
	}
	queue := append([]pendingConnectionRemap(nil), h.pendingRemaps...)
	h.pendingRemapMu.Unlock()

	var remaining []pendingConnectionRemap
	appliedAny := false
	for idx, item := range queue {
		applied, isReadErr, matched := verifyConnectionReadback(ctx, client, item.spec, item.index, item.expectedKeys)
		if isReadErr {
			remaining = append(remaining, queue[idx:]...)
			break
		}
		if !matched {
			// CPA is readable and no longer holds this unverified write; drop
			// the pending remap instead of guessing positions.
			continue
		}
		ids := make([]string, len(applied))
		for pos := range ids {
			ids[pos] = fmt.Sprintf("%s%d", item.spec.IDPrefix, item.index+pos)
		}
		sources := composeSourceMoves(item.positions, invertIndexMap(applied))
		overlayCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), providerMetadataWriteTimeout)
		err := h.rekeyProviderConnectionMetadata(overlayCtx, item.spec.IDPrefix, item.index, item.oldSize, ids, sources, item.edit)
		cancel()
		if err != nil {
			remaining = append(remaining, queue[idx:]...)
			break
		}
		appliedAny = true
	}

	h.pendingRemapMu.Lock()
	// Preserve any remaps recorded while we were reconciling (none can be
	// recorded under providerWrites, so queue was the complete prefix).
	if len(h.pendingRemaps) > len(queue) {
		remaining = append(remaining, h.pendingRemaps[len(queue):]...)
	}
	h.pendingRemaps = remaining
	h.pendingRemapMu.Unlock()

	if appliedAny {
		h.providerKeyMasks.invalidate()
		h.identityArchive.reset()
		h.invalidateCoordinator("management-providers", "management-providers-sanitized", "management-routing", "management-config", stateScopeIdentityDirectory)
	}
}

func composeSourceMoves(oldToSubmitted, submittedToApplied map[int]int) map[int]int {
	moves := make(map[int]int, len(oldToSubmitted))
	for old, submitted := range oldToSubmitted {
		if applied, kept := submittedToApplied[submitted]; kept {
			moves[old] = applied
		}
	}
	return moves
}

func invertIndexMap(m map[int]int) map[int]int {
	inv := make(map[int]int, len(m))
	for k, v := range m {
		inv[v] = k
	}
	return inv
}

// buildNewConfigKeyGroup constructs one CPA v8 configuration group for a new
// native provider connection, keeping shared settings on the group and per-key
// credentials, proxies, weights, pool overrides, and key-only behaviour on each
// key entry.
func buildNewConfigKeyGroup(
	family string,
	req SaveProviderRequest,
	models []editedProviderModel,
	policy providerPolicyEdit,
) (management.StoredConfigKeyGroup, []management.ConfigAPIKey, error) {
	rawGroup := map[string]any{}
	baseURL := strings.TrimSpace(req.BaseURL)
	if baseURL != "" {
		rawGroup["base-url"] = baseURL
	}
	if prefix := strings.TrimSpace(req.Prefix); prefix != "" {
		rawGroup["prefix"] = prefix
	}
	if req.Priority != nil {
		rawGroup["priority"] = *req.Priority
	}
	if len(req.Headers) > 0 {
		rawGroup["headers"] = req.Headers
	}
	mergedModels := withoutImageFlag(newProviderModels(models))
	if len(mergedModels) > 0 {
		wireModels, err := management.WireValue(mergedModels)
		if err != nil {
			return management.StoredConfigKeyGroup{}, nil, err
		}
		rawGroup["models"] = wireModels
	}
	if err := applyRawGroupPolicy(rawGroup, policy, req.DisableCooling); err != nil {
		return management.StoredConfigKeyGroup{}, nil, err
	}
	if err := applyRawConnectionPoolEdit(rawGroup, req.ConnectionPool); err != nil {
		return management.StoredConfigKeyGroup{}, nil, err
	}
	if req.Disabled {
		rawGroup["excluded-models"] = []any{management.ExcludedAllPattern}
	}

	submitted := req.Keys
	if len(submitted) == 0 {
		submitted = []SaveProviderKeyEntry{{APIKey: req.APIKey}}
	}
	rawKeys := make([]map[string]any, 0, len(submitted))
	effectiveEntries := make([]management.ConfigAPIKey, 0, len(submitted))
	seen := make(map[string]bool, len(submitted))
	for pos, item := range submitted {
		apiKey := strings.TrimSpace(item.APIKey)
		if pos == 0 && apiKey == "" {
			apiKey = strings.TrimSpace(req.APIKey)
		}
		if apiKey == "" {
			continue
		}
		if seen[apiKey] {
			return management.StoredConfigKeyGroup{}, nil, newProviderWriteErrorWithCode(http.StatusBadRequest, "duplicate API keys are not allowed", providerDuplicateKeyCode)
		}
		seen[apiKey] = true

		rawKey := map[string]any{"api-key": apiKey}
		updateRawKeyProxyURL(rawKey, "", item.ProxyURL, true)
		if item.Weight != nil {
			rawKey["weight"] = *item.Weight
		}
		if err := applyRawConnectionPoolEdit(rawKey, item.ConnectionPool); err != nil {
			return management.StoredConfigKeyGroup{}, nil, err
		}
		applyRawKeyBehavior(rawKey, policy)
		rawKeys = append(rawKeys, rawKey)

		effective, err := effectiveConfigAPIKeyFromRaw(rawGroup, rawKey)
		if err != nil {
			return management.StoredConfigKeyGroup{}, nil, err
		}
		effectiveEntries = append(effectiveEntries, effective)
	}
	if len(rawKeys) == 0 {
		return management.StoredConfigKeyGroup{}, nil, newProviderWriteErrorWithCode(http.StatusBadRequest, "an API key is required", providerKeyRequiredCode)
	}
	_ = family
	return management.StoredConfigKeyGroup{RawGroup: rawGroup, RawKeys: rawKeys}, effectiveEntries, nil
}

// editStoredConfigKeyGroup mutates an existing CPA v8 configuration group in
// place. Group-level fields update only RawGroup; retained keys start from a
// deep clone of their stored raw key object so unedited per-key overrides and
// unknown fields survive verbatim; newly added keys start from an empty key
// object so they inherit group defaults cleanly.
func editStoredConfigKeyGroup(
	family string,
	req SaveProviderRequest,
	liveGroup []management.ConfigAPIKey,
	storedGroup management.StoredConfigKeyGroup,
	models []editedProviderModel,
	policy providerPolicyEdit,
) (management.StoredConfigKeyGroup, []management.ConfigAPIKey, map[int]int, bool, error) {
	rawGroup := management.DeepCloneJSONMap(storedGroup.RawGroup)
	if rawGroup == nil {
		rawGroup = map[string]any{}
	}

	// Preserve an implicit family default endpoint when the stored group had no
	// explicit base-url and the form sent back the runtime default unchanged.
	storedBaseURL, _ := rawGroup["base-url"].(string)
	nextBaseURL := strings.TrimSpace(req.BaseURL)
	if strings.TrimSpace(storedBaseURL) == "" && len(liveGroup) > 0 &&
		strings.TrimSpace(liveGroup[0].SubmittedBaseURL(nextBaseURL)) == "" {
		nextBaseURL = ""
	}
	if nextBaseURL == "" {
		delete(rawGroup, "base-url")
	} else {
		rawGroup["base-url"] = nextBaseURL
	}

	if prefix := strings.TrimSpace(req.Prefix); prefix == "" {
		delete(rawGroup, "prefix")
	} else {
		rawGroup["prefix"] = prefix
	}
	if req.Priority == nil {
		delete(rawGroup, "priority")
	} else {
		rawGroup["priority"] = *req.Priority
	}
	// Omitting headers (nil) preserves stored group headers; an explicit empty
	// object ({}) clears them.
	if req.Headers != nil {
		if len(req.Headers) == 0 {
			delete(rawGroup, "headers")
		} else {
			rawGroup["headers"] = req.Headers
		}
	}

	storedGroupModels, err := decodeRawModelAliases(rawGroup["models"])
	if err != nil {
		return management.StoredConfigKeyGroup{}, nil, nil, false, err
	}
	mergedModels, err := mergeModelEdits(storedGroupModels, models)
	if err != nil {
		return management.StoredConfigKeyGroup{}, nil, nil, false, err
	}
	mergedModels = withoutImageFlag(mergedModels)
	if len(mergedModels) == 0 {
		delete(rawGroup, "models")
	} else {
		wireModels, err := management.WireValue(mergedModels)
		if err != nil {
			return management.StoredConfigKeyGroup{}, nil, nil, false, err
		}
		rawGroup["models"] = wireModels
	}

	if err := applyRawGroupPolicy(rawGroup, policy, req.DisableCooling); err != nil {
		return management.StoredConfigKeyGroup{}, nil, nil, false, err
	}
	if err := applyRawConnectionPoolEdit(rawGroup, req.ConnectionPool); err != nil {
		return management.StoredConfigKeyGroup{}, nil, nil, false, err
	}

	groupProxy, _ := rawGroup["proxy-url"].(string)
	allDisabled := len(liveGroup) > 0
	for _, key := range liveGroup {
		allDisabled = allDisabled && management.IsExcludedAll(key.ExcludedModels)
	}

	positions := make(map[int]int, len(liveGroup))
	rawKeys := make([]map[string]any, 0, max(len(req.Keys), len(liveGroup)))
	secretRotated := false

	if len(req.Keys) == 0 {
		// Metadata/settings-only save: retain every stored key verbatim.
		topAPIKey := strings.TrimSpace(req.APIKey)
		seen := make(map[string]bool, len(storedGroup.RawKeys))
		for i, storedKey := range storedGroup.RawKeys {
			cloned := management.DeepCloneJSONMap(storedKey)
			if i == 0 && topAPIKey != "" {
				if topAPIKey != strings.TrimSpace(liveGroup[0].APIKey) {
					secretRotated = true
				}
				cloned["api-key"] = topAPIKey
			}
			keyVal, _ := cloned["api-key"].(string)
			keyVal = strings.TrimSpace(keyVal)
			if seen[keyVal] {
				return management.StoredConfigKeyGroup{}, nil, nil, false, newProviderWriteErrorWithCode(http.StatusBadRequest, "duplicate API keys are not allowed", providerDuplicateKeyCode)
			}
			seen[keyVal] = true
			applyRawKeyBehavior(cloned, policy)
			positions[i] = len(rawKeys)
			rawKeys = append(rawKeys, cloned)
		}
	} else {
		seen := make(map[string]bool, len(req.Keys))
		for pos, item := range req.Keys {
			source := -1
			submittedKey := strings.TrimSpace(item.APIKey)
			if item.SourceIndex != nil {
				source = *item.SourceIndex
				if source < 0 || source >= len(liveGroup) {
					return management.StoredConfigKeyGroup{}, nil, nil, false, newProviderWriteErrorWithCode(http.StatusConflict, "the source key changed; reload the provider", providerStaleIdentityCode)
				}
			} else if submittedKey == "" && len(liveGroup) == 1 && pos == 0 {
				source = 0
			} else if submittedKey != "" {
				for idx, existing := range liveGroup {
					if strings.TrimSpace(existing.APIKey) == submittedKey {
						if _, alreadyUsed := positions[idx]; !alreadyUsed {
							source = idx
						}
						break
					}
				}
			}

			var rawKey map[string]any
			isNewKey := source < 0
			apiKey := submittedKey
			if !isNewKey {
				if _, duplicate := positions[source]; duplicate {
					return management.StoredConfigKeyGroup{}, nil, nil, false, newProviderWriteErrorWithCode(http.StatusBadRequest, "duplicate source keys are not allowed", providerDuplicateKeyCode)
				}
				if apiKey == "" {
					apiKey = strings.TrimSpace(liveGroup[source].APIKey)
				} else if apiKey != strings.TrimSpace(liveGroup[source].APIKey) {
					secretRotated = true
				}
				rawKey = management.DeepCloneJSONMap(storedGroup.RawKeys[source])
				if rawKey == nil {
					rawKey = map[string]any{}
				}
				positions[source] = len(rawKeys)
			} else {
				if apiKey == "" {
					continue
				}
				rawKey = map[string]any{}
				if len(storedGroup.RawKeys) > 0 {
					inheritRawKeyBehavior(rawKey, storedGroup.RawKeys[0])
				}
			}
			if apiKey == "" {
				continue
			}
			if seen[apiKey] {
				return management.StoredConfigKeyGroup{}, nil, nil, false, newProviderWriteErrorWithCode(http.StatusBadRequest, "duplicate API keys are not allowed", providerDuplicateKeyCode)
			}
			seen[apiKey] = true

			rawKey["api-key"] = apiKey
			updateRawKeyProxyURL(rawKey, groupProxy, item.ProxyURL, isNewKey)
			if item.Weight != nil {
				rawKey["weight"] = *item.Weight
			} else {
				delete(rawKey, "weight")
			}
			if err := applyRawConnectionPoolEdit(rawKey, item.ConnectionPool); err != nil {
				return management.StoredConfigKeyGroup{}, nil, nil, false, err
			}
			applyRawKeyBehavior(rawKey, policy)

			// A newly added key in an already-disabled group whose disabled state
			// was carried on individual keys rather than on the group inherits
			// disabled status without rewriting existing keys' exclusions.
			if isNewKey && req.Disabled && allDisabled && !rawGroupHasExcludedAll(rawGroup) {
				rawKey["excluded-models"] = []any{management.ExcludedAllPattern}
			}
			rawKeys = append(rawKeys, rawKey)
		}
	}

	if len(rawKeys) == 0 {
		return management.StoredConfigKeyGroup{}, nil, nil, false, newProviderWriteErrorWithCode(http.StatusBadRequest, "an API key is required", providerKeyRequiredCode)
	}

	nextGroup := management.StoredConfigKeyGroup{RawGroup: rawGroup, RawKeys: rawKeys}
	if req.Disabled != allDisabled {
		management.ApplyGroupDisabledState(&nextGroup, req.Disabled)
	}

	effectiveEntries := make([]management.ConfigAPIKey, 0, len(nextGroup.RawKeys))
	for _, rk := range nextGroup.RawKeys {
		effective, err := effectiveConfigAPIKeyFromRaw(nextGroup.RawGroup, rk)
		if err != nil {
			return management.StoredConfigKeyGroup{}, nil, nil, false, err
		}
		effectiveEntries = append(effectiveEntries, effective)
	}
	requiresConfirmation := len(positions) < len(liveGroup) || secretRotated
	_ = family
	return nextGroup, effectiveEntries, positions, requiresConfirmation, nil
}

func rawGroupHasExcludedAll(rawGroup map[string]any) bool {
	var excl []string
	raw, ok := rawGroup["excluded-models"]
	if !ok || raw == nil {
		return false
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return false
	}
	if err := json.Unmarshal(data, &excl); err != nil {
		return false
	}
	return management.IsExcludedAll(excl)
}

func decodeRawModelAliases(raw any) ([]management.ModelAlias, error) {
	if raw == nil {
		return nil, nil
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return nil, err
	}
	var models []management.ModelAlias
	if err := json.Unmarshal(data, &models); err != nil {
		return nil, err
	}
	return models, nil
}

func decodeRawErrorRules(raw any) ([]management.RequestScopedErrorRule, error) {
	if raw == nil {
		return nil, nil
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return nil, err
	}
	var rules []management.RequestScopedErrorRule
	if err := json.Unmarshal(data, &rules); err != nil {
		return nil, err
	}
	return rules, nil
}

func decodeRawOptionalBool(raw any) *bool {
	b, ok := raw.(bool)
	if !ok {
		return nil
	}
	return &b
}

func applyRawGroupPolicy(rawGroup map[string]any, policy providerPolicyEdit, legacyDisableCooling bool) error {
	if policy.policy == nil {
		nextCooling := editedDisableCooling(decodeRawOptionalBool(rawGroup["disable-cooling"]), legacyDisableCooling)
		if nextCooling == nil {
			delete(rawGroup, "disable-cooling")
		} else {
			rawGroup["disable-cooling"] = *nextCooling
		}
	} else {
		storedRules, err := decodeRawErrorRules(rawGroup["request-scoped-errors"])
		if err != nil {
			return err
		}
		rules, err := editedErrorRules(storedRules, policy.policy.ErrorRules)
		if err != nil {
			return err
		}
		if cooling, _ := overrideValue(policy.policy.Cooling); cooling == nil {
			delete(rawGroup, "disable-cooling")
		} else {
			rawGroup["disable-cooling"] = *cooling
		}
		if policy.policy.RequestRetry == nil {
			delete(rawGroup, "request-retry")
		} else {
			rawGroup["request-retry"] = *policy.policy.RequestRetry
		}
		if len(rules) == 0 {
			delete(rawGroup, "request-scoped-errors")
		} else {
			wireRules, err := management.WireValue(rules)
			if err != nil {
				return err
			}
			rawGroup["request-scoped-errors"] = wireRules
		}
	}
	if policy.behavior != nil && policy.behavior.AllowVertexSignatures != nil && policy.capabilities.hasAllowVertexSignatures {
		if *policy.behavior.AllowVertexSignatures {
			rawGroup["allow-vertex-signatures"] = true
		} else {
			delete(rawGroup, "allow-vertex-signatures")
		}
	}
	return nil
}

// inheritRawKeyBehavior seeds a newly added key in an existing group with the
// anchor key's dialect behavior switches before applying any explicit edits,
// so adding a key without toggling switches keeps the connection's behavior.
func inheritRawKeyBehavior(dst, anchor map[string]any) {
	if anchor == nil {
		return
	}
	for _, field := range []string{
		"alpha-search",
		"websockets",
		"disable-codex-cloaking",
		"rebuild-mid-system-message",
		"native-tool-search",
		"interactions",
		"openapi",
		"openapi-location",
	} {
		if val, ok := anchor[field]; ok && val != nil {
			dst[field] = val
		}
	}
}

func applyRawKeyBehavior(rawKey map[string]any, policy providerPolicyEdit) {
	behavior := policy.behavior
	if behavior == nil {
		return
	}
	if behavior.AlphaSearch != nil {
		if *behavior.AlphaSearch {
			rawKey["alpha-search"] = true
		} else {
			delete(rawKey, "alpha-search")
		}
	}
	if behavior.Websockets != nil {
		if *behavior.Websockets {
			rawKey["websockets"] = true
		} else {
			delete(rawKey, "websockets")
		}
	}
	if behavior.CodexCloaking != "" {
		if v, _ := overrideValue(behavior.CodexCloaking); v == nil {
			delete(rawKey, "disable-codex-cloaking")
		} else {
			rawKey["disable-codex-cloaking"] = *v
		}
	}
	if behavior.RebuildMidSystemMessage != nil {
		if *behavior.RebuildMidSystemMessage {
			rawKey["rebuild-mid-system-message"] = true
		} else {
			delete(rawKey, "rebuild-mid-system-message")
		}
	}
	if behavior.NativeToolSearch != nil {
		if *behavior.NativeToolSearch {
			rawKey["native-tool-search"] = true
		} else {
			delete(rawKey, "native-tool-search")
		}
	}
	if behavior.Interactions != nil {
		if *behavior.Interactions {
			rawKey["interactions"] = true
		} else {
			delete(rawKey, "interactions")
		}
	}
	if behavior.OpenAPI != "" {
		if v := openAPIOverrideValue(behavior.OpenAPI); v == nil {
			delete(rawKey, "openapi")
		} else {
			rawKey["openapi"] = *v
		}
	}
	if behavior.OpenAPILocation != nil {
		loc := strings.TrimSpace(*behavior.OpenAPILocation)
		if loc == "" {
			delete(rawKey, "openapi-location")
		} else {
			rawKey["openapi-location"] = loc
		}
	}
}

func applyRawConnectionPoolEdit(target map[string]any, raw json.RawMessage) error {
	pool, isSet, err := parseProviderPoolEdit(raw)
	if err != nil || !isSet {
		return err
	}
	if pool == nil {
		delete(target, "connection-pool")
		return nil
	}
	var existing *management.ConnectionPoolConfig
	if cur, ok := target["connection-pool"]; ok && cur != nil {
		data, err := json.Marshal(cur)
		if err != nil {
			return err
		}
		var decoded management.ConnectionPoolConfig
		if err := json.Unmarshal(data, &decoded); err != nil {
			return err
		}
		existing = &decoded
	}
	replaced := management.ReplaceConnectionPoolSettings(existing, pool)
	wire, err := management.WireObject(replaced)
	if err != nil {
		return err
	}
	target["connection-pool"] = wire
	return nil
}

// updateRawKeyProxyURL preserves exact proxy ownership on existing keys and
// ensures new keys with a blank proxy inherit the group default.
func updateRawKeyProxyURL(rawKey map[string]any, groupProxy, submittedProxy string, isNewKey bool) {
	submitted := strings.TrimSpace(submittedProxy)
	gp := strings.TrimSpace(groupProxy)
	if isNewKey {
		if submitted == "" || submitted == gp {
			delete(rawKey, "proxy-url")
		} else {
			rawKey["proxy-url"] = submitted
		}
		return
	}
	rawVal, hasOwn := rawKey["proxy-url"]
	effective := gp
	if hasOwn && rawVal != nil {
		own, _ := rawVal.(string)
		effective = strings.TrimSpace(own)
	}
	if submitted == effective {
		// Unchanged in the form: preserve whether this key owns the override
		// (even when equal to the group default) or inherits from the group.
		return
	}
	switch {
	case submitted == "":
		if gp == "" {
			delete(rawKey, "proxy-url")
		} else {
			// Explicit empty override clears the non-empty group proxy for this key.
			rawKey["proxy-url"] = ""
		}
	case gp != "" && submitted == gp:
		// Explicitly edited to match the group default: restore inheritance so
		// future group proxy edits apply to this key.
		delete(rawKey, "proxy-url")
	default:
		rawKey["proxy-url"] = submitted
	}
}

func effectiveConfigAPIKeyFromRaw(rawGroup, rawKey map[string]any) (management.ConfigAPIKey, error) {
	merged := map[string]any{}
	for k, v := range rawGroup {
		if k == "name" || k == "keys" {
			continue
		}
		merged[k] = v
	}
	for k, v := range rawKey {
		if v != nil {
			merged[k] = v
		}
	}
	data, err := json.Marshal(merged)
	if err != nil {
		return management.ConfigAPIKey{}, err
	}
	var entry management.ConfigAPIKey
	if err := json.Unmarshal(data, &entry); err != nil {
		return management.ConfigAPIKey{}, err
	}
	return entry, nil
}

// isConnectionAnchorOverlay reports whether an overlay document belongs to the
// connection as a whole (anchored at its first positional ID) rather than
// carrying independent entries per runtime credential.
func isConnectionAnchorOverlay(preference string) bool {
	switch preference {
	case repository.PreferenceProviderIcons,
		repository.PreferenceProviderOrder,
		repository.PreferenceProviderBalancePins,
		repository.PreferenceRoutingCardOrder,
		repository.PreferenceDashboardProviderOrder:
		return true
	}
	return false
}

// remapBalancePinValue translates a stored connection balance pin index using
// keyMoves (oldKeyIndex -> newKeyIndex). When keyMoves is nil (ungrouped legacy
// moves), the stored pin is kept unchanged; when keyMoves is non-nil (including
// empty when every key was replaced), the pin follows its surviving credential
// and is cleared when that credential was removed.
func remapBalancePinValue(stored string, keyMoves map[int]int) (string, bool) {
	if stored == "" {
		return "", false
	}
	if keyMoves == nil {
		return stored, true
	}
	oldIdx, err := strconv.Atoi(strings.TrimSpace(stored))
	if err != nil || oldIdx < 0 {
		return "", false
	}
	nextIdx, kept := keyMoves[oldIdx]
	if !kept || nextIdx < 0 {
		return "", false
	}
	return strconv.Itoa(nextIdx), true
}

// rekeyProviderConnectionMetadata atomically remaps all positional overlays
// (including connection balance pins) and pricing catalog provider IDs after a
// verified grouped connection edit or delete.
func (h *Handler) rekeyProviderConnectionMetadata(
	ctx context.Context,
	prefix string,
	start, oldSize int,
	ids []string,
	sources map[int]int,
	edit providerMetadataEdit,
) error {
	anchor := fmt.Sprintf("%s%d", prefix, start)
	remap := func(index int) (int, bool) {
		switch {
		case index < start:
			return index, true
		case index >= start+oldSize:
			return index + len(ids) - oldSize, true
		default:
			if sources == nil {
				return 0, false
			}
			position, keep := sources[index-start]
			return start + position, keep
		}
	}
	onAnchor := func(index int) (int, bool) {
		switch {
		case index < start:
			return index, true
		case index >= start+oldSize:
			return index + len(ids) - oldSize, true
		default:
			return index, index == start && len(ids) > 0
		}
	}

	documents := make(map[string]string, len(positionalProviderOverlays))
	for _, preference := range positionalProviderOverlays {
		if preference == repository.PreferenceProviderNames && edit.name != "" && h.beforeProviderNamesSave != nil {
			h.beforeProviderNamesSave()
		}
		values, err := h.loadStringPreference(ctx, preference)
		if err != nil {
			return err
		}
		keyPrefix := overlayKeyPrefix[preference]
		oldAnchorVal := values[keyPrefix+anchor]

		if isConnectionAnchorOverlay(preference) {
			shifted := remapProviderPositions(values, keyPrefix+prefix, onAnchor)
			if preference == repository.PreferenceProviderBalancePins && len(ids) > 0 {
				if nextPin, keep := remapBalancePinValue(oldAnchorVal, sources); keep {
					shifted[keyPrefix+anchor] = nextPin
				} else {
					delete(shifted, keyPrefix+anchor)
				}
			}
			data, err := json.Marshal(shifted)
			if err != nil {
				return err
			}
			documents[preference] = string(data)
			continue
		}

		shifted := remapProviderPositions(values, keyPrefix+prefix, remap)
		if len(ids) > 0 {
			if preference == repository.PreferenceProviderNames && edit.name != "" {
				for _, memberID := range ids {
					shifted[keyPrefix+memberID] = edit.name
				}
			} else if edit.modifies(preference) {
				value := edit.value(preference, oldAnchorVal)
				if value == "" {
					delete(shifted, keyPrefix+anchor)
				} else {
					shifted[keyPrefix+anchor] = value
				}
			} else if shifted[keyPrefix+anchor] == "" && oldAnchorVal != "" {
				// Preserve the connection's anchor metadata when an unedited
				// field's original key 0 moved to another slot or was removed.
				shifted[keyPrefix+anchor] = oldAnchorVal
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

func remapProviderPositions(values map[string]string, prefix string, remap func(int) (int, bool)) map[string]string {
	shifted := make(map[string]string, len(values))
	for id, value := range values {
		if strings.HasPrefix(id, prefix) {
			if position, err := strconv.Atoi(strings.TrimPrefix(id, prefix)); err == nil {
				if next, keep := remap(position); keep {
					shifted[fmt.Sprintf("%s%d", prefix, next)] = value
				}
				continue
			}
		}
		shifted[id] = value
	}
	return shifted
}
