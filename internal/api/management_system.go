package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"runtime"
	"sync"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/release"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
	"github.com/oh-my-cpa/oh-my-cpa/internal/security"
	"github.com/oh-my-cpa/oh-my-cpa/internal/statecoord"
)

// ReleaseManager is the release-observation surface the system page reads. It is an
// interface so the handler can be built without one - tests, and a deployment that
// disabled checking - and every read then reports "not checked yet" rather than
// failing the page.
type ReleaseManager interface {
	Status(ctx context.Context, product, runningVersion string) (release.ProductStatus, error)
	Releases(ctx context.Context, product, runningVersion string) (release.MergedLog, error)
	Check(ctx context.Context, product string) (release.Comparison, error)
	// CheckReportingFreshness also reports whether the feed was actually read, so the caller
	// can distinguish a real check from an answer served by the floor.
	CheckReportingFreshness(ctx context.Context, product string) (bool, error)
	// ResetCheckFloor allows the next Check or CheckReportingFreshness call per product to
	// bypass CheckFloor once, used after GitHub credentials or outbound routing change.
	ResetCheckFloor()
	Products() []release.Product
	// Stargazers answers the project's star count; mayFetch permits spending a request.
	Stargazers(ctx context.Context, mayFetch bool) (int64, bool)
}

// SystemRepositoryDTO is what the shell's repository link shows beside its icon.
type SystemRepositoryDTO struct {
	// StargazersCount is null until a read has succeeded, which the link renders as
	// no count at all rather than as zero.
	StargazersCount *int64 `json:"stargazers_count"`
}

// SystemInfoDTO is the System Information page's payload.
//
// Every field here is a DTO allowlist entry: adding one is a deliberate change to
// what the console may see, which is why the struct is written out rather than
// marshalled from internal types.
type SystemInfoDTO struct {
	OMCVersion SystemProductVersionDTO `json:"omc_version"`
	CPAVersion SystemProductVersionDTO `json:"cpa_version"`

	// UpdateCheckOnPageLoad tells the page whether it may check when it is opened. The server
	// answers this rather than the page guessing, because the switch exists precisely so an
	// operator can stop page visits from spending requests, and a page that checked anyway would
	// defeat it. The manual button is unaffected and always available.
	UpdateCheckOnPageLoad bool `json:"update_check_on_page_load"`

	UptimeSeconds int64 `json:"uptime_seconds"`

	Database SystemDatabaseDTO `json:"database"`
	CPA      SystemCPADTO      `json:"cpa"`
	// Collector reports the usage pipeline.
	Collector SystemCollectorDTO `json:"collector"`
	// DataVolumes are record counts, so a size can be read against the data behind it.
	DataVolumes SystemDataVolumesDTO `json:"data_volumes"`
	// Maintenance is the running or last maintenance job. It is served from memory,
	// so it stays readable while a job holds the database.
	Maintenance SystemMaintenanceStatusDTO `json:"maintenance"`
	// MaintenanceAdmission states what VACUUM would need, before it is run.
	MaintenanceAdmission SystemMaintenanceAdmissionDTO `json:"maintenance_admission"`
	Runtime              SystemRuntimeDTO              `json:"runtime"`
}

// SystemProductVersionDTO is one product's version answer.
//
// The state is a string rather than a pair of booleans because "the running build is
// a development build, so no comparison is possible" is a third answer that a
// boolean cannot carry, and reporting it as "up to date" would be a claim the data
// does not support.
type SystemProductVersionDTO struct {
	Product string `json:"product"`
	// RunningVersion is what is running here; empty when the gateway never reported
	// one, which is different from a version that could not be parsed.
	RunningVersion string `json:"running_version"`
	LatestVersion  string `json:"latest_version"`
	State          string `json:"state"`
	Reason         string `json:"reason,omitempty"`
	Repository     string `json:"repository"`
	RepositoryURL  string `json:"repository_url"`
	// CheckedAtMS is when the stored index was last read successfully.
	CheckedAtMS *int64 `json:"checked_at_ms"`
	// AttemptedAtMS is when a check was last tried, successful or not, so the page can
	// say a failure is recent without pretending the data is.
	AttemptedAtMS *int64 `json:"attempted_at_ms"`
	CheckError    string `json:"check_error"`
	Checking      bool   `json:"checking"`
	MergeCount    int    `json:"merge_count"`
	// RangeComplete is false when the release walk stopped early.
	RangeComplete bool `json:"range_complete"`
	// NotesAvailable is false when this process holds no release notes, which is the
	// normal state after a restart.
	NotesAvailable bool `json:"notes_available"`
}

// SystemDatabaseDTO reports the database's own description of itself.
type SystemDatabaseDTO struct {
	Status string `json:"status"`
	Driver string `json:"driver"`
	// JournalMode is observed, not assumed. WALMode is derived from it, which is why
	// the page can no longer claim a mode the database is not in.
	JournalMode string `json:"journal_mode"`
	WALMode     bool   `json:"wal_mode"`
	// Synchronous, ForeignKeys and BusyTimeoutMS are null when the connection did not
	// answer for them, rather than defaulted to a value nobody measured.
	Synchronous   *int64 `json:"synchronous"`
	ForeignKeys   *int64 `json:"foreign_keys"`
	BusyTimeoutMS *int64 `json:"busy_timeout_ms"`
	SchemaVersion int64  `json:"schema_version"`
	PageSize      int64  `json:"page_size"`
	PageCount     int64  `json:"page_count"`
	// FreelistCount and FreePageBytes describe pages inside the file that later writes
	// reuse. They are never presented as reclaimable disk space.
	FreelistCount int64                  `json:"freelist_count"`
	UsedBytes     int64                  `json:"used_bytes"`
	FreePageBytes int64                  `json:"free_page_bytes"`
	Files         SystemDatabaseFilesDTO `json:"files"`
}

// SystemDatabaseFilesDTO reports each file separately, so a missing WAL is
// distinguishable from an empty one.
type SystemDatabaseFilesDTO struct {
	MainBytes  int64 `json:"main_bytes"`
	MainExists bool  `json:"main_exists"`
	WALBytes   int64 `json:"wal_bytes"`
	WALExists  bool  `json:"wal_exists"`
	SHMBytes   int64 `json:"shm_bytes"`
	SHMExists  bool  `json:"shm_exists"`
	TotalBytes int64 `json:"total_bytes"`
}

type SystemCPADTO struct {
	Status         string `json:"status"`
	EndpointMasked string `json:"endpoint_masked"`
	LatencyMS      int64  `json:"latency_ms"`
	// ServerID is CPA's deployment UUID (distinct from any Home node ID),
	// omitted when the gateway is offline or predates CPA v8.1.0.
	ServerID string `json:"server_id,omitempty"`
}

type SystemCollectorDTO struct {
	Status   string `json:"status"`
	Mode     string `json:"mode"`
	GapCount int    `json:"gap_count"`
}

// SystemDataVolumesDTO counts what is stored.
type SystemDataVolumesDTO struct {
	UsageEvents  int64  `json:"usage_events"`
	ErrorEvents  int64  `json:"error_events"`
	InboxPending int64  `json:"inbox_pending"`
	FirstEventMS *int64 `json:"first_event_ms"`
	LastEventMS  *int64 `json:"last_event_ms"`
	AuditEvents  int64  `json:"audit_events"`
	// Null when the gateway could not be reached: a count that could not be read is
	// not zero credentials.
	Credentials *int `json:"credentials"`
	Providers   *int `json:"providers"`
	Plugins     *int `json:"plugins"`
}

type SystemMaintenanceStatusDTO struct {
	Action string `json:"action"`
	// JobID identifies one admitted job for the life of the process, monotonically. A reader uses it
	// to tell a later job from an earlier one, which the start time cannot promise: it is the wall
	// clock, so two jobs can share a millisecond and a synchronised clock can step backwards.
	JobID           int64 `json:"job_id"`
	Running         bool  `json:"running"`
	StartedAtMS     int64 `json:"started_at_ms"`
	FinishedAtMS    int64 `json:"finished_at_ms"`
	SizeBeforeBytes int64 `json:"size_before_bytes"`
	SizeAfterBytes  int64 `json:"size_after_bytes"`
	ReclaimedBytes  int64 `json:"reclaimed_bytes"`
	// Incomplete distinguishes "the statement ran" from "it did its job": SQLite does
	// not error when a checkpoint is blocked. IncompleteReason is a code the console
	// words: "reader_blocked" or "log_not_truncated".
	Incomplete       bool   `json:"incomplete"`
	IncompleteReason string `json:"incomplete_reason"`
	// Checkpoint is SQLite's own result row, null when it was never read.
	Checkpoint *SystemCheckpointCountsDTO `json:"checkpoint"`
	Error      string                     `json:"error"`
}

type SystemCheckpointCountsDTO struct {
	LogFrames          int64 `json:"log_frames"`
	CheckpointedFrames int64 `json:"checkpointed_frames"`
}

type SystemMaintenanceAdmissionDTO struct {
	Action         string `json:"action"`
	RequiredBytes  int64  `json:"required_bytes"`
	AvailableBytes int64  `json:"available_bytes"`
	Allowed        bool   `json:"allowed"`
	Reason         string `json:"reason"`
}

type SystemRuntimeDTO struct {
	GoVersion     string `json:"go_version"`
	OSArch        string `json:"os_arch"`
	PID           int    `json:"pid"`
	StartedAtMS   int64  `json:"started_at_ms"`
	NumGoroutines int    `json:"num_goroutines"`
	AllocMB       uint64 `json:"alloc_mb"`
	SysMB         uint64 `json:"sys_mb"`
	NumGC         uint32 `json:"num_gc"`
}

// SystemReleasesDTO is one product's merged change log.
//
// Release bodies are served here and nowhere else, and they are held only in this
// process's memory. That is why BodyAvailable is reported per entry: after a restart
// the index still names the versions while the notes are unavailable, and the page
// says so instead of rendering an empty log as if nothing changed.
type SystemReleasesDTO struct {
	Product        string                  `json:"product"`
	Repository     string                  `json:"repository"`
	RepositoryURL  string                  `json:"repository_url"`
	RunningVersion string                  `json:"running_version"`
	LatestVersion  string                  `json:"latest_version"`
	State          string                  `json:"state"`
	Reason         string                  `json:"reason,omitempty"`
	RangeComplete  bool                    `json:"range_complete"`
	CheckedAtMS    *int64                  `json:"checked_at_ms"`
	AttemptedAtMS  *int64                  `json:"attempted_at_ms"`
	CheckError     string                  `json:"check_error"`
	Checking       bool                    `json:"checking"`
	Releases       []SystemReleaseEntryDTO `json:"releases"`
}

type SystemReleaseEntryDTO struct {
	Tag           string `json:"tag"`
	Name          string `json:"name"`
	PublishedAtMS int64  `json:"published_at_ms"`
	Prerelease    bool   `json:"prerelease"`
	// Body is untrusted remote Markdown. The frontend renders it without raw HTML and
	// without loading remote images.
	Body          string `json:"body"`
	HTMLURL       string `json:"html_url"`
	InRange       bool   `json:"in_range"`
	BodyAvailable bool   `json:"body_available"`
}

// SystemCheckUpdatesResponseDTO reports refreshed version comparisons and cache usage.
type SystemCheckUpdatesResponseDTO struct {
	OMCVersion      SystemProductVersionDTO `json:"omc_version"`
	CPAVersion      SystemProductVersionDTO `json:"cpa_version"`
	ServedFromCache bool                    `json:"served_from_cache"`
}

// getSystemInfo answers the whole page.
//
// @Summary Get system information and diagnostics summary
// @Description Return OMC/CPA version comparisons, database metrics, collector status, data volumes, maintenance state, and Go runtime stats.
// @Tags System
// @Produce json
// @Security CookieAuth
// @Success 200 {object} SystemInfoDTO
// @Failure 401 {object} ErrorResponseDTO
// @Router /v1/management/system [get]
func (h *Handler) getSystemInfo(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	ctx := request.Context()

	var uptime int64
	if !h.startTime.IsZero() {
		uptime = int64(time.Since(h.startTime).Seconds())
	}

	dto := SystemInfoDTO{
		UpdateCheckOnPageLoad: h.cfg.Release.AutoCheck,
		UptimeSeconds:         uptime,
		Maintenance:           h.maintenanceStatusDTO(),
		Runtime:               h.runtimeDTO(),
	}

	// The page is a set of independent reads, most of them round trips to the gateway, and
	// they used to run one after another - so the page waited for the sum of eight gateway
	// requests. The gateway client is resolved once and the reads run side by side; each
	// writes only its own variable, and they are assembled after the last one returns.
	gateway := h.systemGatewayClient(ctx)

	buildGatewayPart := func(loadCtx context.Context) (SystemInfoDTO, error) {
		var (
			wg             sync.WaitGroup
			cpaVersion     = "unknown"
			cpaServerID    string
			headerServerID string
			credentials    *int
			plugins        *int
			providers      *int
			volumes        SystemDataVolumesDTO
			res            = SystemInfoDTO{
				UpdateCheckOnPageLoad: h.cfg.Release.AutoCheck,
			}
		)
		run := func(read func()) {
			wg.Add(1)
			go func() {
				defer wg.Done()
				read()
			}()
		}
		run(func() { res.OMCVersion = h.productVersionDTO(loadCtx, release.ProductOMC, h.omcVersion()) })
		run(func() {
			// One read of the credential list answers reachability, latency, version
			// and server-identity headers, and credential count without issuing a
			// parallel second GET /v8/management/credentials call.
			cpaDTO, version, headerID, count := h.systemGatewayHealthAndCredentials(loadCtx, gateway)
			res.CPA = cpaDTO
			cpaVersion, headerServerID, credentials = version, headerID, count
			res.CPAVersion = h.productVersionDTO(loadCtx, release.ProductCPA, cpaVersion)
		})
		// On real CPA v8.1+ with an active StateCoordinator, every authenticated
		// response already stamps X-CPA-SERVER-ID in Middleware(); reuse that
		// passively observed identity instead of spending an extra /server/server-id
		// round trip. When StateCoordinator is absent (or no header was observed),
		// query /server/server-id directly.
		if h.stateCoord != nil && gateway.client != nil {
			if observed := gateway.client.ObservedServerID(); observed != "" {
				cpaServerID = observed
			}
		}
		if cpaServerID == "" && h.stateCoord == nil {
			run(func() { cpaServerID = gatewayServerID(loadCtx, gateway.client) })
		}
		run(func() {
			if gateway.client != nil {
				if snap, err := h.loadPluginsSnapshotWithClient(loadCtx, gateway.client); err == nil {
					count := snap.Total
					plugins = &count
					return
				}
			}
			plugins = gatewayPluginCount(loadCtx, gateway.client)
		})
		run(func() {
			if h.stateCoord != nil && gateway.client != nil {
				if env, err := statecoord.ProjectTyped(loadCtx, h.stateCoord, func(state projectedConfigState, _ uint64) (*int, error) {
					total, anyRead := 0, false
					for _, spec := range providerConfigFamilies {
						if state.FailedProviderFamilies[spec.Family] {
							continue
						}
						total += len(state.ConfigFamilies[spec.Family])
						anyRead = true
					}
					if !anyRead {
						return nil, nil
					}
					return &total, nil
				}); err == nil && env.Data != nil {
					providers = env.Data
					return
				}
			}
			providers = gatewayProviderCount(loadCtx, gateway.client)
		})
		run(func() { res.Database = h.databaseDTO(loadCtx) })
		run(func() { res.Collector = h.collectorDTO(loadCtx) })
		run(func() { volumes = h.localDataVolumesDTO(loadCtx) })
		wg.Wait()

		if cpaServerID == "" {
			cpaServerID = headerServerID
		}
		if cpaServerID == "" && h.stateCoord != nil && gateway.client != nil {
			cpaServerID = gatewayServerID(loadCtx, gateway.client)
		}
		res.CPA.ServerID = cpaServerID
		volumes.Credentials = credentials
		volumes.Plugins = plugins
		volumes.Providers = providers
		res.DataVolumes = volumes
		return res, nil
	}

	var computed SystemInfoDTO
	if h.readCaches != nil && gateway.client != nil {
		key := h.readCacheStateKey(
			h.readCaches.authFilesGen.Load(),
			h.readCaches.pluginGen.Load(),
			gateway.client.AuthFilesCacheGen(),
		) + "|" + gateway.client.CacheScope()
		var cacheErr error
		computed, cacheErr = h.readCaches.systemInfo.GetOrLoad(ctx, key, h.readCacheTTL(2*time.Second), buildGatewayPart)
		if cacheErr != nil && ctx.Err() != nil {
			return
		}
	} else {
		computed, _ = buildGatewayPart(ctx)
	}
	computed.UptimeSeconds = dto.UptimeSeconds
	computed.Maintenance = dto.Maintenance
	computed.MaintenanceAdmission = h.maintenanceAdmissionDTO(ctx)
	computed.Runtime = dto.Runtime
	writeJSON(writer, http.StatusOK, computed)
}

// systemGateway is the gateway as the system page reaches it: the masked endpoint it
// names and a client, which is nil when the instance is not configured or its key
// cannot be read. Every gateway read on the page goes through this one resolution.
type systemGateway struct {
	endpointMasked string
	client         *management.Client
}

func (h *Handler) systemGatewayClient(ctx context.Context) systemGateway {
	gateway := systemGateway{endpointMasked: "configured"}
	if h.repo == nil {
		return gateway
	}
	instance, err := h.repo.GetInstance(ctx, defaultInstanceID())
	if err != nil {
		return gateway
	}
	if instance.BaseURL != "" {
		gateway.endpointMasked = security.PublicURL(instance.BaseURL)
	}
	if client, err := h.clientForInstance(ctx, instance); err == nil {
		gateway.client = client
	}
	return gateway
}

// systemGatewayHealthAndCredentials reads the credential list once for gateway
// reachability, round-trip latency, version/server-identity headers, and the
// number of credentials it holds. A gateway that cannot be read reports
// "offline", "unknown", empty identity, and no count rather than zero.
func (h *Handler) systemGatewayHealthAndCredentials(ctx context.Context, g systemGateway) (SystemCPADTO, string, string, *int) {
	dto := SystemCPADTO{Status: "offline", EndpointMasked: g.endpointMasked}
	if g.client == nil {
		return dto, "unknown", "", nil
	}
	snap, err := h.readCachedAuthFilesSnapshot(ctx, g.client)
	if err != nil {
		return dto, "unknown", "", nil
	}
	dto.Status = "connected"
	dto.LatencyMS = snap.meta.Duration.Milliseconds()
	count := len(snap.files)
	return dto, safeVersionHeader(snap.meta.Header), management.SafeServerIDHeader(snap.meta.Header), &count
}

// gatewayServerID reads CPA's deployment identity from GET /v8/management/server/server-id.
// Gateways older than v8.1.0 answer 404, which leaves the identity absent rather than failing the page.
func gatewayServerID(ctx context.Context, client *management.Client) string {
	if client == nil {
		return ""
	}
	identity, _, err := client.ServerID(ctx)
	if err != nil {
		return ""
	}
	return identity.ServerID
}

func gatewayPluginCount(ctx context.Context, client *management.Client) *int {
	if client == nil {
		return nil
	}
	plugins, err := client.Plugins(ctx)
	if err != nil {
		return nil
	}
	count := len(plugins)
	return &count
}

// gatewayProviderCount counts providers the way the provider page does, from the config
// API-key families, so this number cannot disagree with the page it summarizes. On real
// CPA v8 gateways a single ConfigView answers all 7 families under one ConfigV8 lock;
// partial mock gateways fall back to parallel per-family reads.
func gatewayProviderCount(ctx context.Context, client *management.Client) *int {
	if client == nil {
		return nil
	}
	if client.HasStrongConfigViewETag() {
		if view, meta, err := client.ConfigView(ctx); err == nil {
			if apiKeysView, etag, ok := client.ResolveAuthoritativeAPIKeysView(ctx, view, meta.Header.Get("ETag")); ok {
				total, anyRead := 0, false
				for _, spec := range providerConfigFamilies {
					entries, famErr := management.EditableConfigAPIKeysFromView(apiKeysView, etag, spec.Family)
					if famErr != nil {
						continue
					}
					total += len(entries)
					anyRead = true
				}
				if anyRead {
					return &total
				}
			}
		}
	}
	counts := make([]int, len(providerConfigFamilies))
	isRead := make([]bool, len(providerConfigFamilies))
	var wg sync.WaitGroup
	for index, spec := range providerConfigFamilies {
		wg.Add(1)
		go func() {
			defer wg.Done()
			entries, err := client.EditableConfigAPIKeys(ctx, spec.Family)
			if err != nil {
				return
			}
			counts[index] = len(entries)
			isRead[index] = true
		}()
	}
	wg.Wait()
	total, anyRead := 0, false
	for index := range counts {
		if isRead[index] {
			total += counts[index]
			anyRead = true
		}
	}
	if !anyRead {
		return nil
	}
	return &total
}

// getSystemRepository serves the project's star count for the header link.
//
// The shell reads this on every page, so it never fails the way the page's own routes
// do: a handler built without the service, an offline deployment and a refused request
// all answer `200` with a null count, and the link stays a plain link. A page visit may
// spend the read only where the operator allows page visits to check for updates.
//
// @Summary Get repository stargazer count
// @Description Return the cached GitHub stargazer count for the shell repository link.
// @Tags System
// @Produce json
// @Security CookieAuth
// @Param If-None-Match header string false "ETag from a previous response"
// @Success 200 {object} SystemRepositoryDTO
// @Success 304 "Not Modified"
// @Failure 401 {object} ErrorResponseDTO
// @Router /v1/management/system/repository [get]
func (h *Handler) getSystemRepository(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	dto := SystemRepositoryDTO{}
	if h.release != nil {
		if count, isKnown := h.release.Stargazers(request.Context(), h.cfg.Release.AutoCheck); isKnown {
			dto.StargazersCount = &count
		}
	}
	h.writePrivateCachedJSON(writer, request, "system-repository", dto)
}

// SystemUpdatesDTO contains the observations used by the shell's update indicators.
type SystemUpdatesDTO struct {
	PluginUpdateAvailable bool                    `json:"plugin_update_available"`
	OMCVersion            SystemProductVersionDTO `json:"omc_version"`
	CPAVersion            SystemProductVersionDTO `json:"cpa_version"`
}

// getSystemUpdates serves the stored version answers without checking.
//
// The shell reads this on every page to mark System Information and Plugin Management.
// Background sweeps and page-owned checks refresh these observations; reading them
// never spends a feed request. Without a release service, the two product versions
// read as unchecked; plugin observations remain available independently.
//
// @Summary Get cached update indicators
// @Description Return stored OMC, CPA, and plugin update availability without triggering remote network checks.
// @Tags System
// @Produce json
// @Security CookieAuth
// @Param If-None-Match header string false "ETag from a previous response"
// @Success 200 {object} SystemUpdatesDTO
// @Success 304 "Not Modified"
// @Failure 401 {object} ErrorResponseDTO
// @Router /v1/management/system/updates [get]
func (h *Handler) getSystemUpdates(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	ctx := request.Context()
	omcDTO, omcOK := h.productVersionDTOWithStatus(ctx, release.ProductOMC, h.omcVersion())
	cpaVersion, cpaObsOK := h.observedCPAVersionWithStatus(ctx)
	cpaDTO, cpaOK := h.productVersionDTOWithStatus(ctx, release.ProductCPA, cpaVersion)
	dto := SystemUpdatesDTO{
		PluginUpdateAvailable: h.pluginIdentities.hasPendingUpdates(),
		OMCVersion:            omcDTO,
		CPAVersion:            cpaDTO,
	}
	if !omcOK || !cpaOK || !cpaObsOK {
		writeJSON(writer, http.StatusOK, dto)
		return
	}
	h.writePrivateCachedJSON(writer, request, "system-updates", dto)
}

// getSystemReleases serves one product's merged change log.
//
// @Summary Get product release notes
// @Description Return merged release entries and version comparison for OMC or CPA.
// @Tags System
// @Produce json
// @Security CookieAuth
// @Param product query string false "Product identifier" Enums(omc, cpa)
// @Param If-None-Match header string false "ETag from a previous response"
// @Success 200 {object} SystemReleasesDTO
// @Success 304 "Not Modified"
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/management/system/releases [get]
func (h *Handler) getSystemReleases(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	product := request.URL.Query().Get("product")
	if product == "" {
		product = release.ProductOMC
	}
	if h.release == nil {
		writeError(writer, http.StatusServiceUnavailable, "release checking is not configured")
		return
	}
	if _, ok := h.releaseProduct(product); !ok {
		writeError(writer, http.StatusBadRequest, "unknown release product")
		return
	}

	runningVersion := h.omcVersion()
	if product == release.ProductCPA {
		runningVersion = h.observedCPAVersion(request.Context())
	}
	log, err := h.release.Releases(request.Context(), product, runningVersion)
	if err != nil {
		writeError(writer, http.StatusInternalServerError, "could not read release notes")
		return
	}

	dto := SystemReleasesDTO{
		Product:        log.Product,
		Repository:     log.Repository,
		RepositoryURL:  log.RepositoryURL,
		RunningVersion: log.RunningVersion,
		LatestVersion:  log.LatestVersion,
		State:          log.Comparison.State,
		Reason:         log.Comparison.Why,
		RangeComplete:  log.RangeComplete,
		CheckedAtMS:    log.CheckedAtMS,
		AttemptedAtMS:  log.AttemptedAtMS,
		CheckError:     log.CheckError,
		Checking:       log.Checking,
		Releases:       make([]SystemReleaseEntryDTO, 0, len(log.Releases)),
	}
	for _, entry := range log.Releases {
		dto.Releases = append(dto.Releases, SystemReleaseEntryDTO{
			Tag:           entry.Tag,
			Name:          entry.Name,
			PublishedAtMS: entry.PublishedAtMS,
			Prerelease:    entry.Prerelease,
			Body:          entry.Body,
			HTMLURL:       entry.HTMLURL,
			InRange:       entry.InRange,
			BodyAvailable: entry.BodyAvailable,
		})
	}
	h.writePrivateCachedJSON(writer, request, "system-releases", dto)
}

// postSystemCheckUpdates reads the feed when `release.CheckFloor` allows it and answers with
// the resulting version states.
//
// @Summary Check for OMC and CPA updates
// @Description Poll release feeds (respecting freshness floor) and return updated OMC and CPA version states.
// @Tags System
// @Produce json
// @Security CookieAuth
// @Success 200 {object} SystemCheckUpdatesResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/management/system/check-updates [post]
func (h *Handler) postSystemCheckUpdates(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	ctx := request.Context()

	if h.release == nil {
		_ = h.recordAudit(request, "system.check_updates", "system", "release_feed", "unavailable", nil)
		writeError(writer, http.StatusServiceUnavailable, "release checking is not configured")
		return
	}
	// A check is a real read of the feed unless the floor says the last answer is still
	// fresh. Both products share the floor, so whether a request was spent is a property of
	// the pair rather than of one product.
	// Whether a request was spent is recorded before the error is considered, because a failed
	// attempt is still an attempt: reporting it as a cached answer would tell the operator the
	// page is showing a stored result when it actually tried the feed and was refused.
	servedFromCache := true
	for _, product := range h.release.Products() {
		read, err := h.release.CheckReportingFreshness(ctx, product.Key)
		if read {
			servedFromCache = false
		}
		if err != nil {
			// One product's failure is recorded in its own state and does not stop the other:
			// they have separate sources and separate reasons to fail.
			h.logger.Warn("release check failed", "product", product.Key, "error", err)
		}
	}

	response := SystemCheckUpdatesResponseDTO{
		OMCVersion:      h.productVersionDTO(ctx, release.ProductOMC, h.omcVersion()),
		CPAVersion:      h.productVersionDTO(ctx, release.ProductCPA, h.observedCPAVersion(ctx)),
		ServedFromCache: servedFromCache,
	}
	result := "checked"
	if servedFromCache {
		result = "cached"
	}
	_ = h.recordAudit(request, "system.check_updates", "system", "release_feed", result, nil)

	writeJSON(writer, http.StatusOK, response)
}

// systemMaintenanceActionDTO is the answer to a maintenance request.
type systemMaintenanceActionDTO struct {
	Maintenance SystemMaintenanceStatusDTO    `json:"maintenance"`
	Admission   SystemMaintenanceAdmissionDTO `json:"maintenance_admission"`
}

// getSystemMaintenance reports the current or last maintenance job.
//
// @Summary Get database maintenance status
// @Description Return the current or most recent SQLite maintenance job and vacuum admission check.
// @Tags System
// @Produce json
// @Security CookieAuth
// @Success 200 {object} systemMaintenanceActionDTO
// @Failure 401 {object} ErrorResponseDTO
// @Router /v1/management/system/maintenance [get]
func (h *Handler) getSystemMaintenance(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	writeJSON(writer, http.StatusOK, systemMaintenanceActionDTO{
		Maintenance: h.maintenanceStatusDTO(),
		Admission:   h.maintenanceAdmissionDTO(request.Context()),
	})
}

// postSystemMaintenanceCheckpoint runs a WAL-truncating checkpoint.
//
// @Summary Start SQLite WAL checkpoint
// @Description Admit and start an asynchronous SQLite WAL truncate checkpoint job.
// @Tags System
// @Produce json
// @Security CookieAuth
// @Success 202 {object} systemMaintenanceActionDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 409 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/management/system/maintenance/checkpoint [post]
func (h *Handler) postSystemMaintenanceCheckpoint(writer http.ResponseWriter, request *http.Request) {
	h.startMaintenance(writer, request, "checkpoint")
}

// postSystemMaintenanceVacuum rebuilds the database file.
//
// @Summary Start SQLite VACUUM rebuild
// @Description Admit and start an asynchronous SQLite VACUUM job to reclaim free pages after checking disk space.
// @Tags System
// @Produce json
// @Security CookieAuth
// @Success 202 {object} systemMaintenanceActionDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 409 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Failure 507 {object} ErrorResponseDTO
// @Router /v1/management/system/maintenance/vacuum [post]
func (h *Handler) postSystemMaintenanceVacuum(writer http.ResponseWriter, request *http.Request) {
	h.startMaintenance(writer, request, "vacuum")
}

// startMaintenance admits and launches one maintenance job.
//
// The ordering here is deliberate and load-bearing. Every database call this request
// makes happens BEFORE the job is started, and the response afterwards performs none at
// all. That is what keeps the response independent of the job: a request that wrote
// anything after admitting the job would be issuing a gated write while the job held
// the gate, so the operator's 202 would not arrive until the rebuild had finished - the
// status code would claim the job was accepted while the connection looked like it had
// hung. For the same reason the response carries the status the start returned instead
// of re-reading it.
//
// The audit records admission, which is what this request actually did. Completion is
// the job's own outcome, recorded by the service, because an admission that returns 202
// is not a successful rebuild.
func (h *Handler) startMaintenance(writer http.ResponseWriter, request *http.Request, action string) {
	writer.Header().Set("Cache-Control", "no-store")
	if h.maintenance == nil {
		writeError(writer, http.StatusServiceUnavailable, "maintenance is not available")
		return
	}

	// Admission is measured before the job begins, so the response can state what a
	// rebuild would need without a further database read.
	admission := h.maintenanceAdmissionDTO(request.Context())

	internalAction := repository.MaintenanceCheckpoint
	if action == "vacuum" {
		internalAction = repository.MaintenanceVacuum
	} else if action != "checkpoint" {
		writeError(writer, http.StatusBadRequest, "unknown maintenance action")
		return
	}

	// Reserve first, audit, and only then launch. The order is the whole point of the
	// split: the audit record is a database write, and a write issued after the job starts
	// would wait for the write gate the job holds, so the operator's 202 would not arrive
	// until the rebuild had finished.
	status, handle, err := h.maintenance.Reserve(request.Context(), internalAction)
	if err != nil {
		result := "failure"
		if errors.Is(err, repository.ErrMaintenanceRunning) {
			result = "conflict"
		}
		_ = h.recordAudit(request, "system.maintenance."+action, "database", action, result, nil)
		switch {
		case errors.Is(err, repository.ErrMaintenanceRunning):
			writeError(writer, http.StatusConflict, "a maintenance job is already running")
		case errors.Is(err, repository.ErrInsufficientDiskSpace):
			writeError(writer, http.StatusInsufficientStorage, err.Error())
		case errors.Is(err, repository.ErrMaintenanceClosed):
			writeError(writer, http.StatusServiceUnavailable, "maintenance is shutting down")
		default:
			writeError(writer, http.StatusInternalServerError, "could not start the maintenance job")
		}
		return
	}

	if auditErr := h.recordAudit(request, "system.maintenance."+action, "database", action, "admitted", nil); auditErr != nil {
		// Fail closed. An operator action against the database that leaves no audit record
		// is not admitted at all, and the reservation is unwound so the page does not
		// report a job that will never run.
		h.maintenance.Release(request.Context(), handle)
		writeError(writer, http.StatusInternalServerError, "could not record the maintenance admission")
		return
	}

	if launchErr := h.maintenance.Launch(request.Context(), handle); launchErr != nil {
		h.maintenance.Release(request.Context(), handle)
		writeError(writer, http.StatusInternalServerError, "could not start the maintenance job")
		return
	}

	writeJSON(writer, http.StatusAccepted, systemMaintenanceActionDTO{
		Maintenance: maintenanceStatusToDTO(status),
		Admission:   admission,
	})
}

// omcVersion is the version this process was built as.
func (h *Handler) omcVersion() string {
	if version := h.cfg.Version; version != "" {
		return version
	}
	// An unset build version is unknown rather than a plausible-looking default: a
	// fabricated "v0.1.0" would be compared against the release feed and reported as
	// far behind, which is a wrong answer dressed as a precise one.
	return "unknown"
}

// observedCPAVersion reads the gateway's own version.
//
// This is fetched independently of any release check, and deliberately so: the
// gateway's running version is a fact about the gateway, and the previous
// implementation only learned it from the response headers of an
// internet-dependent version lookup, so a deployment that could not reach GitHub
// could not say which gateway version it was running.
func (h *Handler) observedCPAVersion(ctx context.Context) string {
	version, _ := h.observedCPAVersionWithStatus(ctx)
	return version
}

// observedCPAVersionWithStatus returns ok=false when reading the instance, client,
// or credential snapshot fails, distinguishing an upstream failure from an ordinary
// response that simply omits the version header.
func (h *Handler) observedCPAVersionWithStatus(ctx context.Context) (string, bool) {
	if h.repo == nil {
		return "unknown", false
	}
	instance, err := h.repo.GetInstance(ctx, defaultInstanceID())
	if err != nil {
		return "unknown", false
	}
	client, err := h.clientForInstance(ctx, instance)
	if err != nil {
		return "unknown", false
	}
	// The version is reported on this endpoint's response headers, and reading it here
	// shares the coalesced credential-list snapshot used by concurrent reads.
	snap, err := h.readCachedAuthFilesSnapshot(ctx, client)
	if err != nil {
		return "unknown", false
	}
	return safeVersionHeader(snap.meta.Header), true
}

// peekObservedCPAVersion reads the gateway version strictly from an already-warm
// auth-files read cache without issuing any upstream CPA network request, suitable
// for non-blocking HTML bootstrap assembly.
func (h *Handler) peekObservedCPAVersion(ctx context.Context) string {
	if h == nil || h.repo == nil || h.readCaches == nil {
		return "unknown"
	}
	instance, err := h.repo.GetInstance(ctx, defaultInstanceID())
	if err != nil {
		return "unknown"
	}
	client, err := h.clientForInstance(ctx, instance)
	if err != nil || client == nil {
		return "unknown"
	}
	key := h.readCacheStateKey(h.readCaches.authFilesGen.Load(), client.AuthFilesCacheGen()) + "|" + client.CacheScope()
	if snap, ok := h.readCaches.authFiles.Peek(key); ok {
		return safeVersionHeader(snap.meta.Header)
	}
	return "unknown"
}

// productVersionDTO assembles one product's card.
func (h *Handler) productVersionDTO(ctx context.Context, product, runningVersion string) SystemProductVersionDTO {
	dto, _ := h.productVersionDTOWithStatus(ctx, product, runningVersion)
	return dto
}

// productVersionDTOWithStatus assembles one product's card and returns ok=false
// only when reading release status from local storage fails (an ordinary stored
// failed-check outcome still returns ok=true so healthy reads stay cacheable).
func (h *Handler) productVersionDTOWithStatus(ctx context.Context, product, runningVersion string) (SystemProductVersionDTO, bool) {
	dto := SystemProductVersionDTO{
		Product:        product,
		RunningVersion: runningVersion,
		State:          release.UpdateIndeterminate,
		Reason:         release.ReasonNoData,
		Checking:       false,
		RangeComplete:  true,
	}
	if h.release == nil {
		return dto, true
	}
	status, err := h.release.Status(ctx, product, runningVersion)
	if err != nil {
		return dto, false
	}
	dto.LatestVersion = status.LatestVersion
	dto.State = status.Comparison.State
	dto.Reason = status.Comparison.Why
	dto.Repository = status.Repository
	dto.RepositoryURL = status.RepositoryURL
	dto.CheckedAtMS = status.CheckedAtMS
	dto.AttemptedAtMS = status.AttemptedAtMS
	dto.CheckError = status.CheckError
	dto.Checking = status.Checking
	dto.MergeCount = status.MergeCount
	dto.RangeComplete = status.RangeComplete
	dto.NotesAvailable = status.NotesAvailable
	return dto, true
}

func (h *Handler) releaseProduct(product string) (release.Product, bool) {
	if h.release == nil {
		return release.Product{}, false
	}
	for _, candidate := range h.release.Products() {
		if candidate.Key == product {
			return candidate, true
		}
	}
	return release.Product{}, false
}

// databaseDTO reports what the database says about itself.
func (h *Handler) databaseDTO(ctx context.Context) SystemDatabaseDTO {
	dto := SystemDatabaseDTO{Driver: "sqlite", Status: "error"}
	if h.repo == nil || h.repo.SQL() == nil || h.repo.SQL().PingContext(ctx) != nil {
		return dto
	}
	dto.Status = "ok"

	footprint := h.repo.ReadFileFootprint()
	dto.Files = SystemDatabaseFilesDTO{
		MainBytes:  footprint.MainBytes,
		MainExists: footprint.MainExists,
		WALBytes:   footprint.WALBytes,
		WALExists:  footprint.WALExists,
		SHMBytes:   footprint.SHMBytes,
		SHMExists:  footprint.SHMExists,
		TotalBytes: footprint.TotalBytes,
	}

	facts, err := h.repo.ReadDatabaseFacts(ctx)
	if err != nil {
		// The page still has the file sizes, which are measured directly. Reporting the
		// pragma set as absent is the honest answer when the database did not answer.
		return dto
	}
	dto.JournalMode = facts.JournalMode
	dto.WALMode = facts.WALEnabled()
	dto.Synchronous = facts.Synchronous
	dto.ForeignKeys = facts.ForeignKeys
	dto.BusyTimeoutMS = facts.BusyTimeout
	dto.SchemaVersion = facts.SchemaVersion
	dto.PageSize = facts.PageSize
	dto.PageCount = facts.PageCount
	dto.FreelistCount = facts.FreelistCount
	dto.UsedBytes = facts.UsedBytes()
	dto.FreePageBytes = facts.FreePageBytes()
	return dto
}

func (h *Handler) runtimeDTO() SystemRuntimeDTO {
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	var startedAtMS int64
	if !h.startTime.IsZero() {
		startedAtMS = h.startTime.UnixMilli()
	}
	return SystemRuntimeDTO{
		GoVersion:     runtime.Version(),
		OSArch:        runtime.GOOS + "/" + runtime.GOARCH,
		PID:           processID(),
		StartedAtMS:   startedAtMS,
		NumGoroutines: runtime.NumGoroutine(),
		AllocMB:       mem.Alloc / (1024 * 1024),
		SysMB:         mem.Sys / (1024 * 1024),
		NumGC:         mem.NumGC,
	}
}

func (h *Handler) collectorDTO(ctx context.Context) SystemCollectorDTO {
	status := "disabled"
	if h.cfg.Usage.Enabled {
		status = "active"
	}
	mode := h.cfg.Usage.Mode
	if mode == "" {
		mode = "auto"
	}
	gaps := 0
	if h.repo != nil {
		if recorded, err := h.repo.ListIngestGaps(ctx, "", 100); err == nil {
			gaps = len(recorded)
		}
	}
	return SystemCollectorDTO{Status: status, Mode: mode, GapCount: gaps}
}

// localDataVolumesDTO is the record counts this database holds. The gateway-side counts
// are read beside it by getSystemInfo.
func (h *Handler) localDataVolumesDTO(ctx context.Context) SystemDataVolumesDTO {
	dto := SystemDataVolumesDTO{}
	if h.repo == nil {
		return dto
	}
	volumes, err := h.repo.ReadDataVolumes(ctx)
	if err == nil {
		dto.UsageEvents = volumes.UsageEvents
		dto.ErrorEvents = volumes.ErrorEvents
		dto.InboxPending = volumes.InboxPending
		dto.FirstEventMS = volumes.FirstEventMS
		dto.LastEventMS = volumes.LastEventMS
		dto.AuditEvents = volumes.AuditEvents
	}
	return dto
}

func (h *Handler) maintenanceStatusDTO() SystemMaintenanceStatusDTO {
	if h.maintenance == nil {
		return SystemMaintenanceStatusDTO{}
	}
	return maintenanceStatusToDTO(h.maintenance.Status())
}

func maintenanceStatusToDTO(status repository.MaintenanceStatus) SystemMaintenanceStatusDTO {
	return SystemMaintenanceStatusDTO{
		Action:           status.Action,
		JobID:            status.JobID,
		Running:          status.Running,
		StartedAtMS:      status.StartedAtMS,
		FinishedAtMS:     status.FinishedAtMS,
		SizeBeforeBytes:  status.SizeBeforeBytes,
		SizeAfterBytes:   status.SizeAfterBytes,
		ReclaimedBytes:   status.ReclaimedBytes,
		Incomplete:       status.Incomplete,
		IncompleteReason: status.IncompleteReason,
		Checkpoint:       checkpointCountsToDTO(status.Checkpoint),
		Error:            status.Error,
	}
}

func checkpointCountsToDTO(counts *repository.CheckpointCounts) *SystemCheckpointCountsDTO {
	if counts == nil {
		return nil
	}
	return &SystemCheckpointCountsDTO{LogFrames: counts.LogFrames, CheckpointedFrames: counts.CheckpointedFrames}
}

// maintenanceAdmissionDTO states what VACUUM would need before it is started.
//
// The page shows this in the confirmation so the operator sees the requirement -
// SQLite documents up to twice the database file - rather than discovering it as a
// failure. The numbers are measured, and a measurement that is unavailable is
// reported as not allowed with the reason, never as a zero requirement.
func (h *Handler) maintenanceAdmissionDTO(ctx context.Context) SystemMaintenanceAdmissionDTO {
	dto := SystemMaintenanceAdmissionDTO{Action: "vacuum"}
	if h.maintenance == nil {
		dto.Reason = "maintenance is not available"
		return dto
	}
	admission := h.maintenance.Admission()
	dto.RequiredBytes = admission.RequiredBytes
	dto.AvailableBytes = admission.AvailableBytes
	dto.Allowed = admission.Allowed
	dto.Reason = admission.Reason
	return dto
}

// processID reports the running process id, so an operator reading a log line can
// match it to the process that served this page.
func processID() int { return os.Getpid() }

// getSystemDiagnostics exports a redacted bundle.
//
// It stays deliberately small and free of credentials: identifiers, versions,
// runtime numbers and the audit tail, with no key material, no tokens and no
// request content. The demo refuses this route because a bundle is a file that
// leaves the process.
//
// @Summary Export redacted system diagnostics
// @Description Download a credential-free JSON diagnostics bundle covering versions, runtime stats, database geometry, and recent audit events.
// @Tags System
// @Produce json
// @Security CookieAuth
// @Success 200 {file} binary
// @Failure 401 {object} ErrorResponseDTO
// @Router /v1/management/system/diagnostics [get]
func (h *Handler) getSystemDiagnostics(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	writer.Header().Set("Content-Type", "application/json; charset=utf-8")
	writer.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="omc-diagnostics-%d.json"`, time.Now().Unix()))

	ctx := request.Context()
	_ = h.recordAudit(request, "system.diagnostics", "system", "redacted_bundle", "success", nil)

	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)

	uptime := float64(0)
	if !h.startTime.IsZero() {
		uptime = time.Since(h.startTime).Seconds()
	}
	// One snapshot of the database, reused below. Reading it three times meant three pings and
	// three footprint measurements for one export, and the values could disagree with each other
	// if a job happened to run between them.
	database := h.databaseDTO(ctx)
	facts, factsErr := h.repo.ReadDatabaseFacts(ctx)
	footprint := h.repo.ReadFileFootprint()

	schemaVersion := int64(0)
	if factsErr == nil {
		schemaVersion = facts.SchemaVersion
	}

	gateway := h.systemGatewayClient(ctx)
	_, cpaVersion, headerServerID, _ := h.systemGatewayHealthAndCredentials(ctx, gateway)
	cpaServerID := gatewayServerID(ctx, gateway.client)
	if cpaServerID == "" {
		cpaServerID = headerServerID
	}

	diagnostics := map[string]any{
		"generated_at":   time.Now().UTC().Format(time.RFC3339),
		"omc_version":    h.omcVersion(),
		"cpa_version":    cpaVersion,
		"schema_version": schemaVersion,
		"runtime": map[string]any{
			"go_version":     runtime.Version(),
			"os":             runtime.GOOS,
			"arch":           runtime.GOARCH,
			"goroutines":     runtime.NumGoroutine(),
			"alloc_mb":       mem.Alloc / (1024 * 1024),
			"sys_mb":         mem.Sys / (1024 * 1024),
			"uptime_seconds": uptime,
		},
		"database": func() map[string]any {
			// The bundle is where the page's removed detail lives. The page answers "how much
			// disk, and in what mode" because that is what a gateway operator reads at a
			// glance; the file's internal geometry, its free-page accounting and the
			// connection's own settings are diagnostic facts, so they belong in the artifact
			// someone opens when they are actually diagnosing something.
			detail := map[string]any{
				"driver":       "sqlite",
				"status":       database.Status,
				"total_bytes":  footprint.TotalBytes,
				"main_bytes":   footprint.MainBytes,
				"wal_bytes":    footprint.WALBytes,
				"shm_bytes":    footprint.SHMBytes,
				"journal_mode": database.JournalMode,
			}
			if factsErr == nil {
				detail["schema_version"] = facts.SchemaVersion
				detail["page_size"] = facts.PageSize
				detail["page_count"] = facts.PageCount
				detail["auto_vacuum"] = facts.AutoVacuum
				detail["freelist_count"] = facts.FreelistCount
				detail["free_page_bytes"] = facts.FreePageBytes()
				detail["used_bytes"] = facts.UsedBytes()
				// A setting the connection declined to answer stays absent rather than being
				// reported as a value nobody measured.
				if facts.Synchronous != nil {
					detail["synchronous"] = *facts.Synchronous
				}
				if facts.ForeignKeys != nil {
					detail["foreign_keys"] = *facts.ForeignKeys
				}
				if facts.BusyTimeout != nil {
					detail["busy_timeout_ms"] = *facts.BusyTimeout
				}
				if facts.CacheSize != nil {
					detail["cache_size"] = *facts.CacheSize
				}
				if facts.MmapSize != nil {
					detail["mmap_size"] = *facts.MmapSize
				}
			}
			return detail
		}(),
		"collector": map[string]any{
			"enabled": h.cfg.Usage.Enabled,
			"mode":    h.cfg.Usage.Mode,
		},
	}
	if cpaServerID != "" {
		diagnostics["cpa_server_id"] = cpaServerID
	}

	if h.repo != nil {
		if events, err := h.repo.ListAuditEvents(ctx, 50); err == nil {
			var safeEvents []map[string]any
			for _, e := range events {
				safeEvents = append(safeEvents, map[string]any{
					"time_ms":     e.OccurredAtMS,
					"action":      e.Action,
					"target_type": e.TargetType,
					"result":      e.Result,
				})
			}
			diagnostics["recent_audits"] = safeEvents
		}
		if gaps, err := h.repo.ListIngestGaps(ctx, "", 20); err == nil {
			var safeGaps []map[string]any
			for _, g := range gaps {
				safeGaps = append(safeGaps, map[string]any{
					"started_at_ms": g.StartedAtMS,
					"ended_at_ms":   g.EndedAtMS,
					"reason_code":   g.ReasonCode,
					"summary":       g.Summary,
				})
			}
			diagnostics["recent_ingest_gaps"] = safeGaps
		}
	}

	writeJSON(writer, http.StatusOK, diagnostics)
}
