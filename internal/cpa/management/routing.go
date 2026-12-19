package management

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strings"
)

// RoutingSettings are the gateway-wide settings that decide how CPA spreads a
// request over the credentials able to serve it: the strategy inside a
// priority tier, session pinning, and how far a failing request travels.
//
// Absent settings read as what CPA runs with, as ConfigScalars does: the v8
// view is the stored document without runtime defaults.
type RoutingSettings struct {
	Strategy                      string `json:"strategy"`
	SessionAffinity               bool   `json:"session_affinity"`
	SessionAffinityTTL            string `json:"session_affinity_ttl"`
	RequestRetry                  int64  `json:"request_retry"`
	MaxRetryCredentials           int64  `json:"max_retry_credentials"`
	MaxRetryInterval              int64  `json:"max_retry_interval"`
	DisableCooling                bool   `json:"disable_cooling"`
	TransientErrorCooldownSeconds int64  `json:"transient_error_cooldown_seconds"`
	CooldownStatusCode            int64  `json:"cooldown_status_code"`
	ForceModelPrefix              bool   `json:"force_model_prefix"`
}

// ROUTING_SETTING_PATHS maps each editable routing setting, by its JSON name in
// RoutingSettings, to its v8 path. force_model_prefix is read for model
// eligibility but is a naming rule, not a scheduling one, so it is not here.
var ROUTING_SETTING_PATHS = map[string][]string{
	"strategy":                         {"routing", "strategy"},
	"session_affinity":                 {"routing", "session-affinity"},
	"session_affinity_ttl":             {"routing", "session-affinity-ttl"},
	"request_retry":                    {"routing", "retry", "request-retry"},
	"max_retry_credentials":            {"routing", "retry", "max-retry-credentials"},
	"max_retry_interval":               {"routing", "retry", "max-retry-interval"},
	"disable_cooling":                  {"routing", "cooldown", "disable-cooling"},
	"transient_error_cooldown_seconds": {"routing", "cooldown", "transient-error-cooldown-seconds"},
	"cooldown_status_code":             {"routing", "cooldown", "status-code"},
}

// RoutingSettingKeys returns the editable routing setting names in a stable order.
func RoutingSettingKeys() []string {
	keys := make([]string, 0, len(ROUTING_SETTING_PATHS))
	for key := range ROUTING_SETTING_PATHS {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// RoutingSettingsFromView extracts routing settings from an already-fetched v8 config view.
func RoutingSettingsFromView(view map[string]any) RoutingSettings {
	read := func(path []string) any {
		value, _ := ValueAt(view, path)
		return value
	}
	settings := RoutingSettings{
		Strategy:                      stringValue(read(ROUTING_SETTING_PATHS["strategy"])),
		SessionAffinity:               boolValue(read(ROUTING_SETTING_PATHS["session_affinity"])),
		SessionAffinityTTL:            stringValue(read(ROUTING_SETTING_PATHS["session_affinity_ttl"])),
		RequestRetry:                  int64Value(read(ROUTING_SETTING_PATHS["request_retry"])),
		MaxRetryCredentials:           int64Value(read(ROUTING_SETTING_PATHS["max_retry_credentials"])),
		MaxRetryInterval:              int64Value(read(ROUTING_SETTING_PATHS["max_retry_interval"])),
		DisableCooling:                boolValue(read(ROUTING_SETTING_PATHS["disable_cooling"])),
		TransientErrorCooldownSeconds: int64Value(read(ROUTING_SETTING_PATHS["transient_error_cooldown_seconds"])),
		CooldownStatusCode:            int64Value(read(ROUTING_SETTING_PATHS["cooldown_status_code"])),
		ForceModelPrefix:              boolValue(read(knownScalars["force_model_prefix"].Path)),
	}
	if settings.Strategy == "" {
		settings.Strategy = knownScalars["routing_strategy"].Default.(string)
	}
	return settings
}

// ApplyScalarToRoutingSettings applies one committed overlapping scalar setting
// onto a projected RoutingSettings struct without touching routing-only fields.
func ApplyScalarToRoutingSettings(settings *RoutingSettings, key string, value any) {
	if settings == nil {
		return
	}
	switch key {
	case "routing_strategy":
		strategy := stringValue(value)
		if strategy == "" {
			strategy = knownScalars["routing_strategy"].Default.(string)
		}
		settings.Strategy = strategy
	case "request_retry":
		settings.RequestRetry = int64Value(value)
	case "max_retry_interval":
		settings.MaxRetryInterval = int64Value(value)
	case "max_retry_credentials":
		settings.MaxRetryCredentials = int64Value(value)
	case "force_model_prefix":
		settings.ForceModelPrefix = boolValue(value)
	}
}

// RoutingSettings reads the routing settings from the v8 configuration view.
func (c *Client) RoutingSettings(ctx context.Context) (RoutingSettings, error) {
	view, _, err := c.ConfigView(ctx)
	if err != nil {
		return RoutingSettings{}, err
	}
	return RoutingSettingsFromView(view), nil
}

// ErrInvalidSessionAffinitySelector reports a missing or conflicting selector
// (session_id cannot be combined with auth_index or name).
var ErrInvalidSessionAffinitySelector = errors.New("specify either session_id or credential selector (auth_index/name)")

// ErrSessionAffinityCredentialNotFound reports that CPA answered 404 for an
// unknown credential rather than a missing endpoint.
var ErrSessionAffinityCredentialNotFound = errors.New("credential not found")

// SessionAffinityReleaseSelector names either one explicit session or a single
// credential (by auth_index and/or name) whose sticky bindings should be cleared.
type SessionAffinityReleaseSelector struct {
	SessionID string `json:"session_id,omitempty"`
	AuthIndex string `json:"auth_index,omitempty"`
	Name      string `json:"name,omitempty"`
}

// SessionAffinityReleaseResult is CPA's response to DELETE /v8/management/routing/session-affinity.
type SessionAffinityReleaseResult struct {
	Status       string `json:"status,omitempty"`
	SessionID    string `json:"session_id,omitempty"`
	AuthIndex    string `json:"auth_index,omitempty"`
	Removed      int    `json:"removed"`
	CacheRemoved int    `json:"cache_removed"`
	LCPRemoved   int    `json:"lcp_removed"`
	Active       bool   `json:"active"`
}

// ReleaseSessionAffinity releases CPA sticky session-affinity bindings without
// restarting CPA or interrupting in-flight requests (CPA v8.1.10+).
func (c *Client) ReleaseSessionAffinity(ctx context.Context, selector SessionAffinityReleaseSelector) (SessionAffinityReleaseResult, error) {
	sessionID := strings.TrimSpace(selector.SessionID)
	authIndex := strings.TrimSpace(selector.AuthIndex)
	name := strings.TrimSpace(selector.Name)
	hasCredential := authIndex != "" || name != ""
	if (sessionID == "" && !hasCredential) || (sessionID != "" && hasCredential) {
		return SessionAffinityReleaseResult{}, ErrInvalidSessionAffinitySelector
	}

	query := url.Values{}
	if sessionID != "" {
		query.Set("session_id", sessionID)
	} else {
		if authIndex != "" {
			query.Set("auth_index", authIndex)
		}
		if name != "" {
			query.Set("name", name)
		}
	}

	var result SessionAffinityReleaseResult
	if err := c.DoJSON(ctx, http.MethodDelete, "/routing/session-affinity?"+query.Encode(), &result); err != nil {
		if sessionID == "" && isSessionAffinityCredentialNotFoundError(err) {
			return SessionAffinityReleaseResult{}, ErrSessionAffinityCredentialNotFound
		}
		return SessionAffinityReleaseResult{}, err
	}
	return result, nil
}

func isSessionAffinityCredentialNotFoundError(err error) bool {
	var httpErr *HTTPError
	if !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusNotFound {
		return false
	}
	var payload struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal([]byte(httpErr.Body), &payload); err != nil {
		return false
	}
	msg := strings.ToLower(strings.TrimSpace(payload.Error))
	return msg == "auth not found" || strings.Contains(msg, "credential not found") || strings.Contains(msg, "auth not found")
}
