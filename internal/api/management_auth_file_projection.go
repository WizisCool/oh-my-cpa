package api

import (
	"fmt"
	"net/url"
	"sort"
	"strings"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/security"
)

func projectManagementAuthFile(file management.AuthFile) managementAuthFileResponse {
	recovery := file.SafeRecoverySummary()
	result := managementAuthFileResponse{
		RecoverySupported:    file.RecoverySupported(),
		RequiresSignIn:       recovery.RequiresSignIn,
		RenewalState:         recovery.RenewalState,
		RecoveryStage:        recovery.RecoveryStage,
		AccessTokenExpiresAt: recovery.AccessTokenExpiresAt,
		NextRefreshAfter:     recovery.NextRefreshAfter,
		LastRefresh:          file.SafeLastRefresh(),
		Adopted:              recovery.Adopted,
		InferenceVerified:    recovery.InferenceVerified,
		RenewalVerified:      recovery.RenewalVerified,
		NextAction:           recovery.NextAction,
		SIWCStatus:           file.SafeSIWCSummary().SIWCStatus, SIWCBindSupported: file.SIWCBindSupported, UseSIWC: file.UseSIWC, SIWCBound: file.SIWCBound, SIWCExpiresAt: file.SafeSIWCSummary().SIWCExpiresAt,
		Name:          boundedText(firstNonEmpty(file.Name, file.ID), managementAuthFileNameLimit),
		AuthIndex:     boundedText(file.AuthIndex, managementAuthFileNameLimit),
		Type:          boundedText(firstNonEmpty(file.Type, file.Provider), managementAuthFileFieldLimit),
		Provider:      boundedText(file.Provider, managementAuthFileFieldLimit),
		OAuthProvider: projectOAuthEntryIdentifier(file.OAuthProvider),
		Status:        boundedText(file.Status, managementAuthFileFieldLimit),
		StatusMessage: boundedText(security.RedactText(file.StatusMessage), managementAuthFileFieldLimit),
		Disabled:      file.Disabled,
		Unavailable:   file.Unavailable,
		RuntimeOnly:   file.RuntimeOnly,
		Email:         boundedText(file.Email, managementAuthFileFieldLimit),
		ProjectID:     boundedText(file.ProjectID, managementAuthFileFieldLimit),
		Success:       nonNegative(file.Success),
		Failed:        nonNegative(file.Failed),
		Priority:      file.Priority,
		Note:          boundedText(file.Note, managementAuthFileFieldLimit),
		Models:        projectAuthModels(file.Models),
		Quota:         projectQuota(file.Quota),
		ModelQuotas:   projectModelQuotas(file.ModelQuotas),
	}
	result.OrganizationType, result.RateLimitTier = file.SafeClaudePlanMetadata()
	if appealURL := projectTOSAppealURL(file.TOSAppealURL); appealURL != "" {
		result.TOSAppealURL = appealURL
		result.TOSAppealURLText = boundedText(security.RedactText(file.TOSAppealURLText), managementAuthFileFieldLimit)
	}
	if recovery.RefreshError != nil {
		result.RefreshError = &managementCredentialRefreshError{Code: recovery.RefreshError.Code, HTTPStatus: recovery.RefreshError.HTTPStatus}
	}
	if file.Weight != nil {
		result.Weight = *file.Weight
	}
	for _, bucket := range file.RecentRequests {
		if len(result.RecentRequests) >= managementOverviewBucketCount {
			break
		}
		result.RecentRequests = append(result.RecentRequests, managementAuthFileRequestBucket{
			Time:    boundedText(bucket.Time, managementAuthFileFieldLimit),
			Success: nonNegative(bucket.Success),
			Failed:  nonNegative(bucket.Failed),
		})
	}
	return result
}

// projectTOSAppealURL keeps only an explicit http(s) appeal URL without embedded
// authority credentials, fragments, or credential-bearing query parameters,
// preserving benign query parameters that Google appeal forms use.
func projectTOSAppealURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len([]rune(trimmed)) > managementAuthFileFieldLimit {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Hostname() == "" || parsed.User != nil {
		return ""
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return ""
	}
	if security.RedactText(parsed.Path) != parsed.Path {
		return ""
	}
	parsed.Fragment = ""
	parsed.RawFragment = ""
	if parsed.RawQuery != "" {
		query, err := url.ParseQuery(parsed.RawQuery)
		if err != nil {
			return ""
		}
		for key, values := range query {
			if isSensitiveAppealQueryKey(key) {
				query.Del(key)
				continue
			}
			for _, value := range values {
				if security.RedactText(value) != value {
					query.Del(key)
					break
				}
			}
		}
		parsed.RawQuery = query.Encode()
		parsed.ForceQuery = false
	}
	parsed.Scheme = scheme
	return parsed.String()
}

// isSensitiveAppealQueryKey rejects credential query keys without the shared
// usage-accounting "tokens" suffix exception in security.IsSensitiveKey.
func isSensitiveAppealQueryKey(key string) bool {
	if security.IsSensitiveKey(key) {
		return true
	}
	normalized := strings.ToLower(strings.TrimSpace(key))
	normalized = strings.NewReplacer("_", "", "-", "", " ", "", ".", "").Replace(normalized)
	return strings.Contains(normalized, "token")
}

// projectOAuthEntryIdentifier passes a credential's login entry only in the
// form a login entry identifier takes, so the browser can match it against the
// entries plugins declare; anything else reads as no entry.
func projectOAuthEntryIdentifier(raw string) string {
	identifier := strings.ToLower(strings.TrimSpace(raw))
	if len(identifier) > managementAuthFileFieldLimit || !oauthProviderPattern.MatchString(identifier) {
		return ""
	}
	return identifier
}

func projectAuthModels(models []management.AuthModel) []managementAuthFileModel {
	result := make([]managementAuthFileModel, 0, len(models))
	for _, model := range models {
		id := boundedText(model.ID, managementAuthFileFieldLimit)
		if id == "" {
			continue
		}
		result = append(result, managementAuthFileModel{ID: id, DisplayName: boundedText(model.DisplayName, managementAuthFileFieldLimit)})
		if len(result) >= managementOverviewBucketCount*managementOverviewBucketCount {
			break
		}
	}
	return result
}

func projectQuota(raw map[string]any) *managementQuotaObservation {
	if len(raw) == 0 {
		return nil
	}
	result := &managementQuotaObservation{Signals: map[string]string{}}
	if value, ok := raw["observed_at"]; ok {
		result.ObservedAt = boundedText(fmt.Sprint(value), managementAuthFileFieldLimit)
	}
	if signals, ok := raw["signals"].(map[string]any); ok {
		keys := make([]string, 0, len(signals))
		for key := range signals {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			value := signals[key]
			if len(result.Signals) >= 64 {
				break
			}
			key = boundedText(key, 128)
			// Signals are an open map CPA fills from provider responses, so a
			// credential-named entry is dropped rather than trusted to be a counter.
			if key == "" || security.IsSensitiveKey(key) {
				continue
			}
			result.Signals[key] = boundedText(security.RedactText(fmt.Sprint(value)), managementAuthFileFieldLimit)
		}
	}
	if result.ObservedAt == "" && len(result.Signals) == 0 {
		return nil
	}
	if len(result.Signals) == 0 {
		result.Signals = nil
	}
	return result
}

func projectModelQuotas(raw map[string]map[string]any) map[string]managementQuotaObservation {
	if len(raw) == 0 {
		return nil
	}
	result := make(map[string]managementQuotaObservation)
	models := make([]string, 0, len(raw))
	for model := range raw {
		models = append(models, model)
	}
	sort.Strings(models)
	for _, model := range models {
		value := raw[model]
		model = boundedText(model, managementAuthFileFieldLimit)
		if model == "" {
			continue
		}
		if quota := projectQuota(value); quota != nil {
			result[model] = *quota
		}
		if len(result) >= managementOverviewBucketCount*managementOverviewBucketCount {
			break
		}
	}
	if len(result) == 0 {
		return nil
	}
	return result
}
