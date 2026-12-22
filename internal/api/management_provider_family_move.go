package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"strings"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
)

func (h *Handler) moveProviderFamily(ctx context.Context, client *management.Client, id, sourceFamily, targetFamily string, index int, req SaveProviderRequest, audit providerAudit) (map[string]any, error) {
	spec, isConfigFamily := lookupProviderConfigFamily(targetFamily)
	if targetFamily != openAICompatibilityFamily && !isConfigFamily {
		return nil, newProviderWriteError(http.StatusBadRequest, "unsupported provider family")
	}
	if spec.RequiresBaseURL && (!req.isConnection || sourceFamily == openAICompatibilityFamily) && strings.TrimSpace(req.BaseURL) == "" {
		return nil, newProviderWriteError(http.StatusBadRequest, "base URL is required for this provider family")
	}
	meta, err := h.resolveProviderMetadataEdit(strings.TrimSpace(req.Name), req)
	if err != nil {
		return nil, err
	}
	models, err := editedProviderModels(targetFamily, req)
	if err != nil {
		return nil, err
	}
	policy, err := resolveProviderPolicyEdit(targetFamily, req)
	if err != nil {
		return nil, err
	}
	details := map[string]any{"source_family": sourceFamily, "family": targetFamily}
	if err := audit("provider.update", "provider", id, "attempt", details); err != nil {
		return nil, newProviderWriteError(http.StatusInternalServerError, "audit failure; provider update aborted")
	}

	ids := []string{}
	sourceCount := 1
	var intent pendingConnectionRemap
	// Nil keyMoves signals an ungrouped legacy move; a non-nil map (including an
	// empty map when every credential was replaced) signals a grouped connection
	// move whose balance pin and credential overlays follow retained keys.
	var keyMoves map[int]int
	if req.isConnection {
		keyMoves = map[int]int{}
	}

	err = gatedProviderListWrite(h, ctx, []string{sourceFamily, targetFamily},
		func(context.Context) (struct{}, error) { return struct{}{}, nil },
		func(ctx context.Context, _ struct{}) error {
			_, _, err := client.MoveProviderFamily(ctx, sourceFamily, targetFamily, index, req.isConnection, func(source management.ProviderFamilyEntry) (management.ProviderFamilyEntry, error) {
				if source.Group != nil {
					sourceCount = len(source.Keys)
				}
				return h.convertProviderFamily(source, sourceFamily, targetFamily, req, models, policy, keyMoves)
			}, func(baseConfigVersion string, source, converted management.ProviderFamilyEntry) error {
				if req.isConnection && source.Group != nil {
					destCount := 1
					if converted.Group != nil {
						destCount = len(converted.Group.RawKeys)
					}
					if err := h.verifyGroupedBalanceKeyAmbiguityPreserved(ctx, idPrefixForFamily(sourceFamily), index, len(source.Keys), destCount, keyMoves, meta); err != nil {
						return err
					}
				}
				beforeSourceFP := ""
				if source.Group != nil {
					beforeSourceFP = storedConfigKeyGroupFingerprint(h.cipher, *source.Group)
				} else if source.Compatibility != nil {
					beforeSourceFP = openAICompatGroupFingerprint(h.cipher, *source.Compatibility)
				}
				candidate := pendingConnectionRemap{
					Kind:                         pendingRemapMove,
					Committed:                    false,
					BaseConfigVersion:            baseConfigVersion,
					BeforeSourceGroupFingerprint: beforeSourceFP,
					SourceFamily:                 sourceFamily,
					SourceID:                     id,
					SourceCount:                  sourceCount,
					TargetFamily:                 targetFamily,
					IsGroupedMove:                req.isConnection,
					Positions:                    maps.Clone(keyMoves),
					Edit:                         persistedEditFrom(meta),
				}
				if converted.Compatibility != nil {
					compatName := strings.TrimSpace(converted.Compatibility.Name)
					candidate.ExpectedCompatName = compatName
					candidate.ExpectedCompatEndpointFingerprint = providerEndpointFingerprint(h.cipher, management.ConfigKeyFamily(openAICompatibilityFamily), converted.Compatibility.BaseURL)
					candidate.ExpectedKeys = buildPendingRemapKeysForCompat(h.cipher, compatName, *converted.Compatibility)
				} else {
					expectedEntries, err := expectedEntriesFromMoveTarget(converted)
					if err != nil {
						return err
					}
					if converted.Group != nil {
						candidate.AfterGroupFingerprint = storedConfigKeyGroupFingerprint(h.cipher, *converted.Group)
					}
					candidate.ExpectedKeys = buildPendingRemapKeysForNative(h.cipher, spec.Family, expectedEntries)
					candidate.ExpectedVertex = buildPendingVertexExpectations(h.cipher, spec.Family, expectedEntries)
				}
				if err := h.persistSharedAuthIndexes(ctx); err != nil {
					return err
				}
				if err := h.preparePendingConnectionRemap(ctx, &candidate); err != nil {
					return err
				}
				intent = candidate
				return nil
			})
			if err != nil {
				mapped := err
				if errors.Is(err, management.ErrProviderNotFound) {
					mapped = newProviderWriteError(http.StatusNotFound, err.Error())
				} else if errors.Is(err, management.ErrProviderHiddenDuplicateConflict) {
					mapped = providerConnectionError(err)
				} else if errors.Is(err, management.ErrProviderSourceConflict) {
					mapped = newProviderWriteErrorWithCode(http.StatusConflict, err.Error(), providerStaleIdentityCode)
				} else if errors.Is(err, management.ErrProviderDestinationConflict) {
					mapped = newProviderWriteError(http.StatusConflict, err.Error())
				}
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
			if targetFamily == openAICompatibilityFamily {
				actualStart, applied, isReadErr, matched := h.verifyCompatTailReadback(readCtx, client, intent.ExpectedCompatName, intent.ExpectedCompatEndpointFingerprint, intent.ExpectedKeys)
				if !matched && isReadErr {
					actualStart, applied, _, matched = h.verifyCompatTailReadback(readCtx, client, intent.ExpectedCompatName, intent.ExpectedCompatEndpointFingerprint, intent.ExpectedKeys)
				}
				readCancel()
				if !matched {
					h.persistPendingConnectionRemapCommittedBestEffort(ctx, intent.ID)
					return newProviderWriteErrorWithCode(
						http.StatusBadGateway,
						"the moved connection could not be matched to the credentials CPA reports; reload before retrying",
						providerMetadataUnverifiedCode,
					)
				}
				ids = []string{fmt.Sprintf("%s%d", openAICompatIDPrefix, actualStart)}
				effectiveKeyMoves := keyMoves
				if req.isConnection {
					effectiveKeyMoves = composeSourceMoves(keyMoves, invertIndexMap(applied))
				}
				extraDocs, err := h.pendingRemapsDocExcluding(intent.ID)
				if err != nil {
					return err
				}
				sqliteCtx, sqliteCancel := context.WithTimeout(context.WithoutCancel(ctx), providerMetadataWriteTimeout)
				defer sqliteCancel()
				if err := h.moveProviderMetadataWithExtras(sqliteCtx, id, sourceCount, ids, effectiveKeyMoves, meta, extraDocs); err != nil {
					h.persistPendingConnectionRemapCommittedBestEffort(ctx, intent.ID)
					return err
				}
				h.removePendingConnectionRemapInMemory(intent.ID)
				return nil
			}
			actualStart, applied, isReadErr, matched := h.verifyNativeTailReadback(readCtx, client, spec, intent.ExpectedKeys, intent.ExpectedVertex, !req.isConnection)
			if !matched && isReadErr {
				actualStart, applied, _, matched = h.verifyNativeTailReadback(readCtx, client, spec, intent.ExpectedKeys, intent.ExpectedVertex, !req.isConnection)
			}
			readCancel()
			if !matched {
				h.persistPendingConnectionRemapCommittedBestEffort(ctx, intent.ID)
				return newProviderWriteErrorWithCode(
					http.StatusBadGateway,
					"the moved connection could not be matched to the credentials CPA reports; reload before retrying",
					providerMetadataUnverifiedCode,
				)
			}
			ids = make([]string, len(applied))
			for pos := range ids {
				ids[pos] = fmt.Sprintf("%s%d", spec.IDPrefix, actualStart+pos)
			}
			effectiveKeyMoves := keyMoves
			if req.isConnection {
				effectiveKeyMoves = composeSourceMoves(keyMoves, invertIndexMap(applied))
			}
			extraDocs, err := h.pendingRemapsDocExcluding(intent.ID)
			if err != nil {
				return err
			}
			sqliteCtx, sqliteCancel := context.WithTimeout(context.WithoutCancel(ctx), providerMetadataWriteTimeout)
			defer sqliteCancel()
			if err := h.moveProviderMetadataWithExtras(sqliteCtx, id, sourceCount, ids, effectiveKeyMoves, meta, extraDocs); err != nil {
				h.persistPendingConnectionRemapCommittedBestEffort(ctx, intent.ID)
				return err
			}
			h.removePendingConnectionRemapInMemory(intent.ID)
			return nil
		})
	if err != nil {
		h.notifyPricingAfterPartialCommit(err)
		_ = audit("provider.update", "provider", id, "failure", details)
		return nil, err
	}
	_ = audit("provider.update", "provider", id, "success", details)
	if h.pricing != nil {
		h.pricing.NotifyModelsChanged()
	}
	return map[string]any{"status": "ok", "id": ids[0], "ids": ids, "family": targetFamily}, nil
}

func expectedEntriesFromMoveTarget(target management.ProviderFamilyEntry) ([]management.ConfigAPIKey, error) {
	if target.Group != nil {
		entries := make([]management.ConfigAPIKey, 0, len(target.Group.RawKeys))
		for _, rk := range target.Group.RawKeys {
			eff, err := effectiveConfigAPIKeyFromRaw(target.Group.RawGroup, rk)
			if err != nil {
				return nil, err
			}
			entries = append(entries, eff)
		}
		return entries, nil
	}
	return target.Keys, nil
}

type submittedMoveKey struct {
	entry         SaveProviderKeyEntry
	apiKey        string
	sourceIndex   int
	secretRotated bool
}

func (h *Handler) convertProviderFamily(
	source management.ProviderFamilyEntry,
	sourceFamily string,
	targetFamily string,
	req SaveProviderRequest,
	models []editedProviderModel,
	policy providerPolicyEdit,
	keyMoves map[int]int,
) (management.ProviderFamilyEntry, error) {
	// Grouped connection moves operate directly on stored v8 groups so group
	// defaults, per-key override provenance, and compatibility checks are never
	// lost through flattening.
	if source.Group != nil {
		return h.convertStoredGroupMove(source, management.ConfigKeyFamily(sourceFamily), targetFamily, req, models, policy, keyMoves)
	}
	if source.Compatibility != nil && req.isConnection && targetFamily != openAICompatibilityFamily {
		return h.convertCompatibilityToConfigGroupMove(source.Compatibility, targetFamily, req, models, policy, keyMoves)
	}
	return h.convertLegacyProviderFamily(source, sourceFamily, targetFamily, req, models, policy, keyMoves)
}

func resolveMoveKeys(req SaveProviderRequest, originalKeys []string) ([]submittedMoveKey, bool, error) {
	submitted := req.Keys
	if len(submitted) == 0 {
		if strings.TrimSpace(req.APIKey) != "" {
			submitted = []SaveProviderKeyEntry{{APIKey: req.APIKey}}
		} else {
			for i, apiKey := range originalKeys {
				idx := i
				submitted = append(submitted, SaveProviderKeyEntry{APIKey: apiKey, SourceIndex: &idx})
			}
		}
	}
	out := make([]submittedMoveKey, 0, len(submitted))
	seen := make(map[string]bool, len(submitted))
	usedOriginal := make(map[int]bool, len(originalKeys))
	anySecretRotated := false

	for pos, item := range submitted {
		apiKey := strings.TrimSpace(item.APIKey)
		matchedOriginal := -1
		if item.SourceIndex != nil {
			idx := *item.SourceIndex
			if idx < 0 || idx >= len(originalKeys) {
				return nil, false, newProviderWriteErrorWithCode(http.StatusConflict, "the source key no longer exists", providerStaleIdentityCode)
			}
			matchedOriginal = idx
			if apiKey == "" {
				apiKey = strings.TrimSpace(originalKeys[idx])
			}
		} else {
			if apiKey == "" && pos < len(originalKeys) {
				apiKey = strings.TrimSpace(originalKeys[pos])
			}
			if apiKey != "" {
				for idx, existing := range originalKeys {
					if !usedOriginal[idx] && strings.TrimSpace(existing) == apiKey {
						matchedOriginal = idx
						break
					}
				}
			}
		}
		if apiKey == "" {
			return nil, false, newProviderWriteErrorWithCode(http.StatusBadRequest, "every credential needs an API key when changing protocol", providerKeyRequiredCode)
		}
		if seen[apiKey] {
			return nil, false, newProviderWriteErrorWithCode(http.StatusBadRequest, "duplicate API keys cannot be moved to another protocol", providerDuplicateKeyCode)
		}
		seen[apiKey] = true
		secretRotated := false
		if matchedOriginal >= 0 {
			if usedOriginal[matchedOriginal] {
				return nil, false, newProviderWriteErrorWithCode(http.StatusBadRequest, "duplicate source keys cannot be moved to another protocol", providerDuplicateKeyCode)
			}
			usedOriginal[matchedOriginal] = true
			if apiKey != strings.TrimSpace(originalKeys[matchedOriginal]) {
				secretRotated = true
				anySecretRotated = true
			}
		}
		out = append(out, submittedMoveKey{
			entry:         item,
			apiKey:        apiKey,
			sourceIndex:   matchedOriginal,
			secretRotated: secretRotated,
		})
	}
	if len(out) == 0 {
		return nil, false, newProviderWriteErrorWithCode(http.StatusBadRequest, "an API key is required when changing protocol", providerKeyRequiredCode)
	}
	requiresConfirmation := len(usedOriginal) < len(originalKeys) || anySecretRotated
	return out, requiresConfirmation, nil
}

// convertStoredGroupMove migrates an entire stored native CPA v8 group to
// either openai-compatibility or another native family, checking membership and
// destination representability directly against the stored group and raw keys
// BEFORE any shared policy or conversion is applied.
func (h *Handler) convertStoredGroupMove(
	source management.ProviderFamilyEntry,
	sourceFamily management.ConfigKeyFamily,
	targetFamily string,
	req SaveProviderRequest,
	models []editedProviderModel,
	policy providerPolicyEdit,
	keyMoves map[int]int,
) (management.ProviderFamilyEntry, error) {
	liveGroup := source.Keys
	storedGroup := *source.Group
	actualTokens, scopedTokens, liveAuthIndexes, hasSharedAuthIndex, hasIndistinguishableSibling := h.configKeysMemberTokens(sourceFamily, liveGroup, source.OtherKeys)
	if err := verifyNativeConnectionMembership(actualTokens, scopedTokens, liveAuthIndexes, hasSharedAuthIndex, hasIndistinguishableSibling, req.ExpectedAuthIndex, req.ExpectedAuthIndexes, false); err != nil {
		return management.ProviderFamilyEntry{}, err
	}

	originalAPIKeys := make([]string, len(liveGroup))
	for i, k := range liveGroup {
		originalAPIKeys[i] = k.APIKey
	}
	// When req.Keys is empty, preserve each key's effective account ID, proxy and weight.
	effectiveReq := req
	if len(effectiveReq.Keys) == 0 && strings.TrimSpace(effectiveReq.APIKey) == "" {
		for i, k := range liveGroup {
			idx := i
			effectiveReq.Keys = append(effectiveReq.Keys, SaveProviderKeyEntry{
				SourceIndex: &idx,
				APIKey:      k.APIKey,
				AccountID:   optionalString(k.AccountID),
				ProxyURL:    k.ProxyURL,
				Weight:      k.Weight,
			})
		}
	}
	resolved, requiresConfirmation, err := resolveMoveKeys(effectiveReq, originalAPIKeys)
	if err != nil {
		return management.ProviderFamilyEntry{}, err
	}
	for _, item := range resolved {
		if item.sourceIndex >= 0 && strings.TrimSpace(item.entry.APIKey) == "" && item.entry.AccountID != nil &&
			strings.TrimSpace(*item.entry.AccountID) != strings.TrimSpace(liveGroup[item.sourceIndex].AccountID) {
			requiresConfirmation = true
			break
		}
	}
	if requiresConfirmation {
		if err := verifyNativeConnectionMembership(actualTokens, scopedTokens, liveAuthIndexes, hasSharedAuthIndex, hasIndistinguishableSibling, req.ExpectedAuthIndex, req.ExpectedAuthIndexes, true); err != nil {
			return management.ProviderFamilyEntry{}, err
		}
		if err := verifyDistinctUnindexedMembers(actualTokens); err != nil {
			return management.ProviderFamilyEntry{}, err
		}
	}

	allDisabled := len(liveGroup) > 0
	for _, k := range liveGroup {
		allDisabled = allDisabled && management.IsExcludedAll(k.ExcludedModels)
	}

	if keyMoves != nil {
		for destIdx, item := range resolved {
			if item.sourceIndex >= 0 {
				keyMoves[item.sourceIndex] = destIdx
			}
		}
	}

	if targetFamily == openAICompatibilityFamily {
		if err := verifyStoredGroupMovableToCompatibility(sourceFamily, storedGroup, liveGroup, resolved, req, allDisabled); err != nil {
			return management.ProviderFamilyEntry{}, err
		}
		return buildCompatibilityFromStoredGroup(storedGroup, liveGroup, resolved, req, models, policy, allDisabled)
	}
	return buildNativeGroupFromStoredGroup(storedGroup, liveGroup, resolved, targetFamily, req, models, policy, allDisabled)
}

// verifyStoredGroupMovableToCompatibility inspects the untouched stored group
// and per-key raw overrides before any conversion or shared policy rewrite,
// refusing migrations that openai-compatibility cannot represent without data loss.
func verifyStoredGroupMovableToCompatibility(
	sourceFamily management.ConfigKeyFamily,
	storedGroup management.StoredConfigKeyGroup,
	liveGroup []management.ConfigAPIKey,
	resolved []submittedMoveKey,
	req SaveProviderRequest,
	allDisabled bool,
) error {
	retained := make([]int, 0, len(resolved))
	for _, item := range resolved {
		if item.sourceIndex >= 0 {
			retained = append(retained, item.sourceIndex)
		}
	}
	if len(retained) == 0 {
		return nil
	}

	// 1. Mixed enabled states cannot be represented by a single provider disabled flag.
	if req.Disabled == allDisabled && len(retained) > 1 {
		firstDisabled := management.IsExcludedAll(liveGroup[retained[0]].ExcludedModels)
		for _, idx := range retained[1:] {
			if management.IsExcludedAll(liveGroup[idx].ExcludedModels) != firstDisabled {
				return newProviderWriteErrorWithCode(http.StatusBadRequest, "mixed key enabled states cannot be represented in OpenAI compatibility; unify key status before changing protocol", providerMixedKeyStatusCode)
			}
		}
	}

	// 2. Model exclusions (other than the disabled "*" marker) have no representation
	// in CPA's OpenAICompatibility schema.
	for _, idx := range retained {
		if len(management.SetExcludedAll(liveGroup[idx].ExcludedModels, false)) > 0 {
			return newProviderWriteErrorWithCode(http.StatusBadRequest, "model exclusions cannot be represented in OpenAI compatibility; clear them before changing protocol", providerModelExclusionsCode)
		}
	}

	// 3. Per-key runtime policies (disable-cooling, request-retry, request-scoped-errors):
	// compare untouched effective policies across retained keys AND against group
	// defaults before applying req.RuntimePolicy.
	groupDefaults, _, err := liveGroup[0].StoredGroupDefaults()
	if err != nil {
		return err
	}
	firstKey := liveGroup[retained[0]]
	for _, idx := range retained {
		k := liveGroup[idx]
		rawKey := storedGroup.RawKeys[idx]
		if !sameKeyRuntimePolicy(firstKey, k) {
			return newProviderWriteErrorWithCode(http.StatusBadRequest, "distinct per-key retry or cooling policies cannot be represented in OpenAI compatibility", providerDistinctPolicyCode)
		}
		if hasDistinctRawKeyPolicyOverride(rawKey, k, groupDefaults) {
			return newProviderWriteErrorWithCode(http.StatusBadRequest, "per-key retry or cooling policy overrides cannot be represented in OpenAI compatibility", providerDistinctPolicyCode)
		}
	}

	// 4. Per-key base-url, headers, prefix, priority, or models overrides cannot
	// be represented in CPA's OpenAICompatibilityAPIKey schema.
	for _, idx := range retained {
		rawKey := storedGroup.RawKeys[idx]
		if hasUnsupportedCompatibilityKeyOverrides(sourceFamily, rawKey, storedGroup.RawGroup, req.BaseURL) {
			return newProviderWriteErrorWithCode(http.StatusBadRequest, "per-key endpoint, headers, prefix, priority, or model overrides cannot be represented in OpenAI compatibility", providerKeyOverridesUnsupportedCode)
		}
	}

	return nil
}

func sameKeyRuntimePolicy(a, b management.ConfigAPIKey) bool {
	return equalOptionalBool(a.DisableCooling, b.DisableCooling) &&
		equalOptionalInt(a.RequestRetry, b.RequestRetry) &&
		reflect.DeepEqual(normalizeErrorRulesForCompare(a.RequestScopedErrors), normalizeErrorRulesForCompare(b.RequestScopedErrors))
}

func hasDistinctRawKeyPolicyOverride(rawKey map[string]any, effective, groupDefaults management.ConfigAPIKey) bool {
	if rawKey == nil {
		return false
	}
	if v, ok := rawKey["disable-cooling"]; ok && v != nil && !equalOptionalBool(effective.DisableCooling, groupDefaults.DisableCooling) {
		return true
	}
	if v, ok := rawKey["request-retry"]; ok && v != nil && !equalOptionalInt(effective.RequestRetry, groupDefaults.RequestRetry) {
		return true
	}
	if v, ok := rawKey["request-scoped-errors"]; ok && v != nil && !reflect.DeepEqual(normalizeErrorRulesForCompare(effective.RequestScopedErrors), normalizeErrorRulesForCompare(groupDefaults.RequestScopedErrors)) {
		return true
	}
	return false
}

func hasUnsupportedCompatibilityKeyOverrides(sourceFamily management.ConfigKeyFamily, rawKey, rawGroup map[string]any, targetBaseURL string) bool {
	if rawKey == nil {
		return false
	}
	if keyURLVal, hasURL := rawKey["base-url"]; hasURL && keyURLVal != nil {
		keyURL, _ := keyURLVal.(string)
		if strings.TrimSpace(keyURL) != "" {
			keyEndpoint := management.CanonicalFamilyEndpoint(sourceFamily, keyURL)
			destEndpoint := management.CanonicalFamilyEndpoint(management.ConfigKeyFamily(openAICompatibilityFamily), targetBaseURL)
			if destEndpoint == "" || keyEndpoint != destEndpoint {
				return true
			}
		}
	}
	for _, field := range []string{"headers", "prefix", "priority", "models"} {
		val, has := rawKey[field]
		if !has || val == nil {
			continue
		}
		if !equalRawOverrideValue(field, val, rawGroup[field]) {
			return true
		}
	}
	return false
}

func equalRawOverrideValue(field string, a, b any) bool {
	if reflect.DeepEqual(a, b) {
		return true
	}
	// Treat absent and empty/zero wire values as equal for fields whose absence
	// CPA interprets as empty or zero.
	isZero := func(v any) bool {
		switch typed := v.(type) {
		case nil:
			return true
		case string:
			return strings.TrimSpace(typed) == ""
		case []any:
			return len(typed) == 0
		case map[string]any:
			return len(typed) == 0
		case float64:
			return field == "priority" && typed == 0
		case int:
			return field == "priority" && typed == 0
		default:
			return false
		}
	}
	return isZero(a) && isZero(b)
}

func normalizeErrorRulesForCompare(rules []management.RequestScopedErrorRule) []management.RequestScopedErrorRule {
	if len(rules) == 0 {
		return nil
	}
	return rules
}

func equalOptionalInt(a, b *int) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func buildCompatibilityFromStoredGroup(
	storedGroup management.StoredConfigKeyGroup,
	liveGroup []management.ConfigAPIKey,
	resolved []submittedMoveKey,
	req SaveProviderRequest,
	models []editedProviderModel,
	policy providerPolicyEdit,
	allDisabled bool,
) (management.ProviderFamilyEntry, error) {
	groupDefaults, _, err := liveGroup[0].StoredGroupDefaults()
	if err != nil {
		return management.ProviderFamilyEntry{}, err
	}
	movedModels, err := moveProviderModels(groupDefaults.Models, models, openAICompatibilityFamily)
	if err != nil {
		return management.ProviderFamilyEntry{}, err
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = "Custom Provider"
	}
	headers := groupDefaults.Headers
	if req.Headers != nil {
		headers = req.Headers
	}
	// When the operator did not explicitly toggle the group's disabled switch,
	// derive the converted provider's disabled status from the retained keys
	// (already verified uniform by verifyStoredGroupMovableToCompatibility) so
	// dropping an enabled sibling from a mixed group never silently enables a
	// retained disabled key.
	disabled := req.Disabled
	if req.Disabled == allDisabled {
		for _, item := range resolved {
			if item.sourceIndex >= 0 {
				disabled = management.IsExcludedAll(liveGroup[item.sourceIndex].ExcludedModels)
				break
			}
		}
	}
	providerAccountID, _, _ := resolveProviderAccountID(req.AccountID)
	provider := &management.OpenAICompatibility{
		ConnectionPool:      groupDefaults.ConnectionPoolContext().Group,
		Name:                name,
		AccountID:           providerAccountID,
		BaseURL:             strings.TrimSpace(req.BaseURL),
		Prefix:              strings.TrimSpace(req.Prefix),
		Priority:            req.Priority,
		Headers:             headers,
		Models:              movedModels,
		DisableCooling:      groupDefaults.DisableCooling,
		RequestRetry:        groupDefaults.RequestRetry,
		RequestScopedErrors: groupDefaults.RequestScopedErrors,
		Disabled:            disabled,
	}
	if err := applyProviderPoolEdit(&provider.ConnectionPool, req.ConnectionPool); err != nil {
		return management.ProviderFamilyEntry{}, err
	}
	if err := policy.applyToOpenAICompatibility(provider, req.DisableCooling); err != nil {
		return management.ProviderFamilyEntry{}, err
	}

	groupProxy, _ := storedGroup.RawGroup["proxy-url"].(string)
	for _, item := range resolved {
		proxyURL := strings.TrimSpace(item.entry.ProxyURL)
		var accountID string
		if item.entry.AccountID != nil {
			accountID = strings.TrimSpace(*item.entry.AccountID)
		} else if item.sourceIndex >= 0 {
			accountID = strings.TrimSpace(liveGroup[item.sourceIndex].AccountID)
		}
		var keyPool *management.ConnectionPoolConfig
		if item.sourceIndex >= 0 {
			keyPool = liveGroup[item.sourceIndex].ConnectionPoolContext().Override
		} else if proxyURL == "" {
			proxyURL = strings.TrimSpace(groupProxy)
		}
		if err := applyProviderPoolEdit(&keyPool, item.entry.ConnectionPool); err != nil {
			return management.ProviderFamilyEntry{}, err
		}
		provider.APIKeyEntries = append(provider.APIKeyEntries, management.APIKeyEntry{
			APIKey:         item.apiKey,
			AccountID:      accountID,
			ProxyURL:       proxyURL,
			Weight:         item.entry.Weight,
			ConnectionPool: keyPool,
		})
	}
	return management.ProviderFamilyEntry{Compatibility: provider}, nil
}

func buildNativeGroupFromStoredGroup(
	storedGroup management.StoredConfigKeyGroup,
	liveGroup []management.ConfigAPIKey,
	resolved []submittedMoveKey,
	targetFamily string,
	req SaveProviderRequest,
	models []editedProviderModel,
	policy providerPolicyEdit,
	allDisabled bool,
) (management.ProviderFamilyEntry, error) {
	// Keep only common group-shared fields supported by the destination family.
	destRawGroup := filterCommonGroupFields(storedGroup.RawGroup, policy.capabilities)

	if baseURL := strings.TrimSpace(req.BaseURL); baseURL == "" {
		delete(destRawGroup, "base-url")
	} else {
		destRawGroup["base-url"] = baseURL
	}
	if prefix := strings.TrimSpace(req.Prefix); prefix == "" {
		delete(destRawGroup, "prefix")
	} else {
		destRawGroup["prefix"] = prefix
	}
	if req.Priority == nil {
		delete(destRawGroup, "priority")
	} else {
		destRawGroup["priority"] = *req.Priority
	}
	if req.Headers != nil {
		if len(req.Headers) == 0 {
			delete(destRawGroup, "headers")
		} else {
			destRawGroup["headers"] = req.Headers
		}
	}

	storedGroupModels, err := decodeRawModelAliases(destRawGroup["models"])
	if err != nil {
		return management.ProviderFamilyEntry{}, err
	}
	movedModels, err := moveProviderModels(storedGroupModels, models, targetFamily)
	if err != nil {
		return management.ProviderFamilyEntry{}, err
	}
	if len(movedModels) == 0 {
		delete(destRawGroup, "models")
	} else {
		wireModels, err := management.WireValue(movedModels)
		if err != nil {
			return management.ProviderFamilyEntry{}, err
		}
		destRawGroup["models"] = wireModels
	}

	if err := applyRawGroupPolicy(destRawGroup, policy, req.DisableCooling); err != nil {
		return management.ProviderFamilyEntry{}, err
	}
	if err := applyRawConnectionPoolEdit(destRawGroup, req.ConnectionPool); err != nil {
		return management.ProviderFamilyEntry{}, err
	}

	groupProxy, _ := destRawGroup["proxy-url"].(string)
	destRawKeys := make([]map[string]any, 0, len(resolved))
	for _, item := range resolved {
		var destKey map[string]any
		isNewKey := item.sourceIndex < 0
		if !isNewKey {
			destKey, err = filterCommonKeyFields(storedGroup.RawKeys[item.sourceIndex], targetFamily, policy.capabilities)
			if err != nil {
				return management.ProviderFamilyEntry{}, err
			}
		} else {
			destKey = map[string]any{}
		}
		destKey["api-key"] = item.apiKey
		if item.entry.AccountID != nil {
			updateRawKeyAccountID(destKey, "", item.entry.AccountID, isNewKey)
		} else if !isNewKey {
			if _, hasOwn := destKey["account-id"]; !hasOwn {
				if effAccount := strings.TrimSpace(liveGroup[item.sourceIndex].AccountID); effAccount != "" {
					destKey["account-id"] = effAccount
				}
			}
		}
		updateRawKeyProxyURL(destKey, groupProxy, item.entry.ProxyURL, isNewKey)
		if item.entry.Weight != nil {
			destKey["weight"] = *item.entry.Weight
		} else {
			delete(destKey, "weight")
		}
		if err := applyRawConnectionPoolEdit(destKey, item.entry.ConnectionPool); err != nil {
			return management.ProviderFamilyEntry{}, err
		}
		applyRawKeyDisableImageGeneration(destKey, item.entry.DisableImageGeneration, policy.capabilities)
		applyRawKeyBehavior(destKey, policy)
		if isNewKey && req.Disabled && allDisabled && !rawGroupHasExcludedAll(destRawGroup) {
			destKey["excluded-models"] = []any{management.ExcludedAllPattern}
		}
		destRawKeys = append(destRawKeys, destKey)
	}

	destGroup := management.StoredConfigKeyGroup{RawGroup: destRawGroup, RawKeys: destRawKeys}
	if req.Disabled != allDisabled {
		management.ApplyGroupDisabledState(&destGroup, req.Disabled)
	}
	if destSpec, ok := lookupProviderConfigFamily(targetFamily); ok && destSpec.RequiresBaseURL {
		for _, rk := range destGroup.RawKeys {
			effective, err := effectiveConfigAPIKeyFromRaw(destGroup.RawGroup, rk)
			if err != nil {
				return management.ProviderFamilyEntry{}, err
			}
			if strings.TrimSpace(effective.BaseURL) == "" {
				return management.ProviderFamilyEntry{}, newProviderWriteError(http.StatusBadRequest, "base URL is required for this provider family")
			}
		}
	}
	return management.ProviderFamilyEntry{Group: &destGroup}, nil
}

func filterCommonGroupFields(src map[string]any, caps providerPolicyCapabilities) map[string]any {
	dst := map[string]any{}
	if src == nil {
		return dst
	}
	allowed := []string{
		"base-url", "priority", "prefix", "proxy-url", "headers", "models",
		"excluded-models", "disable-cooling", "request-retry", "connection-pool",
	}
	if caps.hasErrorRules {
		allowed = append(allowed, "request-scoped-errors")
	}
	if caps.hasAllowVertexSignatures {
		allowed = append(allowed, "allow-vertex-signatures")
	}
	if caps.hasStreamFunctionCallArguments {
		allowed = append(allowed, "stream-function-call-arguments")
	}
	if caps.hasDisableImageGeneration {
		allowed = append(allowed, "disable-image-generation")
	}
	for _, field := range allowed {
		if val, ok := src[field]; ok && val != nil {
			cloned := management.DeepCloneJSONMap(map[string]any{field: val})
			dst[field] = cloned[field]
		}
	}
	return dst
}

func filterCommonKeyFields(src map[string]any, targetFamily string, caps providerPolicyCapabilities) (map[string]any, error) {
	dst := map[string]any{}
	if src == nil {
		return dst, nil
	}
	allowed := []string{
		"api-key", "account-id", "base-url", "priority", "prefix", "proxy-url", "weight", "headers",
		"excluded-models", "disable-cooling", "request-retry", "connection-pool",
	}
	if caps.hasErrorRules {
		allowed = append(allowed, "request-scoped-errors")
	}
	if caps.hasAllowVertexSignatures {
		allowed = append(allowed, "allow-vertex-signatures")
	}
	if caps.hasStreamFunctionCallArguments {
		allowed = append(allowed, "stream-function-call-arguments")
	}
	if caps.hasDisableImageGeneration {
		allowed = append(allowed, "disable-image-generation")
	}
	for _, field := range allowed {
		if val, ok := src[field]; ok && val != nil {
			cloned := management.DeepCloneJSONMap(map[string]any{field: val})
			dst[field] = cloned[field]
		}
	}
	if rawModels, hasModels := src["models"]; hasModels && rawModels != nil {
		decoded, err := decodeRawModelAliases(rawModels)
		if err != nil {
			return nil, err
		}
		adapted := supportedProviderMoveModels(decoded, targetFamily)
		wireModels, err := management.WireValue(adapted)
		if err != nil {
			return nil, err
		}
		dst["models"] = wireModels
	}
	return dst, nil
}

// convertCompatibilityToConfigGroupMove migrates an OpenAI-compatible provider
// into a single native CPA v8 configuration group in connection mode, verifying
// both ExpectedName and any supplied ExpectedAuthIndexes before touching CPA.
func (h *Handler) convertCompatibilityToConfigGroupMove(
	provider *management.OpenAICompatibility,
	targetFamily string,
	req SaveProviderRequest,
	models []editedProviderModel,
	policy providerPolicyEdit,
	keyMoves map[int]int,
) (management.ProviderFamilyEntry, error) {
	precondition := patchProviderStatusRequest{ExpectedName: req.ExpectedName}
	if err := precondition.verifyName(provider.Name); err != nil {
		return management.ProviderFamilyEntry{}, err
	}
	actualTokens := h.openAICompatMemberTokens(*provider)
	if len(req.ExpectedAuthIndexes) > 0 {
		if err := verifyConnectionMembership(actualTokens, "", req.ExpectedAuthIndexes, false); err != nil {
			return management.ProviderFamilyEntry{}, err
		}
	}

	originalAPIKeys := make([]string, 0, len(provider.APIKeyEntries)+len(provider.LegacyAPIKeys))
	originalEffectiveAccounts := make([]string, 0, len(provider.APIKeyEntries)+len(provider.LegacyAPIKeys))
	originalRawKeys := make([]map[string]any, 0, len(provider.APIKeyEntries)+len(provider.LegacyAPIKeys))
	storedProviderAccount := strings.TrimSpace(provider.AccountID)
	for _, k := range provider.APIKeyEntries {
		originalAPIKeys = append(originalAPIKeys, k.APIKey)
		originalEffectiveAccounts = append(originalEffectiveAccounts, firstNonEmpty(strings.TrimSpace(k.AccountID), storedProviderAccount))
		wire, err := management.WireObject(k)
		if err != nil {
			return management.ProviderFamilyEntry{}, err
		}
		originalRawKeys = append(originalRawKeys, wire)
	}
	for _, k := range provider.LegacyAPIKeys {
		originalAPIKeys = append(originalAPIKeys, k)
		originalEffectiveAccounts = append(originalEffectiveAccounts, storedProviderAccount)
		originalRawKeys = append(originalRawKeys, map[string]any{"api-key": k})
	}

	effectiveDefaultAccount := strings.TrimSpace(provider.AccountID)
	if req.AccountID != nil {
		effectiveDefaultAccount = strings.TrimSpace(*req.AccountID)
	}
	effectiveReq := req
	if len(effectiveReq.Keys) == 0 && strings.TrimSpace(effectiveReq.APIKey) == "" {
		for i, k := range provider.APIKeyEntries {
			idx := i
			effectiveReq.Keys = append(effectiveReq.Keys, SaveProviderKeyEntry{
				SourceIndex: &idx,
				APIKey:      k.APIKey,
				AccountID:   optionalString(firstNonEmpty(strings.TrimSpace(k.AccountID), effectiveDefaultAccount)),
				ProxyURL:    k.ProxyURL,
				Weight:      k.Weight,
			})
		}
		for i, k := range provider.LegacyAPIKeys {
			idx := len(provider.APIKeyEntries) + i
			effectiveReq.Keys = append(effectiveReq.Keys, SaveProviderKeyEntry{
				SourceIndex: &idx,
				APIKey:      k,
				AccountID:   optionalString(effectiveDefaultAccount),
			})
		}
	}
	resolved, requiresConfirmation, err := resolveMoveKeys(effectiveReq, originalAPIKeys)
	if err != nil {
		return management.ProviderFamilyEntry{}, err
	}
	for _, item := range resolved {
		if item.sourceIndex >= 0 && strings.TrimSpace(item.entry.APIKey) == "" && item.entry.AccountID != nil &&
			strings.TrimSpace(*item.entry.AccountID) != originalEffectiveAccounts[item.sourceIndex] {
			requiresConfirmation = true
			break
		}
	}
	if requiresConfirmation {
		if err := verifyConnectionMembership(actualTokens, "", req.ExpectedAuthIndexes, true); err != nil {
			return management.ProviderFamilyEntry{}, err
		}
		if err := verifyDistinctUnindexedMembers(actualTokens); err != nil {
			return management.ProviderFamilyEntry{}, err
		}
	}

	if keyMoves != nil {
		for destIdx, item := range resolved {
			if item.sourceIndex >= 0 {
				keyMoves[item.sourceIndex] = destIdx
			}
		}
	}

	destRawGroup := map[string]any{}
	if baseURL := strings.TrimSpace(req.BaseURL); baseURL != "" {
		destRawGroup["base-url"] = baseURL
	}
	if prefix := strings.TrimSpace(req.Prefix); prefix != "" {
		destRawGroup["prefix"] = prefix
	}
	if req.Priority != nil {
		destRawGroup["priority"] = *req.Priority
	}
	if req.Headers != nil {
		if len(req.Headers) > 0 {
			destRawGroup["headers"] = req.Headers
		}
	} else if len(provider.Headers) > 0 {
		destRawGroup["headers"] = provider.Headers
	}
	movedModels, err := moveProviderModels(provider.Models, models, targetFamily)
	if err != nil {
		return management.ProviderFamilyEntry{}, err
	}
	if len(movedModels) > 0 {
		wireModels, err := management.WireValue(movedModels)
		if err != nil {
			return management.ProviderFamilyEntry{}, err
		}
		destRawGroup["models"] = wireModels
	}
	if provider.DisableCooling != nil {
		destRawGroup["disable-cooling"] = *provider.DisableCooling
	}
	if provider.RequestRetry != nil {
		destRawGroup["request-retry"] = *provider.RequestRetry
	}
	if len(provider.RequestScopedErrors) > 0 && policy.capabilities.hasErrorRules {
		wireRules, err := management.WireValue(provider.RequestScopedErrors)
		if err != nil {
			return management.ProviderFamilyEntry{}, err
		}
		destRawGroup["request-scoped-errors"] = wireRules
	}
	if err := applyRawGroupPolicy(destRawGroup, policy, req.DisableCooling); err != nil {
		return management.ProviderFamilyEntry{}, err
	}
	if provider.ConnectionPool != nil {
		wirePool, err := management.WireObject(provider.ConnectionPool)
		if err != nil {
			return management.ProviderFamilyEntry{}, err
		}
		destRawGroup["connection-pool"] = wirePool
	}
	if err := applyRawConnectionPoolEdit(destRawGroup, req.ConnectionPool); err != nil {
		return management.ProviderFamilyEntry{}, err
	}

	destRawKeys := make([]map[string]any, 0, len(resolved))
	for _, item := range resolved {
		var destKey map[string]any
		if item.sourceIndex >= 0 {
			destKey, err = filterCommonKeyFields(originalRawKeys[item.sourceIndex], targetFamily, policy.capabilities)
			if err != nil {
				return management.ProviderFamilyEntry{}, err
			}
		} else {
			destKey = map[string]any{}
		}
		destKey["api-key"] = item.apiKey
		if item.entry.AccountID != nil {
			updateRawKeyAccountID(destKey, "", item.entry.AccountID, item.sourceIndex < 0)
		} else {
			ownAccount, _ := destKey["account-id"].(string)
			if strings.TrimSpace(ownAccount) == "" {
				if effectiveDefaultAccount != "" {
					destKey["account-id"] = effectiveDefaultAccount
				} else {
					delete(destKey, "account-id")
				}
			}
		}
		if proxy := strings.TrimSpace(item.entry.ProxyURL); proxy != "" {
			destKey["proxy-url"] = proxy
		} else {
			delete(destKey, "proxy-url")
		}
		if item.entry.Weight != nil {
			destKey["weight"] = *item.entry.Weight
		} else {
			delete(destKey, "weight")
		}
		if err := applyRawConnectionPoolEdit(destKey, item.entry.ConnectionPool); err != nil {
			return management.ProviderFamilyEntry{}, err
		}
		applyRawKeyDisableImageGeneration(destKey, item.entry.DisableImageGeneration, policy.capabilities)
		applyRawKeyBehavior(destKey, policy)
		destRawKeys = append(destRawKeys, destKey)
	}

	destGroup := management.StoredConfigKeyGroup{RawGroup: destRawGroup, RawKeys: destRawKeys}
	if req.Disabled {
		management.ApplyGroupDisabledState(&destGroup, true)
	}
	return management.ProviderFamilyEntry{Group: &destGroup}, nil
}

// convertLegacyProviderFamily preserves existing ungrouped single-row move
// semantics for callers that do not pass connection=true.
func (h *Handler) convertLegacyProviderFamily(
	source management.ProviderFamilyEntry,
	sourceFamily string,
	family string,
	req SaveProviderRequest,
	models []editedProviderModel,
	policy providerPolicyEdit,
	keyMoves map[int]int,
) (management.ProviderFamilyEntry, error) {
	precondition := patchProviderStatusRequest{ExpectedName: req.ExpectedName, ExpectedAuthIndex: req.ExpectedAuthIndex}
	var defaults management.ConfigAPIKey
	var original []management.ConfigAPIKey
	overrides := map[string]map[string]any{}
	if source.Compatibility != nil {
		provider := source.Compatibility
		if err := precondition.verifyName(provider.Name); err != nil {
			return management.ProviderFamilyEntry{}, err
		}
		if len(req.ExpectedAuthIndexes) > 0 {
			actualTokens := h.openAICompatMemberTokens(*provider)
			if err := verifyConnectionMembership(actualTokens, "", req.ExpectedAuthIndexes, false); err != nil {
				return management.ProviderFamilyEntry{}, err
			}
			if err := verifyDistinctUnindexedMembers(actualTokens); err != nil {
				return management.ProviderFamilyEntry{}, err
			}
		}
		defaults = management.ConfigAPIKey{
			BaseURL: provider.BaseURL, Prefix: provider.Prefix, Priority: provider.Priority,
			Headers: provider.Headers, Models: provider.Models, DisableCooling: provider.DisableCooling,
			RequestRetry: provider.RequestRetry, RequestScopedErrors: provider.RequestScopedErrors,
		}
		if err := defaults.EditConnectionPool(true, provider.ConnectionPool); err != nil {
			return management.ProviderFamilyEntry{}, err
		}
		effectiveCompatDefault := strings.TrimSpace(provider.AccountID)
		if req.AccountID != nil {
			effectiveCompatDefault = strings.TrimSpace(*req.AccountID)
		}
		for _, key := range provider.APIKeyEntries {
			data, err := json.Marshal(key)
			if err != nil {
				return management.ProviderFamilyEntry{}, err
			}
			var fields map[string]any
			if err := json.Unmarshal(data, &fields); err != nil {
				return management.ProviderFamilyEntry{}, err
			}
			overrides[key.APIKey] = fields
			merged := defaults
			merged.APIKey, merged.ProxyURL, merged.Weight = key.APIKey, key.ProxyURL, key.Weight
			merged.AccountID = firstNonEmpty(strings.TrimSpace(key.AccountID), effectiveCompatDefault)
			if err := merged.EditConnectionPool(false, key.ConnectionPool); err != nil {
				return management.ProviderFamilyEntry{}, err
			}
			original = append(original, merged)
		}
		for _, key := range provider.LegacyAPIKeys {
			merged := defaults
			merged.APIKey = key
			merged.AccountID = effectiveCompatDefault
			original = append(original, merged)
		}
	} else {
		defaults = source.Keys[0]
		actualTokens, scopedTokens, liveAuthIndexes, hasSharedAuthIndex, hasIndistinguishableSibling := h.configKeysMemberTokens(management.ConfigKeyFamily(sourceFamily), source.Keys, source.OtherKeys)
		if err := verifyNativeConnectionMembership(actualTokens, scopedTokens, liveAuthIndexes, hasSharedAuthIndex, hasIndistinguishableSibling, req.ExpectedAuthIndex, req.ExpectedAuthIndexes, false); err != nil {
			return management.ProviderFamilyEntry{}, err
		}
		original = source.Keys
	}
	keys := req.Keys
	if len(keys) == 0 {
		for _, key := range original {
			keys = append(keys, SaveProviderKeyEntry{APIKey: key.APIKey, AccountID: optionalString(key.AccountID), ProxyURL: key.ProxyURL, Weight: key.Weight})
		}
		if req.APIKey != "" {
			keys = []SaveProviderKeyEntry{{APIKey: req.APIKey}}
		}
	}
	converted := make([]management.ConfigAPIKey, 0, len(keys))
	seen := map[string]bool{}
	usedOriginal := map[int]bool{}
	for position, submitted := range keys {
		matchedOriginal := -1
		if submitted.SourceIndex != nil {
			index := *submitted.SourceIndex
			if index < 0 || index >= len(original) {
				return management.ProviderFamilyEntry{}, newProviderWriteErrorWithCode(http.StatusConflict, "the source key no longer exists", providerStaleIdentityCode)
			}
			matchedOriginal = index
		}
		submittedSecret := strings.TrimSpace(submitted.APIKey)
		apiKey := submittedSecret
		if apiKey == "" {
			if matchedOriginal >= 0 {
				apiKey = original[matchedOriginal].APIKey
			} else if position < len(original) {
				apiKey = original[position].APIKey
			}
		}
		if apiKey == "" {
			return management.ProviderFamilyEntry{}, newProviderWriteErrorWithCode(http.StatusBadRequest, "every credential needs an API key when changing protocol", providerKeyRequiredCode)
		}
		if seen[apiKey] {
			return management.ProviderFamilyEntry{}, newProviderWriteErrorWithCode(http.StatusBadRequest, "duplicate API keys cannot be moved to another protocol", providerDuplicateKeyCode)
		}
		seen[apiKey] = true
		if matchedOriginal < 0 {
			for index, key := range original {
				if key.APIKey == apiKey {
					matchedOriginal = index
					break
				}
			}
		}
		old := defaults
		isExistingCredential := matchedOriginal >= 0
		if isExistingCredential {
			if usedOriginal[matchedOriginal] {
				return management.ProviderFamilyEntry{}, newProviderWriteErrorWithCode(http.StatusBadRequest, "duplicate source keys cannot be moved to another protocol", providerDuplicateKeyCode)
			}
			usedOriginal[matchedOriginal] = true
			old = original[matchedOriginal]
			if keyMoves != nil {
				keyMoves[matchedOriginal] = len(converted)
			}
		}
		movedModels, err := moveProviderModels(old.Models, models, family)
		if err != nil {
			return management.ProviderFamilyEntry{}, err
		}
		// Cross-protocol writes carry the common schema, not unknown fields of
		// the old dialect. Replaying those fields would make CPA reject the file.
		// Copy an existing key's account-id only when identity is confirmed (same
		// credential or verified membership tokens / expected auth index); an
		// unconfirmed positional rotation never copies another key's per-key label
		// onto a different credential (falling back to the compatibility default
		// when moving off compatibility, or empty on a native source).
		compatDefault := ""
		if source.Compatibility != nil {
			if req.AccountID != nil {
				compatDefault = strings.TrimSpace(*req.AccountID)
			} else {
				compatDefault = strings.TrimSpace(source.Compatibility.AccountID)
			}
		}
		keyAccountID := ""
		hasMembershipConfirmation := len(req.ExpectedAuthIndexes) > 0 ||
			(source.Compatibility == nil && strings.TrimSpace(req.ExpectedAuthIndex) != "")
		if isExistingCredential {
			unconfirmedPositionalRotation := !hasMembershipConfirmation &&
				submitted.SourceIndex != nil &&
				apiKey != strings.TrimSpace(old.APIKey)
			if unconfirmedPositionalRotation {
				keyAccountID = compatDefault
			} else {
				keyAccountID = strings.TrimSpace(old.AccountID)
			}
		} else if source.Compatibility != nil {
			keyAccountID = compatDefault
		}
		if submitted.AccountID != nil {
			nextAccountID := strings.TrimSpace(*submitted.AccountID)
			if isExistingCredential && submittedSecret == "" && !hasMembershipConfirmation && nextAccountID != strings.TrimSpace(old.AccountID) {
				return management.ProviderFamilyEntry{}, newProviderWriteErrorWithCode(
					http.StatusConflict,
					"credential membership confirmation is required before relabeling a credential by position without its API key",
					providerStaleIdentityCode,
				)
			}
			keyAccountID = nextAccountID
		}
		key := management.ConfigAPIKey{
			APIKey: apiKey, AccountID: keyAccountID, BaseURL: strings.TrimSpace(req.BaseURL), ProxyURL: strings.TrimSpace(submitted.ProxyURL),
			Weight: submitted.Weight, Prefix: strings.TrimSpace(req.Prefix), Priority: req.Priority,
			Headers: req.Headers, Models: movedModels,
			ExcludedModels: management.SetExcludedAll(old.ExcludedModels, req.Disabled),
			DisableCooling: old.DisableCooling, RequestRetry: old.RequestRetry,
			RequestScopedErrors: old.RequestScopedErrors,
		}
		if !policy.capabilities.hasErrorRules {
			key.RequestScopedErrors = nil
		}
		if policy.capabilities.hasAllowVertexSignatures {
			key.AllowVertexSignatures = old.AllowVertexSignatures
		}
		if policy.capabilities.hasStreamFunctionCallArguments {
			key.StreamFunctionCallArguments = old.StreamFunctionCallArguments
		}
		if err := policy.applyToConfigKey(&key, req.DisableCooling); err != nil {
			return management.ProviderFamilyEntry{}, err
		}
		if fields := overrides[old.APIKey]; fields != nil {
			// Apply the original key's overrides after editing the shared fields,
			// as a same-family provider edit would. Credentials are set explicitly
			// afterwards because a submitted key row owns those three fields.
			data, err := json.Marshal(key)
			if err != nil {
				return management.ProviderFamilyEntry{}, err
			}
			var merged map[string]any
			if err := json.Unmarshal(data, &merged); err != nil {
				return management.ProviderFamilyEntry{}, err
			}
			for field, value := range fields {
				if field == "connection-pool" {
					continue
				}
				merged[field] = value
			}
			data, err = json.Marshal(merged)
			if err != nil {
				return management.ProviderFamilyEntry{}, err
			}
			var effective management.ConfigAPIKey
			if err := json.Unmarshal(data, &effective); err != nil {
				return management.ProviderFamilyEntry{}, err
			}
			key = commonProviderMoveKey(effective)
			key.APIKey, key.AccountID, key.ProxyURL, key.Weight = apiKey, keyAccountID, strings.TrimSpace(submitted.ProxyURL), submitted.Weight
			key.Models = supportedProviderMoveModels(key.Models, family)
			key.ExcludedModels = management.SetExcludedAll(key.ExcludedModels, req.Disabled || management.IsExcludedAll(key.ExcludedModels))
			if !policy.capabilities.hasErrorRules {
				key.RequestScopedErrors = nil
			}
			// The old dialect's switches were stripped with its unknown fields;
			// only the target behavior is reapplied, not the shared policy that
			// the key's explicit retry/cooling/error overrides just replaced.
			policy.applyBehaviorToConfigKey(&key)
		}
		if submitted.DisableImageGeneration != "" && policy.capabilities.hasDisableImageGeneration {
			if submitted.DisableImageGeneration == providerOverrideInherit {
				if policy.behavior == nil || policy.behavior.DisableImageGeneration == "" {
					key.DisableImageGeneration = nil
				}
			} else {
				key.DisableImageGeneration, _ = parseDisableImageGenerationOverride(submitted.DisableImageGeneration)
			}
		}
		old.CopyConnectionPoolTo(&key)
		keyPool := submitted.ConnectionPool
		if !isExistingCredential && len(keyPool) == 0 {
			// New credentials inherit the group, not another credential's opt-out.
			keyPool = json.RawMessage("null")
		}
		if err := applyConfigKeyPoolEdits(&key, req.ConnectionPool, keyPool); err != nil {
			return management.ProviderFamilyEntry{}, err
		}
		converted = append(converted, key)
	}
	if len(converted) == 0 {
		return management.ProviderFamilyEntry{}, newProviderWriteErrorWithCode(http.StatusBadRequest, "an API key is required when changing protocol", providerKeyRequiredCode)
	}
	if family != openAICompatibilityFamily {
		return management.ProviderFamilyEntry{Keys: converted}, nil
	}
	first := converted[0]
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = "Custom Provider"
	}
	providerAccountID, _, _ := resolveProviderAccountID(req.AccountID)
	provider := &management.OpenAICompatibility{
		ConnectionPool: first.ConnectionPoolContext().Group,
		Name:           name, AccountID: providerAccountID, BaseURL: first.BaseURL, Prefix: first.Prefix, Priority: first.Priority,
		Headers: first.Headers, Models: first.Models, DisableCooling: first.DisableCooling,
		RequestRetry: first.RequestRetry, RequestScopedErrors: first.RequestScopedErrors, Disabled: req.Disabled,
	}
	for _, key := range converted {
		// Shared settings belong to the provider. Repeating them on its keys
		// would pin stale overrides that future provider edits cannot change.
		fields := map[string]any{
			"api-key": key.APIKey, "proxy-url": key.ProxyURL, "weight": key.Weight,
		}
		if trimmedAccountID := strings.TrimSpace(key.AccountID); trimmedAccountID != "" {
			fields["account-id"] = trimmedAccountID
		}
		if excluded := management.SetExcludedAll(key.ExcludedModels, false); len(excluded) > 0 {
			fields["excluded-models"] = excluded
		}
		data, err := json.Marshal(fields)
		if err != nil {
			return management.ProviderFamilyEntry{}, err
		}
		var entry management.APIKeyEntry
		if err := json.Unmarshal(data, &entry); err != nil {
			return management.ProviderFamilyEntry{}, err
		}
		entry.ConnectionPool = key.ConnectionPoolContext().Override
		provider.APIKeyEntries = append(provider.APIKeyEntries, entry)
	}
	if err := policy.applyToOpenAICompatibility(provider, req.DisableCooling); err != nil {
		return management.ProviderFamilyEntry{}, err
	}
	return management.ProviderFamilyEntry{Compatibility: provider}, nil
}

func commonProviderMoveKey(key management.ConfigAPIKey) management.ConfigAPIKey {
	return management.ConfigAPIKey{
		ConnectionPool: key.ConnectionPool,
		APIKey:         key.APIKey, AccountID: key.AccountID, BaseURL: key.BaseURL, ProxyURL: key.ProxyURL, Weight: key.Weight,
		Prefix: key.Prefix, Priority: key.Priority, Headers: key.Headers, Models: key.Models,
		ExcludedModels: key.ExcludedModels, DisableCooling: key.DisableCooling,
		RequestRetry: key.RequestRetry, RequestScopedErrors: key.RequestScopedErrors,
	}
}

func moveProviderModels(stored []management.ModelAlias, edited []editedProviderModel, family string) ([]management.ModelAlias, error) {
	merged, err := mergeModelEdits(stored, edited)
	if err != nil {
		return nil, err
	}
	return supportedProviderMoveModels(merged, family), nil
}

func supportedProviderMoveModels(models []management.ModelAlias, family string) []management.ModelAlias {
	fields := providerModelOptionFieldsFor(family)
	for i, old := range models {
		model := management.ModelAlias{Name: old.Name, Alias: old.Alias, Thinking: old.Thinking, Image: family == openAICompatibilityFamily && old.Image}
		if options := providerModelOptionsDTO(old); options != nil {
			if !fields.hasOpenAPI {
				options.OpenAPI = nil
			}
			if !fields.hasMaxContextLength {
				options.MaxContextLength = 0
			}
			if !fields.hasIsCompat {
				options.IsCompat = false
			}
			if !fields.hasConfigurationUpdate {
				options.SupportConfigurationUpdate = false
			}
			if !fields.hasModalities {
				options.InputModalities = nil
				options.OutputModalities = nil
			}
			if !fields.hasMaxCompletionTokens {
				options.UseMaxCompletionTokens = false
			}
			options.applyTo(&model)
		}
		models[i] = model
	}
	return models
}
