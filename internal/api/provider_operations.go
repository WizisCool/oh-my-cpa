package api

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"strings"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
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
	if err := validateProviderAccountIDs(req); err != nil {
		return nil, err
	}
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
		providerAccountID, _, _ := resolveProviderAccountID(req.AccountID)
		newEntry := management.OpenAICompatibility{
			Name:      name,
			AccountID: providerAccountID,
			BaseURL:   baseURL,
			Prefix:    strings.TrimSpace(req.Prefix),
			Priority:  req.Priority,
			Disabled:  req.Disabled,
			Models:    newProviderModels(models),
			Headers:   req.Headers,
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
					keyAccountID, _, _ := resolveProviderAccountID(k.AccountID)
					key := management.APIKeyEntry{
						APIKey:    strings.TrimSpace(k.APIKey),
						AccountID: keyAccountID,
						ProxyURL:  strings.TrimSpace(k.ProxyURL),
						Weight:    k.Weight,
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
		createdIDs, err = h.appendConfigKeyProviders(ctx, client, spec, group, newEntries, meta)
		if err != nil {
			h.notifyPricingAfterPartialCommit(err)
			_ = audit("provider.create", "provider", family, "failure", map[string]any{"error": err.Error()})
			return nil, err
		}
		if len(createdIDs) > 0 {
			createdID = createdIDs[0]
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
	if err := validateProviderAccountIDs(req); err != nil {
		return nil, err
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
		var oldKeyCount int
		var beforeGroupFP string
		var afterGroupFP string
		var updatedCompat management.OpenAICompatibility
		var intent pendingConnectionRemap
		var readGuard management.OpenAICompatibilityGuard
		if err := gatedProviderListWrite(h, ctx, []string{openAICompatibilityFamily},
			func(ctx context.Context) ([]management.OpenAICompatibility, error) {
				return client.EditableOpenAICompatibility(ctx)
			},
			func(ctx context.Context, list []management.OpenAICompatibility) error {
				if !req.isConnection {
					return client.UpdateOpenAICompatibilityWithReadGuard(ctx, list, readGuard, nil)
				}
				err := client.UpdateOpenAICompatibilityWithReadGuard(ctx, list, readGuard, func(baseConfigVersion string) error {
					compatName := strings.TrimSpace(updatedCompat.Name)
					candidate := pendingConnectionRemap{
						Kind:                              pendingRemapCompatUpdate,
						Committed:                         false,
						BaseConfigVersion:                 baseConfigVersion,
						BeforeGroupFingerprint:            beforeGroupFP,
						AfterGroupFingerprint:             afterGroupFP,
						TargetFamily:                      openAICompatibilityFamily,
						ExpectedIndex:                     index,
						OldSize:                           oldKeyCount,
						ExpectedCompatName:                compatName,
						ExpectedCompatEndpointFingerprint: providerEndpointFingerprint(h.cipher, management.ConfigKeyFamily(openAICompatibilityFamily), updatedCompat.BaseURL),
						ExpectedKeys:                      buildPendingRemapKeysForCompat(h.cipher, compatName, updatedCompat),
						HasKeyEdits:                       keyMoves != nil,
						Positions:                         maps.Clone(keyMoves),
						Edit:                              persistedEditFrom(meta),
					}
					if err := h.preparePendingConnectionRemap(ctx, &candidate); err != nil {
						return err
					}
					intent = candidate
					return nil
				})
				if err != nil {
					if intent.ID != "" && isDefinitiveCPARefusal(err) {
						h.discardPendingConnectionRemap(ctx, intent.ID)
					}
					return err
				}
				h.markPendingConnectionRemapCommittedInMemory(intent.ID)
				return nil
			},
			func(list *[]management.OpenAICompatibility) error {
				if index >= len(*list) {
					return newProviderWriteError(http.StatusNotFound, "provider index out of bounds")
				}
				readGuard = management.ExtractOpenAICompatibilityGuard(*list)
				entry := &(*list)[index]
				if req.isConnection {
					beforeGroupFP = openAICompatGroupFingerprint(h.cipher, *entry)
				}
				if err := (patchProviderStatusRequest{ExpectedName: req.ExpectedName}).verifyName(entry.Name); err != nil {
					return err
				}
				actualTokens := h.openAICompatMemberTokens(*entry)
				if len(req.ExpectedAuthIndexes) > 0 {
					if err := verifyConnectionMembership(actualTokens, "", req.ExpectedAuthIndexes, false); err != nil {
						return err
					}
				}
				originalKeyCount := len(entry.APIKeyEntries) + len(entry.LegacyAPIKeys)
				oldKeyCount = originalKeyCount

				var nextKeys []management.APIKeyEntry
				var nextMoves map[int]int
				replaceKeys := false
				requiresConfirmation := false
				requiresPositionalAccountConfirmation := false

				if len(req.Keys) > 0 {
					replaceKeys = true
					updatedKeys := make([]management.APIKeyEntry, 0, len(req.Keys))
					moves := make(map[int]int, len(req.Keys))
					usedSources := make(map[int]bool, len(req.Keys))
					secretRotated := false
					for ki, k := range req.Keys {
						sourceIdx := -1
						var matchedEntry management.APIKeyEntry
						if k.SourceIndex != nil {
							var isMatched bool
							matchedEntry, isMatched = openAICompatibilityKeyEntry(*entry, *k.SourceIndex)
							if !isMatched {
								return newProviderWriteErrorWithCode(http.StatusConflict, "the source key no longer exists", providerStaleIdentityCode)
							}
							if usedSources[*k.SourceIndex] {
								return newProviderWriteErrorWithCode(http.StatusBadRequest, "duplicate source keys are not allowed", providerDuplicateKeyCode)
							}
							sourceIdx = *k.SourceIndex
						}
						submittedSecret := strings.TrimSpace(k.APIKey)
						kVal := submittedSecret
						if kVal == "" {
							if sourceIdx >= 0 {
								kVal = strings.TrimSpace(matchedEntry.APIKey)
							} else if ki < len(entry.APIKeyEntries) && !usedSources[ki] {
								kVal = strings.TrimSpace(entry.APIKeyEntries[ki].APIKey)
								sourceIdx = ki
								matchedEntry = entry.APIKeyEntries[ki]
							} else if ki < len(entry.LegacyAPIKeys) && !usedSources[len(entry.APIKeyEntries)+ki] {
								kVal = strings.TrimSpace(entry.LegacyAPIKeys[ki])
								sourceIdx = len(entry.APIKeyEntries) + ki
								matchedEntry = management.APIKeyEntry{APIKey: entry.LegacyAPIKeys[ki]}
							}
						}
						if kVal == "" {
							continue
						}
						// The key keeps the settings the form does not show
						// (its own headers or models), matched by source index or API key.
						updated := matchedEntry
						if sourceIdx < 0 {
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
						keySecretRotated := false
						if sourceIdx >= 0 {
							if strings.TrimSpace(updated.APIKey) != kVal {
								secretRotated = true
								keySecretRotated = true
							}
							if !usedSources[sourceIdx] {
								usedSources[sourceIdx] = true
								moves[sourceIdx] = len(updatedKeys)
							}
						}
						updated.APIKey = kVal
						if keySecretRotated {
							updated.AuthIndex = ""
						}
						if k.AccountID != nil {
							nextAccountID := strings.TrimSpace(*k.AccountID)
							if submittedSecret == "" && sourceIdx >= 0 && nextAccountID != strings.TrimSpace(updated.AccountID) {
								// Relabeling a credential addressed solely by position (without
								// submitting its secret) requires membership confirmation so a
								// stale positional draft cannot stamp a label onto another key.
								requiresPositionalAccountConfirmation = true
							}
							updated.AccountID = nextAccountID
						} else if keySecretRotated && !req.isConnection && len(req.ExpectedAuthIndexes) == 0 {
							// Unconfirmed legacy positional rotation cannot prove source_index
							// still points to the caller's original key; do not inherit a
							// potentially unrelated credential's account label onto a new secret.
							updated.AccountID = ""
						}
						updated.ProxyURL = strings.TrimSpace(k.ProxyURL)
						updated.Weight = k.Weight
						if err := applyProviderPoolEdit(&updated.ConnectionPool, k.ConnectionPool); err != nil {
							return err
						}
						updatedKeys = append(updatedKeys, updated)
					}
					nextKeys = updatedKeys
					nextMoves = moves
					requiresConfirmation = len(usedSources) < originalKeyCount || secretRotated
				} else if apiKey != "" {
					replaceKeys = true
					singleKey := management.APIKeyEntry{APIKey: apiKey}
					nextMoves = map[int]int{}
					for oi, old := range entry.APIKeyEntries {
						if strings.TrimSpace(old.APIKey) == apiKey {
							singleKey = old
							singleKey.APIKey = apiKey
							nextMoves[oi] = 0
							break
						}
					}
					if len(nextMoves) == 0 {
						for li, legacyKey := range entry.LegacyAPIKeys {
							if strings.TrimSpace(legacyKey) == apiKey {
								nextMoves[len(entry.APIKeyEntries)+li] = 0
								break
							}
						}
					}
					if originalKeyCount > 1 {
						requiresConfirmation = true
					} else if originalKeyCount == 1 {
						firstStored, _ := openAICompatibilityKeyEntry(*entry, 0)
						if strings.TrimSpace(firstStored.APIKey) != apiKey {
							requiresConfirmation = true
							// Copy the sole stored key's per-key settings only when membership
							// confirmation will run (connection mode) or has already succeeded;
							// an unconfirmed legacy replacement stays key-only so a stale caller
							// cannot inherit another key's proxy, pool, weight, or account label.
							if req.isConnection || len(req.ExpectedAuthIndexes) > 0 {
								singleKey = firstStored
								singleKey.APIKey = apiKey
								singleKey.AuthIndex = ""
							}
						}
					}
					nextKeys = []management.APIKeyEntry{singleKey}
				}
				if (req.isConnection && requiresConfirmation) || requiresPositionalAccountConfirmation {
					if err := verifyConnectionMembership(actualTokens, "", req.ExpectedAuthIndexes, true); err != nil {
						return err
					}
					if err := verifyDistinctUnindexedMembers(actualTokens); err != nil {
						return err
					}
				} else if requiresConfirmation && len(req.ExpectedAuthIndexes) > 0 {
					if err := verifyDistinctUnindexedMembers(actualTokens); err != nil {
						return err
					}
				}

				if name != "" {
					entry.Name = name
				}
				if req.AccountID != nil {
					entry.AccountID = strings.TrimSpace(*req.AccountID)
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
				if replaceKeys {
					entry.APIKeyEntries = nextKeys
					entry.LegacyAPIKeys = nil
					keyMoves = nextMoves
				}
				updatedCompat = *entry
				if req.isConnection {
					afterGroupFP = openAICompatGroupFingerprint(h.cipher, *entry)
				}
				return nil
			},
			func(ctx context.Context, _ []management.OpenAICompatibility) error {
				if !req.isConnection {
					newKeyCount := len(updatedCompat.APIKeyEntries) + len(updatedCompat.LegacyAPIKeys)
					layoutChanged := keyMoves != nil && (newKeyCount != oldKeyCount || !isIdentityKeyMoveMap(keyMoves, oldKeyCount))
					return h.applyOpenAICompatibilityMetadata(ctx, id, meta, keyMoves, layoutChanged)
				}
				readCtx, readCancel := context.WithTimeout(ctx, providerReconcileReadTimeout)
				applied, isReadErr, matched := h.verifyCompatUpdateReadback(readCtx, client, index, intent.ExpectedCompatName, intent.ExpectedCompatEndpointFingerprint, intent.ExpectedKeys)
				if !matched && isReadErr {
					applied, _, matched = h.verifyCompatUpdateReadback(readCtx, client, index, intent.ExpectedCompatName, intent.ExpectedCompatEndpointFingerprint, intent.ExpectedKeys)
				}
				readCancel()
				if !matched {
					h.persistPendingConnectionRemapCommittedBestEffort(ctx, intent.ID)
					return newProviderWriteErrorWithCode(http.StatusBadGateway, "the saved connection could not be matched to the credentials CPA reports; reload before retrying", providerMetadataUnverifiedCode)
				}
				effectiveMoves := keyMoves
				if keyMoves != nil {
					effectiveMoves = composeSourceMoves(keyMoves, invertIndexMap(applied))
				}
				layoutChanged := effectiveMoves != nil && (len(intent.ExpectedKeys) != intent.OldSize || !isIdentityKeyMoveMap(effectiveMoves, intent.OldSize))
				extraDocs, err := h.pendingRemapsDocExcluding(intent.ID)
				if err != nil {
					return err
				}
				sqliteCtx, sqliteCancel := context.WithTimeout(context.WithoutCancel(ctx), providerMetadataWriteTimeout)
				defer sqliteCancel()
				if err := h.applyOpenAICompatibilityMetadataWithExtras(sqliteCtx, id, meta, effectiveMoves, layoutChanged, extraDocs); err != nil {
					h.persistPendingConnectionRemapCommittedBestEffort(ctx, intent.ID)
					return err
				}
				h.removePendingConnectionRemapInMemory(intent.ID)
				return nil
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
		if spec.RequiresBaseURL && !req.isConnection && baseURL == "" {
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
		if err := h.mutateConfigKeyProviders(ctx, client, spec, index, req.ExpectedAuthIndex, req.ExpectedAuthIndexes, func(entry management.ConfigAPIKey) ([]management.ConfigAPIKey, error) {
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

func (h *Handler) deleteOpenAICompatibilityConnection(
	ctx context.Context,
	client *management.Client,
	id string,
	expectedName string,
	expectedAuthIndex string,
	expectedAuthIndexes []string,
	audit providerAudit,
) (map[string]any, error) {
	return h.deleteProviderWithGuard(ctx, client, id, true, expectedName, expectedAuthIndex, expectedAuthIndexes, audit)
}

func (h *Handler) deleteProviderWithGuard(
	ctx context.Context,
	client *management.Client,
	id string,
	isConnection bool,
	expectedName string,
	expectedAuthIndex string,
	expectedAuthIndexes []string,
	audit providerAudit,
) (map[string]any, error) {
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
		var intent pendingConnectionRemap
		var deletedCompat management.OpenAICompatibility
		var deletedBeforeFP string
		var deletedGroupFP string
		var requireManualCompatDelete bool
		var beforeCompat []pendingCompatExpectation
		var afterCompat []pendingCompatExpectation
		var nextCompat *pendingCompatExpectation
		var expectedCompatLen *int
		var wasTailCompat bool
		var readGuard management.OpenAICompatibilityGuard
		if err := gatedProviderListWrite(h, ctx, []string{openAICompatibilityFamily},
			func(ctx context.Context) ([]management.OpenAICompatibility, error) {
				if snapErr := h.snapshotProvidersBeforeDelete(ctx, client); snapErr != nil {
					return nil, snapErr
				}
				return client.EditableOpenAICompatibility(ctx)
			},
			func(ctx context.Context, list []management.OpenAICompatibility) error {
				if !isConnection {
					return client.UpdateOpenAICompatibilityWithReadGuard(ctx, list, readGuard, nil)
				}
				err := client.UpdateOpenAICompatibilityWithReadGuard(ctx, list, readGuard, func(baseConfigVersion string) error {
					compatName := strings.TrimSpace(deletedCompat.Name)
					candidate := pendingConnectionRemap{
						Kind:                                  pendingRemapDelete,
						Committed:                             false,
						BaseConfigVersion:                     baseConfigVersion,
						BeforeGroupFingerprint:                deletedBeforeFP,
						TargetFamily:                          openAICompatibilityFamily,
						ExpectedIndex:                         index,
						OldSize:                               1,
						ExpectedFamilyLen:                     expectedCompatLen,
						ExpectedBeforeCompat:                  beforeCompat,
						ExpectedAfterCompat:                   afterCompat,
						ExpectedNextCompat:                    nextCompat,
						WasTailGroup:                          wasTailCompat,
						RequireManualUncommittedDeleteConfirm: requireManualCompatDelete,
						ExpectedCompatName:                    compatName,
						ExpectedCompatEndpointFingerprint:     providerEndpointFingerprint(h.cipher, management.ConfigKeyFamily(openAICompatibilityFamily), deletedCompat.BaseURL),
						ExpectedCompatGroupFingerprint:        deletedGroupFP,
						ExpectedKeys:                          buildPendingRemapKeysForCompat(h.cipher, compatName, deletedCompat),
					}
					if err := h.preparePendingConnectionRemap(ctx, &candidate); err != nil {
						return err
					}
					intent = candidate
					return nil
				})
				if err != nil {
					if intent.ID != "" && isDefinitiveCPARefusal(err) {
						h.discardPendingConnectionRemap(ctx, intent.ID)
					}
					return err
				}
				h.markPendingConnectionRemapCommittedInMemory(intent.ID)
				return nil
			},
			func(list *[]management.OpenAICompatibility) error {
				if index >= len(*list) {
					return newProviderWriteError(http.StatusNotFound, "provider index out of bounds")
				}
				readGuard = management.ExtractOpenAICompatibilityGuard(*list)
				if isConnection || expectedName != "" || expectedAuthIndex != "" || len(expectedAuthIndexes) > 0 {
					entry := (*list)[index]
					if err := (patchProviderStatusRequest{ExpectedName: expectedName}).verifyName(entry.Name); err != nil {
						return err
					}
					if err := verifyConnectionMembership(h.openAICompatMemberTokens(entry), expectedAuthIndex, expectedAuthIndexes, isConnection); err != nil {
						return err
					}
				}
				if isConnection {
					entry := (*list)[index]
					deletedCompat = entry
					deletedBeforeFP = openAICompatGroupFingerprint(h.cipher, entry)
					deletedGroupFP = openAICompatPendingRemapGroupToken(h.cipher, entry)
					deletedName := strings.TrimSpace(entry.Name)
					deletedEndpointFP := providerEndpointFingerprint(h.cipher, management.ConfigKeyFamily(openAICompatibilityFamily), entry.BaseURL)
					requireManualCompatDelete = len(entry.APIKeyEntries) == 0 && len(entry.LegacyAPIKeys) == 0
					for _, k := range entry.APIKeyEntries {
						if strings.TrimSpace(k.APIKey) == "" {
							requireManualCompatDelete = true
							break
						}
					}
					for pos, other := range *list {
						if pos == index {
							continue
						}
						otherGroupFP := openAICompatPendingRemapGroupToken(h.cipher, other)
						if (deletedGroupFP != "" && otherGroupFP == deletedGroupFP) ||
							(strings.TrimSpace(other.Name) == deletedName &&
								providerEndpointFingerprint(h.cipher, management.ConfigKeyFamily(openAICompatibilityFamily), other.BaseURL) == deletedEndpointFP) {
							requireManualCompatDelete = true
							break
						}
					}
					remainingLen := len(*list) - 1
					expectedCompatLen = &remainingLen
					if index > 0 {
						beforeCompat = make([]pendingCompatExpectation, index)
						for pos := 0; pos < index; pos++ {
							prevEntry := (*list)[pos]
							prevName := strings.TrimSpace(prevEntry.Name)
							beforeCompat[pos] = pendingCompatExpectation{
								Name:                prevName,
								EndpointFingerprint: providerEndpointFingerprint(h.cipher, management.ConfigKeyFamily(openAICompatibilityFamily), prevEntry.BaseURL),
								GroupFingerprint:    openAICompatPendingRemapGroupToken(h.cipher, prevEntry),
								Keys:                buildPendingRemapKeysForCompat(h.cipher, prevName, prevEntry),
							}
						}
					}
					if index+1 < len(*list) {
						afterCompat = make([]pendingCompatExpectation, len(*list)-(index+1))
						for pos := index + 1; pos < len(*list); pos++ {
							afterEntry := (*list)[pos]
							afterName := strings.TrimSpace(afterEntry.Name)
							afterCompat[pos-(index+1)] = pendingCompatExpectation{
								Name:                afterName,
								EndpointFingerprint: providerEndpointFingerprint(h.cipher, management.ConfigKeyFamily(openAICompatibilityFamily), afterEntry.BaseURL),
								GroupFingerprint:    openAICompatPendingRemapGroupToken(h.cipher, afterEntry),
								Keys:                buildPendingRemapKeysForCompat(h.cipher, afterName, afterEntry),
							}
						}
						nextCopy := afterCompat[0]
						nextCompat = &nextCopy
					} else {
						wasTailCompat = true
					}
				}
				*list = append(append([]management.OpenAICompatibility{}, (*list)[:index]...), (*list)[index+1:]...)
				return nil
			},
			func(ctx context.Context, _ []management.OpenAICompatibility) error {
				if !isConnection {
					return h.shiftProviderMetadataAfterDelete(ctx, idPrefixForFamily(family), index)
				}
				readCtx, readCancel := context.WithTimeout(ctx, providerReconcileReadTimeout)
				isReadErr, matched := h.verifyCompatDeleteReadback(readCtx, client, index, intent.ExpectedBeforeCompat, intent.ExpectedAfterCompat, intent.ExpectedNextCompat, intent.WasTailGroup)
				if !matched && isReadErr {
					_, matched = h.verifyCompatDeleteReadback(readCtx, client, index, intent.ExpectedBeforeCompat, intent.ExpectedAfterCompat, intent.ExpectedNextCompat, intent.WasTailGroup)
				}
				readCancel()
				if !matched {
					h.persistPendingConnectionRemapCommittedBestEffort(ctx, intent.ID)
					return newProviderWriteErrorWithCode(http.StatusBadGateway, "the deleted connection could not be verified against the credentials CPA reports; reload before retrying", providerMetadataUnverifiedCode)
				}
				extraDocs, err := h.pendingRemapsDocExcluding(intent.ID)
				if err != nil {
					return err
				}
				sqliteCtx, sqliteCancel := context.WithTimeout(context.WithoutCancel(ctx), providerMetadataWriteTimeout)
				defer sqliteCancel()
				if err := h.shiftProviderMetadataAfterDeleteWithExtras(sqliteCtx, idPrefixForFamily(family), index, extraDocs); err != nil {
					h.persistPendingConnectionRemapCommittedBestEffort(ctx, intent.ID)
					return err
				}
				h.removePendingConnectionRemapInMemory(intent.ID)
				return nil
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
		if err := h.deleteConfigKeyProvider(ctx, client, spec, index, expectedAuthIndex, expectedAuthIndexes, func(ctx context.Context, _ []management.ConfigAPIKey) error {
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
