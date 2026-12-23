package api

import (
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/release"
	"github.com/oh-my-cpa/oh-my-cpa/internal/web"
)

// spaBootstrapTimeout bounds how long HTML rendering waits for fast local SQLite
// and in-memory bootstrap data. CPA-backed snapshots are peeked strictly from already-warm
// server read caches (zero upstream network blocking) so cold gateways never delay TTFB.
const spaBootstrapTimeout = 60 * time.Millisecond

type bootManifest struct {
	AppLayout []string            `json:"appLayout"`
	Routes    map[string][]string `json:"routes"`
}

var (
	bootManifestOnce   sync.Once
	cachedBootManifest *bootManifest
)

func loadBootManifest(dist fs.FS) *bootManifest {
	if dist == web.Dist {
		bootManifestOnce.Do(func() {
			cachedBootManifest = parseBootManifest(dist)
		})
		return cachedBootManifest
	}
	return parseBootManifest(dist)
}

func parseBootManifest(dist fs.FS) *bootManifest {
	if dist == nil {
		return nil
	}
	raw, err := fs.ReadFile(dist, "dist/assets/boot-manifest.json")
	if err != nil {
		return nil
	}
	var manifest bootManifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return nil
	}
	return &manifest
}

// spaBootstrapPayload is the strictly secret-free initial snapshot embedded into
// authenticated console HTML responses so cold boots eliminate serial session,
// preferences, health, plugins, updates, repository, and pricing-attention waterfalls.
type spaBootstrapPayload struct {
	Authenticated     bool                         `json:"authenticated"`
	Preferences       *PreferenceListResponseDTO   `json:"preferences,omitempty"`
	LayoutRevision    uint64                       `json:"layout_revision,omitempty"`
	Health            *HealthzResponseDTO          `json:"health,omitempty"`
	Plugins           *PluginListResponseDTO       `json:"plugins,omitempty"`
	Updates           *SystemUpdatesDTO            `json:"updates,omitempty"`
	Repository        *SystemRepositoryDTO         `json:"repository,omitempty"`
	PricingAttention  *PricingAttentionResponseDTO `json:"pricing_attention,omitempty"`
	IdentityDirectory *IdentityDirectoryResponse   `json:"identity_directory,omitempty"`
	AuthFiles         *managementAuthFilesResponse `json:"auth_files,omitempty"`
	Quota             *quotaOverviewData           `json:"quota,omitempty"`
}

// resolveSPAConsolePath strips OMCPA_BASE_PATH and normalizes the requested route path.
func (h *Handler) resolveSPAConsolePath(requestPath string) string {
	path := requestPath
	base := strings.TrimRight(h.cfg.BasePath, "/")
	if base != "" && (path == base || strings.HasPrefix(path, base+"/")) {
		path = strings.TrimPrefix(path, base)
	}
	if idx := strings.IndexByte(path, '?'); idx >= 0 {
		path = path[:idx]
	}
	path = strings.TrimRight(path, "/")
	if path == "" || path == "/" {
		return "/dashboard"
	}
	if strings.HasPrefix(path, "/plugins/") {
		return "/plugins"
	}
	if path == "/ai-providers" {
		return "/api-connections"
	}
	if path == "/auth-files" || path == "/oauth" || path == "/quota" {
		return "/oauth-management"
	}
	return path
}

func (h *Handler) buildSPABootstrap(request *http.Request, routePath string) *spaBootstrapPayload {
	if h == nil || h.cfg.IsDemoMode || h.auth == nil || !h.auth.Valid(request) {
		return nil
	}
	ctx, cancel := context.WithTimeout(request.Context(), spaBootstrapTimeout)
	defer cancel()

	payload := &spaBootstrapPayload{Authenticated: true}
	var (
		mu     sync.Mutex
		wg     sync.WaitGroup
		closed bool
	)
	commit := func(apply func()) {
		mu.Lock()
		if !closed {
			apply()
		}
		mu.Unlock()
	}

	// 1. Slim preferences + TimeZone (local SQLite, <1ms; excludes heavy playground blobs)
	if h.repo != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			dto, layoutRev, err := h.loadPreferencesSnapshotExcluding(ctx, heavyPreferenceKeys...)
			if err == nil {
				commit(func() {
					payload.Preferences = &dto
					payload.LayoutRevision = layoutRev
				})
			}
		}()
	}

	// 2. Updates + Repository (in-memory / local DB, <1ms)
	wg.Add(1)
	go func() {
		defer wg.Done()
		updates := SystemUpdatesDTO{
			PluginUpdateAvailable: h.pluginIdentities.hasPendingUpdates(),
			OMCVersion:            h.productVersionDTO(ctx, release.ProductOMC, h.omcVersion()),
			CPAVersion:            h.productVersionDTO(ctx, release.ProductCPA, h.observedCPAVersion(ctx)),
		}
		commit(func() {
			payload.Updates = &updates
		})
		if h.release != nil {
			// Never spend an external network request while rendering HTML; only read cached count.
			// Commit updates first so an overlapping background stargazer refresh cannot withhold
			// updates or stall HTML delivery past spaBootstrapTimeout.
			repoDTO := SystemRepositoryDTO{}
			if count, isKnown := h.release.Stargazers(ctx, false); isKnown {
				repoDTO.StargazersCount = &count
			}
			commit(func() {
				payload.Repository = &repoDTO
			})
		} else {
			repoDTO := SystemRepositoryDTO{}
			commit(func() {
				payload.Repository = &repoDTO
			})
		}
	}()

	// 3. Pricing attention (local SQLite, <1ms)
	if h.pricing != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if unpriced, err := h.pricing.UsedUnpricedModels(ctx, 0); err == nil {
				commit(func() {
					payload.PricingAttention = &PricingAttentionResponseDTO{Unpriced: unpriced}
				})
			}
		}()
	}

	// 4. Peek warm in-memory read caches for Health, Plugins, IdentityDirectory, and landing
	// route fleet snapshots without issuing any blocking CPA network I/O on the HTML path.
	// Run inside the shared waitgroup so spaBootstrapTimeout bounds every local lookup too.
	var (
		healthResult  HealthzResponseDTO
		pluginsResult *PluginListResponseDTO
	)
	if h.readCaches != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if pluginsDTO, ok := h.readCaches.plugins.Peek(h.readCacheStateKey(h.readCaches.pluginGen.Load())); ok {
				pluginsCopy := pluginsDTO
				commit(func() {
					pluginsResult = &pluginsCopy
				})
			}
			if h.repo == nil {
				return
			}
			metaRev := h.repo.AnalyticsMetaRevision()
			dirKey := h.readCacheStateKey(metaRev, h.readCaches.authFilesGen.Load(), h.readCaches.prefGen.Load(), h.readCaches.pluginGen.Load())
			if dirDTO, ok := h.readCaches.identityDir.Peek(dirKey); ok {
				dirCopy := dirDTO
				commit(func() {
					payload.IdentityDirectory = &dirCopy
				})
			}
			instance, instErr := h.repo.GetInstance(ctx, defaultInstanceID())
			if instErr != nil {
				return
			}
			client, clientErr := h.clientForInstance(ctx, instance)
			if clientErr != nil || client == nil {
				return
			}
			if probe, ok := h.readCaches.healthz.Peek(client.CacheScope()); ok {
				dbStatus := "ok"
				status := "ok"
				if !probe.connected {
					status = "degraded"
				}
				healthDTO := HealthzResponseDTO{
					Status:           status,
					Version:          h.cfg.Version,
					DatabaseStatus:   dbStatus,
					CPAConnected:     probe.connected,
					CPAManagementAPI: probe.managementAPI,
				}
				commit(func() {
					healthResult = healthDTO
					payload.Health = &healthDTO
				})
			}
			if routePath == "/dashboard" || routePath == "/oauth-management" {
				quotaKey := h.readCacheStateKey(
					h.readCaches.authFilesGen.Load(),
					h.readCaches.quotaGen.Load(),
					h.readCaches.pluginGen.Load(),
					client.AuthFilesCacheGen(),
				) + "|" + client.CacheScope()
				if quotaDTO, ok := h.readCaches.quotaOverview.Peek(quotaKey); ok {
					quotaCopy := quotaDTO
					commit(func() {
						payload.Quota = &quotaCopy
					})
				}
			}
		}()
	}

	// Honor spaBootstrapTimeout strictly even if an un-cancellable worker (such as a mutex-held
	// stargazer read) runs past the budget; freeze writes before snapshotting the response.
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}

	mu.Lock()
	closed = true
	if pluginsResult != nil && healthResult.CPAManagementAPI != "unsupported" && healthResult.CPAManagementAPI != "disabled" {
		payload.Plugins = pluginsResult
	}
	// Re-read plugin update availability after parallel workers (including plugin identity
	// hydration) finish so the embedded bootstrap status never trails a concurrent fill.
	if payload.Updates != nil {
		updates := *payload.Updates
		updates.PluginUpdateAvailable = h.pluginIdentities.hasPendingUpdates()
		payload.Updates = &updates
	}
	snapshot := *payload
	mu.Unlock()
	return &snapshot
}

// marshalSafeInlineJSON serializes v to JSON escaped for safe embedding inside a
// browser <script> tag (<, >, &, U+2028, U+2029 cannot break out of script context).
func marshalSafeInlineJSON(v any) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	replacer := strings.NewReplacer(
		"<", `\u003c`,
		">", `\u003e`,
		"&", `\u0026`,
		"\u2028", `\u2028`,
		"\u2029", `\u2029`,
	)
	return replacer.Replace(string(raw)), nil
}

func (h *Handler) injectSPABootstrapAndPreloads(indexHTML string, request *http.Request) string {
	if h == nil || h.cfg.IsDemoMode || h.auth == nil || !h.auth.Valid(request) {
		return indexHTML
	}
	var headSnippets strings.Builder

	// 1. Dynamic modulepreload / stylesheet hints for AppLayout + target landing route
	routePath := h.resolveSPAConsolePath(request.URL.Path)
	if !strings.HasPrefix(routePath, "/authorize/") {
		if manifest := loadBootManifest(web.Dist); manifest != nil {
			seen := make(map[string]struct{}, 8)
			addAssets := func(assets []string) {
				for _, asset := range assets {
					asset = strings.TrimPrefix(strings.TrimSpace(asset), "/")
					if asset == "" || strings.Contains(asset, `"`) || strings.Contains(asset, "<") {
						continue
					}
					if _, dup := seen[asset]; dup {
						continue
					}
					seen[asset] = struct{}{}
					href := "./" + asset
					if strings.Contains(indexHTML, href) {
						continue
					}
					if strings.HasSuffix(asset, ".js") {
						headSnippets.WriteString("\n    <link rel=\"modulepreload\" crossorigin href=\"")
						headSnippets.WriteString(href)
						headSnippets.WriteString("\">")
					} else if strings.HasSuffix(asset, ".css") {
						headSnippets.WriteString("\n    <link rel=\"stylesheet\" crossorigin href=\"")
						headSnippets.WriteString(href)
						headSnippets.WriteString("\">")
					}
				}
			}
			addAssets(manifest.AppLayout)
			if routeAssets := manifest.Routes[routePath]; len(routeAssets) > 0 {
				addAssets(routeAssets)
			}
		}
	}

	// 2. Secret-free authenticated bootstrap snapshot
	if bootstrap := h.buildSPABootstrap(request, routePath); bootstrap != nil {
		if encoded, err := marshalSafeInlineJSON(bootstrap); err == nil {
			headSnippets.WriteString("\n    <script>window.__OMCPA_BOOTSTRAP__ = ")
			headSnippets.WriteString(encoded)
			headSnippets.WriteString(";</script>")
		}
	}

	if headSnippets.Len() == 0 {
		return indexHTML
	}
	if idx := strings.Index(indexHTML, "</head>"); idx >= 0 {
		return indexHTML[:idx] + headSnippets.String() + "\n  " + indexHTML[idx:]
	}
	return indexHTML
}
