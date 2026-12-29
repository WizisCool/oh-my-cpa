//go:build windows

package updater

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

const (
	windowsFileRetryLimit   = 15 * time.Second
	windowsFileRetryBackoff = 200 * time.Millisecond
)

func isWindowsRetryableFileError(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, windows.ERROR_ACCESS_DENIED) ||
		errors.Is(err, windows.ERROR_SHARING_VIOLATION) ||
		errors.Is(err, windows.ERROR_LOCK_VIOLATION)
}

func isDirWritable(dir string) bool {
	if dir == "" {
		return false
	}
	probe, err := os.CreateTemp(dir, ".omc-write-probe-*")
	if err != nil {
		return false
	}
	name := probe.Name()
	_ = probe.Close()
	_ = os.Remove(name)
	return true
}

func renameFileRetry(oldPath, newPath string) error {
	deadline := time.Now().Add(windowsFileRetryLimit)
	for {
		err := os.Rename(oldPath, newPath)
		if err == nil {
			return nil
		}
		if !isWindowsRetryableFileError(err) || time.Now().After(deadline) {
			return err
		}
		time.Sleep(windowsFileRetryBackoff)
	}
}

func removeFileRetry(path string) error {
	deadline := time.Now().Add(windowsFileRetryLimit)
	for {
		err := os.Remove(path)
		if err == nil || errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if !isWindowsRetryableFileError(err) || time.Now().After(deadline) {
			return err
		}
		time.Sleep(windowsFileRetryBackoff)
	}
}

func syncParentDirErr(_ string) error {
	// NTFS persists file metadata on Close/Rename; directory handles cannot be FlushFileBuffers'd without SeBackupPrivilege.
	return nil
}

func copyExecutableFile(src, dst string) error {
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
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := renameFileRetry(tmpPath, dst); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

// swapExecutable replaces exePath on Windows NTFS by renaming the current image to
// backupPath first (permitted even while executing on the same volume) and then moving
// stagedPath into place, retrying brief antivirus or handle-release locks.
func swapExecutable(exePath, stagedPath, backupPath string) error {
	if _, err := os.Stat(exePath); err != nil {
		return fmt.Errorf("stat current executable: %w", err)
	}
	if err := removeFileRetry(backupPath); err != nil {
		return fmt.Errorf("clear previous backup: %w", err)
	}
	if err := renameFileRetry(exePath, backupPath); err != nil {
		return fmt.Errorf("move current executable to backup: %w", err)
	}
	if err := renameFileRetry(stagedPath, exePath); err != nil {
		_ = renameFileRetry(backupPath, exePath)
		return fmt.Errorf("move staged executable into place: %w", err)
	}
	return nil
}

func restoreExecutable(exePath, backupPath string) error {
	if _, err := os.Stat(backupPath); err != nil {
		return fmt.Errorf("backup executable missing: %w", err)
	}
	// If the failed new executable is still mapped (e.g. during Layer 1 self-rollback),
	// move it aside first so NTFS lets backupPath reclaim exePath.
	failedPath := exePath + ".omc-failed"
	_ = removeFileRetry(failedPath)
	if _, err := os.Stat(exePath); err == nil {
		if err := renameFileRetry(exePath, failedPath); err != nil {
			return fmt.Errorf("move failed executable aside: %w", err)
		}
	}
	if err := renameFileRetry(backupPath, exePath); err != nil {
		_ = renameFileRetry(failedPath, exePath)
		return fmt.Errorf("restore backup executable: %w", err)
	}
	_ = removeFileRetry(failedPath)
	return nil
}

func detachCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS | windows.CREATE_NO_WINDOW,
	}
}

func configureCancelableCmd(_ *exec.Cmd) {}

func isProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(handle)
	var code uint32
	if err := windows.GetExitCodeProcess(handle, &code); err != nil {
		return false
	}
	const stillActive = 259
	return code == stillActive
}

func waitForProcessExit(ctx context.Context, pid int) error {
	if pid <= 0 {
		return nil
	}
	handle, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(handle)

	for {
		event, err := windows.WaitForSingleObject(handle, 200)
		if err != nil || event == windows.WAIT_OBJECT_0 {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
}

func terminateProcess(ctx context.Context, pid int, _ time.Duration) error {
	if pid <= 0 {
		return nil
	}
	handle, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		if !isProcessAlive(pid) {
			return nil
		}
		return err
	}
	defer windows.CloseHandle(handle)
	if err := windows.TerminateProcess(handle, 1); err != nil && isProcessAlive(pid) {
		return err
	}
	for {
		event, err := windows.WaitForSingleObject(handle, 200)
		if err != nil || event == windows.WAIT_OBJECT_0 {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
}
