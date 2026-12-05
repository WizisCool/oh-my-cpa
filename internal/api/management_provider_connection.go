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
	var entries []management.ConfigAPIKey
	var oldSize int
	var sources map[int]int
	var positions map[int]int
	err := h.mutateConfigKeyConnection(ctx, client, spec, index, func(group, others []management.ConfigAPIKey) ([]management.ConfigAPIKey, error) {
		if err := (patchProviderStatusRequest{ExpectedAuthIndex: req.ExpectedAuthIndex}).verifyAuthIndex(group[0].AuthIndex); err != nil {
			return nil, err
		}
		if err := verifyProviderConnectionKeys(group, req.ExpectedAuthIndexes); err != nil {
			return nil, err
		}
		var err error
		entries, positions, err = editedConfigKeyConnection(req, group, models, policy)
		if err != nil {
			return nil, err
		}
		if err := verifyConfigProviderKeys(others, entries, -1); err != nil {
			return nil, err
		}
		if len(positions) < len(group) && len(req.ExpectedAuthIndexes) == 0 {
			// A stored credential this save does not keep is either replaced or
			// removed, and both would overwrite whichever key now holds its position
			// - including one another session added after the drawer opened.
			return nil, newProviderWriteErrorWithCode(http.StatusConflict, "the provider's credentials changed; reload the provider", providerStaleIdentityCode)
		}
		oldSize, sources = len(group), positions
		for position := range entries {
			ids = append(ids, fmt.Sprintf("%s%d", spec.IDPrefix, index+position))
		}
		return entries, nil
	}, func(ctx context.Context) error {
		if err := verifyVertexConnectionSettings(ctx, client, spec.Family, index, entries); err != nil {
			return err
		}
		// Positions are re-derived from the credentials CPA reports, never from
		// what was submitted: another writer can remove a key between the PATCH
		// and this read, and a guessed position would move metadata onto a row
		// this save never touched. One retry keeps a transient read failure from
		// stranding an overlay the write already re-keyed.
		applied, ok := connectionSourcesFromReadback(ctx, client, spec, index, entries)
		if !ok {
			applied, ok = connectionSourcesFromReadback(ctx, client, spec, index, entries)
		}
		if !ok {
			return newProviderWriteErrorWithCode(http.StatusBadGateway, "the saved connection could not be matched to the credentials CPA reports; reload before retrying", providerMetadataUnverifiedCode)
		}
		ids = ids[:0]
		for position := 0; position < len(applied); position++ {
			ids = append(ids, fmt.Sprintf("%s%d", spec.IDPrefix, index+position))
		}
		sources = composeSourceMoves(positions, remapSources(applied))
		return h.rekeyProviderConnectionMetadata(ctx, spec.IDPrefix, index, oldSize, ids, sources, meta)
	})
	return ids, err
}

// connectionSourcesFromReadback maps each applied credential position back to
// the submitted entry that produced it, matched by API key.
//
// The mapping covers this connection only. Another writer that removes a
// neighbouring connection inside this window is not detectable here, because a
// positional overlay carries no identity beyond its index; the OMC write gate
// serializes console writes, and a direct CPA edit is reconciled on reload.
func connectionSourcesFromReadback(ctx context.Context, client *management.Client, spec providerConfigFamilySpec, index int, entries []management.ConfigAPIKey) (map[int]int, bool) {
	stored, err := client.EditableConfigAPIKeys(ctx, spec.Family)
	if err != nil {
		return nil, false
	}
	start, end, complete := management.ConfigKeyGroupSpan(stored, index)
	// A readback that reports fewer credentials than were submitted is not a
	// complete view of the write, and re-keying from it would drop or misplace an
	// overlay for a credential that is in fact stored.
	if !complete || start != index || end-start != len(entries) {
		return nil, false
	}
	positions := make(map[int]int, end-start)
	for position := start; position < end; position++ {
		apiKey := strings.TrimSpace(stored[position].APIKey)
		matched := -1
		for candidate := range entries {
			if strings.TrimSpace(entries[candidate].APIKey) == apiKey {
				matched = candidate
				break
			}
		}
		if matched < 0 {
			return nil, false
		}
		positions[position-start] = matched
	}
	return positions, true
}

// composeSourceMoves joins what the editor moved with what CPA applied, so a
// credential's stored position maps to the row that now holds it. A credential
// CPA dropped keeps no mapping and therefore no overlay.
func composeSourceMoves(oldToSubmitted, submittedToApplied map[int]int) map[int]int {
	moves := make(map[int]int, len(oldToSubmitted))
	for old, submitted := range oldToSubmitted {
		if applied, kept := submittedToApplied[submitted]; kept {
			moves[old] = applied
		}
	}
	return moves
}

// remapSources inverts the readback positions into the submitted-index keyed
// form the overlay remap expects, so a dropped credential keeps nothing.
func remapSources(positions map[int]int) map[int]int {
	sources := make(map[int]int, len(positions))
	for position, submitted := range positions {
		sources[submitted] = position
	}
	return sources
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
	// The form shows the first credential's effective URL, and a key-level base URL
	// cannot be expressed: the URL lives on the group. Adopting the key's URL as the
	// new default would move every credential that inherits it, so the group keeps
	// the URL it stores and the save is refused as unrepresentable.
	groupReq := req
	if groupURL := strings.TrimSpace(base.BaseURL); groupURL != "" && groupURL != strings.TrimSpace(req.BaseURL) &&
		strings.TrimSpace(req.BaseURL) == strings.TrimSpace(group[0].BaseURL) {
		groupReq.BaseURL = groupURL
	}
	defaults, err := editConfigProviderKey(groupReq, base, SaveProviderKeyEntry{ProxyURL: base.ProxyURL}, "", mergedModels, policy)
	if err != nil {
		return nil, nil, err
	}

	submitted := req.Keys
	if len(submitted) == 0 {
		// A metadata or settings-only save leaves the full credential list alone.
		for index, key := range group {
			// A metadata-only save states the proxy ownership the file already
			// holds, so the row is not treated as an edit of that setting.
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
		} else if key == "" && len(group) == 1 && position == 0 {
			// A blank first row keeps the stored secret; a typed one is a new credential.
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
		if err := original.KeepGroupKeyOverrides(&entry, original.ProxyOverrideUnchanged(item.ProxyURL)); err != nil {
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
		// The operator confirmed a credential list; without it this request cannot
		// prove it deletes only the keys that were on screen.
		if len(expectedAuthIndexes) == 0 || !reflect.DeepEqual(connectionAuthIndexes(group), expectedAuthIndexes) {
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

// rekeyProviderConnectionMetadata follows one connection's credentials into
// their new positions. Operator documents keyed per credential move with the
// credential that owns them; a document the connection owns as a whole (its
// name, mark, card and order) stays on the connection's anchor position.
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
		values, err := h.loadStringPreference(ctx, preference)
		if err != nil {
			return err
		}
		keyPrefix := overlayKeyPrefix[preference]
		if isConnectionAnchorOverlay(preference) {
			shifted := remapProviderPositions(values, keyPrefix+prefix, onAnchor)
			data, err := json.Marshal(shifted)
			if err != nil {
				return err
			}
			documents[preference] = string(data)
			continue
		}
		shifted := remapProviderPositions(values, keyPrefix+prefix, remap)
		if len(ids) != 0 {
			value := edit.value(preference, shifted[keyPrefix+anchor])
			if value == "" {
				delete(shifted, keyPrefix+anchor)
			} else {
				shifted[keyPrefix+anchor] = value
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

// isConnectionAnchorOverlay reports whether one connection owns the document as
// a whole rather than its credentials owning an entry each.
//
// A balance pin names a credential by its index within the connection's own key
// list, so the entry stays on the connection while the console follows the
// pinned credential after a save (movedPin). Rewriting the index here would race
// that write with a second reading of the same list.
func isConnectionAnchorOverlay(preference string) bool {
	switch preference {
	case repository.PreferenceProviderIcons, repository.PreferenceProviderOrder,
		repository.PreferenceProviderBalancePins,
		repository.PreferenceRoutingCardOrder, repository.PreferenceDashboardProviderOrder:
		return true
	}
	return false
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
