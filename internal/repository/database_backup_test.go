package repository

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	appcrypto "github.com/oh-my-cpa/oh-my-cpa/internal/crypto"
)

func TestDatabaseSnapshotPreservesWALAndMigrationHistory(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	directory := t.TempDir()
	cipher, _ := appcrypto.New("database-backup-test-master-key-0123456789")
	database, err := Open(ctx, filepath.Join(directory, "live.db"), WithCipher(cipher), withMigrationsUntil(56))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if _, err := database.SQL.ExecContext(ctx, `PRAGMA wal_autocheckpoint=0`); err != nil {
		t.Fatal(err)
	}
	if _, err := database.SQL.ExecContext(ctx, `INSERT INTO ui_preferences(pref_key,pref_value,updated_at_ms) VALUES('backup-test','{"preserved":true}',1)`); err != nil {
		t.Fatal(err)
	}
	// Upgraded development databases retain migration records whose scripts are no
	// longer embedded. They remain part of the supported history after repair.
	if _, err := database.SQL.ExecContext(ctx, `INSERT INTO schema_migrations(version,applied_at) VALUES(54,1000),(55,1000)`); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(directory, "snapshot.db")
	if err := database.SnapshotDatabase(ctx, path); err != nil {
		t.Fatal(err)
	}
	if _, err := ValidateDatabaseBackup(ctx, path); err != nil {
		t.Fatal(err)
	}
	if err := PrepareDatabaseBackup(ctx, path, cipher); err != nil {
		t.Fatalf("prepare older backup: %v", err)
	}
	if version, err := ValidateDatabaseBackup(ctx, path); err != nil || version != BackupSchemaVersion() {
		t.Fatalf("prepared schema: %d %v", version, err)
	}
	snapshot, err := backupReadOnly(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	var value string
	if err := snapshot.QueryRowContext(ctx, `SELECT pref_value FROM ui_preferences WHERE pref_key='backup-test'`).Scan(&value); err != nil || value != `{"preserved":true}` {
		t.Fatalf("WAL row missing: %s, %v", value, err)
	}
	var historicalCount int
	if err := snapshot.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations WHERE version IN (54,55) AND applied_at=1000`).Scan(&historicalCount); err != nil || historicalCount != 2 {
		t.Fatalf("retained migration history changed: count=%d error=%v", historicalCount, err)
	}
	snapshot.Close()
	for _, invalid := range []struct {
		name  string
		query string
	}{
		{"future version", `INSERT INTO schema_migrations(version,applied_at) VALUES(999999,1)`},
		{"missing required migration", `DELETE FROM schema_migrations WHERE version=1`},
		{"nonpositive version", `INSERT INTO schema_migrations(version,applied_at) VALUES(0,1)`},
	} {
		t.Run(invalid.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "invalid.db")
			if err := database.SnapshotDatabase(ctx, path); err != nil {
				t.Fatal(err)
			}
			corrupted, err := Open(ctx, path, WithCipher(cipher))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := corrupted.SQL.ExecContext(ctx, invalid.query); err != nil {
				corrupted.Close()
				t.Fatal(err)
			}
			corrupted.Close()
			_, err = ValidateDatabaseBackup(ctx, path)
			if err == nil {
				t.Fatal("invalid migration history was accepted")
			}
			if invalid.name == "future version" && !errors.Is(err, ErrBackupSchemaNewer) {
				t.Fatalf("future schema: %v", err)
			}
		})
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm()&0o077 != 0 {
		t.Fatal("snapshot permissions are not private")
	}
}

func seedLegacy4KDatabase(t *testing.T, path string) {
	t.Helper()
	ctx := context.Background()
	raw, err := sql.Open("sqlite", path+"?_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.ExecContext(ctx, `CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at INTEGER NOT NULL)`); err != nil {
		raw.Close()
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.SQL.ExecContext(ctx, `
		INSERT INTO cpa_instances (id, name, base_url, usage_addr, management_key_ciphertext, management_key_nonce, status, created_at, updated_at)
		VALUES ('default', 'Default', 'http://127.0.0.1:8317', '', x'00', x'00', 'ok', 0, 0);
		WITH RECURSIVE seq(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM seq WHERE n < 200)
		INSERT INTO usage_events (instance_id, event_key, api_group_key, model, timestamp_ms, created_at_ms, response_headers)
		SELECT 'default', 'legacy-' || n, 'group', 'gpt-5', 1700000000000 + n, 1700000000000, printf('%02100d', n)
		FROM seq;
		DELETE FROM usage_events WHERE id <= 50;`); err != nil {
		db.Close()
		t.Fatal(err)
	}
	var pageSize, autoVacuum int64
	if err := db.SQL.QueryRowContext(ctx, `PRAGMA page_size`).Scan(&pageSize); err != nil || pageSize != 4096 {
		db.Close()
		t.Fatalf("seeded legacy page_size = %d (err=%v), want 4096", pageSize, err)
	}
	if err := db.SQL.QueryRowContext(ctx, `PRAGMA auto_vacuum`).Scan(&autoVacuum); err != nil || autoVacuum != 0 {
		db.Close()
		t.Fatalf("seeded legacy auto_vacuum = %d (err=%v), want 0", autoVacuum, err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestRebuildStoppedDatabaseUpgradesLegacy4KLosslessly(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	directory := t.TempDir()
	path := filepath.Join(directory, "legacy.db")
	seedLegacy4KDatabase(t, path)

	if got := sqliteFileURI("C:/data/oh-my-cpa.db"); got != "file:///C:/data/oh-my-cpa.db" {
		t.Fatalf("sqliteFileURI(windows) = %q, want file:///C:/data/oh-my-cpa.db", got)
	}
	if got := sqliteFileURI("/data/oh-my-cpa.db"); got != "file:///data/oh-my-cpa.db" {
		t.Fatalf("sqliteFileURI(unix) = %q, want file:///data/oh-my-cpa.db", got)
	}

	// Insufficient disk space must fail closed before touching the original file.
	if _, err := rebuildStoppedDatabase(ctx, path, SQLiteTuning{}, func(string) (uint64, error) { return 0, nil }, syncDatabaseDirectory); !errors.Is(err, ErrInsufficientDiskSpace) || errors.Is(err, ErrDatabaseRebuildDirSync) {
		t.Fatalf("low-disk rebuild error = %v, want ErrInsufficientDiskSpace (not dir-sync)", err)
	}

	// SnapshotStoppedDatabase should also produce a 16 KiB incremental snapshot
	// without mutating the 4 KiB source database.
	snapPath := filepath.Join(directory, "snapshot.db")
	if err := SnapshotStoppedDatabase(ctx, path, snapPath); err != nil {
		t.Fatalf("snapshot stopped database: %v", err)
	}
	snap, err := backupReadOnly(ctx, snapPath)
	if err != nil {
		t.Fatal(err)
	}
	var snapPageSize, snapAutoVacuum int64
	if err := snap.QueryRowContext(ctx, `PRAGMA page_size`).Scan(&snapPageSize); err != nil || snapPageSize != DefaultSQLitePageSize {
		snap.Close()
		t.Fatalf("snapshot page_size = %d (err=%v), want %d", snapPageSize, err, DefaultSQLitePageSize)
	}
	if err := snap.QueryRowContext(ctx, `PRAGMA auto_vacuum`).Scan(&snapAutoVacuum); err != nil || snapAutoVacuum != AutoVacuumIncremental {
		snap.Close()
		t.Fatalf("snapshot auto_vacuum = %d (err=%v), want %d", snapAutoVacuum, err, AutoVacuumIncremental)
	}
	snap.Close()

	report, err := RebuildStoppedDatabase(ctx, path, SQLiteTuning{})
	if err != nil {
		t.Fatalf("rebuild stopped database: %v", err)
	}
	if report.PageSizeBefore != 4096 || report.PageSizeAfter != DefaultSQLitePageSize {
		t.Fatalf("page size transition = %d -> %d, want 4096 -> %d", report.PageSizeBefore, report.PageSizeAfter, DefaultSQLitePageSize)
	}
	if report.AutoVacuumBefore != 0 || report.AutoVacuumAfter != AutoVacuumIncremental {
		t.Fatalf("auto_vacuum transition = %d -> %d, want 0 -> %d", report.AutoVacuumBefore, report.AutoVacuumAfter, AutoVacuumIncremental)
	}
	if report.Integrity != "ok" || report.PageCountAfter >= report.PageCountBefore {
		t.Fatalf("unexpected rebuild report: %+v", report)
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if _, err := os.Stat(path + suffix); !os.IsNotExist(err) {
			t.Fatalf("unexpected %s sidecar left after offline rebuild: %v", suffix, err)
		}
	}

	// Check persisted geometry and WAL mode on a raw read-only handle BEFORE Open()
	// can apply connection pragmas.
	rawCheck, err := sql.Open("sqlite", sqliteFileURI(path)+"?mode=ro")
	if err != nil {
		t.Fatalf("raw open rebuilt database: %v", err)
	}
	var rawPageSize, rawAutoVacuum int64
	var rawJournalMode string
	if err := rawCheck.QueryRowContext(ctx, `PRAGMA page_size`).Scan(&rawPageSize); err != nil || rawPageSize != DefaultSQLitePageSize {
		rawCheck.Close()
		t.Fatalf("raw rebuilt page_size = %d (err=%v), want %d", rawPageSize, err, DefaultSQLitePageSize)
	}
	if err := rawCheck.QueryRowContext(ctx, `PRAGMA auto_vacuum`).Scan(&rawAutoVacuum); err != nil || rawAutoVacuum != AutoVacuumIncremental {
		rawCheck.Close()
		t.Fatalf("raw rebuilt auto_vacuum = %d (err=%v), want %d", rawAutoVacuum, err, AutoVacuumIncremental)
	}
	if err := rawCheck.QueryRowContext(ctx, `PRAGMA journal_mode`).Scan(&rawJournalMode); err != nil || rawJournalMode != "wal" {
		rawCheck.Close()
		t.Fatalf("raw rebuilt journal_mode = %q (err=%v), want wal", rawJournalMode, err)
	}
	if err := rawCheck.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("reopen rebuilt database: %v", err)
	}
	defer reopened.Close()

	var eventCount, seqVal, stat1Count, stat4Count int64
	var integrity string
	if err := reopened.SQL.QueryRowContext(ctx, `PRAGMA integrity_check`).Scan(&integrity); err != nil || integrity != "ok" {
		t.Fatalf("reopened integrity_check = %q (err=%v), want ok", integrity, err)
	}
	if err := reopened.SQL.QueryRowContext(ctx, `SELECT COUNT(*) FROM usage_events`).Scan(&eventCount); err != nil || eventCount != 150 {
		t.Fatalf("reopened usage_events count = %d (err=%v), want 150", eventCount, err)
	}
	if err := reopened.SQL.QueryRowContext(ctx, `SELECT seq FROM sqlite_sequence WHERE name = 'usage_events'`).Scan(&seqVal); err != nil || seqVal != 200 {
		t.Fatalf("reopened sqlite_sequence = %d (err=%v), want 200", seqVal, err)
	}
	if err := reopened.SQL.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_stat1`).Scan(&stat1Count); err != nil || stat1Count == 0 {
		t.Fatalf("reopened sqlite_stat1 count = %d (err=%v), want > 0", stat1Count, err)
	}
	if err := reopened.SQL.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_stat4`).Scan(&stat4Count); err == nil && stat4Count != 0 {
		t.Fatalf("reopened sqlite_stat4 count = %d, want 0", stat4Count)
	}
}

func copyTestFile(t *testing.T, src, dst string) {
	t.Helper()
	in, err := os.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestRebuildStoppedDatabaseSafetyAndEdgeCases(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("preserves uncheckpointed WAL rows", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		livePath := filepath.Join(dir, "live.db")
		seedLegacy4KDatabase(t, livePath)

		// Commit a marker row exclusively into -wal (autocheckpoint disabled), then
		// copy main + -wal before closing to simulate an unclean exit.
		writer, err := sql.Open("sqlite", sqliteFileURI(livePath)+"?mode=rw")
		if err != nil {
			t.Fatal(err)
		}
		writer.SetMaxOpenConns(1)
		if _, err := writer.ExecContext(ctx, `PRAGMA wal_autocheckpoint = 0`); err != nil {
			writer.Close()
			t.Fatal(err)
		}
		if _, err := writer.ExecContext(ctx, `INSERT INTO ui_preferences(pref_key, pref_value, updated_at_ms) VALUES ('wal-only-marker', '{"kept":true}', 42)`); err != nil {
			writer.Close()
			t.Fatal(err)
		}
		crashPath := filepath.Join(dir, "crashed.db")
		copyTestFile(t, livePath, crashPath)
		copyTestFile(t, livePath+"-wal", crashPath+"-wal")
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}

		// Prove the marker row is absent from the main file alone (lives only in -wal).
		mainOnly, err := backupReadOnly(ctx, crashPath)
		if err != nil {
			t.Fatal(err)
		}
		var mainCount int
		if err := mainOnly.QueryRowContext(ctx, `SELECT COUNT(*) FROM ui_preferences WHERE pref_key = 'wal-only-marker'`).Scan(&mainCount); err != nil {
			mainOnly.Close()
			t.Fatal(err)
		}
		mainOnly.Close()
		if mainCount != 0 {
			t.Fatalf("expected marker only in -wal before rebuild, found %d in main", mainCount)
		}

		report, err := RebuildStoppedDatabase(ctx, crashPath, SQLiteTuning{})
		if err != nil {
			t.Fatalf("rebuild with uncheckpointed WAL: %v", err)
		}
		if report.PageSizeBefore != 4096 || report.PageSizeAfter != DefaultSQLitePageSize {
			t.Fatalf("unexpected rebuild report: %+v", report)
		}
		verified, err := backupReadOnly(ctx, crashPath)
		if err != nil {
			t.Fatal(err)
		}
		defer verified.Close()
		var value string
		if err := verified.QueryRowContext(ctx, `SELECT pref_value FROM ui_preferences WHERE pref_key = 'wal-only-marker'`).Scan(&value); err != nil || value != `{"kept":true}` {
			t.Fatalf("uncheckpointed WAL marker after rebuild = %q (err=%v), want preserved", value, err)
		}
	})

	t.Run("rejects symlink database path", func(t *testing.T) {
		t.Parallel()
		if runtime.GOOS == "windows" {
			t.Skip("symlink creation requires elevated privileges on Windows")
		}
		dir := t.TempDir()
		targetPath := filepath.Join(dir, "real.db")
		seedLegacy4KDatabase(t, targetPath)
		linkPath := filepath.Join(dir, "link.db")
		if err := os.Symlink(targetPath, linkPath); err != nil {
			t.Fatal(err)
		}
		_, err := RebuildStoppedDatabase(ctx, linkPath, SQLiteTuning{})
		if err == nil || !strings.Contains(err.Error(), "symlink") {
			t.Fatalf("symlink rebuild error = %v, want symlink refusal", err)
		}
		info, err := os.Lstat(linkPath)
		if err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("symlink path was altered: info=%v err=%v", info, err)
		}
		raw, err := backupReadOnly(ctx, targetPath)
		if err != nil {
			t.Fatal(err)
		}
		defer raw.Close()
		var ps int64
		if err := raw.QueryRowContext(ctx, `PRAGMA page_size`).Scan(&ps); err != nil || ps != 4096 {
			t.Fatalf("symlink target page_size = %d (err=%v), want untouched 4096", ps, err)
		}
	})

	t.Run("FULL auto_vacuum source stays unmutated on snapshot and rebuild", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		fullPath := filepath.Join(dir, "full.db")
		raw, err := sql.Open("sqlite", fullPath)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := raw.ExecContext(ctx, `PRAGMA page_size = 4096; PRAGMA auto_vacuum = FULL; PRAGMA journal_mode = WAL; CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at INTEGER NOT NULL)`); err != nil {
			raw.Close()
			t.Fatal(err)
		}
		if err := raw.Close(); err != nil {
			t.Fatal(err)
		}
		// Migrate using Open (keep FULL explicitly afterwards to simulate an externally
		// configured FULL source database).
		db, err := Open(ctx, fullPath)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.SQL.ExecContext(ctx, `PRAGMA auto_vacuum = FULL`); err != nil {
			db.Close()
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}

		snapPath := filepath.Join(dir, "full-snap.db")
		if err := SnapshotStoppedDatabase(ctx, fullPath, snapPath); err != nil {
			t.Fatalf("snapshot FULL source: %v", err)
		}
		// Source must still be FULL (1) and 4096 after SnapshotStoppedDatabase.
		srcCheck, err := backupReadOnly(ctx, fullPath)
		if err != nil {
			t.Fatal(err)
		}
		var srcAV, srcPS int64
		_ = srcCheck.QueryRowContext(ctx, `PRAGMA auto_vacuum`).Scan(&srcAV)
		_ = srcCheck.QueryRowContext(ctx, `PRAGMA page_size`).Scan(&srcPS)
		srcCheck.Close()
		if srcAV != 1 || srcPS != 4096 {
			t.Fatalf("FULL source mutated by snapshot: page_size=%d auto_vacuum=%d, want 4096/1", srcPS, srcAV)
		}
		// Snapshot copy must be 16 KiB + INCREMENTAL (2).
		snapCheck, err := backupReadOnly(ctx, snapPath)
		if err != nil {
			t.Fatal(err)
		}
		var snapAV, snapPS int64
		_ = snapCheck.QueryRowContext(ctx, `PRAGMA auto_vacuum`).Scan(&snapAV)
		_ = snapCheck.QueryRowContext(ctx, `PRAGMA page_size`).Scan(&snapPS)
		snapCheck.Close()
		if snapAV != AutoVacuumIncremental || snapPS != DefaultSQLitePageSize {
			t.Fatalf("FULL snapshot geometry = %d/%d, want %d/%d", snapPS, snapAV, DefaultSQLitePageSize, AutoVacuumIncremental)
		}

		// Rebuild of FULL source must upgrade to 16 KiB + INCREMENTAL (2).
		report, err := RebuildStoppedDatabase(ctx, fullPath, SQLiteTuning{})
		if err != nil {
			t.Fatalf("rebuild FULL source: %v", err)
		}
		if report.AutoVacuumBefore != 1 || report.AutoVacuumAfter != AutoVacuumIncremental || report.PageSizeAfter != DefaultSQLitePageSize {
			t.Fatalf("unexpected FULL rebuild report: %+v", report)
		}
	})

	t.Run("directory sync failure reports distinct post-replacement error", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		path := filepath.Join(dir, "syncfail.db")
		seedLegacy4KDatabase(t, path)

		syncErr := errors.New("simulated directory sync failure")
		_, err := rebuildStoppedDatabase(ctx, path, SQLiteTuning{}, availableBytes, func(string) error { return syncErr })
		if !errors.Is(err, ErrDatabaseRebuildDirSync) || !errors.Is(err, syncErr) {
			t.Fatalf("dir-sync error = %v, want ErrDatabaseRebuildDirSync wrapping syncErr", err)
		}
		raw, err := backupReadOnly(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		defer raw.Close()
		var ps int64
		if err := raw.QueryRowContext(ctx, `PRAGMA page_size`).Scan(&ps); err != nil || ps != DefaultSQLitePageSize {
			t.Fatalf("database page_size after dir-sync error = %d (err=%v), want installed %d", ps, err, DefaultSQLitePageSize)
		}
	})

	t.Run("refreshes stale sqlite_stat1 without populating sqlite_stat4", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		path := filepath.Join(dir, "stale-stats.db")
		seedLegacy4KDatabase(t, path)

		db, err := Open(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		// Change model cardinality without changing row count (150 rows remain 150).
		if _, err := db.SQL.ExecContext(ctx, `PRAGMA analysis_limit = 1000; ANALYZE`); err != nil {
			db.Close()
			t.Fatal(err)
		}
		var statBefore string
		if err := db.SQL.QueryRowContext(ctx, `SELECT stat FROM sqlite_stat1 WHERE tbl = 'usage_events' AND idx = 'idx_usage_events_model_time'`).Scan(&statBefore); err != nil {
			db.Close()
			t.Fatal(err)
		}
		if _, err := db.SQL.ExecContext(ctx, `UPDATE usage_events SET model = 'model-' || id`); err != nil {
			db.Close()
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}

		if _, err := RebuildStoppedDatabase(ctx, path, SQLiteTuning{}); err != nil {
			t.Fatalf("rebuild stale-stats database: %v", err)
		}
		verified, err := backupReadOnly(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		defer verified.Close()
		var statAfter string
		if err := verified.QueryRowContext(ctx, `SELECT stat FROM sqlite_stat1 WHERE tbl = 'usage_events' AND idx = 'idx_usage_events_model_time'`).Scan(&statAfter); err != nil {
			t.Fatal(err)
		}
		if statAfter == statBefore {
			t.Fatalf("sqlite_stat1 was not refreshed during rebuild: before=%q after=%q", statBefore, statAfter)
		}
		var stat4Count int64
		if err := verified.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_stat4`).Scan(&stat4Count); err == nil && stat4Count != 0 {
			t.Fatalf("sqlite_stat4 count = %d, want 0", stat4Count)
		}
	})
}
