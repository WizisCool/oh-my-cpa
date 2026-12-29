package updater

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

const maxExtractedBinaryBytes int64 = 128 << 20

// ExtractBinaryFromArchive extracts exactly one named regular executable file from a
// `.zip` or `.tar.gz` release archive to destinationPath, ignoring documentation and
// rejecting symlinks, special files, path traversal, duplicates, and oversized files.
func ExtractBinaryFromArchive(archivePath, binaryName, destinationPath string) error {
	cleanBinary := strings.TrimSpace(binaryName)
	if cleanBinary == "" || cleanBinary == "." || cleanBinary == ".." || strings.ContainsAny(cleanBinary, `/\`) {
		return fmt.Errorf("invalid target binary name %q", binaryName)
	}
	lower := strings.ToLower(archivePath)
	switch {
	case strings.HasSuffix(lower, ".zip"):
		return extractBinaryFromZip(archivePath, cleanBinary, destinationPath)
	case strings.HasSuffix(lower, ".tar.gz"), strings.HasSuffix(lower, ".tgz"):
		return extractBinaryFromTarGz(archivePath, cleanBinary, destinationPath)
	default:
		return fmt.Errorf("unsupported archive format %q", filepath.Base(archivePath))
	}
}

func matchesArchiveBinary(entryName, binaryName string) (bool, error) {
	if strings.Contains(entryName, "\\") {
		entryName = strings.ReplaceAll(entryName, "\\", "/")
	}
	if strings.HasPrefix(entryName, "/") {
		return false, fmt.Errorf("archive entry %q uses an absolute path", entryName)
	}
	trimmed := strings.TrimPrefix(entryName, "./")
	if trimmed == "" {
		return false, nil
	}
	parts := strings.Split(trimmed, "/")
	for _, part := range parts {
		if part == ".." {
			return false, fmt.Errorf("archive entry %q traverses parent directories", entryName)
		}
	}
	cleaned := path.Clean(trimmed)
	if cleaned == binaryName {
		return true, nil
	}
	// Allow a single top-level wrapper directory (e.g. "pkg/cli-proxy-api").
	if len(parts) == 2 && parts[1] == binaryName {
		return true, nil
	}
	return false, nil
}

func writeExtractedBinary(reader io.Reader, destinationPath string) error {
	dir := filepath.Dir(destinationPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create staging directory: %w", err)
	}
	file, err := os.OpenFile(destinationPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return fmt.Errorf("create extracted binary: %w", err)
	}
	written, copyErr := io.Copy(file, io.LimitReader(reader, maxExtractedBinaryBytes+1))
	syncErr := file.Sync()
	closeErr := file.Close()
	if copyErr != nil {
		_ = os.Remove(destinationPath)
		return fmt.Errorf("extract binary: %w", copyErr)
	}
	if syncErr != nil {
		_ = os.Remove(destinationPath)
		return fmt.Errorf("sync extracted binary: %w", syncErr)
	}
	if closeErr != nil {
		_ = os.Remove(destinationPath)
		return fmt.Errorf("close extracted binary: %w", closeErr)
	}
	if written == 0 {
		_ = os.Remove(destinationPath)
		return errors.New("extracted binary is empty")
	}
	if written > maxExtractedBinaryBytes {
		_ = os.Remove(destinationPath)
		return errors.New("extracted binary exceeds the size limit")
	}
	return nil
}

func extractBinaryFromZip(archivePath, binaryName, destinationPath string) error {
	reader, err := zip.OpenReader(archivePath)
	if err != nil {
		return fmt.Errorf("open zip archive: %w", err)
	}
	defer reader.Close()

	var matched *zip.File
	for _, entry := range reader.File {
		ok, err := matchesArchiveBinary(entry.Name, binaryName)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		if !entry.Mode().IsRegular() {
			return fmt.Errorf("archive entry %q is not a regular file", entry.Name)
		}
		if matched != nil {
			return fmt.Errorf("archive contains multiple %q entries", binaryName)
		}
		matched = entry
	}
	if matched == nil {
		return fmt.Errorf("archive does not contain %q", binaryName)
	}
	if matched.UncompressedSize64 > uint64(maxExtractedBinaryBytes) {
		return errors.New("extracted binary exceeds the size limit")
	}
	rc, err := matched.Open()
	if err != nil {
		return fmt.Errorf("read %q from zip archive: %w", matched.Name, err)
	}
	defer rc.Close()
	return writeExtractedBinary(rc, destinationPath)
}

func extractBinaryFromTarGz(archivePath, binaryName, destinationPath string) error {
	file, err := os.Open(archivePath)
	if err != nil {
		return fmt.Errorf("open tar.gz archive: %w", err)
	}
	defer file.Close()

	gz, err := gzip.NewReader(file)
	if err != nil {
		return fmt.Errorf("decompress tar.gz archive: %w", err)
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	extracted := false
	cleanupOnErr := func(err error) error {
		if extracted {
			_ = os.Remove(destinationPath)
		}
		return err
	}
	for {
		header, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return cleanupOnErr(fmt.Errorf("read tar.gz archive: %w", err))
		}
		ok, err := matchesArchiveBinary(header.Name, binaryName)
		if err != nil {
			return cleanupOnErr(err)
		}
		if !ok {
			continue
		}
		if header.Typeflag != tar.TypeReg {
			return cleanupOnErr(fmt.Errorf("archive entry %q is not a regular file", header.Name))
		}
		if extracted {
			return cleanupOnErr(fmt.Errorf("archive contains multiple %q entries", binaryName))
		}
		if header.Size > maxExtractedBinaryBytes {
			return cleanupOnErr(errors.New("extracted binary exceeds the size limit"))
		}
		if err := writeExtractedBinary(tr, destinationPath); err != nil {
			return cleanupOnErr(err)
		}
		extracted = true
	}
	if !extracted {
		return fmt.Errorf("archive does not contain %q", binaryName)
	}
	return nil
}
