package updater

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/release"
	"github.com/oh-my-cpa/oh-my-cpa/internal/security"
)

func sameExecutablePath(a, b string) bool {
	normalize := func(p string) string {
		trimmed := strings.TrimSpace(p)
		if trimmed == "" {
			return ""
		}
		if resolved, err := filepath.EvalSymlinks(trimmed); err == nil && resolved != "" {
			trimmed = resolved
		}
		if abs, err := filepath.Abs(trimmed); err == nil {
			trimmed = abs
		}
		return filepath.Clean(trimmed)
	}
	na, nb := normalize(a), normalize(b)
	if na == "" || nb == "" {
		return false
	}
	if runtime.GOOS == "windows" {
		return strings.EqualFold(na, nb)
	}
	return na == nb
}

func (s *NativeService) discoverCPA(ctx context.Context) CPADiscovery {
	explicitBin := strings.TrimSpace(s.options.CPABinaryPath)
	targetHost, port, isLocal := parseLocalCPAAddress(s.options.CPABaseURL)

	var disc CPADiscovery
	if isLocal && port > 0 {
		found, err := discoverLocalCPAProcessByPort(targetHost, port)
		if err == nil {
			disc = found
		}
	}

	if explicitBin != "" {
		resolved := explicitBin
		if eval, err := filepath.EvalSymlinks(explicitBin); err == nil && eval != "" {
			resolved = eval
		}
		if abs, err := filepath.Abs(resolved); err == nil {
			resolved = abs
		}
		if info, err := os.Stat(resolved); err != nil || info.IsDir() {
			return CPADiscovery{Reason: ReasonCPAProcessNotFound}
		}
		// Retain discovered process metadata only when the listener actually runs the
		// configured executable; never target an unrelated listener's PID or arguments.
		if !disc.Found || !sameExecutablePath(disc.ExePath, resolved) {
			disc = CPADiscovery{}
		}
		disc.Found = true
		disc.ExePath = resolved
		disc.Reason = ""
		if strings.TrimSpace(s.options.CPAWorkDir) != "" {
			disc.WorkDir = strings.TrimSpace(s.options.CPAWorkDir)
		} else if disc.WorkDir == "" {
			disc.WorkDir = filepath.Dir(resolved)
		}
		if len(s.options.CPAArgs) > 0 {
			disc.Args = append([]string{resolved}, s.options.CPAArgs...)
		} else if len(disc.Args) == 0 {
			disc.Args = []string{resolved}
		}
	} else {
		if !isLocal {
			return CPADiscovery{Reason: ReasonCPANotLocal}
		}
		if !disc.Found {
			if disc.Reason == "" {
				disc.Reason = ReasonCPAProcessNotFound
			}
			return disc
		}
		if resolved, err := filepath.EvalSymlinks(disc.ExePath); err == nil && resolved != "" {
			disc.ExePath = resolved
		}
		if strings.TrimSpace(s.options.CPAWorkDir) != "" {
			disc.WorkDir = strings.TrimSpace(s.options.CPAWorkDir)
		}
		if len(s.options.CPAArgs) > 0 {
			disc.Args = append([]string{disc.ExePath}, s.options.CPAArgs...)
		}
	}

	disc.Supervision = resolveSupervision(disc.PID, false, s.options.CPARestartMode, s.options.CPAServiceName, s.options.CPARestartCommand)
	disc.Variant = detectCPAReleaseVariant(disc.ExePath, s.options.CPAReleaseVariant)
	disc.ConfigPath = extractCPAConfigPath(disc.Args, disc.WorkDir)
	_ = ctx
	return disc
}

func (s *NativeService) resolveCPATarget(ctx context.Context, forceWriteCheck bool) Target {
	target := Target{
		Product: ProductCPA,
		Mode:    ModeNative,
		Action:  ActionUnavailable,
	}
	if s.options.ObservedCPAVersion != nil {
		target.RunningVersion = strings.TrimSpace(s.options.ObservedCPAVersion(ctx))
	}
	if s.dockerCPA != nil && strings.TrimSpace(s.options.CPAContainerName) != "" {
		if dockerTarget, ok := s.dockerCPA.ResolveTarget(ctx, true, 0); ok {
			return dockerTarget
		}
	}
	disc := s.discoverCPA(ctx)
	if !disc.Found {
		if s.dockerCPA != nil && strings.TrimSpace(s.options.CPABinaryPath) == "" {
			listenerPID := 0
			if disc.IsContainerListener {
				listenerPID = disc.PID
			}
			if dockerTarget, ok := s.dockerCPA.ResolveTarget(ctx, disc.IsContainerListener || isDockerProxyBinary(disc.ExePath), listenerPID); ok {
				return dockerTarget
			}
		}
		target.Reason = disc.Reason
		if target.Reason == "" {
			target.Reason = ReasonCPAProcessNotFound
		}
		return target
	}
	target.Image = filepath.Base(disc.ExePath)
	if !s.isDirWritableCached(filepath.Dir(disc.ExePath), forceWriteCheck) {
		target.Reason = ReasonBinaryNotWritable
		return target
	}
	if disc.Supervision.CannotRestartReason != "" {
		target.Reason = disc.Supervision.CannotRestartReason
		return target
	}
	if disc.Supervision.Mode == SupervisionSupervisor && disc.Supervision.ServiceName == "" {
		// Without an identifiable service name, rollback cannot restart CPA if the supervisor
		// gives up after a broken replacement crashes.
		target.Reason = ReasonServiceRestartNotConfigured
		return target
	}
	if disc.Supervision.Mode == SupervisionDirect && disc.PID > 0 && !disc.EnvCaptured {
		// Refuse direct restart when CPA's environment could not be captured, so variables
		// passed only to CPA (such as MANAGEMENT_PASSWORD) are never lost on upgrade/rollback.
		target.Reason = ReasonCPAPermissionDenied
		return target
	}
	target.Action = ActionAvailable
	return target
}

func (s *NativeService) startNativeCPA(ctx context.Context, targetVersion, proxyURL string, isDirect bool) (Job, error) {
	if _, err := release.ParseVersion(targetVersion); err != nil {
		return Job{}, fmt.Errorf("a valid CPA release version tag is required: %w", err)
	}
	target := s.resolveCPATarget(ctx, true)
	if target.Action != ActionAvailable {
		return Job{}, &UnavailableError{Reason: target.Reason}
	}
	runningVersion := target.RunningVersion
	if s.options.RequireObservedCPAVersion && runningVersion == "" {
		return Job{}, errors.New("could not observe the running CPA version from the configured local management endpoint")
	}
	if strings.TrimSpace(s.options.CPAManagementKey) == "" && strings.TrimSpace(s.probeLocalCPAVersion(ctx)) == "" {
		return Job{}, errors.New("CPA version header is unavailable; configure OMCPA_CPA_MANAGEMENT_KEY so replacement verification can confirm the updated version")
	}
	if runningVersion != "" {
		cmp := release.CompareVersions(runningVersion, targetVersion)
		if cmp.State == release.UpdateAhead {
			return Job{}, fmt.Errorf("target CPA version %s is older than the running %s", targetVersion, runningVersion)
		}
	}
	disc := s.discoverCPA(ctx)
	if !disc.Found {
		return Job{}, &UnavailableError{Reason: disc.Reason}
	}

	s.mu.Lock()
	if s.busy {
		s.mu.Unlock()
		return Job{}, ErrBusy
	}
	startedAt := s.now()
	job := &Job{
		ID:          fmt.Sprintf("%s-%d", ProductCPA, startedAt.UnixMilli()),
		Product:     ProductCPA,
		Stage:       StagePulling,
		FromVersion: runningVersion,
		ToVersion:   targetVersion,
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
		s.runNativeCPA(context.WithoutCancel(ctx), admitted, disc, targetVersion, proxyURL, isDirect)
	}()
	return admitted, nil
}

func (s *NativeService) runNativeCPA(
	ctx context.Context,
	job Job,
	disc CPADiscovery,
	targetVersion string,
	proxyURL string,
	isDirect bool,
) {
	logger := s.options.Logger.With("product", ProductCPA, "target_version", targetVersion)
	fail := func(err error) {
		msg := s.redactProxyError(err, proxyURL)
		logger.Error("native CPA update failed", "error", msg)
		s.setStage(StageFailed, func(j *Job) {
			j.ToVersion = j.FromVersion
			j.Error = msg
		})
	}

	if job.FromVersion != "" && release.CompareVersions(job.FromVersion, targetVersion).State == release.UpToDate {
		s.setStage(StageAlreadyCurrent, func(j *Job) { j.ToVersion = targetVersion })
		return
	}

	assetName, binaryName, err := cpaReleaseAssetName(targetVersion, runtime.GOOS, runtime.GOARCH, disc.Variant)
	if err != nil {
		fail(err)
		return
	}

	client, err := s.buildDownloadClient(proxyURL, isDirect)
	if err != nil {
		fail(err)
		return
	}

	checksums, err := client.FetchChecksums(ctx, s.options.CPARepository, targetVersion)
	if err != nil {
		fail(fmt.Errorf("fetch CPA checksums.txt: %w", err))
		return
	}
	expectedDigest, ok := checksums[assetName]
	if !ok {
		fail(fmt.Errorf("CPA release %s checksums.txt does not list %s", targetVersion, assetName))
		return
	}

	stagingDir := filepath.Join(s.options.StateDir, "staging", job.ID)
	if err := os.MkdirAll(stagingDir, 0o700); err != nil {
		fail(fmt.Errorf("create staging directory: %w", err))
		return
	}
	defer func() { _ = os.RemoveAll(stagingDir) }()

	archivePath := filepath.Join(stagingDir, assetName)
	gotDigest, _, err := client.DownloadAsset(ctx, s.options.CPARepository, targetVersion, assetName, archivePath, release.DefaultMaxArchiveBytes)
	if err != nil {
		fail(err)
		return
	}
	if gotDigest != expectedDigest {
		fail(fmt.Errorf("CPA archive checksum mismatch for %s: got %s, expected %s", assetName, gotDigest, expectedDigest))
		return
	}

	stagedPath := filepath.Join(filepath.Dir(disc.ExePath), fmt.Sprintf(".omc-cpa-staged-%s%s", job.ID, filepath.Ext(disc.ExePath)))
	if err := ExtractBinaryFromArchive(archivePath, binaryName, stagedPath); err != nil {
		fail(err)
		return
	}
	defer func() { _ = removeFileRetry(stagedPath) }()

	if err := preflightStagedCPABinary(ctx, stagedPath, disc.ConfigPath, disc.WorkDir); err != nil {
		fail(fmt.Errorf("pre-flight check of staged CPA binary failed: %w", err))
		return
	}

	// Re-discover CPA right before mutating in case its PID changed while downloading.
	if live := s.discoverCPA(ctx); live.Found && sameExecutablePath(live.ExePath, disc.ExePath) {
		disc.PID = live.PID
		if len(live.Args) > 0 {
			disc.Args = live.Args
		}
		if live.WorkDir != "" {
			disc.WorkDir = live.WorkDir
		}
		if live.EnvCaptured {
			disc.Env = live.Env
			disc.EnvCaptured = true
		}
	}

	backupPath := disc.ExePath + nativeBackupSuffix
	cpaTimeout := s.options.Timing.HealthTimeout
	if !s.options.Timing.WaitThroughUnhealthy && (cpaTimeout <= 0 || cpaTimeout > 2*time.Minute) {
		cpaTimeout = 90 * time.Second
	} else if cpaTimeout <= 0 {
		cpaTimeout = 90 * time.Second
	}

	s.setStage(StageStopping, nil)

	var newCmd *exec.Cmd
	var exited <-chan error

	switch disc.Supervision.Mode {
	case SupervisionCommand:
		if err := swapExecutable(disc.ExePath, stagedPath, backupPath); err != nil {
			fail(err)
			return
		}
		s.setStage(StageStarting, nil)
		restartCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		restartErr := restartOSService(restartCtx, disc.Supervision)
		cancel()
		if restartErr != nil {
			s.rollbackNativeCPA(ctx, disc, backupPath, job.FromVersion, true, restartErr)
			return
		}

	case SupervisionSupervisor:
		if disc.Supervision.ServiceName == "" {
			fail(errors.New("supervised CPA service name is not configured"))
			return
		}
		if err := swapExecutable(disc.ExePath, stagedPath, backupPath); err != nil {
			fail(err)
			return
		}
		s.setStage(StageStarting, nil)
		restartCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		restartErr := restartOSService(restartCtx, disc.Supervision)
		cancel()
		if restartErr != nil {
			s.rollbackNativeCPA(ctx, disc, backupPath, job.FromVersion, true, restartErr)
			return
		}

	default:
		if disc.PID > 0 {
			stopCtx, cancelStop := context.WithTimeout(ctx, 20*time.Second)
			termErr := terminateProcess(stopCtx, disc.PID, 10*time.Second)
			cancelStop()
			if termErr != nil {
				fail(fmt.Errorf("stop running CPA (pid %d): %w", disc.PID, termErr))
				return
			}
		}
		if err := swapExecutable(disc.ExePath, stagedPath, backupPath); err != nil {
			_, _, _ = startDetachedNativeProcess(disc.ExePath, disc.Args, disc.WorkDir, disc.Env, filepath.Join(s.options.StateDir, "cpa-service.log"))
			fail(err)
			return
		}
		s.setStage(StageStarting, nil)
		time.Sleep(250 * time.Millisecond)
		if !isLocalCPAPortListening(s.options.CPABaseURL) {
			var startErr error
			newCmd, exited, startErr = startDetachedNativeProcess(
				disc.ExePath, disc.Args, disc.WorkDir, disc.Env,
				filepath.Join(s.options.StateDir, "cpa-service.log"),
			)
			if startErr != nil {
				s.rollbackNativeCPA(ctx, disc, backupPath, job.FromVersion, false, fmt.Errorf("start replacement CPA: %w", startErr))
				return
			}
		}
	}

	s.setStage(StageVerifying, nil)
	observedVersion, healthErr := s.waitForCPAHealth(ctx, cpaTimeout, exited, targetVersion)
	if healthErr != nil {
		if newCmd != nil && newCmd.Process != nil {
			killCtx, cancelKill := context.WithTimeout(ctx, 15*time.Second)
			_ = terminateProcess(killCtx, newCmd.Process.Pid, 5*time.Second)
			cancelKill()
		}
		s.rollbackNativeCPA(ctx, disc, backupPath, job.FromVersion, false, healthErr)
		return
	}

	_ = removeFileRetry(backupPath)
	finalVersion := targetVersion
	if observedVersion != "" {
		finalVersion = observedVersion
	}
	s.setStage(StageDone, func(j *Job) { j.ToVersion = finalVersion })
}

func (s *NativeService) rollbackNativeCPA(ctx context.Context, disc CPADiscovery, backupPath, expectedVersion string, forwardRestartFailed bool, cause error) {
	if err := restoreExecutable(disc.ExePath, backupPath); err != nil {
		combined := fmt.Errorf("%w; restore previous CPA executable: %v", cause, err)
		s.setStage(StageFailed, func(j *Job) {
			j.ToVersion = j.FromVersion
			j.Error = security.RedactText(combined.Error())
		})
		return
	}

	// If the forward restart command/service call failed before stopping the original
	// CPA process and it is still alive and healthy on the previous version, restoring
	// the binary on disk has already reverted the swap cleanly.
	if forwardRestartFailed && disc.PID > 0 && isProcessAlive(disc.PID) {
		if _, err := s.waitForCPAHealth(ctx, 5*time.Second, nil, expectedVersion); err == nil {
			s.setStage(StageRolledBack, func(j *Job) {
				j.ToVersion = j.FromVersion
				j.Error = security.RedactText(cause.Error())
			})
			return
		}
	}

	var restartErr error
	var restoredExited <-chan error
	switch disc.Supervision.Mode {
	case SupervisionCommand:
		restartCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		restartErr = restartOSService(restartCtx, disc.Supervision)
		cancel()
	case SupervisionSupervisor:
		restartCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		restartErr = restartOSService(restartCtx, disc.Supervision)
		cancel()
	default:
		time.Sleep(250 * time.Millisecond)
		if !isLocalCPAPortListening(s.options.CPABaseURL) {
			_, restoredExited, restartErr = startDetachedNativeProcess(
				disc.ExePath, disc.Args, disc.WorkDir, disc.Env,
				filepath.Join(s.options.StateDir, "cpa-service.log"),
			)
		}
	}
	if restartErr != nil {
		combined := fmt.Errorf("%w; restart previous CPA: %v", cause, restartErr)
		s.setStage(StageFailed, func(j *Job) {
			j.ToVersion = j.FromVersion
			j.Error = security.RedactText(combined.Error())
		})
		return
	}
	if _, err := s.waitForCPAHealth(ctx, 60*time.Second, restoredExited, expectedVersion); err != nil {
		combined := fmt.Errorf("%w; previous CPA did not become healthy after rollback: %v", cause, err)
		s.setStage(StageFailed, func(j *Job) {
			j.ToVersion = j.FromVersion
			j.Error = security.RedactText(combined.Error())
		})
		return
	}
	s.setStage(StageRolledBack, func(j *Job) {
		j.ToVersion = j.FromVersion
		j.Error = security.RedactText(cause.Error())
	})
}

func preflightStagedCPABinary(ctx context.Context, binaryPath, configPath, workDir string) error {
	checkCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	var cmd *exec.Cmd
	if strings.TrimSpace(configPath) != "" {
		if info, err := os.Stat(configPath); err == nil && !info.IsDir() {
			cmd = exec.CommandContext(checkCtx, binaryPath, "-check-config", "-config", configPath)
		}
	}
	if cmd == nil {
		cmd = exec.CommandContext(checkCtx, binaryPath, "-h")
	}
	if strings.TrimSpace(workDir) != "" {
		cmd.Dir = workDir
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		var exitErr *exec.ExitError
		if configPath == "" && errors.As(err, &exitErr) && exitErr.ExitCode() == 2 && len(out) > 0 {
			return nil
		}
		detail := strings.TrimSpace(string(out))
		if detail != "" {
			return fmt.Errorf("%w: %s", err, security.RedactText(detail))
		}
		return err
	}
	return nil
}

func isLocalCPAPortListening(rawURL string) bool {
	port, isLocal := isLoopbackOrLocalCPAURL(rawURL)
	if !isLocal || port <= 0 {
		return false
	}
	conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 300*time.Millisecond)
	if err != nil {
		conn, err = net.DialTimeout("tcp", net.JoinHostPort("::1", strconv.Itoa(port)), 300*time.Millisecond)
		if err != nil {
			return false
		}
	}
	_ = conn.Close()
	return true
}

func cpaVersionHeader(h http.Header) string {
	if v := strings.TrimSpace(h.Get("X-CPA-VERSION")); v != "" {
		return v
	}
	return strings.TrimSpace(h.Get("X-Server-Version"))
}

func (s *NativeService) probeLocalCPAVersion(ctx context.Context) string {
	baseURL := strings.TrimRight(strings.TrimSpace(s.options.CPABaseURL), "/")
	if baseURL == "" {
		return ""
	}
	probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	if s.options.CPATLSSkipVerify {
		transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: true} // #nosec G402 -- matches operator CPA TLS setting.
	}
	client := &http.Client{Timeout: 3 * time.Second, Transport: transport}

	if strings.TrimSpace(s.options.CPAManagementKey) != "" {
		req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, baseURL+"/v8/management/credentials", nil)
		if err == nil {
			req.Header.Set("Authorization", "Bearer "+s.options.CPAManagementKey)
			if resp, doErr := client.Do(req); doErr == nil {
				_ = resp.Body.Close()
				if resp.StatusCode >= 200 && resp.StatusCode < 300 {
					if ver := cpaVersionHeader(resp.Header); ver != "" {
						return ver
					}
				}
			}
		}
	}
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, baseURL+"/healthz", nil)
	if err != nil {
		return ""
	}
	resp, err := client.Do(req)
	if err != nil {
		return ""
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	return cpaVersionHeader(resp.Header)
}

func (s *NativeService) waitForCPAHealth(ctx context.Context, timeout time.Duration, exited <-chan error, expectedVersion string) (string, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(s.options.CPABaseURL), "/")
	if baseURL == "" {
		return "", errors.New("CPA base URL is not configured")
	}
	if timeout <= 0 {
		timeout = 90 * time.Second
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	if s.options.CPATLSSkipVerify {
		transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: true} // #nosec G402 -- matches operator CPA TLS setting.
	}
	client := &http.Client{Timeout: 3 * time.Second, Transport: transport}
	expected := strings.TrimSpace(expectedVersion)

	checkOnce := func() (string, bool) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/healthz", nil)
		if err != nil {
			return "", false
		}
		resp, err := client.Do(req)
		if err != nil {
			return "", false
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return "", false
		}
		version := cpaVersionHeader(resp.Header)
		if strings.TrimSpace(s.options.CPAManagementKey) != "" {
			mgmtReq, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/v8/management/credentials", nil)
			if err != nil {
				return "", false
			}
			mgmtReq.Header.Set("Authorization", "Bearer "+s.options.CPAManagementKey)
			mgmtResp, err := client.Do(mgmtReq)
			if err != nil {
				return "", false
			}
			_ = mgmtResp.Body.Close()
			if mgmtResp.StatusCode < 200 || mgmtResp.StatusCode >= 300 {
				return "", false
			}
			if headerVer := cpaVersionHeader(mgmtResp.Header); headerVer != "" {
				version = headerVer
			}
		}
		if expected != "" && !versionsEqual(version, expected) {
			return "", false
		}
		return version, true
	}

	if ver, ok := checkOnce(); ok {
		return ver, nil
	}
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	ticker := time.NewTicker(400 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case err := <-exited:
			if err != nil {
				return "", fmt.Errorf("replacement CPA exited before passing health check: %w", err)
			}
			return "", errors.New("replacement CPA exited before passing health check")
		case <-deadline.C:
			return "", fmt.Errorf("replacement CPA did not pass health check within %s", timeout)
		case <-ticker.C:
			if ver, ok := checkOnce(); ok {
				return ver, nil
			}
		}
	}
}
