package updater

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/release"
)

const (
	nativeJobFileName     = "job.json"
	nativePendingFileName = "pending-verify.json"
	nativeBackupSuffix    = ".omc-previous"
)

// PendingNativeVerify records a supervisor-managed binary swap awaiting first-boot
// readiness confirmation by the new OMC process. If initialization fails while this
// record exists, the new binary rolls itself back to BackupPath before exiting.
type PendingNativeVerify struct {
	JobID       string `json:"job_id"`
	Product     string `json:"product"`
	ExePath     string `json:"exe_path"`
	BackupPath  string `json:"backup_path"`
	FromVersion string `json:"from_version"`
	ToVersion   string `json:"to_version"`
	StartedAtMS int64  `json:"started_at_ms"`
}

func nativeJobPath(stateDir string) string {
	return filepath.Join(stateDir, nativeJobFileName)
}

func nativePendingPath(stateDir string) string {
	return filepath.Join(stateDir, nativePendingFileName)
}

func nativeHelperName() string {
	if runtime.GOOS == "windows" {
		return "omc-updater-helper.exe"
	}
	return "omc-updater-helper"
}

func writeJSONAtomic(path string, value any) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create state directory: %w", err)
	}
	encoded, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return fmt.Errorf("create temp state file: %w", err)
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(encoded); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := renameFileRetry(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := syncParentDirErr(path); err != nil {
		return fmt.Errorf("sync state directory: %w", err)
	}
	return nil
}

// WriteNativeJob atomically persists the current or terminal native update job.
func WriteNativeJob(stateDir string, job Job) error {
	if strings.TrimSpace(stateDir) == "" {
		return nil
	}
	return writeJSONAtomic(nativeJobPath(stateDir), job)
}

// ReadNativeJob reads the most recent persisted native update job, or returns nil if none exists.
func ReadNativeJob(stateDir string) *Job {
	if strings.TrimSpace(stateDir) == "" {
		return nil
	}
	raw, err := os.ReadFile(nativeJobPath(stateDir))
	if err != nil {
		return nil
	}
	var job Job
	if err := json.Unmarshal(raw, &job); err != nil || strings.TrimSpace(job.ID) == "" {
		return nil
	}
	return &job
}

// WritePendingNativeVerify atomically records a supervisor-managed swap awaiting startup verification.
func WritePendingNativeVerify(stateDir string, pending PendingNativeVerify) error {
	if strings.TrimSpace(stateDir) == "" {
		return errors.New("state directory is required")
	}
	return writeJSONAtomic(nativePendingPath(stateDir), pending)
}

// ReadPendingNativeVerify returns the active pending startup verification record, if any.
func ReadPendingNativeVerify(stateDir string) (*PendingNativeVerify, error) {
	if strings.TrimSpace(stateDir) == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(nativePendingPath(stateDir))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var pending PendingNativeVerify
	if err := json.Unmarshal(raw, &pending); err != nil {
		return nil, err
	}
	if strings.TrimSpace(pending.JobID) == "" || strings.TrimSpace(pending.ExePath) == "" || strings.TrimSpace(pending.BackupPath) == "" {
		return nil, errors.New("incomplete pending verify state")
	}
	return &pending, nil
}

// CompletePendingNativeVerify marks a supervisor-managed native OMC upgrade as done once
// the new process has successfully initialized and bound its listener. If the running
// binary version does not match the pending target version (for example, a power loss
// occurred after persisting pending-verify.json but before swapping the executable), the
// update is recorded as interrupted rather than completed.
func CompletePendingNativeVerify(stateDir, runningVersion string) {
	pending, err := ReadPendingNativeVerify(stateDir)
	if err != nil || pending == nil {
		return
	}
	running := strings.TrimSpace(runningVersion)
	target := strings.TrimSpace(pending.ToVersion)
	if target != "" && !versionsEqual(running, target) {
		_ = WriteNativeJob(stateDir, Job{
			ID:           pending.JobID,
			Product:      pending.Product,
			Stage:        StageFailed,
			Error:        fmt.Sprintf("update interrupted before replacement %s started (running %s)", target, running),
			FromVersion:  pending.FromVersion,
			ToVersion:    running,
			StartedAtMS:  pending.StartedAtMS,
			FinishedAtMS: time.Now().UnixMilli(),
		})
		_ = removeFileRetry(nativePendingPath(stateDir))
		return
	}
	toVersion := running
	if toVersion == "" {
		toVersion = target
	}
	_ = WriteNativeJob(stateDir, Job{
		ID:           pending.JobID,
		Product:      pending.Product,
		Stage:        StageDone,
		FromVersion:  pending.FromVersion,
		ToVersion:    toVersion,
		StartedAtMS:  pending.StartedAtMS,
		FinishedAtMS: time.Now().UnixMilli(),
	})
	_ = removeFileRetry(nativePendingPath(stateDir))
	_ = removeFileRetry(pending.BackupPath)
}

func versionsEqual(a, b string) bool {
	a = strings.TrimSpace(a)
	b = strings.TrimSpace(b)
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	return release.CompareVersions(a, b).State == release.UpToDate
}

// RollbackPendingNativeVerify restores the previous executable when a supervisor-managed
// native upgrade fails to initialize on its first boot. Returns true only when
// restoration succeeded and the pending record was cleared.
func RollbackPendingNativeVerify(stateDir string, cause error) bool {
	pending, err := ReadPendingNativeVerify(stateDir)
	if err != nil || pending == nil {
		return false
	}
	restoreErr := restoreExecutable(pending.ExePath, pending.BackupPath)
	stage := StageRolledBack
	errText := ""
	if cause != nil {
		errText = cause.Error()
	}
	if restoreErr != nil {
		stage = StageFailed
		if errText != "" {
			errText = errText + "; rollback failed: " + restoreErr.Error()
		} else {
			errText = "rollback failed: " + restoreErr.Error()
		}
	}
	_ = WriteNativeJob(stateDir, Job{
		ID:           pending.JobID,
		Product:      pending.Product,
		Stage:        stage,
		Error:        errText,
		FromVersion:  pending.FromVersion,
		ToVersion:    pending.FromVersion,
		StartedAtMS:  pending.StartedAtMS,
		FinishedAtMS: time.Now().UnixMilli(),
	})
	if restoreErr != nil {
		// Preserve pending-verify.json so a subsequent startup can retry rollback once
		// permissions or locks clear.
		return false
	}
	_ = removeFileRetry(nativePendingPath(stateDir))
	return true
}

// CleanupNativeArtifacts removes stale previous-version backups and helper binaries once
// the updated process is running and no pending verification needs the backup.
func CleanupNativeArtifacts(stateDir, currentExePath string) {
	if strings.TrimSpace(stateDir) == "" {
		return
	}
	if pending, _ := ReadPendingNativeVerify(stateDir); pending != nil {
		return
	}
	// Do not delete artifacts while an active job is still in progress.
	if job := ReadNativeJob(stateDir); job != nil && !job.IsFinished() {
		return
	}
	if exe := strings.TrimSpace(currentExePath); exe != "" {
		if resolved, err := filepath.EvalSymlinks(exe); err == nil && resolved != "" {
			exe = resolved
		}
		_ = removeFileRetry(exe + nativeBackupSuffix)
		_ = removeFileRetry(exe + ".omc-failed")
	}
	_ = removeFileRetry(filepath.Join(stateDir, nativeHelperName()))
	_ = os.RemoveAll(filepath.Join(stateDir, "staging"))
}
