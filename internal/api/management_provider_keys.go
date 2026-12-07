package api

import (
	"net/http"
	"strings"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
)

// Config families expose one provider row per credential. A blank first key in
// an edit retains the stored secret; empty additional form rows carry no edit.
func editedConfigProviderKeys(req SaveProviderRequest, original management.ConfigAPIKey, isUpdate bool, models []editedProviderModel, policy providerPolicyEdit) ([]management.ConfigAPIKey, error) {
	submitted := req.Keys
	if len(submitted) == 0 {
		submitted = []SaveProviderKeyEntry{{APIKey: req.APIKey}}
	}
	mergedModels, err := mergeModelEdits(original.Models, models)
	if err != nil {
		return nil, err
	}
	keys := make([]management.ConfigAPIKey, 0, len(submitted))
	seen := map[string]bool{}
	for position, item := range submitted {
		apiKey := strings.TrimSpace(item.APIKey)
		if position == 0 && apiKey == "" {
			apiKey = strings.TrimSpace(req.APIKey)
			if apiKey == "" && isUpdate {
				apiKey = original.APIKey
			}
		}
		if apiKey == "" {
			continue
		}
		if seen[apiKey] {
			return nil, newProviderWriteErrorWithCode(http.StatusBadRequest, "duplicate API keys are not allowed", providerDuplicateKeyCode)
		}
		seen[apiKey] = true
		entry := original
		keyPool := item.ConnectionPool
		if position > 0 || !isUpdate {
			if len(keyPool) == 0 {
				keyPool = []byte("null")
			}
		}
		if err := applyConfigKeyPoolEdits(&entry, req.ConnectionPool, keyPool); err != nil {
			return nil, err
		}
		entry.APIKey = apiKey
		entry.BaseURL = original.SubmittedBaseURL(strings.TrimSpace(req.BaseURL))
		entry.ProxyURL = strings.TrimSpace(item.ProxyURL)
		entry.Weight = item.Weight
		entry.Prefix = strings.TrimSpace(req.Prefix)
		entry.Priority = req.Priority
		entry.Headers = req.Headers
		entry.Models = withoutImageFlag(mergedModels)
		entry.ExcludedModels = management.SetExcludedAll(original.ExcludedModels, req.Disabled)
		// New credentials must not inherit another key's runtime identity.
		if position > 0 || !isUpdate || apiKey != original.APIKey {
			entry.AuthIndex = ""
		}
		if err := policy.applyToConfigKey(&entry, req.DisableCooling); err != nil {
			return nil, err
		}
		if item.DisableImageGeneration != "" && policy.capabilities.hasDisableImageGeneration {
			if item.DisableImageGeneration == providerOverrideInherit {
				if policy.behavior == nil || policy.behavior.DisableImageGeneration == "" {
					if groupDefaults, hasGroup, err := original.StoredGroupDefaults(); err == nil && hasGroup {
						entry.DisableImageGeneration = groupDefaults.DisableImageGeneration
					} else {
						entry.DisableImageGeneration = nil
					}
				}
			} else {
				entry.DisableImageGeneration, _ = parseDisableImageGenerationOverride(item.DisableImageGeneration)
			}
		}
		keys = append(keys, entry)
	}
	if len(keys) == 0 {
		return nil, newProviderWriteErrorWithCode(http.StatusBadRequest, "an API key is required", providerKeyRequiredCode)
	}
	return keys, nil
}

// Refuse collisions before CPA normalizes its runtime list, otherwise a save
// could report positional ids for credentials CPA silently deduplicated.
// Comparing resolved family endpoints keeps an implicit family default from
// acting as a wildcard against a distinct relay URL while still rejecting
// collisions between implicit and explicit spellings of the official endpoint.
func verifyConfigProviderKeys(family management.ConfigKeyFamily, existing, submitted []management.ConfigAPIKey, editedIndex int) error {
	for index, entry := range existing {
		if index == editedIndex {
			continue
		}
		storedEndpoint := management.CanonicalFamilyEndpoint(family, entry.BaseURL)
		for _, key := range submitted {
			if strings.TrimSpace(entry.APIKey) != strings.TrimSpace(key.APIKey) {
				continue
			}
			newEndpoint := management.CanonicalFamilyEndpoint(family, key.BaseURL)
			if storedEndpoint == newEndpoint {
				return newProviderWriteErrorWithCode(http.StatusConflict, "this provider credential already exists", providerCredentialExistsCode)
			}
		}
	}
	return nil
}
