//go:build !windows

package updater

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

func isDirWritable(dir string) bool {
	if dir == "" {
		return false
	}
	return unix.Access(dir, unix.W_OK) == nil
}

func renameFileRetry(oldPath, newPath string) error {
	return os.Rename(oldPath, newPath)
}

func removeFileRetry(path string) error {
	err := os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func syncParentDir(path string) {
	_ = syncParentDirErr(path)
}

func syncParentDirErr(path string) error {
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	syncErr := dir.Sync()
	closeErr := dir.Close()
	if syncErr != nil && !errors.Is(syncErr, syscall.EINVAL) && !errors.Is(syncErr, syscall.EBADF) {
		return syncErr
	}
	return closeErr
}

func copyExecutableFile(src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	mode := info.Mode().Perm()
	if mode&0o111 == 0 {
		mode = 0o755
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".omc-copy-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := io.Copy(tmp, in); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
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
	if err := os.Rename(tmpPath, dst); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	syncParentDir(dst)
	return nil
}

// swapExecutable atomically replaces exePath with stagedPath while preserving a
// restorable backup at backupPath with the original executable's permissions.
func swapExecutable(exePath, stagedPath, backupPath string) error {
	info, err := os.Stat(exePath)
	if err != nil {
		return fmt.Errorf("stat current executable: %w", err)
	}
	mode := info.Mode().Perm()
	if mode&0o111 == 0 {
		mode = 0o755
	}
	if err := removeFileRetry(backupPath); err != nil {
		return fmt.Errorf("clear previous backup: %w", err)
	}
	// Prefer a hard link for zero-copy atomic backup on the same filesystem; fall back
	// to a full copy when hard links are disallowed.
	if err := os.Link(exePath, backupPath); err != nil {
		if copyErr := copyExecutableFile(exePath, backupPath); copyErr != nil {
			return fmt.Errorf("backup current executable: %w", copyErr)
		}
	}
	if err := os.Chmod(stagedPath, mode); err != nil {
		_ = removeFileRetry(backupPath)
		return fmt.Errorf("chmod staged executable: %w", err)
	}
	if err := os.Rename(stagedPath, exePath); err != nil {
		_ = removeFileRetry(backupPath)
		return fmt.Errorf("replace executable: %w", err)
	}
	syncParentDir(exePath)
	return nil
}

func restoreExecutable(exePath, backupPath string) error {
	if _, err := os.Stat(backupPath); err != nil {
		return fmt.Errorf("backup executable missing: %w", err)
	}
	if err := os.Rename(backupPath, exePath); err != nil {
		return fmt.Errorf("restore backup executable: %w", err)
	}
	syncParentDir(exePath)
	return nil
}

func detachCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

func configureCancelableCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}

func isProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	if err != nil && !errors.Is(err, syscall.EPERM) {
		return false
	}
	// On Linux, a terminated child that has not yet been reaped by its parent stays
	// in zombie ('Z') state and still answers kill(pid, 0) with nil. Treat zombies as dead.
	if raw, readErr := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid)); readErr == nil {
		text := string(raw)
		if closeParen := strings.LastIndexByte(text, ')'); closeParen >= 0 && closeParen+2 < len(text) {
			fields := strings.Fields(text[closeParen+2:])
			if len(fields) > 0 && fields[0] == "Z" {
				return false
			}
		}
	}
	return true
}

func waitForProcessExit(ctx context.Context, pid int) error {
	if pid <= 0 {
		return nil
	}
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		if !isProcessAlive(pid) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func terminateProcess(ctx context.Context, pid int, grace time.Duration) error {
	if pid <= 0 || !isProcessAlive(pid) {
		return nil
	}
	if grace <= 0 {
		grace = 10 * time.Second
	}
	if err := syscall.Kill(pid, syscall.SIGTERM); err != nil && !errors.Is(err, syscall.ESRCH) {
		return err
	}
	waitCtx, cancel := context.WithTimeout(ctx, grace)
	err := waitForProcessExit(waitCtx, pid)
	cancel()
	if err == nil {
		return nil
	}
	if killErr := syscall.Kill(pid, syscall.SIGKILL); killErr != nil && !errors.Is(killErr, syscall.ESRCH) {
		return killErr
	}
	killCtx, killCancel := context.WithTimeout(ctx, 5*time.Second)
	defer killCancel()
	return waitForProcessExit(killCtx, pid)
}
