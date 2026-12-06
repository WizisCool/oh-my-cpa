//go:build windows

package repository

import "os"

func preserveFileOwnership(string, os.FileInfo) error {
	return nil
}
