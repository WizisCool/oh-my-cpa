package api

import (
	"context"
	"fmt"
	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"net/http"
	"strings"
)

type providerAudit func(action, targetType, targetID, result string, details map[string]any) error

func (h *Handler) createProvider(ctx context.Context, client *management.Client, req SaveProviderRequest, audit providerAudit) (map[string]any, error) {
	family := strings.ToLower(strings.TrimSpace(req.Family))
	if family == "" {
		family = openAICompatibilityFamily
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = "Custom Provider"
	}
	baseURL := strings.TrimSpace(req.BaseURL)
	apiKey := strings.TrimSpace(req.APIKey)

	// Validated before any CPA write: refusing a bad value after the gateway had
	// already been changed would leave the console and CPA disagreeing.
	meta, err := h.resolveProviderMetadataEdit(name, req)
	if err != nil {
		return nil, err
	}

	models, err := editedProviderModels(family, req)
	if err != nil {
		return nil, err
	}

	policyEdit, err := resolveProviderPolicyEdit(family, req)
	if err != nil {
		return nil, err
	}

	if auditErr := audit("provider.create", "provider", family, "attempt", map[string]any{"name": name}); auditErr != nil {
		return nil, newProviderWriteError(http.StatusInternalServerError, "audit failure; provider creation aborted")
	}

	// The created row's positional id, so the response can name the provider it
	// just added. The console needs it to key the icon it stored for this row:
	// positions are assigned here, and a browser that only knew the display name
	// would key an override the row's own id key could then shadow.
	createdID := ""
	var createdIDs []string

	switch family {
	case openAICompatibilityFamily:
		newEntry := management.OpenAICompatibility{
			Name:     name,
			BaseURL:  baseURL,
			Prefix:   strings.TrimSpace(req.Prefix),
			Priority: req.Priority,
			Disabled: req.Disabled,
			Models:   newProviderModels(models),
			Headers:  req.Headers,
		}
		if err := policyEdit.applyToOpenAICompatibility(&newEntry, req.DisableCooling); err != nil {
			_ = audit("provider.create", "provider", family, "failure", map[string]any{"error": err.Error()})
			return nil, err
		}
		if err := applyProviderPoolEdit(&newEntry.ConnectionPool, req.ConnectionPool); err != nil {
			return nil, err
		}
		if len(req.Keys) > 0 {
			for _, k := range req.Keys {
				if strings.TrimSpace(k.APIKey) != "" {
					key := management.APIKeyEntry{
						APIKey:   strings.TrimSpace(k.APIKey),
						ProxyURL: strings.TrimSpace(k.ProxyURL),
						Weight:   k.Weight,
					}
					if err := applyProviderPoolEdit(&key.ConnectionPool, k.ConnectionPool); err != nil {
						return nil, err
					}
					newEntry.APIKeyEntries = append(newEntry.APIKeyEntries, key)
				}
			}
		} else if apiKey != "" {
			newEntry.APIKeyEntries = []management.APIKeyEntry{{APIKey: apiKey}}
		}
		_, err := h.appendOpenAICompatibilityGated(ctx, client, newEntry, func(ctx context.Context, entries []management.OpenAICompatibility) error {
			targetID := fmt.Sprintf("%s%d", openAICompatIDPrefix, len(entries)-1)
			createdID = targetID
			return h.applyProviderMetadata(ctx, targetID, meta)
		})
		if err != nil {
			h.notifyPricingAfterPartialCommit(err)
			_ = audit("provider.create", "provider", family, "failure", map[string]any{"error": err.Error()})
			return nil, err
		}

	default:
		// Every other supported family is a config API-key list, which the registry
		// describes. The entry body is identical across them.
		spec, isConfigFamily := lookupProviderConfigFamily(family)
		if !isConfigFamily {
			return nil, newProviderWriteError(http.StatusBadRequest, "unsupported provider family: "+family)
		}
		if spec.RequiresBaseURL && baseURL == "" {
			return nil, newProviderWriteError(http.StatusBadRequest, "base URL is required for this provider family")
		}
		group, newEntries, err := buildNewConfigKeyGroup(family, req, models, policyEdit)
		if err != nil {
			_ = audit("provider.create", "provider", family, "failure", map[string]any{"error": err.Error()})
			return nil, err
		}
		err = h.appendConfigKeyProviders(ctx, client, spec, group, newEntries, func(ctx context.Context, start int) error {
			for position := start; position < start+len(newEntries); position++ {
				createdIDs = append(createdIDs, fmt.Sprintf("%s%d", spec.IDPrefix, position))
			}
			createdID = createdIDs[0]
			return h.applyProviderMetadataForIDs(ctx, "", createdIDs, meta)
		})
		if err != nil {
			h.notifyPricingAfterPartialCommit(err)
			_ = audit("provider.create", "provider", family, "failure", map[string]any{"error": err.Error()})
			return nil, err
		}
	}

	_ = audit("provider.create", "provider", family, "success", map[string]any{"name": name})

	if h.pricing != nil {
		h.pricing.NotifyModelsChanged()
	}

	result := map[string]any{"status": "ok", "family": family, "id": createdID}
	if len(createdIDs) > 1 {
		result["ids"] = createdIDs
	}
	return result, nil
}

func (h *Handler) updateProvider(ctx context.Context, client *management.Client, id string, req SaveProviderRequest, audit providerAudit) (map[string]any, error) {
	family, index, err := parseProviderID(id)
	if err != nil || index < 0 {
		return nil, newProviderWriteError(400, "invalid provider id")
	}
	targetFamily := strings.ToLower(strings.TrimSpace(req.Family))
	if targetFamily != "" && targetFamily != family {
		return h.moveProviderFamily(ctx, client, id, family, targetFamily, index, req, audit)
	}
	name := strings.TrimSpace(req.Name)
	baseURL := strings.TrimSpace(req.BaseURL)
	apiKey := strings.TrimSpace(req.APIKey)

	// Validated before any CPA write: refusing a bad value after the gateway had
	// already changed would leave the console and CPA disagreeing.
	meta, err := h.resolveProviderMetadataEdit(name, req)
	if err != nil {
		return nil, err
	}

	models, err := editedProviderModels(family, req)
	if err != nil {
		return nil, err
	}

	policyEdit, err := resolveProviderPolicyEdit(family, req)
	if err != nil {
		return nil, err
	}

	if auditErr := audit("provider.update", "provider", id, "attempt", map[string]any{"name": name}); auditErr != nil {
		return nil, newProviderWriteError(http.StatusInternalServerError, "audit failure; provider update aborted")
	}

	// The operator's own overlays are written only by the branches below, once the
	// gateway has accepted the write. The row, the request list's provider label
	// and the name resolver all read these maps, so an overlay recorded ahead of a
	// refused write would leave this console naming a provider CPA never accepted.
	updatedIDs := []string{id}
	switch family {
	case openAICompatibilityFamily:
		var keyMoves map[int]int
		if err := gatedProviderListWrite(h, ctx,
			func(ctx context.Context) ([]management.OpenAICompatibility, error) {
				return client.EditableOpenAICompatibility(ctx)
			},
			func(ctx context.Context, list []management.OpenAICompatibility) error {
				return client.UpdateOpenAICompatibility(ctx, list)
			},
			func(list *[]management.OpenAICompatibility) error {
				if index >= len(*list) {
					return newProviderWriteError(http.StatusNotFound, "provider index out of bounds")
				}
				entry := &(*list)[index]
				if err := (patchProviderStatusRequest{ExpectedName: req.ExpectedName}).verifyName(entry.Name); err != nil {
					return err
				}
				if len(req.ExpectedAuthIndexes) > 0 {
					if err := verifyConnectionMembership(openAICompatAuthIndexes(*entry), "", req.ExpectedAuthIndexes, false); err != nil {
						return err
					}
				}
				if name != "" {
					entry.Name = name
				}
				entry.BaseURL = baseURL
				entry.Prefix = strings.TrimSpace(req.Prefix)
				entry.Priority = req.Priority
				if err := policyEdit.applyToOpenAICompatibility(entry, req.DisableCooling); err != nil {
					return err
				}
				if err := applyProviderPoolEdit(&entry.ConnectionPool, req.ConnectionPool); err != nil {
					return err
				}
				entry.Disabled = req.Disabled
				mergedModels, err := mergeModelEdits(entry.Models, models)
				if err != nil {
					return err
				}
				entry.Models = mergedModels
				if req.Headers != nil {
					entry.Headers = req.Headers
				}

				if len(req.Keys) > 0 {
					updatedKeys := make([]management.APIKeyEntry, 0, len(req.Keys))
					moves := make(map[int]int, len(req.Keys))
					usedSources := make(map[int]bool, len(req.Keys))
					for ki, k := range req.Keys {
						sourceIdx := -1
						if k.SourceIndex != nil {
							sourceIdx = *k.SourceIndex
						}
						kVal := strings.TrimSpace(k.APIKey)
						if kVal == "" {
							if sourceIdx >= 0 {
								if stored, ok := openAICompatibilityKeyEntry(*entry, sourceIdx); ok {
									kVal = stored.APIKey
								}
							} else if ki < len(entry.APIKeyEntries) {
								kVal = entry.APIKeyEntries[ki].APIKey
								sourceIdx = ki
							} else if ki < len(entry.LegacyAPIKeys) {
								kVal = entry.LegacyAPIKeys[ki]
								sourceIdx = len(entry.APIKeyEntries) + ki
							}
						}
						if kVal != "" {
							// The key keeps the settings the form does not show
							// (its own headers or models), matched by source index or API key.
							updated := management.APIKeyEntry{}
							if k.SourceIndex != nil {
								var isMatched bool
								updated, isMatched = openAICompatibilityKeyEntry(*entry, *k.SourceIndex)
								if !isMatched {
									return newProviderWriteErrorWithCode(http.StatusConflict, "the source key no longer exists", providerStaleIdentityCode)
								}
								sourceIdx = *k.SourceIndex
							} else if sourceIdx >= 0 {
								updated, _ = openAICompatibilityKeyEntry(*entry, sourceIdx)
							} else {
								for oi, old := range entry.APIKeyEntries {
									if !usedSources[oi] && strings.TrimSpace(old.APIKey) == kVal {
										updated = old
										sourceIdx = oi
										break
									}
								}
								if sourceIdx < 0 {
									for li, legacyKey := range entry.LegacyAPIKeys {
										oi := len(entry.APIKeyEntries) + li
										if !usedSources[oi] && strings.TrimSpace(legacyKey) == kVal {
											updated = management.APIKeyEntry{APIKey: legacyKey}
											sourceIdx = oi
											break
										}
									}
								}
							}
							if sourceIdx >= 0 && !usedSources[sourceIdx] {
								usedSources[sourceIdx] = true
								moves[sourceIdx] = len(updatedKeys)
							}
							updated.APIKey = kVal
							updated.ProxyURL = strings.TrimSpace(k.ProxyURL)
							updated.Weight = k.Weight
							if err := applyProviderPoolEdit(&updated.ConnectionPool, k.ConnectionPool); err != nil {
								return err
							}
							updatedKeys = append(updatedKeys, updated)
						}
					}
					entry.APIKeyEntries = updatedKeys
					entry.LegacyAPIKeys = nil
					keyMoves = moves
				} else if apiKey != "" {
					entry.APIKeyEntries = []management.APIKeyEntry{{APIKey: apiKey}}
					entry.LegacyAPIKeys = nil
					keyMoves = map[int]int{}
				}
				return nil
			},
			func(ctx context.Context, _ []management.OpenAICompatibility) error {
				return h.applyOpenAICompatibilityMetadata(ctx, id, meta, keyMoves)
			}); err != nil {
			h.notifyPricingAfterPartialCommit(err)
			_ = audit("provider.update", "provider", id, "failure", map[string]any{"error": err.Error()})
			return nil, err
		}
	default:
		spec, isConfigFamily := lookupProviderConfigFamily(family)
		if !isConfigFamily {
			return nil, newProviderWriteError(http.StatusBadRequest, "unsupported provider family")
		}
		if spec.RequiresBaseURL && baseURL == "" {
			return nil, newProviderWriteError(http.StatusBadRequest, "base URL is required for this provider family")
		}
		if req.isConnection {
			var err error
			updatedIDs, err = h.updateConfigKeyConnection(ctx, client, spec, index, req, meta, models, policyEdit)
			if err != nil {
				h.notifyPricingAfterPartialCommit(err)
				_ = audit("provider.update", "provider", id, "failure", map[string]any{"error": err.Error()})
				return nil, err
			}
			break
		}
		if err := h.mutateConfigKeyProviders(ctx, client, spec, index, func(entry management.ConfigAPIKey) ([]management.ConfigAPIKey, error) {
			if err := (patchProviderStatusRequest{ExpectedAuthIndex: req.ExpectedAuthIndex}).verifyAuthIndex(entry.AuthIndex); err != nil {
				return nil, err
			}
			return editedConfigProviderKeys(req, entry, true, models, policyEdit)
		}, func(ctx context.Context, entries []management.ConfigAPIKey, added int) error {
			for position := len(entries) - added; position < len(entries); position++ {
				updatedIDs = append(updatedIDs, fmt.Sprintf("%s%d", spec.IDPrefix, position))
			}
			if len(updatedIDs) == 1 {
				return h.applyProviderMetadata(ctx, id, meta)
			}
			return h.applyProviderMetadataForIDs(ctx, id, updatedIDs, meta)
		}); err != nil {
			h.notifyPricingAfterPartialCommit(err)
			_ = audit("provider.update", "provider", id, "failure", map[string]any{"error": err.Error()})
			return nil, err
		}
	}

	_ = audit("provider.update", "provider", id, "success", map[string]any{"name": name})

	if h.pricing != nil {
		h.pricing.NotifyModelsChanged()
	}

	result := map[string]any{"status": "ok", "id": id}
	if len(updatedIDs) > 1 {
		result["ids"] = updatedIDs
	}
	return result, nil
}

func (h *Handler) deleteProvider(ctx context.Context, client *management.Client, id string, audit providerAudit) (map[string]any, error) {
	family, index, err := parseProviderID(id)
	if err != nil || index < 0 {
		return nil, newProviderWriteError(400, "invalid provider id")
	}
	if auditErr := audit("provider.delete", "provider", id, "attempt", nil); auditErr != nil {
		return nil, newProviderWriteError(http.StatusInternalServerError, "audit failure; provider deletion aborted")
	}

	// The deleted row's own metadata is dropped, and every later row's metadata
	// moves down with it: the overlay is keyed by the same positional id the row is
	// addressed by, so leaving the keys alone would relabel the credentials that
	// took the freed index. The icon overlay rides along with the name and website
	// maps for the same reason. The callback runs inside the admitted write, so a
	// second delete cannot re-key the maps while this one is still shifting them.
	switch family {
	case openAICompatibilityFamily:
		if err := gatedProviderListWrite(h, ctx,
			func(ctx context.Context) ([]management.OpenAICompatibility, error) {
				if snapErr := h.snapshotProvidersBeforeDelete(ctx, client); snapErr != nil {
					return nil, snapErr
				}
				return client.EditableOpenAICompatibility(ctx)
			},
			func(ctx context.Context, list []management.OpenAICompatibility) error {
				return client.UpdateOpenAICompatibility(ctx, list)
			},
			func(list *[]management.OpenAICompatibility) error {
				if index >= len(*list) {
					return newProviderWriteError(http.StatusNotFound, "provider index out of bounds")
				}
				*list = append(append([]management.OpenAICompatibility{}, (*list)[:index]...), (*list)[index+1:]...)
				return nil
			},
			func(ctx context.Context, _ []management.OpenAICompatibility) error {
				return h.shiftProviderMetadataAfterDelete(ctx, idPrefixForFamily(family), index)
			}); err != nil {
			h.notifyPricingAfterPartialCommit(err)
			_ = audit("provider.delete", "provider", id, "failure", map[string]any{"error": err.Error()})
			return nil, err
		}
	default:
		spec, isConfigFamily := lookupProviderConfigFamily(family)
		if !isConfigFamily {
			return nil, newProviderWriteError(http.StatusBadRequest, "unsupported provider family")
		}
		if err := h.deleteConfigKeyProvider(ctx, client, spec, index, func(ctx context.Context, _ []management.ConfigAPIKey) error {
			return h.shiftProviderMetadataAfterDelete(ctx, idPrefixForFamily(family), index)
		}); err != nil {
			h.notifyPricingAfterPartialCommit(err)
			_ = audit("provider.delete", "provider", id, "failure", map[string]any{"error": err.Error()})
			return nil, err
		}
	}

	_ = audit("provider.delete", "provider", id, "success", nil)

	if h.pricing != nil {
		h.pricing.NotifyModelsChanged()
	}

	return map[string]any{
		"status":  "ok",
		"deleted": id,
	}, nil
}

// editedDisableCooling is the stored disable-cooling after an edit. The form has
// one switch, so an unchecked switch cannot tell "off" from "inherit the global
// setting": a stored false stays false, and anything else becomes absent.
func editedDisableCooling(stored *bool, isChecked bool) *bool {
	if isChecked {
		value := true
		return &value
	}
	if stored != nil && !*stored {
		return stored
	}
	return nil
}

// withoutImageFlag clears the image-endpoint flag on a config API-key family's
// models. CPA declares `image` only on the OpenAI-compatible model entry; the
// other families decode their model lists strictly, so a single flagged model
// makes CPA refuse the whole configuration write ("field image not found in type
// config.CodexModel"). Cleared here rather than trusted to the form, because the
// agent's provider operations and older clients send the flag too.
func withoutImageFlag(models []management.ModelAlias) []management.ModelAlias {
	for i := range models {
		models[i].Image = false
	}
	return models
}

// openAICompatibilityKeyEntry returns one stored key by its position in the
// provider list. APIKeyEntries come first and legacy API keys follow, matching
// the indices the provider list exposes.
func openAICompatibilityKeyEntry(entry management.OpenAICompatibility, index int) (management.APIKeyEntry, bool) {
	if index >= 0 && index < len(entry.APIKeyEntries) {
		return entry.APIKeyEntries[index], true
	}
	index -= len(entry.APIKeyEntries)
	if index >= 0 && index < len(entry.LegacyAPIKeys) {
		return management.APIKeyEntry{APIKey: entry.LegacyAPIKeys[index]}, true
	}
	return management.APIKeyEntry{}, false
}
