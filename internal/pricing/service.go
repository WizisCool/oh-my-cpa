package pricing

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"
)

// ModelLister returns all models currently configured in the deployment (e.g. CPA instance).
type ModelLister interface {
	ListConfiguredModels(context.Context) ([]string, error)
}

var (
	ErrModelNotInCatalog = errors.New("model is not in the current CPA catalog")
	// ErrUpstreamNotFound refuses a link to an id the stored OpenRouter snapshot
	// does not list, rather than leaving the model without a price.
	ErrUpstreamNotFound = errors.New("model is not in the OpenRouter price list")
	// ErrNoAutomaticMatch refuses a switch to automatic pricing when nothing
	// matches: the switch would otherwise silently unprice the model.
	ErrNoAutomaticMatch = errors.New("no OpenRouter model matches this model automatically")
	ErrInvalidMode      = errors.New("mode must be auto, linked or custom")
	ErrInvalidReview    = errors.New("a model and an OpenRouter id are required")
)

// SyncState is the durable outcome of the last OpenRouter sync.
type SyncState struct {
	Source                string `json:"source"`
	LastError             string `json:"last_error"`
	LastMatched           int64  `json:"last_matched"`
	LastUnmatched         int64  `json:"last_unmatched"`
	LastSuccessAtMS       *int64 `json:"last_success_at_ms"`
	UpdatedAtMS           int64  `json:"updated_at_ms"`
	AutoSyncIntervalHours int64  `json:"auto_sync_interval_hours"`
	CatalogUpdatedAtMS    int64  `json:"catalog_updated_at_ms"`
	NextSyncAtMS          *int64 `json:"next_sync_at_ms,omitempty"`
}

// ModeChange is one operator decision about how a model is priced. Price carries
// the rates for ModeCustom; UpstreamID names the pinned model for ModeLinked.
type ModeChange struct {
	Model      string
	Channel    string
	Mode       string
	UpstreamID string
	Price      ModelPrice
	Multiplier float64
}

// Store is the persistence boundary; repository implements it.
type Store interface {
	ListPricingProviders(context.Context) ([]CatalogProvider, error)
	UpsertChannelModelPrice(context.Context, ModelPrice) error
	DeleteChannelModelPrice(context.Context, string, string) (bool, error)
	ListModelPrices(context.Context) ([]ModelPrice, error)
	UpsertModelPrices(context.Context, []ModelPrice) error
	DeleteModelPrice(context.Context, string) (bool, error)
	ApplyModelPrice(context.Context, ModelPrice, string) error
	ListModelLinks(context.Context) (map[string]string, error)
	ListPricingModels(context.Context) (map[string]string, error)
	ReplacePricingModels(context.Context, map[string]string, ...CatalogProvider) (int64, error)
	ReplaceUpstreamCatalog(context.Context, []UpstreamModel) error
	ListUpstreamCatalog(context.Context) ([]UpstreamModel, error)
	ReplaceListPriceCatalog(context.Context, []ListPriceRecord, int64) error
	ListListPriceCatalog(context.Context) ([]ListPriceRecord, int64, error)
	GetPricingSyncState(context.Context, string) (SyncState, error)
	SavePricingSyncState(context.Context, SyncState) error
	UpdatePricingSyncSchedule(context.Context, string, int64) error
	ListChannelMultipliers(context.Context) ([]ChannelMultiplier, error)
	UpsertChannelMultiplier(context.Context, ChannelMultiplier) error
	DeleteChannelMultiplier(context.Context, string) (bool, error)
	ListMatchReviews(context.Context) (map[string]string, error)
	SaveMatchReview(ctx context.Context, model, upstreamID string) error
	HasObservedModel(ctx context.Context, model string) (bool, error)
	HasObservedChannelModel(ctx context.Context, channel, model string) (bool, error)
	ListObservedPricingModels(ctx context.Context, sinceMS int64) (map[string]ObservedModel, error)
}

// SyncResult summarizes one sync run for logs, API and audit. Pruned counts
// automatic rows retired because their model left the current CPA catalog;
// custom rows are never pruned.
type SyncResult struct {
	Matched   int64
	Unmatched int64
	Updated   int64
	Pruned    int64
}

// catalogCacheTTL lets catalog-only reconciliation reuse a recent download: a
// price book changes on the order of days, so refetching every few minutes would
// only add requests, and a burst of CPA configuration changes must not become a
// burst of fetches.
const catalogCacheTTL = 15 * time.Minute

// listPriceCacheTTL keeps one stored list-price download current across the syncs
// and interactive saves of the hour. The snapshot lives in SQLite, so the TTL
// only decides when to ask the network again; it never decides whether a verified
// maker price is available.
const listPriceCacheTTL = time.Hour

// listPriceRetryInterval is how long a failed list-price download waits before the
// next attempt. The stored snapshot stays in use meanwhile.
const listPriceRetryInterval = 15 * time.Minute

// DefaultCatalogRefreshInterval is the fallback cadence for periodic CPA model
// catalog reconciliation in Run when no explicit override is configured.
const DefaultCatalogRefreshInterval = 30 * time.Minute

const forceSyncCoalesceWindow = 150 * time.Millisecond

// Service keeps the current CPA catalog and its prices fresh with zero operator
// setup. Catalog changes are coalesced, custom rows win, links are honoured, and
// failed discovery keeps the last complete catalog and good prices.
type Service struct {
	priceWrites           sync.Mutex
	store                 Store
	fetcher               Fetcher
	modelLister           ModelLister
	logger                *slog.Logger
	interval              time.Duration
	autoSyncIntervalHours int64
	clock                 func() time.Time

	mu                     sync.Mutex
	running                bool
	cooldownWaiting        bool
	stopped                bool
	wakeCh                 chan struct{}
	triggerWakeCh          chan struct{}
	pending                bool
	force                  bool
	firstPendingAt         time.Time
	lastNotifyAt           time.Time
	forceSince             time.Time
	lastCatalogSyncAt      time.Time
	notifyDebounce         time.Duration
	notifyCooldown         time.Duration
	catalogRefreshInterval time.Duration
	catalogIntervalSet     bool
	rootCtx                context.Context
	workers                sync.WaitGroup
	syncMu                 sync.Mutex
	catalogStoreMu         sync.Mutex
	catalogMu              sync.Mutex
	cachedCatalog          *Catalog
	cachedAt               time.Time
	catalogGen             uint64
	endpointChecked        map[string]bool
	// catalogLookup is the lookup that built the cached catalog. A save that reuses
	// that catalog reuses its answers too: without this, a model found to have no
	// maker endpoint while the list prices were unreachable would look like one whose
	// list-price state was never decided.
	catalogLookup       endpointLookup
	endpointBatchBudget time.Duration

	// listPriceMu guards the cached list-price snapshot and its download budget.
	// The rows themselves live in SQLite beside the OpenRouter catalog.
	listPriceMu      sync.Mutex
	listPriceCatalog *ListPriceCatalog
	listPriceAt      time.Time
	listPriceBudget  time.Duration
	// listPriceRetryAt defers the next download after one failed, so an outage does
	// not make every eligible save wait out the full timeout.
	listPriceRetryAt time.Time

	// Protected by priceWrites. An interactive price saved during a refresh
	// supersedes the older in-flight endpoint result for the same upstream.
	endpointWriteSeq uint64
	endpointWrites   map[string]endpointWrite
}

func NewService(store Store, fetcher Fetcher, logger *slog.Logger) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	if fetcher == nil {
		fetcher = NewOpenRouterClient()
	}
	return &Service{
		store:                  store,
		fetcher:                fetcher,
		logger:                 logger,
		interval:               24 * time.Hour,
		autoSyncIntervalHours:  24,
		clock:                  time.Now,
		wakeCh:                 make(chan struct{}, 1),
		triggerWakeCh:          make(chan struct{}, 1),
		notifyDebounce:         forceSyncCoalesceWindow,
		catalogRefreshInterval: DefaultCatalogRefreshInterval,
	}
}

// SetNotifyPolicy configures the trailing debounce and minimum cooldown for
// change-triggered NotifyModelsChanged refreshes. Explicit TriggerSync calls
// always bypass cooldown.
func (s *Service) SetNotifyPolicy(debounce, cooldown time.Duration) {
	if s == nil {
		return
	}
	if debounce <= 0 {
		debounce = forceSyncCoalesceWindow
	}
	if cooldown < 0 {
		cooldown = 0
	}
	s.mu.Lock()
	s.notifyDebounce = debounce
	s.notifyCooldown = cooldown
	s.mu.Unlock()
	select {
	case s.triggerWakeCh <- struct{}{}:
	default:
	}
}

// SetCatalogRefreshInterval sets the periodic fallback catalog reconciliation
// interval used by Run. Zero disables the periodic fallback while preserving
// startup sync, NotifyModelsChanged triggers, and scheduled OpenRouter syncs.
func (s *Service) SetCatalogRefreshInterval(interval time.Duration) {
	if s == nil || interval < 0 {
		return
	}
	s.mu.Lock()
	s.catalogRefreshInterval = interval
	s.catalogIntervalSet = true
	s.mu.Unlock()
	select {
	case s.wakeCh <- struct{}{}:
	default:
	}
}

// SetModelLister connects a source of deployment-configured models (e.g. CPA instance).
func (s *Service) SetModelLister(lister ModelLister) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.modelLister = lister
	s.mu.Unlock()
}

// refreshModels only publishes complete authoritative snapshots. Offline CPA
// never turns a partial/empty response into destructive catalog removal.
func (s *Service) refreshModels(ctx context.Context) (map[string]string, int64, error) {
	s.mu.Lock()
	lister := s.modelLister
	s.mu.Unlock()
	if lister == nil {
		models, err := s.store.ListPricingModels(ctx)
		return models, 0, err
	}
	var models map[string]string
	var providers []CatalogProvider
	var err error
	if rich, ok := lister.(interface {
		ListConfiguredModelSnapshot(context.Context) (ModelCatalogSnapshot, error)
	}); ok {
		var snapshot ModelCatalogSnapshot
		snapshot, err = rich.ListConfiguredModelSnapshot(ctx)
		models, providers = snapshot.Models, snapshot.Providers
	} else if rich, ok := lister.(interface {
		ListConfiguredModelCatalog(context.Context) (map[string]string, error)
	}); ok {
		models, err = rich.ListConfiguredModelCatalog(ctx)
	} else {
		var names []string
		names, err = lister.ListConfiguredModels(ctx)
		models = make(map[string]string, len(names))
		for _, name := range names {
			name = strings.TrimSpace(name)
			if name != "" {
				models[name] = name
			}
		}
	}
	if err != nil {
		return nil, 0, err
	}
	if len(models) == 0 {
		return nil, 0, errors.New("refusing to publish an empty pricing catalog snapshot")
	}
	s.priceWrites.Lock()
	pruned, err := s.store.ReplacePricingModels(ctx, models, providers...)
	s.priceWrites.Unlock()
	return models, pruned, err
}

// SetInterval overrides the background sync cadence (tests).
func (s *Service) SetInterval(interval time.Duration) {
	if s == nil || interval <= 0 {
		return
	}
	s.mu.Lock()
	s.interval = interval
	s.mu.Unlock()
	select {
	case s.wakeCh <- struct{}{}:
	default:
	}
}

// SetAutoSyncInterval persists and applies the auto-sync interval in hours.
// 0 disables background auto-sync.
func (s *Service) SetAutoSyncInterval(ctx context.Context, hours int64) error {
	if s == nil || s.store == nil {
		return errors.New("pricing service is not initialized")
	}
	if hours < 0 || hours > 168 {
		return fmt.Errorf("invalid auto sync interval: %d hours (must be 0-168)", hours)
	}
	if err := s.store.UpdatePricingSyncSchedule(ctx, SourceOpenRouter, hours); err != nil {
		return err
	}
	s.mu.Lock()
	s.autoSyncIntervalHours = hours
	if hours > 0 {
		s.interval = time.Duration(hours) * time.Hour
	}
	s.mu.Unlock()
	select {
	case s.wakeCh <- struct{}{}:
	default:
	}
	return nil
}

// IsRunning reports whether a sync is actively running or immediately queued
// (not merely waiting out a background notification cooldown).
func (s *Service) IsRunning() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running && !s.cooldownWaiting
}

// TriggerSync is an explicit price refresh. Configuration notifications use
// NotifyModelsChanged: bursts are debounced and rate-limited by cooldown, and
// coalesced work is retained even during a running sync.
func (s *Service) TriggerSync() bool    { return s.trigger(true) }
func (s *Service) NotifyModelsChanged() { s.trigger(false) }

func (s *Service) nextTriggerWaitLocked(now time.Time) (wait time.Duration, isCooldown bool) {
	if s.force {
		anchor := s.forceSince
		if anchor.IsZero() {
			anchor = now
		}
		wait = anchor.Add(forceSyncCoalesceWindow).Sub(now)
		if wait < 0 {
			wait = 0
		}
		return wait, false
	}
	debounce := s.notifyDebounce
	if debounce <= 0 {
		debounce = forceSyncCoalesceWindow
	}
	maxDebounce := debounce * 5
	if debounce >= 500*time.Millisecond && maxDebounce < 10*time.Second {
		maxDebounce = 10 * time.Second
	}
	lastNotify := s.lastNotifyAt
	if lastNotify.IsZero() {
		lastNotify = now
	}
	firstPending := s.firstPendingAt
	if firstPending.IsZero() {
		firstPending = lastNotify
	}
	due := lastNotify.Add(debounce)
	if capDue := firstPending.Add(maxDebounce); due.After(capDue) {
		due = capDue
	}
	if s.notifyCooldown > 0 && !s.lastCatalogSyncAt.IsZero() {
		if cooldownDue := s.lastCatalogSyncAt.Add(s.notifyCooldown); cooldownDue.After(due) {
			due = cooldownDue
			isCooldown = true
		}
	}
	wait = due.Sub(now)
	if wait <= 0 {
		return 0, false
	}
	return wait, isCooldown
}

func (s *Service) trigger(force bool) bool {
	if s == nil || s.store == nil {
		return false
	}
	now := s.clock()
	s.mu.Lock()
	wasBusy := s.running && !s.cooldownWaiting
	if !s.pending {
		s.firstPendingAt = now
	}
	s.pending = true
	s.lastNotifyAt = now
	if force && !s.force {
		s.forceSince = now
	}
	s.force = s.force || force
	if s.running {
		if force && s.cooldownWaiting {
			s.cooldownWaiting = false
		}
		select {
		case s.triggerWakeCh <- struct{}{}:
		default:
		}
		s.mu.Unlock()
		return force && !wasBusy
	}
	root := s.rootCtx
	if root == nil {
		root = context.Background()
	}
	if root.Err() != nil || s.stopped {
		s.mu.Unlock()
		return false
	}
	_, isCooldown := s.nextTriggerWaitLocked(now)
	s.running = true
	s.cooldownWaiting = isCooldown
	s.workers.Add(1)
	s.mu.Unlock()
	go s.runTriggerWorker(root)
	return true
}

func (s *Service) runTriggerWorker(root context.Context) {
	defer s.workers.Done()
	for {
		for {
			s.mu.Lock()
			if root.Err() != nil || s.stopped {
				s.running = false
				s.cooldownWaiting = false
				s.mu.Unlock()
				return
			}
			wait, isCooldown := s.nextTriggerWaitLocked(s.clock())
			s.cooldownWaiting = isCooldown
			s.mu.Unlock()
			if wait <= 0 {
				break
			}
			timer := time.NewTimer(wait)
			select {
			case <-root.Done():
				timer.Stop()
				s.mu.Lock()
				s.running = false
				s.cooldownWaiting = false
				s.mu.Unlock()
				return
			case <-s.triggerWakeCh:
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
			case <-timer.C:
			}
		}

		s.mu.Lock()
		if root.Err() != nil || s.stopped {
			s.running = false
			s.cooldownWaiting = false
			s.mu.Unlock()
			return
		}
		force := s.force
		s.force = false
		s.forceSince = time.Time{}
		s.pending = false
		s.firstPendingAt = time.Time{}
		s.cooldownWaiting = false
		s.mu.Unlock()

		ctx, cancel := context.WithTimeout(root, 2*time.Minute)
		if _, err := s.syncOnce(ctx, force); err != nil && !errors.Is(err, context.Canceled) {
			s.logger.Warn("pricing sync failed", "error", err)
		}
		cancel()

		s.mu.Lock()
		s.lastCatalogSyncAt = s.clock()
		if !s.pending || root.Err() != nil || s.stopped {
			s.running = false
			s.cooldownWaiting = false
			s.mu.Unlock()
			return
		}
		_, s.cooldownWaiting = s.nextTriggerWaitLocked(s.clock())
		s.mu.Unlock()
	}
}

// Run keeps prices fresh without any operator setup. Errors never stop the
// loop: the next tick retries and the last good prices stay in effect.
func (s *Service) Run(ctx context.Context) error {
	if s == nil || s.store == nil {
		return errors.New("pricing service is not initialized")
	}
	s.mu.Lock()
	s.rootCtx = ctx
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.stopped = true
		s.mu.Unlock()
		select {
		case s.triggerWakeCh <- struct{}{}:
		default:
		}
		s.workers.Wait()
	}()
	if state, err := s.store.GetPricingSyncState(ctx, SourceOpenRouter); err == nil {
		s.mu.Lock()
		s.autoSyncIntervalHours = state.AutoSyncIntervalHours
		if state.AutoSyncIntervalHours > 0 {
			s.interval = time.Duration(state.AutoSyncIntervalHours) * time.Hour
		}
		s.mu.Unlock()
	}
	s.TriggerSync()

	s.mu.Lock()
	interval := s.interval
	enabled := s.autoSyncIntervalHours > 0
	catalogInterval := s.catalogRefreshInterval
	if !s.catalogIntervalSet && catalogInterval <= 0 {
		catalogInterval = DefaultCatalogRefreshInterval
	}
	s.mu.Unlock()

	var catalogTicker *time.Ticker
	var catalogTickerC <-chan time.Time
	defer func() {
		if catalogTicker != nil {
			catalogTicker.Stop()
		}
	}()
	if catalogInterval > 0 {
		catalogTicker = time.NewTicker(catalogInterval)
		catalogTickerC = catalogTicker.C
	}

	var ticker *time.Ticker
	var tickerC <-chan time.Time
	defer func() {
		if ticker != nil {
			ticker.Stop()
		}
	}()
	if enabled && interval > 0 {
		ticker = time.NewTicker(interval)
		tickerC = ticker.C
	}

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-catalogTickerC:
			s.NotifyModelsChanged()
		case <-s.wakeCh:
			s.mu.Lock()
			newInterval := s.interval
			newEnabled := s.autoSyncIntervalHours > 0
			newCatalogInterval := s.catalogRefreshInterval
			if !s.catalogIntervalSet && newCatalogInterval <= 0 {
				newCatalogInterval = DefaultCatalogRefreshInterval
			}
			s.mu.Unlock()
			if catalogTicker != nil {
				catalogTicker.Stop()
				catalogTicker = nil
				catalogTickerC = nil
			}
			if newCatalogInterval > 0 {
				catalogTicker = time.NewTicker(newCatalogInterval)
				catalogTickerC = catalogTicker.C
			}
			if ticker != nil {
				ticker.Stop()
				ticker = nil
				tickerC = nil
			}
			if newEnabled && newInterval > 0 {
				ticker = time.NewTicker(newInterval)
				tickerC = ticker.C
			}
		case <-tickerC:
			s.TriggerSync()
		}
	}
}

type endpointWrite struct {
	seq   uint64
	model UpstreamModel
}

const (
	endpointFetchWorkers       = 6
	endpointFetchTimeout       = 8 * time.Second
	defaultEndpointBatchBudget = 45 * time.Second
)

// currentCatalog returns the freshest snapshot available without the network
// when allowed: the in-memory download, then the stored snapshot. A refresh, or
// a process that has never stored one, downloads.
func (s *Service) currentCatalog(ctx context.Context, refresh bool, models map[string]string, observed map[string]ObservedModel) (Catalog, endpointLookup, error) {
	if !refresh {
		if catalog, ok := s.localCatalog(ctx); ok {
			return catalog, endpointLookup{}, nil
		}
	}
	// Remember interactive endpoint saves that occur while the network is in
	// flight. Neither the catalog download nor endpoint lookups hold a write lock.
	s.priceWrites.Lock()
	startedAt := s.endpointWriteSeq
	s.priceWrites.Unlock()
	catalog, err := s.fetcher.Fetch(ctx)
	if err != nil {
		return Catalog{}, endpointLookup{}, err
	}
	if catalog.index == nil {
		catalog = NewCatalog(catalog.Models, catalog.FetchedAt)
	}
	lookup := s.enrichCatalogEndpoints(ctx, &catalog, models, observed)
	checked, listPriceUnreached := lookup.checked, lookup.listPriceUnreached
	if err := ctx.Err(); err != nil {
		return Catalog{}, endpointLookup{}, err
	}
	s.priceWrites.Lock()
	defer s.priceWrites.Unlock()
	s.catalogStoreMu.Lock()
	defer s.catalogStoreMu.Unlock()
	if prevStored, prevErr := s.store.ListUpstreamCatalog(ctx); prevErr == nil && len(prevStored) > 0 {
		prevByID := make(map[string]UpstreamModel, len(prevStored))
		for _, prev := range prevStored {
			if prev.EndpointProvider != "" {
				prevByID[strings.ToLower(prev.ID)] = prev
			}
		}
		rebuilt := false
		for i := range catalog.Models {
			key := strings.ToLower(catalog.Models[i].ID)
			if checked[key] || catalog.Models[i].EndpointProvider != "" {
				continue
			}
			if prev, ok := prevByID[key]; ok {
				catalog.Models[i] = withEndpointRates(catalog.Models[i], prev)
				rebuilt = true
			}
		}
		if rebuilt {
			catalog = NewCatalog(catalog.Models, catalog.FetchedAt)
		}
	}
	// A newer interactive save wins over this older refresh, even if the save
	// confirmed an empty endpoint list or its catalog patch could not persist.
	// Keep the newly downloaded model metadata.
	rebuilt := false
	for i := range catalog.Models {
		key := strings.ToLower(catalog.Models[i].ID)
		if write, ok := s.endpointWrites[key]; ok && write.seq > startedAt {
			catalog.Models[i] = withEndpointRates(catalog.Models[i], write.model)
			if checked == nil {
				checked = make(map[string]bool)
			}
			checked[key] = true
			rebuilt = true
		}
	}
	if rebuilt {
		catalog = NewCatalog(catalog.Models, catalog.FetchedAt)
	}
	if err := s.store.ReplaceUpstreamCatalog(ctx, catalog.Models); err != nil {
		return Catalog{}, endpointLookup{}, err
	}
	s.catalogMu.Lock()
	s.catalogGen++
	s.cachedCatalog, s.cachedAt = &catalog, s.clock()
	s.endpointChecked = checked
	s.catalogLookup = endpointLookup{checked: checked, listPriceUnreached: listPriceUnreached}
	s.catalogMu.Unlock()
	return catalog, endpointLookup{checked: checked, listPriceUnreached: listPriceUnreached}, nil
}

func withEndpointRates(model, endpoint UpstreamModel) UpstreamModel {
	model.PromptPricePer1M = endpoint.PromptPricePer1M
	model.CompletionPer1M = endpoint.CompletionPer1M
	model.CacheReadPer1M = endpoint.CacheReadPer1M
	model.CacheWritePer1M = endpoint.CacheWritePer1M
	model.Tiers = endpoint.Tiers
	model.EndpointProvider = endpoint.EndpointProvider
	model.EndpointTag = endpoint.EndpointTag
	return model
}

func endpointRatesFromPrice(price ModelPrice) UpstreamModel {
	return UpstreamModel{
		PromptPricePer1M: price.PromptPricePer1M, CompletionPer1M: price.CompletionPer1M,
		CacheReadPer1M: price.CacheReadPer1M, CacheWritePer1M: price.CacheWritePer1M,
		Tiers: price.Tiers, EndpointProvider: price.EndpointProvider, EndpointTag: price.EndpointTag,
	}
}

// endpointLookup is what one enrichment pass learned: which upstream models were
// looked up, and whether the maker list prices could be reached at all. Both travel
// with the sync result, because a later interactive save uses the same download
// machinery and would otherwise rewrite the answer for a lookup it did not make.
type endpointLookup struct {
	checked            map[string]bool
	listPriceUnreached bool
}

// listPriceRead is what one read of the maker list prices could do. The two answers
// differ on purpose: a stored or in-memory snapshot is usable while the source itself
// may not have answered, and only an unanswered source lets a list-tagged rate stand.
type listPriceRead struct {
	catalog   ListPriceCatalog
	available bool
	reached   bool
}

func (s *Service) enrichCatalogEndpoints(ctx context.Context, catalog *Catalog, models map[string]string, observed map[string]ObservedModel) endpointLookup {
	endpointFetcher, ok := s.fetcher.(EndpointFetcher)
	if !ok || len(catalog.Models) == 0 {
		return endpointLookup{}
	}
	targets := s.collectEndpointTargets(ctx, *catalog, models, observed)
	if len(targets) == 0 {
		return endpointLookup{checked: map[string]bool{}}
	}
	budget := s.endpointBatchBudget
	if budget <= 0 {
		budget = defaultEndpointBatchBudget
	}
	batchCtx, cancelBatch := context.WithTimeout(ctx, budget)
	defer cancelBatch()

	byID := make(map[string]int, len(catalog.Models))
	for i, model := range catalog.Models {
		byID[strings.ToLower(model.ID)] = i
	}
	type endpointUpdate struct {
		index   int
		model   UpstreamModel
		updated bool
		checked bool
	}
	updates := make([]endpointUpdate, len(targets))
	sem := make(chan struct{}, endpointFetchWorkers)
	var wg sync.WaitGroup
	for i, target := range targets {
		idx, exists := byID[strings.ToLower(target.ID)]
		if !exists {
			continue
		}
		wg.Add(1)
		go func(pos, catalogIdx int, upstream UpstreamModel) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-batchCtx.Done():
				return
			}
			defer func() { <-sem }()
			epCtx, cancel := context.WithTimeout(batchCtx, endpointFetchTimeout)
			defer cancel()
			enriched, updated, err := endpointFetcher.FetchModelEndpoints(epCtx, upstream)
			if err != nil {
				s.logger.Debug("openrouter endpoint lookup fell back to catalog price", "upstream_id", upstream.ID, "error", err)
				return
			}
			updates[pos] = endpointUpdate{index: catalogIdx, model: enriched, updated: updated, checked: true}
		}(i, idx, target)
	}
	wg.Wait()
	if errors.Is(batchCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
		s.logger.Debug("openrouter endpoint enrichment budget reached; keeping catalog rates for remaining models")
	}

	checked := make(map[string]bool, len(targets))
	changed := false
	var uncorroborated []int
	for i, target := range targets {
		res := updates[i]
		if res.checked {
			checked[strings.ToLower(target.ID)] = true
		}
		if res.updated {
			catalog.Models[res.index] = res.model
			changed = true
			continue
		}
		// A lookup that succeeded and found no maker endpoint leaves the rate
		// OpenRouter publishes, which for an open-weight model is often the cheapest
		// reseller's floor. Those are the only rows a maker's list price may raise.
		if res.checked {
			// The lookup may also have learned the model's output modalities without
			// choosing a rate. That decides whether a token list price applies at all, so
			// it is kept even when the rate is not.
			if len(res.model.OutputModalities) > 0 {
				catalog.Models[res.index].OutputModalities = res.model.OutputModalities
			}
			uncorroborated = append(uncorroborated, res.index)
		}
	}
	reached := true
	if len(uncorroborated) > 0 {
		listPrices := s.listPrices(ctx)
		reached = listPrices.reached
		if listPrices.available && corroborateWith(listPrices.catalog, catalog, uncorroborated) {
			changed = true
		}
	}
	if changed {
		*catalog = NewCatalog(catalog.Models, catalog.FetchedAt)
	}
	return endpointLookup{checked: checked, listPriceUnreached: !reached}
}

// corroborateWith raises the reseller-floor rate of the named catalog rows to the
// maker's own published list price, when that price only raises it. One download
// serves every model, and a model with no listing keeps the rate it had.
func corroborateWith(listPrices ListPriceCatalog, catalog *Catalog, indexes []int) bool {
	changed := false
	for _, index := range indexes {
		if index < 0 || index >= len(catalog.Models) || len(catalog.Models[index].Tiers) > 0 {
			continue
		}
		model := catalog.Models[index]
		price, corroborated := listPrices.Corroborate(model)
		if !corroborated {
			continue
		}
		catalog.Models[index] = withListPrice(model, price)
		changed = true
	}
	return changed
}

// listPrices returns the maker list-price catalog. The rows live in SQLite, like
// the OpenRouter catalog: a download is stored whole, so a restart, an offline
// period or a failed request still has a verified maker price to corroborate a
// reseller floor with. A download happens at most once per listPriceCacheTTL, and
// not again until a retry interval after one fails — an outage must not turn every
// eligible save into a twenty-second wait.
func (s *Service) listPrices(ctx context.Context) listPriceRead {
	s.listPriceMu.Lock()
	if s.listPriceCatalog != nil && s.clock().Sub(s.listPriceAt) < listPriceCacheTTL {
		catalog := *s.listPriceCatalog
		s.listPriceMu.Unlock()
		return listPriceRead{catalog: catalog, available: true, reached: true}
	}
	s.listPriceMu.Unlock()

	records, fetchedAtMS, err := s.store.ListListPriceCatalog(ctx)
	if err != nil {
		s.logger.Debug("stored maker list prices unreadable", "error", err)
	}
	if len(records) > 0 {
		fetchedAt := time.UnixMilli(fetchedAtMS)
		stored := NewListPriceCatalog(records)
		s.listPriceMu.Lock()
		// A newer snapshot may already be in memory when storing the last download
		// failed; the older stored copy must not replace it.
		if s.listPriceCatalog == nil || s.listPriceAt.Before(fetchedAt) {
			s.listPriceCatalog, s.listPriceAt = &stored, fetchedAt
		}
		s.listPriceMu.Unlock()
		if s.clock().Sub(fetchedAt) < listPriceCacheTTL {
			return listPriceRead{catalog: stored, available: true, reached: true}
		}
	}

	// A failed download waits before the next attempt, keeping the snapshot in hand.
	s.listPriceMu.Lock()
	if retryAt := s.listPriceRetryAt; !retryAt.IsZero() && s.clock().Before(retryAt) {
		s.listPriceMu.Unlock()
		return s.listPriceFallback()
	}
	s.listPriceMu.Unlock()

	fetcher, ok := s.fetcher.(ListPriceFetcher)
	if !ok {
		return s.listPriceFallback()
	}
	budget := s.listPriceBudget
	if budget <= 0 {
		budget = listPriceTimeout
	}
	fetchCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	downloaded, err := fetcher.FetchListPrices(fetchCtx)
	if err != nil || len(downloaded.records()) == 0 {
		// An empty payload decodes successfully, so it is only ever a failed read. A
		// download that is not a usable snapshot never replaces one that is.
		if err != nil {
			s.logger.Debug("maker list prices unavailable; keeping stored rates", "error", err)
		} else {
			s.logger.Debug("maker list prices came back empty; keeping stored rates")
		}
		if ctx.Err() != nil {
			// The caller gave up, so this attempt says nothing about the source. Waiting
			// out a retry interval here would withhold list prices from every other
			// caller because one request ended early.
			return s.listPriceFallback()
		}
		s.listPriceMu.Lock()
		s.listPriceRetryAt = s.clock().Add(listPriceRetryInterval)
		s.listPriceMu.Unlock()
		return s.listPriceFallback()
	}
	if err := s.store.ReplaceListPriceCatalog(ctx, downloaded.records(), s.clock().UnixMilli()); err != nil {
		// A store failure must not lose a good download: the catalog stays usable for
		// this run, and the next sync rewrites it.
		s.logger.Warn("maker list prices could not be stored", "error", err)
	}
	s.listPriceMu.Lock()
	s.listPriceCatalog, s.listPriceAt = &downloaded, s.clock()
	s.listPriceRetryAt = time.Time{}
	s.listPriceMu.Unlock()
	return listPriceRead{catalog: downloaded, available: true, reached: true}
}

// listPriceSnapshot returns the maker list prices already in hand, without the
// network. A read-only caller such as a preview uses this, so showing a proposal
// never refreshes or replaces the shared stored snapshot.
func (s *Service) listPriceSnapshot(ctx context.Context, allowDownload bool) listPriceRead {
	if allowDownload {
		return s.listPrices(ctx)
	}
	s.listPriceMu.Lock()
	if s.listPriceCatalog != nil {
		catalog := *s.listPriceCatalog
		s.listPriceMu.Unlock()
		return listPriceRead{catalog: catalog, available: true}
	}
	s.listPriceMu.Unlock()
	records, _, err := s.store.ListListPriceCatalog(ctx)
	if err != nil || len(records) == 0 {
		return listPriceRead{}
	}
	stored := NewListPriceCatalog(records)
	s.listPriceMu.Lock()
	if s.listPriceCatalog == nil {
		s.listPriceCatalog = &stored
	}
	s.listPriceMu.Unlock()
	return listPriceRead{catalog: stored, available: true}
}

// listPriceFallback reports the snapshot already in hand after a source that did not
// answer. It is marked unreached, which is what lets a previously verified list price
// survive this sync instead of being re-derived from a reseller floor.
func (s *Service) listPriceFallback() listPriceRead {
	s.listPriceMu.Lock()
	defer s.listPriceMu.Unlock()
	if s.listPriceCatalog != nil {
		return listPriceRead{catalog: *s.listPriceCatalog, available: true}
	}
	return listPriceRead{}
}

func (s *Service) collectEndpointTargets(ctx context.Context, catalog Catalog, models map[string]string, observed map[string]ObservedModel) []UpstreamModel {
	links, _ := s.store.ListModelLinks(ctx)
	existing, _ := s.store.ListModelPrices(ctx)
	hasPrice := make(map[string]bool, len(existing))
	for _, row := range existing {
		hasPrice[row.Model] = true
	}
	effective := make(map[string]string, len(models)+len(observed))
	for model, target := range models {
		effective[model] = target
	}
	for model, obs := range observed {
		if _, inCatalog := effective[model]; inCatalog {
			continue
		}
		if obs.HasUnpriced || (obs.HasRecentUsage && hasPrice[model]) {
			effective[model] = model
		}
	}
	seen := make(map[string]struct{})
	targets := make([]UpstreamModel, 0, len(effective)+len(links))
	add := func(upstream UpstreamModel) {
		if upstream.ID == "" || upstream.IsAlias() || strings.Contains(upstream.ID, ":") {
			return
		}
		key := strings.ToLower(upstream.ID)
		if _, exists := seen[key]; exists {
			return
		}
		seen[key] = struct{}{}
		targets = append(targets, upstream)
	}
	for _, upstreamID := range links {
		if upstream, ok := catalog.Lookup(upstreamID); ok {
			add(upstream)
		}
	}
	for _, target := range effective {
		if target == "" {
			continue
		}
		if match, ok := catalog.MatchModel(target); ok {
			add(match.Model)
			continue
		}
		if suggested := catalog.Suggest(target, 1); len(suggested) > 0 {
			add(suggested[0])
		}
	}
	return targets
}

type stagedEndpointPatch struct {
	key      string
	gen      uint64
	enriched UpstreamModel
	updated  bool
	failed   bool
	// listPriceUnreached reports that the maker list prices could not be read for
	// this save, so a rate already verified from them must be kept rather than
	// re-derived from the catalog's reseller floor.
	listPriceUnreached bool
}

// stageModeEndpoints lazily resolves endpoint pricing for an upstream model
// selected interactively (e.g., manual link or preview) when it was not yet
// checked in the current sync snapshot. Runs outside priceWrites.Lock().
//
// allowDownload is false for a preview: previewing must not write anything, and a
// maker list price it needed would replace the shared stored snapshot. A preview
// reads the snapshot already in hand and reports the rate it can honestly show.
func (s *Service) stageModeEndpoints(ctx context.Context, change ModeChange, allowDownload bool) (*stagedEndpointPatch, bool) {
	if change.Channel != "" || (change.Mode != ModeLinked && change.Mode != ModeAuto) {
		return nil, false
	}
	endpointFetcher, ok := s.fetcher.(EndpointFetcher)
	if !ok {
		return nil, false
	}
	catalog, gen, ok := s.localCatalogWithGen(ctx)
	if !ok {
		return nil, false
	}
	var upstream UpstreamModel
	var found bool
	if change.Mode == ModeLinked {
		upstream, found = catalog.Lookup(change.UpstreamID)
	} else {
		models, err := s.store.ListPricingModels(ctx)
		if err != nil {
			return nil, false
		}
		target, inCatalog := models[change.Model]
		if !inCatalog {
			target = change.Model
		}
		if target != "" {
			if match, matched := catalog.MatchModel(target); matched {
				upstream, found = match.Model, true
			}
		}
	}
	if !found || upstream.IsAlias() || upstream.EndpointProvider != "" {
		return nil, false
	}
	key := strings.ToLower(upstream.ID)
	s.catalogMu.Lock()
	alreadyChecked := s.catalogGen == gen && s.endpointChecked[key]
	checkedLookup := s.catalogLookup
	s.catalogMu.Unlock()
	if alreadyChecked {
		// The catalog already holds this model's answer, so nothing is fetched. Its
		// list-price state travels with it either way, so a rate that answer could not
		// confirm is still replaced by the saved one instead of the reseller floor.
		if checkedLookup.listPriceUnreached {
			return &stagedEndpointPatch{key: key, gen: gen, listPriceUnreached: true}, false
		}
		return nil, false
	}
	epCtx, cancel := context.WithTimeout(ctx, endpointFetchTimeout)
	defer cancel()
	enriched, updated, err := endpointFetcher.FetchModelEndpoints(epCtx, upstream)
	if err != nil {
		return &stagedEndpointPatch{key: key, gen: gen, failed: true}, false
	}
	if !updated {
		// The model has no maker endpoint, so the operator's link would follow the
		// cheapest reseller's floor. The maker's own list price speaks for it instead
		// when it only raises the rate.
		listPrices := s.listPriceSnapshot(ctx, allowDownload)
		if listPrices.available {
			if price, corroborated := listPrices.catalog.Corroborate(enriched); corroborated {
				return &stagedEndpointPatch{key: key, gen: gen, enriched: withListPrice(enriched, price), updated: true}, true
			}
		}
		return &stagedEndpointPatch{key: key, gen: gen, enriched: enriched, listPriceUnreached: !listPrices.reached}, true
	}
	return &stagedEndpointPatch{key: key, gen: gen, enriched: enriched, updated: updated}, true
}

func (s *Service) commitEndpointPatch(ctx context.Context, patch *stagedEndpointPatch) {
	if patch == nil {
		return
	}
	s.catalogStoreMu.Lock()
	defer s.catalogStoreMu.Unlock()
	s.catalogMu.Lock()
	stale := s.catalogGen != patch.gen
	s.catalogMu.Unlock()
	if stale {
		return
	}
	if patch.updated {
		if updater, ok := s.store.(interface {
			UpdateUpstreamCatalogModel(context.Context, UpstreamModel) error
		}); ok {
			if err := updater.UpdateUpstreamCatalogModel(ctx, patch.enriched); err != nil {
				s.logger.Debug("failed to persist endpoint-enriched catalog model; keeping lookup retryable", "upstream_id", patch.enriched.ID, "error", err)
				return
			}
		}
	}
	s.catalogMu.Lock()
	defer s.catalogMu.Unlock()
	if s.catalogGen != patch.gen {
		return
	}
	if s.endpointChecked == nil {
		s.endpointChecked = make(map[string]bool)
	}
	s.endpointChecked[patch.key] = true
	if patch.updated && s.cachedCatalog != nil {
		modelsCopy := append([]UpstreamModel(nil), s.cachedCatalog.Models...)
		for i := range modelsCopy {
			if strings.EqualFold(modelsCopy[i].ID, patch.enriched.ID) {
				modelsCopy[i] = patch.enriched
				rebuilt := NewCatalog(modelsCopy, s.cachedCatalog.FetchedAt)
				s.cachedCatalog = &rebuilt
				break
			}
		}
	}
}

// localCatalog is the in-memory download while it is fresh, else the stored
// snapshot; it never touches the network.
func (s *Service) localCatalog(ctx context.Context) (Catalog, bool) {
	catalog, _, ok := s.localCatalogWithGen(ctx)
	return catalog, ok
}

func (s *Service) localCatalogWithGen(ctx context.Context) (Catalog, uint64, bool) {
	s.catalogMu.Lock()
	if s.cachedCatalog != nil && s.clock().Sub(s.cachedAt) < catalogCacheTTL {
		catalog, gen := *s.cachedCatalog, s.catalogGen
		s.catalogMu.Unlock()
		return catalog, gen, true
	}
	s.catalogMu.Unlock()

	s.catalogStoreMu.Lock()
	defer s.catalogStoreMu.Unlock()
	s.catalogMu.Lock()
	if s.cachedCatalog != nil && s.clock().Sub(s.cachedAt) < catalogCacheTTL {
		catalog, gen := *s.cachedCatalog, s.catalogGen
		s.catalogMu.Unlock()
		return catalog, gen, true
	}
	s.catalogMu.Unlock()

	stored, err := s.store.ListUpstreamCatalog(ctx)
	if err != nil || len(stored) == 0 {
		return Catalog{}, 0, false
	}
	catalog := NewCatalog(stored, s.clock())
	s.catalogMu.Lock()
	if s.catalogGen == 0 {
		s.catalogGen = 1
	}
	s.cachedCatalog, s.cachedAt = &catalog, s.clock()
	gen := s.catalogGen
	s.catalogMu.Unlock()
	return catalog, gen, true
}

// StoredCatalog is the snapshot the console's model picker reads: never the
// network, so the picker works offline and costs OpenRouter nothing. It reuses
// the in-memory snapshot while fresh so repeated price-book reads do not reload
// and re-decode the stored JSON rows on every request.
func (s *Service) StoredCatalog(ctx context.Context) ([]UpstreamModel, error) {
	if s == nil || s.store == nil {
		return nil, errors.New("pricing service is not initialized")
	}
	s.catalogMu.Lock()
	if s.cachedCatalog != nil && s.clock().Sub(s.cachedAt) < catalogCacheTTL {
		models := s.cachedCatalog.Models
		s.catalogMu.Unlock()
		return models, nil
	}
	s.catalogMu.Unlock()

	s.catalogStoreMu.Lock()
	defer s.catalogStoreMu.Unlock()
	s.catalogMu.Lock()
	if s.cachedCatalog != nil && s.clock().Sub(s.cachedAt) < catalogCacheTTL {
		models := s.cachedCatalog.Models
		s.catalogMu.Unlock()
		return models, nil
	}
	s.catalogMu.Unlock()

	stored, err := s.store.ListUpstreamCatalog(ctx)
	if err != nil {
		return nil, err
	}
	if len(stored) > 0 {
		catalog := NewCatalog(stored, s.clock())
		s.catalogMu.Lock()
		if s.catalogGen == 0 {
			s.catalogGen = 1
		}
		s.cachedCatalog, s.cachedAt = &catalog, s.clock()
		s.catalogMu.Unlock()
	}
	return stored, nil
}

// SyncOnce refreshes prices explicitly. All sync paths serialize here.
func (s *Service) SyncOnce(ctx context.Context) (SyncResult, error) { return s.syncOnce(ctx, true) }
func (s *Service) syncOnce(ctx context.Context, refreshPrices bool) (result SyncResult, err error) {
	if s == nil || s.store == nil {
		return result, errors.New("pricing service is not initialized")
	}
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	defer func() {
		if err != nil {
			s.recordFailure(ctx, err)
		}
	}()
	models, pruned, err := s.refreshModels(ctx)
	if err != nil {
		return result, err
	}
	observed, err := s.observedModels(ctx)
	if err != nil {
		return result, err
	}
	result.Pruned = pruned
	needCatalog := refreshPrices
	if !needCatalog {
		existing, err := s.store.ListModelPrices(ctx)
		if err != nil {
			return result, err
		}
		priced := make(map[string]struct{}, len(existing))
		for _, row := range existing {
			priced[row.Model] = struct{}{}
		}
		for model := range models {
			if _, ok := priced[model]; !ok {
				needCatalog = true
				break
			}
		}
		if !needCatalog {
			for model, obs := range observed {
				if obs.HasUnpriced {
					if _, ok := priced[model]; !ok {
						needCatalog = true
						break
					}
				}
			}
		}
	}
	var catalog Catalog
	var lookup endpointLookup
	if needCatalog {
		// The download happens outside the write lock: an operator edit must not
		// wait on the network.
		catalog, lookup, err = s.currentCatalog(ctx, refreshPrices, models, observed)
		if err != nil {
			return result, err
		}
	}
	// Prices and links are re-read under the write lock, so a link an operator set
	// while the catalog was downloading is honoured rather than overwritten.
	s.priceWrites.Lock()
	if needCatalog {
		// A save may have published endpoint enrichment after currentCatalog
		// returned but before this lock was acquired.
		s.catalogMu.Lock()
		if s.cachedCatalog != nil {
			catalog, lookup = *s.cachedCatalog, s.catalogLookup
		}
		s.catalogMu.Unlock()
	}
	result, err = s.reconcilePrices(ctx, models, observed, catalog, lookup, refreshPrices, pruned)
	s.priceWrites.Unlock()
	if err != nil {
		return result, err
	}
	// Local reconciliation cannot confirm recovery from a failed upstream refresh.
	if refreshPrices {
		now := s.clock().UnixMilli()
		state := SyncState{Source: SourceOpenRouter, LastSuccessAtMS: &now, LastMatched: result.Matched, LastUnmatched: result.Unmatched}
		err = s.store.SavePricingSyncState(ctx, state)
	}
	return result, err
}

func (s *Service) observedModels(ctx context.Context) (map[string]ObservedModel, error) {
	sinceMS := s.clock().Add(-ObservedPricingWindow).UnixMilli()
	return s.store.ListObservedPricingModels(ctx, sinceMS)
}

// reconcilePrices runs with priceWrites held.
func (s *Service) reconcilePrices(ctx context.Context, models map[string]string, observed map[string]ObservedModel, catalog Catalog, lookup endpointLookup, refreshPrices bool, pruned int64) (SyncResult, error) {
	checked := lookup.checked
	result := SyncResult{Pruned: pruned}
	existing, err := s.store.ListModelPrices(ctx)
	if err != nil {
		return result, err
	}
	links, err := s.store.ListModelLinks(ctx)
	if err != nil {
		return result, err
	}
	prices := make(map[string]ModelPrice, len(existing))
	for _, p := range existing {
		prices[p.Model] = p
	}
	effective := make(map[string]string, len(models)+len(observed))
	for model, target := range models {
		effective[model] = target
	}
	for model, obs := range observed {
		if _, inCatalog := effective[model]; inCatalog {
			continue
		}
		_, hasPrice := prices[model]
		if obs.HasUnpriced || (obs.HasRecentUsage && hasPrice) {
			effective[model] = model
		}
	}
	names := make([]string, 0, len(effective))
	for model := range effective {
		names = append(names, model)
	}
	sort.Strings(names)
	rows := make([]ModelPrice, 0, len(names))
	syncedAt := s.clock().UnixMilli()
	for _, model := range names {
		previous, hasPrice := prices[model]
		if hasPrice && (previous.Source == SourceManual || !refreshPrices) {
			result.Matched++
			continue
		}
		upstream, kind, found := resolveUpstream(catalog, model, effective[model], links[model])
		if !found {
			// A temporary omission upstream is not an instruction to erase a known rate.
			if hasPrice {
				result.Matched++
			} else {
				result.Unmatched++
			}
			continue
		}
		multiplier := 1.0
		if hasPrice && previous.PriceMultiplier > 0 {
			multiplier = previous.PriceMultiplier
		}
		// A verified rate survives the lookup that failed to confirm it: the endpoint
		// lookup, or the maker list prices a model without an endpoint depends on.
		if hasPrice && previous.Source == SourceOpenRouter &&
			strings.EqualFold(previous.UpstreamID, upstream.ID) &&
			previous.EndpointProvider != "" && s.rateSurvivesLookup(previous, upstream, checked, lookup) {
			upstream.PromptPricePer1M = previous.PromptPricePer1M
			upstream.CompletionPer1M = previous.CompletionPer1M
			upstream.CacheReadPer1M = previous.CacheReadPer1M
			upstream.CacheWritePer1M = previous.CacheWritePer1M
			upstream.Tiers = previous.Tiers
			upstream.EndpointProvider = previous.EndpointProvider
			upstream.EndpointTag = previous.EndpointTag
		}
		rows = append(rows, upstream.PriceFor(model, kind, multiplier, syncedAt))
		result.Matched++
	}
	if err := s.store.UpsertModelPrices(ctx, rows); err != nil {
		return result, err
	}
	result.Updated = int64(len(rows))
	return result, nil
}

// rateSurvivesLookup reports whether a saved rate must outrank what this sync could
// derive for the same upstream. A maker endpoint that answered now always wins, and
// an unanswered lookup keeps the rate it could not reconfirm. So does a saved list
// price when the list prices were unreachable: the stored snapshot may be older than
// the listing that rate came from, and a list price may raise a catalog rate but
// never lower one — including by falling back to an older download of itself.
func (s *Service) rateSurvivesLookup(previous ModelPrice, upstream UpstreamModel, checked map[string]bool, lookup endpointLookup) bool {
	if upstream.EndpointProvider != "" && upstream.EndpointTag != ListPriceTag {
		return false
	}
	if previous.EndpointTag == ListPriceTag && lookup.listPriceUnreached {
		return true
	}
	return upstream.EndpointProvider == "" && !checked[strings.ToLower(upstream.ID)]
}

// resolveUpstream applies an operator's link before any automatic match: a
// pinned model is followed even when the matcher would choose another.
func resolveUpstream(catalog Catalog, model, target, link string) (UpstreamModel, string, bool) {
	if len(catalog.Models) == 0 {
		return UpstreamModel{}, "", false
	}
	if link != "" {
		upstream, ok := catalog.Lookup(link)
		return upstream, MatchLinked, ok
	}
	if target == "" {
		return UpstreamModel{}, "", false
	}
	match, ok := catalog.MatchModel(target)
	return match.Model, match.Kind, ok
}

func (s *Service) recordFailure(ctx context.Context, syncErr error) {
	state, err := s.store.GetPricingSyncState(ctx, SourceOpenRouter)
	if err != nil && !errors.Is(err, sql.ErrNoRows) && !errors.Is(err, context.Canceled) {
		return
	}
	state.Source = SourceOpenRouter
	state.LastError = syncErr.Error()
	_ = s.store.SavePricingSyncState(ctx, state)
}

// ListPrices exposes the active price table: the current CPA catalog plus any
// execution model observed in recent traffic that has a stored price, each row
// carrying its derived mode.
func (s *Service) ListPrices(ctx context.Context) ([]ModelPrice, error) {
	rows, err := s.store.ListModelPrices(ctx)
	if err != nil {
		return nil, err
	}
	models, err := s.store.ListPricingModels(ctx)
	if err != nil {
		return nil, err
	}
	observed, err := s.observedModels(ctx)
	if err != nil {
		return nil, err
	}
	links, err := s.store.ListModelLinks(ctx)
	if err != nil {
		return nil, err
	}
	current := make([]ModelPrice, 0, len(rows))
	for _, p := range rows {
		_, inCatalog := models[p.Model]
		obs, isObserved := observed[p.Model]
		if inCatalog || (isObserved && (obs.HasRecentUsage || obs.HasUnpriced)) {
			_, linked := links[p.Model]
			p.Mode = DeriveMode(p.Source, linked)
			current = append(current, p)
		}
	}
	return current, nil
}

// ListStoredPrices returns every stored shared model price with its derived
// mode, including archived or historical models excluded from the active price
// book, so write revision checks cover edits to any priceable model.
func (s *Service) ListStoredPrices(ctx context.Context) ([]ModelPrice, error) {
	if s == nil || s.store == nil {
		return nil, errors.New("pricing service is not initialized")
	}
	rows, err := s.store.ListModelPrices(ctx)
	if err != nil {
		return nil, err
	}
	links, err := s.store.ListModelLinks(ctx)
	if err != nil {
		return nil, err
	}
	all := make([]ModelPrice, len(rows))
	for i, p := range rows {
		_, linked := links[p.Model]
		p.Mode = DeriveMode(p.Source, linked)
		all[i] = p
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Model < all[j].Model })
	return all, nil
}

// GetPrice returns the stored shared price for model (if any) regardless of
// whether the model is in the current static catalog or recent window, so
// opening the price editor from any retained request always shows its saved rate.
func (s *Service) GetPrice(ctx context.Context, model string) (ModelPrice, bool, error) {
	if s == nil || s.store == nil {
		return ModelPrice{}, false, errors.New("pricing service is not initialized")
	}
	model = strings.TrimSpace(model)
	if model == "" {
		return ModelPrice{}, false, nil
	}
	rows, err := s.ListStoredPrices(ctx)
	if err != nil {
		return ModelPrice{}, false, err
	}
	for _, p := range rows {
		if p.Model == model {
			return p, true, nil
		}
	}
	return ModelPrice{}, false, nil
}

// UsedUnpricedModels lists current CPA models without a price plus any execution
// model observed with unpriced complete-accounting requests in the recent window.
func (s *Service) UsedUnpricedModels(ctx context.Context, limit int) ([]string, error) {
	models, err := s.store.ListPricingModels(ctx)
	if err != nil {
		return nil, err
	}
	observed, err := s.observedModels(ctx)
	if err != nil {
		return nil, err
	}
	prices, err := s.store.ListModelPrices(ctx)
	if err != nil {
		return nil, err
	}
	priced := make(map[string]struct{}, len(prices))
	for _, row := range prices {
		priced[row.Model] = struct{}{}
	}
	seen := make(map[string]struct{}, len(models)+len(observed))
	result := make([]string, 0, len(models))
	for model := range models {
		if _, ok := priced[model]; ok {
			continue
		}
		seen[model] = struct{}{}
		result = append(result, model)
	}
	for model, obs := range observed {
		if !obs.HasUnpriced {
			continue
		}
		if _, ok := priced[model]; ok {
			continue
		}
		if _, ok := seen[model]; ok {
			continue
		}
		seen[model] = struct{}{}
		result = append(result, model)
	}
	sort.Strings(result)
	if limit > 0 && len(result) > limit {
		result = result[:limit]
	}
	return result, nil
}

// AutomaticMatch is what auto mode would price a model at, from the stored
// snapshot only; ok is false when nothing matches automatically.
func (s *Service) AutomaticMatch(ctx context.Context, model string) (Match, bool, error) {
	if s == nil || s.store == nil {
		return Match{}, false, errors.New("pricing service is not initialized")
	}
	models, err := s.store.ListPricingModels(ctx)
	if err != nil {
		return Match{}, false, err
	}
	target, ok := models[model]
	if !ok {
		target = model
	}
	if target == "" {
		return Match{}, false, nil
	}
	catalog, ok := s.localCatalog(ctx)
	if !ok {
		return Match{}, false, nil
	}
	match, found := catalog.MatchModel(target)
	return match, found, nil
}

// MatchMetadata resolves OpenRouter specification metadata for each requested
// identity from the local OpenRouter cache (memory or SQLite), never making an
// outbound HTTP request. Before the first OpenRouter sync completes, it returns
// an empty map so callers degrade cleanly.
func (s *Service) MatchMetadata(ctx context.Context, identities []string) map[string]UpstreamModel {
	result := make(map[string]UpstreamModel)
	if s == nil || s.store == nil || len(identities) == 0 {
		return result
	}
	catalog, ok := s.localCatalog(ctx)
	if !ok {
		return result
	}
	for _, raw := range identities {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if _, exists := result[raw]; exists {
			continue
		}
		if matched, found := catalog.MatchMetadata(trimmed); found {
			result[raw] = matched
		}
	}
	return result
}

// Suggestions offers the OpenRouter models a CPA model most resembles, from the
// stored snapshot only. A model that matches automatically needs no suggestion,
// so its first entry is the automatic match.
func (s *Service) Suggestions(ctx context.Context, model string, limit int) ([]UpstreamModel, error) {
	byModel, err := s.SuggestionsBatch(ctx, []string{model}, limit)
	if err != nil {
		return nil, err
	}
	return byModel[model], nil
}

// SuggestionsBatch resolves suggestions for a slice of CPA models in a single
// catalog/target read instead of reading pricing_model_catalog once per model.
func (s *Service) SuggestionsBatch(ctx context.Context, names []string, limit int) (map[string][]UpstreamModel, error) {
	if s == nil || s.store == nil {
		return nil, errors.New("pricing service is not initialized")
	}
	result := make(map[string][]UpstreamModel, len(names))
	if len(names) == 0 {
		return result, nil
	}
	models, err := s.store.ListPricingModels(ctx)
	if err != nil {
		return nil, err
	}
	catalog, ok := s.localCatalog(ctx)
	if !ok {
		return result, nil
	}
	for _, model := range names {
		target := models[model]
		if target == "" {
			target = model
		}
		var suggestions []UpstreamModel
		if match, matched := catalog.MatchModel(target); matched {
			suggestions = append(suggestions, match.Model)
		}
		for _, candidate := range catalog.Suggest(target, limit+1) {
			if len(suggestions) >= limit {
				break
			}
			if len(suggestions) > 0 && suggestions[0].ID == candidate.ID {
				continue
			}
			suggestions = append(suggestions, candidate)
		}
		result[model] = suggestions
	}
	return result, nil
}

// SyncStateView returns the durable sync state for the API; sql.ErrNoRows from
// the store means "never synced" and surfaces as zero values.
func (s *Service) SyncStateView(ctx context.Context) (SyncState, bool, error) {
	s.mu.Lock()
	cachedHours := s.autoSyncIntervalHours
	s.mu.Unlock()

	state, err := s.store.GetPricingSyncState(ctx, SourceOpenRouter)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			hours := cachedHours
			if hours <= 0 && cachedHours == 0 {
				hours = 24
			}
			return SyncState{Source: SourceOpenRouter, AutoSyncIntervalHours: hours}, false, nil
		}
		return SyncState{}, false, err
	}
	if state.AutoSyncIntervalHours <= 0 && cachedHours > 0 {
		state.AutoSyncIntervalHours = cachedHours
	}
	if state.AutoSyncIntervalHours > 0 && state.LastSuccessAtMS != nil {
		next := *state.LastSuccessAtMS + (state.AutoSyncIntervalHours * 3600 * 1000)
		state.NextSyncAtMS = &next
	}
	return state, true, nil
}

// SetModelMode applies one operator decision. Every mode change is a single
// write, so it mints exactly one price version: custom stores the operator's
// rates, linked pins an OpenRouter model and prices it now, auto drops any pin
// and prices from the automatic match. A switch that would leave the model
// without a price is refused instead.
func (s *Service) SetModelMode(ctx context.Context, change ModeChange) (ModelPrice, error) {
	return s.SetModelModeChecked(ctx, change, nil)
}

// SetModelModeChecked makes approval preconditions atomic with the write.
func (s *Service) SetModelModeChecked(ctx context.Context, change ModeChange, check func([]ModelPrice) error) (ModelPrice, error) {
	if s == nil || s.store == nil {
		return ModelPrice{}, errors.New("pricing service is not initialized")
	}
	change.Model = strings.TrimSpace(change.Model)
	change.Channel = strings.TrimSpace(change.Channel)
	change.UpstreamID = strings.TrimSpace(change.UpstreamID)
	patch, hasPatch := s.stageModeEndpoints(ctx, change, true)
	s.priceWrites.Lock()
	defer s.priceWrites.Unlock()
	if patch != nil {
		s.catalogMu.Lock()
		stale := patch.gen != s.catalogGen
		s.catalogMu.Unlock()
		if stale {
			patch, hasPatch = nil, false
		}
	}
	if check != nil {
		current, err := s.ListStoredPrices(ctx)
		if err != nil {
			return ModelPrice{}, err
		}
		if err := check(current); err != nil {
			return ModelPrice{}, err
		}
	}
	row, link, target, err := s.resolveModeChange(ctx, change, patch)
	if err != nil {
		return ModelPrice{}, err
	}
	if change.Channel != "" {
		if err := s.store.UpsertChannelModelPrice(ctx, row); err != nil {
			return ModelPrice{}, err
		}
		row.Mode = ModeCustom
		return row, nil
	}
	if err := s.store.ApplyModelPrice(ctx, row, link); err != nil {
		return ModelPrice{}, err
	}
	confirmedEmpty := hasPatch && !patch.updated && strings.EqualFold(row.UpstreamID, patch.key)
	if row.Source == SourceOpenRouter && row.UpstreamID != "" && (row.EndpointProvider != "" || confirmedEmpty) {
		if s.endpointWrites == nil {
			s.endpointWrites = make(map[string]endpointWrite)
		}
		s.endpointWriteSeq++
		s.endpointWrites[strings.ToLower(row.UpstreamID)] = endpointWrite{seq: s.endpointWriteSeq, model: endpointRatesFromPrice(row)}
	}
	if hasPatch && strings.EqualFold(row.UpstreamID, patch.key) {
		s.commitEndpointPatch(ctx, patch)
	}
	s.acknowledgeCandidate(ctx, change.Model, target, change.Mode, link)
	row.Mode = change.Mode
	return row, nil
}

// PreviewModeChange resolves a mode change without writing; a later save can
// observe newer endpoint rates.
func (s *Service) PreviewModeChange(ctx context.Context, change ModeChange) (ModelPrice, error) {
	if s == nil || s.store == nil {
		return ModelPrice{}, errors.New("pricing service is not initialized")
	}
	change.Model = strings.TrimSpace(change.Model)
	change.Channel = strings.TrimSpace(change.Channel)
	change.UpstreamID = strings.TrimSpace(change.UpstreamID)
	patch, _ := s.stageModeEndpoints(ctx, change, false)
	row, _, _, err := s.resolveModeChange(ctx, change, patch)
	row.Mode = change.Mode
	return row, err
}

// resolveModeChange turns a decision into the row to store, the pin to keep
// beside it and the catalog target the model resolves to.
func (s *Service) resolveModeChange(ctx context.Context, change ModeChange, patch *stagedEndpointPatch) (ModelPrice, string, string, error) {
	if change.Channel != "" {
		if change.Mode != ModeCustom {
			return ModelPrice{}, "", "", ErrInvalidMode
		}
		if err := s.validateChannelModel(ctx, change.Channel, change.Model); err != nil {
			return ModelPrice{}, "", "", err
		}
	}
	models, err := s.store.ListPricingModels(ctx)
	if err != nil {
		return ModelPrice{}, "", "", err
	}
	target, inCatalog := models[change.Model]
	if !inCatalog {
		observed, err := s.store.HasObservedModel(ctx, change.Model)
		if err != nil {
			return ModelPrice{}, "", "", err
		}
		if !observed {
			return ModelPrice{}, "", "", fmt.Errorf("%w: %q", ErrModelNotInCatalog, change.Model)
		}
		target = change.Model
	}
	multiplier := change.Multiplier
	if multiplier == 0 {
		multiplier = 1
	}
	var row ModelPrice
	link := ""
	switch change.Mode {
	case ModeCustom:
		row = change.Price
		row.Model = change.Model
		row.Channel = change.Channel
		row.Source = SourceManual
		row.SyncedAtMS = 0
		row.UpstreamID = strings.TrimSpace(row.UpstreamID)
		row.EndpointProvider = ""
		row.EndpointTag = ""
		row.MatchKind = ""
		row.PriceMultiplier = multiplier
		row.Tiers = CanonicalTiers(row.Tiers)
	case ModeLinked, ModeAuto:
		// Only the local snapshot: a write holds the lock here, and a link can only
		// name a model the picker showed from that same snapshot.
		catalog, gen, ok := s.localCatalogWithGen(ctx)
		if !ok {
			return ModelPrice{}, "", "", fmt.Errorf("%w: the price list has not been downloaded yet", ErrUpstreamNotFound)
		}
		var upstream UpstreamModel
		kind := MatchLinked
		if change.Mode == ModeLinked {
			upstream, ok = catalog.Lookup(change.UpstreamID)
			if !ok {
				return ModelPrice{}, "", "", fmt.Errorf("%w: %q", ErrUpstreamNotFound, change.UpstreamID)
			}
			link = upstream.ID
		} else {
			match, matched := catalog.MatchModel(target)
			if target == "" || !matched {
				return ModelPrice{}, "", "", fmt.Errorf("%w: %q", ErrNoAutomaticMatch, change.Model)
			}
			upstream, kind = match.Model, match.Kind
		}
		if patch != nil && patch.gen == gen && strings.EqualFold(upstream.ID, patch.key) {
			if patch.updated {
				upstream = patch.enriched
			} else if (patch.failed || patch.listPriceUnreached) && upstream.EndpointProvider == "" {
				// The maker's rate this model was priced by may be missing from the
				// catalog without being wrong: an endpoint lookup can fail, and after a
				// restart a maker list price lives only on the stored price row. Saving
				// anything — even just a multiplier — must not rewrite it back down to
				// the reseller floor the catalog happens to hold.
				if previous, found, err := s.verifiedRateFor(ctx, change.Model, upstream.ID); err != nil {
					return ModelPrice{}, "", "", err
				} else if found && (patch.failed || previous.EndpointTag == ListPriceTag) {
					upstream = withEndpointRates(upstream, endpointRatesFromPrice(previous))
				}
			}
		}
		row = upstream.PriceFor(change.Model, kind, multiplier, s.clock().UnixMilli())
	default:
		return ModelPrice{}, "", "", ErrInvalidMode
	}
	if err := row.ValidateWrite(); err != nil {
		return ModelPrice{}, "", "", fmt.Errorf("model %q: %w", change.Model, err)
	}
	return row, link, target, nil
}

// Candidate kinds: OpenRouter now prices the model by name, or only resembles it.
const (
	CandidateAutomatic = "automatic"
	CandidateSuggested = "suggested"
)

// Candidate is an OpenRouter model a custom or linked price could follow
// instead, offered because the operator has not seen it yet.
type Candidate struct {
	Model     UpstreamModel `json:"model"`
	Kind      string        `json:"kind"`
	MatchKind string        `json:"match_kind,omitempty"`
}

// candidateFor is what a model priced by the operator could follow now. A
// custom price is offered its automatic match, or failing that its closest
// suggestion; a linked price only an automatic match other than its pin, since
// the operator already chose among the suggestions. Auto rows have none.
func candidateFor(catalog Catalog, target, mode, link string) (Candidate, bool) {
	if target == "" || (mode != ModeCustom && mode != ModeLinked) {
		return Candidate{}, false
	}
	if match, ok := catalog.MatchModel(target); ok {
		if mode == ModeLinked && match.Model.ID == link {
			return Candidate{}, false
		}
		return Candidate{Model: match.Model, Kind: CandidateAutomatic, MatchKind: match.Kind}, true
	}
	if mode == ModeCustom {
		if suggested := catalog.Suggest(target, 1); len(suggested) > 0 {
			return Candidate{Model: suggested[0], Kind: CandidateSuggested}, true
		}
	}
	return Candidate{}, false
}

// UnverifiedPins reports the linked prices that rest on name resemblance alone:
// no configured name of the model resolves in the catalog, yet the pin's slug is
// close enough that a similarity rank would have offered it. Such a link is how
// a lookalike becomes a model's price source unnoticed, because nothing in the
// catalog confirms it. A pin automatic matching does find is reported through
// Candidates instead, together with the model it now matches, and a pin on a name
// this model shares nothing with stays the operator's own choice.
func (s *Service) UnverifiedPins(ctx context.Context, prices []ModelPrice) (map[string]bool, error) {
	if s == nil || s.store == nil {
		return nil, errors.New("pricing service is not initialized")
	}
	result := map[string]bool{}
	linked := make([]ModelPrice, 0, len(prices))
	for _, price := range prices {
		if price.Mode == ModeLinked {
			linked = append(linked, price)
		}
	}
	if len(linked) == 0 {
		return result, nil
	}
	catalog, ok := s.localCatalog(ctx)
	if !ok {
		return result, nil
	}
	models, err := s.store.ListPricingModels(ctx)
	if err != nil {
		return nil, err
	}
	for _, price := range linked {
		target, inCatalog := models[price.Model]
		if !inCatalog {
			target = price.Model
		}
		if _, matched := catalog.MatchModel(target); !matched && resemblesName(target, price.UpstreamID) {
			result[price.Model] = true
		}
	}
	return result, nil
}

// verifiedRateFor returns the price row already priced from a verified maker rate
// for this model, when its upstream is still the same. Such a rate is stored on the
// price row and nowhere else, so this is what keeps it across a restart that happens
// while the maker's own data is unreachable.
func (s *Service) verifiedRateFor(ctx context.Context, model, upstreamID string) (ModelPrice, bool, error) {
	previous, err := s.store.ListModelPrices(ctx)
	if err != nil {
		return ModelPrice{}, false, err
	}
	for _, price := range previous {
		if price.Model != model || price.Source != SourceOpenRouter || price.EndpointProvider == "" {
			continue
		}
		if strings.EqualFold(price.UpstreamID, upstreamID) {
			return price, true, nil
		}
	}
	return ModelPrice{}, false, nil
}

// acknowledgeCandidate records the candidate an operator decided against by
// choosing their own price, so only a later, different one is offered. It is
// bookkeeping beside the price write: a failure only means the current
// candidate is offered once more, so it is logged rather than failing the save.
func (s *Service) acknowledgeCandidate(ctx context.Context, model, target, mode, link string) {
	seen := ""
	if catalog, ok := s.localCatalog(ctx); ok {
		if candidate, found := candidateFor(catalog, target, mode, link); found {
			seen = candidate.Model.ID
		}
	}
	if err := s.store.SaveMatchReview(ctx, model, seen); err != nil {
		s.logger.Warn("pricing match review not recorded", "model", model, "error", err)
	}
}

// Candidates lists, for every custom or linked price in the current catalog,
// an OpenRouter model it could follow that its operator has not seen yet - such
// as a model OpenRouter started listing after a custom price was set. Read
// from the stored snapshot only. Candidates are advisory: callers degrade to
// none on an error instead of failing the read they decorate.
func (s *Service) Candidates(ctx context.Context, prices []ModelPrice) (map[string]Candidate, error) {
	if s == nil || s.store == nil {
		return nil, errors.New("pricing service is not initialized")
	}
	result := map[string]Candidate{}
	catalog, ok := s.localCatalog(ctx)
	if !ok {
		return result, nil
	}
	models, err := s.store.ListPricingModels(ctx)
	if err != nil {
		return nil, err
	}
	links, err := s.store.ListModelLinks(ctx)
	if err != nil {
		return nil, err
	}
	reviews, err := s.store.ListMatchReviews(ctx)
	if err != nil {
		return nil, err
	}
	for _, price := range prices {
		target, inCatalog := models[price.Model]
		if !inCatalog {
			target = price.Model
		}
		candidate, found := candidateFor(catalog, target, price.Mode, links[price.Model])
		if found && reviews[price.Model] != candidate.Model.ID {
			result[price.Model] = candidate
		}
	}
	return result, nil
}

// DismissCandidate records that the operator saw a candidate and kept their
// own price; a different candidate appearing later is offered again.
func (s *Service) DismissCandidate(ctx context.Context, model, upstreamID string) error {
	if s == nil || s.store == nil {
		return errors.New("pricing service is not initialized")
	}
	model = strings.TrimSpace(model)
	upstreamID = strings.TrimSpace(upstreamID)
	if model == "" || upstreamID == "" {
		return ErrInvalidReview
	}
	return s.store.SaveMatchReview(ctx, model, upstreamID)
}

// DeletePrice retires one price and its pin; the next sync may recreate an
// automatic price when OpenRouter still matches the model.
func (s *Service) DeletePrice(ctx context.Context, model string) (bool, error) {
	return s.DeletePriceChecked(ctx, model, nil)
}

// DeletePriceChecked shares the write lock with normal edits and background sync.
func (s *Service) DeletePriceChecked(ctx context.Context, model string, check func([]ModelPrice) error) (bool, error) {
	if s == nil || s.store == nil {
		return false, errors.New("pricing service is not initialized")
	}
	s.priceWrites.Lock()
	defer s.priceWrites.Unlock()
	if check != nil {
		current, err := s.ListStoredPrices(ctx)
		if err != nil {
			return false, err
		}
		if err := check(current); err != nil {
			return false, err
		}
	}
	deleted, err := s.store.DeleteModelPrice(ctx, model)
	if err == nil && deleted {
		s.NotifyModelsChanged()
	}
	return deleted, err
}

// ListChannels returns every channel multiplier.
func (s *Service) ListChannels(ctx context.Context) ([]ChannelMultiplier, error) {
	if s == nil || s.store == nil {
		return nil, errors.New("pricing service is not initialized")
	}
	return s.store.ListChannelMultipliers(ctx)
}

// SetChannel stores one channel multiplier; it governs requests stamped from
// now on and never reprices recorded ones.
func (s *Service) SetChannel(ctx context.Context, channel ChannelMultiplier) (ChannelMultiplier, error) {
	return s.SetChannelChecked(ctx, channel, nil)
}

// SetChannelChecked makes approval preconditions atomic with the write.
func (s *Service) SetChannelChecked(ctx context.Context, channel ChannelMultiplier, check func([]ChannelMultiplier) error) (ChannelMultiplier, error) {
	if s == nil || s.store == nil {
		return ChannelMultiplier{}, errors.New("pricing service is not initialized")
	}
	if err := channel.Validate(); err != nil {
		return ChannelMultiplier{}, err
	}
	s.priceWrites.Lock()
	defer s.priceWrites.Unlock()
	if err := s.checkChannels(ctx, check); err != nil {
		return ChannelMultiplier{}, err
	}
	if err := s.store.UpsertChannelMultiplier(ctx, channel); err != nil {
		return ChannelMultiplier{}, err
	}
	return channel, nil
}

// DeleteChannel returns a channel to 1x for requests stamped from now on.
func (s *Service) DeleteChannel(ctx context.Context, channel string) (bool, error) {
	return s.DeleteChannelChecked(ctx, channel, nil)
}

// DeleteChannelChecked shares the write lock and the approval precondition.
func (s *Service) DeleteChannelChecked(ctx context.Context, channel string, check func([]ChannelMultiplier) error) (bool, error) {
	if s == nil || s.store == nil {
		return false, errors.New("pricing service is not initialized")
	}
	s.priceWrites.Lock()
	defer s.priceWrites.Unlock()
	if err := s.checkChannels(ctx, check); err != nil {
		return false, err
	}
	return s.store.DeleteChannelMultiplier(ctx, strings.TrimSpace(channel))
}

func (s *Service) checkChannels(ctx context.Context, check func([]ChannelMultiplier) error) error {
	if check == nil {
		return nil
	}
	current, err := s.store.ListChannelMultipliers(ctx)
	if err != nil {
		return err
	}
	return check(current)
}
