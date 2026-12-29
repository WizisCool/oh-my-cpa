package updater

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/security"
)

// NativeApplyPlan is the secret-free handoff plan passed from a native OMC process
// to its detached short-lived `oh-my-cpa updater apply-native` helper subprocess.
type NativeApplyPlan struct {
	JobID           string          `json:"job_id"`
	Product         string          `json:"product"`
	StateDir        string          `json:"state_dir"`
	AckPath         string          `json:"ack_path"`
	TargetPID       int             `json:"target_pid"`
	ExePath         string          `json:"exe_path"`
	StagedPath      string          `json:"staged_path"`
	BackupPath      string          `json:"backup_path"`
	WorkDir         string          `json:"work_dir"`
	Args            []string        `json:"args"`
	DotEnvPath      string          `json:"dotenv_path,omitempty"`
	DotEnvKeys      []string        `json:"dotenv_keys,omitempty"`
	HealthURL       string          `json:"health_url"`
	HealthTimeoutMS int64           `json:"health_timeout_ms"`
	PreSwapped      bool            `json:"pre_swapped"`
	Supervision     SupervisionInfo `json:"supervision"`
	FromVersion     string          `json:"from_version"`
	ToVersion       string          `json:"to_version"`
	StartedAtMS     int64           `json:"started_at_ms"`
}

func runNativeApplyCommand(ctx context.Context, arguments []string, stderr io.Writer) int {
	flags := flag.NewFlagSet("updater apply-native", flag.ContinueOnError)
	flags.SetOutput(stderr)
	planPath := flags.String("plan", "", "path to the native apply handoff plan")
	if err := flags.Parse(arguments); err != nil {
		return 2
	}
	if strings.TrimSpace(*planPath) == "" {
		fmt.Fprintln(stderr, "apply-native requires --plan <path>")
		return 2
	}
	if err := executeNativeApplyPlan(ctx, *planPath); err != nil {
		fmt.Fprintf(stderr, "native apply failed: %v\n", err)
		return 1
	}
	return 0
}

func executeNativeApplyPlan(ctx context.Context, planPath string) error {
	raw, err := os.ReadFile(planPath)
	if err != nil {
		return fmt.Errorf("read apply plan: %w", err)
	}
	var plan NativeApplyPlan
	if err := json.Unmarshal(raw, &plan); err != nil {
		return fmt.Errorf("decode apply plan: %w", err)
	}
	defer func() {
		_ = removeFileRetry(planPath)
		if plan.AckPath != "" {
			_ = removeFileRetry(plan.AckPath)
		}
	}()

	writeStage := func(stage, toVersion, errMsg string) {
		job := Job{
			ID:          plan.JobID,
			Product:     plan.Product,
			Stage:       stage,
			Error:       security.RedactText(errMsg),
			FromVersion: plan.FromVersion,
			ToVersion:   toVersion,
			StartedAtMS: plan.StartedAtMS,
		}
		if job.IsFinished() {
			job.FinishedAtMS = time.Now().UnixMilli()
		}
		_ = WriteNativeJob(plan.StateDir, job)
	}

	// Acknowledge startup before the parent shuts itself down.
	if plan.AckPath != "" {
		if err := os.WriteFile(plan.AckPath, []byte("ready\n"), 0o600); err != nil {
			writeStage(StageFailed, plan.FromVersion, fmt.Sprintf("write helper ack: %v", err))
			return err
		}
	}

	// Independent rollback monitor for supervisor-managed in-process OMC updates:
	// the parent swaps the executable and exits so the OS supervisor starts the new
	// binary. Wait for the parent PID to exit, then enforce HealthTimeout independently
	// of the replacement process so crashes/hangs before Layer 1 still roll back.
	if plan.PreSwapped && plan.Supervision.Mode == SupervisionSupervisor {
		return runSupervisorRollbackMonitor(ctx, plan, writeStage)
	}

	writeStage(StageStopping, plan.ToVersion, "")

	// When using a custom service restart command, swap first (if not already swapped),
	// run the restart command with the dotenv-filtered environment, wait for the old
	// process to exit, and verify the replacement version before deleting the backup.
	if plan.Supervision.Mode == SupervisionCommand {
		if !plan.PreSwapped {
			if err := swapExecutable(plan.ExePath, plan.StagedPath, plan.BackupPath); err != nil {
				writeStage(StageFailed, plan.FromVersion, err.Error())
				return err
			}
		}
		writeStage(StageStarting, plan.ToVersion, "")
		env := buildChildEnv(plan)
		restartCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		restartErr := restartOSServiceWithEnv(restartCtx, plan.Supervision, env)
		cancel()
		if restartErr != nil {
			return rollbackNativeCommandRestart(ctx, plan, env, restartErr, writeStage)
		}
		writeStage(StageVerifying, plan.ToVersion, "")
		healthTimeout := time.Duration(plan.HealthTimeoutMS) * time.Millisecond
		if healthTimeout <= 0 {
			healthTimeout = DefaultTiming().HealthTimeout
		}
		deadline := time.Now().Add(healthTimeout)
		if plan.TargetPID > 0 {
			waitCtx, cancelWait := context.WithDeadline(ctx, deadline)
			waitErr := waitForProcessExit(waitCtx, plan.TargetPID)
			cancelWait()
			if waitErr != nil {
				return rollbackNativeCommandRestart(
					ctx, plan, env,
					fmt.Errorf("previous process (pid %d) did not exit after restart command: %w", plan.TargetPID, waitErr),
					writeStage,
				)
			}
		}
		remaining := time.Until(deadline)
		if remaining < 5*time.Second {
			remaining = 5 * time.Second
		}
		if err := waitForNativeHealth(ctx, plan.HealthURL, remaining, nil, plan.ToVersion); err != nil {
			return rollbackNativeCommandRestart(ctx, plan, env, err, writeStage)
		}
		writeStage(StageDone, plan.ToVersion, "")
		_ = removeFileRetry(plan.BackupPath)
		_ = removeFileRetry(nativePendingPath(plan.StateDir))
		_ = os.RemoveAll(filepath.Join(plan.StateDir, "staging", plan.JobID))
		return nil
	}

	// Direct mode: wait for the previous OMC process to finish its graceful shutdown
	// so its TCP socket, SQLite WAL, database lock, and Windows executable handles are released.
	waitCtx, cancelWait := context.WithTimeout(ctx, 30*time.Second)
	waitErr := waitForProcessExit(waitCtx, plan.TargetPID)
	cancelWait()
	if waitErr != nil {
		// Forcefully terminate only if graceful shutdown hung past 30s.
		termCtx, cancelTerm := context.WithTimeout(ctx, 10*time.Second)
		termErr := terminateProcess(termCtx, plan.TargetPID, 5*time.Second)
		cancelTerm()
		if termErr != nil {
			err := fmt.Errorf("previous process (pid %d) did not exit: %w", plan.TargetPID, termErr)
			writeStage(StageFailed, plan.FromVersion, err.Error())
			return err
		}
	}

	if !plan.PreSwapped {
		if err := swapExecutable(plan.ExePath, plan.StagedPath, plan.BackupPath); err != nil {
			// Old process already exited; try starting it back up so the console isn't left down.
			_, _, _ = startDetachedNativeProcess(plan.ExePath, plan.Args, plan.WorkDir, buildChildEnv(plan), filepath.Join(plan.StateDir, "service.log"))
			writeStage(StageFailed, plan.FromVersion, err.Error())
			return err
		}
	}

	writeStage(StageStarting, plan.ToVersion, "")
	env := buildChildEnv(plan)
	logPath := filepath.Join(plan.StateDir, "service.log")
	newCmd, exited, err := startDetachedNativeProcess(plan.ExePath, plan.Args, plan.WorkDir, env, logPath)
	if err != nil {
		return rollbackNativeDirect(ctx, plan, env, logPath, fmt.Errorf("start replacement executable: %w", err), writeStage)
	}

	writeStage(StageVerifying, plan.ToVersion, "")
	healthTimeout := time.Duration(plan.HealthTimeoutMS) * time.Millisecond
	if healthTimeout <= 0 {
		healthTimeout = DefaultTiming().HealthTimeout
	}
	if err := waitForNativeHealth(ctx, plan.HealthURL, healthTimeout, exited, plan.ToVersion); err != nil {
		if newCmd != nil && newCmd.Process != nil {
			killCtx, cancelKill := context.WithTimeout(ctx, 15*time.Second)
			_ = terminateProcess(killCtx, newCmd.Process.Pid, 5*time.Second)
			cancelKill()
		}
		return rollbackNativeDirect(ctx, plan, env, logPath, err, writeStage)
	}

	writeStage(StageDone, plan.ToVersion, "")
	_ = removeFileRetry(plan.BackupPath)
	_ = os.RemoveAll(filepath.Join(plan.StateDir, "staging", plan.JobID))
	return nil
}

func runSupervisorRollbackMonitor(
	ctx context.Context,
	plan NativeApplyPlan,
	writeStage func(stage, toVersion, errMsg string),
) error {
	jobFinished := func() bool {
		job := ReadNativeJob(plan.StateDir)
		return job != nil && job.ID == plan.JobID && job.IsFinished()
	}

	// Wait for the old OMC process to swap the binary and exit.
	if plan.TargetPID > 0 {
		exitWaitCtx, cancelExit := context.WithTimeout(ctx, 60*time.Second)
		exitTicker := time.NewTicker(100 * time.Millisecond)
		for isProcessAlive(plan.TargetPID) {
			if jobFinished() {
				exitTicker.Stop()
				cancelExit()
				return nil
			}
			select {
			case <-exitWaitCtx.Done():
				exitTicker.Stop()
				cancelExit()
				return nil
			case <-exitTicker.C:
			}
		}
		exitTicker.Stop()
		cancelExit()
	}

	if jobFinished() {
		return nil
	}

	healthTimeout := time.Duration(plan.HealthTimeoutMS) * time.Millisecond
	if healthTimeout <= 0 {
		healthTimeout = DefaultTiming().HealthTimeout
	}
	client := newLoopbackHealthClient()
	deadline := time.NewTimer(healthTimeout)
	defer deadline.Stop()
	ticker := time.NewTicker(400 * time.Millisecond)
	defer ticker.Stop()

	for {
		if jobFinished() {
			return nil
		}
		if checkNativeHealthOnce(ctx, client, plan.HealthURL, plan.ToVersion) {
			CompletePendingNativeVerify(plan.StateDir, plan.ToVersion)
			writeStage(StageDone, plan.ToVersion, "")
			_ = removeFileRetry(plan.BackupPath)
			_ = os.RemoveAll(filepath.Join(plan.StateDir, "staging", plan.JobID))
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			if jobFinished() {
				return nil
			}
			cause := fmt.Errorf("supervisor replacement did not pass health check within %s", healthTimeout)
			if err := restoreExecutable(plan.ExePath, plan.BackupPath); err != nil {
				combined := fmt.Errorf("%w; restore previous executable: %v", cause, err)
				writeStage(StageFailed, plan.FromVersion, combined.Error())
				return combined
			}
			_ = removeFileRetry(nativePendingPath(plan.StateDir))
			if plan.Supervision.RestartCommand != "" || plan.Supervision.ServiceName != "" {
				restartCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
				restartErr := restartOSServiceWithEnv(restartCtx, plan.Supervision, buildChildEnv(plan))
				cancel()
				if restartErr != nil {
					combined := fmt.Errorf("%w; restart previous service: %v", cause, restartErr)
					writeStage(StageFailed, plan.FromVersion, combined.Error())
					return combined
				}
			} else {
				// Unnamed supervisor (e.g. supervisord, runsv, NSSM, WinSW): terminate any
				// hung replacement process so the supervisor relaunches the restored binary.
				terminateHungExecutable(ctx, plan.ExePath, plan.TargetPID)
			}
			if err := waitForNativeHealth(ctx, plan.HealthURL, 60*time.Second, nil, plan.FromVersion); err != nil {
				combined := fmt.Errorf("%w; previous service did not become healthy after rollback: %v", cause, err)
				writeStage(StageFailed, plan.FromVersion, combined.Error())
				return combined
			}
			writeStage(StageRolledBack, plan.FromVersion, cause.Error())
			_ = os.RemoveAll(filepath.Join(plan.StateDir, "staging", plan.JobID))
			return nil
		case <-ticker.C:
		}
	}
}

func rollbackNativeDirect(
	ctx context.Context,
	plan NativeApplyPlan,
	env []string,
	logPath string,
	cause error,
	writeStage func(stage, toVersion, errMsg string),
) error {
	if err := restoreExecutable(plan.ExePath, plan.BackupPath); err != nil {
		combined := fmt.Errorf("%w; restore previous executable: %v", cause, err)
		writeStage(StageFailed, plan.FromVersion, combined.Error())
		return combined
	}
	_, restoredExited, err := startDetachedNativeProcess(plan.ExePath, plan.Args, plan.WorkDir, env, logPath)
	if err != nil {
		combined := fmt.Errorf("%w; restart previous executable: %v", cause, err)
		writeStage(StageFailed, plan.FromVersion, combined.Error())
		return combined
	}
	if err := waitForNativeHealth(ctx, plan.HealthURL, 60*time.Second, restoredExited, plan.FromVersion); err != nil {
		combined := fmt.Errorf("%w; previous executable did not become healthy after rollback: %v", cause, err)
		writeStage(StageFailed, plan.FromVersion, combined.Error())
		return combined
	}
	writeStage(StageRolledBack, plan.FromVersion, cause.Error())
	_ = os.RemoveAll(filepath.Join(plan.StateDir, "staging", plan.JobID))
	return nil
}

func rollbackNativeCommandRestart(
	ctx context.Context,
	plan NativeApplyPlan,
	env []string,
	cause error,
	writeStage func(stage, toVersion, errMsg string),
) error {
	_ = removeFileRetry(nativePendingPath(plan.StateDir))
	if err := restoreExecutable(plan.ExePath, plan.BackupPath); err != nil {
		combined := fmt.Errorf("%w; restore previous executable: %v", cause, err)
		writeStage(StageFailed, plan.FromVersion, combined.Error())
		return combined
	}
	restartCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	restartErr := restartOSServiceWithEnv(restartCtx, plan.Supervision, env)
	cancel()
	if restartErr != nil {
		combined := fmt.Errorf("%w; restart previous service: %v", cause, restartErr)
		writeStage(StageFailed, plan.FromVersion, combined.Error())
		return combined
	}
	if err := waitForNativeHealth(ctx, plan.HealthURL, 60*time.Second, nil, plan.FromVersion); err != nil {
		combined := fmt.Errorf("%w; previous service did not become healthy after rollback: %v", cause, err)
		writeStage(StageFailed, plan.FromVersion, combined.Error())
		return combined
	}
	writeStage(StageRolledBack, plan.FromVersion, cause.Error())
	_ = os.RemoveAll(filepath.Join(plan.StateDir, "staging", plan.JobID))
	return nil
}

// buildChildEnv preserves inherited process environment while stripping keys that were
// originally loaded from `.env` if that `.env` file still exists, so the restarted
// process cleanly re-reads any edits in `.env` without dropping real system env vars.
func buildChildEnv(plan NativeApplyPlan) []string {
	env := os.Environ()
	if len(plan.DotEnvKeys) == 0 || strings.TrimSpace(plan.DotEnvPath) == "" {
		return env
	}
	dotEnvPath := plan.DotEnvPath
	if !filepath.IsAbs(dotEnvPath) && strings.TrimSpace(plan.WorkDir) != "" {
		dotEnvPath = filepath.Join(plan.WorkDir, dotEnvPath)
	}
	if info, err := os.Stat(dotEnvPath); err != nil || info.IsDir() {
		return env
	}
	strip := make(map[string]bool, len(plan.DotEnvKeys))
	for _, key := range plan.DotEnvKeys {
		strip[key] = true
	}
	filtered := make([]string, 0, len(env))
	for _, entry := range env {
		key, _, found := strings.Cut(entry, "=")
		if found && strip[key] {
			continue
		}
		filtered = append(filtered, entry)
	}
	return filtered
}

func startDetachedNativeProcess(exePath string, args []string, workDir string, env []string, logPath string) (*exec.Cmd, <-chan error, error) {
	var childArgs []string
	if len(args) > 1 {
		childArgs = args[1:]
	}
	cmd := exec.Command(exePath, childArgs...)
	if strings.TrimSpace(workDir) != "" {
		cmd.Dir = workDir
	}
	if len(env) > 0 {
		cmd.Env = env
	}
	detachCmd(cmd)

	var logFile *os.File
	if strings.TrimSpace(logPath) != "" {
		_ = os.MkdirAll(filepath.Dir(logPath), 0o700)
		if opened, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
			logFile = opened
			cmd.Stdout = opened
			cmd.Stderr = opened
		}
	}
	if err := cmd.Start(); err != nil {
		if logFile != nil {
			_ = logFile.Close()
		}
		return nil, nil, err
	}
	if logFile != nil {
		_ = logFile.Close()
	}
	exited := make(chan error, 1)
	go func() {
		exited <- cmd.Wait()
	}()
	return cmd, exited, nil
}

func newLoopbackHealthClient() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	return &http.Client{Timeout: 3 * time.Second, Transport: transport}
}

func checkNativeHealthOnce(ctx context.Context, client *http.Client, healthURL, expectedVersion string) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, healthURL, nil)
	if err != nil {
		return false
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8192))
	if err != nil {
		return false
	}
	var payload struct {
		Status  string `json:"status"`
		Version string `json:"version"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return false
	}
	if payload.Status != "ok" && payload.Status != "degraded" {
		return false
	}
	reportedVersion := strings.TrimSpace(resp.Header.Get("X-OMC-Build-Version"))
	if reportedVersion == "" {
		reportedVersion = strings.TrimSpace(payload.Version)
	}
	if strings.TrimSpace(expectedVersion) != "" && !versionsEqual(reportedVersion, expectedVersion) {
		return false
	}
	return true
}

// waitForNativeHealth polls healthURL until HTTP 200 reports a valid JSON payload with
// `ok` or `degraded` status (matching deploy/native/healthcheck.sh) and, when
// expectedVersion is non-empty, matching version; returns immediately if exited fires.
func waitForNativeHealth(ctx context.Context, healthURL string, timeout time.Duration, exited <-chan error, expectedVersion string) error {
	if strings.TrimSpace(healthURL) == "" {
		return errors.New("health check URL is empty")
	}
	if timeout <= 0 {
		timeout = DefaultTiming().HealthTimeout
	}
	client := newLoopbackHealthClient()
	if checkNativeHealthOnce(ctx, client, healthURL, expectedVersion) {
		return nil
	}
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	ticker := time.NewTicker(400 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-exited:
			if err != nil {
				return fmt.Errorf("replacement exited before passing health check: %w", err)
			}
			return errors.New("replacement exited before passing health check")
		case <-deadline.C:
			return fmt.Errorf("replacement did not pass health check within %s", timeout)
		case <-ticker.C:
			if checkNativeHealthOnce(ctx, client, healthURL, expectedVersion) {
				return nil
			}
		}
	}
}
