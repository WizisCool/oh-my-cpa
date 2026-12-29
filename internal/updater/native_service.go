package updater

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/release"
	"github.com/oh-my-cpa/oh-my-cpa/internal/security"
)

// NativeOptions configures a NativeService, used both in-process by a native OMC
// installation and by standalone `oh-my-cpa updater serve --mode native`.
type NativeOptions struct {
	Logger *slog.Logger
	Timing Timing
	// PublicKey verifies OMC release manifests; empty disables OMC updates.
	PublicKey string
	// StateDir persists job.json, pending-verify.json, staging files, and helper binaries.
	StateDir string
	// OMCRepository and CPARepository pin the trusted GitHub repositories.
	OMCRepository string
	CPARepository string

	// OMC target configuration.
	ManageOMC         bool
	InProcessOMC      bool
	OMCDevBuild       bool
	OMCBinaryPath     string
	OMCRunningVersion string
	OMCWorkDir        string
	OMCArgs           []string
	OMCDotEnvPath     string
	OMCDotEnvKeys     []string
	OMCHealthURL      string
	OMCRestartMode    string
	OMCServiceName    string
	OMCRestartCommand string
	OMCShutdown       func(exitCode int)

	// CPA target configuration.
	ManageCPA           bool
	AllowLocalDockerCPA bool
	LocalDockerEndpoint string
	CPAContainerName    string
	CPABaseURL          string
	CPAManagementKey    string
	CPATLSSkipVerify    bool
	CPABinaryPath       string
	CPAWorkDir          string
	CPAArgs             []string
	CPAReleaseVariant   string
	CPARestartMode      string
	CPAServiceName      string
	CPARestartCommand   string
	// ObservedCPAVersion supplies the running CPA version observed by OMC when available.
	ObservedCPAVersion func(ctx context.Context) string
	// RequireObservedCPAVersion refuses native CPA updates when running version cannot be read
	// (enabled in standalone `updater serve --mode native` so downgrade checks are never skipped).
	RequireObservedCPAVersion bool

	// ManifestBaseURL overrides https://github.com in tests.
	ManifestBaseURL string
	// HTTPTransport is used when no explicit proxy_url is provided (e.g. OMC's outbound transport).
	HTTPTransport http.RoundTripper
	// ControlToken authenticates HTTP requests when exposed via `updater serve --mode native`.
	ControlToken string
	// UpdaterVersion is reported in StatusResponse.
	UpdaterVersion string
}

// NativeService applies signed native OMC upgrades and checksum-verified native CPA
// upgrades with health verification and automatic rollback, and on non-containerised
// hosts can also manage a local Docker CPA container when no native CPA binary is found.
type NativeService struct {
	options   NativeOptions
	admitMu   sync.Mutex
	mu        sync.Mutex
	job       *Job
	busy      bool
	now       func() time.Time
	jobs      sync.WaitGroup
	dockerCPA *localDockerCPABackend

	writableCacheMu sync.Mutex
	writableCache   map[string]writableCacheEntry
}

type writableCacheEntry struct {
	writable  bool
	checkedAt time.Time
}

const writableCacheTTL = 30 * time.Second

// NewNativeService builds a NativeService.
func NewNativeService(options NativeOptions) *NativeService {
	if options.Logger == nil {
		options.Logger = slog.Default()
	}
	if options.Timing == (Timing{}) {
		options.Timing = DefaultTiming()
	}
	if strings.TrimSpace(options.OMCRepository) == "" {
		options.OMCRepository = "WizisCool/oh-my-cpa"
	}
	if strings.TrimSpace(options.CPARepository) == "" {
		options.CPARepository = "router-for-me/CLIProxyAPI"
	}
	if strings.TrimSpace(options.PublicKey) == "" {
		options.PublicKey = envOr(ENV_PUBLIC_KEY, releasePublicKey)
	}
	svc := &NativeService{
		options:       options,
		now:           time.Now,
		writableCache: make(map[string]writableCacheEntry),
	}
	if options.ManageCPA && options.AllowLocalDockerCPA {
		svc.dockerCPA = newLocalDockerCPABackend(options, svc.now)
	}
	if persisted := ReadNativeJob(options.StateDir); persisted != nil {
		svc.job = persisted
	}
	return svc
}

func (s *NativeService) isDirWritableCached(dir string, forceRefresh bool) bool {
	if strings.TrimSpace(dir) == "" {
		return false
	}
	now := s.now()
	if !forceRefresh {
		s.writableCacheMu.Lock()
		entry, ok := s.writableCache[dir]
		s.writableCacheMu.Unlock()
		if ok && now.Sub(entry.checkedAt) < writableCacheTTL {
			return entry.writable
		}
	}
	writable := isDirWritable(dir)
	s.writableCacheMu.Lock()
	s.writableCache[dir] = writableCacheEntry{writable: writable, checkedAt: now}
	s.writableCacheMu.Unlock()
	return writable
}

// Wait waits for any in-flight background update goroutine to exit.
func (s *NativeService) Wait() {
	s.jobs.Wait()
	if s.dockerCPA != nil {
		s.dockerCPA.Wait()
	}
}

// LastJob returns the current or most recent job, refreshing from job.json so stages
// written by the detached helper process are visible immediately.
func (s *NativeService) LastJob() *Job {
	diskJob := ReadNativeJob(s.options.StateDir)

	var nativeJob *Job
	s.mu.Lock()
	var memCopy *Job
	if s.job != nil {
		cp := *s.job
		memCopy = &cp
	}
	if diskJob != nil {
		if !s.busy || memCopy == nil || diskJob.ID == memCopy.ID {
			allowInstall := memCopy == nil ||
				(diskJob.ID == memCopy.ID && (diskJob.IsFinished() || stageRank(diskJob.Stage) >= stageRank(memCopy.Stage))) ||
				(!s.busy && diskJob.ID != memCopy.ID && diskJob.StartedAtMS > memCopy.StartedAtMS)
			if allowInstall {
				installed := *diskJob
				s.job = &installed
				cp := *diskJob
				nativeJob = &cp
			}
		}
	}
	if nativeJob == nil && memCopy != nil {
		nativeJob = memCopy
	}
	s.mu.Unlock()

	if s.dockerCPA == nil {
		return nativeJob
	}
	return selectLatestJob(nativeJob, s.dockerCPA.LastJob())
}

func stageRank(stage string) int {
	switch stage {
	case StagePulling:
		return 1
	case StageStopping:
		return 2
	case StageStarting:
		return 3
	case StageVerifying:
		return 4
	case StageDone, StageAlreadyCurrent, StageRolledBack, StageFailed:
		return 5
	default:
		return 0
	}
}

func (s *NativeService) setStage(stage string, mutate func(job *Job)) {
	s.mu.Lock()
	if s.job == nil {
		s.mu.Unlock()
		return
	}
	s.job.Stage = stage
	if mutate != nil {
		mutate(s.job)
	}
	if s.job.IsFinished() && s.job.FinishedAtMS == 0 {
		s.job.FinishedAtMS = s.now().UnixMilli()
	}
	snapshot := *s.job
	s.mu.Unlock()
	_ = WriteNativeJob(s.options.StateDir, snapshot)
}

// Status satisfies api.UpdateManager and backs GET /v1/status.
func (s *NativeService) Status(ctx context.Context) (StatusResponse, error) {
	return StatusResponse{
		UpdaterVersion:      s.options.UpdaterVersion,
		ProxyPullSupported:  true,
		DirectPullSupported: true,
		Products:            s.Targets(ctx),
		Job:                 s.LastJob(),
	}, nil
}

// Targets reports availability for managed native products.
func (s *NativeService) Targets(ctx context.Context) []Target {
	targets := make([]Target, 0, 2)
	if s.options.ManageOMC {
		targets = append(targets, s.resolveOMCTarget(false))
	}
	if s.options.ManageCPA {
		targets = append(targets, s.resolveCPATarget(ctx, false))
	}
	return targets
}

func (s *NativeService) resolveOMCBinaryPath() (string, error) {
	candidate := strings.TrimSpace(s.options.OMCBinaryPath)
	if candidate == "" {
		if !s.options.InProcessOMC {
			return "", errors.New("OMCPA_UPDATER_OMC_BINARY is not configured")
		}
		exe, err := os.Executable()
		if err != nil {
			return "", err
		}
		candidate = exe
	}
	if resolved, err := filepath.EvalSymlinks(candidate); err == nil && resolved != "" {
		candidate = resolved
	}
	abs, err := filepath.Abs(candidate)
	if err != nil {
		return candidate, nil
	}
	return abs, nil
}

func (s *NativeService) resolveOMCTarget(forceWriteCheck bool) Target {
	target := Target{
		Product:        ProductOMC,
		Mode:           ModeNative,
		RunningVersion: strings.TrimSpace(s.options.OMCRunningVersion),
		Action:         ActionUnavailable,
	}
	exePath, err := s.resolveOMCBinaryPath()
	if err != nil || exePath == "" {
		target.Reason = ReasonBinaryNotWritable
		return target
	}
	target.Image = filepath.Base(exePath)
	if !s.options.InProcessOMC && target.RunningVersion == "" {
		if probed, probeErr := probeOMCBinaryVersion(context.Background(), exePath); probeErr == nil {
			target.RunningVersion = probed
		}
	}
	if s.isOMCDevBuild(exePath, target.RunningVersion) {
		target.Reason = ReasonDevBuild
		return target
	}
	if strings.TrimSpace(s.options.PublicKey) == "" {
		target.Reason = ReasonSignatureUnavailable
		return target
	}
	if !s.isDirWritableCached(filepath.Dir(exePath), forceWriteCheck) {
		target.Reason = ReasonBinaryNotWritable
		return target
	}
	sup := resolveSupervision(os.Getpid(), s.options.InProcessOMC, s.options.OMCRestartMode, s.options.OMCServiceName, s.options.OMCRestartCommand)
	if sup.CannotRestartReason != "" {
		target.Reason = sup.CannotRestartReason
		return target
	}
	if !s.options.InProcessOMC {
		if sup.Mode != SupervisionCommand && strings.TrimSpace(s.options.OMCServiceName) == "" && strings.TrimSpace(s.options.OMCRestartCommand) == "" {
			// External native updater needs a service name or restart command to restart OMC.
			target.Reason = ReasonServiceRestartNotConfigured
			return target
		}
		if strings.TrimSpace(s.options.OMCHealthURL) == "" {
			target.Reason = ReasonServiceRestartNotConfigured
			return target
		}
		if target.RunningVersion == "" {
			target.Reason = ReasonBinaryNotWritable
			return target
		}
	}
	target.Action = ActionAvailable
	return target
}

// Update admits a native OMC or CPA upgrade and runs it asynchronously.
func (s *NativeService) Update(ctx context.Context, request UpdateRequest) (Job, error) {
	isDirect := strings.EqualFold(strings.TrimSpace(request.ProxyURL), DirectImageRoute)
	proxyURL := strings.TrimSpace(request.ProxyURL)
	if isDirect {
		proxyURL = ""
	}
	if proxyURL != "" {
		if _, err := ParseImagePullProxy(proxyURL); err != nil {
			return Job{}, &RefusedError{Status: http.StatusUnprocessableEntity, Code: "invalid_proxy", Message: err.Error()}
		}
	}

	s.admitMu.Lock()
	defer s.admitMu.Unlock()

	s.mu.Lock()
	nativeBusy := s.busy
	s.mu.Unlock()
	if nativeBusy || (s.dockerCPA != nil && s.dockerCPA.IsBusy()) {
		return Job{}, ErrBusy
	}

	switch request.Product {
	case ProductOMC:
		if !s.options.ManageOMC {
			return Job{}, &UnavailableError{Reason: ReasonBinaryNotWritable}
		}
		return s.startNativeOMC(ctx, []byte(request.Manifest), request.Signature, proxyURL, isDirect)
	case ProductCPA:
		if !s.options.ManageCPA {
			return Job{}, &UnavailableError{Reason: ReasonCPANotLocal}
		}
		if useDocker, listenerPID := s.shouldUseLocalDockerCPA(ctx); useDocker {
			return s.dockerCPA.Start(ctx, strings.TrimSpace(request.ProxyURL), listenerPID)
		}
		return s.startNativeCPA(ctx, strings.TrimSpace(request.TargetVersion), proxyURL, isDirect)
	default:
		return Job{}, fmt.Errorf("unknown product %q", request.Product)
	}
}

func (s *NativeService) isOMCDevBuild(exePath, runningVersion string) bool {
	if s.options.OMCDevBuild {
		return true
	}
	if s.options.InProcessOMC && IsDevExecutablePath(exePath) {
		return true
	}
	if running := strings.TrimSpace(runningVersion); running != "" {
		if _, err := release.ParseVersion(running); err != nil {
			return true
		}
	}
	return false
}

func (s *NativeService) shouldUseLocalDockerCPA(ctx context.Context) (bool, int) {
	if s.dockerCPA == nil {
		return false, 0
	}
	if strings.TrimSpace(s.options.CPAContainerName) != "" {
		return true, 0
	}
	if strings.TrimSpace(s.options.CPABinaryPath) != "" {
		return false, 0
	}
	disc := s.discoverCPA(ctx)
	if disc.Found {
		return false, 0
	}
	listenerPID := 0
	if disc.IsContainerListener {
		listenerPID = disc.PID
	}
	_, ok := s.dockerCPA.ResolveTarget(ctx, disc.IsContainerListener || isDockerProxyBinary(disc.ExePath), listenerPID)
	return ok, listenerPID
}

func (s *NativeService) buildDownloadClient(proxyURL string, isDirect bool) (*release.ManifestClient, error) {
	var transport http.RoundTripper
	switch {
	case proxyURL != "":
		parsed, err := ParseImagePullProxy(proxyURL)
		if err != nil {
			return nil, err
		}
		cloned := http.DefaultTransport.(*http.Transport).Clone()
		cloned.Proxy = http.ProxyURL(parsed)
		transport = cloned
	case isDirect:
		cloned := http.DefaultTransport.(*http.Transport).Clone()
		cloned.Proxy = nil
		transport = cloned
	case s.options.HTTPTransport != nil:
		transport = s.options.HTTPTransport
	default:
		transport = http.DefaultTransport
	}
	return release.NewManifestClientWithTransport(transport, s.options.ManifestBaseURL), nil
}

func (s *NativeService) startNativeOMC(ctx context.Context, manifest []byte, signature, proxyURL string, isDirect bool) (Job, error) {
	target := s.resolveOMCTarget(true)
	if target.Action != ActionAvailable {
		return Job{}, &UnavailableError{Reason: target.Reason}
	}
	verified, err := VerifyManifest(s.options.PublicKey, manifest, signature)
	if err != nil {
		return Job{}, err
	}
	runningVersion := strings.TrimSpace(target.RunningVersion)
	if !s.options.InProcessOMC && runningVersion == "" {
		return Job{}, errors.New("could not determine currently installed OMC version for standalone update")
	}
	if runningVersion != "" && release.CompareVersions(runningVersion, verified.Version).State == release.UpdateAhead {
		return Job{}, fmt.Errorf("the release manifest is for %s, older than the running %s", verified.Version, runningVersion)
	}
	asset, ok := verified.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok {
		return Job{}, &UnavailableError{Reason: ReasonManifestMissingNative}
	}
	exePath, err := s.resolveOMCBinaryPath()
	if err != nil {
		return Job{}, err
	}
	supervision := resolveSupervision(os.Getpid(), s.options.InProcessOMC, s.options.OMCRestartMode, s.options.OMCServiceName, s.options.OMCRestartCommand)
	if supervision.CannotRestartReason != "" {
		return Job{}, &UnavailableError{Reason: supervision.CannotRestartReason}
	}

	s.mu.Lock()
	if s.busy {
		s.mu.Unlock()
		return Job{}, ErrBusy
	}
	startedAt := s.now()
	job := &Job{
		ID:          fmt.Sprintf("%s-%d", ProductOMC, startedAt.UnixMilli()),
		Product:     ProductOMC,
		Stage:       StagePulling,
		FromVersion: runningVersion,
		ToVersion:   verified.Version,
		StartedAtMS: startedAt.UnixMilli(),
	}
	s.job = job
	s.busy = true
	admitted := *job
	s.mu.Unlock()
	_ = WriteNativeJob(s.options.StateDir, admitted)

	s.jobs.Add(1)
	go func() {
		defer s.jobs.Done()
		defer func() {
			s.mu.Lock()
			s.busy = false
			s.mu.Unlock()
		}()
		s.runNativeOMC(context.WithoutCancel(ctx), admitted, verified, asset, exePath, supervision, proxyURL, isDirect)
	}()
	return admitted, nil
}

func (s *NativeService) redactProxyError(err error, proxyURL string) string {
	secrets := []string{}
	if proxyURL != "" {
		secrets = append(secrets, proxyURL)
		if parsed, parseErr := url.Parse(proxyURL); parseErr == nil && parsed.User != nil {
			password, _ := parsed.User.Password()
			secrets = append(secrets, parsed.User.Username(), password)
		}
	}
	return security.RedactText(err.Error(), secrets...)
}

func (s *NativeService) runNativeOMC(
	ctx context.Context,
	job Job,
	verified Manifest,
	asset NativeAsset,
	exePath string,
	supervision SupervisionInfo,
	proxyURL string,
	isDirect bool,
) {
	logger := s.options.Logger.With("product", ProductOMC, "target_version", verified.Version)
	fail := func(err error) {
		msg := s.redactProxyError(err, proxyURL)
		logger.Error("native OMC update failed", "error", msg)
		s.setStage(StageFailed, func(j *Job) {
			j.ToVersion = j.FromVersion
			j.Error = msg
		})
	}

	if job.FromVersion != "" && release.CompareVersions(job.FromVersion, verified.Version).State == release.UpToDate {
		s.setStage(StageAlreadyCurrent, func(j *Job) { j.ToVersion = verified.Version })
		return
	}

	client, err := s.buildDownloadClient(proxyURL, isDirect)
	if err != nil {
		fail(err)
		return
	}
	stagingDir := filepath.Join(s.options.StateDir, "staging", job.ID)
	if err := os.MkdirAll(stagingDir, 0o700); err != nil {
		fail(fmt.Errorf("create staging directory: %w", err))
		return
	}
	archivePath := filepath.Join(stagingDir, asset.Asset)
	digest, size, err := client.DownloadAsset(ctx, s.options.OMCRepository, verified.Version, asset.Asset, archivePath, release.DefaultMaxArchiveBytes)
	if err != nil {
		fail(err)
		return
	}
	if digest != asset.SHA256 || size != asset.Size {
		_ = os.RemoveAll(stagingDir)
		fail(fmt.Errorf("downloaded archive checksum mismatch: got %s (%d bytes), expected %s (%d bytes)", digest, size, asset.SHA256, asset.Size))
		return
	}

	// Stage the extracted executable inside the target executable's own directory so
	// os.Rename is guaranteed to stay on the same filesystem/volume.
	stagedPath := filepath.Join(filepath.Dir(exePath), fmt.Sprintf(".omc-staged-%s%s", job.ID, filepath.Ext(exePath)))
	if err := ExtractBinaryFromArchive(archivePath, asset.Binary, stagedPath); err != nil {
		_ = os.RemoveAll(stagingDir)
		fail(err)
		return
	}
	cleanupStaged := func() {
		_ = removeFileRetry(stagedPath)
		_ = os.RemoveAll(stagingDir)
	}

	// Pre-flight probe: execute the staged binary before stopping the running server.
	if err := probeStagedOMCBinary(ctx, stagedPath, verified.Version); err != nil {
		cleanupStaged()
		fail(fmt.Errorf("verify staged executable: %w", err))
		return
	}

	backupPath := exePath + nativeBackupSuffix

	// Supervisor-managed native process (systemd, launchd, NSSM, WinSW): swap atomically
	// BEFORE exiting, record pending-verify.json for Layer 1 startup self-rollback, launch
	// an independent rollback monitor when HealthURL is configured so crashes/hangs before
	// Layer 1 still restore the backup within HealthTimeout, and exit for the supervisor.
	if supervision.Mode == SupervisionSupervisor && s.options.InProcessOMC {
		s.setStage(StageStopping, nil)
		var monitorPlanPath string
		if strings.TrimSpace(s.options.OMCHealthURL) != "" {
			launchedPlan, err := s.launchNativeApplyHelper(job, verified.Version, exePath, stagedPath, backupPath, supervision, true)
			if err != nil {
				cleanupStaged()
				fail(err)
				return
			}
			monitorPlanPath = launchedPlan
		}
		if err := WritePendingNativeVerify(s.options.StateDir, PendingNativeVerify{
			JobID:       job.ID,
			Product:     ProductOMC,
			ExePath:     exePath,
			BackupPath:  backupPath,
			FromVersion: job.FromVersion,
			ToVersion:   verified.Version,
			StartedAtMS: job.StartedAtMS,
		}); err != nil {
			if monitorPlanPath != "" {
				_ = removeFileRetry(monitorPlanPath)
			}
			cleanupStaged()
			fail(fmt.Errorf("persist startup verification state: %w", err))
			return
		}
		if err := swapExecutable(exePath, stagedPath, backupPath); err != nil {
			_ = removeFileRetry(nativePendingPath(s.options.StateDir))
			cleanupStaged()
			fail(err)
			return
		}
		_ = os.RemoveAll(stagingDir)
		s.setStage(StageStarting, nil)
		if s.options.OMCShutdown != nil {
			s.options.OMCShutdown(supervision.ExitCode)
		}
		return
	}

	// External native updater (not in-process): swap, restart, verify health & version,
	// and roll back with bounded timeouts and verified recovery.
	if !s.options.InProcessOMC {
		if strings.TrimSpace(s.options.OMCHealthURL) == "" {
			cleanupStaged()
			fail(errors.New("OMCPA_UPDATER_OMC_HEALTH_URL is required before replacing OMC"))
			return
		}
		s.setStage(StageStopping, nil)
		if err := swapExecutable(exePath, stagedPath, backupPath); err != nil {
			cleanupStaged()
			fail(err)
			return
		}
		rollbackExternal := func(cause error) {
			if restoreErr := restoreExecutable(exePath, backupPath); restoreErr != nil {
				_ = os.RemoveAll(stagingDir)
				combined := fmt.Errorf("%w; restore previous executable: %v", cause, restoreErr)
				s.setStage(StageFailed, func(j *Job) {
					j.ToVersion = j.FromVersion
					j.Error = security.RedactText(combined.Error())
				})
				return
			}
			rollbackCtx, cancelRollback := context.WithTimeout(ctx, 2*time.Minute)
			rbRestartErr := restartOSService(rollbackCtx, supervision)
			cancelRollback()
			if rbRestartErr != nil {
				_ = os.RemoveAll(stagingDir)
				combined := fmt.Errorf("%w; restart previous service: %v", cause, rbRestartErr)
				s.setStage(StageFailed, func(j *Job) {
					j.ToVersion = j.FromVersion
					j.Error = security.RedactText(combined.Error())
				})
				return
			}
			if rbHealthErr := waitForNativeHealth(ctx, s.options.OMCHealthURL, 60*time.Second, nil, job.FromVersion); rbHealthErr != nil {
				_ = os.RemoveAll(stagingDir)
				combined := fmt.Errorf("%w; previous service did not become healthy after rollback: %v", cause, rbHealthErr)
				s.setStage(StageFailed, func(j *Job) {
					j.ToVersion = j.FromVersion
					j.Error = security.RedactText(combined.Error())
				})
				return
			}
			_ = os.RemoveAll(stagingDir)
			s.setStage(StageRolledBack, func(j *Job) {
				j.ToVersion = j.FromVersion
				j.Error = security.RedactText(cause.Error())
			})
		}

		s.setStage(StageStarting, nil)
		restartCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		restartErr := restartOSService(restartCtx, supervision)
		cancel()
		if restartErr != nil {
			rollbackExternal(restartErr)
			return
		}
		s.setStage(StageVerifying, nil)
		if err := waitForNativeHealth(ctx, s.options.OMCHealthURL, s.options.Timing.HealthTimeout, nil, verified.Version); err != nil {
			rollbackExternal(err)
			return
		}
		_ = removeFileRetry(backupPath)
		_ = os.RemoveAll(stagingDir)
		s.setStage(StageDone, func(j *Job) { j.ToVersion = verified.Version })
		return
	}

	// Direct / custom-command in-process mode: hand off to a detached copy of the current
	// binary so the helper waits for clean shutdown, swaps on disk (including Windows lock
	// release), restarts in the original working directory, verifies health, and rolls back
	// automatically if the new binary fails to start.
	if _, err := s.launchNativeApplyHelper(job, verified.Version, exePath, stagedPath, backupPath, supervision, false); err != nil {
		cleanupStaged()
		fail(err)
		return
	}

	if supervision.Mode != SupervisionCommand {
		s.setStage(StageStopping, nil)
		if s.options.OMCShutdown != nil {
			s.options.OMCShutdown(0)
		}
	}
}

func (s *NativeService) launchNativeApplyHelper(
	job Job,
	targetVersion string,
	exePath, stagedPath, backupPath string,
	supervision SupervisionInfo,
	preSwapped bool,
) (string, error) {
	helperPath := filepath.Join(s.options.StateDir, nativeHelperName())
	if err := copyExecutableFile(exePath, helperPath); err != nil {
		return "", fmt.Errorf("prepare updater helper: %w", err)
	}
	planPath := filepath.Join(s.options.StateDir, fmt.Sprintf("plan-%s.json", job.ID))
	ackPath := filepath.Join(s.options.StateDir, fmt.Sprintf("ack-%s", job.ID))
	_ = removeFileRetry(ackPath)

	workDir := strings.TrimSpace(s.options.OMCWorkDir)
	if workDir == "" {
		workDir, _ = os.Getwd()
	}
	args := s.options.OMCArgs
	if len(args) == 0 {
		args = os.Args
	}
	plan := NativeApplyPlan{
		JobID:           job.ID,
		Product:         ProductOMC,
		StateDir:        s.options.StateDir,
		AckPath:         ackPath,
		TargetPID:       os.Getpid(),
		ExePath:         exePath,
		StagedPath:      stagedPath,
		BackupPath:      backupPath,
		WorkDir:         workDir,
		Args:            append([]string(nil), args...),
		DotEnvPath:      s.options.OMCDotEnvPath,
		DotEnvKeys:      append([]string(nil), s.options.OMCDotEnvKeys...),
		HealthURL:       s.options.OMCHealthURL,
		HealthTimeoutMS: s.options.Timing.HealthTimeout.Milliseconds(),
		PreSwapped:      preSwapped,
		Supervision:     supervision,
		FromVersion:     job.FromVersion,
		ToVersion:       targetVersion,
		StartedAtMS:     job.StartedAtMS,
	}
	if err := writeJSONAtomic(planPath, plan); err != nil {
		return "", fmt.Errorf("write apply plan: %w", err)
	}

	helperLog := filepath.Join(s.options.StateDir, "last-apply.log")
	launchedViaTransientUnit := preSwapped && supervision.Kind == "systemd" &&
		tryLaunchMonitorOutsideSystemd(helperPath, planPath, workDir, supervision.UserScope)
	if !launchedViaTransientUnit {
		helperCmd := exec.Command(helperPath, ROLE_COMMAND, "apply-native", "--plan", planPath)
		helperCmd.Dir = workDir
		detachCmd(helperCmd)
		if logFile, openErr := os.OpenFile(helperLog, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600); openErr == nil {
			helperCmd.Stdout = logFile
			helperCmd.Stderr = logFile
			defer logFile.Close()
		}
		if err := helperCmd.Start(); err != nil {
			_ = removeFileRetry(planPath)
			return "", fmt.Errorf("start updater helper: %w", err)
		}
	}

	// Wait for the helper to confirm it read the plan before mutating or shutting down OMC.
	ackDeadline := time.Now().Add(10 * time.Second)
	acked := false
	for time.Now().Before(ackDeadline) {
		if _, err := os.Stat(ackPath); err == nil {
			acked = true
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !acked {
		_ = removeFileRetry(planPath)
		return "", errors.New("updater helper did not confirm startup; running server left untouched")
	}
	return planPath, nil
}

// tryLaunchMonitorOutsideSystemd spawns the supervisor rollback monitor in a transient
// systemd unit so it survives default `KillMode=control-group` cleanup when the parent
// OMC service exits. Falls back to a normal detached child if systemd-run is unavailable.
func tryLaunchMonitorOutsideSystemd(helperPath, planPath, workDir string, userScope bool) bool {
	if runtime.GOOS != "linux" {
		return false
	}
	systemdRun, err := exec.LookPath("systemd-run")
	if err != nil {
		return false
	}
	args := []string{"--no-block", "--collect", "--quiet"}
	if userScope {
		args = append(args, "--user")
	}
	if strings.TrimSpace(workDir) != "" {
		args = append(args, "--working-directory="+workDir)
	}
	args = append(args, "--", helperPath, ROLE_COMMAND, "apply-native", "--plan", planPath)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, systemdRun, args...).Run() == nil
}

func probeOMCBinaryVersion(ctx context.Context, binaryPath string) (string, error) {
	probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(probeCtx, binaryPath, ROLE_COMMAND, "probe")
	output, err := cmd.Output()
	if err != nil {
		return "", err
	}
	var info ProbeInfo
	if err := json.Unmarshal(output, &info); err != nil {
		return "", err
	}
	version := strings.TrimSpace(info.Version)
	if version == "" {
		return "", errors.New("empty version from updater probe")
	}
	return version, nil
}

func probeStagedOMCBinary(ctx context.Context, binaryPath, expectedVersion string) error {
	probeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(probeCtx, binaryPath, ROLE_COMMAND, "probe")
	output, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("staged binary probe failed: %w", err)
	}
	var info ProbeInfo
	if err := json.Unmarshal(output, &info); err != nil {
		return fmt.Errorf("decode staged binary probe output: %w", err)
	}
	if strings.TrimSpace(info.Version) != strings.TrimSpace(expectedVersion) {
		return fmt.Errorf("staged binary reports version %q, expected %q", info.Version, expectedVersion)
	}
	if info.GOOS != runtime.GOOS || info.GOARCH != runtime.GOARCH {
		return fmt.Errorf("staged binary platform %s/%s does not match host %s/%s", info.GOOS, info.GOARCH, runtime.GOOS, runtime.GOARCH)
	}
	return nil
}

// LoopbackHealthURL computes the local HTTP health endpoint URL for a native OMC
// listener address and normalized base path (matching deploy/native/healthcheck.sh).
func LoopbackHealthURL(listenAddr, basePath string) string {
	addr := strings.TrimSpace(listenAddr)
	if addr == "" {
		addr = "127.0.0.1:8080"
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return ""
	}
	switch host {
	case "", "0.0.0.0":
		host = "127.0.0.1"
	case "::":
		host = "::1"
	}
	prefix := strings.TrimRight(strings.TrimSpace(basePath), "/")
	if prefix == "/" {
		prefix = ""
	}
	return "http://" + net.JoinHostPort(host, port) + prefix + "/api/healthz"
}
