package management

import (
	"encoding/json"
	"fmt"
	"strings"
)

// IsCompleteV8ConfigView reports whether view is a complete root v8
// configuration document returned by CPA's GET /v8/management/config handler
// (which always projects "config-version": 8 alongside the gateway's active
// configuration sections, every api-keys family with runtime auth_index
// injected, and every oauth rule map). Partial mock responses that omit
// config-version or return only a stub {"config-version":8} return false so
// callers fall back safely to subpath reads.
func IsCompleteV8ConfigView(view map[string]any) bool {
	if len(view) < 2 {
		return false
	}
	raw, ok := view["config-version"]
	if !ok || raw == nil {
		return false
	}
	switch v := raw.(type) {
	case float64:
		return v == 8
	case int:
		return v == 8
	case int64:
		return v == 8
	case json.Number:
		n, err := v.Int64()
		return err == nil && n == 8
	default:
		return false
	}
}

// IsAuthoritativeV8ConfigView reports whether (view, etag) carries both a
// strong stored-file ETag and a complete root v8 configuration document,
// proving the gateway serves atomic full-config snapshots at /v8/management/config.
func IsAuthoritativeV8ConfigView(view map[string]any, etag string) bool {
	return IsStrongETag(etag) && IsCompleteV8ConfigView(view)
}

func groupsFromConfigView(view map[string]any, path []string) ([]map[string]any, bool, error) {
	raw, ok := ValueAt(view, path)
	if !ok || raw == nil {
		return nil, false, nil
	}
	list, ok := raw.([]any)
	if !ok {
		return nil, false, fmt.Errorf("unexpected %s type %T", strings.Join(path, "."), raw)
	}
	groups := make([]map[string]any, 0, len(list))
	for _, item := range list {
		if item == nil {
			continue
		}
		m, ok := item.(map[string]any)
		if !ok {
			return nil, false, fmt.Errorf("unexpected %s item type %T", strings.Join(path, "."), item)
		}
		groups = append(groups, DeepCloneJSONMap(m))
	}
	return groups, true, nil
}

// EditableConfigAPIKeysFromView extracts one family's editable credentials from
// an already-fetched root GET /v8/management/config document and its strong
// ETag, preserving the exact auth_index, group provenance, hidden-entry
// snapshot, and If-Match write guard produced by EditableConfigAPIKeys.
func EditableConfigAPIKeysFromView(view map[string]any, etag string, family ConfigKeyFamily) ([]ConfigAPIKey, error) {
	groups, found, err := groupsFromConfigView(view, family.GroupsPath())
	if err != nil {
		return nil, err
	}
	entries, snapshot, err := splitStoredKeyGroups(family, groups)
	if err != nil {
		return nil, err
	}
	if snapshot != nil && found {
		snapshot.fromGatewayRead = true
		if trimmed := strings.TrimSpace(etag); IsStrongETag(trimmed) {
			snapshot.revision = trimmed
		}
	}
	return entries, nil
}

// EditableOpenAICompatibilityFromView extracts OpenAI-compatible providers from
// an already-fetched root GET /v8/management/config document and its strong
// ETag, preserving auth_index, hidden groups, and If-Match write guards.
func EditableOpenAICompatibilityFromView(view map[string]any, etag string) ([]OpenAICompatibility, error) {
	groups, found, err := groupsFromConfigView(view, OPENAI_COMPATIBILITY_GROUPS_PATH)
	if err != nil {
		return nil, err
	}
	entries, snapshot, err := splitStoredOpenAICompatGroups(groups)
	if err != nil {
		return nil, err
	}
	if snapshot != nil && found {
		snapshot.fromGatewayRead = true
		if trimmed := strings.TrimSpace(etag); IsStrongETag(trimmed) {
			snapshot.revision = trimmed
		}
	}
	return entries, nil
}

// OAuthModelAliasesFromView extracts and sanitizes global OAuth model aliases
// from an already-fetched root GET /v8/management/config document.
func OAuthModelAliasesFromView(view map[string]any) (map[string][]OAuthModelAlias, error) {
	raw, ok := ValueAt(view, OAUTH_MODEL_ALIAS_PATH)
	if !ok || raw == nil {
		return map[string][]OAuthModelAlias{}, nil
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return nil, err
	}
	var stored map[string][]OAuthModelAlias
	if err := json.Unmarshal(data, &stored); err != nil {
		return nil, err
	}
	return sanitizeOAuthModelAliases(stored), nil
}

// OAuthExcludedModelsFromView extracts and sanitizes global OAuth excluded
// model rules from an already-fetched root GET /v8/management/config document.
func OAuthExcludedModelsFromView(view map[string]any) (map[string][]string, error) {
	raw, ok := ValueAt(view, OAUTH_EXCLUDED_MODELS_PATH)
	if !ok || raw == nil {
		return map[string][]string{}, nil
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return nil, err
	}
	var stored map[string][]string
	if err := json.Unmarshal(data, &stored); err != nil {
		return nil, err
	}
	return sanitizeOAuthExcludedModels(stored), nil
}

// OAuthRequestScopedErrorsFromView extracts and sanitizes global OAuth
// request-scoped error rules from an already-fetched root GET /v8/management/config document.
func OAuthRequestScopedErrorsFromView(view map[string]any) (map[string][]RequestScopedErrorRule, error) {
	raw, ok := ValueAt(view, OAUTH_REQUEST_SCOPED_ERRORS_PATH)
	if !ok || raw == nil {
		return map[string][]RequestScopedErrorRule{}, nil
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return nil, err
	}
	var stored map[string][]RequestScopedErrorRule
	if err := json.Unmarshal(data, &stored); err != nil {
		return nil, err
	}
	return sanitizeOAuthRequestScopedErrors(stored), nil
}

// GitHubTokenFromView extracts server.github-token from an already-fetched
// root v8 configuration view.
func GitHubTokenFromView(view map[string]any) string {
	raw, _ := ValueAt(view, []string{"server", "github-token"})
	value, _ := raw.(string)
	return strings.TrimSpace(value)
}
