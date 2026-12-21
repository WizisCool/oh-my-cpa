package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
)

// The openai-compatibility append helper builds the new entry against the list as it
// exists inside the write window, so an append cannot be based on a stale length.
func (h *Handler) appendOpenAICompatibilityGated(
	ctx context.Context,
	client *management.Client,
	entry management.OpenAICompatibility,
	afterUpdate func(context.Context, []management.OpenAICompatibility) error,
) ([]management.OpenAICompatibility, error) {
	var updated []management.OpenAICompatibility
	err := gatedProviderListWrite(h, ctx, []string{openAICompatibilityFamily},
		func(ctx context.Context) ([]management.OpenAICompatibility, error) {
			return client.EditableOpenAICompatibility(ctx)
		},
		func(ctx context.Context, list []management.OpenAICompatibility) error {
			return client.UpdateOpenAICompatibility(ctx, list)
		},
		func(list *[]management.OpenAICompatibility) error {
			updated = append(append([]management.OpenAICompatibility{}, *list...), entry)
			*list = updated
			return nil
		},
		afterUpdate)
	return updated, err
}

// The helpers below run one config API-key family's read-modify-write inside the
// console's provider write window. They are family-agnostic on purpose: the
// family is a runtime value, so a new credential list needs no new code path.

// appendConfigKeyProviders saves every submitted credential as one CPA v8
// configuration group in a single write window, persisting a write-ahead remap
// intent before patching CPA, verifying the created single stored group (and
// Vertex OpenAPI policy) via post-write readback, and committing local
// metadata + clearing the intent in one atomic SQLite transaction.
func (h *Handler) appendConfigKeyProviders(
	ctx context.Context,
	client *management.Client,
	spec providerConfigFamilySpec,
	group management.StoredConfigKeyGroup,
	expectedEntries []management.ConfigAPIKey,
	meta providerMetadataEdit,
) ([]string, error) {
	expectedKeys := buildPendingRemapKeysForNative(h.cipher, spec.Family, expectedEntries)
	expectedVertex := buildPendingVertexExpectations(h.cipher, spec.Family, expectedEntries)
	var createdIDs []string
	var intent pendingConnectionRemap
	err := gatedProviderListWrite(h, ctx, []string{string(spec.Family)},
		func(context.Context) (struct{}, error) { return struct{}{}, nil },
		func(ctx context.Context, _ struct{}) error {
			_, err := client.AppendConfigKeyGroup(ctx, spec.Family, group, func(existing []management.ConfigAPIKey) error {
				return verifyConfigProviderKeys(spec.Family, existing, expectedEntries, -1)
			}, func(baseConfigVersion string) error {
				candidate := pendingConnectionRemap{
					Kind:                  pendingRemapCreate,
					Committed:             false,
					BaseConfigVersion:     baseConfigVersion,
					AfterGroupFingerprint: storedConfigKeyGroupFingerprint(h.cipher, group),
					TargetFamily:          string(spec.Family),
					ExpectedKeys:          expectedKeys,
					ExpectedVertex:        expectedVertex,
					Edit:                  persistedEditFrom(meta),
				}
				if err := h.preparePendingConnectionRemap(ctx, &candidate); err != nil {
					return err
				}
				intent = candidate
				return nil
			})
			if err != nil {
				mapped := providerConnectionError(err)
				if intent.ID != "" && isDefinitiveCPARefusal(mapped) {
					h.discardPendingConnectionRemap(ctx, intent.ID)
				}
				return mapped
			}
			h.markPendingConnectionRemapCommittedInMemory(intent.ID)
			return nil
		},
		func(*struct{}) error { return nil },
		func(ctx context.Context, _ struct{}) error {
			readCtx, readCancel := context.WithTimeout(ctx, providerReconcileReadTimeout)
			actualStart, applied, isReadErr, matched := h.verifyNativeTailReadback(readCtx, client, spec, expectedKeys, expectedVertex, false)
			if !matched && isReadErr {
				actualStart, applied, _, matched = h.verifyNativeTailReadback(readCtx, client, spec, expectedKeys, expectedVertex, false)
			}
			readCancel()
			if !matched {
				h.persistPendingConnectionRemapCommittedBestEffort(ctx, intent.ID)
				return newProviderWriteErrorWithCode(
					http.StatusBadGateway,
					"the created connection could not be matched to the credentials CPA reports; reload before retrying",
					providerMetadataUnverifiedCode,
				)
			}
			createdIDs = make([]string, len(applied))
			for pos := range createdIDs {
				createdIDs[pos] = fmt.Sprintf("%s%d", spec.IDPrefix, actualStart+pos)
			}
			extraDocs, err := h.pendingRemapsDocExcluding(intent.ID)
			if err != nil {
				return err
			}
			sqliteCtx, sqliteCancel := context.WithTimeout(context.WithoutCancel(ctx), providerMetadataWriteTimeout)
			defer sqliteCancel()
			if err := h.applyProviderMetadataForIDsWithExtras(sqliteCtx, "", createdIDs, meta, extraDocs); err != nil {
				h.persistPendingConnectionRemapCommittedBestEffort(ctx, intent.ID)
				return err
			}
			h.removePendingConnectionRemapInMemory(intent.ID)
			return nil
		})
	if err != nil {
		return nil, err
	}
	return createdIDs, nil
}

// mutateConfigKeyProviders keeps the edited row's position and appends its new
// credentials. Appending leaves every neighbouring positional identity intact.
func (h *Handler) mutateConfigKeyProviders(
	ctx context.Context,
	client *management.Client,
	spec providerConfigFamilySpec,
	index int,
	expectedAuthIndex string,
	expectedAuthIndexes []string,
	apply func(management.ConfigAPIKey) ([]management.ConfigAPIKey, error),
	afterUpdate func(context.Context, []management.ConfigAPIKey, int) error,
) error {
	added := 0
	var readGuard management.ConfigAPIKeyFamilyGuard
	return gatedProviderListWrite(h, ctx, []string{string(spec.Family)},
		func(ctx context.Context) ([]management.ConfigAPIKey, error) {
			return client.EditableConfigAPIKeys(ctx, spec.Family)
		},
		func(ctx context.Context, list []management.ConfigAPIKey) error {
			return updateConfigKeysAndVerifyVertexPolicyWithGuard(ctx, client, spec.Family, list, readGuard)
		},
		func(list *[]management.ConfigAPIKey) error {
			if index >= len(*list) {
				return newProviderWriteError(http.StatusNotFound, "provider index out of bounds")
			}
			if err := h.verifyFlatNativeIdentity(spec.Family, *list, index, expectedAuthIndex, expectedAuthIndexes); err != nil {
				return err
			}
			if err := h.persistSharedAuthIndexes(ctx); err != nil {
				return err
			}
			readGuard = management.ExtractConfigAPIKeyFamilyGuard(spec.Family, *list)
			original := (*list)[index]
			entries, err := apply(original)
			if err != nil {
				return err
			}
			if err := verifyConfigProviderKeys(spec.Family, *list, entries, index); err != nil {
				return err
			}
			others := make([]management.ConfigAPIKey, 0, len(*list)-1)
			others = append(others, (*list)[:index]...)
			others = append(others, (*list)[index+1:]...)
			if hasIndistinguishableVisibleSibling(spec.Family, entries, others) {
				return newProviderWriteErrorWithCode(
					http.StatusConflict,
					"this change would make two visible connections in this family identical; disambiguate them before saving",
					providerStaleIdentityCode,
				)
			}
			conflict, err := management.WouldAlterHiddenDuplicateProjection(spec.Family, *list, index, entries)
			if err != nil {
				return err
			}
			if conflict {
				return newProviderWriteErrorWithCode(
					http.StatusConflict,
					"this credential has a hidden duplicate in CPA's stored configuration; remove the duplicate in config.yaml before making this change",
					providerHiddenDuplicateConflictCode,
				)
			}
			(*list)[index] = entries[0]
			*list = append(*list, entries[1:]...)
			added = len(entries) - 1
			return nil
		},
		func(ctx context.Context, list []management.ConfigAPIKey) error { return afterUpdate(ctx, list, added) })
}

// deleteConfigKeyProvider removes one credential at index.
func (h *Handler) deleteConfigKeyProvider(
	ctx context.Context,
	client *management.Client,
	spec providerConfigFamilySpec,
	index int,
	expectedAuthIndex string,
	expectedAuthIndexes []string,
	afterUpdate func(context.Context, []management.ConfigAPIKey) error,
) error {
	var readGuard management.ConfigAPIKeyFamilyGuard
	return gatedProviderListWrite(h, ctx, []string{string(spec.Family)},
		func(ctx context.Context) ([]management.ConfigAPIKey, error) {
			if snapErr := h.snapshotProvidersBeforeDelete(ctx, client); snapErr != nil {
				return nil, snapErr
			}
			return client.EditableConfigAPIKeys(ctx, spec.Family)
		},
		func(ctx context.Context, list []management.ConfigAPIKey) error {
			return updateConfigKeysAndVerifyVertexPolicyWithGuard(ctx, client, spec.Family, list, readGuard)
		},
		func(list *[]management.ConfigAPIKey) error {
			if index >= len(*list) {
				return newProviderWriteError(http.StatusNotFound, "provider index out of bounds")
			}
			if err := h.verifyFlatNativeIdentity(spec.Family, *list, index, expectedAuthIndex, expectedAuthIndexes); err != nil {
				return err
			}
			if err := h.persistSharedAuthIndexes(ctx); err != nil {
				return err
			}
			readGuard = management.ExtractConfigAPIKeyFamilyGuard(spec.Family, *list)
			if management.HasHiddenDuplicateTwin(spec.Family, (*list)[index]) {
				return newProviderWriteErrorWithCode(
					http.StatusConflict,
					"this credential has a hidden duplicate in CPA's stored configuration; remove the duplicate in config.yaml before deleting it",
					providerHiddenDuplicateConflictCode,
				)
			}
			*list = append(append([]management.ConfigAPIKey{}, (*list)[:index]...), (*list)[index+1:]...)
			return nil
		},
		afterUpdate)
}

// Vertex routing policies retain explicit false and alias-specific inheritance.
// Verify the stored configuration, not runtime inference or model-name detection.
func updateConfigKeysAndVerifyVertexPolicy(ctx context.Context, client *management.Client, family management.ConfigKeyFamily, requested []management.ConfigAPIKey) error {
	return updateConfigKeysAndVerifyVertexPolicyWithGuard(ctx, client, family, requested, management.ConfigAPIKeyFamilyGuard{})
}

func updateConfigKeysAndVerifyVertexPolicyWithGuard(ctx context.Context, client *management.Client, family management.ConfigKeyFamily, requested []management.ConfigAPIKey, readGuard management.ConfigAPIKeyFamilyGuard) error {
	if err := client.UpdateConfigAPIKeysWithReadGuard(ctx, family, requested, readGuard); err != nil {
		return err
	}
	return verifyVertexProviderKeySlice(ctx, client, family, 0, requested, true)
}

func verifyVertexProviderKeySlice(ctx context.Context, client *management.Client, family management.ConfigKeyFamily, start int, requested []management.ConfigAPIKey, isTailAppend bool) error {
	if family != management.ConfigFamilyVertex {
		return nil
	}
	failed := func() error {
		return newProviderWriteError(http.StatusBadGateway, "Vertex OpenAPI settings could not be verified; reload before retrying")
	}
	current, err := client.EditableConfigAPIKeys(ctx, family)
	if err != nil {
		return failed()
	}
	if start < 0 || start+len(requested) > len(current) {
		return failed()
	}
	if isTailAppend && len(current) != start+len(requested) {
		return failed()
	}
	for index, expected := range requested {
		actual := current[start+index]
		if actual.APIKey != expected.APIKey || !equalOptionalBool(actual.OpenAPI, expected.OpenAPI) || strings.TrimSpace(actual.OpenAPILocation) != strings.TrimSpace(expected.OpenAPILocation) || len(actual.Models) != len(expected.Models) {
			return failed()
		}
		for position, model := range expected.Models {
			observed := actual.Models[position]
			if observed.Name != model.Name || observed.Alias != model.Alias || !equalOptionalBool(observed.OpenAPI, model.OpenAPI) {
				return failed()
			}
		}
	}
	return nil
}
