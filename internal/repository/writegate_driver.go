package repository

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	sqlitedriver "modernc.org/sqlite"
)

// Default SQLite storage and connection tuning parameters.
const (
	// DefaultSQLitePageSize sets 16 KiB pages on newly created databases and
	// rebuilt snapshots. Usage event rows average ~2 KiB, so 4 KiB pages fit
	// only one row per leaf page and waste nearly half of each page.
	DefaultSQLitePageSize = 16384
	// DefaultSQLiteCacheSizeMB sets a 32 MiB per-connection page cache ceiling
	// (negative KiB PRAGMA cache_size). SQLite allocates cache pages lazily up
	// to the active working set rather than upfront.
	DefaultSQLiteCacheSizeMB = 32
	// DefaultSQLiteMmapSizeMB keeps memory-mapped I/O off by default so disk
	// errors report SQLITE_IOERR instead of delivering SIGBUS in containers.
	DefaultSQLiteMmapSizeMB = 0
	// DefaultSQLiteAnalysisLimit bounds PRAGMA optimize / ANALYZE sampling so
	// large tables update sqlite_stat1 in milliseconds without scanning whole
	// indexes or retaining sample column values in sqlite_stat4.
	DefaultSQLiteAnalysisLimit = 1000

	minSQLiteCacheSizeMB = 2
	maxSQLiteCacheSizeMB = 1024
	// Stays within modernc.org/sqlite's compiled MAX_MMAP_SIZE=0x7fff0000 so
	// every accepted value applies verbatim without silent clamping.
	maxSQLiteMmapSizeMB = 2047
)

// SQLiteTuning configures optional per-connection SQLite memory limits.
type SQLiteTuning struct {
	CacheSizeMB int
	MmapSizeMB  int
}

func (t SQLiteTuning) normalize() (SQLiteTuning, error) {
	resolved := t
	if resolved.CacheSizeMB == 0 {
		resolved.CacheSizeMB = DefaultSQLiteCacheSizeMB
	}
	if resolved.CacheSizeMB < minSQLiteCacheSizeMB || resolved.CacheSizeMB > maxSQLiteCacheSizeMB {
		return SQLiteTuning{}, fmt.Errorf("SQLite cache size must be between %d and %d MiB, got %d", minSQLiteCacheSizeMB, maxSQLiteCacheSizeMB, resolved.CacheSizeMB)
	}
	if resolved.MmapSizeMB < 0 || resolved.MmapSizeMB > maxSQLiteMmapSizeMB {
		return SQLiteTuning{}, fmt.Errorf("SQLite mmap size must be between 0 and %d MiB, got %d", maxSQLiteMmapSizeMB, resolved.MmapSizeMB)
	}
	return resolved, nil
}

// gatedDriverName is the driver this package registers for its own use. It is
// deliberately not "sqlite": registering the application pool under the plain name
// would change the behaviour of every unrelated opener in the process, including the
// in-memory databases tests and integrations open directly.
const gatedDriverName = "sqlite-gated"

var registerGatedDriverOnce sync.Once

// registerGatedDriver registers the gated driver exactly once per process; a second
// registration under the same name panics, and the pool is opened more than once across
// tests.
//
// The registered driver carries no gate of its own. Each pool gets its own through
// `gatedConnector`, because a process-wide gate would make one database's rebuild block
// writes to every other database in the process - which in this repository means a test
// that holds a maintenance job could stall an unrelated test's writes, and in production
// would serialize two databases that have nothing to do with each other.
func registerGatedDriver() {
	registerGatedDriverOnce.Do(func() {
		sql.Register(gatedDriverName, &rejectingDriver{})
	})
}

// rejectingDriver refuses direct opens. Every real open goes through gatedConnector, so a
// connection without a gate cannot be created by accident: an `sql.Open(gatedDriverName,
// dsn)` that bypassed the connector would otherwise hand back an ungated pool under a
// name that promises the opposite.
type rejectingDriver struct{}

func (d *rejectingDriver) Open(string) (driver.Conn, error) {
	return nil, errors.New("open this driver through repository.Open so it carries a write gate")
}

// gatedConnector hands out connections bound to one gate, and it is the only supported
// way to open a pool for this application.
type gatedConnector struct {
	inner  driver.Driver
	gate   *writeGate
	path   string
	dsn    string
	tuning SQLiteTuning
}

func (c gatedConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.inner.Open(c.dsn)
	if err != nil {
		return nil, err
	}
	if err := applyConnectionPragmas(ctx, conn, c.path, c.tuning); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return &gatedConn{inner: conn, gate: c.gate}, nil
}

func (c gatedConnector) Driver() driver.Driver { return c.inner }

// readOnlyConnector hands out concurrent read-only WAL connections with the
// registered SQLite driver (preserving custom functions such as REGEXP) and
// read-safe performance pragmas.
type readOnlyConnector struct {
	inner  driver.Driver
	dsn    string
	tuning SQLiteTuning
}

func (c readOnlyConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.inner.Open(c.dsn)
	if err != nil {
		return nil, err
	}
	cacheMB := c.tuning.CacheSizeMB
	if cacheMB <= 0 {
		cacheMB = DefaultSQLiteCacheSizeMB
	}
	if cacheMB > 16 {
		cacheMB = 16
	}
	statements := []string{
		fmt.Sprintf("PRAGMA cache_size = -%d", cacheMB*1024),
		"PRAGMA temp_store = MEMORY",
	}
	if c.tuning.MmapSizeMB > 0 {
		statements = append(statements, fmt.Sprintf("PRAGMA mmap_size = %d", int64(c.tuning.MmapSizeMB)<<20))
	}
	for _, stmt := range statements {
		if err := execDriverPragma(ctx, conn, stmt); err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("apply read-only SQLite pragma %q: %w", stmt, err)
		}
	}
	return conn, nil
}

func (c readOnlyConnector) Driver() driver.Driver { return c.inner }

// openConcurrentReadPool opens a bounded WAL read-only pool for file-backed
// databases so concurrent dashboard/analytics/quota reads execute in parallel
// without queueing behind the single writer connection.
func openConcurrentReadPool(databasePath string, tuning SQLiteTuning) (*sql.DB, error) {
	if !isFileDatabase(databasePath) || strings.Contains(databasePath, "?") {
		return nil, nil
	}
	resolved, err := tuning.normalize()
	if err != nil {
		resolved = SQLiteTuning{CacheSizeMB: DefaultSQLiteCacheSizeMB, MmapSizeMB: DefaultSQLiteMmapSizeMB}
	}
	absPath, err := filepath.Abs(databasePath)
	if err != nil {
		return nil, err
	}
	dsn := formatReadOnlyDSNWithTimeout(filepath.ToSlash(absPath), 5000)
	pool := sql.OpenDB(readOnlyConnector{
		inner:  registeredSQLiteDriver(),
		dsn:    dsn,
		tuning: resolved,
	})
	pool.SetMaxOpenConns(4)
	pool.SetMaxIdleConns(2)
	pool.SetConnMaxIdleTime(30 * time.Second)
	if err := pool.PingContext(context.Background()); err != nil {
		_ = pool.Close()
		return nil, err
	}
	return pool, nil
}

// openGatedPool opens a pool over databasePath, sharing one gate with every other pool
// opened with the same gate and applying deterministic connection pragmas below the gate.
func openGatedPool(databasePath string, tuning SQLiteTuning, gate *writeGate) *sql.DB {
	resolved, err := tuning.normalize()
	if err != nil {
		resolved = SQLiteTuning{CacheSizeMB: DefaultSQLiteCacheSizeMB, MmapSizeMB: DefaultSQLiteMmapSizeMB}
	}
	return sql.OpenDB(gatedConnector{
		inner:  registeredSQLiteDriver(),
		gate:   gate,
		path:   databasePath,
		dsn:    gatedDSN(databasePath),
		tuning: resolved,
	})
}

// applyConnectionPragmas runs connection setup statements directly on the raw driver
// connection, below the write gate, in an exact deterministic order.
//
// Applying them here instead of via DSN `_pragma` parameters is load-bearing:
// modernc.org/sqlite sorts DSN `_pragma` entries alphabetically (after `busy_timeout`),
// which executes `auto_vacuum` and `journal_mode` before `page_size` and causes SQLite
// to lock page 1 at 4096 bytes while silently ignoring `page_size(16384)`.
//
// Running below the gate is equally load-bearing: `journal_mode = WAL` is classified as
// a write, so routing it through the pool would make the first connection of a restart
// wait on maintenance before the database is usable.
func applyConnectionPragmas(ctx context.Context, conn driver.Conn, databasePath string, tuning SQLiteTuning) error {
	for _, statement := range connectionPragmaStatements(databasePath, tuning) {
		if err := execDriverPragma(ctx, conn, statement); err != nil {
			return fmt.Errorf("apply SQLite pragma %q: %w", statement, err)
		}
	}
	return nil
}

func connectionPragmaStatements(databasePath string, tuning SQLiteTuning) []string {
	cacheKiB := tuning.CacheSizeMB * 1024
	if cacheKiB <= 0 {
		cacheKiB = DefaultSQLiteCacheSizeMB * 1024
	}
	// `page_size` must precede `auto_vacuum` and `journal_mode`: SQLite fixes a new
	// database's page size on the first pragma that initializes pager metadata. On an
	// existing non-empty database both `page_size` and `auto_vacuum` are harmless no-ops
	// until a rebuild.
	statements := []string{
		fmt.Sprintf("PRAGMA page_size = %d", DefaultSQLitePageSize),
		"PRAGMA auto_vacuum = INCREMENTAL",
		"PRAGMA foreign_keys = 1",
		"PRAGMA journal_mode = WAL",
		"PRAGMA synchronous = NORMAL",
		fmt.Sprintf("PRAGMA cache_size = -%d", cacheKiB),
		fmt.Sprintf("PRAGMA analysis_limit = %d", DefaultSQLiteAnalysisLimit),
	}
	if isFileDatabase(databasePath) && tuning.MmapSizeMB > 0 {
		statements = append(statements, fmt.Sprintf("PRAGMA mmap_size = %d", int64(tuning.MmapSizeMB)<<20))
	}
	return statements
}

func execDriverPragma(ctx context.Context, conn driver.Conn, query string) error {
	if execer, ok := conn.(driver.ExecerContext); ok {
		_, err := execer.ExecContext(ctx, query, nil)
		return err
	}
	var (
		stmt driver.Stmt
		err  error
	)
	if preparer, ok := conn.(driver.ConnPrepareContext); ok {
		stmt, err = preparer.PrepareContext(ctx, query)
	} else {
		stmt, err = conn.Prepare(query)
	}
	if err != nil {
		return err
	}
	defer stmt.Close()
	if execer, ok := stmt.(driver.StmtExecContext); ok {
		_, err = execer.ExecContext(ctx, nil)
		return err
	}
	return fmt.Errorf("sqlite driver statement does not implement ExecContext")
}

// registeredSQLiteDriver returns the driver instance the SQLite package registers under
// its own name. User-defined SQL functions (the REGEXP implementation in usage_regex.go)
// are attached to that instance and to no other, so a driver value constructed here
// would open connections on which they do not exist.
func registeredSQLiteDriver() driver.Driver {
	pool, err := sql.Open("sqlite", "")
	if err != nil {
		return &sqlitedriver.Driver{}
	}
	defer pool.Close()
	return pool.Driver()
}

// gatedDSN appends `busy_timeout(5000)` to the SQLite URI so lock retries are
// active before any connection setup pragma runs in gatedConnector.Connect.
func gatedDSN(databasePath string) string {
	separator := "?"
	if strings.Contains(databasePath, "?") {
		separator = "&"
	}
	return databasePath + separator + "_pragma=busy_timeout(5000)"
}

func (db *DB) driverName() string {
	if db == nil {
		return ""
	}
	// database/sql does not expose the driver name, so it is recorded at open time. This
	// accessor exists for the wiring test, which fails closed if the pool was opened
	// without a gate.
	return db.driver
}
