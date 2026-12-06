//go:build !windows

package repository

import (
	"fmt"
	"os"
	"syscall"
)

func preserveFileOwnership(path string, source os.FileInfo) error {
	srcStat, ok := source.Sys().(*syscall.Stat_t)
	if !ok {
		return nil
	}
	dstInfo, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("stat staged database file: %w", err)
	}
	if dstStat, ok := dstInfo.Sys().(*syscall.Stat_t); ok && dstStat.Uid == srcStat.Uid && dstStat.Gid == srcStat.Gid {
		return nil
	}
	if err := os.Chown(path, int(srcStat.Uid), int(srcStat.Gid)); err != nil {
		return fmt.Errorf("preserve database file ownership (%d:%d): %w", srcStat.Uid, srcStat.Gid, err)
	}
	return nil
}
