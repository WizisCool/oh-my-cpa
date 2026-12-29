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
	s.mu.Lock()
	inFlight := s.busy
	memJob := s.job
	s.mu.Unlock()

	var nativeJob *Job
	diskJob := ReadNativeJob(s.options.StateDir)
	if diskJob != nil {
		if !inFlight || memJob == nil || diskJob.ID == memJob.ID {
			if memJob == nil || diskJob.ID != memJob.ID || diskJob.IsFinished() || stageRank(diskJob.Stage) >= stageRank(memJob.Stage) {
				s.mu.Lock()
				s.job = diskJob
				s.mu.Unlock()
				snapshot := *diskJob
				nativeJob = &snapshot
			}
		}
	}
	if nativeJob == nil && memJob != nil {
		snapshot := *memJob
		nativeJob = &snapshot
	}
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
		RunningVersion: s.options.OMCRunningVersion,
		Action:         ActionUnavailable,
	}
	exePath, err := s.resolveOMCBinaryPath()
	if err != nil || exePath == "" {
		target.Reason = ReasonBinaryNotWritable
		return target
	}
	target.Image = filepath.Base(exePath)
	if s.isOMCDevBuild(exePath) {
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
	if !s.options.InProcessOMC && sup.Mode != SupervisionCommand && strings.TrimSpace(s.options.OMCServiceName) == "" && strings.TrimSpace(s.options.OMCRestartCommand) == "" {
		// External native updater needs a service name or restart command to restart OMC.
		target.Reason = ReasonServiceRestartNotConfigured
		return target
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

	switch request.Product {
	case ProductOMC:
		if !s.options.ManageOMC {
			return Job{}, &UnavailableError{Reason: ReasonBinaryNotWritable}
		}
		if s.dockerCPA != nil && s.dockerCPA.IsBusy() {
			return Job{}, ErrBusy
		}
		return s.startNativeOMC(ctx, []byte(request.Manifest), request.Signature, proxyURL, isDirect)
	case ProductCPA:
		if !s.options.ManageCPA {
			return Job{}, &UnavailableError{Reason: ReasonCPANotLocal}
		}
		s.mu.Lock()
		nativeBusy := s.busy
		s.mu.Unlock()
		if nativeBusy || (s.dockerCPA != nil && s.dockerCPA.IsBusy()) {
			return Job{}, ErrBusy
		}
		if s.shouldUseLocalDockerCPA(ctx) {
			return s.dockerCPA.Start(ctx, strings.TrimSpace(request.ProxyURL))
		}
		return s.startNativeCPA(ctx, strings.TrimSpace(request.TargetVersion), proxyURL, isDirect)
	default:
		return Job{}, fmt.Errorf("unknown product %q", request.Product)
	}
}

func (s *NativeService) isOMCDevBuild(exePath string) bool {
	if s.options.OMCDevBuild {
		return true
	}
	if s.options.InProcessOMC && IsDevExecutablePath(exePath) {
		return true
	}
	if running := strings.TrimSpace(s.options.OMCRunningVersion); running != "" {
		if _, err := release.ParseVersion(running); err != nil {
			return true
		}
	}
	return false
}

func (s *NativeService) shouldUseLocalDockerCPA(ctx context.Context) bool {
	if s.dockerCPA == nil {
		return false
	}
	if strings.TrimSpace(s.options.CPAContainerName) != "" {
		return true
	}
	if strings.TrimSpace(s.options.CPABinaryPath) != "" {
		return false
	}
	if disc := s.discoverCPA(ctx); disc.Found {
		return false
	} else {
		_, ok := s.dockerCPA.ResolveTarget(ctx, isDockerProxyBinary(disc.ExePath))
		return ok
	}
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
	runningVersion := strings.TrimSpace(s.options.OMCRunningVersion)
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

	if s.options.OMCRunningVersion != "" && release.CompareVersions(s.options.OMCRunningVersion, verified.Version).State == release.UpToDate {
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
	// BEFORE exiting, record pending-verify.json for Layer 1 startup self-rollback, and exit
	// so the supervisor launches the new binary cleanly.
	if supervision.Mode == SupervisionSupervisor && s.options.InProcessOMC {
		s.setStage(StageStopping, nil)
		if err := WritePendingNativeVerify(s.options.StateDir, PendingNativeVerify{
			JobID:       job.ID,
			Product:     ProductOMC,
			ExePath:     exePath,
			BackupPath:  backupPath,
			FromVersion: job.FromVersion,
			ToVersion:   verified.Version,
			StartedAtMS: job.StartedAtMS,
		}); err != nil {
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

	// External native updater (not in-process): swap & run the configured service restart directly.
	if !s.options.InProcessOMC {
		s.setStage(StageStopping, nil)
		if err := swapExecutable(exePath, stagedPath, backupPath); err != nil {
			cleanupStaged()
			fail(err)
			return
		}
		s.setStage(StageStarting, nil)
		restartCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		restartErr := restartOSService(restartCtx, supervision)
		cancel()
		if restartErr != nil {
			_ = restoreExecutable(exePath, backupPath)
			_, _ = func() (int, error) { return 0, restartOSService(ctx, supervision) }()
			_ = os.RemoveAll(stagingDir)
			s.setStage(StageRolledBack, func(j *Job) {
				j.ToVersion = j.FromVersion
				j.Error = security.RedactText(restartErr.Error())
			})
			return
		}
		s.setStage(StageVerifying, nil)
		if s.options.OMCHealthURL != "" {
			if err := waitForNativeHealth(ctx, s.options.OMCHealthURL, s.options.Timing.HealthTimeout, nil); err != nil {
				_ = restoreExecutable(exePath, backupPath)
				rollbackCtx, cancelRollback := context.WithTimeout(ctx, 2*time.Minute)
				_ = restartOSService(rollbackCtx, supervision)
				cancelRollback()
				_ = os.RemoveAll(stagingDir)
				s.setStage(StageRolledBack, func(j *Job) {
					j.ToVersion = j.FromVersion
					j.Error = security.RedactText(err.Error())
				})
				return
			}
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
	helperPath := filepath.Join(s.options.StateDir, nativeHelperName())
	if err := copyExecutableFile(exePath, helperPath); err != nil {
		cleanupStaged()
		fail(fmt.Errorf("prepare updater helper: %w", err))
		return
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
		Supervision:     supervision,
		FromVersion:     job.FromVersion,
		ToVersion:       verified.Version,
		StartedAtMS:     job.StartedAtMS,
	}
	if err := writeJSONAtomic(planPath, plan); err != nil {
		cleanupStaged()
		fail(fmt.Errorf("write apply plan: %w", err))
		return
	}

	helperLog := filepath.Join(s.options.StateDir, "last-apply.log")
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
		cleanupStaged()
		fail(fmt.Errorf("start updater helper: %w", err))
		return
	}

	// Wait for the helper to confirm it read the plan before shutting down OMC.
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
		cleanupStaged()
		fail(errors.New("updater helper did not confirm startup; running server left untouched"))
		return
	}

	if supervision.Mode != SupervisionCommand {
		s.setStage(StageStopping, nil)
		if s.options.OMCShutdown != nil {
			s.options.OMCShutdown(0)
		}
	}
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
