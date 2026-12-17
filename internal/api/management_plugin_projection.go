package api

import (
	"bytes"
	"encoding/json"
	"html"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/pluginregistry"
)

/**
 * The console's own plugin shapes, projected field by field from the CPA facade model.
 *
 * `internal/api` declares the response contract for every management surface rather
 * than forwarding a model that also describes what CPA sent: the facade model exists to
 * decode CPA's document, and a field added there for decoding must not become a field
 * this console serves without somebody deciding it should. The projection is also where
 * a caller-visible value is bounded - plugin text arrives from a plugin manifest or a
 * store registry, not from this process.
 *
 * Three values are derived here rather than in the browser, so every surface reads the
 * same answer: the repository link (a registry usually names a GitHub `owner/repo` slug,
 * not a URL), the registry the entry was listed by, and whose code it names. The
 * configuration document is not part of the list; it is read per plugin when the editor
 * opens.
 */
const (
	// pluginTextLimit bounds one free-text manifest field. Descriptions legitimately run
	// to a paragraph, so the ceiling is generous; it exists so a manifest cannot decide
	// how large this response becomes.
	pluginTextLimit = 4096
	// pluginListLimit bounds every list a manifest declares (tags, fields, enum values,
	// platforms), for the same reason.
	pluginListLimit = 64
	// officialPluginSourceID is the id CPA assigns its built-in registry.
	officialPluginSourceID = "official"
	// officialPluginOwner is the GitHub account the gateway vendor publishes its own
	// plugins from, and officialPluginRepositoryHost the only host those repositories
	// live on. The owner is compared after parsing, not as a URL prefix, so a path a
	// browser resolves elsewhere cannot pass.
	officialPluginOwner          = "router-for-me"
	officialPluginRepositoryHost = "github.com"
	// omcPluginOwner is the GitHub organization that maintains OMC-Community plugins.
	// Its registry also lists external community authors' plugins, which stay in their own accounts.
	omcPluginOwner = "omc-community"
	// pluginDefaultLimit bounds a declared default. The editor only shows it as the
	// value an unset key falls back to, so an oversized one is dropped, not cut.
	pluginDefaultLimit = 2048
	// pluginMaxSafeInteger bounds signed integer fields to IEEE-754 safe integer precision.
	pluginMaxSafeInteger = (1 << 53) - 1
)

var pluginLocaleKey = regexp.MustCompile(`^[A-Za-z]{2,8}(?:-[A-Za-z0-9]{1,8})*$`)

var githubRepositorySlug = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})/[A-Za-z0-9._-]{1,100}$`)

type PluginConfigFieldDTO struct {
	Name        string          `json:"name"`
	Type        string          `json:"type"`
	EnumValues  []string        `json:"enum_values,omitempty"`
	Description string          `json:"description,omitempty"`
	Default     json.RawMessage `json:"default,omitempty"`
}

type PluginMetadataDTO struct {
	Name    string `json:"name,omitempty"`
	Version string `json:"version,omitempty"`
	Author  string `json:"author,omitempty"`
	Logo    string `json:"logo,omitempty"`
}

// PluginManagementRouteDTO is one active management route owned by a loaded plugin on CPA v8.1.29+.
// `path` is CPA's canonical `/v0/management/<subpath>` route key; scoped invocation targets
// `/v8/management/plugin-routes/<id>/<subpath>`.
type PluginManagementRouteDTO struct {
	Method string `json:"method"`
	Path   string `json:"path"`
}

type PluginItemDTO struct {
	ID         string `json:"id"`
	Path       string `json:"path,omitempty"`
	Configured bool   `json:"configured"`
	Registered bool   `json:"registered"`
	// Priority is the plugin's runtime execution priority on CPA v8.1.29+ (`0` is preserved; omitted when unregistered or unsupported).
	Priority *int `json:"priority,omitempty"`
	// Fused reports whether CPA panic-fused this loaded plugin (`false` is preserved; omitted when unregistered or unsupported).
	Fused *bool `json:"fused,omitempty"`
	// ArtifactSHA256 is the 64-character lowercase hex SHA-256 digest of the loaded plugin artifact.
	ArtifactSHA256 string `json:"artifact_sha256,omitempty"`
	// RuntimeGeneration is CPA's per-process monotonic positive uint64 runtime generation,
	// serialized as a base-10 string so JavaScript clients never lose precision above 2^53-1
	// (omitted when unregistered or 0).
	RuntimeGeneration string          `json:"runtime_generation,omitempty"`
	Enabled           bool            `json:"enabled"`
	EffectiveEnabled  bool            `json:"effective_enabled"`
	SupportsOAuth     bool            `json:"supports_oauth,omitempty"`
	OAuthProvider     string          `json:"oauth_provider,omitempty"`
	OAuthProviders    []string        `json:"oauth_providers,omitempty"`
	SupportsQuota     bool            `json:"supports_quota,omitempty"`
	QuotaProvider     string          `json:"quota_provider,omitempty"`
	Pages             []PluginPageDTO `json:"pages"`
	// ManagementRoutes lists active plugin-owned management routes on CPA v8.1.29+ (empty array when disabled or fused; omitted when unregistered or unsupported).
	ManagementRoutes *[]PluginManagementRouteDTO `json:"management_routes,omitempty"`
	Logo             string                      `json:"logo,omitempty"`
	RepositoryURL    string                      `json:"repository_url,omitempty"`
	ConfigFields     []PluginConfigFieldDTO      `json:"config_fields"`
	Metadata         *PluginMetadataDTO          `json:"metadata,omitempty"`
	// OAuthProviderEntries carries each portal's own name and logo, so a plugin that
	// fronts several brands does not have to show one title and one mark for all.
	OAuthProviderEntries []PluginOAuthProviderEntryDTO `json:"oauth_provider_entries,omitempty"`
}

// PluginOAuthProviderEntryDTO is one login portal's own display text. `identifier` is
// the login key sent to CPA; `name` and `logo` are what the login card draws for that
// key alone. The credential family may use a different key.
type PluginOAuthProviderEntryDTO struct {
	Identifier string `json:"identifier"`
	Name       string `json:"name,omitempty"`
	Logo       string `json:"logo,omitempty"`
}

// PluginPageDTO is one page a running plugin registers. `path` is the plugin resource
// path the plugin host serves it from, never a URL of the gateway's.
type PluginPageDTO struct {
	Path        string `json:"path"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

type PluginStoreSourceDTO struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	URL        string `json:"url"`
	IsOfficial bool   `json:"is_official"`
	IsOMC      bool   `json:"is_omc"`
}

type PluginStoreSourceErrorDTO struct {
	SourceID   string `json:"source_id"`
	SourceName string `json:"source_name"`
	SourceURL  string `json:"source_url"`
	Message    string `json:"message"`
}

type PluginStoreLocaleDTO struct {
	Name        string   `json:"name,omitempty"`
	Description string   `json:"description,omitempty"`
	Author      string   `json:"author,omitempty"`
	Homepage    string   `json:"homepage,omitempty"`
	License     string   `json:"license,omitempty"`
	Tags        []string `json:"tags,omitempty"`
}

type StorePluginItemDTO struct {
	StoreID              string                          `json:"store_id"`
	SourceID             string                          `json:"source_id"`
	SourceName           string                          `json:"source_name"`
	ID                   string                          `json:"id"`
	Name                 string                          `json:"name"`
	Description          string                          `json:"description,omitempty"`
	Author               string                          `json:"author,omitempty"`
	Version              string                          `json:"version,omitempty"`
	RepositoryURL        string                          `json:"repository_url,omitempty"`
	Homepage             string                          `json:"homepage,omitempty"`
	License              string                          `json:"license,omitempty"`
	Tags                 []string                        `json:"tags"`
	Locales              map[string]PluginStoreLocaleDTO `json:"locales,omitempty"`
	Logo                 string                          `json:"logo,omitempty"`
	InstallType          string                          `json:"install_type,omitempty"`
	Platforms            []string                        `json:"platforms"`
	IsOfficial           bool                            `json:"is_official"`
	IsOfficialRepository bool                            `json:"is_official_repository"`
	IsOMC                bool                            `json:"is_omc"`
	IsOMCRepository      bool                            `json:"is_omc_repository"`
	AuthRequired         bool                            `json:"auth_required"`
	AuthConfigured       bool                            `json:"auth_configured"`
	Installed            bool                            `json:"installed"`
	InstalledVersion     string                          `json:"installed_version,omitempty"`
	InstallSourceStatus  string                          `json:"install_source_status,omitempty"`
	EffectiveEnabled     bool                            `json:"effective_enabled"`
	UpdateAvailable      bool                            `json:"update_available"`
}

// projectPluginItems projects the installed plugin list, preserving CPA's order.
func projectPluginItems(plugins []management.PluginItem, isDemoMode bool) []PluginItemDTO {
	result := make([]PluginItemDTO, 0, len(plugins))
	for _, plugin := range plugins {
		item := projectPluginItem(plugin)
		if isDemoMode {
			item.Logo = projectInlinePluginLogo(item.Logo)
			if item.Metadata != nil {
				item.Metadata.Logo = projectInlinePluginLogo(item.Metadata.Logo)
			}
			for index := range item.OAuthProviderEntries {
				entry := &item.OAuthProviderEntries[index]
				entry.Logo = projectInlinePluginLogo(entry.Logo)
			}
		}
		result = append(result, item)
	}
	return result
}

func projectPluginItem(plugin management.PluginItem) PluginItemDTO {
	fields := plugin.ConfigFields
	repository := ""
	if plugin.Metadata != nil {
		if len(fields) == 0 {
			fields = plugin.Metadata.ConfigFields
		}
		repository = plugin.Metadata.GitHubRepository
	}
	return PluginItemDTO{
		ID:                   boundedText(plugin.ID, pluginTextLimit),
		Path:                 boundedText(plugin.Path, pluginTextLimit),
		Configured:           plugin.Configured,
		Registered:           plugin.Registered,
		Priority:             projectPluginPriority(plugin.Priority),
		Fused:                projectPluginFused(plugin.Fused),
		ArtifactSHA256:       projectPluginArtifactSHA256(plugin.ArtifactSHA256),
		RuntimeGeneration:    projectPluginRuntimeGeneration(plugin.RuntimeGeneration),
		Enabled:              plugin.Enabled,
		EffectiveEnabled:     plugin.EffectiveEnabled,
		SupportsOAuth:        plugin.SupportsOAuth,
		OAuthProvider:        boundedText(plugin.OAuthProvider, pluginTextLimit),
		OAuthProviders:       projectPluginOAuthProviders(plugin.OAuthProviders),
		SupportsQuota:        plugin.SupportsQuota,
		QuotaProvider:        boundedText(plugin.QuotaProvider, pluginTextLimit),
		Pages:                projectPluginPages(plugin),
		ManagementRoutes:     projectPluginManagementRoutes(plugin),
		Logo:                 pluginLogoURL(plugin),
		RepositoryURL:        pluginRepositoryURL(repository),
		ConfigFields:         projectPluginConfigFields(fields),
		Metadata:             projectPluginMetadata(plugin.Metadata),
		OAuthProviderEntries: projectPluginOAuthProviderEntries(plugin.OAuthProviderEntries),
	}
}

func projectPluginPriority(priority *int) *int {
	if priority == nil {
		return nil
	}
	value := *priority
	if int64(value) < -pluginMaxSafeInteger || int64(value) > pluginMaxSafeInteger {
		return nil
	}
	return &value
}

func projectPluginFused(fused *bool) *bool {
	if fused == nil {
		return nil
	}
	value := *fused
	return &value
}

func projectPluginArtifactSHA256(raw string) string {
	normalized := strings.ToLower(strings.TrimSpace(raw))
	if !management.IsValidPluginSHA256(normalized) {
		return ""
	}
	return normalized
}

func projectPluginRuntimeGeneration(generation *management.PluginRuntimeGeneration) string {
	if generation == nil || *generation == 0 {
		return ""
	}
	return strconv.FormatUint(uint64(*generation), 10)
}

// projectPluginManagementRoutes keeps only canonical, non-reserved plugin-owned routes
// on CPA's allowlisted HTTP methods, preserving the distinction between an omitted field
// (unregistered plugin or pre-v8.1.29 gateway) and an explicit empty list (disabled,
// fused, or route-less registered plugin).
func projectPluginManagementRoutes(plugin management.PluginItem) *[]PluginManagementRouteDTO {
	if plugin.ManagementRoutes == nil {
		return nil
	}
	routes := make([]PluginManagementRouteDTO, 0, min(len(*plugin.ManagementRoutes), pluginListLimit))
	if !plugin.EffectiveEnabled || (plugin.Fused != nil && *plugin.Fused) {
		return &routes
	}
	seen := make(map[string]bool, min(len(*plugin.ManagementRoutes), pluginListLimit))
	for _, route := range *plugin.ManagementRoutes {
		if len(routes) >= pluginListLimit {
			break
		}
		method := strings.ToUpper(strings.TrimSpace(route.Method))
		if !management.IsScopedPluginRouteMethodAllowed(method) {
			continue
		}
		routePath := strings.TrimSpace(route.Path)
		if len(routePath) > pluginTextLimit || !strings.HasPrefix(routePath, management.PluginRoutePrefix) {
			continue
		}
		subpath := "/" + strings.TrimPrefix(routePath, management.PluginRoutePrefix)
		if !management.IsWireSafeScopedPluginSubpath(subpath) || management.IsReservedPluginManagementRoute(method, routePath) {
			continue
		}
		key := method + " " + routePath
		if seen[key] {
			continue
		}
		seen[key] = true
		routes = append(routes, PluginManagementRouteDTO{
			Method: method,
			Path:   routePath,
		})
	}
	return &routes
}

// Login identifiers must not be truncated into a different upstream identity.
func projectPluginOAuthProviders(providers []string) []string {
	result := make([]string, 0, min(len(providers), pluginListLimit))
	seen := make(map[string]bool)
	for _, provider := range providers {
		if len(result) >= pluginListLimit {
			break
		}
		id := strings.ToLower(strings.TrimSpace(provider))
		if len(id) > pluginTextLimit || !oauthProviderPattern.MatchString(id) || seen[id] {
			continue
		}
		seen[id] = true
		result = append(result, id)
	}
	return result
}

// projectPluginOAuthProviderEntries bounds each portal's own display text under the
// same rules the bare identifiers follow, because the identifier is the same kind of
// value: it names an upstream identity, so it is not truncated into a different one.
//
// The name and the logo are presentation, and are handled the opposite way. A name is
// either the text the plugin published or nothing - cutting it would show a label the
// plugin never wrote, so an oversized one is dropped and the card falls back to the
// plugin's name. Logos follow the same inline-image or absolute HTTP(S) contract as
// the plugin-wide mark.
//
// An entry whose identifier is unusable is dropped rather than kept as artwork nobody
// can reach: the card is drawn per identifier, and ownership of a portal comes from
// the identifier list. Nothing is inferred in the other direction either - a portal
// the plugin declared only as an identifier keeps rendering exactly as it did before
// entries existed.
func projectPluginOAuthProviderEntries(entries []management.PluginOAuthProviderEntry) []PluginOAuthProviderEntryDTO {
	result := make([]PluginOAuthProviderEntryDTO, 0, min(len(entries), pluginListLimit))
	seen := make(map[string]bool, len(entries))
	for _, entry := range entries {
		if len(result) >= pluginListLimit {
			break
		}
		identifier := strings.ToLower(strings.TrimSpace(entry.Identifier))
		if len(identifier) > pluginTextLimit || !oauthProviderPattern.MatchString(identifier) || seen[identifier] {
			continue
		}
		name := strings.TrimSpace(entry.Name)
		if len([]rune(name)) > pluginTextLimit {
			name = ""
		}
		seen[identifier] = true
		result = append(result, PluginOAuthProviderEntryDTO{
			Identifier: identifier,
			Name:       name,
			Logo:       projectPluginLogo(entry.Logo),
		})
	}
	return result
}

// projectPluginPages keeps the menus that are pages of this plugin: a resource path
// under the plugin's own prefix. A menu naming anything else - another plugin's
// resources, a management route, a foreign URL - is not something the host serves
// and is dropped rather than listed as a page that cannot open. A plugin that is
// not running lists none, since CPA serves its resources only while it is loaded.
func projectPluginPages(plugin management.PluginItem) []PluginPageDTO {
	pages := []PluginPageDTO{}
	if !plugin.EffectiveEnabled {
		return pages
	}
	seen := make(map[string]bool, len(plugin.Menus))
	for _, menu := range plugin.Menus {
		if len(pages) >= pluginListLimit {
			break
		}
		resourcePath, owner, ok := management.PluginResourcePath(strings.TrimSpace(menu.Path))
		if !ok || owner != strings.TrimSpace(plugin.ID) || seen[resourcePath] {
			continue
		}
		seen[resourcePath] = true
		label := boundedText(menu.Menu, 128)
		if label == "" {
			label = boundedText(plugin.DisplayName(), 128)
		}
		pages = append(pages, PluginPageDTO{
			Path:        resourcePath,
			Label:       label,
			Description: boundedText(menu.Description, pluginTextLimit),
		})
	}
	return pages
}

func projectPluginMetadata(metadata *management.PluginMetadata) *PluginMetadataDTO {
	if metadata == nil {
		return nil
	}
	return &PluginMetadataDTO{
		Name:    boundedText(metadata.Name, pluginTextLimit),
		Version: boundedText(metadata.Version, pluginTextLimit),
		Author:  boundedText(metadata.Author, pluginTextLimit),
		Logo:    projectPluginLogo(metadata.Logo),
	}
}

// projectPluginConfigFields keeps each declared field once, by name: the editor
// renders one control per name, so a manifest that declares a name twice would
// otherwise produce two controls writing the same key.
func projectPluginConfigFields(fields []management.PluginConfigField) []PluginConfigFieldDTO {
	result := make([]PluginConfigFieldDTO, 0, len(fields))
	seen := make(map[string]bool, len(fields))
	for _, field := range fields {
		if len(result) >= pluginListLimit {
			break
		}
		name := boundedText(field.Name, pluginTextLimit)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		result = append(result, PluginConfigFieldDTO{
			Name:        name,
			Type:        strings.ToLower(boundedText(field.Type, 32)),
			EnumValues:  boundedPluginList(field.EnumValues),
			Description: boundedText(field.Description, pluginTextLimit),
			Default:     projectPluginDefault(field.Default),
		})
	}
	return result
}

func projectPluginStoreSources(sources []management.PluginStoreSource) []PluginStoreSourceDTO {
	result := make([]PluginStoreSourceDTO, 0, len(sources))
	for _, source := range sources {
		name := boundedText(source.Name, pluginTextLimit)
		if isOMCPluginStoreURL(source.URL) {
			name = pluginregistry.OMCSourceName
		}
		result = append(result, PluginStoreSourceDTO{
			ID:         boundedText(source.ID, pluginTextLimit),
			Name:       name,
			URL:        boundedText(source.URL, pluginTextLimit),
			IsOfficial: strings.EqualFold(strings.TrimSpace(source.ID), officialPluginSourceID),
			IsOMC:      isOMCPluginStoreURL(source.URL),
		})
	}
	return result
}

func projectPluginStoreSourceErrors(sourceErrors []management.PluginStoreSourceError) []PluginStoreSourceErrorDTO {
	result := make([]PluginStoreSourceErrorDTO, 0, len(sourceErrors))
	for _, sourceError := range sourceErrors {
		name := boundedText(sourceError.SourceName, pluginTextLimit)
		if isOMCPluginStoreURL(sourceError.SourceURL) {
			name = pluginregistry.OMCSourceName
		}
		result = append(result, PluginStoreSourceErrorDTO{
			SourceID:   boundedText(sourceError.SourceID, pluginTextLimit),
			SourceName: name,
			SourceURL:  boundedText(sourceError.SourceURL, pluginTextLimit),
			Message:    boundedText(sourceError.Message, pluginTextLimit),
		})
	}
	return result
}

// projectStorePlugins projects the plugin-store list. The OMC-Community registry comes
// first: the console enables it by default, so an operator looking for an OMC-Community
// plugin should not have to search the list the other registries supply. CPA's order is
// kept inside each group.
func projectStorePlugins(plugins []management.StorePluginItem, isDemoMode bool) []StorePluginItemDTO {
	result := make([]StorePluginItemDTO, 0, len(plugins))
	for _, plugin := range plugins {
		if isOMCPluginStoreURL(plugin.SourceURL) {
			result = append(result, projectStorePlugin(plugin))
		}
	}
	for _, plugin := range plugins {
		if !isOMCPluginStoreURL(plugin.SourceURL) {
			result = append(result, projectStorePlugin(plugin))
		}
	}
	if isDemoMode {
		for index := range result {
			result[index].Logo = projectInlinePluginLogo(result[index].Logo)
		}
	}
	return result
}

func projectStorePlugin(plugin management.StorePluginItem) StorePluginItemDTO {
	isOMC := isOMCPluginStoreURL(plugin.SourceURL)
	sourceName := boundedText(plugin.SourceName, pluginTextLimit)
	if isOMC {
		// CPA names a custom source after its URL's host; the managed registry is
		// named after the project that publishes it.
		sourceName = pluginregistry.OMCSourceName
	}
	repositoryURL := pluginRepositoryURL(plugin.Repository)
	platforms := make([]string, 0, len(plugin.Platforms))
	for _, platform := range plugin.Platforms {
		if len(platforms) >= pluginListLimit {
			break
		}
		goos, goarch := boundedText(platform.GOOS, 32), boundedText(platform.GOARCH, 32)
		if goos != "" && goarch != "" {
			platforms = append(platforms, goos+"/"+goarch)
		}
	}
	return StorePluginItemDTO{
		StoreID:              boundedText(plugin.StoreID, pluginTextLimit),
		SourceID:             boundedText(plugin.SourceID, pluginTextLimit),
		SourceName:           sourceName,
		ID:                   boundedText(plugin.ID, pluginTextLimit),
		Name:                 boundedText(plugin.Name, pluginTextLimit),
		Description:          boundedText(plugin.Description, pluginTextLimit),
		Author:               boundedText(plugin.Author, pluginTextLimit),
		Version:              boundedText(plugin.Version, pluginTextLimit),
		RepositoryURL:        repositoryURL,
		Homepage:             httpURLOrEmpty(plugin.Homepage),
		License:              boundedText(plugin.License, pluginTextLimit),
		Tags:                 boundedPluginList(plugin.Tags),
		Locales:              projectPluginStoreLocales(plugin.Locales),
		Logo:                 projectPluginLogo(plugin.Logo),
		InstallType:          boundedText(plugin.InstallType, 64),
		Platforms:            platforms,
		IsOfficial:           isOfficialStoreSource(plugin.SourceID),
		IsOfficialRepository: isOfficialPluginRepository(repositoryURL),
		IsOMC:                isOMC,
		IsOMCRepository:      isGitHubRepositoryOf(repositoryURL, omcPluginOwner),
		AuthRequired:         plugin.AuthRequired,
		AuthConfigured:       plugin.AuthConfigured,
		Installed:            plugin.Installed,
		InstalledVersion:     boundedText(plugin.InstalledVersion, pluginTextLimit),
		InstallSourceStatus:  boundedText(plugin.InstallSourceStatus, 64),
		EffectiveEnabled:     plugin.EffectiveEnabled,
		UpdateAvailable:      plugin.UpdateAvailable,
	}
}

// CPA supplies normalized locale tags. Keep their identity intact rather than
// truncating a tag into a different language; cap the map in a deterministic order.
func projectPluginStoreLocales(locales map[string]management.PluginStoreLocale) map[string]PluginStoreLocaleDTO {
	keys := make([]string, 0, len(locales))
	for key := range locales {
		if len(key) <= pluginListLimit && pluginLocaleKey.MatchString(key) {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	var result map[string]PluginStoreLocaleDTO
	for _, key := range keys {
		if len(result) >= pluginListLimit {
			break
		}
		item := locales[key]
		// CPA HTML-escapes these fields for its native console. Decode once before
		// bounding or URL validation; OMC consumers still render the result as text.
		tags := make([]string, 0, min(len(item.Tags), pluginListLimit))
		for _, tag := range item.Tags {
			if len(tags) >= pluginListLimit {
				break
			}
			if decoded := boundedText(html.UnescapeString(tag), pluginTextLimit); decoded != "" {
				tags = append(tags, decoded)
			}
		}
		projected := PluginStoreLocaleDTO{
			Name:        boundedText(html.UnescapeString(item.Name), pluginTextLimit),
			Description: boundedText(html.UnescapeString(item.Description), pluginTextLimit),
			Author:      boundedText(html.UnescapeString(item.Author), pluginTextLimit),
			Homepage:    httpURLOrEmpty(html.UnescapeString(item.Homepage)),
			License:     boundedText(html.UnescapeString(item.License), pluginTextLimit),
			Tags:        tags,
		}
		if projected.Name == "" && projected.Description == "" && projected.Author == "" && projected.Homepage == "" && projected.License == "" && len(projected.Tags) == 0 {
			continue
		}
		if result == nil {
			result = make(map[string]PluginStoreLocaleDTO)
		}
		result[key] = projected
	}
	return result
}

// isOfficialStoreSource reports whether CPA's built-in registry listed the entry. Only
// that registry carries CPA's fixed source id - a configured registry's id is derived
// from its URL - so no other source can claim it.
func isOfficialStoreSource(sourceID string) bool {
	return strings.EqualFold(strings.TrimSpace(sourceID), officialPluginSourceID)
}

// isOfficialPluginRepository reports whether the entry's artifact is published by the
// gateway vendor. It is a separate fact from the registry that listed the entry: the
// official registry is a catalogue and lists plugins whose code stays in each author's
// own repository, so a listing says nothing about who wrote the code. A third-party
// registry can also copy an official repository name into its own entry, which is why
// the two are read together rather than derived from one another.
//
// The owner is read from a parsed URL rather than from its text. Browsers resolve `..`,
// `.` and `\` as path arithmetic while the string still starts with the vendor's prefix,
// so a text match would call `https://github.com/router-for-me/../other-owner/limiter` a
// vendor repository that the operator's browser opens under another owner - and this
// answer is what waives the typed-id confirmation.
func isOfficialPluginRepository(repositoryURL string) bool {
	return isGitHubRepositoryOf(repositoryURL, officialPluginOwner)
}

// isGitHubRepositoryOf reports whether a repository URL names a repository of owner on
// GitHub, read from the parsed path rather than as a prefix.
func isGitHubRepositoryOf(repositoryURL, owner string) bool {
	parsed, err := url.Parse(strings.TrimSpace(repositoryURL))
	if err != nil || !strings.EqualFold(parsed.Scheme, "https") || !strings.EqualFold(parsed.Hostname(), officialPluginRepositoryHost) {
		return false
	}
	segments := strings.Split(strings.Trim(parsed.Path, "/"), "/")
	if len(segments) < 2 || !strings.EqualFold(segments[0], owner) {
		return false
	}
	for _, segment := range segments {
		// An empty, `.` or `..` segment, or a backslash a browser reads as a separator,
		// means the path this console classifies is not the path the browser opens.
		if segment == "" || segment == "." || segment == ".." || strings.ContainsRune(segment, '\\') {
			return false
		}
	}
	return true
}

// pluginRepositoryURL turns a registry's repository reference into a link: an
// http(s) URL is kept, a GitHub `owner/repo` slug is expanded, and anything else is
// dropped rather than guessed at.
func pluginRepositoryURL(repository string) string {
	repository = strings.TrimSpace(repository)
	if repository == "" {
		return ""
	}
	if link := httpURLOrEmpty(repository); link != "" {
		return link
	}
	slug := strings.TrimSuffix(strings.Trim(repository, "/"), ".git")
	if githubRepositorySlug.MatchString(slug) {
		return "https://github.com/" + slug
	}
	return ""
}

// httpURLOrEmpty keeps a value only when it is an absolute http(s) URL with a host,
// so a registry cannot hand the console a `javascript:` link.
func httpURLOrEmpty(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > pluginTextLimit {
		return ""
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		return ""
	}
	if scheme := strings.ToLower(parsed.Scheme); scheme != "http" && scheme != "https" {
		return ""
	}
	return raw
}

func boundedPluginList(values []string) []string {
	result := make([]string, 0, len(values))
	for _, value := range values {
		if len(result) >= pluginListLimit {
			break
		}
		if bounded := boundedText(value, pluginTextLimit); bounded != "" {
			result = append(result, bounded)
		}
	}
	return result
}

// projectPluginDefault passes a declared default through only as one compact,
// valid JSON value; null states no default.
func projectPluginDefault(raw json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || !json.Valid(trimmed) {
		return nil
	}
	var compact bytes.Buffer
	if json.Compact(&compact, trimmed) != nil || compact.Len() > pluginDefaultLimit {
		return nil
	}
	return compact.Bytes()
}
