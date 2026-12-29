package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/api"
	"github.com/oh-my-cpa/oh-my-cpa/internal/auth"
	"github.com/oh-my-cpa/oh-my-cpa/internal/backup"
	"github.com/oh-my-cpa/oh-my-cpa/internal/config"
	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/discovery"
	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/crypto"
	"github.com/oh-my-cpa/oh-my-cpa/internal/demo"
	"github.com/oh-my-cpa/oh-my-cpa/internal/domain"
	"github.com/oh-my-cpa/oh-my-cpa/internal/exchangerate"
	"github.com/oh-my-cpa/oh-my-cpa/internal/outbound"
	"github.com/oh-my-cpa/oh-my-cpa/internal/pricing"
	"github.com/oh-my-cpa/oh-my-cpa/internal/ranking"
	"github.com/oh-my-cpa/oh-my-cpa/internal/refresh"
	"github.com/oh-my-cpa/oh-my-cpa/internal/release"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
	"github.com/oh-my-cpa/oh-my-cpa/internal/timezone"
	"github.com/oh-my-cpa/oh-my-cpa/internal/updater"
	"github.com/oh-my-cpa/oh-my-cpa/internal/usage"
	"github.com/oh-my-cpa/oh-my-cpa/internal/usage/ingest"
)

type App struct {
	cfg        config.Config
	db         *repository.DB
	repo       *repository.Repository
	cipher     *crypto.Cipher
	handler    *api.Handler
	httpServer *http.Server
	logger     *slog.Logger
	// pipeline captures CPA request records into the local database. Nil when
	// ingestion is disabled or no CPA instance is configured yet.
	pipeline *ingest.Pipeline
	// usageMaintenance folds stored records into the usage facts and applies
	// retention. It runs whether or not anything is captured; nil only in a demo,
	// whose fixture is the whole history.
	usageMaintenance *ingest.Maintenance
	// pricing keeps model prices fresh from OpenRouter; nil-safe service.
	pricing       *pricing.Service
	exchangeRates *exchangerate.Service
	ranking       *ranking.Service
	// release observes both products' published versions. It is nil in demo mode,
	// where nothing may leave the process at all.
	release *release.Service
	// refreshScheduler owns all periodic background refresh loops (release updates,
	// plugin updates, quota auto-refresh, pricing sync, exchange rates, provenance).
	refreshScheduler *refresh.Scheduler
	// maintenance owns its own database connection, so it is closed with the app.
	maintenance     *repository.MaintenanceService
	databaseBackups *backup.Manager
	dataLock        *backup.DataLock
	// upstream is the in-process CPA fixture. It is non-nil only in demo mode, and
	// it is the reason a demo deployment can boot with no gateway at all.
	upstream *demo.Upstream
	// nativeUpdaterStateDir is non-empty on non-demo native deployments so startup
	// can confirm supervisor-managed binary swaps and clean up stale backups.
	nativeUpdaterStateDir string
}

// RuntimeOptions supplies process-level invocation details from cmd/oh-my-cpa for
// native self-updates without changing the New(ctx, cfg, logger) signature used by tests.
type RuntimeOptions struct {
	DotEnvPath      string
	DotEnvKeys      []string
	WorkDir         string
	Args            []string
	RequestShutdown func(exitCode int)
}

func New(ctx context.Context, cfg config.Config, logger *slog.Logger) (*App, error) {
	return NewWithRuntime(ctx, cfg, logger, RuntimeOptions{})
}

func NewWithRuntime(ctx context.Context, cfg config.Config, logger *slog.Logger, rt RuntimeOptions) (*App, error) {
	if cfg.IsDemoMode {
		return newResolvedApp(ctx, cfg, logger, rt)
	}
	if cfg.MasterKey == "" {
		return nil, errors.New("OMCPA_MASTER_KEY is required")
	}
	if cfg.DatabasePath == "" {
		return nil, errors.New("database path is required")
	}
	dataDir := effectiveDataDir(cfg)
	if err := os.MkdirAll(filepath.Dir(cfg.DatabasePath), 0o700); err != nil {
		return nil, wrapDataDirError(dataDir, err)
	}
	lock, err := backup.LockDatabase(cfg.DatabasePath)
	if err != nil {
		return nil, wrapDataDirError(dataDir, err)
	}
	cipher, err := crypto.New(cfg.MasterKey)
	if err != nil {
		lock.Close()
		return nil, err
	}
	if err := backup.ApplyPendingRestore(ctx, cfg.DatabasePath, cipher, cfg.Version); err != nil {
		lock.Close()
		return nil, fmt.Errorf("apply pending database restore: %w", err)
	}
	application, err := newResolvedApp(ctx, cfg, logger, rt)
	if err != nil {
		lock.Close()
		return nil, err
	}
	application.dataLock = lock
	return application, nil
}

func newResolvedApp(ctx context.Context, cfg config.Config, logger *slog.Logger, rt RuntimeOptions) (*App, error) {
	if logger == nil {
		logger = slog.Default()
	}
	if cfg.IsDemoMode {
		// Started before anything reads the configuration, because the fixture's
		// loopback address and its per-process key are the demo's whole upstream: the
		// session manager below derives from that key, and the instance the
		// application bootstraps points at that address. Nothing else is reachable,
		// so the demo cannot be pointed at a real gateway even if the deployment
		// inherits configuration for one.
		upstream, err := demo.StartUpstream(logger)
		if err != nil {
			return nil, err
		}
		cfg.CPA = config.CPAConfig{
			BaseURL:       upstream.BaseURL(),
			ManagementKey: upstream.ManagementKey(),
		}
		logger.Info("demo mode enabled", "upstream", upstream.BaseURL(), "data_dir", cfg.DataDir)
		app, err := newApp(ctx, cfg, logger, rt)
		if err != nil {
			_ = upstream.Close()
			return nil, err
		}
		app.upstream = upstream
		return app, nil
	}
	return newApp(ctx, cfg, logger, rt)
}

// newApp builds the application for an already-resolved configuration. Demo mode
// and the self-hosted path share it entirely; the only difference between them is
// where the configuration came from.
func newApp(ctx context.Context, cfg config.Config, logger *slog.Logger, rt RuntimeOptions) (*App, error) {
	dataDir := effectiveDataDir(cfg)
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("create data directory: %w", wrapDataDirError(dataDir, err))
	}
	if cfg.MasterKey == "" {
		return nil, errors.New("OMCPA_MASTER_KEY is required")
	}
	cipher, err := crypto.New(cfg.MasterKey)
	if err != nil {
		return nil, fmt.Errorf("initialize secret cipher: %w", err)
	}
	wrappingCipher := cipher
	if !cfg.IsDemoMode {
		cipher, err = backup.ResolveCipher(cfg.DatabasePath, wrappingCipher)
		if err != nil {
			return nil, fmt.Errorf("initialize database cipher: %w", err)
		}
	}
	// Oh My CPA has no separate administrator password: the CPA management key
	// is the only login credential. The app still boots without one so the UI
	// can explain what to configure; the login endpoint then reports 503.
	var authManager *auth.Manager
	if strings.TrimSpace(cfg.CPA.ManagementKey) != "" {
		authManager, err = auth.New(cfg.CPA.ManagementKey, cfg.BasePath, cfg.PublicURL)
		if err != nil {
			return nil, fmt.Errorf("initialize administrator authentication: %w", err)
		}
	}
	if cfg.IsDemoMode {
		// A demo restarts from a clean fixture every time. The platform scales a demo
		// instance to zero and back, and a database left behind by an earlier boot
		// would end its history hours ago - the fifteen-minute and one-hour windows
		// would be empty on a page whose whole point is that it is alive.
		if err := demo.ResetDatabase(cfg.DatabasePath); err != nil {
			return nil, err
		}
	}
	db, err := repository.Open(ctx, cfg.DatabasePath,
		repository.WithMigrationBackup(cipher, filepath.Join(dataDir, "backups"), 5),
		repository.WithSQLiteTuning(repository.SQLiteTuning{
			CacheSizeMB: cfg.SQLite.CacheSizeMB,
			MmapSizeMB:  cfg.SQLite.MmapSizeMB,
		}),
	)
	if err != nil {
		return nil, wrapDataDirError(dataDir, err)
	}
	repo := repository.New(db)
	if err := repo.LoadTimezone(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("load timezone: %w", err)
	}
	logger = slog.New(timezone.Handler{Handler: logger.Handler(), Location: repo.Timezone().Location})
	slog.SetDefault(logger)
	if err := bootstrapDefaultInstance(ctx, cfg, repo, cipher); err != nil {
		db.Close()
		return nil, err
	}
	if cfg.IsDemoMode {
		// The fixture is seeded before the server accepts a request, so the first
		// page a visitor opens already has the history a running gateway would have.
		stats, err := demo.Seed(ctx, repo, time.Now().UTC())
		if err != nil {
			db.Close()
			return nil, err
		}
		logger.Info("demo fixture ready",
			"requests", stats.Requests,
			"prices", stats.Prices,
			"aliases", stats.Aliases,
			"seed_duration_ms", stats.DurationMS)
		if err := seedDemoResources(ctx, cfg, repo, cipher, logger); err != nil {
			db.Close()
			return nil, err
		}
	}
	handler := api.NewHandler(cfg, repo, cipher, logger, authManager)
	outboundTransport := outbound.NewTransport(repository.OutboundProxyStore{Repo: repo, Cipher: cipher})
	handler.SetOutboundTransport(outboundTransport)
	if !cfg.IsDemoMode {
		_ = handler.EnableStateCoordinator(ctx, api.StateCoordinatorOptions{})
	}

	// Zero-config pricing: the service syncs from OpenRouter once at startup and
	// then daily, and custom rows and operator pins always win. Failures degrade
	// to stale prices, never to wrong ones.
	pricingService := pricing.NewService(repo, pricing.NewOpenRouterClientWithTransport(outboundTransport, pricing.OpenRouterModelsURL), logger)
	pricingService.SetNotifyPolicy(config.DefaultCatalogRefreshDebounce, cfg.Catalog.RefreshCooldown)
	pricingService.SetCatalogRefreshInterval(cfg.Catalog.PricingCatalogInterval)
	pricingService.SetModelLister(&cpaModelLister{handler: handler, repo: repo, cipher: cipher, cfg: cfg})
	handler.SetPricing(pricingService)
	exchangeRateService := exchangerate.NewService(repo, exchangerate.NewFrankfurterClientWithTransport(outboundTransport), logger)
	exchangeRateService.SetIntervalPolicy(func(ctx context.Context) time.Duration {
		raw, isStored, err := repo.GetPreference(ctx, repository.PreferenceExchangeRateRefresh)
		if err != nil {
			return exchangerate.RefreshInterval
		}
		return exchangerate.ResolveRefreshSettings(raw, isStored).Interval()
	})
	if !cfg.IsDemoMode {
		handler.SetExchangeRates(exchangeRateService)
	}

	var usageMaintenance *ingest.Maintenance
	if !cfg.IsDemoMode {
		usageMaintenance, err = ingest.NewMaintenance(repo, logger, cfg.Usage.AggregateInterval, repository.UsageRetention{
			RequestRecordDays: cfg.Usage.RetentionDays,
			PayloadDays:       cfg.Usage.InboxRetentionDays,
		})
		if err != nil {
			db.Close()
			return nil, fmt.Errorf("build usage maintenance: %w", err)
		}
		handler.SetUsageMaintenance(usageMaintenance)
	}
	pipeline, err := buildUsagePipeline(cfg, repo, handler, logger, cipher, usageMaintenance)
	if err != nil {
		db.Close()
		return nil, err
	}

	var rankingService *ranking.Service
	if !cfg.IsDemoMode {
		hasUsagePipeline := pipeline != nil && pipeline.Runner() != nil
		rankingService, err = ranking.NewService(ranking.Options{
			Repo:       repo,
			Cipher:     cipher,
			Transport:  outboundTransport,
			Logger:     logger,
			InstanceID: "default",
			ServiceURL: cfg.RankingServiceURL,
			ResolveServerID: func(resolveCtx context.Context) (string, error) {
				return resolveDefaultCPAServerID(resolveCtx, handler, repo, cipher, cfg)
			},
			IsIngestActive: func() bool {
				return hasUsagePipeline && cfg.Usage.Enabled && !strings.EqualFold(strings.TrimSpace(cfg.Usage.Mode), string(ingest.ModeOff))
			},
		})
		if err != nil {
			db.Close()
			return nil, fmt.Errorf("configure ranking service (OMCPA_RANKING_SERVICE_URL): %w", err)
		}
		handler.SetRanking(rankingService)
	}
	if pipeline != nil && pipeline.Runner() != nil {
		handler.SetCPAPushRefreshStatus(pipeline.Runner().IsPushRefreshActive)
		pipeline.Runner().SetRefreshHandler(func() {
			handler.OnCPARefreshSignal()
			pricingService.NotifyModelsChanged()
			handler.RequestModelSquareProvenanceRefresh()
		})
	}
	// Release observation. A demo does not build one at all: the fixture answers the
	// page's version questions, and "the demonstration performs no outbound request"
	// stays a property of the code rather than a promise about the environment.
	var releaseService *release.Service
	var maintenanceService *repository.MaintenanceService
	if cfg.IsDemoMode {
		// A demo answers this page from its own fixture. The service is the production
		// one with only its feed source swapped, so the page renders the real
		// comparison and the real merged log, and the demonstration still performs no
		// outbound request.
		releaseService, err = demo.BuildReleaseService(repo, logger, time.Now().UTC())
		if err != nil {
			db.Close()
			return nil, err
		}
		// The fixture is read once before the first request. A demonstration that only
		// filled its index when a visitor pressed a button would show the page's empty
		// state on the very page the fixture exists to demonstrate - and the read is
		// local, so populating it here costs no request.
		releaseService.CheckAll(ctx)
		handler.SetRelease(releaseService)
		handler.CheckPluginUpdates(ctx)
		// Populate provenance from the local fixture before serving demo pages;
		// demonstrations do not run the periodic background workers.
		if err := handler.RefreshModelSquareProvenance(ctx); err != nil {
			db.Close()
			return nil, fmt.Errorf("load demo model provenance: %w", err)
		}
	} else {
		releaseService, err = release.New(release.Options{
			Repository:    repo,
			Logger:        logger,
			OMCRepository: cfg.Release.OMCRepository,
			CPARepository: cfg.Release.CPARepository,
			// The token is the gateway's own `server.github-token`, so a deployment
			// configures GitHub once. The handler reads and caches it.
			TokenSource: handler.ReleaseToken,
			Client:      release.NewClientWithTransport(outboundTransport, "", handler.ReleaseToken),
			// A recorded outcome tells open consoles to re-read the stored answer, so the
			// update indicators follow the sweep instead of its next poll.
			OnOutcome: handler.NotifyUpdateObservations,
		})
		if err != nil {
			db.Close()
			return nil, err
		}
		// Validators describe notes that lived in a previous process, so they are
		// dropped before the first check: a 304 would otherwise claim "unchanged"
		// about notes this process cannot show.
		if err := releaseService.ForgetStoredValidators(ctx); err != nil {
			logger.Warn("could not clear stored release validators", "error", err)
		}
		handler.SetRelease(releaseService)

		// Containerized consoles stay socket-free and delegate to the Docker sidecar.
		// Native deployments (and `pnpm dev` development runs) use the in-process
		// updater (or an explicit OMCPA_UPDATER_URL): OMC dev/branch builds refuse
		// self-replacement while CPA updates remain available for both local native
		// CPA binaries and local Docker CPA containers on non-containerised hosts.
		// Any deployment may additionally route CPA updates to a dedicated Docker or
		// native updater via OMCPA_CPA_UPDATER_URL.
		isContainerised := updater.IsContainerised()
		isDevExec := updater.IsDevExecutable()
		_, buildSemverErr := release.ParseVersion(config.BuildVersion)
		isDevOMCBuild := isDevExec || buildSemverErr != nil
		nativeStateDir := ""
		if cfg.Updater.Enabled {
			var primary updater.Manager
			if (isContainerised && !isDevExec) || cfg.Updater.URLExplicit {
				if cfg.Updater.Token != "" {
					primary = updater.NewClientWithToken(cfg.Updater.URL, cfg.Updater.Token)
				} else {
					primary = updater.NewClient(cfg.Updater.URL, cfg.MasterKey)
				}
			} else {
				nativeStateDir = filepath.Join(dataDir, "updater")
				timing := updater.DefaultTiming()
				if cfg.Updater.HealthTimeout > 0 {
					timing.HealthTimeout = cfg.Updater.HealthTimeout
					timing.WaitThroughUnhealthy = true
				}
				var cpaArgs []string
				if cfg.Updater.CPAArgs != "" {
					cpaArgs = updater.SplitArgString(cfg.Updater.CPAArgs)
				}
				primary = updater.NewNativeService(updater.NativeOptions{
					Logger:              logger,
					Timing:              timing,
					StateDir:            nativeStateDir,
					OMCRepository:       cfg.Release.OMCRepository,
					CPARepository:       cfg.Release.CPARepository,
					ManageOMC:           true,
					InProcessOMC:        true,
					OMCDevBuild:         isDevOMCBuild,
					OMCRunningVersion:   config.BuildVersion,
					OMCWorkDir:          rt.WorkDir,
					OMCArgs:             rt.Args,
					OMCDotEnvPath:       rt.DotEnvPath,
					OMCDotEnvKeys:       rt.DotEnvKeys,
					OMCHealthURL:        updater.LoopbackHealthURL(cfg.ListenAddr, cfg.BasePath),
					OMCRestartMode:      cfg.Updater.OMCRestartMode,
					OMCServiceName:      cfg.Updater.OMCServiceName,
					OMCRestartCommand:   cfg.Updater.OMCRestartCommand,
					OMCShutdown:         rt.RequestShutdown,
					ManageCPA:           cfg.Updater.CPAURL == "",
					AllowLocalDockerCPA: (!isContainerised || isDevExec) && cfg.Updater.CPAURL == "",
					CPAContainerName:    cfg.Updater.CPAContainer,
					CPABaseURL:          cfg.CPA.BaseURL,
					CPAManagementKey:    cfg.CPA.ManagementKey,
					CPATLSSkipVerify:    cfg.TLSSkipVerify,
					CPABinaryPath:       cfg.Updater.CPABinaryPath,
					CPAWorkDir:          cfg.Updater.CPAWorkDir,
					CPAArgs:             cpaArgs,
					CPAReleaseVariant:   cfg.Updater.CPAReleaseVariant,
					CPARestartMode:      cfg.Updater.CPARestartMode,
					CPAServiceName:      cfg.Updater.CPAServiceName,
					CPARestartCommand:   cfg.Updater.CPARestartCommand,
					ObservedCPAVersion:  handler.ObservedCPAVersion,
					HTTPTransport:       outboundTransport,
					UpdaterVersion:      cfg.Version,
				})
			}

			var manager api.UpdateManager = primary
			if cfg.Updater.CPAURL != "" {
				var cpaManager updater.Manager
				if cfg.Updater.CPAToken != "" {
					cpaManager = updater.NewClientWithToken(cfg.Updater.CPAURL, cfg.Updater.CPAToken)
				} else {
					cpaManager = updater.NewClient(cfg.Updater.CPAURL, cfg.MasterKey)
				}
				manager = &updater.CompositeManager{Primary: primary, CPA: cpaManager}
			}

			handler.SetUpdater(manager, release.NewManifestClientWithTransport(outboundTransport, ""), isContainerised && !isDevExec)
			// A console update ends the process that admitted it, so its outcome is
			// collected here, by the process that replaced it.
			handler.WatchInterruptedUpdate()
		}

		if db != nil {
			maintenanceService, err = repository.NewMaintenanceService(ctx, db)
			if err != nil {
				db.Close()
				return nil, err
			}
			handler.SetMaintenance(maintenanceService)
		}
	}

	var databaseBackups *backup.Manager
	if !cfg.IsDemoMode {
		databaseBackups, err = backup.NewManager(ctx, backup.Options{
			Database: db, DatabasePath: cfg.DatabasePath, Cipher: cipher, WrappingCipher: wrappingCipher,
			Version: cfg.Version, Logger: logger, OutboundTransport: outboundTransport,
			OutboundProxy: func(ctx context.Context) (repository.OutboundProxySettings, error) {
				settings, _, err := (repository.OutboundProxyStore{Repo: repo, Cipher: cipher}).Load(ctx)
				if err == nil {
					err = outbound.Validate(settings)
				}
				return settings, err
			},
		})
		if err != nil {
			if maintenanceService != nil {
				maintenanceService.Close()
			}
			db.Close()
			return nil, err
		}
		handler.SetDatabaseBackups(databaseBackups)
		databaseBackups.StartAutomation()
	}

	var refreshScheduler *refresh.Scheduler
	if !cfg.IsDemoMode {
		refreshScheduler = refresh.New(logger)
		refreshScheduler.Add(refresh.Task{Name: "pricing_sync", Run: pricingService.Run})
		refreshScheduler.Add(refresh.Task{Name: "exchange_rates", Run: exchangeRateService.Run, Wake: exchangeRateService.Wake})
		refreshScheduler.AddPeriodic(refresh.PeriodicConfig{
			Name: "chinese_holiday_calendar", RunOnStart: true,
			Interval: func(context.Context) time.Duration { return pricing.ChinaHolidayRefreshInterval },
			Run:      handler.RefreshChineseHolidays,
		})
		if rankingService != nil {
			refreshScheduler.Add(refresh.Task{Name: "ranking_reporter", Run: rankingService.Run, Wake: rankingService.Wake})
		}
		refreshScheduler.Add(refresh.Task{Name: "model_provenance", Run: handler.RunModelSquareProvenance})
		refreshScheduler.Add(refresh.Task{Name: "quota_auto_refresh", Run: handler.RunQuotaAutoRefresh})
		refreshScheduler.Add(refresh.Task{Name: "provider_balance_auto_refresh", Run: handler.RunProviderBalanceAutoRefresh})
		if releaseService != nil && cfg.Release.Enabled {
			updatePolicy := func(ctx context.Context) release.UpdateCheckSettings {
				raw, isStored, err := repo.GetPreference(ctx, repository.PreferenceUpdateCheck)
				if err != nil {
					return release.DefaultUpdateCheckSettings()
				}
				return release.ResolveUpdateCheckSettings(raw, isStored)
			}
			// Release checks wait for their first scheduled interval so restarts do not spend GitHub budget.
			refreshScheduler.AddPeriodic(refresh.PeriodicConfig{
				Name:       "release_updates",
				Tick:       release.SweepTick,
				RunOnStart: false,
				Interval:   func(ctx context.Context) time.Duration { return updatePolicy(ctx).ReleaseInterval() },
				Run: func(sweepCtx context.Context) {
					releaseService.CheckAll(sweepCtx)
					handler.TryAutoUpdate(sweepCtx)
				},
			})
			// Plugin store updates use CPA's cached read at startup when enabled, and run independently of release checks.
			refreshScheduler.AddPeriodic(refresh.PeriodicConfig{
				Name:       "plugin_updates",
				Tick:       release.SweepTick,
				RunOnStart: true,
				Interval:   func(ctx context.Context) time.Duration { return updatePolicy(ctx).PluginInterval() },
				Run:        handler.CheckPluginUpdates,
			})
		}
		handler.SetRefreshWaker(refreshScheduler.Wake)
	}

	return &App{
		cfg:     cfg,
		db:      db,
		repo:    repo,
		cipher:  cipher,
		handler: handler,
		logger:  logger,

		pipeline:         pipeline,
		usageMaintenance: usageMaintenance,

		pricing:               pricingService,
		exchangeRates:         exchangeRateService,
		ranking:               rankingService,
		release:               releaseService,
		refreshScheduler:      refreshScheduler,
		maintenance:           maintenanceService,
		databaseBackups:       databaseBackups,
		nativeUpdaterStateDir: filepath.Join(dataDir, "updater"),
	}, nil
}

// usageUpstream adapts the CPA management client to the collector's narrower
// view of it. The concrete *management.UsageStream already satisfies
// ingest.Stream; only the client method signature needs wrapping, which keeps
// the ingest package free of any dependency on the management client type.
type usageUpstream struct{ client *management.Client }

func (u usageUpstream) ProbeUsageChannel(ctx context.Context) error {
	return u.client.ProbeUsageChannel(ctx)
}

func (u usageUpstream) OpenUsageStream(ctx context.Context, channel string) (ingest.Stream, error) {
	stream, err := u.client.OpenUsageStream(ctx, channel)
	if err != nil {
		return nil, err
	}
	return stream, nil
}

func (u usageUpstream) PopUsageQueue(ctx context.Context, count int) ([]string, error) {
	return u.client.PopUsageQueue(ctx, count)
}

func (u usageUpstream) UsageQueueJSON(ctx context.Context, count int) ([]string, error) {
	return u.client.UsageQueueJSON(ctx, count)
}

func resolveDefaultCPAServerID(ctx context.Context, handler *api.Handler, repo *repository.Repository, cipher *crypto.Cipher, cfg config.Config) (string, error) {
	var client *management.Client
	if handler != nil {
		if cached, err := handler.DefaultManagementClient(ctx); err == nil && cached != nil {
			client = cached
		}
	}
	if client == nil {
		instance, err := repo.GetInstance(ctx, "default")
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(instance.BaseURL) == "" {
			return "", nil
		}
		key, err := cipher.Decrypt(instance.ManagementKeyCiphertext, instance.ManagementKeyNonce)
		if err != nil {
			return "", fmt.Errorf("decrypt CPA management key: %w", err)
		}
		defer func() {
			for i := range key {
				key[i] = 0
			}
		}()
		var errClient error
		client, errClient = management.NewClient(instance.BaseURL, string(key), cfg.RequestTimeout, cfg.TLSSkipVerify)
		if errClient != nil {
			return "", errClient
		}
	}
	identity, _, err := client.ServerID(ctx)
	if err != nil {
		// Only accept deployment identities from authenticated CPA responses;
		// never trust X-CPA-SERVER-ID carried on failed/unauthenticated responses.
		if management.IsMissingCapability(err) {
			return "", nil
		}
		return "", err
	}
	return identity.ServerID, nil
}

// cpaModelLister satisfies pricing.ModelLister by discovering all models and
// aliases configured across all providers and auth-files in the default CPA instance.
type cpaModelLister struct {
	handler *api.Handler
	repo    *repository.Repository
	cipher  *crypto.Cipher
	cfg     config.Config
}

func (l *cpaModelLister) ListConfiguredModelCatalog(ctx context.Context) (map[string]string, error) {
	snapshot, err := l.ListConfiguredModelSnapshot(ctx)
	return snapshot.Models, err
}

func (l *cpaModelLister) ListConfiguredModelSnapshot(ctx context.Context) (pricing.ModelCatalogSnapshot, error) {
	var client *management.Client
	if l.handler != nil {
		if cached, err := l.handler.DefaultManagementClient(ctx); err == nil && cached != nil {
			client = cached
		}
	}
	if client == nil {
		instance, err := l.repo.GetInstance(ctx, "default")
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) || strings.Contains(err.Error(), "no rows") {
				return pricing.ModelCatalogSnapshot{}, errors.New("CPA instance is not configured")
			}
			return pricing.ModelCatalogSnapshot{}, err
		}
		if strings.TrimSpace(instance.BaseURL) == "" {
			return pricing.ModelCatalogSnapshot{}, errors.New("CPA instance is not configured")
		}
		key, err := l.cipher.Decrypt(instance.ManagementKeyCiphertext, instance.ManagementKeyNonce)
		if err != nil {
			return pricing.ModelCatalogSnapshot{}, fmt.Errorf("decrypt CPA management key: %w", err)
		}
		defer func() {
			for i := range key {
				key[i] = 0
			}
		}()
		var errClient error
		client, errClient = management.NewClient(instance.BaseURL, string(key), l.cfg.RequestTimeout, l.cfg.TLSSkipVerify)
		if errClient != nil {
			return pricing.ModelCatalogSnapshot{}, fmt.Errorf("build CPA management client: %w", errClient)
		}
	}
	snapshot, err := client.ListConfiguredModelSnapshot(ctx)
	if err != nil {
		return pricing.ModelCatalogSnapshot{}, err
	}
	providers := make([]pricing.CatalogProvider, 0, len(snapshot.Providers))
	for _, provider := range snapshot.Providers {
		providers = append(providers, pricing.CatalogProvider{ID: provider.ID, Family: provider.Family, Name: provider.Name, Prefix: provider.Prefix, EndpointHost: provider.EndpointHost, Channel: provider.Channel, Priority: provider.Priority, IsOAuth: provider.IsOAuth, Models: provider.ListPricingModelIDs()})
	}
	return pricing.ModelCatalogSnapshot{Models: snapshot.Models, Providers: providers}, nil
}

type autoPauseErrorSink struct {
	store   *repository.Repository
	handler *api.Handler
}

func (s *autoPauseErrorSink) CaptureErrorEvent(ctx context.Context, instanceID, raw string, observedAt time.Time) error {
	if err := s.store.CaptureErrorEvent(ctx, instanceID, raw, observedAt); err != nil {
		return err
	}
	if s.handler != nil && (strings.Contains(raw, "429") || strings.Contains(raw, "exceeded")) {
		if ev, err := usage.DecodeErrorEvent(raw, instanceID, observedAt); err == nil {
			s.handler.HandleIngestedErrorEvent(ev.AuthIndex, ev.StatusCode, ev.QuotaExceeded, ev.TimestampMS)
		}
	}
	return nil
}

// buildUsagePipeline wires capture and decode over the default CPA instance. It is
// intentionally skipped, not failed, when CPA is not configured: the UI must still
// boot and explain what is missing. Maintenance is built and run by the caller in
// either case; the pipeline only reports it.
func buildUsagePipeline(cfg config.Config, repo *repository.Repository, handler *api.Handler, logger *slog.Logger, fingerprinter interface {
	Fingerprint(...string) (string, error)
}, maintenance *ingest.Maintenance) (*ingest.Pipeline, error) {
	if !cfg.Usage.Enabled || cfg.Usage.Mode == string(ingest.ModeOff) {
		logger.Info("usage ingestion disabled", "mode", cfg.Usage.Mode, "enabled", cfg.Usage.Enabled)
		return nil, nil
	}
	if strings.TrimSpace(cfg.CPA.BaseURL) == "" || strings.TrimSpace(cfg.CPA.ManagementKey) == "" {
		logger.Info("usage ingestion waiting for a configured CPA instance")
		return nil, nil
	}
	client, err := management.NewClient(cfg.CPA.BaseURL, cfg.CPA.ManagementKey, cfg.RequestTimeout, cfg.TLSSkipVerify)
	if err != nil {
		return nil, fmt.Errorf("build CPA usage client: %w", err)
	}
	var errorSink ingest.ErrorSink = repo
	if !cfg.IsDemoMode && handler != nil {
		errorSink = &autoPauseErrorSink{store: repo, handler: handler}
	}
	runner, err := ingest.NewRunner("default", usageUpstream{client}, repo, errorSink, logger, ingest.Config{
		Mode:            ingest.Mode(cfg.Usage.Mode),
		IdleInterval:    cfg.Usage.IdleInterval,
		MaxIdleInterval: cfg.Usage.MaxIdleInterval,
		BatchSize:       cfg.Usage.BatchSize,
		CollectErrors:   cfg.Usage.CollectErrors,
	})
	if err != nil {
		return nil, fmt.Errorf("build usage collector: %w", err)
	}
	processor, err := ingest.NewProcessorWithFingerprinter(repo, logger, 0, cfg.Usage.IdleInterval, fingerprinter)
	if err != nil {
		return nil, fmt.Errorf("build usage processor: %w", err)
	}
	pipeline, err := ingest.NewPipeline(runner, processor, maintenance, repo)
	if err != nil {
		return nil, fmt.Errorf("build usage pipeline: %w", err)
	}
	if !cfg.IsDemoMode && handler != nil {
		processor.SetEventHandler(handler.HandleIngestedUsageEvents)
	}
	handler.SetUsagePipeline(pipeline)
	return pipeline, nil
}

func effectiveDataDir(cfg config.Config) string {
	if cfg.DataDir != "" {
		return cfg.DataDir
	}
	return filepath.Dir(cfg.DatabasePath)
}

func wrapDataDirError(dir string, err error) error {
	if err != nil && errors.Is(err, os.ErrPermission) {
		return fmt.Errorf("data directory %s is not writable by uid:gid %d:%d: %w", dir, os.Geteuid(), os.Getegid(), err)
	}
	return err
}

func wrapListenError(addr string, err error) error {
	if err != nil && isAddressInUse(err) {
		return fmt.Errorf("listen on %s (set OMCPA_LISTEN_ADDR to change the process listen address): %w", addr, err)
	}
	return err
}

func isAddressInUse(err error) bool {
	if errors.Is(err, syscall.EADDRINUSE) {
		return true
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "address already in use") || strings.Contains(message, "only one usage of each socket address")
}

func (a *App) Handler() http.Handler {
	return a.handler.Router()
}

func (a *App) Run(ctx context.Context) error {
	a.httpServer = &http.Server{
		Addr:              a.cfg.ListenAddr,
		Handler:           a.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	listener, err := net.Listen("tcp", a.cfg.ListenAddr)
	if err != nil {
		return wrapListenError(a.cfg.ListenAddr, err)
	}
	if !a.cfg.IsDemoMode && !updater.IsContainerised() && !updater.IsDevExecutable() && a.nativeUpdaterStateDir != "" {
		// Listener is bound and ready: confirm any supervisor-managed native self-update
		// and prune stale previous-version backup binaries in the background.
		updater.CompletePendingNativeVerify(a.nativeUpdaterStateDir, config.BuildVersion)
		if exePath, exeErr := os.Executable(); exeErr == nil {
			go updater.CleanupNativeArtifacts(a.nativeUpdaterStateDir, exePath)
		}
	}
	a.logger.Info("HTTP server listening", "addr", listener.Addr().String(), "base_path", a.cfg.BasePath)
	serverErrors := make(chan error, 1)
	go func() {
		serverErrors <- a.httpServer.Serve(listener)
	}()

	// Background loops run under a context this function owns, so every way out -
	// a signal, a failed pipeline, a failed listener - stops them the same way.
	runCtx, stop := context.WithCancel(ctx)
	defer stop()

	pipelineErrors := make(chan error, 1)
	if a.pipeline != nil {
		go func() {
			a.logger.Info("usage ingestion started",
				"mode", a.cfg.Usage.Mode,
				"idle_interval", a.cfg.Usage.IdleInterval.String(),
				"batch_size", a.cfg.Usage.BatchSize)
			pipelineErrors <- a.pipeline.Run(runCtx)
		}()
	}
	usageMaintenanceDone := make(chan struct{})
	if a.usageMaintenance == nil {
		close(usageMaintenanceDone)
	} else {
		go func() {
			defer close(usageMaintenanceDone)
			defaults := a.usageMaintenance.Defaults()
			a.logger.Info("usage maintenance started",
				"default_request_record_days", defaults.RequestRecordDays,
				"default_payload_days", defaults.PayloadDays)
			_ = a.usageMaintenance.Run(runCtx)
		}()
	}

	// All periodic background refresh loops (pricing sync, exchange rates, model
	// provenance, quota auto-refresh, release updates, plugin updates) share one
	// scheduler so lifecycle, wake-on-policy-change, and graceful shutdown stay uniform.
	// Demo mode runs none of these loops.
	refreshDone := make(chan struct{})
	if a.refreshScheduler == nil || a.cfg.IsDemoMode {
		close(refreshDone)
	} else {
		go func() {
			defer close(refreshDone)
			a.refreshScheduler.Run(runCtx)
		}()
	}

	warmupDone := make(chan struct{})
	if a.cfg.IsDemoMode {
		close(warmupDone)
	} else {
		go func() {
			defer close(warmupDone)
			if err := a.handler.RunCredentialWarmup(runCtx); err != nil && !errors.Is(err, context.Canceled) {
				a.logger.Warn("credential window warmup loop stopped", "error", err)
			}
		}()
	}
	defer func() { stop(); <-warmupDone }()

	var runErr error
	hasPipelineReturned := a.pipeline == nil
	select {
	case err := <-pipelineErrors:
		hasPipelineReturned = true
		// Losing the capture loop means the dashboard stops gaining history;
		// treat it as fatal rather than serving silently stale numbers.
		if err != nil && !errors.Is(err, context.Canceled) {
			runErr = fmt.Errorf("usage pipeline stopped: %w", err)
		}
	case <-ctx.Done():
	case err := <-serverErrors:
		if !errors.Is(err, http.ErrServerClosed) {
			runErr = err
		}
	}

	// The caller closes the database once this returns, so the listener is shut
	// and the pipeline joined first: a request or a final ingest flush must not
	// find the store gone.
	stop()
	shutdownContext, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	a.handler.CloseBrowserRuns()
	a.handler.CloseAutoPause()
	a.handler.CloseUpdateWatchers()
	// Event streams never go idle, so they are ended before Shutdown waits on connections.
	a.handler.CloseUpdateStreams()
	a.handler.CloseStateCoordinator(shutdownContext)
	if err := a.httpServer.Shutdown(shutdownContext); err != nil && runErr == nil {
		runErr = fmt.Errorf("shutdown HTTP server: %w", err)
	}
	select {
	case <-refreshDone:
	case <-shutdownContext.Done():
		a.logger.Warn("background refresh scheduler did not stop before the shutdown deadline")
	}
	// Maintenance writes in bounded batches, so it is joined like the pipeline: a
	// batch still in flight must not find the database closed underneath it.
	select {
	case <-usageMaintenanceDone:
	case <-shutdownContext.Done():
		a.logger.Warn("usage maintenance did not stop before the shutdown deadline")
	}
	if !hasPipelineReturned {
		select {
		case err := <-pipelineErrors:
			// The run is already ending, so a pipeline failure here changes nothing
			// but is still worth the operator's log.
			if err != nil && !errors.Is(err, context.Canceled) {
				a.logger.Warn("usage pipeline stopped with an error during shutdown", "error", err)
			}
		case <-shutdownContext.Done():
			a.logger.Warn("usage pipeline did not stop before the shutdown deadline")
		}
	}
	return runErr
}

func (a *App) Close() error {
	if a == nil {
		return nil
	}
	a.handler.CloseBrowserRuns()
	a.handler.CloseAutoPause()
	a.handler.CloseUpdateWatchers()
	a.handler.CloseUpdateStreams()
	closeCtx, closeCancel := context.WithTimeout(context.Background(), 5*time.Second)
	a.handler.CloseStateCoordinator(closeCtx)
	closeCancel()
	// The fixture listens on a loopback socket, so it has to be closed with the
	// database it describes.
	if a.upstream != nil {
		_ = a.upstream.Close()
	}
	if a.databaseBackups != nil {
		_ = a.databaseBackups.Close()
	}
	// The maintenance service holds a connection of its own; closing the main pool
	// first would leave it open on a database nothing else is using.
	if a.maintenance != nil {
		_ = a.maintenance.Close()
	}
	if a.db == nil {
		return nil
	}
	err := a.db.Close()
	if a.dataLock != nil {
		err = errors.Join(err, a.dataLock.Close())
		a.dataLock = nil
	}
	return err
}

// seedDemoResources fills the resource list consumed by the overview.
//
// It runs the ordinary discovery path against the in-process fixture instead of
// writing resource rows directly, so the demo's resources are produced by the
// same code, and the same adapter rules, a self-hosted deployment uses.
func seedDemoResources(ctx context.Context, cfg config.Config, repo *repository.Repository, cipher *crypto.Cipher, logger *slog.Logger) error {
	instance, err := repo.GetInstance(ctx, "default")
	if err != nil {
		return fmt.Errorf("load demo instance: %w", err)
	}
	client, err := management.NewClient(instance.BaseURL, cfg.CPA.ManagementKey, cfg.RequestTimeout, cfg.TLSSkipVerify)
	if err != nil {
		return fmt.Errorf("build demo management client: %w", err)
	}
	resources, discoveryErrors, err := discovery.NewDiscoverer(cipher).Discover(ctx, client, instance.ID)
	if err != nil {
		return fmt.Errorf("discover demo resources: %w", err)
	}
	if _, err := repo.UpsertDiscoveredResources(ctx, instance.ID, resources, time.Now().UTC(), true); err != nil {
		return fmt.Errorf("store demo resources: %w", err)
	}
	now := time.Now().UTC()
	_ = repo.UpdateInstanceStatus(ctx, instance.ID, "ok", strings.Join(discoveryErrors, "; "), &now)
	logger.Info("demo resources discovered", "count", len(resources), "errors", len(discoveryErrors))
	return nil
}

func bootstrapDefaultInstance(ctx context.Context, cfg config.Config, repo *repository.Repository, cipher *crypto.Cipher) error {
	if strings.TrimSpace(cfg.CPA.BaseURL) == "" || strings.TrimSpace(cfg.CPA.ManagementKey) == "" {
		// Allow the binary to start before CPA is configured. The discovery API
		// will report a clear configuration error until the instance is added.
		return nil
	}
	if _, err := management.NewClient(cfg.CPA.BaseURL, cfg.CPA.ManagementKey, cfg.RequestTimeout, cfg.TLSSkipVerify); err != nil {
		return fmt.Errorf("validate CPA configuration: %w", err)
	}
	ciphertext, nonce, err := cipher.Encrypt([]byte(cfg.CPA.ManagementKey))
	if err != nil {
		return fmt.Errorf("encrypt CPA management key: %w", err)
	}
	now := time.Now().UTC()
	instance := domain.CPAInstance{
		ID:                      "default",
		Name:                    "Default CPA",
		BaseURL:                 strings.TrimRight(cfg.CPA.BaseURL, "/"),
		UsageAddr:               cfg.CPA.UsageAddr,
		ManagementKeyCiphertext: ciphertext,
		ManagementKeyNonce:      nonce,
		Status:                  "unknown",
		CreatedAt:               now,
		UpdatedAt:               now,
	}
	if existing, err := repo.GetInstance(ctx, instance.ID); err == nil {
		instance.CreatedAt = existing.CreatedAt
		// An environment-provided key is intentionally refreshed at startup so
		// rotation does not require manually editing SQLite.
	} else if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("load default CPA instance: %w", err)
	}
	return repo.UpsertInstance(ctx, instance)
}

func (l *cpaModelLister) ListConfiguredModels(ctx context.Context) ([]string, error) {
	models, err := l.ListConfiguredModelCatalog(ctx)
	if err != nil {
		return nil, err
	}
	result := make([]string, 0, len(models))
	for m := range models {
		result = append(result, m)
	}
	return result, nil
}
