package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/oh-my-cpa/oh-my-cpa/internal/applog"
	"github.com/oh-my-cpa/oh-my-cpa/internal/auth"
	"github.com/oh-my-cpa/oh-my-cpa/internal/backup"
	"github.com/oh-my-cpa/oh-my-cpa/internal/config"
	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/discovery"
	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	appcrypto "github.com/oh-my-cpa/oh-my-cpa/internal/crypto"
	"github.com/oh-my-cpa/oh-my-cpa/internal/domain"
	"github.com/oh-my-cpa/oh-my-cpa/internal/exchangerate"
	"github.com/oh-my-cpa/oh-my-cpa/internal/fontasset"
	"github.com/oh-my-cpa/oh-my-cpa/internal/pricing"
	"github.com/oh-my-cpa/oh-my-cpa/internal/ranking"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
	"github.com/oh-my-cpa/oh-my-cpa/internal/security"
	"github.com/oh-my-cpa/oh-my-cpa/internal/statecoord"
	"github.com/oh-my-cpa/oh-my-cpa/internal/web"
)

type Handler struct {
	agent agentState
	// modelSquare holds non-secret provenance shared by HTTP and Agent reads.
	modelSquare     modelSquareCache
	browserRuns     browserRuns
	playgroundSlots chan struct{}
	cfg             config.Config
	repo            *repository.Repository
	cipher          *appcrypto.Cipher
	discoverer      *discovery.Discoverer
	logger          *slog.Logger
	// consoleRoot is the built console's root: the directory holding index.html,
	// manifest.webmanifest and the icons that manifest names. Production points it at
	// the embedded dist; a test points it at the committed web/public directory,
	// because the embed is fixed at build time and the installable-app routes must be
	// testable in a checkout that has not built the frontend.
	consoleRoot fs.FS
	// serviceLog is the bounded copy of this process's own log the console reads;
	// nil when the logger was not built with the applog tee.
	serviceLog *applog.Buffer
	auth       *auth.Manager
	// usage reports the background capture pipeline; nil when ingestion is off.
	usage usagePipeline
	// usageMaintenance folds and rolls stored usage; nil in a demonstration and in
	// handler tests, where retention is reported from configuration alone.
	usageMaintenance UsageMaintenance
	// pricing serves model prices and the OpenRouter sync; nil until SetPricing.
	pricing       PricingManager
	exchangeRates *exchangerate.Service
	ranking       *ranking.Service
	// release observes both products' published versions; nil until SetRelease. Nil
	// means the page reports "not checked yet" rather than failing.
	release ReleaseManager
	// maintenance runs the database-wide maintenance actions; nil until
	// SetMaintenance, and nil in a deployment that does not offer them.
	maintenance     MaintenanceManager
	databaseBackups *backup.Manager
	// updater is the sidecar that applies updates; nil until SetUpdater, and nil in a
	// demonstration. manifests downloads the signed manifest a console update needs.
	updater         UpdateManager
	manifests       ManifestSource
	isContainerised bool
	// updatePollInterval overrides how often a running update is re-read; tests set it.
	updatePollInterval time.Duration
	// updateWatchers counts the goroutines waiting to record an update's outcome;
	// stopUpdateWatchers ends their wait at shutdown, so none writes to a closed database.
	updateWatchers     sync.WaitGroup
	updateWatchContext context.Context
	stopUpdateWatchers context.CancelFunc
	// autoUpdateTried tracks the last target version automatically attempted per product
	// in this process so a failing or rolled-back release is never retried in a loop.
	autoUpdateMu    sync.Mutex
	autoUpdateTried map[string]string
	// fontInstaller downloads Google Fonts families for the font library. It is built on
	// first use from the configured stylesheet URL; tests set it to a local fixture.
	fontInstaller     *fontasset.GoogleInstaller
	fontInstallerErr  error
	fontInstallerOnce sync.Once
	outboundTransport http.RoundTripper
	// pluginIdentities remembers installed plugins' store identities and update observations.
	// Plugins CPA has not loaded borrow their identity from this same snapshot.
	pluginIdentities *pluginIdentityCache
	// releaseToken is the gateway's GitHub token, read from its configuration for Oh My CPA's own
	// release and star-count reads and held for a few minutes.
	releaseToken releaseTokenCache
	// updateSignals tells open consoles that the stored update observations moved, so the
	// navigation's update indicators follow the sweep instead of its next poll.
	updateSignals updateSignals
	// nowFn overrides the clock for the surfaces whose window is not the caller's to set:
	// the token-activity grid, the dashboard's all-time and calendar windows, quota reads and the price book's
	// recent traffic. Nil means the wall
	// clock; only the demo dataset export sets it.
	nowFn func() time.Time

	siwcBindings siwcBindingStore

	rankingAuditMu       sync.Mutex
	rankingAdmittedReqID string

	configMu       sync.Mutex
	startTime      time.Time
	limiter        *loginLimiter
	trustedProxies []*net.IPNet
	// quotaAutoRefresh is the background quota refresh's memory of its own attempts.
	quotaAutoRefresh quotaAutoRefreshState
	// quotaAutoPause tracks dirty headerless traffic and serializes real-time header evaluations.
	quotaAutoPause quotaAutoPauseState
	// quotaReadGates paces the providers that rate-limit quota reads; see quota_read_gate.go.
	quotaReadGates quotaReadGates
	// claudeResetGrantsDelay overrides quota.DefaultClaudeResetGrantsDelay; tests set it to 0.
	claudeResetGrantsDelay *time.Duration
	warmupRuntime          warmupRuntime
	// providerWrites serialises whole-list provider configuration writes; see
	// management_provider_writes.go for why one global permit is required.
	providerWrites             providerWriteGate
	bootID                     string
	pendingRemapMu             sync.Mutex
	pendingRemapsLoaded        bool
	pendingRemaps              []pendingConnectionRemap
	sharedAuthIndexMu          sync.Mutex
	sharedAuthIndexPersistMu   sync.Mutex
	sharedAuthIndexesLoaded    bool
	sharedAuthIndexes          map[management.ConfigKeyFamily]map[string]struct{}
	sharedAuthIndexesGen       uint64
	sharedAuthIndexesPersisted uint64
	providerBalancesMu         sync.Mutex
	chineseHolidays            *pricing.ChinaHolidayReference
	// beforeProviderNamesSave is a test seam for holding one overlay write open
	// while another provider request is issued. Production leaves it nil.
	beforeProviderNamesSave func()
	// providerKeyMasks caches the auth index to provider key mask mapping the
	// request list needs; see usage_provider_key_masks.go.
	providerKeyMasks *providerKeyMaskCache
	// identityArchive deduplicates background writes to archived_credentials and
	// archived_providers when upstream identity observations have not moved.
	identityArchive identityArchiveTracker
	// stateCoord projects high-frequency CPA configuration state in memory with
	// 250ms debounced write-behind persistence and SSE reconciliation; nil until
	// EnableStateCoordinator is called.
	stateCoord *statecoord.Coordinator[projectedConfigState]
	// cpaPushRefreshActive reports whether CPA's live RESP usage subscription is
	// connected and confirmed {"support_refresh":true}. Accessed atomically
	// because EnableStateCoordinator starts the refresh loop before app wiring
	// attaches the ingest runner callback.
	cpaPushRefreshActive atomic.Pointer[func() bool]
	// instanceClient caches the decrypted management.Client keyed by instance
	// endpoint and ciphertext/nonce so routine API calls avoid redundant AEAD
	// decrypts and client allocations while automatically invalidating on updates.
	instanceClient cachedInstanceClient
	// refreshWaker notifies named background refresh tasks when their schedule changes.
	refreshWaker func(string)
	// githubRateLimitURL overrides GitHub's /rate_limit endpoint in tests; empty uses api.github.com.
	githubRateLimitURL string
	// analyticsCache caches sealed and sliding analytics segments/responses; see analytics_cache.go.
	analyticsCache *analyticsCache
	// readCaches deduplicates concurrent upstream management reads and caches secret-free
	// projections briefly while StateCoordinator is active; see read_cache.go.
	readCaches *handlerReadCaches
}

// now is the handler's view of the clock.
//
// Most reads take explicit bounds and are anchored by their caller, but the token-activity
// grid is a rolling year that ends "today", so the clock is the only thing that can anchor
// it. The demonstration's dataset is seeded at a fixed instant rather than at the export
// machine's wall clock, so without this seam the exported grid described the export
// machine's year while every day it queried, and every value it found, sat nine months
// earlier - the grid rendered a quarter full, which is what a broken fixture looks like.
func (h *Handler) now() time.Time {
	if h.nowFn != nil {
		return h.nowFn()
	}
	return time.Now()
}

func NewHandler(cfg config.Config, repo *repository.Repository, cipher *appcrypto.Cipher, logger *slog.Logger, authManager *auth.Manager) *Handler {
	handler := &Handler{
		playgroundSlots:  make(chan struct{}, 4),
		consoleRoot:      consoleRootFiles(),
		cfg:              cfg,
		repo:             repo,
		cipher:           cipher,
		discoverer:       discovery.NewDiscoverer(cipher),
		logger:           logger,
		serviceLog:       applog.BufferOf(logger),
		auth:             authManager,
		startTime:        time.Now(),
		limiter:          newLoginLimiter(),
		trustedProxies:   parseTrustedProxyNetworks(cfg.TrustedProxyCIDRs),
		providerWrites:   newProviderWriteGate(),
		bootID:           uuid.NewString(),
		chineseHolidays:  pricing.NewChinaHolidayReference(),
		providerKeyMasks: newProviderKeyMaskCache(),
		pluginIdentities: newPluginIdentityCache(),
		analyticsCache:   newAnalyticsCache(),
	}
	handler.readCaches = newHandlerReadCaches(handler.now)
	if handler.logger == nil {
		// A handler built without a logger - which several tests do - must still be able
		// to log. Leaving it nil turns any log line on a request path into a panic served
		// to the caller, which is a far worse outcome than a default logger.
		handler.logger = slog.Default()
	}
	handler.loadPendingConnectionRemapsOnStartup()
	handler.loadSharedProviderAuthIndexesOnStartup()
	return handler
}

// SetOutboundTransport configures OMC-owned external downloads, not CPA or updater connections.
func (h *Handler) SetOutboundTransport(transport http.RoundTripper) {
	h.outboundTransport = transport
}

// SetRefreshWaker connects preference writes to the unified background refresh scheduler.
func (h *Handler) SetRefreshWaker(waker func(string)) {
	h.refreshWaker = waker
}

func (h *Handler) wakeRefresh(names ...string) {
	if h == nil || h.refreshWaker == nil {
		return
	}
	for _, name := range names {
		h.refreshWaker(name)
	}
}

func (h *Handler) Router() http.Handler {
	base := h.cfg.BasePath
	router := h.routes()
	// chi's nested wildcard route also matches the bare mount path. Handle the
	// canonical slash before it reaches the mounted router.
	mounted := http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if base != "/" && request.URL.Path == base {
			http.Redirect(writer, request, base+"/", http.StatusPermanentRedirect)
			return
		}
		router.ServeHTTP(writer, request)
	})
	return securityHeaders(mounted)
}

// routes builds the routing table.
//
// It is separate from Router so the demo policy test can walk the table the server
// actually serves instead of a copy of it: the classification has to be total over
// the real routes, and a second list would prove nothing about the first.
func (h *Handler) routes() chi.Router {
	router := chi.NewRouter()
	router.Use(securityHeaders)
	router.Use(assignRequestID)
	// The demo boundary has to sit above the routing table, because it classifies the
	// route rather than the handler: see demo_policy.go. Outside demo mode the guard
	// is not installed at all.
	router.Use(h.demoGuard)
	base := h.cfg.BasePath
	if base == "" {
		base = "/"
	}
	if base != "/" {
		// Crawlers read robots.txt only at the origin's root, which a mounted console also
		// answers when it is reached directly rather than through a path-forwarding proxy.
		router.Get("/robots.txt", h.robots)
		router.Head("/robots.txt", h.robots)
	}
	router.Route(base, func(r chi.Router) {
		r.Route("/api", func(apiRouter chi.Router) {
			apiRouter.Use(compressAPIResponses)
			apiRouter.Get("/healthz", h.healthz)
			apiRouter.Route("/auth", func(authRouter chi.Router) {
				authRouter.Post("/login", h.login)
				authRouter.Get("/session", h.session)
				authRouter.Get("/database-backup/callback", h.databaseBackupOAuthCallback)
				authRouter.Post("/logout", h.logout)
				authRouter.NotFound(h.notFound)
				authRouter.MethodNotAllowed(h.methodNotAllowed)
			})
			apiRouter.Post("/mcp", h.serveMCPPost)
			apiRouter.Get("/mcp", h.serveMCPGet)
			apiRouter.Delete("/mcp", h.serveMCPDelete)
			apiRouter.With(h.requireConsoleOrCapability).Get("/events", h.stateEventsLive)
			apiRouter.Route("/v1", func(v1 chi.Router) {
				v1.Use(h.requireConsoleOrCapability)
				v1.Get("/events", h.stateEventsLive)
				v1.Get("/management/state", h.getProjectedState)
				v1.Get("/capabilities", h.listCapabilities)
				v1.Post("/capabilities/invoke", h.invokeCapability)
				v1.Get("/capabilities/operations/{id}", h.getCapabilityOperation)
				v1.Get("/agent/session", h.currentAgent)
				v1.Get("/agent/mcp", h.agentMCPOverview)
				v1.Get("/agent/images/{id}", h.agentImage)
				v1.Post("/agent/data-rows", h.agentDataRows)
				v1.Post("/agent/session/reset", h.resetAgent)
				v1.Post("/agent/run", h.startAgentRun)
				v1.Get("/agent/operations/{id}", h.getCapabilityOperation)
				v1.Post("/agent/operations/{id}/decision", h.decideAgentOperation)
				v1.Post("/agent/operations/{id}/oauth", h.startAgentOAuth)
				v1.Get("/playground/models", h.listPlaygroundModels)
				v1.Post("/playground/chat", h.startPlaygroundRun)
				v1.Get("/{workspace:agent|playground}/runs/active", h.currentBrowserRun)
				v1.Get("/{workspace:agent|playground}/runs/{id}", h.subscribeBrowserRun)
				v1.Post("/{workspace:agent|playground}/runs/{id}/cancel", h.cancelBrowserRun)
				v1.Post("/instances/default/discover", h.discoverDefault)
				v1.Get("/resources", h.listResources)
				v1.Patch("/resources/{id}/override", h.updateResourceOverride)
				v1.Get("/management/model-square", h.listModelSquare)
				v1.Post("/management/model-square/refresh-catalogs", h.refreshModelSquareCatalogs)
				v1.Get("/management/overview", h.managementOverview)
				v1.Get("/management/dashboard", h.dashboard)
				v1.Get("/management/dashboard/tail", h.dashboardTail)
				v1.Get("/management/dashboard/token-heatmap", h.dashboardTokenHeatmap)
				v1.Get("/management/dashboard/models", h.dashboardModels)
				v1.Get("/management/dashboard/providers", h.dashboardProviders)
				v1.Get("/management/insights/cube", h.insightsCube)
				v1.Get("/management/insights/rhythm", h.insightsRhythm)
				v1.Get("/management/insights/clients", h.insightsClients)
				v1.Get("/management/trends/quota", h.trendsQuota)
				v1.Get("/management/trends/usage", h.trendsUsage)
				v1.Get("/management/trends/telemetry", h.trendsTelemetry)
				v1.Get("/management/ranking/status", h.getRankingStatus)
				v1.Get("/management/ranking/leaderboard", h.getRankingLeaderboard)
				v1.Get("/management/ranking/avatars/{id}", h.getRankingAvatarImage)
				v1.Head("/management/ranking/avatars/{id}", h.headRankingAvatarImage)
				v1.Get("/management/ranking/avatars/github/{user_id}", h.getRankingGitHubAvatar)
				v1.Head("/management/ranking/avatars/github/{user_id}", h.headRankingGitHubAvatar)
				v1.Get("/management/ranking/preview", h.previewRankingDay)
				v1.Put("/management/ranking/settings", h.putRankingSettings)
				v1.Post("/management/ranking/register/start", h.postRankingRegisterStart)
				v1.Post("/management/ranking/register/complete", h.postRankingRegisterComplete)
				v1.Delete("/management/ranking/register/pending", h.deleteRankingRegisterPending)
				v1.Post("/management/ranking/sync", h.postRankingSync)
				v1.Post("/management/ranking/withdraw", h.postRankingWithdraw)
				v1.Post("/management/ranking/reset", h.postRankingReset)
				v1.Get("/management/logs", h.managementLogs)
				v1.Delete("/management/logs", h.clearManagementLogs)
				v1.Get("/management/logs/status", h.managementLogsStatus)
				v1.Get("/management/service-logs", h.serviceLogs)
				v1.Get("/management/request-error-logs", h.requestErrorLogs)
				v1.Get("/management/request-error-logs/{name}", h.downloadRequestErrorLog)
				v1.Get("/management/request-logs/{id}", h.downloadRequestLogByID)
				v1.Get("/custom-icons", h.listCustomIcons)
				v1.Post("/custom-icons/preview", h.previewCustomIcon)
				v1.Post("/custom-icons", h.createCustomIcon)
				v1.Patch("/custom-icons/{id}", h.updateCustomIcon)
				v1.Delete("/custom-icons/{id}", h.deleteCustomIcon)
				v1.Get("/custom-icons/{id}/content", h.customIconContent)
				v1.Head("/custom-icons/{id}/content", h.customIconContent)
				v1.Get("/fonts", h.listFonts)
				v1.Post("/fonts/google", h.installGoogleFont)
				v1.Post("/fonts/upload", h.uploadFont)
				v1.Delete("/fonts/{id}", h.deleteFont)
				v1.Get("/fonts/{id}/faces/{faceId}", h.fontFaceContent)
				v1.Head("/fonts/{id}/faces/{faceId}", h.fontFaceContent)
				v1.Get("/exchange-rates", h.listExchangeRates)
				v1.Post("/exchange-rates/refresh", h.refreshExchangeRates)
				v1.Get("/preferences", h.listPreferences)
				v1.Get("/preferences/{key}", h.getPreference)
				v1.Put("/preferences/{key}", h.putPreference)
				v1.Get("/usage/ingest-status", h.dashboardIngestStatus)
				v1.Post("/usage/ingest/refresh", h.refreshUsageIngest)
				// Pricing: the price book, the editor's per-model read, the stored
				// OpenRouter snapshot for the picker, and the operator actions.
				v1.Get("/pricing", h.listPricing)
				v1.Get("/pricing/attention", h.getPricingAttention)
				v1.Get("/pricing/catalog", h.getPricingCatalog)
				v1.Get("/pricing/models/{model}", h.getPricingModel)
				v1.Put("/pricing/models/{model}", h.updatePricingModel)
				v1.Delete("/pricing/models/{model}", h.deletePricingModel)
				v1.Post("/pricing/models/{model}/dismiss-candidate", h.dismissPricingCandidate)
				v1.Post("/pricing/models/{model}/price-unpriced", h.priceUnpricedUsage)
				v1.Put("/pricing/channels/{channel}", h.updatePricingChannel)
				v1.Delete("/pricing/channels/{channel}", h.deletePricingChannel)
				v1.Post("/pricing/price-unpriced", h.priceAllUnpricedUsage)
				v1.Post("/pricing/sync", h.startPricingSync)
				v1.Get("/pricing/sync-schedule", h.getPricingSyncSchedule)
				v1.Put("/pricing/sync-schedule", h.updatePricingSyncSchedule)
				v1.Get("/usage/events", h.listUsageEvents)
				v1.Get("/usage/events/{id}", h.getUsageEvent)
				v1.Get("/usage/events/{id}/request-log", h.downloadUsageEventRequestLog)
				v1.Get("/usage/facets", h.listUsageFacets)
				v1.Get("/usage/live", h.usageLive)
				v1.Get("/usage/routing", h.usageRouting)
				v1.Get("/management/auth-files", h.listManagementAuthFiles)
				v1.Get("/management/auth-files/safe-fields", h.getManagementAuthFileSafeFields)
				v1.Get("/management/auth-files/model-aliases", h.listManagementOAuthModelAliases)
				v1.Get("/management/auth-files/excluded-models", h.listManagementOAuthExcludedModels)
				v1.Get("/management/auth-files/request-scoped-errors", h.listManagementOAuthRequestScopedErrors)
				v1.Get("/management/auth-files/provider-models", h.listManagementOAuthProviderModels)
				v1.Get("/management/auth-files/models", h.listManagementAuthFileModels)
				v1.Post("/management/auth-files", h.uploadManagementAuthFiles)
				v1.Patch("/management/auth-files/status", h.patchManagementAuthFileStatus)
				v1.Patch("/management/auth-files/fields", h.patchManagementAuthFileFields)
				v1.Put("/management/auth-files/display-name", h.putManagementAuthFileDisplayName)
				v1.Post("/management/auth-files/refresh", h.refreshManagementAuthFile)
				v1.Post("/management/auth-files/verify", h.verifyManagementAuthFile)
				v1.Post("/management/auth-files/vertex-import", h.importVertexServiceAccount)
				v1.Patch("/management/auth-files/model-aliases", h.patchManagementOAuthModelAliases)
				v1.Patch("/management/auth-files/excluded-models", h.patchManagementOAuthExcludedModels)
				v1.Patch("/management/auth-files/request-scoped-errors", h.patchManagementOAuthRequestScopedErrors)
				v1.Delete("/management/auth-files", h.deleteManagementAuthFiles)
				v1.Get("/management/auth-files/download", h.downloadManagementAuthFile)
				v1.Get("/management/routing", h.getRouting)
				v1.Patch("/management/routing", h.patchRouting)
				v1.Get("/management/routing/models", h.getRoutingModels)
				v1.Delete("/management/routing/session-affinity", h.deleteRoutingSessionAffinity)
				v1.Get("/management/outbound-proxy", h.getOutboundProxy)
				v1.Put("/management/outbound-proxy", h.putOutboundProxy)
				v1.Get("/management/github-token", h.getGitHubToken)
				v1.Put("/management/github-token", h.putGitHubToken)
				v1.Post("/management/github-token/test", h.testGitHubToken)
				v1.Get("/management/config", h.managementConfigGet)
				v1.Patch("/management/config", h.managementConfigPatch)
				v1.Put("/management/config/source", h.managementConfigSourcePut)
				v1.Get("/management/config/source", h.managementConfigSourceGet)
				v1.Get("/management/config/backups", h.listConfigBackups)
				v1.Post("/management/config/backups", h.createConfigBackup)
				v1.Put("/management/config/backups/settings", h.putConfigBackupSettings)
				v1.Get("/management/config/backups/{id}", h.getConfigBackup)
				v1.Delete("/management/config/backups/{id}", h.deleteConfigBackup)
				v1.Post("/management/config/backups/{id}/restore", h.restoreConfigBackup)
				v1.Put("/management/config/{key}", h.managementConfigPutScalar)
				v1.Get("/management/api-keys", h.listClientAPIKeys)
				v1.Post("/management/api-keys", h.createClientAPIKey)
				v1.Put("/management/api-keys/{index}", h.updateClientAPIKey)
				v1.Delete("/management/api-keys/{index}", h.deleteClientAPIKey)
				// Key aliases are Oh My CPA's own metadata keyed by the usage
				// fingerprint, so they are separate from the CPA config writes above.
				v1.Get("/management/client-key-aliases", h.listClientKeyAliases)
				v1.Put("/management/client-key-aliases", h.putClientKeyAlias)
				v1.Delete("/management/client-key-aliases/{fingerprint}", h.deleteClientKeyAlias)
				v1.Get("/management/client-key-usage", h.clientKeyUsage)
				v1.Get("/management/providers", h.listManagementProviders)
				v1.Get("/management/providers/balances", h.listProviderBalances)
				v1.Post("/management/providers/balances/refresh", h.refreshProviderBalances)
				v1.Get("/management/providers/pending-remaps", h.listPendingProviderRemaps)
				v1.Post("/management/providers/pending-remaps/{id}/resolve", h.resolvePendingProviderRemap)
				v1.Get("/management/identity-directory", h.getIdentityDirectory)
				v1.Post("/management/providers", h.createManagementProvider)
				v1.Post("/management/providers/pull-models", h.pullProviderModels)
				v1.Post("/management/providers/probe", h.probeProvider)
				v1.Put("/management/providers/{id}", h.updateManagementProvider)
				v1.Put("/management/providers/{id}/name", h.putManagementProviderName)
				v1.Delete("/management/providers/{id}", h.deleteManagementProvider)
				v1.Patch("/management/providers/status", h.patchManagementProviderStatus)
				v1.Get("/management/oauth/providers", h.listOAuthProviders)
				v1.Post("/management/oauth/start", h.startOAuthFlow)
				v1.Post("/management/oauth/siwc/bind", h.startSIWCBinding)
				v1.Get("/management/oauth/siwc/status", h.getSIWCBindingStatus)
				v1.Post("/management/oauth/siwc/callback", h.submitSIWCBindingCallback)
				v1.Delete("/management/oauth/siwc/session", h.cancelSIWCBinding)
				v1.Get("/management/oauth/status", h.getOAuthStatus)
				v1.Post("/management/oauth/callback", h.handleOAuthCallback)
				v1.Delete("/management/oauth/session", h.cancelOAuthSession)
				v1.Get("/management/quota", h.getQuotaOverview)
				v1.Get("/management/quota/ledger", h.getQuotaLedger)
				v1.Post("/management/quota/reset", h.resetCredentialQuota)
				v1.Post("/management/quota/clear-cooldown", h.clearCredentialCooldown)
				v1.Post("/management/quota/refresh", h.refreshCredentialQuota)
				v1.Post("/management/quota/redeem-credit", h.redeemCodexResetCredit)
				v1.Get("/management/quota/warmup/settings", h.getWarmupSettings)
				v1.Post("/management/quota/warmup/tasks", h.createWarmupTask)
				v1.Put("/management/quota/warmup/tasks/{id}", h.updateWarmupTask)
				v1.Delete("/management/quota/warmup/tasks/{id}", h.deleteWarmupTask)
				v1.Post("/management/quota/warmup/tasks/{id}/run", h.runWarmupTask)
				v1.Delete("/management/quota/warmup/runs", h.clearWarmupRuns)
				v1.Get("/management/quota/{authIndex}", h.getCredentialQuotaDetail)
				v1.Get("/management/quota/{authIndex}/capacity", h.getQuotaCapacityHistory)
				v1.Get("/management/quota/{authIndex}/subscription-cycle", h.getQuotaSubscriptionCycle)

				v1.Post("/management/system/database-backup-authorization", h.startDatabaseBackupOAuth)
				v1.Get("/management/system/database-backup-authorization/{id}", h.getDatabaseBackupOAuth)
				v1.Post("/management/system/database-backup-authorization/{id}/complete", h.completeDatabaseBackupOAuth)
				v1.Delete("/management/system/database-backup-authorization/{id}", h.cancelDatabaseBackupOAuth)
				v1.Get("/management/system/database-backup-automation", h.getDatabaseAutomation)
				v1.Put("/management/system/database-backup-automation", h.putDatabaseAutomation)
				v1.Post("/management/system/database-backup-automation/run", h.runDatabaseAutomation)
				v1.Post("/management/system/database-backup-destinations/{id}/probe", h.probeDatabaseDestination)
				v1.Get("/management/system/database-backup-recovery-profile", h.downloadDatabaseRecoveryProfile)
				v1.Get("/management/system/database-backup-archives", h.listDatabaseArchives)
				v1.Get("/management/system/database-backup-archives/{key}/download", h.downloadDatabaseArchive)
				v1.Post("/management/system/database-backup-archives/inspect", h.inspectDatabaseArchive)
				v1.Get("/management/system/database-backups", h.listDatabaseBackups)
				v1.Post("/management/system/database-backups", h.createDatabaseBackup)
				v1.Get("/management/system/database-backups/{id}/download", h.downloadDatabaseBackup)
				v1.Get("/management/system/database-backup-jobs/{id}", h.getDatabaseBackupJob)
				v1.Delete("/management/system/database-backup-jobs/{id}", h.deleteDatabaseBackup)
				v1.Post("/management/system/database-restores", h.uploadDatabaseRestore)
				v1.Post("/management/system/database-restores/{id}/apply", h.applyDatabaseRestore)
				v1.Get("/management/system", h.getSystemInfo)
				v1.Get("/management/system/diagnostics", h.getSystemDiagnostics)
				v1.Get("/management/system/releases", h.getSystemReleases)
				v1.Get("/management/system/repository", h.getSystemRepository)
				v1.Get("/management/system/updates", h.getSystemUpdates)
				v1.Get("/management/system/live", h.systemLive)
				v1.Post("/management/system/check-updates", h.postSystemCheckUpdates)
				v1.Get("/management/system/updater", h.getSystemUpdater)
				v1.Post("/management/system/updater/apply", h.postSystemUpdaterApply)
				v1.Get("/management/system/maintenance", h.getSystemMaintenance)
				v1.Post("/management/system/maintenance/checkpoint", h.postSystemMaintenanceCheckpoint)
				v1.Post("/management/system/maintenance/vacuum", h.postSystemMaintenanceVacuum)
				v1.Get("/management/system/data-retention", h.getDataRetention)
				v1.Put("/management/system/data-retention", h.putDataRetention)
				v1.Get("/management/plugins", h.listPlugins)
				v1.Get("/management/plugins/settings", h.getPluginSettings)
				v1.Put("/management/plugins/settings", h.putPluginSettings)
				v1.Patch("/management/plugins/{id}/enabled", h.setPluginEnabled)
				v1.Post("/management/plugins/{id}/models/refresh", h.refreshPluginModels)
				v1.Delete("/management/plugins/{id}", h.deletePlugin)
				v1.Get("/management/plugins/{id}/config", h.getPluginConfig)
				v1.Put("/management/plugins/{id}/config", h.setPluginConfig)
				v1.Get("/management/plugin-store", h.listPluginStore)
				v1.Post("/management/plugin-store/{id}/install", h.installPlugin)
				// The credential a CPAMC-native plugin page reads from browser storage.
				v1.Get("/management/cpa-credential", h.getCPACredential)
				// A plugin's own page and the plugin routes its script calls.
				v1.Get(PLUGIN_HOST_ROUTE+"/v0/resource/plugins/*", h.servePluginResource)
				for _, method := range []string{http.MethodGet, http.MethodHead} {
					v1.Method(method, PLUGIN_HOST_ROUTE+management.PluginScopedRoutePrefix+"{id}/*", http.HandlerFunc(h.serveScopedPluginRoute))
				}
				v1.Method(http.MethodDelete, PLUGIN_HOST_ROUTE+management.PluginScopedRoutePrefix+"{id}/*", http.HandlerFunc(h.serveScopedPluginRouteDelete))
				for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch} {
					v1.Method(method, PLUGIN_HOST_ROUTE+management.PluginScopedRoutePrefix+"{id}/*", http.HandlerFunc(h.serveScopedPluginRouteWithBody))
				}
				for _, prefix := range []string{management.PluginRoutePrefix, management.PluginRouteV8Prefix} {
					for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodDelete} {
						v1.Method(method, PLUGIN_HOST_ROUTE+prefix+"*", http.HandlerFunc(h.servePluginRoute))
					}
					for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch} {
						v1.Method(method, PLUGIN_HOST_ROUTE+prefix+"*", http.HandlerFunc(h.servePluginRouteWithBody))
					}
				}
				v1.Get(PLUGIN_HOST_ROUTE+management.PluginModelsPath, h.servePluginModels)
				v1.Get("/management/audit/events", h.listAuditEvents)
				v1.Get("/management/audit/summary", h.summarizeAuditEvents)
				v1.Get("/management/audit/export", h.exportAuditEvents)
				v1.NotFound(h.notFound)
				v1.MethodNotAllowed(h.methodNotAllowed)
			})
			apiRouter.NotFound(h.notFound)
			apiRouter.MethodNotAllowed(h.methodNotAllowed)
		})
		r.Route("/media", func(mediaRouter chi.Router) {
			mediaRouter.NotFound(h.notFound)
			mediaRouter.MethodNotAllowed(h.methodNotAllowed)
		})
		// Brand SVGs are public build assets. Without explicit static routes,
		// the SPA fallback returns index.html and every <img>/mask URL fails to
		// decode even though the generated file exists in the embedded dist.
		r.Get("/assets/*", h.asset)
		r.Head("/assets/*", h.asset)
		r.Get("/lobe-icons/*", h.asset)
		r.Head("/lobe-icons/*", h.asset)
		r.Get("/robots.txt", h.robots)
		r.Head("/robots.txt", h.robots)
		r.Get("/favicon.svg", h.asset)
		r.Head("/favicon.svg", h.asset)
		// The installable-app surface. These do not go through asset(): their names are
		// stable rather than content-hashed, so asset()'s immutable policy would pin an
		// old manifest and icons in the browser. See pwa.go.
		r.Get("/manifest.webmanifest", h.manifest)
		r.Head("/manifest.webmanifest", h.manifest)
		r.Get("/icons/*", h.appIcon)
		r.Head("/icons/*", h.appIcon)
		r.Get("/*", h.spa)
		r.Head("/*", h.spa)
		r.MethodNotAllowed(h.methodNotAllowed)
	})
	return router
}

type loginRequest struct {
	Password string `json:"password"`
	// Remember asks for the long session ("keep me signed in"). The key itself is never kept.
	Remember bool `json:"remember"`
}

// AuthSessionResponseDTO reports the current console authentication state.
type AuthSessionResponseDTO struct {
	Authenticated bool `json:"authenticated"`
	Demo          bool `json:"demo,omitempty"`
}

// HealthzResponseDTO reports service, database, and CPA management API readiness.
type HealthzResponseDTO struct {
	Status           string                         `json:"status"`
	Version          string                         `json:"version"`
	DatabaseStatus   string                         `json:"database_status"`
	CPAConnected     bool                           `json:"cpa_connected"`
	CPAManagementAPI management.ManagementAPIStatus `json:"cpa_management_api"`
}

// DiscoverResourcesResponseDTO reports the outcome of a CPA resource discovery sweep.
type DiscoverResourcesResponseDTO struct {
	Status          string   `json:"status"`
	InstanceID      string   `json:"instance_id"`
	DiscoveredCount int      `json:"discovered_count"`
	UnclaimedCount  int      `json:"unclaimed_count"`
	DurationMS      int64    `json:"duration_ms"`
	Errors          []string `json:"errors"`
}

// ResourceListResponseDTO lists discovered CPA resources.
type ResourceListResponseDTO struct {
	Resources []resourceResponse `json:"resources"`
	Total     int                `json:"total"`
}

// ResourceOverrideResponseDTO wraps an updated discovered resource projection.
type ResourceOverrideResponseDTO struct {
	Status   string           `json:"status"`
	Resource resourceResponse `json:"resource"`
}

// @Summary Sign in to the console
// @Description Authenticate using the CPA management key and issue a session cookie.
// @Tags Auth
// @Accept json
// @Produce json
// @Param body body loginRequest true "Login credentials"
// @Success 200 {object} AuthSessionResponseDTO
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 403 {object} ErrorResponseDTO
// @Failure 413 {object} ErrorResponseDTO
// @Failure 429 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /auth/login [post]
func (h *Handler) login(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	if !sameOrigin(request) {
		writeError(writer, http.StatusForbidden, "same-origin request required")
		return
	}

	ip := resolveClientIP(request, h.trustedProxies)
	if h.limiter != nil && h.limiter.isLocked(ip) {
		writeError(writer, http.StatusTooManyRequests, "too many failed login attempts; please try again later")
		return
	}

	if h.auth == nil {
		writeError(writer, http.StatusServiceUnavailable, "CPA management key is not configured yet; set OMCPA_CPA_MANAGEMENT_KEY first")
		return
	}
	var payload loginRequest
	decoder := json.NewDecoder(http.MaxBytesReader(writer, request.Body, 8*1024))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&payload); err != nil {
		if maxBytes, tooLarge := isRequestBodyTooLarge(err); tooLarge {
			writeRequestBodyTooLarge(writer, maxBytes)
			return
		}
		writeError(writer, http.StatusBadRequest, "management key is required")
		return
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		if maxBytes, tooLarge := isRequestBodyTooLarge(err); tooLarge {
			writeRequestBodyTooLarge(writer, maxBytes)
			return
		}
		writeError(writer, http.StatusBadRequest, "management key is required")
		return
	}
	if strings.TrimSpace(payload.Password) == "" {
		writeError(writer, http.StatusBadRequest, "management key is required")
		return
	}
	if h.cfg.IsDemoMode {
		// A public demonstration has no secret to check: the same session is issued on
		// first sight, so a visitor who lands on the sign-in card must not be able to
		// get stuck behind a key they were never given.
		if err := h.auth.Issue(writer, auth.SessionLifetime); err != nil {
			writeInternalError(writer, err)
			return
		}
		writeJSON(writer, http.StatusOK, AuthSessionResponseDTO{Authenticated: true, Demo: true})
		return
	}
	if !h.auth.KeyMatches(payload.Password) {
		if h.limiter != nil {
			h.limiter.recordFailure(ip)
		}
		_ = h.recordAudit(request, "auth.login", "auth", "operator", "failure", map[string]any{"ip": security.MaskIP(ip)})
		writeError(writer, http.StatusUnauthorized, "invalid CPA management key")
		return
	}
	if h.limiter != nil {
		h.limiter.reset(ip)
	}
	lifetime := auth.SessionLifetime
	if payload.Remember {
		lifetime = auth.RememberedSessionLifetime
	}
	_ = h.recordAudit(request, "auth.login", "auth", "operator", "success", map[string]any{"ip": security.MaskIP(ip), "remembered": payload.Remember})
	if err := h.auth.Issue(writer, lifetime); err != nil {
		writeInternalError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, AuthSessionResponseDTO{Authenticated: true})
}

// @Summary Check console session
// @Description Return whether the caller currently holds a valid console session cookie.
// @Tags Auth
// @Produce json
// @Success 200 {object} AuthSessionResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Router /auth/session [get]
func (h *Handler) session(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	if h.auth == nil || !h.auth.Valid(request) {
		if h.cfg.IsDemoMode && h.auth != nil {
			// The demonstration is open to anyone who opens the link, so the session it
			// needs is issued on first sight rather than behind a credential a visitor
			// would have to be told. Nothing is granted by it: the routes that would
			// touch a real gateway are refused by demo_policy.go, not by this cookie.
			if err := h.auth.Issue(writer, auth.SessionLifetime); err != nil {
				writeInternalError(writer, err)
				return
			}
			writeJSON(writer, http.StatusOK, AuthSessionResponseDTO{Authenticated: true, Demo: true})
			return
		}
		writeJSON(writer, http.StatusOK, AuthSessionResponseDTO{Authenticated: false})
		return
	}
	writeJSON(writer, http.StatusOK, AuthSessionResponseDTO{Authenticated: true})
}

// @Summary Sign out of the console
// @Description Clear the console session cookie.
// @Tags Auth
// @Produce json
// @Success 200 {object} AuthSessionResponseDTO
// @Failure 403 {object} ErrorResponseDTO
// @Router /auth/logout [post]
func (h *Handler) logout(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	if !sameOrigin(request) {
		writeError(writer, http.StatusForbidden, "same-origin request required")
		return
	}
	if h.auth != nil {
		h.auth.Clear(writer)
	}
	writeJSON(writer, http.StatusOK, AuthSessionResponseDTO{Authenticated: false})
}

func (h *Handler) requireAuthentication(next http.Handler) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if h.auth == nil || !h.auth.Valid(request) {
			if h.cfg.IsDemoMode && h.auth != nil {
				// The demonstration hands a session to whoever asks, so an unauthenticated
				// request is not refused: it is served, and given the cookie it was missing.
				//
				// This is not a relaxation of a boundary. Nothing is granted by the cookie
				// that the auto-issued session did not already grant - demo_policy.go is what
				// refuses the operations a demo must not perform - and refusing here would
				// break the demonstration on the platform it is deployed to: a container
				// scales to zero and runs as several instances behind one address, each with
				// its own fixture key, so a cookie minted by one is invalid at the next. The
				// first reads of a page overlap the session check that would have replaced
				// it, and a 401 among them turns the console back into a sign-in card that
				// nothing was wrong with.
				if err := h.auth.Issue(writer, auth.SessionLifetime); err != nil {
					writeInternalError(writer, err)
					return
				}
			} else {
				writeError(writer, http.StatusUnauthorized, "authentication required")
				return
			}
		}
		if request.Method != http.MethodGet && request.Method != http.MethodHead && !sameOrigin(request) {
			writeError(writer, http.StatusForbidden, "same-origin request required")
			return
		}
		next.ServeHTTP(writer, request)
	})
}

func sameOrigin(request *http.Request) bool {
	if request == nil {
		return false
	}
	origin := strings.TrimSpace(request.Header.Get("Origin"))
	if origin == "" {
		// Browsers normally send Origin for POST/PATCH. A missing Origin is
		// retained for non-browser clients; SameSite=Strict still prevents a
		// cross-site browser from attaching this session cookie.
		if referer := strings.TrimSpace(request.Header.Get("Referer")); referer != "" {
			origin = referer
		} else {
			return true
		}
	}
	parsed, err := url.Parse(origin)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" || parsed.User != nil {
		return false
	}
	expectedScheme := "http"
	if request.TLS != nil {
		expectedScheme = "https"
	} else if forwarded := strings.TrimSpace(strings.Split(request.Header.Get("X-Forwarded-Proto"), ",")[0]); forwarded != "" {
		expectedScheme = forwarded
	}
	// Reverse proxies in the supplied deployment files preserve the original
	// Host header. Do not trust X-Forwarded-Host from an untrusted direct client
	// as the comparison target, or it could make an attacker-controlled Origin
	// appear same-origin.
	return strings.EqualFold(parsed.Scheme, expectedScheme) && strings.EqualFold(parsed.Host, request.Host)
}

// @Summary Service health check
// @Description Report SQLite readiness and CPA management gateway connectivity.
// @Tags Health
// @Produce json
// @Success 200 {object} HealthzResponseDTO
// @Failure 503 {object} HealthzResponseDTO
// @Router /healthz [get]
func (h *Handler) computeHealthz(ctx context.Context) (HealthzResponseDTO, int) {
	status := "ok"
	httpStatus := http.StatusOK

	databaseStatus := "ok"
	if h.repo == nil || h.repo.SQL() == nil {
		databaseStatus = "error"
		status = "error"
		httpStatus = http.StatusServiceUnavailable
	} else if err := h.repo.ReadSQL().PingContext(ctx); err != nil {
		databaseStatus = "error"
		status = "error"
		httpStatus = http.StatusServiceUnavailable
	}

	cpaConnected := false
	// The management API state is reported beside connectivity because the
	// console blocks itself on "unsupported" and "disabled": a gateway older than
	// CPA v8, or one without a management secret, is reachable but cannot serve
	// any page.
	cpaManagementAPI := management.ManagementAPIUnknown
	if h.repo != nil {
		if instance, err := h.repo.GetInstance(ctx, defaultInstanceID()); err == nil {
			client, clientErr := h.clientForInstance(ctx, instance)
			if clientErr == nil {
				probeKey := client.CacheScope()
				loadProbe := func(probeCtx context.Context) (healthzCPAProbe, error) {
					var (
						wg     sync.WaitGroup
						apiVer management.ManagementAPIStatus
						health error
					)
					wg.Add(2)
					go func() {
						defer wg.Done()
						apiVer = client.ManagementAPI(probeCtx)
					}()
					go func() {
						defer wg.Done()
						_, health = h.readCachedAuthFilesSnapshot(probeCtx, client)
					}()
					wg.Wait()
					return healthzCPAProbe{
						connected:     health == nil,
						managementAPI: apiVer,
					}, nil
				}
				var probe healthzCPAProbe
				if h.readCaches != nil {
					probe, _ = h.readCaches.healthz.GetOrLoad(ctx, probeKey, h.readCacheTTL(5*time.Second), loadProbe)
				} else {
					probe, _ = loadProbe(ctx)
				}
				cpaManagementAPI = probe.managementAPI
				cpaConnected = probe.connected
			}
		}
	}

	if status == "ok" && !cpaConnected {
		status = "degraded"
	}

	return HealthzResponseDTO{
		Status:           status,
		Version:          h.cfg.Version,
		DatabaseStatus:   databaseStatus,
		CPAConnected:     cpaConnected,
		CPAManagementAPI: cpaManagementAPI,
	}, httpStatus
}

func (h *Handler) healthz(writer http.ResponseWriter, request *http.Request) {
	dto, httpStatus := h.computeHealthz(request.Context())
	writer.Header().Set("Cache-Control", "no-store")
	if config.BuildVersion != "" {
		writer.Header().Set("X-OMC-Build-Version", config.BuildVersion)
	}
	writeJSON(writer, httpStatus, dto)
}

// @Summary Discover CPA resources
// @Description Trigger an immediate discovery sweep against the default CPA instance.
// @Tags Resources
// @Produce json
// @Security CookieAuth
// @Success 200 {object} DiscoverResourcesResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/instances/default/discover [post]
func (h *Handler) discoverDefault(writer http.ResponseWriter, request *http.Request) {
	started := time.Now()
	instance, err := h.repo.GetInstance(request.Context(), defaultInstanceID())
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) || strings.Contains(err.Error(), sql.ErrNoRows.Error()) {
			writeError(writer, http.StatusServiceUnavailable, "default CPA instance is not configured")
			return
		}
		writeInternalError(writer, err)
		return
	}
	client, err := h.clientForInstance(request.Context(), instance)
	if err != nil {
		writeInternalError(writer, err)
		return
	}
	resources, discoveryErrors, discoverErr := h.discoverer.Discover(request.Context(), client, instance.ID)
	if discoverErr != nil {
		_ = h.repo.UpdateInstanceStatus(request.Context(), instance.ID, "error", discoverErr.Error(), nil)
		writeErrorWithDetails(writer, http.StatusBadGateway, "CPA discovery failed", discoveryErrors)
		return
	}
	// A partial discovery must never mark resources from an unavailable CPA
	// endpoint as missing. Only a complete sweep is authoritative.
	markMissing := len(discoveryErrors) == 0
	stored, err := h.repo.UpsertDiscoveredResources(request.Context(), instance.ID, resources, time.Now().UTC(), markMissing)
	if err != nil {
		writeInternalError(writer, err)
		return
	}
	now := time.Now().UTC()
	_ = h.repo.UpdateInstanceStatus(request.Context(), instance.ID, "ok", strings.Join(discoveryErrors, "; "), &now)
	unclaimedResources, listErr := h.repo.ListResources(request.Context(), string(domain.ResourceStatusUnclaimed))
	if listErr != nil {
		writeInternalError(writer, listErr)
		return
	}
	unclaimed := len(unclaimedResources)
	h.notifyModelCatalogChanged()
	writeJSON(writer, http.StatusOK, DiscoverResourcesResponseDTO{
		Status:          "ok",
		InstanceID:      instance.ID,
		DiscoveredCount: len(stored),
		UnclaimedCount:  unclaimed,
		DurationMS:      time.Since(started).Milliseconds(),
		Errors:          discoveryErrors,
	})
}

// @Summary List discovered resources
// @Description List CPA discovered resources optionally filtered by lifecycle status.
// @Tags Resources
// @Produce json
// @Security CookieAuth
// @Param status query string false "Filter by resource status"
// @Success 200 {object} ResourceListResponseDTO
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Router /v1/resources [get]
func (h *Handler) listResources(writer http.ResponseWriter, request *http.Request) {
	status := strings.TrimSpace(request.URL.Query().Get("status"))
	resources, err := h.repo.ListResources(request.Context(), status)
	if err != nil {
		if strings.Contains(err.Error(), "invalid resource status") {
			writeError(writer, http.StatusBadRequest, err.Error())
			return
		}
		writeInternalError(writer, err)
		return
	}
	response := make([]resourceResponse, 0, len(resources))
	for _, resource := range resources {
		response = append(response, toResourceResponse(resource))
	}
	writeJSON(writer, http.StatusOK, ResourceListResponseDTO{Resources: response, Total: len(response)})
}

// @Summary Update resource metadata override
// @Description Apply display name, icon, color, notes, or status overrides for a discovered resource.
// @Tags Resources
// @Accept json
// @Produce json
// @Security CookieAuth
// @Param id path string true "Resource UUID"
// @Param body body overrideRequest true "Resource override fields"
// @Success 200 {object} ResourceOverrideResponseDTO
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 404 {object} ErrorResponseDTO
// @Failure 413 {object} ErrorResponseDTO
// @Router /v1/resources/{id}/override [patch]
func (h *Handler) updateResourceOverride(writer http.ResponseWriter, request *http.Request) {
	id := chi.URLParam(request, "id")
	if _, err := uuid.Parse(id); err != nil {
		writeError(writer, http.StatusBadRequest, "invalid resource id")
		return
	}
	var payload overrideRequest
	decoder := json.NewDecoder(http.MaxBytesReader(writer, request.Body, 16*1024))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&payload); err != nil {
		if maxBytes, tooLarge := isRequestBodyTooLarge(err); tooLarge {
			writeRequestBodyTooLarge(writer, maxBytes)
			return
		}
		writeError(writer, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		if maxBytes, tooLarge := isRequestBodyTooLarge(err); tooLarge {
			writeRequestBodyTooLarge(writer, maxBytes)
			return
		}
		writeError(writer, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if err := payload.validate(); err != nil {
		writeError(writer, http.StatusBadRequest, err.Error())
		return
	}
	override := domain.ResourceOverride{
		DisplayName:    optionalTrimmedPtr(payload.DisplayName),
		Color:          optionalTrimmedPtr(payload.Color),
		IconRef:        optionalTrimmedPtr(payload.Icon),
		Notes:          optionalTrimmedPtr(payload.Notes),
		DisplayNameSet: payload.has("display_name"),
		ColorSet:       payload.has("color"),
		IconRefSet:     payload.has("icon"),
		NotesSet:       payload.has("notes"),
	}
	if payload.has("status") && payload.Status != nil {
		status := domain.ResourceStatus(strings.TrimSpace(*payload.Status))
		override.Status = &status
		override.StatusSet = true
	}
	resource, err := h.repo.UpdateResourceOverride(request.Context(), id, override)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) || strings.Contains(err.Error(), sql.ErrNoRows.Error()) {
			writeError(writer, http.StatusNotFound, "resource not found")
			return
		}
		writeInternalError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, ResourceOverrideResponseDTO{Status: "ok", Resource: toResourceResponse(resource)})
}

type cachedInstanceClient struct {
	mu         sync.RWMutex
	baseURL    string
	ciphertext []byte
	nonce      []byte
	timeout    time.Duration
	tlsSkip    bool
	client     *management.Client
}

func (h *Handler) clientForInstance(ctx context.Context, instance domain.CPAInstance) (*management.Client, error) {
	if h != nil {
		h.instanceClient.mu.RLock()
		if h.instanceClient.client != nil &&
			h.instanceClient.baseURL == instance.BaseURL &&
			h.instanceClient.timeout == h.cfg.RequestTimeout &&
			h.instanceClient.tlsSkip == h.cfg.TLSSkipVerify &&
			bytes.Equal(h.instanceClient.ciphertext, instance.ManagementKeyCiphertext) &&
			bytes.Equal(h.instanceClient.nonce, instance.ManagementKeyNonce) {
			cached := h.instanceClient.client
			h.instanceClient.mu.RUnlock()
			return cached, nil
		}
		h.instanceClient.mu.RUnlock()
	}
	key, err := h.cipher.Decrypt(instance.ManagementKeyCiphertext, instance.ManagementKeyNonce)
	if err != nil {
		return nil, fmt.Errorf("decrypt CPA management key: %w", err)
	}
	defer clearBytes(key)
	client, err := management.NewClient(instance.BaseURL, string(key), h.cfg.RequestTimeout, h.cfg.TLSSkipVerify)
	if err != nil {
		return nil, err
	}
	wrapped := client.WithConfigBackup(h.configBackupSink())
	if h != nil {
		h.instanceClient.mu.Lock()
		h.instanceClient.baseURL = instance.BaseURL
		h.instanceClient.ciphertext = bytes.Clone(instance.ManagementKeyCiphertext)
		h.instanceClient.nonce = bytes.Clone(instance.ManagementKeyNonce)
		h.instanceClient.timeout = h.cfg.RequestTimeout
		h.instanceClient.tlsSkip = h.cfg.TLSSkipVerify
		h.instanceClient.client = wrapped
		h.instanceClient.mu.Unlock()
	}
	return wrapped, nil
}

type overrideRequest struct {
	DisplayName *string `json:"display_name"`
	Icon        *string `json:"icon"`
	Color       *string `json:"color"`
	Notes       *string `json:"notes"`
	Status      *string `json:"status"`
	fields      map[string]bool
}

// UnmarshalJSON keeps omitted fields distinct from explicit null/empty values.
// That distinction is required for PATCH: omission preserves a value, while
// null or an empty string clears nullable metadata.
func (p *overrideRequest) UnmarshalJSON(data []byte) error {
	var decoded struct {
		DisplayName *string `json:"display_name"`
		Icon        *string `json:"icon"`
		Color       *string `json:"color"`
		Notes       *string `json:"notes"`
		Status      *string `json:"status"`
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&decoded); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return errors.New("multiple JSON values are not allowed")
		}
		return err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil || raw == nil {
		return errors.New("JSON object is required")
	}
	p.DisplayName = decoded.DisplayName
	p.Icon = decoded.Icon
	p.Color = decoded.Color
	p.Notes = decoded.Notes
	p.Status = decoded.Status
	p.fields = make(map[string]bool, len(raw))
	for key := range raw {
		p.fields[key] = true
	}
	return nil
}

func (p overrideRequest) has(field string) bool {
	return p.fields[field]
}

func (p overrideRequest) validate() error {
	if p.has("display_name") && p.DisplayName != nil && len([]rune(*p.DisplayName)) > 128 {
		return errors.New("display_name is too long")
	}
	if p.has("notes") && p.Notes != nil && len([]rune(*p.Notes)) > 1000 {
		return errors.New("notes is too long")
	}
	if p.has("color") && p.Color != nil && strings.TrimSpace(*p.Color) != "" && !isHexColor(strings.TrimSpace(*p.Color)) {
		return errors.New("color must be a six-digit hexadecimal color")
	}
	if p.has("status") {
		if p.Status == nil || strings.TrimSpace(*p.Status) == "" || !domain.ResourceStatus(strings.TrimSpace(*p.Status)).Valid() {
			return errors.New("invalid resource status")
		}
	}
	if p.has("icon") && p.Icon != nil && len([]rune(*p.Icon)) > 64 {
		return errors.New("icon reference is too long")
	}
	return nil
}

type resourceResponse struct {
	ID                string                  `json:"id"`
	CPAInstanceID     string                  `json:"cpa_instance_id"`
	CPAResourceType   string                  `json:"cpa_resource_type"`
	CPAAuthIndex      string                  `json:"cpa_auth_index,omitempty"`
	CPAResourceName   string                  `json:"cpa_resource_name,omitempty"`
	CPADriver         string                  `json:"cpa_driver"`
	ProtocolDriver    string                  `json:"protocol_driver"`
	ProtocolDisplay   string                  `json:"protocol_display,omitempty"`
	BaseURL           string                  `json:"base_url,omitempty"`
	SuggestedSource   string                  `json:"suggested_source,omitempty"`
	SuggestedPlan     string                  `json:"suggested_plan,omitempty"`
	DisplayName       string                  `json:"display_name"`
	CustomDisplayName *string                 `json:"custom_display_name,omitempty"`
	Icon              *string                 `json:"icon,omitempty"`
	Color             *string                 `json:"color,omitempty"`
	Notes             *string                 `json:"notes,omitempty"`
	Status            domain.ResourceStatus   `json:"status"`
	LastSeenAt        time.Time               `json:"last_seen_at"`
	CreatedAt         time.Time               `json:"created_at"`
	UpdatedAt         time.Time               `json:"updated_at"`
	Details           resourceDetailsResponse `json:"details,omitempty"`
}

// resourceDetailsResponse is an explicit browser contract. Persistence details
// can evolve independently, while ordinary resource responses expose only the
// fields the resource editor needs plus reviewed non-secret status flags.
type resourceDetailsResponse struct {
	Models      []string          `json:"models,omitempty"`
	AuthType    string            `json:"auth_type,omitempty"`
	Priority    int               `json:"priority,omitempty"`
	Disabled    bool              `json:"disabled,omitempty"`
	Unavailable bool              `json:"unavailable,omitempty"`
	Extra       map[string]string `json:"extra,omitempty"`
}

func toResourceDetailsResponse(details domain.ResourceDetails) resourceDetailsResponse {
	result := resourceDetailsResponse{
		Models:      append([]string(nil), details.Models...),
		AuthType:    details.AuthType,
		Priority:    details.Priority,
		Disabled:    details.Disabled,
		Unavailable: details.Unavailable,
	}
	allowed := map[string]struct{}{
		"account_present":    {},
		"account_type":       {},
		"api_key_present":    {},
		"identity_collision": {},
		"proxy_configured":   {},
	}
	for key, value := range details.Extra {
		if _, ok := allowed[key]; ok && value != "" {
			if result.Extra == nil {
				result.Extra = make(map[string]string)
			}
			result.Extra[key] = value
		}
	}
	return result
}

func toResourceResponse(resource domain.DiscoveredResource) resourceResponse {
	return resourceResponse{
		ID:                resource.ID,
		CPAInstanceID:     resource.InstanceID,
		CPAResourceType:   resource.CPAResourceType,
		CPAAuthIndex:      resource.CPAAuthIndex,
		CPAResourceName:   resource.CPAResourceName,
		CPADriver:         resource.CPADriver,
		ProtocolDriver:    resource.ProtocolDriver,
		ProtocolDisplay:   resource.ProtocolDisplay,
		BaseURL:           resource.BaseURL,
		SuggestedSource:   resource.SuggestedSource,
		SuggestedPlan:     resource.SuggestedPlan,
		DisplayName:       resource.DisplayName,
		CustomDisplayName: resource.CustomDisplayName,
		Icon:              resource.IconRef,
		Color:             resource.Color,
		Notes:             resource.Notes,
		Status:            resource.Status,
		LastSeenAt:        resource.LastSeenAt,
		CreatedAt:         resource.CreatedAt,
		UpdatedAt:         resource.UpdatedAt,
		Details:           toResourceDetailsResponse(resource.Details),
	}
}

func (h *Handler) asset(writer http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodGet && request.Method != http.MethodHead {
		h.methodNotAllowed(writer, request)
		return
	}
	name := strings.TrimPrefix(request.URL.Path, h.cfg.BasePath)
	name = strings.TrimPrefix(name, "/")
	if name == "" || strings.HasPrefix(name, "api/") || strings.Contains(name, "..") {
		h.notFound(writer, request)
		return
	}
	data, err := fs.ReadFile(web.Dist, "dist/"+name)
	if err != nil {
		h.notFound(writer, request)
		return
	}
	serveAssetRepresentation(writer, request, name, data)
}

func serveAssetRepresentation(writer http.ResponseWriter, request *http.Request, name string, data []byte) {
	writer.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	writer.Header().Set("Content-Type", contentType(name))
	if isCompressibleAsset(name) {
		varyAcceptEncoding(writer.Header())
		if request.Header.Get("Range") == "" && acceptsGzip(request.Header) {
			if compressed := staticGzipCache.compressAsset(name, data); compressed != nil {
				data = compressed
				writer.Header().Set("Content-Encoding", "gzip")
			}
		}
	}
	writer.Header().Set("Content-Length", strconv.Itoa(len(data)))
	if request.Method == http.MethodHead {
		return
	}
	_, _ = writer.Write(data)
}

func contentType(name string) string {
	switch {
	case strings.HasSuffix(name, ".html"):
		return "text/html; charset=utf-8"
	case strings.HasSuffix(name, ".js"):
		return "text/javascript; charset=utf-8"
	case strings.HasSuffix(name, ".css"):
		return "text/css; charset=utf-8"
	case strings.HasSuffix(name, ".svg"):
		return "image/svg+xml"
	case strings.HasSuffix(name, ".json"):
		return "application/json"
	default:
		return "application/octet-stream"
	}
}

func (h *Handler) spa(writer http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodGet && request.Method != http.MethodHead {
		h.methodNotAllowed(writer, request)
		return
	}
	data, err := web.IndexHTML(web.Dist)
	if err != nil {
		writeInternalError(writer, fmt.Errorf("read embedded index: %w", err))
		return
	}
	index, err := injectRuntimeConfig(string(data), h.cfg)
	if err != nil {
		writeInternalError(writer, err)
		return
	}
	if request.Method != http.MethodHead {
		index = h.injectSPABootstrapAndPreloads(index, request)
	}
	writeMaybeGzipHTML(writer, request, index)
}

func injectRuntimeConfig(indexHTML string, cfg config.Config) (string, error) {
	basePath := cfg.BasePath
	if basePath == "/" {
		basePath = ""
	}
	apiBase := joinURLPath(basePath, "/api/v1")
	mediaBase := joinURLPath(basePath, "/media")
	// The template package escapes values before putting them into the HTML
	// script. Paths are validated by NormalizeBasePath before reaching here.
	// `demo` is injected rather than probed so the console can mark itself in the
	// first frame, without a request that would flash a non-demo layout first.
	payload := fmt.Sprintf(`window.__OMCPA_CONFIG__ = %s;`, mustJSON(map[string]any{
		"basePath":     basePath,
		"apiBaseUrl":   apiBase,
		"mediaBaseUrl": mediaBase,
		"appName":      "Oh My CPA",
		"demo":         cfg.IsDemoMode,
		// The reading language a visitor who has not chosen one gets, so the
		// sign-in page already reads in the deployment's language: the configuration
		// arrives with the document rather than from a request a signed-out visitor
		// cannot make.
		"defaultLanguage": cfg.DefaultLanguage,
		// The running build's own version, so the playground's User-Agent placeholder
		// and its copied cURL name the version this deployment actually is instead of
		// a second copy of the number maintained in TypeScript.
		"version": cfg.Version,
	}))
	script := "<script>" + payload + "</script>"
	replacedConfig := false
	if strings.Contains(indexHTML, "window.__OMCPA_CONFIG__") {
		start := strings.Index(indexHTML, "<script>")
		for start >= 0 {
			endRelative := strings.Index(indexHTML[start:], "</script>")
			if endRelative < 0 {
				break
			}
			end := start + endRelative + len("</script>")
			block := indexHTML[start:end]
			if strings.Contains(block, "window.__OMCPA_CONFIG__") {
				indexHTML = indexHTML[:start] + script + indexHTML[end:]
				replacedConfig = true
				break
			}
			next := strings.Index(indexHTML[end:], "<script>")
			if next < 0 {
				break
			}
			start = end + next
		}
	}
	if !replacedConfig {
		indexHTML = strings.Replace(indexHTML, "<head>", "<head>\n    "+script, 1)
	}
	baseHref := basePath + "/"
	if basePath == "" {
		baseHref = "/"
	}
	baseTag := fmt.Sprintf(`<base href="%s">`, template.HTMLEscapeString(baseHref))
	if !strings.Contains(indexHTML, "<base ") {
		indexHTML = strings.Replace(indexHTML, "<head>", "<head>\n    "+baseTag, 1)
	}
	return indexHTML, nil
}

func joinURLPath(base, suffix string) string {
	base = strings.TrimRight(base, "/")
	if base == "" {
		return suffix
	}
	return base + "/" + strings.TrimLeft(suffix, "/")
}

func mustJSON(value any) string {
	data, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return string(data)
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("X-Content-Type-Options", "nosniff")
		writer.Header().Set("Referrer-Policy", "no-referrer")
		writer.Header().Set("X-Frame-Options", "SAMEORIGIN")
		writer.Header().Set("X-Robots-Tag", robotsTagValue)
		writer.Header().Set("Permissions-Policy", "geolocation=(), camera=(), microphone=(), payment=()")
		// Console responses send Content-Security-Policy-Report-Only strictly for browser
		// diagnostics, not as an enforced security boundary. External HTTP(S) images (such as
		// published plugin logos and OpenUI source/brand marks) load directly from the browser
		// under Referrer-Policy: no-referrer without an OMC outbound image proxy. Fonts are the
		// platform's own or served from this origin's font library. Enforced CSP is set on
		// isolated/portable surfaces instead: frame-src on the console/plugin shells, sandbox
		// on uploaded assets, present_html frames, and exported HTML.
		writer.Header().Set("Content-Security-Policy-Report-Only", "default-src 'self'; script-src 'self' 'unsafe-inline' 'wasm-unsafe-eval' blob:; style-src 'self' 'unsafe-inline'; font-src 'self' data:; img-src 'self' data: blob: http: https:; connect-src 'self' blob:; worker-src 'self' blob:; frame-ancestors 'self';")
		if request.TLS != nil || strings.EqualFold(request.Header.Get("X-Forwarded-Proto"), "https") {
			writer.Header().Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		next.ServeHTTP(writer, request)
	})
}

func (h *Handler) notFound(writer http.ResponseWriter, _ *http.Request) {
	writeError(writer, http.StatusNotFound, "not found")
}

func (h *Handler) methodNotAllowed(writer http.ResponseWriter, _ *http.Request) {
	writeError(writer, http.StatusMethodNotAllowed, "method not allowed")
}

func writeJSON(writer http.ResponseWriter, status int, value any) {
	writer.Header().Set("Content-Type", "application/json; charset=utf-8")
	writer.WriteHeader(status)
	_ = json.NewEncoder(writer).Encode(value)
}

func writeError(writer http.ResponseWriter, status int, message string) {
	writeJSON(writer, status, map[string]string{"error": message})
}

func writeErrorCode(writer http.ResponseWriter, status int, code, message string) {
	writeJSON(writer, status, map[string]string{"code": code, "error": message})
}

const auditWriteFailedCode = "audit_write_failed"

// writeAuditFailure gives credential reveals a stable refusal contract. The
// operation is refused rather than retried automatically, but a caller can still
// distinguish an unavailable audit store from a gateway or permission failure.
func writeAuditFailure(writer http.ResponseWriter, message string) {
	writeJSON(writer, http.StatusInternalServerError, map[string]string{
		"error": message,
		"code":  auditWriteFailedCode,
	})
}

func writeErrorWithDetails(writer http.ResponseWriter, status int, message string, details []string) {
	writeJSON(writer, status, map[string]any{"error": message, "details": details})
}

// writeInternalError hides details from the client but never from the log: a
// swallowed 500 is undiagnosable in a running deployment.
func writeInternalError(writer http.ResponseWriter, err error) {
	if err != nil {
		slog.Error("api request failed", "error", err.Error())
	}
	writeError(writer, http.StatusInternalServerError, "internal server error")
}

func optionalTrimmedPtr(value *string) *string {
	if value == nil {
		return nil
	}
	trimmed := strings.TrimSpace(*value)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

func isHexColor(value string) bool {
	if len(value) != 7 || value[0] != '#' {
		return false
	}
	for _, char := range value[1:] {
		if !((char >= '0' && char <= '9') || (char >= 'a' && char <= 'f') || (char >= 'A' && char <= 'F')) {
			return false
		}
	}
	return true
}

func defaultInstanceID() string { return "default" }

func clearBytes(value []byte) {
	for index := range value {
		value[index] = 0
	}
}

func (h *Handler) recordAudit(request *http.Request, action, targetType, targetID, result string, details map[string]any) error {
	if h == nil || h.repo == nil {
		return errors.New("repository is not initialized")
	}
	summary := requestSourceSummary(request)
	reqID := getOrGenerateRequestID(request)
	if clientID := clientRequestID(request); clientID != "" {
		withClient := make(map[string]any, len(details)+1)
		for key, value := range details {
			withClient[key] = value
		}
		withClient["client_request_id"] = clientID
		details = withClient
	}
	_, err := h.repo.RecordAuditEvent(request.Context(), repository.AuditEvent{
		Action:        action,
		TargetType:    targetType,
		TargetID:      targetID,
		Result:        result,
		RequestID:     reqID,
		SourceSummary: summary,
		Details:       details,
	})
	if err != nil {
		if h.logger != nil {
			h.logger.Error("audit event recording failed",
				"action", action,
				"target_type", targetType,
				"target_id", targetID,
				"result", result,
				"request_id", reqID,
				"error", err,
			)
		}
		return err
	}
	return nil
}

type requestIDKey struct{}

// assignRequestID gives every request one server-generated id before any handler runs,
// and answers it back as X-Request-ID.
//
// A write audits its attempt and its outcome as two rows, and the trail pairs them by
// request id. Generating the id per audit call gave the two rows different ids, so every
// write read as an unfinished attempt next to an unrelated success. The id is never the
// caller's own X-Request-ID: a caller that sent one value on two requests would pair an
// attempt with another request's outcome and hide it. A caller's id is kept on the audit
// row as `client_request_id` instead (see recordAudit).
func assignRequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		id := uuid.NewString()
		writer.Header().Set("X-Request-ID", id)
		next.ServeHTTP(writer, request.WithContext(context.WithValue(request.Context(), requestIDKey{}, id)))
	})
}

// getOrGenerateRequestID returns the id assignRequestID gave the request. A handler
// reached without the middleware (a direct call in a test) gets a fresh id.
func getOrGenerateRequestID(request *http.Request) string {
	if request != nil {
		if id, ok := request.Context().Value(requestIDKey{}).(string); ok && id != "" {
			return id
		}
	}
	return uuid.NewString()
}

// clientRequestID is the caller's own X-Request-ID, redacted and bounded, for correlation
// with the caller's logs; empty when it sent none or an oversized one.
func clientRequestID(request *http.Request) string {
	if request == nil {
		return ""
	}
	id := strings.TrimSpace(request.Header.Get("X-Request-ID"))
	if id == "" || len([]rune(id)) > 128 {
		return ""
	}
	return security.RedactText(id)
}

func requestSourceSummary(request *http.Request) string {
	if request == nil {
		return ""
	}
	parts := make([]string, 0, 2)
	ip := request.RemoteAddr
	if fwd := request.Header.Get("X-Forwarded-For"); fwd != "" {
		if masked := security.MaskForwardedFor(fwd); masked != nil {
			parts = append(parts, "ip="+*masked)
		}
	} else if masked := security.MaskIP(ip); masked != nil {
		parts = append(parts, "ip="+*masked)
	}
	if ua := security.MinimizeUserAgent(request.UserAgent()); ua != nil {
		parts = append(parts, "ua="+*ua)
	}
	return strings.Join(parts, " ")
}
