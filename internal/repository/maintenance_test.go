package repository

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestCheckpointReadsItsOwnResultCounters covers the in-band result: SQLite reports a blocked
// checkpoint in the statement's result row rather than as an error, so the service must read those
// counters to tell "the log was truncated" from "the log was not".
//
// It does not induce the blocked case. Arranging it needs a second connection holding a read
// transaction that outlives the checkpoint, and under `SetMaxOpenConns(1)` with the maintenance
// service owning its own connection that is exactly the shape the gate exists to serialize - the
// test would be asserting against the gate rather than against the checkpoint. What is covered
// here is that the counters are read and surfaced; the derivation from them
// (`busy != 0` means incomplete) is asserted on its values in
// `TestInterpretCheckpointResultDerivesTheOutcomeFromTheCounters` below.
func TestCheckpointReadsItsOwnResultCounters(t *testing.T) {
	t.Parallel()
	database := openGatedTestDatabase(t)
	ctx := context.Background()

	if _, err := database.SQL.ExecContext(ctx, `CREATE TABLE probe(id INTEGER PRIMARY KEY, v TEXT)`); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 50; i++ {
		if _, err := database.SQL.ExecContext(ctx, `INSERT INTO probe(v) VALUES ('x')`); err != nil {
			t.Fatal(err)
		}
	}

	service := newTestMaintenanceService(t, database)
	if _, err := service.StartCheckpoint(ctx); err != nil {
		t.Fatalf("start checkpoint: %v", err)
	}
	status := waitForMaintenance(t, service)
	if status.Error != "" {
		t.Fatalf("checkpoint reported an error: %s", status.Error)
	}
	// A checkpoint with no readers present should complete, and the counters must
	// be present so the page can show them.
	if status.Checkpoint == nil {
		t.Fatal("checkpoint reported no counters: the three-column result was not read")
	}
	if status.Incomplete || status.IncompleteReason != "" {
		t.Fatalf("an unblocked checkpoint reported incomplete (%q)", status.IncompleteReason)
	}
	if status.Running {
		t.Fatal("status still reports running after the job finished")
	}
}

// TestMaintenanceJobIDIsAssignedAndSurvivesCompletion pins the identity a reader orders jobs by.
//
// The page compares job ids rather than start times, because the start time is the wall clock: two
// jobs can be stamped with the same millisecond, and a synchronised clock can step backwards. Either
// would make a later job look like one already handled, and its result would be dropped. The id is
// the reservation the job was admitted under, so it is monotonic and never reused, and it has to
// survive from the running status into the terminal one or the reader cannot recognise the job it
// was following.
func TestMaintenanceJobIDIsAssignedAndSurvivesCompletion(t *testing.T) {
	t.Parallel()
	database := openGatedTestDatabase(t)
	ctx := context.Background()
	if _, err := database.SQL.ExecContext(ctx, `CREATE TABLE probe(id INTEGER PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}

	service := newTestMaintenanceService(t, database)
	reserved, err := service.StartCheckpoint(ctx)
	if err != nil {
		t.Fatalf("start checkpoint: %v", err)
	}
	if reserved.JobID == 0 {
		t.Fatal("the reserved job carries no id")
	}

	terminal := waitForMaintenance(t, service)
	if terminal.JobID != reserved.JobID {
		t.Fatalf("terminal job id = %d, want the reserved id %d", terminal.JobID, reserved.JobID)
	}

	// A second job must be given a strictly greater id, since that ordering is what tells a later
	// job from an earlier one.
	second, err := service.StartCheckpoint(ctx)
	if err != nil {
		t.Fatalf("start second checkpoint: %v", err)
	}
	if second.JobID <= reserved.JobID {
		t.Fatalf("second job id = %d, want greater than %d", second.JobID, reserved.JobID)
	}
}

// TestMaintenanceRefusesASecondConcurrentJob pins the single-flight behaviour that
// lets the page show one job at a time.
func TestMaintenanceRefusesASecondConcurrentJob(t *testing.T) {
	t.Parallel()
	database := openGatedTestDatabase(t)
	ctx := context.Background()
	if _, err := database.SQL.ExecContext(ctx, `CREATE TABLE probe(id INTEGER PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}

	service := newTestMaintenanceService(t, database)
	// Hold the shared side so the first job queues behind this writer and is still in
	// flight when the second is attempted. Holding the exclusive side instead would let
	// the job fail on acquisition and finish before the second attempt, which made this
	// assertion depend on the scheduler rather than on the single-flight slot.
	if err := database.writeGate.enterWrite(ctx); err != nil {
		t.Fatal(err)
	}

	if _, err := service.StartCheckpoint(ctx); err != nil {
		t.Fatalf("first job refused while the gate was held: %v", err)
	}
	if _, err := service.StartVacuum(ctx); err != ErrMaintenanceRunning {
		t.Fatalf("second job error = %v, want ErrMaintenanceRunning", err)
	}

	database.writeGate.leaveWrite()
	waitForMaintenance(t, service)
}

// TestVacuumReclaimsSpaceAndKeepsData is the positive control for the maintenance
// action: after deleting rows, a rebuild must free disk space and the database must
// still contain what it should.
func TestVacuumReclaimsSpaceAndKeepsData(t *testing.T) {
	t.Parallel()
	database := openGatedTestDatabase(t)
	ctx := context.Background()

	if _, err := database.SQL.ExecContext(ctx, `CREATE TABLE probe(id INTEGER PRIMARY KEY, v TEXT)`); err != nil {
		t.Fatal(err)
	}
	if _, err := database.SQL.ExecContext(ctx, `CREATE TABLE keep(id INTEGER PRIMARY KEY, v TEXT)`); err != nil {
		t.Fatal(err)
	}
	if _, err := database.SQL.ExecContext(ctx, `INSERT INTO keep(v) VALUES ('survivor')`); err != nil {
		t.Fatal(err)
	}

	// A payload large enough that the freed pages are visible in the file size.
	payload := make([]byte, 4096)
	for i := 0; i < 400; i++ {
		if _, err := database.SQL.ExecContext(ctx, `INSERT INTO probe(v) VALUES (?)`, string(payload)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := database.SQL.ExecContext(ctx, `DELETE FROM probe`); err != nil {
		t.Fatal(err)
	}

	service := newTestMaintenanceService(t, database)
	if _, err := service.StartVacuum(ctx); err != nil {
		t.Fatalf("start vacuum: %v", err)
	}
	status := waitForMaintenance(t, service)
	if status.Error != "" {
		t.Fatalf("vacuum failed: %s", status.Error)
	}
	if status.ReclaimedBytes <= 0 {
		t.Fatalf("vacuum reclaimed %d bytes, want a positive amount after deleting 1.6MB (before=%d after=%d, checkpoint=%+v)",
			status.ReclaimedBytes, status.SizeBeforeBytes, status.SizeAfterBytes, status.Checkpoint)
	}
	if status.SizeAfterBytes >= status.SizeBeforeBytes {
		t.Fatalf("size did not shrink: before=%d after=%d", status.SizeBeforeBytes, status.SizeAfterBytes)
	}

	var survivor string
	if err := database.SQL.QueryRowContext(ctx, `SELECT v FROM keep`).Scan(&survivor); err != nil {
		t.Fatalf("read surviving row after vacuum: %v", err)
	}
	if survivor != "survivor" {
		t.Fatalf("surviving row = %q, want %q", survivor, "survivor")
	}

	// An integrity check is the only honest way to claim the rebuild produced a
	// valid database rather than merely a smaller file.
	var integrity string
	if err := database.SQL.QueryRowContext(ctx, `PRAGMA integrity_check`).Scan(&integrity); err != nil {
		t.Fatalf("integrity check failed to run: %v", err)
	}
	if integrity != "ok" {
		t.Fatalf("integrity check = %q, want ok", integrity)
	}
}

// TestRetentionGivesFreedPagesBackToTheFilesystem pins what makes retention shrink the file
// rather than only make room inside it: a database from before incremental auto-vacuum is not
// shrunk by ReleaseFreePages, becomes incremental at its next rebuild, and from then on hands
// the pages a deletion frees back to the filesystem.
func TestRetentionGivesFreedPagesBackToTheFilesystem(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy.db")
	legacy, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := legacy.ExecContext(ctx, `CREATE TABLE probe(id INTEGER PRIMARY KEY, v TEXT)`); err != nil {
		t.Fatal(err)
	}
	_ = legacy.Close()

	database, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	repo := New(database)
	fillAndEmpty := func() {
		t.Helper()
		if _, err := database.SQL.ExecContext(ctx, `WITH RECURSIVE seq(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM seq WHERE n < 600)
			INSERT INTO probe(v) SELECT zeroblob(4096) FROM seq`); err != nil {
			t.Fatal(err)
		}
		if _, err := database.SQL.ExecContext(ctx, `DELETE FROM probe`); err != nil {
			t.Fatal(err)
		}
	}
	fillAndEmpty()
	release, err := repo.ReleaseFreePages(ctx, 10)
	if err != nil || release.IsIncremental || release.ReleasedPages != 0 {
		t.Fatalf("a database created before incremental mode must be left to a rebuild, got %+v: %v", release, err)
	}

	service := newTestMaintenanceService(t, database)
	if _, err := service.StartVacuum(ctx); err != nil {
		t.Fatal(err)
	}
	if status := waitForMaintenance(t, service); status.Error != "" {
		t.Fatalf("vacuum failed: %s", status.Error)
	}

	fillAndEmpty()
	var pagesBefore, pagesAfter, freeAfter int64
	if err := database.SQL.QueryRowContext(ctx, `PRAGMA page_count`).Scan(&pagesBefore); err != nil {
		t.Fatal(err)
	}
	release, err = repo.ReleaseFreePages(ctx, 10)
	if err != nil || !release.IsIncremental || !release.IsComplete || release.ReleasedPages == 0 {
		t.Fatalf("the rebuilt database must release its free pages, got %+v: %v", release, err)
	}
	if err := database.SQL.QueryRowContext(ctx, `PRAGMA page_count`).Scan(&pagesAfter); err != nil {
		t.Fatal(err)
	}
	if err := database.SQL.QueryRowContext(ctx, `PRAGMA freelist_count`).Scan(&freeAfter); err != nil {
		t.Fatal(err)
	}
	if freeAfter != 0 || pagesBefore-pagesAfter < release.ReleasedPages {
		t.Fatalf("page_count %d -> %d with %d free left, want a file shorter by at least the %d released pages",
			pagesBefore, pagesAfter, freeAfter, release.ReleasedPages)
	}
}

// TestInterruptedVacuumLeavesTheDatabaseUsable pins the safety property that made a plain VACUUM
// the chosen form: it copies into a temporary database and overwrites the original inside an
// ordinary transaction, so an interrupted rebuild leaves the original intact.
//
// The interruption here is a pre-cancelled context, which proves the refusal path and the state the
// database is left in. It does not prove that a statement cancelled *mid-execution* leaves the file
// intact - that needs a rebuild large enough to still be running when the cancellation arrives, and
// the outcome would depend on timing rather than on the code. The claim this supports is therefore
// the one it checks: a cancelled rebuild does not damage the database and releases the gate.
func TestInterruptedVacuumLeavesTheDatabaseUsable(t *testing.T) {
	t.Parallel()
	database := openGatedTestDatabase(t)
	ctx := context.Background()

	if _, err := database.SQL.ExecContext(ctx, `CREATE TABLE keep(id INTEGER PRIMARY KEY, v TEXT)`); err != nil {
		t.Fatal(err)
	}
	if _, err := database.SQL.ExecContext(ctx, `INSERT INTO keep(v) VALUES ('survivor')`); err != nil {
		t.Fatal(err)
	}

	// Cancel the rebuild immediately: the statement is interrupted rather than
	// allowed to finish, which is the state a shutdown or a timeout produces.
	// Acquisition uses a healthy context - an already-expired context is refused by
	// design - and only the statement itself carries the cancellation.
	if err := database.writeGate.enterMaintenance(ctx); err != nil {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(withMaintenanceContext(ctx))
	cancel()
	_, _, vacuumErr := newTestMaintenanceService(t, database).runVacuum(cancelled)
	database.writeGate.leaveMaintenance()

	// Either outcome is acceptable for the error itself - the point is what state
	// the database is left in. Assert that rather than asserting a particular
	// failure message.
	t.Logf("interrupted vacuum returned: %v", vacuumErr)

	var survivor string
	if err := database.SQL.QueryRowContext(ctx, `SELECT v FROM keep`).Scan(&survivor); err != nil {
		t.Fatalf("database unusable after an interrupted vacuum: %v", err)
	}
	if survivor != "survivor" {
		t.Fatalf("row = %q after an interrupted vacuum, want %q", survivor, "survivor")
	}
	var integrity string
	if err := database.SQL.QueryRowContext(ctx, `PRAGMA integrity_check`).Scan(&integrity); err != nil {
		t.Fatalf("integrity check failed after an interrupted vacuum: %v", err)
	}
	if integrity != "ok" {
		t.Fatalf("integrity after an interrupted vacuum = %q, want ok", integrity)
	}

	// The gate must be released, or every later write stalls forever.
	releaseCtx, cancelRelease := context.WithTimeout(ctx, 5*time.Second)
	defer cancelRelease()
	if err := database.writeGate.enterWrite(releaseCtx); err != nil {
		t.Fatalf("writer cannot enter after an interrupted vacuum: %v", err)
	}
	database.writeGate.leaveWrite()
}

// TestVacuumSpacePreCheckReportsMissingFile covers what the pre-check does when there is
// nothing to measure and when there is.
//
// It does NOT establish the refusal: inducing "not enough free space" would mean filling a real
// disk or injecting the free-space function here, and neither is worth doing for a check whose
// arithmetic is three lines. The refusal path is covered where it is reachable without a fixture
// - `ErrInsufficientDiskSpace` is what `Admission` reports when the measurement says so.
func TestVacuumSpacePreCheckReportsMissingFile(t *testing.T) {
	t.Parallel()
	database := openGatedTestDatabase(t)
	service := newTestMaintenanceService(t, database)

	// An in-memory database has no file to measure and no directory to check, so
	// the pre-check must decline rather than invent a requirement.
	inMemory, err := Open(context.Background(), ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer inMemory.Close()
	if err := newTestMaintenanceService(t, inMemory).checkVacuumSpace(); err != nil {
		t.Fatalf("in-memory pre-check = %v, want nil", err)
	}

	// A file database passes on a normal machine; this asserts the check is wired
	// to the real measurement rather than always refusing.
	if err := service.checkVacuumSpace(); err != nil {
		t.Fatalf("pre-check on a file database = %v, want nil", err)
	}
}

// TestFileFootprintReportsEachFileSeparately pins that the three files are
// measured independently: a missing WAL must be distinguishable from an empty one,
// because the page states which files it counted.
func TestFileFootprintReportsEachFileSeparately(t *testing.T) {
	t.Parallel()
	database := openGatedTestDatabase(t)
	ctx := context.Background()

	if _, err := database.SQL.ExecContext(ctx, `CREATE TABLE probe(id INTEGER PRIMARY KEY, v TEXT)`); err != nil {
		t.Fatal(err)
	}
	if _, err := database.SQL.ExecContext(ctx, `INSERT INTO probe(v) VALUES ('x')`); err != nil {
		t.Fatal(err)
	}

	footprint := database.FileFootprint()
	if !footprint.MainExists || footprint.MainBytes <= 0 {
		t.Fatalf("main file not measured: %+v", footprint)
	}
	if footprint.TotalBytes != footprint.MainBytes+footprint.WALBytes+footprint.SHMBytes {
		t.Fatalf("total %d is not the sum of its parts: %+v", footprint.TotalBytes, footprint)
	}
	if footprint.WALExists && footprint.WALBytes <= 0 {
		t.Fatalf("WAL reported as existing with %d bytes", footprint.WALBytes)
	}

	// The -shm file is created by the WAL's shared-memory index and must be counted
	// when present, since leaving it out under-reports a live database.
	if !footprint.SHMExists {
		t.Logf("no -shm file present; measurement is %+v", footprint)
	}

	// Closing cleanly removes the WAL and -shm files, and the measurement must
	// follow reality rather than remember the earlier value.
	path := filepath.Join(t.TempDir(), "detached.db")
	detached, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := detached.SQL.ExecContext(ctx, `CREATE TABLE probe(id INTEGER PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	if err := detached.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path + "-wal"); err == nil {
		t.Log("a -wal file survived a clean close")
	}
	after := detached.FileFootprint()
	if after.WALBytes != 0 {
		t.Fatalf("closed database reports %d WAL bytes", after.WALBytes)
	}
}

// newTestMaintenanceService builds a maintenance service and closes its own
// connection when the test ends.
func newTestMaintenanceService(t *testing.T, database *DB) *MaintenanceService {
	t.Helper()
	service, err := NewMaintenanceService(context.Background(), database)
	if err != nil {
		t.Fatalf("new maintenance service: %v", err)
	}
	t.Cleanup(func() { _ = service.Close() })
	return service
}

// waitForMaintenance blocks until the service reports no job in flight.
func waitForMaintenance(t *testing.T, service *MaintenanceService) MaintenanceStatus {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		status := service.Status()
		if !status.Running && status.FinishedAtMS != 0 {
			return status
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("maintenance job did not finish: %+v", service.Status())
	return MaintenanceStatus{}
}

// TestMaintenanceDoesNotDeadlockAgainstAWriterHoldingAConnection is a regression test
// for an observed deadlock, and it is the reason the service owns its own connection.
//
// A writer takes the gate inside its driver call - by which point database/sql has
// already handed it a connection - so a writer waiting for the gate is holding a
// connection while it waits. With one shared pooled connection, a maintenance job that
// needed that connection would wait for a writer that was waiting for the job. Both
// would hang until a request timed out, and the job would report a failure it never
// attempted.
//
// The scenario is reproduced exactly: a writer is parked on the gate while a rebuild
// runs, and both must complete.
func TestMaintenanceDoesNotDeadlockAgainstAWriterHoldingAConnection(t *testing.T) {
	t.Parallel()
	database := openGatedTestDatabase(t)
	ctx := context.Background()

	if _, err := database.SQL.ExecContext(ctx, `CREATE TABLE probe(id INTEGER PRIMARY KEY, v TEXT)`); err != nil {
		t.Fatal(err)
	}
	payload := make([]byte, 4096)
	for index := 0; index < 200; index++ {
		if _, err := database.SQL.ExecContext(ctx, `INSERT INTO probe(v) VALUES (?)`, string(payload)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := database.SQL.ExecContext(ctx, `DELETE FROM probe`); err != nil {
		t.Fatal(err)
	}

	// Park an exclusive holder so the rebuild has to queue behind a writer, then start
	// the writer that is holding its connection while it waits.
	if err := database.writeGate.enterMaintenance(ctx); err != nil {
		t.Fatal(err)
	}
	writerDone := make(chan error, 1)
	go func() {
		writeCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		_, err := database.SQL.ExecContext(writeCtx, `INSERT INTO probe(v) VALUES ('during')`)
		writerDone <- err
	}()
	// Wait until the writer has reached the gate queue while holding its connection.
	waitForQueuedWaiters(t, database.writeGate, 1, 0)
	database.writeGate.leaveMaintenance()

	service := newTestMaintenanceService(t, database)
	if _, err := service.StartVacuum(ctx); err != nil {
		t.Fatalf("start vacuum: %v", err)
	}
	status := waitForMaintenance(t, service)
	if status.Error != "" {
		t.Fatalf("vacuum failed, which is what a deadlock looks like from here: %s", status.Error)
	}
	if err := <-writerDone; err != nil {
		t.Fatalf("the parked writer failed: %v", err)
	}
}

// TestCompletionObserverMayWriteToTheDatabase is a regression test for an observed
// deadlock, and it is why the gate is released before the terminal state is published.
//
// The API layer records a job's outcome in the audit trail, which is a database write,
// and a write waits for the gate the job holds. When the terminal state was published
// first - from inside the exclusive section - the job held the gate while waiting for
// its own observer, and the observer waited for the gate. The observable symptom was a
// checkpoint whose audit record failed with a cancelled context and whose HTTP response
// never arrived, so both halves are asserted here: the observer completes, and the
// operation the caller is waiting on returns.
func TestCompletionObserverMayWriteToTheDatabase(t *testing.T) {
	t.Parallel()
	database := openGatedTestDatabase(t)
	ctx := context.Background()

	if _, err := database.SQL.ExecContext(ctx, `CREATE TABLE probe(id INTEGER PRIMARY KEY, v TEXT)`); err != nil {
		t.Fatal(err)
	}
	if _, err := database.SQL.ExecContext(ctx, `CREATE TABLE audit_probe(id INTEGER PRIMARY KEY, action TEXT)`); err != nil {
		t.Fatal(err)
	}

	service := newTestMaintenanceService(t, database)
	observed := make(chan string, 1)
	service.OnCompletion(func(status MaintenanceStatus) {
		// A write, exactly as the audit recorder performs. It must not be refused or
		// blocked, and it must not need the maintenance context to succeed.
		if _, err := database.SQL.ExecContext(ctx, `INSERT INTO audit_probe(action) VALUES (?)`, status.Action); err != nil {
			observed <- "write failed: " + err.Error()
			return
		}
		observed <- status.Action
	})

	if _, err := service.StartCheckpoint(ctx); err != nil {
		t.Fatalf("start checkpoint: %v", err)
	}

	select {
	case action := <-observed:
		if action != MaintenanceCheckpoint {
			t.Fatalf("observer saw %q", action)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the completion observer never ran: publishing the terminal state while holding the gate deadlocks a writing observer")
	}

	var rows int
	if err := database.SQL.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_probe`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 1 {
		t.Fatalf("audit rows = %d, want 1", rows)
	}
}

// TestFailedGateAcquisitionStillReportsTerminalState pins that every admitted job
// reaches a terminal state, including one that cannot take the gate: a job stuck at
// "running" would show as in progress for the life of the process.
func TestFailedGateAcquisitionStillReportsTerminalState(t *testing.T) {
	t.Parallel()
	database := openGatedTestDatabase(t)
	ctx := context.Background()
	if _, err := database.SQL.ExecContext(ctx, `CREATE TABLE probe(id INTEGER PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}

	// Hold the gate so the job's acquisition cannot succeed, and cancel the service so
	// the job gives up rather than waiting for the test to finish.
	lifecycle, cancelLifecycle := context.WithCancel(ctx)
	service, err := NewMaintenanceService(lifecycle, database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })

	if err := database.writeGate.enterMaintenance(ctx); err != nil {
		t.Fatal(err)
	}
	defer database.writeGate.leaveMaintenance()

	if _, err := service.StartCheckpoint(ctx); err != nil {
		t.Fatalf("the job was not admitted: %v", err)
	}
	cancelLifecycle()

	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		status := service.Status()
		if !status.Running && status.FinishedAtMS != 0 {
			if status.Error == "" {
				t.Fatal("a job that could not take the gate reported no error")
			}
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("a job that could not take the gate never reported a terminal state: %+v", service.Status())
}

// TestReservationCannotBeLaunchedTwiceOrAfterRelease pins the lifecycle the reservation identity
// exists for. `status.Running` is true on both sides of a launch, so a check on it alone cannot
// tell a live reservation from one already started: a second Launch would find a running status
// and start the same job again, and a Release followed by a Launch would start a job whose audit
// had already been abandoned.
func TestReservationCannotBeLaunchedTwiceOrAfterRelease(t *testing.T) {
	t.Parallel()
	database := openGatedTestDatabase(t)
	ctx := context.Background()
	if _, err := database.SQL.ExecContext(ctx, `CREATE TABLE probe(id INTEGER PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}

	t.Run("a second launch is refused", func(t *testing.T) {
		service := newTestMaintenanceService(t, database)
		_, handle, err := service.Reserve(ctx, MaintenanceCheckpoint)
		if err != nil {
			t.Fatalf("reserve: %v", err)
		}
		if err := service.Launch(ctx, handle); err != nil {
			t.Fatalf("first launch: %v", err)
		}
		if err := service.Launch(ctx, handle); err == nil {
			t.Fatal("a second launch of the same reservation was accepted, so the job would run twice")
		}
		// Let the launched job finish so it does not overlap the next subtest.
		deadline := time.Now().Add(30 * time.Second)
		for time.Now().Before(deadline) {
			if !service.Status().Running {
				break
			}
			time.Sleep(2 * time.Millisecond)
		}
	})

	t.Run("a released reservation cannot be launched", func(t *testing.T) {
		service := newTestMaintenanceService(t, database)
		_, handle, err := service.Reserve(ctx, MaintenanceCheckpoint)
		if err != nil {
			t.Fatalf("reserve: %v", err)
		}
		service.Release(ctx, handle)
		if err := service.Launch(ctx, handle); err == nil {
			t.Fatal("a released reservation was launched, so an abandoned job would still run")
		}
	})
}

// TestReserveAndLaunchAreRefusedAfterClose pins the shutdown boundary: a job admitted by a start
// that raced Close must not run against a connection Close has already released.
func TestReserveAndLaunchAreRefusedAfterClose(t *testing.T) {
	t.Parallel()
	database := openGatedTestDatabase(t)
	ctx := context.Background()
	if _, err := database.SQL.ExecContext(ctx, `CREATE TABLE probe(id INTEGER PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}

	t.Run("reserve after close", func(t *testing.T) {
		service, err := NewMaintenanceService(ctx, database)
		if err != nil {
			t.Fatal(err)
		}
		if err := service.Close(); err != nil {
			t.Fatal(err)
		}
		if _, _, err := service.Reserve(ctx, MaintenanceCheckpoint); !errors.Is(err, ErrMaintenanceClosed) {
			t.Fatalf("reserve after close = %v, want ErrMaintenanceClosed", err)
		}
	})

	t.Run("launch after close", func(t *testing.T) {
		service, err := NewMaintenanceService(ctx, database)
		if err != nil {
			t.Fatal(err)
		}
		_, handle, err := service.Reserve(ctx, MaintenanceCheckpoint)
		if err != nil {
			t.Fatalf("reserve: %v", err)
		}
		// Close between the reservation and the launch, which is the race a shutdown produces.
		if err := service.Close(); err != nil {
			t.Fatal(err)
		}
		if err := service.Launch(ctx, handle); !errors.Is(err, ErrMaintenanceClosed) {
			t.Fatalf("launch after close = %v, want ErrMaintenanceClosed", err)
		}
	})
}

// TestInterpretCheckpointResultDerivesTheOutcomeFromTheCounters tests the decision rather than
// restating it.
//
// The function exists so this can be asserted at all: inducing a genuinely blocked checkpoint needs
// a reader holding a snapshot across a TRUNCATE on a single-writer database, which the maintenance
// gate serializes by design. The three possible results are therefore supplied directly.
func TestInterpretCheckpointResultDerivesTheOutcomeFromTheCounters(t *testing.T) {
	t.Parallel()
	for _, testCase := range []struct {
		name         string
		busy         int64
		logFrames    int64
		checkpointed int64
		wantReason   string
	}{
		{name: "a completed checkpoint reports its counters and is not incomplete", busy: 0, logFrames: 12, checkpointed: 12},
		{
			// A blocked TRUNCATE moves none of the log, which is why the checkpointed count is
			// zero while frames remain - the state the page must not present as success.
			name:         "a blocked checkpoint is incomplete and names the reader",
			busy:         1,
			logFrames:    7,
			checkpointed: 0,
			wantReason:   IncompleteReaderBlocked,
		},
		{name: "an empty log is a completed checkpoint, not a blocked one", busy: 0, logFrames: 0, checkpointed: 0},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			counts, reason := interpretCheckpointResult(testCase.busy, testCase.logFrames, testCase.checkpointed)
			if reason != testCase.wantReason {
				t.Errorf("reason = %q, want %q", reason, testCase.wantReason)
			}
			want := CheckpointCounts{LogFrames: testCase.logFrames, CheckpointedFrames: testCase.checkpointed}
			if counts == nil || *counts != want {
				t.Errorf("counts = %+v, want %+v", counts, want)
			}
		})
	}
}

// TestAStaleReleaseCannotClearANewerReservation pins what the reservation handle is for.
//
// `Release` used to be unconditional, so a caller whose audit write had failed could clear a
// reservation a *later* request had just made - and the job the operator had been told was accepted
// would never start, while the page showed it as running until something else reset the row. Naming
// the reservation makes a stale release a no-op.
func TestAStaleReleaseCannotClearANewerReservation(t *testing.T) {
	t.Parallel()
	database := openGatedTestDatabase(t)
	ctx := context.Background()
	if _, err := database.SQL.ExecContext(ctx, `CREATE TABLE probe(id INTEGER PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	service := newTestMaintenanceService(t, database)

	// The first caller reserves, then abandons its reservation - as a failed audit does.
	_, abandoned, err := service.Reserve(ctx, MaintenanceCheckpoint)
	if err != nil {
		t.Fatalf("first reserve: %v", err)
	}

	// A second caller cannot reserve while the first is live, so the first releases, and then a
	// newer reservation is made. Releasing through the *stale* handle afterwards must not touch it.
	service.Release(ctx, abandoned)
	_, current, err := service.Reserve(ctx, MaintenanceCheckpoint)
	if err != nil {
		t.Fatalf("second reserve: %v", err)
	}

	// The stale handle names the previous reservation, so it must be refused rather than clearing
	// the live one.
	service.Release(ctx, abandoned)
	if !service.Status().Running {
		t.Fatal("a stale release cleared a newer reservation, so the accepted job would never start")
	}

	// And the live reservation still launches.
	if err := service.Launch(ctx, current); err != nil {
		t.Fatalf("the live reservation could not launch after a stale release: %v", err)
	}
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if !service.Status().Running {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("the launched job never finished")
}

// TestAReleaseAfterLaunchCannotReportTheJobAsStopped pins the second half of the release guard.
//
// Comparing only the handle was not enough. After a launch the handle still matches, so an
// unconditional-on-handle release cleared `status` while the job held the write gate: `Status()`
// stopped reporting a running job, and because `Reserve` admits whenever `status.Running` is false,
// the next request was accepted and started a *second* job beside the first - two rebuilds against
// one database, which is the state the single-flight slot exists to prevent.
func TestAReleaseAfterLaunchCannotReportTheJobAsStopped(t *testing.T) {
	t.Parallel()
	database := openGatedTestDatabase(t)
	ctx := context.Background()
	if _, err := database.SQL.ExecContext(ctx, `CREATE TABLE probe(id INTEGER PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	service := newTestMaintenanceService(t, database)

	// Hold the shared side so the launched job queues behind this writer and stays in
	// flight while the release is attempted. Holding the exclusive side would let the
	// job fail on acquisition and finish first, leaving nothing running to check.
	if err := database.writeGate.enterWrite(ctx); err != nil {
		t.Fatal(err)
	}
	defer database.writeGate.leaveWrite()

	_, handle, err := service.Reserve(ctx, MaintenanceCheckpoint)
	if err != nil {
		t.Fatalf("reserve: %v", err)
	}
	if err := service.Launch(ctx, handle); err != nil {
		t.Fatalf("launch: %v", err)
	}

	// Releasing the handle that was just launched must be a no-op.
	service.Release(ctx, handle)
	if !service.Status().Running {
		t.Fatal("a release after launch reported the running job as stopped")
	}

	// And the slot must still be taken, so a second job cannot be admitted beside the first.
	if _, _, err := service.Reserve(ctx, MaintenanceVacuum); !errors.Is(err, ErrMaintenanceRunning) {
		t.Fatalf("a second reservation was admitted while a job was running: %v", err)
	}

	// Let the job finish so the test does not leave it parked.
	database.writeGate.leaveWrite()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if !service.Status().Running {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func TestVacuumOptimizeBudgetReservesCheckpointTime(t *testing.T) {
	t.Parallel()
	now := time.Now()

	if budget, ok := vacuumOptimizeBudget(context.Background(), now); !ok || budget != vacuumOptimizeMaxBudget {
		t.Fatalf("no deadline budget = (%v, %v), want (%v, true)", budget, ok, vacuumOptimizeMaxBudget)
	}

	plentyCtx, cancelPlenty := context.WithDeadline(context.Background(), now.Add(5*time.Minute))
	defer cancelPlenty()
	if budget, ok := vacuumOptimizeBudget(plentyCtx, now); !ok || budget != vacuumOptimizeMaxBudget {
		t.Fatalf("plenty budget = (%v, %v), want (%v, true)", budget, ok, vacuumOptimizeMaxBudget)
	}

	tightCtx, cancelTight := context.WithDeadline(context.Background(), now.Add(vacuumCheckpointReserve+4*time.Second))
	defer cancelTight()
	if budget, ok := vacuumOptimizeBudget(tightCtx, now); !ok || budget != 4*time.Second {
		t.Fatalf("tight budget = (%v, %v), want (4s, true)", budget, ok)
	}

	shortCtx, cancelShort := context.WithDeadline(context.Background(), now.Add(vacuumCheckpointReserve))
	defer cancelShort()
	if budget, ok := vacuumOptimizeBudget(shortCtx, now); ok || budget != 0 {
		t.Fatalf("short budget = (%v, %v), want (0, false)", budget, ok)
	}

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if budget, ok := vacuumOptimizeBudget(canceledCtx, now); ok || budget != 0 {
		t.Fatalf("canceled budget = (%v, %v), want (0, false)", budget, ok)
	}
}
