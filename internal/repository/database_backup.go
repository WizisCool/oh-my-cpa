package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	appcrypto "github.com/oh-my-cpa/oh-my-cpa/internal/crypto"
	"github.com/oh-my-cpa/oh-my-cpa/migrations"
)

var (
	ErrBackupSchemaNewer = errors.New("backup schema is newer than this OMC version")
	// ErrDatabaseRebuildDirSync reports that a rebuilt database already replaced
	// the original path, so retrying would rebuild the installed file rather than
	// retry installation of the original.
	ErrDatabaseRebuildDirSync = errors.New("database replacement installed, but directory sync failed and crash durability is unconfirmed")
)

// SnapshotDatabase holds the database's maintenance gate only while SQLite creates
// its consistent file image. Encryption and delivery must happen after it returns.
func (db *DB) SnapshotDatabase(ctx context.Context, path string) error {
	if err := db.writeGate.enterMaintenance(ctx); err != nil {
		return err
	}
	defer db.writeGate.leaveMaintenance()
	work := openGatedPool(db.path, db.tuning, db.writeGate)
	defer work.Close()
	work.SetMaxOpenConns(1)
	if _, err := work.ExecContext(withMaintenanceContext(ctx), `VACUUM INTO ?`, path); err != nil {
		return fmt.Errorf("snapshot database: %w", err)
	}
	return os.Chmod(path, 0o600)
}

// RequireBackupSpace accounts against the writable data volume, including scratch
// files; a failed measurement is not permission to proceed with a destructive job.
func RequireBackupSpace(directory string, bytes uint64) error {
	free, err := availableBytes(directory)
	if err != nil {
		return fmt.Errorf("measure backup disk space: %w", err)
	}
	if free < bytes {
		return ErrInsufficientDiskSpace
	}
	return nil
}

// BackupSchemaVersion is derived from the migration files rather than maintained
// as another version literal beside the migration engine.
func BackupSchemaVersion() int {
	entries, _ := fs.ReadDir(migrations.Files, ".")
	version := 0
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".sql") {
			if next := migrationVersionMust(entry.Name()); next > version {
				version = next
			}
		}
	}
	return version
}

func backupReadOnly(ctx context.Context, path string) (*sql.DB, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	uri := (&url.URL{Scheme: "file", Path: filepath.ToSlash(absolute)}).String()
	database, err := sql.Open("sqlite", uri+"?mode=ro&immutable=1&_pragma=query_only(1)&_pragma=trusted_schema(0)&_pragma=mmap_size(0)")
	if err != nil {
		return nil, err
	}
	database.SetMaxOpenConns(1)
	if err := database.PingContext(ctx); err != nil {
		database.Close()
		return nil, err
	}
	return database, nil
}

// ValidateDatabaseBackup treats the upload as an untrusted database, not as an
// application repository: opening it must not run migrations or startup hooks.
// The authenticated backup manifest is checked before this storage-level validation.
func ValidateDatabaseBackup(ctx context.Context, path string) (int, error) {
	database, err := backupReadOnly(ctx, path)
	if err != nil {
		return 0, errors.New("backup database cannot be opened")
	}
	defer database.Close()
	if err := checkBackupIntegrity(ctx, database); err != nil {
		return 0, err
	}
	rows, err := database.QueryContext(ctx, `SELECT version FROM schema_migrations ORDER BY version`)
	if err != nil {
		return 0, errors.New("backup migration history is invalid")
	}
	var applied []int
	for rows.Next() {
		var version int
		if err := rows.Scan(&version); err != nil {
			rows.Close()
			return 0, err
		}
		applied = append(applied, version)
	}
	err = errors.Join(rows.Err(), rows.Close())
	if err != nil {
		return 0, err
	}
	if len(applied) == 0 {
		return 0, errors.New("backup migration history is empty")
	}
	if applied[0] <= 0 {
		return 0, errors.New("backup migration history is invalid")
	}
	version := applied[len(applied)-1]
	if version > BackupSchemaVersion() {
		return 0, ErrBackupSchemaNewer
	}
	entries, err := fs.ReadDir(migrations.Files, ".")
	if err != nil {
		return 0, err
	}
	// Match the migrator's supported histories: shipped migrations are required,
	// but retained records from development branches must not invalidate a backup.
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".sql") {
			next := migrationVersionMust(entry.Name())
			if next <= version && !slices.Contains(applied, next) {
				return 0, fmt.Errorf("backup migration history is missing required version %03d", next)
			}
		}
	}
	return version, nil
}

func checkBackupIntegrity(ctx context.Context, database *sql.DB) error {
	rows, err := database.QueryContext(ctx, `PRAGMA integrity_check`)
	if err != nil {
		return errors.New("backup database integrity check failed")
	}
	count := 0
	for rows.Next() {
		var result string
		if rows.Scan(&result) != nil || result != "ok" {
			rows.Close()
			return errors.New("backup database integrity check failed")
		}
		count++
	}
	err = errors.Join(rows.Err(), rows.Close())
	if err != nil || count != 1 {
		return errors.New("backup database integrity check failed")
	}
	rows, err = database.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		return errors.New("backup foreign key check failed")
	}
	hasViolation := rows.Next()
	err = errors.Join(rows.Err(), rows.Close())
	if hasViolation || err != nil {
		return errors.New("backup foreign key check failed")
	}
	return nil
}

// PrepareDatabaseBackup upgrades only the isolated, already-validated candidate.
func PrepareDatabaseBackup(ctx context.Context, path string, cipher *appcrypto.Cipher) error {
	if _, err := ValidateDatabaseBackup(ctx, path); err != nil {
		return err
	}
	database, err := Open(ctx, path, WithCipher(cipher))
	if err != nil {
		return err
	}
	if err := database.Close(); err != nil {
		return err
	}
	_, err = ValidateDatabaseBackup(ctx, path)
	return err
}

// SnapshotStoppedDatabase is the offline/startup counterpart of SnapshotDatabase.
// Its caller holds the process lock, so it needs no application maintenance gate.
func SnapshotStoppedDatabase(ctx context.Context, source, destination string) error {
	absolute, err := filepath.Abs(source)
	if err != nil {
		return err
	}
	destAbs, err := filepath.Abs(destination)
	if err != nil {
		return err
	}
	uri := sqliteFileURI(absolute)
	database, err := sql.Open("sqlite", uri+"?mode=rw&_pragma=busy_timeout(5000)")
	if err != nil {
		return err
	}
	defer database.Close()
	database.SetMaxOpenConns(1)
	var sourceAutoVacuum int64
	if err := database.QueryRowContext(ctx, `PRAGMA auto_vacuum`).Scan(&sourceAutoVacuum); err != nil {
		return fmt.Errorf("read stopped database auto_vacuum: %w", err)
	}
	// Compact snapshots to the current default page size and incremental auto_vacuum
	// without mutating the source file. Only NONE (0) can be queued on the source
	// connection without writing to it; FULL (1) would rewrite the source header in
	// place, so it is converted on the snapshot copy after VACUUM INTO instead.
	pragmas := []string{
		fmt.Sprintf(`PRAGMA cache_size = -%d`, DefaultSQLiteCacheSizeMB*1024),
		fmt.Sprintf(`PRAGMA page_size = %d`, DefaultSQLitePageSize),
	}
	if sourceAutoVacuum == 0 {
		pragmas = append(pragmas, `PRAGMA auto_vacuum = INCREMENTAL`)
	}
	for _, pragma := range pragmas {
		if _, err := database.ExecContext(ctx, pragma); err != nil {
			return fmt.Errorf("prepare stopped database snapshot: %w", err)
		}
	}
	if _, err := database.ExecContext(ctx, `VACUUM INTO ?`, destAbs); err != nil {
		return fmt.Errorf("snapshot stopped database: %w", err)
	}
	if err := os.Chmod(destAbs, 0o600); err != nil {
		return err
	}
	if sourceAutoVacuum == 1 {
		snapshotDB, err := sql.Open("sqlite", sqliteFileURI(destAbs)+"?mode=rw&_pragma=busy_timeout(5000)")
		if err != nil {
			return fmt.Errorf("open stopped database snapshot: %w", err)
		}
		snapshotDB.SetMaxOpenConns(1)
		_, execErr := snapshotDB.ExecContext(ctx, `PRAGMA auto_vacuum = INCREMENTAL`)
		closeErr := snapshotDB.Close()
		if err := errors.Join(execErr, closeErr); err != nil {
			return fmt.Errorf("configure snapshot auto_vacuum: %w", err)
		}
	}
	return nil
}

// DatabaseRebuildReport describes a completed offline lossless database rebuild.
type DatabaseRebuildReport struct {
	PageSizeBefore   int64  `json:"page_size_before"`
	PageSizeAfter    int64  `json:"page_size_after"`
	AutoVacuumBefore int64  `json:"auto_vacuum_before"`
	AutoVacuumAfter  int64  `json:"auto_vacuum_after"`
	PageCountBefore  int64  `json:"page_count_before"`
	PageCountAfter   int64  `json:"page_count_after"`
	BytesBefore      int64  `json:"bytes_before"`
	BytesAfter       int64  `json:"bytes_after"`
	ReclaimedBytes   int64  `json:"reclaimed_bytes"`
	Integrity        string `json:"integrity"`
}

// RebuildStoppedDatabase losslessly rebuilds a stopped SQLite database into a
// verified sibling file at DefaultSQLitePageSize (16 KiB) with incremental
// auto_vacuum, WAL mode, and refreshed bounded sqlite_stat1 statistics, then
// atomically replaces the original file while preserving file ownership.
// The caller must hold the exclusive database lock and exclude all database
// access for the entire rebuild.
func RebuildStoppedDatabase(ctx context.Context, databasePath string, tuning SQLiteTuning) (DatabaseRebuildReport, error) {
	return rebuildStoppedDatabase(ctx, databasePath, tuning, availableBytes, syncDatabaseDirectory)
}

func rebuildStoppedDatabase(
	ctx context.Context,
	databasePath string,
	tuning SQLiteTuning,
	freeSpace func(string) (uint64, error),
	syncDir func(string) error,
) (DatabaseRebuildReport, error) {
	var report DatabaseRebuildReport
	resolvedTuning, err := tuning.normalize()
	if err != nil {
		return report, err
	}
	absolute, err := filepath.Abs(databasePath)
	if err != nil {
		return report, fmt.Errorf("resolve database path: %w", err)
	}
	info, err := os.Lstat(absolute)
	if err != nil {
		return report, fmt.Errorf("stat database file: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return report, errors.New("database path must not be a symlink")
	}
	if !info.Mode().IsRegular() {
		return report, errors.New("database path is not a regular file")
	}
	directory := filepath.Dir(absolute)
	if !testing.Testing() {
		if _, configured := os.LookupEnv("SQLITE_TMPDIR"); !configured {
			if err := os.Setenv("SQLITE_TMPDIR", directory); err != nil {
				return report, fmt.Errorf("set SQLite temporary directory: %w", err)
			}
		}
	}
	beforeFootprint := (&DB{path: absolute}).FileFootprint()
	report.BytesBefore = beforeFootprint.TotalBytes

	// Require room for the staged copy plus SQLite scratch work before writing anything.
	requiredBytes := uint64(beforeFootprint.TotalBytes)*2 + (16 << 20)
	freeBytes, err := freeSpace(directory)
	if err != nil {
		return report, fmt.Errorf("measure free disk space: %w", err)
	}
	if freeBytes < requiredBytes {
		return report, fmt.Errorf("%w: rebuild needs at least %d bytes free and %d are available", ErrInsufficientDiskSpace, requiredBytes, freeBytes)
	}

	stagingDir, err := os.MkdirTemp(directory, ".rebuild-")
	if err != nil {
		return report, fmt.Errorf("create rebuild staging directory: %w", err)
	}
	defer os.RemoveAll(stagingDir)
	if err := os.Chmod(stagingDir, 0o700); err != nil {
		return report, fmt.Errorf("protect rebuild staging directory: %w", err)
	}
	stagedPath := filepath.Join(stagingDir, "rebuilt.db")

	sourceDB, err := sql.Open("sqlite", sqliteFileURI(absolute)+"?mode=rw&_pragma=busy_timeout(5000)")
	if err != nil {
		return report, fmt.Errorf("open source database: %w", err)
	}
	sourceClosed := false
	defer func() {
		if !sourceClosed {
			_ = sourceDB.Close()
		}
	}()
	sourceDB.SetMaxOpenConns(1)
	if err := sourceDB.QueryRowContext(ctx, `PRAGMA page_size`).Scan(&report.PageSizeBefore); err != nil {
		return report, fmt.Errorf("read source page_size: %w", err)
	}
	if err := sourceDB.QueryRowContext(ctx, `PRAGMA auto_vacuum`).Scan(&report.AutoVacuumBefore); err != nil {
		return report, fmt.Errorf("read source auto_vacuum: %w", err)
	}
	if err := sourceDB.QueryRowContext(ctx, `PRAGMA page_count`).Scan(&report.PageCountBefore); err != nil {
		return report, fmt.Errorf("read source page_count: %w", err)
	}

	// VACUUM INTO copies all committed main + WAL pages into a new file at the
	// target page size without mutating the source database. Only NONE (0) can
	// be switched via PRAGMA auto_vacuum on the source connection without writing
	// to the source header; FULL (1) is switched on the staged copy afterwards.
	sourcePragmas := []string{
		fmt.Sprintf(`PRAGMA cache_size = -%d`, resolvedTuning.CacheSizeMB*1024),
		fmt.Sprintf(`PRAGMA page_size = %d`, DefaultSQLitePageSize),
	}
	if report.AutoVacuumBefore == 0 {
		sourcePragmas = append(sourcePragmas, `PRAGMA auto_vacuum = INCREMENTAL`)
	}
	for _, pragma := range sourcePragmas {
		if _, err := sourceDB.ExecContext(ctx, pragma); err != nil {
			return report, fmt.Errorf("configure rebuild snapshot: %w", err)
		}
	}
	if _, err := sourceDB.ExecContext(ctx, `VACUUM INTO ?`, stagedPath); err != nil {
		return report, fmt.Errorf("rebuild database via VACUUM INTO: %w", err)
	}
	if err := os.Chmod(stagedPath, 0o600); err != nil {
		return report, fmt.Errorf("protect rebuilt database: %w", err)
	}

	// Configure incremental auto_vacuum (for FULL sources), WAL mode, and freshly
	// computed bounded sqlite_stat1 stats on the staged copy, then checkpoint and
	// close cleanly so no -wal/-shm sidecars remain.
	stagedDB, err := sql.Open("sqlite", sqliteFileURI(stagedPath)+"?mode=rw&_pragma=busy_timeout(5000)")
	if err != nil {
		return report, fmt.Errorf("open rebuilt database: %w", err)
	}
	stagedDB.SetMaxOpenConns(1)
	if report.AutoVacuumBefore == 1 {
		if _, err := stagedDB.ExecContext(ctx, `PRAGMA auto_vacuum = INCREMENTAL`); err != nil {
			_ = stagedDB.Close()
			return report, fmt.Errorf("configure rebuilt auto_vacuum: %w", err)
		}
	}
	if err := stagedDB.QueryRowContext(ctx, `PRAGMA page_size`).Scan(&report.PageSizeAfter); err != nil {
		_ = stagedDB.Close()
		return report, fmt.Errorf("read rebuilt page_size: %w", err)
	}
	if err := stagedDB.QueryRowContext(ctx, `PRAGMA auto_vacuum`).Scan(&report.AutoVacuumAfter); err != nil {
		_ = stagedDB.Close()
		return report, fmt.Errorf("read rebuilt auto_vacuum: %w", err)
	}
	if report.PageSizeAfter != DefaultSQLitePageSize || report.AutoVacuumAfter != AutoVacuumIncremental {
		_ = stagedDB.Close()
		return report, fmt.Errorf("rebuilt database geometry mismatch: page_size=%d auto_vacuum=%d", report.PageSizeAfter, report.AutoVacuumAfter)
	}
	for _, pragma := range []string{
		fmt.Sprintf(`PRAGMA cache_size = -%d`, resolvedTuning.CacheSizeMB*1024),
		`PRAGMA foreign_keys = 1`,
		`PRAGMA journal_mode = WAL`,
		`PRAGMA synchronous = NORMAL`,
		fmt.Sprintf(`PRAGMA analysis_limit = %d`, DefaultSQLiteAnalysisLimit),
		`ANALYZE`,
	} {
		if _, err := stagedDB.ExecContext(ctx, pragma); err != nil {
			_ = stagedDB.Close()
			return report, fmt.Errorf("finalize rebuilt database (%s): %w", pragma, err)
		}
	}
	var stagedBusy, stagedLog, stagedCkpt int64
	if err := stagedDB.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&stagedBusy, &stagedLog, &stagedCkpt); err != nil {
		_ = stagedDB.Close()
		return report, fmt.Errorf("checkpoint rebuilt database: %w", err)
	}
	if stagedBusy != 0 {
		_ = stagedDB.Close()
		return report, errors.New("rebuilt database checkpoint was blocked")
	}
	if err := stagedDB.QueryRowContext(ctx, `PRAGMA page_count`).Scan(&report.PageCountAfter); err != nil {
		_ = stagedDB.Close()
		return report, fmt.Errorf("read rebuilt page_count: %w", err)
	}
	if err := stagedDB.Close(); err != nil {
		return report, fmt.Errorf("close rebuilt database: %w", err)
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if _, err := os.Stat(stagedPath + suffix); err == nil {
			return report, fmt.Errorf("rebuilt database left unexpected %s sidecar", suffix)
		} else if !errors.Is(err, os.ErrNotExist) {
			return report, err
		}
	}

	// Verify full integrity, foreign keys, and schema_migrations before touching
	// the source database.
	if _, err := ValidateDatabaseBackup(ctx, stagedPath); err != nil {
		return report, fmt.Errorf("verify rebuilt database: %w", err)
	}
	if err := preserveFileOwnership(stagedPath, info); err != nil {
		return report, err
	}
	if err := os.Chmod(stagedPath, 0o600); err != nil {
		return report, fmt.Errorf("protect rebuilt database: %w", err)
	}
	if err := syncFile(stagedPath); err != nil {
		return report, fmt.Errorf("sync rebuilt database: %w", err)
	}

	// Fold and close the source database before swapping. The caller must exclude
	// all database access for the entire rebuild; a busy checkpoint is an abort
	// check rather than proof that no other access occurred.
	var sourceBusy, sourceLog, sourceCkpt int64
	if err := sourceDB.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&sourceBusy, &sourceLog, &sourceCkpt); err != nil {
		return report, fmt.Errorf("checkpoint source database: %w", err)
	}
	if sourceBusy != 0 {
		return report, errors.New("source database is busy; stop OMC before rebuilding")
	}
	sourceClosed = true
	if err := sourceDB.Close(); err != nil {
		return report, fmt.Errorf("close source database: %w", err)
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if err := os.Remove(absolute + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			return report, fmt.Errorf("remove source %s sidecar: %w", suffix, err)
		}
	}
	if err := os.Rename(stagedPath, absolute); err != nil {
		return report, fmt.Errorf("replace database file: %w", err)
	}
	if err := syncDir(directory); err != nil {
		return report, fmt.Errorf("%w: %w", ErrDatabaseRebuildDirSync, err)
	}

	afterFootprint := (&DB{path: absolute}).FileFootprint()
	report.BytesAfter = afterFootprint.TotalBytes
	if report.BytesAfter < report.BytesBefore {
		report.ReclaimedBytes = report.BytesBefore - report.BytesAfter
	}
	report.Integrity = "ok"
	return report, nil
}

func sqliteFileURI(absolutePath string) string {
	slashed := filepath.ToSlash(absolutePath)
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	return (&url.URL{Scheme: "file", Path: slashed}).String()
}

func syncFile(path string) error {
	file, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	syncErr := file.Sync()
	closeErr := file.Close()
	return errors.Join(syncErr, closeErr)
}

func syncDatabaseDirectory(path string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	syncErr := dir.Sync()
	closeErr := dir.Close()
	return errors.Join(syncErr, closeErr)
}

// RecordStoppedDatabaseAudit does not migrate the source just to export it.
// The CLI holds the same exclusive file lock as the running application.
func RecordStoppedDatabaseAudit(ctx context.Context, path string, event AuditEvent) error {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	uri := sqliteFileURI(absolute)
	database, err := sql.Open("sqlite", uri+"?mode=rw&_pragma=busy_timeout(5000)")
	if err != nil {
		return err
	}
	defer database.Close()
	database.SetMaxOpenConns(1)
	_, err = New(&DB{SQL: database}).RecordAuditEvent(ctx, event)
	return err
}
