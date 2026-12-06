package backup

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	appcrypto "github.com/oh-my-cpa/oh-my-cpa/internal/crypto"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
)

func TestOfflineCommandRestoresCleanDirectoryAndItsPreRestoreCopy(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	directory := t.TempDir()
	path := filepath.Join(directory, "source.db")
	masterKey := "backup-test-master-key-0123456789abcdef"
	cipher := testCipher(t)
	database, err := repository.Open(ctx, path, repository.WithCipher(cipher))
	if err != nil {
		t.Fatal(err)
	}
	setBackupTestValue(t, database, "exported")
	setBackupTestMigrationHistory(t, database)
	database.Close()
	passwordFile := filepath.Join(directory, "passphrase")
	if err := os.WriteFile(passwordFile, []byte("offline recovery passphrase\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(directory, "backup.omcbackup")
	var output bytes.Buffer
	if err := RunCommand(ctx, path, masterKey, "test", []string{"export", "--output", archive, "--passphrase-file", passwordFile}, &output); err != nil {
		t.Fatal(err)
	}
	targetKey := "target-deployment-key-0123456789abcdef"
	wrapping, _ := appcrypto.New(targetKey)
	cleanPath := filepath.Join(directory, "recovered.db")
	if err := RunCommand(ctx, cleanPath, "", "test", []string{"inspect", "--file", archive, "--passphrase-file", passwordFile}, &output); err != nil {
		t.Fatal(err)
	}
	if err := RunCommand(ctx, cleanPath, targetKey, "test", []string{"restore", "--file", archive, "--passphrase-file", passwordFile, "--confirm"}, &output); err != nil {
		t.Fatal(err)
	}
	recoveredCipher, err := ResolveCipher(cleanPath, wrapping)
	if err != nil {
		t.Fatal(err)
	}
	identity, _ := cipher.Fingerprint("usage-client-key", "fixture")
	resolvedIdentity, _ := recoveredCipher.Fingerprint("usage-client-key", "fixture")
	if identity != resolvedIdentity {
		t.Fatal("cross-deployment recovery changed identity")
	}
	portableAgain := filepath.Join(directory, "reexported.omcbackup")
	if err := RunCommand(ctx, cleanPath, targetKey, "test", []string{"export", "--output", portableAgain, "--passphrase-file", passwordFile}, &output); err != nil {
		t.Fatal(err)
	}
	archive = portableAgain
	recovered, err := repository.Open(ctx, cleanPath, repository.WithCipher(recoveredCipher))
	if err != nil {
		t.Fatal(err)
	}
	checkBackupTestMigrationHistory(t, recovered)
	if backupTestValue(t, recovered) != "exported" {
		t.Fatal("clean-directory recovery lost data")
	}
	setBackupTestValue(t, recovered, "before-second-restore")
	if _, err := recovered.SQL.Exec(`CREATE TRIGGER reject_offline_restore_audit BEFORE INSERT ON audit_events BEGIN SELECT RAISE(ABORT,'audit unavailable'); END`); err != nil {
		t.Fatal(err)
	}
	recovered.Close()
	if err := RunCommand(ctx, cleanPath, targetKey, "test", []string{"restore", "--file", archive, "--passphrase-file", passwordFile, "--confirm"}, &output); !errors.Is(err, ErrAudit) {
		t.Fatalf("offline restore audit refusal: %v", err)
	}
	recovered, err = repository.Open(ctx, cleanPath, repository.WithCipher(recoveredCipher))
	if err != nil {
		t.Fatal(err)
	}
	if backupTestValue(t, recovered) != "before-second-restore" {
		t.Fatal("refused offline restore changed the database")
	}
	if _, err := recovered.SQL.Exec(`DROP TRIGGER reject_offline_restore_audit`); err != nil {
		t.Fatal(err)
	}
	recovered.Close()
	output.Reset()
	if err := RunCommand(ctx, cleanPath, targetKey, "test", []string{"restore", "--file", archive, "--passphrase-file", passwordFile, "--confirm"}, &output); err != nil {
		t.Fatal(err)
	}
	id := strings.TrimSpace(strings.TrimPrefix(output.String(), "Database restored:"))
	if !validID(id) {
		t.Fatalf("restore id: %q", output.String())
	}
	if err := RunCommand(ctx, cleanPath, targetKey, "test", []string{"restore", "--rollback-id", id, "--confirm"}, &output); err != nil {
		t.Fatal(err)
	}
	previous, err := repository.Open(ctx, cleanPath, repository.WithCipher(recoveredCipher))
	if err != nil {
		t.Fatal(err)
	}
	defer previous.Close()
	checkBackupTestMigrationHistory(t, previous)
	if backupTestValue(t, previous) != "before-second-restore" {
		t.Fatal("offline rollback lost the previous database")
	}
	if strings.Contains(output.String(), targetKey) || strings.Contains(output.String(), masterKey) || strings.Contains(output.String(), "offline recovery passphrase") {
		t.Fatal("CLI exposed key material")
	}
}

func TestOfflineRebuildCommandUpgradesLegacyDatabaseAndRefusesPendingRestore(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	directory := t.TempDir()
	path := filepath.Join(directory, "legacy.db")

	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.ExecContext(ctx, `PRAGMA page_size = 4096; PRAGMA auto_vacuum = NONE; PRAGMA journal_mode = WAL; CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at INTEGER NOT NULL)`); err != nil {
		raw.Close()
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	database, err := repository.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	setBackupTestValue(t, database, "before-rebuild")
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}

	// A pending restore journal must block rebuild so the staged candidate is not invalidated.
	if err := os.MkdirAll(stateDirectory(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeJSON(filepath.Join(stateDirectory(path), "restore.json"), restoreJournal{JobID: newID(), State: "requested", Digest: "abc"}); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	if err := RunCommand(ctx, path, "", "test", []string{"rebuild"}, &output); err == nil || !strings.Contains(err.Error(), "pending") {
		t.Fatalf("rebuild with pending restore = %v, want pending-restore refusal", err)
	}
	if err := os.Remove(filepath.Join(stateDirectory(path), "restore.json")); err != nil {
		t.Fatal(err)
	}

	// Rebuild must fail closed when the admission audit record cannot be written,
	// leaving the 4 KiB source database unreplaced.
	auditBlocked, err := repository.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := auditBlocked.SQL.ExecContext(ctx, `CREATE TRIGGER reject_offline_rebuild_audit BEFORE INSERT ON audit_events BEGIN SELECT RAISE(ABORT,'audit unavailable'); END`); err != nil {
		auditBlocked.Close()
		t.Fatal(err)
	}
	if err := auditBlocked.Close(); err != nil {
		t.Fatal(err)
	}
	output.Reset()
	if err := RunCommand(ctx, path, "", "test", []string{"rebuild"}, &output); !errors.Is(err, ErrAudit) {
		t.Fatalf("rebuild with rejected audit = %v, want ErrAudit", err)
	}
	rawAfterRefusal, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	var psAfterRefusal int64
	if err := rawAfterRefusal.QueryRowContext(ctx, `PRAGMA page_size`).Scan(&psAfterRefusal); err != nil || psAfterRefusal != 4096 {
		rawAfterRefusal.Close()
		t.Fatalf("refused rebuild changed page_size to %d (err=%v), want 4096", psAfterRefusal, err)
	}
	if _, err := rawAfterRefusal.ExecContext(ctx, `DROP TRIGGER reject_offline_rebuild_audit`); err != nil {
		rawAfterRefusal.Close()
		t.Fatal(err)
	}
	if err := rawAfterRefusal.Close(); err != nil {
		t.Fatal(err)
	}

	// Rebuild must refuse symlinks before writing an audit entry or staging.
	if runtime.GOOS != "windows" {
		linkPath := filepath.Join(directory, "legacy-link.db")
		if err := os.Symlink(path, linkPath); err != nil {
			t.Fatal(err)
		}
		output.Reset()
		if err := RunCommand(ctx, linkPath, "", "test", []string{"rebuild"}, &output); err == nil || !strings.Contains(err.Error(), "symlink") {
			t.Fatalf("rebuild symlink error = %v, want symlink refusal", err)
		}
	}

	// Commit a marker row exclusively into -wal (autocheckpoint off) and copy the
	// uncheckpointed pair before closing to prove CLI rebuild preserves WAL-only rows.
	walWriter, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	walWriter.SetMaxOpenConns(1)
	if _, err := walWriter.ExecContext(ctx, `PRAGMA wal_autocheckpoint = 0`); err != nil {
		walWriter.Close()
		t.Fatal(err)
	}
	if _, err := walWriter.ExecContext(ctx, `INSERT INTO ui_preferences(pref_key, pref_value, updated_at_ms) VALUES ('cli-wal-marker', '{"ok":true}', 99)`); err != nil {
		walWriter.Close()
		t.Fatal(err)
	}
	crashPath := filepath.Join(directory, "legacy-uncheckpointed.db")
	for _, suffix := range []string{"", "-wal"} {
		in, err := os.Open(path + suffix)
		if err != nil {
			walWriter.Close()
			t.Fatal(err)
		}
		out, err := os.OpenFile(crashPath+suffix, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
		if err != nil {
			in.Close()
			walWriter.Close()
			t.Fatal(err)
		}
		_, copyErr := io.Copy(out, in)
		closeErr := errors.Join(in.Close(), out.Close())
		if err := errors.Join(copyErr, closeErr); err != nil {
			walWriter.Close()
			t.Fatal(err)
		}
	}
	if err := walWriter.Close(); err != nil {
		t.Fatal(err)
	}

	// Unsupported options must be rejected even when their values match flag defaults.
	for _, badArgs := range [][]string{
		{"rebuild", "--confirm=false"},
		{"rebuild", "--file="},
	} {
		output.Reset()
		if err := RunCommand(ctx, path, "", "test", badArgs, &output); err == nil {
			t.Fatalf("rebuild with %v unexpectedly succeeded", badArgs)
		}
	}

	// Rebuild requires neither OMCPA_MASTER_KEY nor a backup passphrase.
	output.Reset()
	if err := RunCommand(ctx, crashPath, "", "test", []string{"rebuild"}, &output); err != nil {
		t.Fatalf("offline rebuild failed: %v", err)
	}
	var report repository.DatabaseRebuildReport
	if err := json.Unmarshal(output.Bytes(), &report); err != nil {
		t.Fatalf("decode rebuild output %q: %v", output.String(), err)
	}
	if report.PageSizeBefore != 4096 || report.PageSizeAfter != repository.DefaultSQLitePageSize || report.AutoVacuumAfter != repository.AutoVacuumIncremental || report.Integrity != "ok" {
		t.Fatalf("unexpected rebuild report: %+v", report)
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if _, err := os.Stat(crashPath + suffix); !os.IsNotExist(err) {
			t.Fatalf("unexpected %s sidecar left after CLI rebuild: %v", suffix, err)
		}
	}

	reopened, err := repository.Open(ctx, crashPath)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if backupTestValue(t, reopened) != "before-rebuild" {
		t.Fatal("offline rebuild lost data")
	}
	var walMarker string
	if err := reopened.SQL.QueryRowContext(ctx, `SELECT pref_value FROM ui_preferences WHERE pref_key = 'cli-wal-marker'`).Scan(&walMarker); err != nil || walMarker != `{"ok":true}` {
		t.Fatalf("offline CLI rebuild lost uncheckpointed WAL row: %q (err=%v)", walMarker, err)
	}
	var admittedAudit, completedAudit int
	if err := reopened.SQL.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events WHERE action = 'system.database.rebuild' AND result = 'admitted'`).Scan(&admittedAudit); err != nil || admittedAudit != 1 {
		t.Fatalf("admitted rebuild audit count = %d (err=%v), want 1", admittedAudit, err)
	}
	if err := reopened.SQL.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events WHERE action = 'system.database.rebuild.completed' AND result = 'success'`).Scan(&completedAudit); err != nil || completedAudit != 1 {
		t.Fatalf("completed rebuild audit count = %d (err=%v), want 1", completedAudit, err)
	}
}
