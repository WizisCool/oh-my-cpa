package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	if spec.RequiresBaseURL && strings.TrimSpace(req.BaseURL) == "" {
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
	// Nil means the pin document is not the connection's own; an empty map means
	// the move retained no stored credential, so its pin has nothing to name.
	var keyMoves map[int]int
	if req.isConnection {
		keyMoves = map[int]int{}
	}
	err = gatedProviderListWrite(h, ctx,
		func(context.Context) (struct{}, error) { return struct{}{}, nil },
		func(ctx context.Context, _ struct{}) error {
			start, count, err := client.MoveProviderFamily(ctx, sourceFamily, targetFamily, index, req.isConnection, func(source management.ProviderFamilyEntry) (management.ProviderFamilyEntry, error) {
				if len(source.Keys) > 0 {
					sourceCount = len(source.Keys)
				}
				return convertProviderFamily(source, targetFamily, req, models, policy, keyMoves)
			})
			if errors.Is(err, management.ErrProviderNotFound) {
				return newProviderWriteError(http.StatusNotFound, err.Error())
			}
			if errors.Is(err, management.ErrProviderSourceConflict) {
				return newProviderWriteErrorWithCode(http.StatusConflict, err.Error(), providerStaleIdentityCode)
			}
			if errors.Is(err, management.ErrProviderDestinationConflict) {
				return newProviderWriteError(http.StatusConflict, err.Error())
			}
			if err != nil {
				return err
			}
			for offset := 0; offset < count; offset++ {
				ids = append(ids, fmt.Sprintf("%s%d", idPrefixForFamily(targetFamily), start+offset))
			}
			return nil
		},
		func(*struct{}) error { return nil },
		func(ctx context.Context, _ struct{}) error {
			return h.moveProviderMetadata(ctx, id, sourceCount, ids, keyMoves, meta)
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

// verifyCompatibilityKeyOverrides refuses a move whose source credential owns a
// setting the compatibility entry cannot carry. The converted key is built fresh,
// so the check has to read the stored key it came from.
func verifyCompatibilityKeyOverrides(stored management.ConfigAPIKey) error {
	for _, field := range stored.ConfigKeyOverrideFields() {
		switch field {
		case "api-key", "proxy-url", "weight", "connection-pool", "excluded-models", "auth-index":
			continue
		}
		return newProviderWriteErrorWithCode(http.StatusBadRequest, "OpenAI compatibility cannot preserve the key setting "+field, providerKeyOverrideCode)
	}
	return nil
}

// verifyDistinctKeyPolicy refuses a move whose source credentials disagree on
// settings the destination can only hold once.
func verifyDistinctKeyPolicy(keys []management.ConfigAPIKey) error {
	if len(keys) < 2 {
		return nil
	}
	for _, key := range keys[1:] {
		if !optionalPointersEqual(keys[0].DisableCooling, key.DisableCooling) ||
			!optionalPointersEqual(keys[0].RequestRetry, key.RequestRetry) ||
			!reflect.DeepEqual(keys[0].RequestScopedErrors, key.RequestScopedErrors) {
			return newProviderWriteErrorWithCode(http.StatusBadRequest, "OpenAI compatibility cannot preserve different per-key retry policies", providerDistinctPolicyCode)
		}
	}
	return nil
}

func verifyCompatibilityDestinationPolicy(converted []management.ConfigAPIKey, policy providerPolicyEdit) error {
	if len(converted) < 2 || policy.policy != nil {
		return nil
	}
	for _, key := range converted[1:] {
		if !optionalPointersEqual(converted[0].DisableCooling, key.DisableCooling) ||
			!optionalPointersEqual(converted[0].RequestRetry, key.RequestRetry) ||
			!reflect.DeepEqual(converted[0].RequestScopedErrors, key.RequestScopedErrors) {
			return newProviderWriteErrorWithCode(http.StatusBadRequest, "OpenAI compatibility cannot preserve different per-key retry policies", providerDistinctPolicyCode)
		}
	}
	return nil
}

func optionalPointersEqual[T comparable](left, right *T) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return *left == *right
}

// convertProviderFamily translates one connection into the target family. When
// keyMoves is not nil it records where each stored credential position landed, so
// the console's pinned credential can follow it.
func convertProviderFamily(source management.ProviderFamilyEntry, family string, req SaveProviderRequest, models []editedProviderModel, policy providerPolicyEdit, keyMoves map[int]int) (management.ProviderFamilyEntry, error) {
	precondition := patchProviderStatusRequest{ExpectedName: req.ExpectedName, ExpectedAuthIndex: req.ExpectedAuthIndex}
	var defaults management.ConfigAPIKey
	var original []management.ConfigAPIKey
	overrides := map[string]map[string]any{}
	if source.Compatibility != nil {
		provider := source.Compatibility
		if err := precondition.verifyName(provider.Name); err != nil {
			return management.ProviderFamilyEntry{}, err
		}
		defaults = management.ConfigAPIKey{
			BaseURL: provider.BaseURL, Prefix: provider.Prefix, Priority: provider.Priority,
			Headers: provider.Headers, Models: provider.Models, DisableCooling: provider.DisableCooling,
			RequestRetry: provider.RequestRetry, RequestScopedErrors: provider.RequestScopedErrors,
		}
		if err := defaults.EditConnectionPool(true, provider.ConnectionPool); err != nil {
			return management.ProviderFamilyEntry{}, err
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
			if err := merged.EditConnectionPool(false, key.ConnectionPool); err != nil {
				return management.ProviderFamilyEntry{}, err
			}
			original = append(original, merged)
		}
		for _, key := range provider.LegacyAPIKeys {
			merged := defaults
			merged.APIKey = key
			original = append(original, merged)
		}
	} else {
		defaults = source.Keys[0]
		if err := precondition.verifyAuthIndex(defaults.AuthIndex); err != nil {
			return management.ProviderFamilyEntry{}, err
		}
		if req.isConnection {
			if err := verifyProviderConnectionKeys(source.Keys, req.ExpectedAuthIndexes); err != nil {
				return management.ProviderFamilyEntry{}, err
			}
		}
		original = source.Keys
		if source.GroupDefaults != nil {
			defaults = *source.GroupDefaults
		}
	}
	keys := req.Keys
	if len(keys) == 0 {
		for _, key := range original {
			keys = append(keys, SaveProviderKeyEntry{APIKey: key.APIKey, ProxyURL: key.ProxyURL, Weight: key.Weight})
		}
		if req.APIKey != "" {
			if req.isConnection && len(keys) > 0 {
				first := 0
				keys[0].APIKey = req.APIKey
				keys[0].SourceIndex = &first
			} else {
				keys = []SaveProviderKeyEntry{{APIKey: req.APIKey}}
			}
		}
	}
	groupWasDisabled := true
	for _, key := range original {
		groupWasDisabled = groupWasDisabled && management.IsExcludedAll(key.ExcludedModels)
	}
	converted := make([]management.ConfigAPIKey, 0, len(keys))
	retainedSources := make([]management.ConfigAPIKey, 0, len(original))
	seen := map[string]bool{}
	usedOriginal := map[int]bool{}
	for position, submitted := range keys {
		apiKey := strings.TrimSpace(submitted.APIKey)
		if apiKey == "" {
			if submitted.SourceIndex != nil {
				if index := *submitted.SourceIndex; index >= 0 && index < len(original) {
					apiKey = original[index].APIKey
				}
			} else if !req.isConnection && position < len(original) {
				apiKey = original[position].APIKey
			} else if req.isConnection {
				// The editor can leave an unsaved row blank. Stored rows carry source indices.
				continue
			}
		}
		if submitted.SourceIndex != nil && (*submitted.SourceIndex < 0 || *submitted.SourceIndex >= len(original)) {
			return management.ProviderFamilyEntry{}, newProviderWriteErrorWithCode(http.StatusConflict, "the source key no longer exists", providerStaleIdentityCode)
		}
		if apiKey == "" {
			return management.ProviderFamilyEntry{}, newProviderWriteErrorWithCode(http.StatusBadRequest, "every credential needs an API key when changing protocol", providerKeyRequiredCode)
		}
		if seen[apiKey] {
			return management.ProviderFamilyEntry{}, newProviderWriteErrorWithCode(http.StatusBadRequest, "duplicate API keys cannot be moved to another protocol", providerDuplicateKeyCode)
		}
		seen[apiKey] = true
		matchedOriginal := -1
		if submitted.SourceIndex != nil {
			index := *submitted.SourceIndex
			matchedOriginal = index
		} else {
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
			retainedSources = append(retainedSources, old)
		}
		movedModels, err := moveProviderModels(old.Models, models, family)
		if err != nil {
			return management.ProviderFamilyEntry{}, err
		}
		isDisabled := req.Disabled
		if req.isConnection && source.Compatibility == nil && len(original) > 1 && isExistingCredential && req.Disabled == groupWasDisabled {
			isDisabled = management.IsExcludedAll(old.ExcludedModels)
		}
		// Cross-protocol writes carry the common schema, not unknown fields of
		// the old dialect. Replaying those fields would make CPA reject the file.
		key := management.ConfigAPIKey{
			APIKey: apiKey, BaseURL: strings.TrimSpace(req.BaseURL), ProxyURL: strings.TrimSpace(submitted.ProxyURL),
			Weight: submitted.Weight, Prefix: strings.TrimSpace(req.Prefix), Priority: req.Priority,
			Headers: req.Headers, Models: movedModels,
			ExcludedModels: management.SetExcludedAll(old.ExcludedModels, isDisabled),
			DisableCooling: old.DisableCooling, RequestRetry: old.RequestRetry,
			RequestScopedErrors: old.RequestScopedErrors,
		}
		if !policy.capabilities.hasErrorRules {
			key.RequestScopedErrors = nil
		}
		if policy.capabilities.hasAllowVertexSignatures {
			key.AllowVertexSignatures = old.AllowVertexSignatures
		}
		if err := policy.applyToConfigKey(&key, req.DisableCooling); err != nil {
			return management.ProviderFamilyEntry{}, err
		}
		if source.GroupDefaults != nil && isExistingCredential && family != openAICompatibilityFamily {
			if err := old.KeepGroupKeyOverrides(&key, old.ProxyOverrideUnchanged(submitted.ProxyURL)); err != nil {
				return management.ProviderFamilyEntry{}, err
			}
			key.Models = supportedProviderMoveModels(key.Models, family)
			if !policy.capabilities.hasErrorRules {
				key.RequestScopedErrors = nil
			}
			key.ExcludedModels = management.SetExcludedAll(key.ExcludedModels, isDisabled)
			if !policy.capabilities.hasAllowVertexSignatures {
				key.AllowVertexSignatures = false
				key.StripConfigGroupFields("allow-vertex-signatures")
			}
		}
		if family == openAICompatibilityFamily && req.isConnection && isExistingCredential {
			if err := verifyCompatibilityKeyOverrides(old); err != nil {
				return management.ProviderFamilyEntry{}, err
			}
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
			key.APIKey, key.ProxyURL, key.Weight = apiKey, strings.TrimSpace(submitted.ProxyURL), submitted.Weight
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
		old.CopyConnectionPoolTo(&key)
		keyPool := submitted.ConnectionPool
		if !isExistingCredential && len(keyPool) == 0 {
			// New credentials inherit the group, not another credential's opt-out.
			keyPool = json.RawMessage("null")
		}
		if err := applyConfigKeyPoolEdits(&key, req.ConnectionPool, keyPool); err != nil {
			return management.ProviderFamilyEntry{}, err
		}
		if keyMoves != nil && isExistingCredential {
			keyMoves[matchedOriginal] = len(converted)
		}
		converted = append(converted, key)
	}
	if len(converted) == 0 {
		return management.ProviderFamilyEntry{}, newProviderWriteErrorWithCode(http.StatusBadRequest, "an API key is required when changing protocol", providerKeyRequiredCode)
	}
	if req.isConnection && source.Compatibility == nil && len(usedOriginal) < len(original) && len(req.ExpectedAuthIndexes) == 0 {
		// Dropping a stored credential needs the list the operator saw, or the move
		// removes whichever key now holds that position.
		return management.ProviderFamilyEntry{}, newProviderWriteErrorWithCode(http.StatusConflict, "the provider's credentials changed; reload the provider", providerStaleIdentityCode)
	}
	if family == openAICompatibilityFamily {
		// The compatibility provider carries one retry policy for all of its keys,
		// so a move cannot keep credentials that answer with different ones. Only
		// the credentials this submission retains are compared: dropping the odd
		// one out is a way to make the move expressible, not a conflict.
		if err := verifyDistinctKeyPolicy(retainedSources); err != nil {
			return management.ProviderFamilyEntry{}, err
		}
		if err := verifyCompatibilityDestinationPolicy(converted, policy); err != nil {
			return management.ProviderFamilyEntry{}, err
		}
	}
	if family != openAICompatibilityFamily {
		result := management.ProviderFamilyEntry{Keys: converted}
		if source.GroupDefaults != nil {
			shared := commonProviderMoveKey(defaults)
			if !policy.capabilities.hasErrorRules {
				shared.RequestScopedErrors = nil
			}
			if policy.capabilities.hasAllowVertexSignatures {
				shared.AllowVertexSignatures = defaults.AllowVertexSignatures
			}
			defaults.CopyConnectionPoolTo(&shared)
			sharedModels, err := moveProviderModels(shared.Models, models, family)
			if err != nil {
				return management.ProviderFamilyEntry{}, err
			}
			sharedReq := req
			if req.isConnection && req.Disabled == groupWasDisabled {
				// The connection's aggregate status is unchanged, so the shared row
				// keeps the status it already had instead of gaining the marker and
				// disabling credentials that inherit its defaults.
				sharedReq.Disabled = management.IsExcludedAll(defaults.ExcludedModels)
			}
			shared, err = editConfigProviderKey(sharedReq, shared, SaveProviderKeyEntry{ProxyURL: defaults.ProxyURL}, "", sharedModels, policy)
			if err != nil {
				return management.ProviderFamilyEntry{}, err
			}
			result.GroupDefaults = &shared
		}
		return result, nil
	}
	first := converted[0]
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = "Custom Provider"
	}
	provider := &management.OpenAICompatibility{
		ConnectionPool: first.ConnectionPoolContext().Group,
		Name:           name, BaseURL: first.BaseURL, Prefix: first.Prefix, Priority: first.Priority,
		Headers: first.Headers, Models: first.Models, DisableCooling: first.DisableCooling,
		RequestRetry: first.RequestRetry, RequestScopedErrors: first.RequestScopedErrors, Disabled: req.Disabled,
	}
	for _, key := range converted {
		if req.isConnection {
			if !req.Disabled && management.IsExcludedAll(key.ExcludedModels) {
				return management.ProviderFamilyEntry{}, newProviderWriteErrorWithCode(http.StatusBadRequest, "OpenAI compatibility requires all keys in a connection to share one enabled state", providerMixedKeyStatusCode)
			}
			if len(management.SetExcludedAll(key.ExcludedModels, false)) > 0 {
				return management.ProviderFamilyEntry{}, newProviderWriteErrorWithCode(http.StatusBadRequest, "OpenAI compatibility cannot preserve model exclusions on keys", providerModelExclusionsCode)
			}
			// A compatibility key can carry proxy, weight and pool settings only.
			provider.APIKeyEntries = append(provider.APIKeyEntries, management.APIKeyEntry{
				APIKey: key.APIKey, ProxyURL: key.ProxyURL, Weight: key.Weight,
				ConnectionPool: key.ConnectionPoolContext().Override,
			})
			continue
		}
		// Shared settings belong to the provider. Repeating them on its keys
		// would pin stale overrides that future provider edits cannot change.
		fields := map[string]any{
			"api-key": key.APIKey, "proxy-url": key.ProxyURL, "weight": key.Weight,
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
		APIKey:         key.APIKey, BaseURL: key.BaseURL, ProxyURL: key.ProxyURL, Weight: key.Weight,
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
