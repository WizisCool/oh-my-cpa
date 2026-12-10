package ranking

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	appcrypto "github.com/oh-my-cpa/oh-my-cpa/internal/crypto"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
	"github.com/oh-my-cpa/oh-my-cpa/internal/security"
)

var (
	ErrServiceURLMismatch     = errors.New("local ranking binding belongs to a different service URL")
	ErrCPAServerIDUnavailable = errors.New("CPA server_id is unavailable; CPA v8.1.0+ with a valid server.server-id is required")
	ErrServerIDMismatch       = errors.New("CPA server_id changed since registration")
	ErrNoPendingRegistration  = errors.New("no pending ranking registration")
	ErrNotJoined              = errors.New("ranking participation is not active")
	ErrInvalidAvatar          = errors.New("selected avatar does not exist in ranking catalog")
	ErrInvalidParameter       = errors.New("invalid ranking parameter")
	ErrUsageIngestDisabled    = errors.New("usage ingestion is disabled; enable usage collection before reporting to ranking")
	ErrResetWhileActive       = errors.New("pause or withdraw from ranking before resetting local binding")
)

const (
	defaultSyncInterval     = 2 * time.Minute
	defaultStartupSyncDelay = 15 * time.Second
	defaultLeaderboardTTL   = 30 * time.Second
	defaultAvatarCatalogTTL = 15 * time.Minute
	defaultServerIDCacheTTL = 2 * time.Minute
	defaultDaySummaryTTL    = 15 * time.Second
	registrationRequestTTL  = 10 * time.Minute
	maxSyncBackoff          = 30 * time.Minute
	baseSyncBackoff         = 30 * time.Second
	futureDayRetryDelay     = 30 * time.Second
	manualSyncMinCooldown   = 5 * time.Second

	// A view of an existing binding while this process points at another service.
	// It is not persisted; restoring the original endpoint restores the binding.
	stateServiceURLMismatch = "service_url_mismatch"
)

// ServerIDResolver reads the live CPA deployment UUID. Returning ("", nil)
// means the gateway is reachable but does not publish server-id (e.g. < v8.1.0).
// Returning a non-nil error means the gateway could not be reached right now.
type ServerIDResolver func(ctx context.Context) (string, error)

// IngestActiveReader reports whether OMC's usage capture pipeline is enabled.
type IngestActiveReader func() bool

// Options configures Service.
type Options struct {
	Repo            *repository.Repository
	Cipher          *appcrypto.Cipher
	Transport       http.RoundTripper
	Logger          *slog.Logger
	InstanceID      string
	ServiceURL      string
	ResolveServerID ServerIDResolver
	IsIngestActive  IngestActiveReader
	SyncInterval    time.Duration
	StartupDelay    time.Duration
	HTTPTimeout     time.Duration
	Now             func() time.Time
}

// Service owns CPA Usage Ranking state, OAuth registration, background UTC daily
// reporting, and cached backend proxying of public leaderboards and avatars.
type Service struct {
	repo            *repository.Repository
	cipher          *appcrypto.Cipher
	client          *Client
	logger          *slog.Logger
	instanceID      string
	serviceURL      string
	resolveServerID ServerIDResolver
	isIngestActive  IngestActiveReader
	syncInterval    time.Duration
	startupDelay    time.Duration
	nowFn           func() time.Time

	// opMu serializes all state mutations and sync passes so manual actions and
	// background ticks never race on credentials, revisions, or PUT requests.
	opMu sync.Mutex
	// unsavedConflictHolds retains any 409 revision_conflict hold whose SQLite write
	// failed, ensuring later passes retry persisting the hold before ever resending.
	unsavedConflictHolds map[string]repository.RankingDayState

	wakeCh chan struct{}

	cacheMu          sync.RWMutex
	leaderboardCache map[string]cachedLeaderboard
	// leaderboardSeq numbers leaderboard revalidations in the order they start; a revalidation
	// numbered at or below leaderboardFloor began before the cache was last cleared.
	leaderboardSeq   atomic.Uint64
	leaderboardFloor uint64
	// leaderboardGen separates singleflight groups across cache invalidations so a GET started
	// after Withdraw/Reset never joins an in-flight upstream read that predated the mutation.
	leaderboardGen   atomic.Uint64
	catalogCache     map[string]cachedCatalog
	avatarCacheMu    sync.Mutex
	avatarImageCache *avatarLRUCache
	daySummaryCache  map[string]cachedDaySummary

	leaderboardFlights inflightGroup[*LeaderboardSnapshot]
	catalogFlights     inflightGroup[cachedCatalog]
	avatarFlights      inflightGroup[AvatarImage]

	serverIDMu      sync.Mutex
	cachedServerID  string
	serverIDChecked time.Time
}

type cachedLeaderboard struct {
	snapshot  *LeaderboardSnapshot
	fetchedAt time.Time
	// seq is the revalidation that published this snapshot. Overlapping revalidations can answer
	// out of order; a later-started publication wins, while a 304 renews only its own snapshot.
	seq uint64
}

type cachedCatalog struct {
	catalog   AvatarCatalog
	pathsByID map[int64]string
	fetchedAt time.Time
}

type cachedDaySummary struct {
	source            string
	pendingInboxCount int64
	hasIngestGap      bool
	requests          int64
	tokens            int64
	models            int64
	fetchedAt         time.Time
}

// PendingOAuthStatus describes an in-flight GitHub registration transaction.
type PendingOAuthStatus struct {
	AuthorizeURL string `json:"authorize_url"`
	StartedAtMS  *int64 `json:"started_at_ms,omitempty"`
	ExpiresAtMS  *int64 `json:"expires_at_ms,omitempty"`
	IsExpired    bool   `json:"is_expired"`
}

// DaySyncStatus combines persisted sync state with live local usage totals.
type DaySyncStatus struct {
	UTCDay                 string `json:"utc_day"`
	Status                 string `json:"status"`
	CommittedRevision      int64  `json:"committed_revision"`
	CommittedRequests      int64  `json:"committed_requests"`
	CommittedTokens        int64  `json:"committed_tokens"`
	CommittedModels        int64  `json:"committed_models"`
	CommittedAtMS          *int64 `json:"committed_at_ms,omitempty"`
	HasPending             bool   `json:"has_pending"`
	PendingRevision        *int64 `json:"pending_revision,omitempty"`
	RemoteConflictRevision *int64 `json:"remote_conflict_revision,omitempty"`
	LocalRequests          int64  `json:"local_requests"`
	LocalTokens            int64  `json:"local_tokens"`
	LocalModels            int64  `json:"local_models"`
	LocalSource            string `json:"local_source"`
	PendingInboxCount      int64  `json:"pending_inbox_count"`
	HasIngestGap           bool   `json:"has_ingest_gap"`
	LastAttemptAtMS        *int64 `json:"last_attempt_at_ms,omitempty"`
	NextRetryAtMS          *int64 `json:"next_retry_at_ms,omitempty"`
	ConsecutiveFailures    int    `json:"consecutive_failures"`
	LastErrorCode          string `json:"last_error_code,omitempty"`
	LastErrorMessage       string `json:"last_error_message,omitempty"`
}

// Status is the full safe status snapshot returned to the console.
type Status struct {
	ServiceURL         string              `json:"service_url"`
	IsDefaultService   bool                `json:"is_default_service"`
	ParticipationState string              `json:"participation_state"`
	ReportingEnabled   bool                `json:"reporting_enabled"`
	HasCredential      bool                `json:"has_credential"`
	ClientID           string              `json:"client_id,omitempty"`
	DisplayName        string              `json:"display_name,omitempty"`
	AvatarID           string              `json:"avatar_id,omitempty"`
	AvatarURL          string              `json:"avatar_url,omitempty"`
	BoundServerID      string              `json:"bound_server_id,omitempty"`
	CPAServerID        string              `json:"cpa_server_id,omitempty"`
	CPAServerIDChecked bool                `json:"cpa_server_id_checked"`
	ServerIDMatched    bool                `json:"server_id_matched"`
	UsageIngestActive  bool                `json:"usage_ingest_active"`
	PendingOAuth       *PendingOAuthStatus `json:"pending_oauth,omitempty"`
	LastSyncAtMS       *int64              `json:"last_sync_at_ms,omitempty"`
	LastErrorCode      string              `json:"last_error_code,omitempty"`
	LastErrorMessage   string              `json:"last_error_message,omitempty"`
	LastErrorAtMS      *int64              `json:"last_error_at_ms,omitempty"`
	Today              DaySyncStatus       `json:"today"`
	Yesterday          DaySyncStatus       `json:"yesterday"`
	ConfigRevision     int64               `json:"config_revision"`
	IsDemo             bool                `json:"is_demo,omitempty"`
}

// PreviewSnapshot is the transparency preview showing the exact anonymized
// payload OMC builds for a UTC day.
type PreviewSnapshot struct {
	UTCDay            string       `json:"utc_day"`
	SchemaVersion     int          `json:"schema_version"`
	ReportingClient   string       `json:"reporting_client"`
	Source            string       `json:"source"`
	IsDetailRetained  bool         `json:"is_detail_retained"`
	PendingInboxCount int64        `json:"pending_inbox_count"`
	HasIngestGap      bool         `json:"has_ingest_gap"`
	TotalRequests     int64        `json:"total_requests"`
	TotalTokens       int64        `json:"total_tokens"`
	ModelCount        int64        `json:"model_count"`
	DroppedModels     int          `json:"dropped_models,omitempty"`
	Items             []ReportItem `json:"items"`
}

// CompleteRegistrationOutcome reports the result of polling register/complete.
type CompleteRegistrationOutcome struct {
	Outcome           string `json:"outcome"` // pending | completed | denied | expired | disabled | withdrawn | closed | seat_limit | error
	Created           bool   `json:"created,omitempty"`
	RetryAfterSeconds int    `json:"retry_after_seconds,omitempty"`
	ErrorCode         string `json:"error_code,omitempty"`
	ErrorMessage      string `json:"error_message,omitempty"`
	Status            Status `json:"status"`
}

// SyncOptions controls manual or scheduled sync passes.
type SyncOptions struct {
	Manual                bool
	ForceConflictOverride bool
	TargetDay             string // optional "today" | "yesterday" | YYYY-MM-DD
}

// SyncResult summarizes one sync pass across UTC yesterday and today.
type SyncResult struct {
	SyncedDays  []string `json:"synced_days"`
	SkippedDays []string `json:"skipped_days"`
	FailedDays  []string `json:"failed_days"`
	Status      Status   `json:"status"`
}

// UpdateSettingsInput carries operator configuration changes.
type UpdateSettingsInput struct {
	ReportingEnabled *bool
	ConfigRevision   *int64
}

func NewService(opts Options) (*Service, error) {
	if opts.Repo == nil {
		return nil, errors.New("ranking service requires repository")
	}
	serviceURL, err := ValidateAndNormalizeServiceURL(opts.ServiceURL)
	if err != nil {
		return nil, err
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if strings.TrimSpace(opts.InstanceID) == "" {
		opts.InstanceID = "default"
	}
	if opts.SyncInterval <= 0 {
		opts.SyncInterval = defaultSyncInterval
	}
	if opts.StartupDelay < 0 {
		opts.StartupDelay = 0
	} else if opts.StartupDelay == 0 {
		opts.StartupDelay = defaultStartupSyncDelay
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &Service{
		repo:                 opts.Repo,
		cipher:               opts.Cipher,
		client:               NewClient(opts.Transport, opts.HTTPTimeout),
		logger:               opts.Logger,
		instanceID:           opts.InstanceID,
		serviceURL:           serviceURL,
		resolveServerID:      opts.ResolveServerID,
		isIngestActive:       opts.IsIngestActive,
		syncInterval:         opts.SyncInterval,
		startupDelay:         opts.StartupDelay,
		nowFn:                nowFn,
		wakeCh:               make(chan struct{}, 1),
		unsavedConflictHolds: make(map[string]repository.RankingDayState),
		leaderboardCache:     make(map[string]cachedLeaderboard),
		catalogCache:         make(map[string]cachedCatalog),
		avatarImageCache:     newAvatarLRUCache(maxAvatarCacheEntries, maxAvatarCacheBytes),
		daySummaryCache:      make(map[string]cachedDaySummary),
	}, nil
}

// Wake nudges the background reporting loop immediately without blocking.
func (s *Service) Wake() {
	if s == nil {
		return
	}
	select {
	case s.wakeCh <- struct{}{}:
	default:
	}
}

// Run executes the independent background reporting loop until ctx is canceled.
// Any ranking service failure is contained locally and never aborts Run.
func (s *Service) Run(ctx context.Context) error {
	if s == nil {
		return nil
	}
	if s.startupDelay > 0 {
		timer := time.NewTimer(s.startupDelay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-s.wakeCh:
			timer.Stop()
		case <-timer.C:
		}
	}
	ticker := time.NewTicker(s.syncInterval)
	defer ticker.Stop()

	for {
		if ctx.Err() != nil {
			return nil
		}
		if _, err := s.SyncNow(ctx, SyncOptions{Manual: false}); err != nil && !errors.Is(err, context.Canceled) {
			s.logger.Debug("background ranking sync cycle finished with notice", "error", err.Error())
		}
		select {
		case <-ctx.Done():
			return nil
		case <-s.wakeCh:
		case <-ticker.C:
		}
	}
}

func (s *Service) hasDifferentBinding(cfg repository.RankingConfig) bool {
	return cfg.ServiceURL != s.serviceURL && (cfg.HasCredential || cfg.ClientID != "" || cfg.PendingRequestID != "")
}

func (s *Service) readConfig(ctx context.Context) (repository.RankingConfig, error) {
	cfg, err := s.repo.GetRankingConfig(ctx)
	if err != nil {
		return repository.RankingConfig{}, err
	}
	if s.hasDifferentBinding(cfg) {
		revision := cfg.ConfigRevision
		cfg = repository.DefaultRankingConfig()
		cfg.ConfigRevision = revision
		cfg.ParticipationState = stateServiceURLMismatch
	}
	cfg.ServiceURL = s.serviceURL
	return cfg, nil
}

func (s *Service) readWritableConfig(ctx context.Context) (repository.RankingConfig, error) {
	cfg, err := s.readConfig(ctx)
	if err == nil && cfg.ParticipationState == stateServiceURLMismatch {
		return repository.RankingConfig{}, ErrServiceURLMismatch
	}
	return cfg, err
}

// GetStatus returns the safe status view of ranking participation and sync state.
func (s *Service) GetStatus(ctx context.Context) (Status, error) {
	cfg, err := s.readConfig(ctx)
	if err != nil {
		return Status{}, err
	}
	cpaServerID, checked := s.liveServerID(ctx, false)
	return s.buildStatus(ctx, cfg, cpaServerID, checked)
}

// PreviewDay returns the exact anonymized UTC daily snapshot OMC would report.
func (s *Service) PreviewDay(ctx context.Context, daySelector string) (PreviewSnapshot, error) {
	utcDay, err := s.resolveUTCDaySelector(daySelector)
	if err != nil {
		return PreviewSnapshot{}, err
	}
	snap, err := s.repo.ReadRankingDailySnapshot(ctx, s.instanceID, utcDay)
	if err != nil {
		return PreviewSnapshot{}, err
	}
	built, err := BuildDailyReport(snap.Models, 1)
	if err != nil {
		return PreviewSnapshot{}, err
	}
	items := built.Payload.Items
	if items == nil {
		items = []ReportItem{}
	}
	return PreviewSnapshot{
		UTCDay:            utcDay,
		SchemaVersion:     SchemaVersion,
		ReportingClient:   built.Payload.ReportingClient,
		Source:            snap.Source,
		IsDetailRetained:  snap.IsDetailRetained,
		PendingInboxCount: snap.PendingInboxCount,
		HasIngestGap:      snap.HasIngestGap,
		TotalRequests:     built.TotalRequests,
		TotalTokens:       built.TotalTokens,
		ModelCount:        built.ModelCount,
		DroppedModels:     built.DroppedModels,
		Items:             items,
	}, nil
}

func (s *Service) readLeaderboardClientID(ctx context.Context) (string, error) {
	binding, err := s.repo.GetRankingBinding(ctx)
	if err != nil {
		return "", err
	}
	if binding.ServiceURL != s.serviceURL && (binding.HasCredential || binding.ClientID != "" || binding.HasPending) {
		return "", nil
	}
	return binding.ClientID, nil
}

// GetLeaderboard proxies and caches GET /v1/leaderboards/{board}/{period} from
// the configured ranking service.
func (s *Service) GetLeaderboard(ctx context.Context, board, period string, forceRefresh bool) (LeaderboardResponse, string, error) {
	snap, clientID, err := s.GetLeaderboardSnapshot(ctx, board, period, forceRefresh)
	if err != nil {
		return LeaderboardResponse{}, clientID, err
	}
	return cloneLeaderboard(snap.Data), clientID, nil
}

// GetLeaderboardSnapshot returns the cached immutable leaderboard snapshot without
// copying entries on cache hits, together with the deployment's bound client_id.
// Callers must treat the returned snapshot and its slices as read-only.
func (s *Service) GetLeaderboardSnapshot(ctx context.Context, board, period string, forceRefresh bool) (*LeaderboardSnapshot, string, error) {
	board = strings.ToLower(strings.TrimSpace(board))
	period = strings.ToLower(strings.TrimSpace(period))
	if !IsValidBoard(board) || !IsValidPeriod(period) {
		return nil, "", ErrInvalidParameter
	}
	clientID, err := s.readLeaderboardClientID(ctx)
	if err != nil {
		return nil, "", err
	}
	cacheKey := s.serviceURL + "|" + board + "|" + period
	now := s.nowFn()

	s.cacheMu.RLock()
	cached, hasCached := s.leaderboardCache[cacheKey]
	// Every period cuts at a UTC midnight, so a copy fetched before the latest one may hold the
	// previous period's standings however young it is.
	isFresh := hasCached && now.Sub(cached.fetchedAt) < defaultLeaderboardTTL && !cached.fetchedAt.Before(utcDayStart(now))
	if !forceRefresh && isFresh {
		s.cacheMu.RUnlock()
		return cached.snapshot, clientID, nil
	}
	s.cacheMu.RUnlock()

	if forceRefresh {
		snap, fetchErr := s.fetchLeaderboardSnapshot(ctx, cacheKey, board, period)
		if fetchErr != nil {
			return nil, clientID, fetchErr
		}
		return snap, clientID, nil
	}

	// Deduplicate concurrent non-forced cache-miss/stale refreshes for the same board+period
	// within the same invalidation generation. Use a detached timeout context so one waiter
	// cancelling never aborts sibling waiters.
	flightKey := cacheKey + "#" + strconv.FormatUint(s.leaderboardGen.Load(), 10)
	snap, err := s.leaderboardFlights.Do(ctx, flightKey, func() (*LeaderboardSnapshot, error) {
		// Re-check cache inside singleflight in case another fetch just populated it.
		checkNow := s.nowFn()
		s.cacheMu.RLock()
		cur, ok := s.leaderboardCache[cacheKey]
		curFresh := ok && checkNow.Sub(cur.fetchedAt) < defaultLeaderboardTTL && !cur.fetchedAt.Before(utcDayStart(checkNow))
		s.cacheMu.RUnlock()
		if curFresh {
			return cur.snapshot, nil
		}
		fetchCtx, cancel := context.WithTimeout(context.Background(), s.client.timeout+5*time.Second)
		defer cancel()
		return s.fetchLeaderboardSnapshot(fetchCtx, cacheKey, board, period)
	})
	if err != nil {
		return nil, clientID, err
	}
	return snap, clientID, nil
}

func (s *Service) fetchLeaderboardSnapshot(ctx context.Context, cacheKey, board, period string) (*LeaderboardSnapshot, error) {
	now := s.nowFn()
	s.cacheMu.RLock()
	cached, hasCached := s.leaderboardCache[cacheKey]
	seq := s.leaderboardSeq.Add(1)
	s.cacheMu.RUnlock()

	ifNoneMatch := ""
	if hasCached {
		ifNoneMatch = cached.snapshot.Data.ETag
	}
	resp, err := s.client.GetLeaderboard(ctx, s.serviceURL, board, period, ifNoneMatch)
	if err != nil {
		return nil, err
	}
	if resp.NotModified {
		// A 304 confirms a copy this service holds; without one it carries no standings to keep.
		if !hasCached {
			return nil, fmt.Errorf("%w: not modified without a cached leaderboard", ErrUpstreamProtocol)
		}
		s.cacheMu.Lock()
		defer s.cacheMu.Unlock()
		current, ok := s.leaderboardCache[cacheKey]
		if !ok {
			return cached.snapshot, nil
		}
		// The 304 vouches only for the copy it was asked about; keep its publication seq so a
		// concurrent 200 carrying a newer snapshot can still supersede it.
		if current.seq == cached.seq && now.After(current.fetchedAt) {
			current.fetchedAt = now
			s.leaderboardCache[cacheKey] = current
		}
		return current.snapshot, nil
	}
	snap := newLeaderboardSnapshot(resp)
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	if current, ok := s.leaderboardCache[cacheKey]; ok && current.seq > seq {
		return current.snapshot, nil
	}
	if seq <= s.leaderboardFloor {
		return snap, nil
	}
	s.leaderboardCache[cacheKey] = cachedLeaderboard{snapshot: snap, fetchedAt: now, seq: seq}
	return snap, nil
}

// GetAvatarCatalog fetches and caches the configured ranking service's avatar catalog.
func (s *Service) GetAvatarCatalog(ctx context.Context, forceRefresh bool) (AvatarCatalog, error) {
	entry, err := s.getCachedAvatarCatalog(ctx, forceRefresh)
	if err != nil {
		return AvatarCatalog{}, err
	}
	return entry.catalog, nil
}

func (s *Service) getCachedAvatarCatalog(ctx context.Context, forceRefresh bool) (cachedCatalog, error) {
	serviceURL := s.serviceURL
	now := s.nowFn()
	s.cacheMu.RLock()
	cached, ok := s.catalogCache[serviceURL]
	s.cacheMu.RUnlock()
	if ok && !forceRefresh && now.Sub(cached.fetchedAt) < defaultAvatarCatalogTTL {
		return cached, nil
	}
	if forceRefresh {
		return s.fetchAvatarCatalog(ctx, serviceURL)
	}
	return s.catalogFlights.Do(ctx, serviceURL, func() (cachedCatalog, error) {
		return s.fetchAvatarCatalog(context.Background(), serviceURL)
	})
}

func (s *Service) fetchAvatarCatalog(ctx context.Context, serviceURL string) (cachedCatalog, error) {
	now := s.nowFn()
	fetchCtx, cancel := context.WithTimeout(ctx, s.client.timeout+5*time.Second)
	defer cancel()
	catalog, err := s.client.GetAvatarCatalog(fetchCtx, serviceURL)
	if err != nil {
		return cachedCatalog{}, err
	}
	pathsByID := make(map[int64]string, len(catalog.Avatars))
	for _, item := range catalog.Avatars {
		pathsByID[item.AvatarID] = item.Path
	}
	entry := cachedCatalog{catalog: catalog, pathsByID: pathsByID, fetchedAt: now}
	s.cacheMu.Lock()
	s.catalogCache[serviceURL] = entry
	s.cacheMu.Unlock()
	return entry, nil
}

// GetAvatarImage fetches and caches one avatar binary by numeric ID.
func (s *Service) GetAvatarImage(ctx context.Context, avatarIDRaw string) (AvatarImage, error) {
	avatarID, ok := parsePositiveInt64(avatarIDRaw)
	if !ok {
		return AvatarImage{}, ErrInvalidParameter
	}
	catalogEntry, err := s.getCachedAvatarCatalog(ctx, false)
	if err != nil {
		return AvatarImage{}, err
	}
	relPath := catalogEntry.pathsByID[avatarID]
	if relPath == "" {
		return AvatarImage{}, ErrInvalidAvatar
	}
	// Keyed by the catalog's path as well as the ID, so a catalog that redraws an avatar is
	// fetched afresh rather than served the old image.
	imgKey := s.serviceURL + "|" + strconv.FormatInt(avatarID, 10) + "|" + relPath
	s.avatarCacheMu.Lock()
	if img, found := s.avatarImageCache.Get(imgKey); found {
		s.avatarCacheMu.Unlock()
		return img, nil
	}
	s.avatarCacheMu.Unlock()

	return s.avatarFlights.Do(ctx, imgKey, func() (AvatarImage, error) {
		s.avatarCacheMu.Lock()
		if img, found := s.avatarImageCache.Get(imgKey); found {
			s.avatarCacheMu.Unlock()
			return img, nil
		}
		s.avatarCacheMu.Unlock()

		fetchCtx, cancel := context.WithTimeout(context.Background(), s.client.timeout+5*time.Second)
		defer cancel()
		img, fetchErr := s.client.GetAvatarImage(fetchCtx, s.serviceURL, relPath)
		if fetchErr != nil {
			return AvatarImage{}, fetchErr
		}
		s.avatarCacheMu.Lock()
		s.avatarImageCache.Set(imgKey, img)
		s.avatarCacheMu.Unlock()
		return img, nil
	})
}

// GetGitHubAvatar fetches and caches one GitHub account avatar.
func (s *Service) GetGitHubAvatar(ctx context.Context, ref GitHubAvatarRef) (AvatarImage, error) {
	if !ref.IsValid() {
		return AvatarImage{}, ErrInvalidParameter
	}
	// A versioned avatar never changes, since GitHub bumps the version with the image; an
	// unversioned one is fetched each time and left to the browser's own cache.
	key := "github|" + ref.String()
	isImmutable := ref.Version != ""
	if isImmutable {
		s.avatarCacheMu.Lock()
		if img, found := s.avatarImageCache.Get(key); found {
			s.avatarCacheMu.Unlock()
			return img, nil
		}
		s.avatarCacheMu.Unlock()
		return s.avatarFlights.Do(ctx, key, func() (AvatarImage, error) {
			s.avatarCacheMu.Lock()
			if img, found := s.avatarImageCache.Get(key); found {
				s.avatarCacheMu.Unlock()
				return img, nil
			}
			s.avatarCacheMu.Unlock()

			fetchCtx, cancel := context.WithTimeout(context.Background(), s.client.timeout+5*time.Second)
			defer cancel()
			img, fetchErr := s.client.GetGitHubAvatar(fetchCtx, ref)
			if fetchErr != nil {
				return AvatarImage{}, fetchErr
			}
			s.avatarCacheMu.Lock()
			s.avatarImageCache.Set(key, img)
			s.avatarCacheMu.Unlock()
			return img, nil
		})
	}
	return s.client.GetGitHubAvatar(ctx, ref)
}

// UpdateSettings pauses or resumes background reporting.
func (s *Service) UpdateSettings(ctx context.Context, input UpdateSettingsInput) (Status, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()

	cfg, err := s.readWritableConfig(ctx)
	if err != nil {
		return Status{}, err
	}
	if input.ConfigRevision != nil && *input.ConfigRevision != cfg.ConfigRevision {
		return Status{}, repository.ErrRankingConfigConflict
	}

	shouldWake := false
	if input.ReportingEnabled != nil {
		want := *input.ReportingEnabled
		if want {
			if !cfg.HasCredential || cfg.ClientID == "" {
				return Status{}, ErrNotJoined
			}
			switch cfg.ParticipationState {
			case repository.RankingStateWithdrawn, repository.RankingStateDisabled, repository.RankingStateAuthInvalid, repository.RankingStateServerIDMismatch:
				return Status{}, fmt.Errorf("%w: current state is %s", ErrNotJoined, cfg.ParticipationState)
			}
			if !s.ingestActive() {
				return Status{}, ErrUsageIngestDisabled
			}
			cfg.ReportingEnabled = true
			cfg.ParticipationState = repository.RankingStateActive
			cfg.LastErrorCode = ""
			cfg.LastErrorMessage = ""
			cfg.LastErrorAtMS = nil
			shouldWake = true
		} else {
			cfg.ReportingEnabled = false
			if cfg.ParticipationState == repository.RankingStateActive {
				cfg.ParticipationState = repository.RankingStatePaused
			}
		}
	}

	cfg.UpdatedAtMS = s.nowFn().UnixMilli()
	newRev, err := s.repo.SaveRankingConfig(ctx, cfg, cfg.ConfigRevision)
	if err != nil {
		return Status{}, err
	}
	cfg.ConfigRevision = newRev
	if shouldWake {
		s.Wake()
	}
	cpaServerID, checked := s.liveServerID(ctx, false)
	return s.buildStatus(ctx, cfg, cpaServerID, checked)
}

// StartRegistration prepares or reuses an encrypted 32-byte writer credential,
// validates live CPA server_id, and calls POST /v1/clients/register/start.
func (s *Service) StartRegistration(ctx context.Context) (Status, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()

	cfg, err := s.readWritableConfig(ctx)
	if err != nil {
		return Status{}, err
	}
	cpaServerID, err := s.requireLiveServerID(ctx)
	if err != nil {
		return Status{}, err
	}
	if cfg.BoundServerID != "" && !strings.EqualFold(cfg.BoundServerID, cpaServerID) {
		return Status{}, ErrServerIDMismatch
	}

	var secret string
	if cfg.HasCredential {
		secret, err = repository.DecryptRankingSecret(s.cipher, cfg)
		if err != nil {
			return Status{}, fmt.Errorf("decrypt stored ranking credential: %w", err)
		}
	} else {
		secret, err = GenerateCredential()
		if err != nil {
			return Status{}, err
		}
		ct, nonce, err := repository.EncryptRankingSecret(s.cipher, secret)
		if err != nil {
			return Status{}, fmt.Errorf("encrypt ranking credential: %w", err)
		}
		// Persist the generated credential BEFORE contacting upstream so a
		// dropped response never orphans a registered secret.
		cfg.CredentialCiphertext = ct
		cfg.CredentialNonce = nonce
		cfg.HasCredential = true
		cfg.BoundServerID = cpaServerID
		cfg.UpdatedAtMS = s.nowFn().UnixMilli()
		newRev, err := s.repo.UpsertRankingConfig(ctx, cfg)
		if err != nil {
			return Status{}, err
		}
		cfg.ConfigRevision = newRev
	}

	startResult, err := s.client.StartRegistration(ctx, cfg.ServiceURL, secret, cpaServerID)
	if err != nil {
		s.recordConfigErrorLocked(ctx, &cfg, err)
		return Status{}, err
	}

	nowMS := s.nowFn().UnixMilli()
	expiresMS := nowMS + registrationRequestTTL.Milliseconds()
	cfg.BoundServerID = cpaServerID
	cfg.PendingRequestID = startResult.RequestID
	cfg.PendingAuthorizeURL = startResult.AuthorizeURL
	cfg.PendingStartedAtMS = &nowMS
	cfg.PendingExpiresAtMS = &expiresMS
	if cfg.ParticipationState == repository.RankingStateNotJoined {
		cfg.ParticipationState = repository.RankingStatePendingOAuth
	}
	cfg.LastErrorCode = ""
	cfg.LastErrorMessage = ""
	cfg.LastErrorAtMS = nil
	cfg.UpdatedAtMS = nowMS

	newRev, err := s.repo.UpsertRankingConfig(ctx, cfg)
	if err != nil {
		return Status{}, err
	}
	cfg.ConfigRevision = newRev
	return s.buildStatus(ctx, cfg, cpaServerID, true)
}

// CompleteRegistration polls POST /v1/clients/register/complete for the stored
// pending_request_id using the encrypted writer credential.
func (s *Service) CompleteRegistration(ctx context.Context) (CompleteRegistrationOutcome, error) {
	return s.CompleteRegistrationWithGates(ctx, nil, nil)
}

// CompleteRegistrationWithGate polls POST /v1/clients/register/complete and
// invokes beforeActivate right before persisting an approved seat. Pending
// polls return without invoking beforeActivate.
func (s *Service) CompleteRegistrationWithGate(ctx context.Context, beforeActivate func(RegisterCompleteResult) error) (CompleteRegistrationOutcome, error) {
	return s.CompleteRegistrationWithGates(ctx, nil, beforeActivate)
}

// CompleteRegistrationWithGates runs beforePoll(pendingRequestID) before contacting
// upstream POST /v1/clients/register/complete (so fail-closed audit admission runs
// before any remote seat-creating call) and invokes beforeActivate right before
// persisting an approved seat locally.
func (s *Service) CompleteRegistrationWithGates(
	ctx context.Context,
	beforePoll func(requestID string) error,
	beforeActivate func(RegisterCompleteResult) error,
) (CompleteRegistrationOutcome, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()

	cfg, err := s.readWritableConfig(ctx)
	if err != nil {
		return CompleteRegistrationOutcome{}, err
	}
	if strings.TrimSpace(cfg.PendingRequestID) == "" || !cfg.HasCredential {
		return CompleteRegistrationOutcome{}, ErrNoPendingRegistration
	}
	secret, err := repository.DecryptRankingSecret(s.cipher, cfg)
	if err != nil {
		return CompleteRegistrationOutcome{}, fmt.Errorf("decrypt ranking credential: %w", err)
	}
	if beforePoll != nil {
		if err := beforePoll(cfg.PendingRequestID); err != nil {
			return CompleteRegistrationOutcome{}, err
		}
	}

	result, err := s.client.CompleteRegistration(ctx, cfg.ServiceURL, secret, cfg.PendingRequestID)
	cpaServerID, checked := s.liveServerID(ctx, false)
	if err != nil {
		var upErr *UpstreamError
		if errors.As(err, &upErr) {
			nowMS := s.nowFn().UnixMilli()
			outcome := CompleteRegistrationOutcome{
				ErrorCode:    upErr.Code,
				ErrorMessage: upErr.Message,
			}
			isErrorOnly := false
			switch {
			case upErr.StatusCode == http.StatusForbidden && upErr.Code == "github_authorization_denied":
				outcome.Outcome = "denied"
				clearPendingRegistration(&cfg)
				if cfg.ClientID == "" {
					cfg.ParticipationState = repository.RankingStateNotJoined
				}
			case upErr.StatusCode == http.StatusGone && upErr.Code == "registration_request_expired":
				outcome.Outcome = "expired"
				clearPendingRegistration(&cfg)
				if cfg.ClientID == "" {
					cfg.ParticipationState = repository.RankingStateNotJoined
				}
			case upErr.StatusCode == http.StatusForbidden && upErr.Code == "client_disabled":
				outcome.Outcome = "disabled"
				clearPendingRegistration(&cfg)
				cfg.ParticipationState = repository.RankingStateDisabled
				cfg.ReportingEnabled = false
			case upErr.StatusCode == http.StatusForbidden && upErr.Code == "client_withdrawn":
				outcome.Outcome = "withdrawn"
				clearPendingRegistration(&cfg)
				cfg.ParticipationState = repository.RankingStateWithdrawn
				cfg.ReportingEnabled = false
			case upErr.StatusCode == http.StatusServiceUnavailable && upErr.Code == "registration_closed":
				outcome.Outcome = "closed"
				clearPendingRegistration(&cfg)
				if cfg.ClientID == "" {
					cfg.ParticipationState = repository.RankingStateNotJoined
				}
			case upErr.StatusCode == http.StatusConflict && upErr.Code == "github_account_seat_limit":
				outcome.Outcome = "seat_limit"
				clearPendingRegistration(&cfg)
				if cfg.ClientID == "" {
					cfg.ParticipationState = repository.RankingStateNotJoined
				}
			case upErr.StatusCode == http.StatusUnauthorized && upErr.Code == "invalid_credential":
				outcome.Outcome = "error"
				clearPendingRegistration(&cfg)
				cfg.ParticipationState = repository.RankingStateAuthInvalid
				cfg.ReportingEnabled = false
			default:
				outcome.Outcome = "error"
				outcome.RetryAfterSeconds = upErr.RetryAfterSeconds
				isErrorOnly = true
			}
			cfg.LastErrorCode = upErr.Code
			cfg.LastErrorMessage = upErr.Message
			cfg.LastErrorAtMS = &nowMS
			cfg.UpdatedAtMS = nowMS
			// Only a change to the seat or its pending registration counts as a settings change; an
			// error the next poll may clear leaves an operator's open edit valid.
			if isErrorOnly {
				if saveErr := s.repo.RecordRankingSyncOutcome(ctx, cfg); saveErr != nil {
					return CompleteRegistrationOutcome{}, saveErr
				}
			} else {
				newRev, saveErr := s.repo.UpsertRankingConfig(ctx, cfg)
				if saveErr != nil {
					return CompleteRegistrationOutcome{}, saveErr
				}
				cfg.ConfigRevision = newRev
			}
			status, statusErr := s.buildStatus(ctx, cfg, cpaServerID, checked)
			if statusErr != nil {
				return CompleteRegistrationOutcome{}, statusErr
			}
			outcome.Status = status
			return outcome, nil
		}
		return CompleteRegistrationOutcome{}, err
	}

	if result.Pending {
		status, err := s.buildStatus(ctx, cfg, cpaServerID, checked)
		if err != nil {
			return CompleteRegistrationOutcome{}, err
		}
		return CompleteRegistrationOutcome{
			Outcome:           "pending",
			RetryAfterSeconds: result.RetryAfterSeconds,
			Status:            status,
		}, nil
	}

	if secret != "" && (strings.Contains(result.DisplayName, secret) || strings.Contains(result.ClientID, secret) || strings.Contains(result.AvatarID, secret) ||
		(result.AvatarURL != nil && strings.Contains(*result.AvatarURL, secret))) {
		return CompleteRegistrationOutcome{}, fmt.Errorf("%w: registration profile contained sensitive credential material", ErrUpstreamProtocol)
	}

	if beforeActivate != nil {
		if err := beforeActivate(result); err != nil {
			return CompleteRegistrationOutcome{}, err
		}
	}

	nowMS := s.nowFn().UnixMilli()
	wasPaused := cfg.ClientID != "" && cfg.ParticipationState == repository.RankingStatePaused
	cfg.ClientID = result.ClientID
	cfg.DisplayName = result.DisplayName
	cfg.AvatarID = result.AvatarID
	cfg.AvatarURL = ""
	if result.AvatarURL != nil {
		cfg.AvatarURL = *result.AvatarURL
	}
	clearPendingRegistration(&cfg)
	if wasPaused {
		// Re-authorizing solely to sync the GitHub name and avatar while paused stays paused.
		cfg.ParticipationState = repository.RankingStatePaused
		cfg.ReportingEnabled = false
	} else {
		cfg.ParticipationState = repository.RankingStateActive
		cfg.ReportingEnabled = s.ingestActive()
		if !cfg.ReportingEnabled {
			cfg.ParticipationState = repository.RankingStatePaused
		}
	}
	cfg.LastErrorCode = ""
	cfg.LastErrorMessage = ""
	cfg.LastErrorAtMS = nil
	cfg.UpdatedAtMS = nowMS

	newRev, err := s.repo.UpsertRankingConfig(ctx, cfg)
	if err != nil {
		return CompleteRegistrationOutcome{}, err
	}
	cfg.ConfigRevision = newRev
	s.invalidateLeaderboardCache()
	if cfg.ReportingEnabled {
		s.Wake()
	}

	status, err := s.buildStatus(ctx, cfg, cpaServerID, checked)
	if err != nil {
		return CompleteRegistrationOutcome{}, err
	}
	return CompleteRegistrationOutcome{
		Outcome: "completed",
		Created: result.Created,
		Status:  status,
	}, nil
}

// CancelPendingRegistration aborts an in-flight OAuth attempt locally without
// disturbing an already-bound seat or discarding the preserved writer secret.
func (s *Service) CancelPendingRegistration(ctx context.Context) (Status, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()

	cfg, err := s.readWritableConfig(ctx)
	if err != nil {
		return Status{}, err
	}
	clearPendingRegistration(&cfg)
	if cfg.ParticipationState == repository.RankingStatePendingOAuth {
		cfg.ParticipationState = repository.RankingStateNotJoined
	}
	cfg.UpdatedAtMS = s.nowFn().UnixMilli()
	newRev, err := s.repo.UpsertRankingConfig(ctx, cfg)
	if err != nil {
		return Status{}, err
	}
	cfg.ConfigRevision = newRev
	cpaServerID, checked := s.liveServerID(ctx, false)
	return s.buildStatus(ctx, cfg, cpaServerID, checked)
}

// Withdraw calls POST /v1/clients/withdraw and transitions the seat to withdrawn
// while keeping the encrypted credential so the user can rejoin smoothly later.
func (s *Service) Withdraw(ctx context.Context) (Status, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()

	cfg, err := s.readWritableConfig(ctx)
	if err != nil {
		return Status{}, err
	}
	if !cfg.HasCredential || cfg.ClientID == "" {
		return Status{}, ErrNotJoined
	}
	secret, err := repository.DecryptRankingSecret(s.cipher, cfg)
	if err != nil {
		return Status{}, fmt.Errorf("decrypt ranking credential: %w", err)
	}
	if err := s.client.Withdraw(ctx, cfg.ServiceURL, secret); err != nil {
		var upErr *UpstreamError
		if errors.As(err, &upErr) && upErr.StatusCode == http.StatusForbidden && upErr.Code == "client_withdrawn" {
			// Upstream already considers this seat withdrawn; reconcile local state.
		} else {
			if errors.As(err, &upErr) && upErr.StatusCode == http.StatusUnauthorized {
				nowMS := s.nowFn().UnixMilli()
				cfg.ParticipationState = repository.RankingStateAuthInvalid
				cfg.ReportingEnabled = false
				cfg.LastErrorCode = upErr.Code
				cfg.LastErrorMessage = upErr.Message
				cfg.LastErrorAtMS = &nowMS
				cfg.UpdatedAtMS = nowMS
				_, _ = s.repo.UpsertRankingConfig(ctx, cfg)
			}
			return Status{}, err
		}
	}

	nowMS := s.nowFn().UnixMilli()
	cfg.ParticipationState = repository.RankingStateWithdrawn
	cfg.ReportingEnabled = false
	clearPendingRegistration(&cfg)
	cfg.LastErrorCode = ""
	cfg.LastErrorMessage = ""
	cfg.LastErrorAtMS = nil
	cfg.UpdatedAtMS = nowMS
	newRev, err := s.repo.UpsertRankingConfig(ctx, cfg)
	if err != nil {
		return Status{}, err
	}
	cfg.ConfigRevision = newRev
	s.invalidateLeaderboardCache()
	cpaServerID, checked := s.liveServerID(ctx, false)
	return s.buildStatus(ctx, cfg, cpaServerID, checked)
}

// ResetLocal clears the stored credential, seat metadata, and day sync cursors
// for the endpoint selected by the deployment.
func (s *Service) ResetLocal(ctx context.Context) (Status, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()

	cfg, err := s.repo.GetRankingConfig(ctx)
	if err != nil {
		return Status{}, err
	}
	if cfg.ReportingEnabled && cfg.ParticipationState == repository.RankingStateActive && !s.hasDifferentBinding(cfg) {
		return Status{}, ErrResetWhileActive
	}
	resetCfg, err := s.repo.ResetRankingState(ctx, s.serviceURL)
	if err != nil {
		return Status{}, err
	}
	clear(s.unsavedConflictHolds)
	s.invalidateCaches()
	cpaServerID, checked := s.liveServerID(ctx, false)
	return s.buildStatus(ctx, resetCfg, cpaServerID, checked)
}

// SyncNow synchronizes UTC yesterday and today snapshots when participation is active.
func (s *Service) SyncNow(ctx context.Context, opts SyncOptions) (SyncResult, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()

	result := SyncResult{
		SyncedDays:  []string{},
		SkippedDays: []string{},
		FailedDays:  []string{},
	}

	cfg, err := s.readWritableConfig(ctx)
	if errors.Is(err, ErrServiceURLMismatch) && !opts.Manual {
		return result, nil
	}
	if err != nil {
		return result, err
	}
	if !cfg.HasCredential || cfg.ClientID == "" || cfg.BoundServerID == "" {
		if opts.Manual {
			return result, ErrNotJoined
		}
		return result, nil
	}
	if !cfg.ReportingEnabled || cfg.ParticipationState != repository.RankingStateActive {
		if opts.Manual {
			return result, ErrNotJoined
		}
		return result, nil
	}
	if !s.ingestActive() {
		if opts.Manual {
			return result, ErrUsageIngestDisabled
		}
		return result, nil
	}

	// Always verify the live CPA server_id before every upload pass (both scheduled
	// and manual) so replacing CPA within the GetStatus cache TTL can never upload
	// a new instance's usage under the previously bound seat.
	liveID, checked := s.liveServerID(ctx, true)
	if checked && liveID != "" && !strings.EqualFold(liveID, cfg.BoundServerID) {
		nowMS := s.nowFn().UnixMilli()
		cfg.ParticipationState = repository.RankingStateServerIDMismatch
		cfg.ReportingEnabled = false
		cfg.LastErrorCode = "server_id_mismatch"
		cfg.LastErrorMessage = "CPA server_id changed since registration; reporting paused to protect seat integrity"
		cfg.LastErrorAtMS = &nowMS
		cfg.UpdatedAtMS = nowMS
		if newRev, saveErr := s.repo.UpsertRankingConfig(ctx, cfg); saveErr == nil {
			cfg.ConfigRevision = newRev
		}
		status, _ := s.buildStatus(ctx, cfg, liveID, checked)
		result.Status = status
		return result, ErrServerIDMismatch
	}
	if !checked || liveID == "" {
		if opts.Manual {
			return result, ErrCPAServerIDUnavailable
		}
		return result, nil
	}

	secret, err := repository.DecryptRankingSecret(s.cipher, cfg)
	if err != nil {
		return result, fmt.Errorf("decrypt ranking credential: %w", err)
	}

	// An override re-sends one named day; without a target it would force every
	// default day past its conflict hold at once.
	if opts.ForceConflictOverride && strings.TrimSpace(opts.TargetDay) == "" {
		return result, ErrInvalidParameter
	}
	days, err := s.targetSyncDays(opts.TargetDay)
	if err != nil {
		return result, err
	}

	var stopLoop bool
	var manualErr error
	for _, utcDay := range days {
		outcome, haltSeat, syncErr := s.syncOneDayLocked(ctx, &cfg, secret, utcDay, opts)
		switch outcome {
		case "synced":
			result.SyncedDays = append(result.SyncedDays, utcDay)
		case "skipped":
			result.SkippedDays = append(result.SkippedDays, utcDay)
		default:
			result.FailedDays = append(result.FailedDays, utcDay)
		}
		if syncErr != nil && opts.Manual && len(days) == 1 {
			manualErr = syncErr
		}
		if haltSeat {
			stopLoop = true
			break
		}
	}
	if stopLoop {
		s.invalidateLeaderboardCache()
	} else {
		s.invalidateDaySummaryCache()
	}

	status, err := s.buildStatus(ctx, cfg, liveID, checked)
	if manualErr != nil {
		result.Status = status
		return result, manualErr
	}
	if err != nil {
		return result, err
	}
	result.Status = status
	return result, nil
}

func (s *Service) syncOneDayLocked(ctx context.Context, cfg *repository.RankingConfig, secret, utcDay string, opts SyncOptions) (outcome string, haltSeat bool, err error) {
	now := s.nowFn().UTC()
	nowMS := now.UnixMilli()
	holdKey := cfg.ServiceURL + "|" + cfg.BoundServerID + "|" + utcDay

	// If an earlier 409 revision_conflict hold failed to save to SQLite, retry
	// persisting that hold before allowing any pending payload resend.
	if unsavedHold, hasUnsaved := s.unsavedConflictHolds[holdKey]; hasUnsaved {
		if saveErr := s.repo.UpsertRankingDayState(ctx, unsavedHold, now); saveErr != nil {
			return "failed", false, fmt.Errorf("persist ranking conflict hold: %w", saveErr)
		}
		delete(s.unsavedConflictHolds, holdKey)
	}

	dayState, found, err := s.repo.GetRankingDayState(ctx, utcDay)
	if err != nil {
		return "failed", false, err
	}
	if !found || dayState.ServiceURL != cfg.ServiceURL || dayState.ServerID != cfg.BoundServerID {
		dayState = repository.RankingDayState{
			UTCDay:     utcDay,
			ServiceURL: cfg.ServiceURL,
			ServerID:   cfg.BoundServerID,
			LastStatus: repository.RankingDayIdle,
		}
	}

	if dayState.LastStatus == repository.RankingDayExpired && !opts.ForceConflictOverride {
		return "skipped", false, nil
	}
	if !opts.Manual && dayState.NextRetryAtMS != nil && nowMS < *dayState.NextRetryAtMS {
		return "skipped", false, nil
	}
	if !opts.Manual && dayState.LastAttemptAtMS != nil && nowMS-*dayState.LastAttemptAtMS < manualSyncMinCooldown.Milliseconds() {
		return "skipped", false, nil
	}

	// Step 1: If a persisted unconfirmed payload exists (including an unconfirmed
	// forced override), resend the EXACT stored revision and payload bytes BEFORE
	// reading live snapshots or checking the current inbox so transient failures
	// always resolve idempotently without recomputing a lower revision.
	if dayState.PendingRevision != nil && dayState.PendingPayloadJSON != "" {
		return s.sendPersistedDayLocked(ctx, cfg, secret, &dayState, now)
	}

	// Step 2: Protected hold states require explicit operator override so a
	// backup restore or concurrent writer cannot silently wipe remote stats.
	if (dayState.LastStatus == repository.RankingDayConflict || dayState.LastStatus == repository.RankingDayRegressionHold) && !opts.ForceConflictOverride {
		return "skipped", false, nil
	}

	snap, err := s.repo.ReadRankingDailySnapshot(ctx, s.instanceID, utcDay)
	if err != nil {
		return "failed", false, err
	}
	// Avoid uploading a partial snapshot while an ingestion burst is still decoding.
	if !opts.Manual && snap.PendingInboxCount > 0 {
		return "skipped", false, nil
	}
	// Never upload from pruned-detail days whose warmup-excluded eligibility can no longer be verified.
	if !snap.IsDetailRetained {
		return "skipped", false, nil
	}

	nextRev := dayState.CommittedRevision + 1
	if opts.ForceConflictOverride && dayState.RemoteConflictRevision != nil && *dayState.RemoteConflictRevision >= nextRev {
		nextRev = *dayState.RemoteConflictRevision + 1
	}

	built, err := BuildDailyReport(snap.Models, nextRev)
	if err != nil {
		return "failed", false, err
	}

	// Skip empty initial day (never send items:[] when nothing happened yet).
	if dayState.CommittedRevision == 0 && built.TotalRequests == 0 && !opts.ForceConflictOverride {
		return "skipped", false, nil
	}
	// Skip unchanged day when already synced.
	if dayState.CommittedRevision > 0 && built.ContentDigest == dayState.CommittedDigest && dayState.LastStatus == repository.RankingDaySynced && !opts.ForceConflictOverride {
		return "skipped", false, nil
	}

	// Regression guard: compare uncapped source totals rather than 1,024-item/512 KiB
	// truncated report totals so displacing a low-token model never false-triggers a hold.
	if !opts.ForceConflictOverride && dayState.CommittedRevision > 0 &&
		(built.SourceTotalRequests < dayState.CommittedRequests || built.SourceTotalTokens < dayState.CommittedTokens || (built.SourceTotalRequests == 0 && dayState.CommittedRequests > 0)) {
		dayState.LastStatus = repository.RankingDayRegressionHold
		dayState.LastErrorCode = "local_regression_detected"
		dayState.LastErrorMessage = "Local daily totals are lower than the last acknowledged snapshot; automatic upload paused"
		dayState.LastAttemptAtMS = &nowMS
		dayState.NextRetryAtMS = nil
		dayState.UpdatedAtMS = nowMS
		_ = s.repo.UpsertRankingDayState(ctx, dayState, now)
		return "skipped", false, nil
	}

	// Persist {pending_revision, pending_digest, pending_payload_json} BEFORE sending.
	// Store uncapped source request/token totals so future regression checks stay monotonic
	// even when reports hit the 1,024-item or 512 KiB cap.
	revCopy := nextRev
	dayState.PendingRevision = &revCopy
	dayState.PendingDigest = built.ContentDigest
	dayState.PendingPayloadJSON = built.PayloadJSON
	dayState.PendingRequests = built.SourceTotalRequests
	dayState.PendingTokens = built.SourceTotalTokens
	dayState.PendingModels = built.ModelCount
	dayState.RemoteConflictRevision = nil
	dayState.LastStatus = repository.RankingDayPending
	dayState.LastAttemptAtMS = &nowMS
	dayState.NextRetryAtMS = nil
	dayState.UpdatedAtMS = nowMS
	if err := s.repo.UpsertRankingDayState(ctx, dayState, now); err != nil {
		return "failed", false, err
	}

	return s.sendPersistedDayLocked(ctx, cfg, secret, &dayState, now)
}

func (s *Service) sendPersistedDayLocked(ctx context.Context, cfg *repository.RankingConfig, secret string, dayState *repository.RankingDayState, now time.Time) (outcome string, haltSeat bool, err error) {
	nowMS := now.UnixMilli()
	expectedRev := *dayState.PendingRevision

	ackedRev, err := s.client.PutDailyReport(ctx, cfg.ServiceURL, secret, dayState.UTCDay, expectedRev, []byte(dayState.PendingPayloadJSON))
	if err == nil {
		dayState.CommittedRevision = ackedRev
		dayState.CommittedDigest = dayState.PendingDigest
		dayState.CommittedRequests = dayState.PendingRequests
		dayState.CommittedTokens = dayState.PendingTokens
		dayState.CommittedModels = dayState.PendingModels
		dayState.CommittedAtMS = &nowMS
		dayState.PendingRevision = nil
		dayState.PendingDigest = ""
		dayState.PendingPayloadJSON = ""
		dayState.PendingRequests = 0
		dayState.PendingTokens = 0
		dayState.PendingModels = 0
		dayState.RemoteConflictRevision = nil
		dayState.LastStatus = repository.RankingDaySynced
		dayState.LastErrorCode = ""
		dayState.LastErrorMessage = ""
		dayState.LastAttemptAtMS = &nowMS
		dayState.NextRetryAtMS = nil
		dayState.ConsecutiveFailures = 0
		dayState.UpdatedAtMS = nowMS
		if saveErr := s.repo.UpsertRankingDayState(ctx, *dayState, now); saveErr != nil {
			return "failed", false, saveErr
		}
		cfg.LastSyncAtMS = &nowMS
		cfg.LastErrorCode = ""
		cfg.LastErrorMessage = ""
		cfg.LastErrorAtMS = nil
		cfg.UpdatedAtMS = nowMS
		_ = s.repo.RecordRankingSyncOutcome(ctx, *cfg)
		return "synced", false, nil
	}

	var upErr *UpstreamError
	if errors.As(err, &upErr) {
		switch {
		case upErr.StatusCode == http.StatusConflict && upErr.Code == "revision_conflict":
			dayState.PendingRevision = nil
			dayState.PendingDigest = ""
			dayState.PendingPayloadJSON = ""
			dayState.RemoteConflictRevision = upErr.ConflictRevision
			dayState.LastStatus = repository.RankingDayConflict
			dayState.LastErrorCode = upErr.Code
			dayState.LastErrorMessage = upErr.Message
			dayState.LastAttemptAtMS = &nowMS
			dayState.NextRetryAtMS = nil
			dayState.ConsecutiveFailures++
			dayState.UpdatedAtMS = nowMS
			if saveErr := s.repo.UpsertRankingDayState(ctx, *dayState, now); saveErr != nil {
				holdKey := cfg.ServiceURL + "|" + cfg.BoundServerID + "|" + dayState.UTCDay
				s.unsavedConflictHolds[holdKey] = *dayState
				s.recordConfigErrorLocked(ctx, cfg, upErr)
				return "failed", false, fmt.Errorf("persist ranking conflict hold: %w", saveErr)
			}
			s.recordConfigErrorLocked(ctx, cfg, upErr)
			return "failed", false, upErr

		case upErr.StatusCode == http.StatusGone && upErr.Code == "expired_day":
			dayState.PendingRevision = nil
			dayState.PendingDigest = ""
			dayState.PendingPayloadJSON = ""
			dayState.LastStatus = repository.RankingDayExpired
			dayState.LastErrorCode = upErr.Code
			dayState.LastErrorMessage = upErr.Message
			dayState.LastAttemptAtMS = &nowMS
			dayState.NextRetryAtMS = nil
			dayState.ConsecutiveFailures = 0
			dayState.UpdatedAtMS = nowMS
			_ = s.repo.UpsertRankingDayState(ctx, *dayState, now)
			return "skipped", false, nil

		case upErr.StatusCode == http.StatusUnprocessableEntity && upErr.Code == "future_day":
			retryAt := now.Add(futureDayRetryDelay).UnixMilli()
			dayState.LastStatus = repository.RankingDayRetrying
			dayState.LastErrorCode = upErr.Code
			dayState.LastErrorMessage = upErr.Message
			dayState.LastAttemptAtMS = &nowMS
			dayState.NextRetryAtMS = &retryAt
			dayState.ConsecutiveFailures++
			dayState.UpdatedAtMS = nowMS
			_ = s.repo.UpsertRankingDayState(ctx, *dayState, now)
			return "failed", false, upErr

		case upErr.StatusCode == http.StatusForbidden && upErr.Code == "client_withdrawn":
			cfg.ParticipationState = repository.RankingStateWithdrawn
			cfg.ReportingEnabled = false
			s.haltSeatOnErrorLocked(ctx, cfg, dayState, upErr, now)
			return "failed", true, upErr

		case upErr.StatusCode == http.StatusForbidden && upErr.Code == "client_disabled":
			cfg.ParticipationState = repository.RankingStateDisabled
			cfg.ReportingEnabled = false
			s.haltSeatOnErrorLocked(ctx, cfg, dayState, upErr, now)
			return "failed", true, upErr

		case upErr.StatusCode == http.StatusUnauthorized:
			cfg.ParticipationState = repository.RankingStateAuthInvalid
			cfg.ReportingEnabled = false
			s.haltSeatOnErrorLocked(ctx, cfg, dayState, upErr, now)
			return "failed", true, upErr

		case upErr.StatusCode == http.StatusBadRequest || upErr.StatusCode == http.StatusUnprocessableEntity || upErr.StatusCode == http.StatusRequestEntityTooLarge || upErr.StatusCode == http.StatusUnsupportedMediaType:
			// Client/payload validation error: clear stuck pending payload so a future
			// rebuilt snapshot is not blocked forever on an unaccepted body.
			dayState.PendingRevision = nil
			dayState.PendingDigest = ""
			dayState.PendingPayloadJSON = ""
			dayState.ConsecutiveFailures++
			retryAt := now.Add(computeBackoff(dayState.ConsecutiveFailures, upErr.RetryAfterSeconds)).UnixMilli()
			dayState.LastStatus = repository.RankingDayError
			dayState.LastErrorCode = upErr.Code
			dayState.LastErrorMessage = upErr.Message
			dayState.LastAttemptAtMS = &nowMS
			dayState.NextRetryAtMS = &retryAt
			dayState.UpdatedAtMS = nowMS
			_ = s.repo.UpsertRankingDayState(ctx, *dayState, now)
			s.recordConfigErrorLocked(ctx, cfg, upErr)
			return "failed", false, upErr

		default:
			// 429 / 503 / 500: keep pending_revision and pending_payload_json intact for idempotent retry.
			dayState.ConsecutiveFailures++
			retryAt := now.Add(computeBackoff(dayState.ConsecutiveFailures, upErr.RetryAfterSeconds)).UnixMilli()
			dayState.LastStatus = repository.RankingDayRetrying
			dayState.LastErrorCode = upErr.Code
			dayState.LastErrorMessage = upErr.Message
			dayState.LastAttemptAtMS = &nowMS
			dayState.NextRetryAtMS = &retryAt
			dayState.UpdatedAtMS = nowMS
			_ = s.repo.UpsertRankingDayState(ctx, *dayState, now)
			s.recordConfigErrorLocked(ctx, cfg, upErr)
			return "failed", false, upErr
		}
	}

	// Network timeout / dropped response: preserve pending_revision and exact payload for idempotent retry.
	dayState.ConsecutiveFailures++
	retryAt := now.Add(computeBackoff(dayState.ConsecutiveFailures, 0)).UnixMilli()
	dayState.LastStatus = repository.RankingDayRetrying
	dayState.LastErrorCode = "network_error"
	dayState.LastErrorMessage = security.RedactText(err.Error())
	dayState.LastAttemptAtMS = &nowMS
	dayState.NextRetryAtMS = &retryAt
	dayState.UpdatedAtMS = nowMS
	_ = s.repo.UpsertRankingDayState(ctx, *dayState, now)
	s.recordConfigErrorLocked(ctx, cfg, err)
	return "failed", false, err
}

func (s *Service) haltSeatOnErrorLocked(ctx context.Context, cfg *repository.RankingConfig, dayState *repository.RankingDayState, upErr *UpstreamError, now time.Time) {
	nowMS := now.UnixMilli()
	dayState.PendingRevision = nil
	dayState.PendingDigest = ""
	dayState.PendingPayloadJSON = ""
	dayState.LastStatus = repository.RankingDayError
	dayState.LastErrorCode = upErr.Code
	dayState.LastErrorMessage = upErr.Message
	dayState.LastAttemptAtMS = &nowMS
	dayState.NextRetryAtMS = nil
	dayState.UpdatedAtMS = nowMS
	_ = s.repo.UpsertRankingDayState(ctx, *dayState, now)

	cfg.LastErrorCode = upErr.Code
	cfg.LastErrorMessage = upErr.Message
	cfg.LastErrorAtMS = &nowMS
	cfg.UpdatedAtMS = nowMS
	// The seat itself changed state, which is a settings change an open edit must not overwrite.
	if newRev, err := s.repo.UpsertRankingConfig(ctx, *cfg); err == nil {
		cfg.ConfigRevision = newRev
	}
}

// recordConfigErrorLocked notes the last error on the seat without counting it as a settings
// change, so an operator's open edit stays valid.
func (s *Service) recordConfigErrorLocked(ctx context.Context, cfg *repository.RankingConfig, err error) {
	nowMS := s.nowFn().UnixMilli()
	code := "ranking_error"
	msg := security.RedactText(err.Error())
	var upErr *UpstreamError
	if errors.As(err, &upErr) && upErr.Code != "" {
		code = upErr.Code
		msg = upErr.Message
	}
	cfg.LastErrorCode = code
	cfg.LastErrorMessage = msg
	cfg.LastErrorAtMS = &nowMS
	cfg.UpdatedAtMS = nowMS
	_ = s.repo.RecordRankingSyncOutcome(ctx, *cfg)
}

func (s *Service) buildStatus(ctx context.Context, cfg repository.RankingConfig, cpaServerID string, checked bool) (Status, error) {
	now := s.nowFn().UTC()
	todayStr := now.Format("2006-01-02")
	yesterdayStr := now.AddDate(0, 0, -1).Format("2006-01-02")

	dayStates, err := s.repo.ListRankingDayStates(ctx, []string{yesterdayStr, todayStr})
	if err != nil {
		return Status{}, err
	}
	todayStatus := s.buildDayStatus(ctx, cfg, todayStr, dayStates[todayStr])
	yesterdayStatus := s.buildDayStatus(ctx, cfg, yesterdayStr, dayStates[yesterdayStr])

	var pending *PendingOAuthStatus
	if strings.TrimSpace(cfg.PendingRequestID) != "" && strings.TrimSpace(cfg.PendingAuthorizeURL) != "" {
		isExpired := cfg.PendingExpiresAtMS != nil && now.UnixMilli() >= *cfg.PendingExpiresAtMS
		pending = &PendingOAuthStatus{
			AuthorizeURL: cfg.PendingAuthorizeURL,
			StartedAtMS:  cfg.PendingStartedAtMS,
			ExpiresAtMS:  cfg.PendingExpiresAtMS,
			IsExpired:    isExpired,
		}
	}

	serverIDMatched := false
	if cfg.BoundServerID != "" && cpaServerID != "" {
		serverIDMatched = strings.EqualFold(cfg.BoundServerID, cpaServerID)
	} else if cfg.BoundServerID == "" && cpaServerID != "" {
		serverIDMatched = true
	}

	return Status{
		ServiceURL:         cfg.ServiceURL,
		IsDefaultService:   strings.EqualFold(cfg.ServiceURL, DefaultServiceURL),
		ParticipationState: cfg.ParticipationState,
		ReportingEnabled:   cfg.ReportingEnabled,
		HasCredential:      cfg.HasCredential,
		ClientID:           cfg.ClientID,
		DisplayName:        cfg.DisplayName,
		AvatarID:           cfg.AvatarID,
		AvatarURL:          cfg.AvatarURL,
		BoundServerID:      cfg.BoundServerID,
		CPAServerID:        cpaServerID,
		CPAServerIDChecked: checked,
		ServerIDMatched:    serverIDMatched,
		UsageIngestActive:  s.ingestActive(),
		PendingOAuth:       pending,
		LastSyncAtMS:       cfg.LastSyncAtMS,
		LastErrorCode:      cfg.LastErrorCode,
		LastErrorMessage:   cfg.LastErrorMessage,
		LastErrorAtMS:      cfg.LastErrorAtMS,
		Today:              todayStatus,
		Yesterday:          yesterdayStatus,
		ConfigRevision:     cfg.ConfigRevision,
	}, nil
}

func (s *Service) buildDayStatus(ctx context.Context, cfg repository.RankingConfig, utcDay string, persisted repository.RankingDayState) DaySyncStatus {
	out := DaySyncStatus{
		UTCDay: utcDay,
		Status: repository.RankingDayIdle,
	}
	if persisted.UTCDay == utcDay && persisted.ServiceURL == cfg.ServiceURL && persisted.ServerID == cfg.BoundServerID {
		out.Status = persisted.LastStatus
		out.CommittedRevision = persisted.CommittedRevision
		out.CommittedRequests = persisted.CommittedRequests
		out.CommittedTokens = persisted.CommittedTokens
		out.CommittedModels = persisted.CommittedModels
		out.CommittedAtMS = persisted.CommittedAtMS
		out.HasPending = persisted.PendingRevision != nil && persisted.PendingPayloadJSON != ""
		out.PendingRevision = persisted.PendingRevision
		out.RemoteConflictRevision = persisted.RemoteConflictRevision
		out.LastAttemptAtMS = persisted.LastAttemptAtMS
		out.NextRetryAtMS = persisted.NextRetryAtMS
		out.ConsecutiveFailures = persisted.ConsecutiveFailures
		out.LastErrorCode = persisted.LastErrorCode
		out.LastErrorMessage = persisted.LastErrorMessage
	}
	if cfg.ParticipationState == repository.RankingStateNotJoined || cfg.ParticipationState == stateServiceURLMismatch {
		return out
	}
	now := s.nowFn()
	s.cacheMu.RLock()
	cached, hasCached := s.daySummaryCache[utcDay]
	s.cacheMu.RUnlock()
	if hasCached && now.Sub(cached.fetchedAt) < defaultDaySummaryTTL {
		out.LocalSource = cached.source
		out.PendingInboxCount = cached.pendingInboxCount
		out.HasIngestGap = cached.hasIngestGap
		out.LocalRequests = cached.requests
		out.LocalTokens = cached.tokens
		out.LocalModels = cached.models
		return out
	}
	if snap, err := s.repo.ReadRankingDailySnapshot(ctx, s.instanceID, utcDay); err == nil {
		reqs, tokens, models := SummarizeRankingModels(snap.Models)
		out.LocalSource = snap.Source
		out.PendingInboxCount = snap.PendingInboxCount
		out.HasIngestGap = snap.HasIngestGap
		out.LocalRequests = reqs
		out.LocalTokens = tokens
		out.LocalModels = models
		s.cacheMu.Lock()
		s.daySummaryCache[utcDay] = cachedDaySummary{
			source:            snap.Source,
			pendingInboxCount: snap.PendingInboxCount,
			hasIngestGap:      snap.HasIngestGap,
			requests:          reqs,
			tokens:            tokens,
			models:            models,
			fetchedAt:         now,
		}
		s.cacheMu.Unlock()
	}
	return out
}

func (s *Service) liveServerID(ctx context.Context, forceRefresh bool) (string, bool) {
	if s.resolveServerID == nil {
		return "", false
	}
	now := s.nowFn()
	s.serverIDMu.Lock()
	if !forceRefresh && !s.serverIDChecked.IsZero() && now.Sub(s.serverIDChecked) < defaultServerIDCacheTTL {
		cached := s.cachedServerID
		s.serverIDMu.Unlock()
		return cached, true
	}
	s.serverIDMu.Unlock()

	rawID, err := s.resolveServerID(ctx)
	if err != nil {
		return "", false
	}
	normalized := ""
	if norm, ok := management.NormalizeServerID(rawID); ok {
		normalized = norm
	}
	s.serverIDMu.Lock()
	s.cachedServerID = normalized
	s.serverIDChecked = now
	s.serverIDMu.Unlock()
	return normalized, true
}

func (s *Service) requireLiveServerID(ctx context.Context) (string, error) {
	liveID, checked := s.liveServerID(ctx, true)
	if !checked || liveID == "" {
		return "", ErrCPAServerIDUnavailable
	}
	return liveID, nil
}

func (s *Service) ingestActive() bool {
	if s.isIngestActive == nil {
		return true
	}
	return s.isIngestActive()
}

func (s *Service) resolveUTCDaySelector(selector string) (string, error) {
	now := s.nowFn().UTC()
	trimmed := strings.ToLower(strings.TrimSpace(selector))
	switch trimmed {
	case "", "today":
		return now.Format("2006-01-02"), nil
	case "yesterday":
		return now.AddDate(0, 0, -1).Format("2006-01-02"), nil
	default:
		parsed, err := time.ParseInLocation("2006-01-02", trimmed, time.UTC)
		if err != nil || parsed.Format("2006-01-02") != trimmed {
			return "", ErrInvalidParameter
		}
		today := now.Format("2006-01-02")
		yesterday := now.AddDate(0, 0, -1).Format("2006-01-02")
		if trimmed != today && trimmed != yesterday {
			return "", ErrInvalidParameter
		}
		return trimmed, nil
	}
}

func (s *Service) targetSyncDays(target string) ([]string, error) {
	if strings.TrimSpace(target) != "" {
		day, err := s.resolveUTCDaySelector(target)
		if err != nil {
			return nil, err
		}
		return []string{day}, nil
	}
	now := s.nowFn().UTC()
	return []string{
		now.AddDate(0, 0, -1).Format("2006-01-02"),
		now.Format("2006-01-02"),
	}, nil
}

func (s *Service) invalidateDaySummaryCache() {
	s.cacheMu.Lock()
	s.daySummaryCache = make(map[string]cachedDaySummary)
	s.cacheMu.Unlock()
}

func (s *Service) invalidateLeaderboardCache() {
	s.cacheMu.Lock()
	s.leaderboardCache = make(map[string]cachedLeaderboard)
	s.leaderboardFloor = s.leaderboardSeq.Load()
	s.leaderboardGen.Add(1)
	s.daySummaryCache = make(map[string]cachedDaySummary)
	s.cacheMu.Unlock()
}

func (s *Service) invalidateCaches() {
	s.cacheMu.Lock()
	s.leaderboardCache = make(map[string]cachedLeaderboard)
	s.leaderboardFloor = s.leaderboardSeq.Load()
	s.leaderboardGen.Add(1)
	s.catalogCache = make(map[string]cachedCatalog)
	s.daySummaryCache = make(map[string]cachedDaySummary)
	s.cacheMu.Unlock()
	s.avatarCacheMu.Lock()
	s.avatarImageCache.Clear()
	s.avatarCacheMu.Unlock()
}

func clearPendingRegistration(cfg *repository.RankingConfig) {
	cfg.PendingRequestID = ""
	cfg.PendingAuthorizeURL = ""
	cfg.PendingStartedAtMS = nil
	cfg.PendingExpiresAtMS = nil
}

func computeBackoff(failures int, retryAfterSeconds int) time.Duration {
	if failures < 1 {
		failures = 1
	}
	shift := min(failures-1, 6)
	delay := baseSyncBackoff << shift
	if delay > maxSyncBackoff {
		delay = maxSyncBackoff
	}
	if retryAfterSeconds > 0 {
		ra := time.Duration(retryAfterSeconds) * time.Second
		if ra > delay {
			delay = ra
		}
		if delay > maxSyncBackoff {
			delay = maxSyncBackoff
		}
	}
	// Add up to 15% jitter so retries never herd.
	jitterWindow := int64(delay) / 7
	if jitterWindow > 0 {
		delay += time.Duration(rand.Int64N(jitterWindow))
	}
	return delay
}

func cloneLeaderboard(in LeaderboardResponse) LeaderboardResponse {
	out := in
	if in.End != nil {
		v := *in.End
		out.End = &v
	}
	out.Entries = make([]LeaderboardEntry, len(in.Entries))
	copy(out.Entries, in.Entries)
	return out
}

// utcDayStart is the UTC midnight that opened t's day.
func utcDayStart(t time.Time) time.Time {
	return t.UTC().Truncate(24 * time.Hour)
}
