package management

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// PluginConfigField is one setting a plugin declares in its manifest. CPA only
// describes the field; the value lives in `plugins.configs.<id>`.
type PluginConfigField struct {
	Name        string   `json:"name"`
	Type        string   `json:"type"`
	EnumValues  []string `json:"enum_values,omitempty"`
	Description string   `json:"description,omitempty"`
	// Default is the value the plugin uses while the key is unset (CPA v8.0.27+).
	Default json.RawMessage `json:"default,omitempty"`
}

type PluginMetadata struct {
	Name             string              `json:"name,omitempty"`
	Version          string              `json:"version,omitempty"`
	Author           string              `json:"author,omitempty"`
	GitHubRepository string              `json:"github_repository,omitempty"`
	Logo             string              `json:"logo,omitempty"`
	ConfigFields     []PluginConfigField `json:"config_fields,omitempty"`
}

// PluginRuntimeGeneration decodes CPA's unsigned 64-bit runtime generation from either
// a JSON integer or a decimal JSON string without passing through float64.
type PluginRuntimeGeneration uint64

func (g *PluginRuntimeGeneration) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*g = 0
		return nil
	}
	raw := string(trimmed)
	if len(raw) >= 2 && raw[0] == '"' && raw[len(raw)-1] == '"' {
		var quoted string
		if err := json.Unmarshal(trimmed, &quoted); err != nil {
			return fmt.Errorf("invalid plugin runtime_generation string: %w", err)
		}
		raw = strings.TrimSpace(quoted)
	}
	parsed, err := strconv.ParseUint(raw, 10, 64)
	if err != nil {
		return fmt.Errorf("invalid plugin runtime_generation %q: %w", raw, err)
	}
	*g = PluginRuntimeGeneration(parsed)
	return nil
}

// PluginItem is one entry of CPA's `GET /plugins`: a plugin file discovered on
// disk, configured in `plugins.configs`, registered with the running host, or
// any combination of the three.
type PluginItem struct {
	ID                string                   `json:"id"`
	Path              string                   `json:"path,omitempty"`
	Configured        bool                     `json:"configured,omitempty"`
	Registered        bool                     `json:"registered,omitempty"`
	Priority          *int                     `json:"priority,omitempty"`
	Fused             *bool                    `json:"fused,omitempty"`
	ArtifactSHA256    string                   `json:"artifact_sha256,omitempty"`
	RuntimeGeneration *PluginRuntimeGeneration `json:"runtime_generation,omitempty"`
	Enabled           bool                     `json:"enabled"`
	EffectiveEnabled  bool                     `json:"effective_enabled,omitempty"`
	SupportsOAuth     bool                     `json:"supports_oauth,omitempty"`
	OAuthProvider     string                   `json:"oauth_provider,omitempty"`
	OAuthProviders    []string                 `json:"oauth_providers,omitempty"`
	SupportsQuota     bool                     `json:"supports_quota,omitempty"`
	QuotaProvider     string                   `json:"quota_provider,omitempty"`
	Logo              string                   `json:"logo,omitempty"`
	ConfigFields      []PluginConfigField      `json:"config_fields,omitempty"`
	Menus             []PluginMenu             `json:"menus,omitempty"`
	ManagementRoutes  *[]PluginManagementRoute `json:"management_routes,omitempty"`
	Metadata          *PluginMetadata          `json:"metadata,omitempty"`
	// OAuthProviderEntries is what CPA v8.0.51+ publishes next to the bare
	// identifiers: the name and logo each login portal declares for itself. A
	// plugin leaves either empty and CPA fills it from its own metadata, so a
	// declared entry always carries both.
	OAuthProviderEntries []PluginOAuthProviderEntry `json:"oauth_provider_entries,omitempty"`
}

// PluginManagementRoute is one active management route a loaded plugin owns on
// CPA v8.1.29+. Path is CPA's canonical `/v0/management/<subpath>` route key;
// scoped invocation targets `/v8/management/plugin-routes/<id>/<subpath>`.
type PluginManagementRoute struct {
	Method string `json:"method"`
	Path   string `json:"path"`
}

// PluginOAuthProviderEntry is one login portal a plugin declares, with the display
// text it publishes for that portal alone. The identifier is an upstream identity and
// is matched case-insensitively; name and logo are presentation.
type PluginOAuthProviderEntry struct {
	Identifier string `json:"identifier"`
	Name       string `json:"name,omitempty"`
	Logo       string `json:"logo,omitempty"`
}

// PluginMenu is one page a loaded plugin registers for a management console: a GET
// resource CPA serves under `/v0/resource/plugins/<id>/`, with the label to list it by.
type PluginMenu struct {
	Path        string `json:"path"`
	Menu        string `json:"menu"`
	Description string `json:"description,omitempty"`
}

// DisplayName is the name the plugin registered, or its id when it registered none.
func (p PluginItem) DisplayName() string {
	if p.Metadata != nil && strings.TrimSpace(p.Metadata.Name) != "" {
		return strings.TrimSpace(p.Metadata.Name)
	}
	return p.ID
}

// DisplayVersion is the version the plugin registered; an unregistered file has none.
func (p PluginItem) DisplayVersion() string {
	if p.Metadata == nil {
		return ""
	}
	return strings.TrimSpace(p.Metadata.Version)
}

// PluginList is CPA's installed-plugin document: the global switch and plugin
// directory come with the entries because every entry's effective state
// depends on the switch.
type PluginList struct {
	PluginsEnabled bool         `json:"plugins_enabled"`
	PluginsDir     string       `json:"plugins_dir"`
	Plugins        []PluginItem `json:"plugins"`
}

type PluginStoreSource struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	URL  string `json:"url"`
}

type PluginStoreSourceError struct {
	SourceID   string `json:"source_id"`
	SourceName string `json:"source_name"`
	SourceURL  string `json:"source_url"`
	Message    string `json:"message"`
}

type PluginStorePlatform struct {
	GOOS   string `json:"goos"`
	GOARCH string `json:"goarch"`
}

// PluginStoreLocale contains presentation metadata only, never installation identity.
type PluginStoreLocale struct {
	Name        string   `json:"name,omitempty"`
	Description string   `json:"description,omitempty"`
	Author      string   `json:"author,omitempty"`
	Homepage    string   `json:"homepage,omitempty"`
	License     string   `json:"license,omitempty"`
	Tags        []string `json:"tags,omitempty"`
}

// StorePluginItem is one catalog entry of CPA's `GET /plugin-store`, joined by
// CPA with the local install state of the plugin it describes.
type StorePluginItem struct {
	StoreID             string                       `json:"store_id"`
	SourceID            string                       `json:"source_id"`
	SourceName          string                       `json:"source_name"`
	SourceURL           string                       `json:"source_url"`
	ID                  string                       `json:"id"`
	Name                string                       `json:"name"`
	Description         string                       `json:"description"`
	Author              string                       `json:"author"`
	Version             string                       `json:"version"`
	Repository          string                       `json:"repository"`
	InstallType         string                       `json:"install_type"`
	AuthRequired        bool                         `json:"auth_required"`
	AuthConfigured      bool                         `json:"auth_configured"`
	Platforms           []PluginStorePlatform        `json:"platforms,omitempty"`
	Logo                string                       `json:"logo,omitempty"`
	Homepage            string                       `json:"homepage,omitempty"`
	License             string                       `json:"license,omitempty"`
	Tags                []string                     `json:"tags,omitempty"`
	Locales             map[string]PluginStoreLocale `json:"locales,omitempty"`
	Installed           bool                         `json:"installed"`
	InstalledVersion    string                       `json:"installed_version"`
	InstalledSourceID   string                       `json:"installed_source_id,omitempty"`
	InstallSourceStatus string                       `json:"install_source_status,omitempty"`
	Configured          bool                         `json:"configured"`
	Registered          bool                         `json:"registered"`
	Enabled             bool                         `json:"enabled"`
	EffectiveEnabled    bool                         `json:"effective_enabled"`
	UpdateAvailable     bool                         `json:"update_available"`
}

type PluginStore struct {
	PluginsEnabled bool                     `json:"plugins_enabled"`
	PluginsDir     string                   `json:"plugins_dir"`
	Sources        []PluginStoreSource      `json:"sources"`
	SourceErrors   []PluginStoreSourceError `json:"source_errors"`
	Plugins        []StorePluginItem        `json:"plugins"`
}

type PluginInstallResult struct {
	Status          string `json:"status"`
	SourceID        string `json:"source_id"`
	SourceName      string `json:"source_name"`
	ID              string `json:"id"`
	Version         string `json:"version"`
	InstallType     string `json:"install_type"`
	PluginsEnabled  bool   `json:"plugins_enabled"`
	RestartRequired bool   `json:"restart_required"`
}

type PluginDeleteResult struct {
	Status            string `json:"status"`
	ID                string `json:"id"`
	FileDeleted       bool   `json:"file_deleted"`
	ConfiguredRemoved bool   `json:"configured_removed"`
	RestartRequired   bool   `json:"restart_required"`
}

// PluginModelRefreshResult summarizes one plugin's runtime model registration refresh (CPA v8.1.42+).
type PluginModelRefreshResult struct {
	PluginID         string `json:"plugin_id"`
	RefreshedAuths   int    `json:"refreshed_auths"`
	RegisteredModels int    `json:"registered_models"`
}

// ClonePluginList returns a deep copy of list with independent slices, pointers,
// and nested metadata so concurrent callers can safely enrich entries without
// racing or mutating shared flight/cache state.
func ClonePluginList(list PluginList) PluginList {
	out := list
	if list.Plugins == nil {
		return out
	}
	out.Plugins = make([]PluginItem, len(list.Plugins))
	for i, item := range list.Plugins {
		out.Plugins[i] = clonePluginItem(item)
	}
	return out
}

func clonePluginConfigFields(fields []PluginConfigField) []PluginConfigField {
	if fields == nil {
		return nil
	}
	out := make([]PluginConfigField, len(fields))
	for i, field := range fields {
		cloned := field
		cloned.EnumValues = slices.Clone(field.EnumValues)
		if field.Default != nil {
			cloned.Default = bytes.Clone(field.Default)
		}
		out[i] = cloned
	}
	return out
}

func clonePluginItem(item PluginItem) PluginItem {
	out := item
	if item.Priority != nil {
		v := *item.Priority
		out.Priority = &v
	}
	if item.Fused != nil {
		v := *item.Fused
		out.Fused = &v
	}
	if item.RuntimeGeneration != nil {
		v := *item.RuntimeGeneration
		out.RuntimeGeneration = &v
	}
	out.OAuthProviders = slices.Clone(item.OAuthProviders)
	out.ConfigFields = clonePluginConfigFields(item.ConfigFields)
	out.Menus = slices.Clone(item.Menus)
	if item.ManagementRoutes != nil {
		routes := slices.Clone(*item.ManagementRoutes)
		out.ManagementRoutes = &routes
	}
	if item.Metadata != nil {
		meta := *item.Metadata
		meta.ConfigFields = clonePluginConfigFields(item.Metadata.ConfigFields)
		out.Metadata = &meta
	}
	out.OAuthProviderEntries = slices.Clone(item.OAuthProviderEntries)
	return out
}

// PluginList reads the installed-plugin document. A bare array is still
// accepted, since it carries the same entries without the global state.
// Concurrent callers sharing the same gateway scope coalesce onto one flight.
func (c *Client) PluginList(ctx context.Context) (PluginList, error) {
	if c == nil {
		return PluginList{}, errors.New("CPA client is not initialized")
	}
	fetch := func(callCtx context.Context) (PluginList, error) {
		var raw json.RawMessage
		if err := c.DoJSON(callCtx, http.MethodGet, "/plugins", &raw); err != nil {
			return PluginList{}, err
		}
		result := PluginList{Plugins: []PluginItem{}}
		if len(raw) == 0 {
			return result, nil
		}
		var list []PluginItem
		if err := json.Unmarshal(raw, &list); err == nil {
			result.Plugins = list
			return result, nil
		}
		if err := json.Unmarshal(raw, &result); err != nil {
			return PluginList{}, fmt.Errorf("decode CPA plugin list: %w", err)
		}
		if result.Plugins == nil {
			result.Plugins = []PluginItem{}
		}
		return result, nil
	}
	gw, gen := c.credentialCache().gatewayAndAuthFilesGen(c.cacheScope())
	if gw == nil {
		return fetch(ctx)
	}
	res, err := gw.pluginListFlight.Do(ctx, strconv.FormatUint(gen, 10), fetch)
	if err != nil {
		return PluginList{}, err
	}
	return ClonePluginList(res), nil
}

// Plugins returns only the installed entries.
func (c *Client) Plugins(ctx context.Context) ([]PluginItem, error) {
	list, err := c.PluginList(ctx)
	if err != nil {
		return nil, err
	}
	return list.Plugins, nil
}

func pluginEndpoint(id, suffix string) (string, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return "", errors.New("plugin id is required")
	}
	return "/plugins/" + url.PathEscape(id) + suffix, nil
}

// FetchPluginQuota reads one credential's quota through the plugin that
// provides it (`POST /plugins/:id/quota`). It is an ordinary CPA management
// read, like the credential list itself: no plugin page is involved.
func (c *Client) FetchPluginQuota(ctx context.Context, pluginID, authIndex string) (json.RawMessage, error) {
	endpoint, err := pluginEndpoint(pluginID, "/quota")
	if err != nil {
		return nil, err
	}
	authIndex = strings.TrimSpace(authIndex)
	if authIndex == "" {
		return nil, errors.New("auth_index is required")
	}
	var raw json.RawMessage
	if err := c.doJSONBody(ctx, http.MethodPost, endpoint, map[string]string{"auth_index": authIndex}, &raw); err != nil {
		return nil, err
	}
	return raw, nil
}

// RefreshPluginModels triggers CPA v8.1.42+'s runtime-only model registration refresh
// (`POST /v8/management/plugins/:id/models/refresh`). It does not write config.yaml or
// save a pre-write backup, and drops cached per-credential model lists so subsequent
// reads observe the refreshed registrations immediately. On gateways older than v8.1.42,
// CPA answers 404/405/501 without a plugin error code (IsMissingCapability).
func (c *Client) RefreshPluginModels(ctx context.Context, id string) (PluginModelRefreshResult, error) {
	endpoint, err := pluginEndpoint(id, "/models/refresh")
	if err != nil {
		return PluginModelRefreshResult{}, err
	}
	var result PluginModelRefreshResult
	if err := c.DoJSON(ctx, http.MethodPost, endpoint, &result); err != nil {
		// CPA v8.1.42+ can return a 4xx (such as 409 plugin_fused or a plugin-supplied
		// 429) after re-registering some models, so invalidate on every failure.
		c.invalidateCredentialModelsCache()
		return PluginModelRefreshResult{}, err
	}
	c.invalidateCredentialModelsCache()
	if strings.TrimSpace(result.PluginID) == "" {
		result.PluginID = strings.TrimSpace(id)
	}
	return result, nil
}

// pluginConfigPath is `plugins.configs.<id>` in the v8 configuration.
func pluginConfigPath(id string) ([]string, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, errors.New("plugin id is required")
	}
	return []string{"plugins", "configs", id}, nil
}

// SetPluginEnabled writes `plugins.configs.<id>.enabled`; it never touches the
// global `plugins.enabled` switch or the plugin's other settings.
func (c *Client) SetPluginEnabled(ctx context.Context, id string, enabled bool) error {
	path, err := pluginConfigPath(id)
	if err != nil {
		return err
	}
	if err := c.requireKnownPlugin(ctx, id, path); err != nil {
		return err
	}
	return c.ApplyConfigChanges(WithBackupReason(ctx, BackupReasonPluginSettings), []ConfigChange{{Path: append(path, "enabled"), Value: enabled}})
}

// requireKnownPlugin refuses a write for a plugin that is neither installed nor
// configured. A v8 write would otherwise create settings for any id it is
// given, where CPA's plugin routes answer plugin_not_found.
func (c *Client) requireKnownPlugin(ctx context.Context, id string, path []string) error {
	plugins, err := c.Plugins(ctx)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(plugins, func(plugin PluginItem) bool { return plugin.ID == strings.TrimSpace(id) }) {
		return nil
	}
	var config any
	configured, err := c.configValueAt(ctx, path, &config)
	if err != nil {
		return err
	}
	if !configured {
		return errPluginNotFound
	}
	return nil
}

// errPluginNotFound is CPA's own answer for a plugin it does not know, so the
// console reports it the same way whichever route found it missing.
var errPluginNotFound = &HTTPError{StatusCode: http.StatusNotFound, Body: `{"error":"plugin_not_found","message":"plugin not found"}`}

// PluginConfig reads `plugins.configs.<id>` as a JSON object. A plugin that is
// installed but not yet configured answers with an empty object; an unknown
// one is not found.
func (c *Client) PluginConfig(ctx context.Context, id string) (map[string]any, error) {
	path, err := pluginConfigPath(id)
	if err != nil {
		return nil, err
	}
	var config map[string]any
	configured, err := c.configValueAt(ctx, path, &config)
	if err != nil {
		return nil, err
	}
	if !configured {
		plugins, err := c.Plugins(ctx)
		if err != nil {
			return nil, err
		}
		if !slices.ContainsFunc(plugins, func(plugin PluginItem) bool { return plugin.ID == strings.TrimSpace(id) }) {
			return nil, errPluginNotFound
		}
	}
	if config == nil {
		config = map[string]any{}
	}
	return config, nil
}

// SetPluginConfig replaces `plugins.configs.<id>` with the given object.
func (c *Client) SetPluginConfig(ctx context.Context, id string, config map[string]any) error {
	path, err := pluginConfigPath(id)
	if err != nil {
		return err
	}
	if config == nil {
		config = map[string]any{}
	}
	if err := c.requireKnownPlugin(ctx, id, path); err != nil {
		return err
	}
	return c.ApplyConfigChanges(WithBackupReason(ctx, BackupReasonPluginSettings), []ConfigChange{{Path: path, Value: config}})
}

// DeletePlugin removes a plugin. CPA saves the configuration file in the v8
// layout when the plugin had settings there, so the stored file is kept first.
func (c *Client) DeletePlugin(ctx context.Context, id string) (PluginDeleteResult, error) {
	endpoint, err := pluginEndpoint(id, "")
	if err != nil {
		return PluginDeleteResult{}, err
	}
	if _, err := c.keepStoredConfig(WithBackupReason(ctx, BackupReasonPluginDelete)); err != nil {
		return PluginDeleteResult{}, err
	}
	var result PluginDeleteResult
	if err := c.DoJSON(ctx, http.MethodDelete, endpoint, &result); err != nil {
		if writeMayHaveMutatedCPA(err) {
			c.invalidateAuthFilesCache()
		}
		return PluginDeleteResult{}, err
	}
	c.invalidateAuthFilesCache()
	return result, nil
}

// PluginStore requests fresh release checks only for an explicit operator action. Older CPA
// versions may ignore the optional parameter; the response is not proof of check freshness.
func (c *Client) PluginStore(ctx context.Context, shouldRefresh bool) (PluginStore, error) {
	endpoint := "/plugins/store"
	if shouldRefresh {
		endpoint += "?refresh=true"
	}
	var raw json.RawMessage
	if err := c.DoJSON(ctx, http.MethodGet, endpoint, &raw); err != nil {
		return PluginStore{}, err
	}
	result := PluginStore{}
	if len(raw) > 0 {
		var list []StorePluginItem
		if err := json.Unmarshal(raw, &list); err == nil {
			result.Plugins = list
		} else if err := json.Unmarshal(raw, &result); err != nil {
			return PluginStore{}, fmt.Errorf("decode CPA plugin store: %w", err)
		}
	}
	if result.Plugins == nil {
		result.Plugins = []StorePluginItem{}
	}
	return result, nil
}

// InstallPlugin installs or updates a store plugin. The source pins which
// registry supplies it when several list the same id; an empty version asks
// for the newest release. CPA records the installed plugin by saving the
// configuration file in the v8 layout, so the stored file is kept first.
func (c *Client) InstallPlugin(ctx context.Context, id, sourceID, version string) (PluginInstallResult, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return PluginInstallResult{}, errors.New("plugin id is required")
	}
	endpoint := "/plugins/store/" + url.PathEscape(id) + "/install"
	if sourceID = strings.TrimSpace(sourceID); sourceID != "" {
		endpoint += "?" + url.Values{"source": []string{sourceID}}.Encode()
	}
	payload := map[string]any{}
	if version = strings.TrimSpace(version); version != "" {
		payload["version"] = version
	}
	if _, err := c.keepStoredConfig(WithBackupReason(ctx, BackupReasonPluginInstall)); err != nil {
		return PluginInstallResult{}, err
	}
	var result PluginInstallResult
	if err := c.doJSONBody(ctx, http.MethodPost, endpoint, payload, &result); err != nil {
		if writeMayHaveMutatedCPA(err) {
			c.invalidateAuthFilesCache()
		}
		return PluginInstallResult{}, err
	}
	c.invalidateAuthFilesCache()
	return result, nil
}
