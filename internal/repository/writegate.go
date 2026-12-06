package repository

import (
	"context"
	"database/sql/driver"
	"errors"
	"io"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
)

/**
 * The write gate: one exclusive holder that must not overlap any writer.
 *
 * Why this exists at the driver level rather than in the repository call sites.
 *
 * SQLite's own locking cannot express this. Under WAL a reader never blocks a
 * writer and a writer never blocks a reader, so `PRAGMA wal_checkpoint(TRUNCATE)`
 * and `VACUUM` are the two statements that need exclusive access - and the second
 * needs it badly, because it rewrites every page of the file. `busy_timeout` is
 * not the mechanism either: it makes a blocked SQLite call retry, it does not stop
 * a writer from starting, and VACUUM neither retries nor defers.
 *
 * The consequence of getting this wrong is not a slow request. The usage
 * collector treats a failed write as fatal (`internal/app` returns an error from
 * Run when the pipeline stops, because silently stale history is worse than a
 * crash), so a writer that loses a race against VACUUM takes the process down
 * with it. A gate at the statement boundary is therefore not an optimisation: it
 * is what makes the maintenance actions safe to offer at all.
 *
 * Classification is deliberately asymmetric. A statement whose first keyword is
 * not unambiguously a read is treated as a write and passes the gate, because the
 * two mistakes do not cost the same: gating a read only makes it wait behind a
 * maintenance job, while letting a write through can terminate the process. Every
 * statement in this repository is a static SQL literal, so the classifier is a
 * property of the code rather than of operator input - but it is also why the
 * default is "gate it" instead of "allow it".
 */

// readKeywords are the statement lead keywords treated as reads. An empty
// statement is also treated as a read: it cannot write, and refusing it would
// invent a failure mode for something that does nothing.
//
// `WITH` is deliberately absent. A common table expression can introduce an
// `UPDATE`, `DELETE` or `INSERT`, so its first keyword does not tell you what the
// statement does - and treating it as a read would let a write through, which is the
// direction this classifier must never fail in. The one `WITH` in this repository
// selects from a `VALUES` list and therefore pays one wait during a rebuild for a
// guarantee that holds without anyone having to re-check it.
var readKeywords = map[string]bool{
	"SELECT":  true,
	"VALUES":  true,
	"EXPLAIN": true,
}

// classifyStatement reports whether a statement must pass the write gate.
//
// PRAGMA is the awkward case and gets its own rule. `PRAGMA journal_mode` reads
// while `PRAGMA journal_mode=WAL` writes, and `PRAGMA wal_checkpoint(TRUNCATE)`
// writes while claiming to be a pragma. Splitting that family by its argument text
// would be guesswork, so every PRAGMA is gated. The database's own connection
// setup pragmas do not travel this path at all - they are applied from the DSN
// inside the driver, below this wrapper - so what is left here is a handful of
// statements that can afford to wait.
func classifyStatement(query string) bool {
	// Checked before the keyword, because a second statement is exactly the case a
	// first-keyword classifier cannot see: `SELECT 1; DELETE FROM probe` leads with a
	// read and does not end as one. This must be a separate refusal rather than a
	// missing keyword, because a genuinely empty statement is also keywordless and that
	// one cannot write.
	if hasStatementSeparator(query) {
		return true
	}
	keyword, ok := leadingKeyword(query)
	if !ok {
		// No keyword at all: an empty string or a comment. It cannot write.
		return false
	}
	return !readKeywords[keyword]
}

// leadingKeyword returns the first SQL keyword of a statement, skipping leading
// whitespace, line and block comments, and any parenthesised prefix. Keyword
// matching is case-insensitive.
func leadingKeyword(query string) (string, bool) {
	keyword, _, ok := leadingKeywordAndRest(query)
	return keyword, ok
}

func leadingKeywordAndRest(query string) (string, string, bool) {
	trimmed := strings.TrimSpace(query)
	for {
		switch {
		case trimmed == "":
			return "", "", false
		case strings.HasPrefix(trimmed, "\ufeff"):
			trimmed = strings.TrimSpace(trimmed[len("\ufeff"):])
		case strings.HasPrefix(trimmed, "--"):
			end := strings.IndexByte(trimmed, '\n')
			if end < 0 {
				return "", "", false
			}
			trimmed = strings.TrimSpace(trimmed[end+1:])
		case strings.HasPrefix(trimmed, "/*"):
			end := strings.Index(trimmed[2:], "*/")
			if end < 0 {
				return "", "", false
			}
			trimmed = strings.TrimSpace(trimmed[end+4:])
		case strings.HasPrefix(trimmed, "("):
			trimmed = strings.TrimSpace(trimmed[1:])
		default:
			end := strings.IndexFunc(trimmed, func(r rune) bool {
				return !isIdentifierRune(r)
			})
			if end < 0 {
				end = len(trimmed)
			}
			if end == 0 {
				return "", "", false
			}
			return strings.ToUpper(trimmed[:end]), trimmed[end:], true
		}
	}
}

// nextSQLToken skips leading whitespace and SQL comments and returns the next
// identifier (stripping SQLite quoting delimiters) together with the remainder.
func nextSQLToken(s string) (string, string) {
	s = strings.TrimSpace(s)
	for {
		switch {
		case s == "":
			return "", ""
		case strings.HasPrefix(s, "\ufeff"):
			s = strings.TrimSpace(s[len("\ufeff"):])
		case strings.HasPrefix(s, "--"):
			end := strings.IndexByte(s, '\n')
			if end < 0 {
				return "", ""
			}
			s = strings.TrimSpace(s[end+1:])
		case strings.HasPrefix(s, "/*"):
			end := strings.Index(s[2:], "*/")
			if end < 0 {
				return "", ""
			}
			s = strings.TrimSpace(s[end+4:])
		default:
			switch s[0] {
			case '"', '\'', '`':
				quote := s[0]
				i := 1
				var buf strings.Builder
				for i < len(s) {
					if s[i] == quote {
						if i+1 < len(s) && s[i+1] == quote {
							buf.WriteByte(quote)
							i += 2
							continue
						}
						return buf.String(), s[i+1:]
					}
					buf.WriteByte(s[i])
					i++
				}
				return buf.String(), ""
			case '[':
				end := strings.IndexByte(s[1:], ']')
				if end < 0 {
					return s[1:], ""
				}
				return s[1 : 1+end], s[2+end:]
			default:
				end := strings.IndexFunc(s, func(r rune) bool {
					return !isIdentifierRune(r)
				})
				if end < 0 {
					return s, ""
				}
				if end == 0 {
					return s[:1], s[1:]
				}
				return s[:end], s[end:]
			}
		}
	}
}

// hasStatementSeparator reports whether a statement string contains a semicolon.
//
// The rule is intentionally crude, and it replaced a scanner that tried to be clever.
// That scanner skipped quoted literals and comments so a semicolon inside a value would
// not count, and it had a hole: `SELECT 1;; DELETE FROM probe` leads with a semicolon
// whose remainder begins with another semicolon, so the scan concluded there was no
// second statement and let a write through unguarded. A SQL classifier that is nearly
// right is worse than none, because the guarantee is only as strong as its least-tested
// branch.
//
// So any semicolon at all is treated as a possible second statement. A false positive
// costs one wait behind a rebuild, and this repository pays it in exactly the places that
// deserve it: the multi-statement strings in `pricing_catalog.go` and the migration
// scripts are writes, and they run inside a transaction that has already passed the gate.
// No read in this repository contains a semicolon.
func hasStatementSeparator(query string) bool {
	return strings.ContainsRune(query, ';')
}

func isIdentifierRune(r rune) bool {
	return r == '_' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
}

// writeGate serialises writers against an exclusive maintenance holder.
//
// Writers hold the shared side for as long as their statement or transaction is
// open; maintenance holds the exclusive side for as long as its job runs. Two
// properties are required and neither comes free:
//
//   - Waiting, not failing. A writer that returned an error here would be handled
//     as a fatal pipeline failure by the usage collector, so a writer must wait
//     for maintenance to finish. This is why the gate exists.
//   - Waiting is cancellable. VACUUM on a large database runs for minutes, and a
//     writer that cannot abandon the wait would pin an HTTP handler - and, on the
//     pool's single connection, could hold a request open past the server's own
//     write timeout with nothing to report.
//
// sync.RWMutex offers the first but not the second: neither RLock nor Lock takes a
// context, and a queued writer cannot be recalled. Hence a purpose-built gate:
// writers queue on their own contexts and are woken in order, so a client that
// goes away is removed from the queue instead of parking behind a rebuild.
//
// Fairness is FIFO. A stream of short writes behind a waiting maintenance job
// would otherwise be able to starve it indefinitely, which on a busy collector is
// the normal case rather than an edge case.
// mutationDomain identifies which in-process read caches a SQL write statement
// can invalidate. Tracking happens inside the gated driver wrapper so every
// write — including direct SQL in maintenance jobs and tests — stays coherent.
type mutationDomain uint8

const (
	mutUsageEventsAppend mutationDomain = 1 << iota
	mutUsageEventsDirty
	mutDiscoveredResources
	mutClientKeyAliases
	mutCPAInstances
	mutAllDomains mutationDomain = mutUsageEventsDirty | mutDiscoveredResources | mutClientKeyAliases | mutCPAInstances
)

// mutationSnapshot is a point-in-time version vector read before and after a
// cache-miss query to guarantee linearizable cache fills.
type mutationSnapshot struct {
	usageAppendSeq      uint64
	usageDirtySeq       uint64
	discoveredResSeq    uint64
	clientKeyAliasesSeq uint64
	cpaInstancesSeq     uint64
	activeWriters       int64
}

// usageEventAppendContextKey marks pure append transactions in InsertUsageEvents
// and CommitUsageDecoded, which strictly insert auto-incrementing usage_events
// rows without updating or deleting existing rows.
type usageEventAppendContextKey struct{}

func withUsageEventAppendContext(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, usageEventAppendContextKey{}, true)
}

func isUsageEventAppendContext(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	marked, _ := ctx.Value(usageEventAppendContextKey{}).(bool)
	return marked
}

// containsFoldASCII reports whether haystack contains lowerNeedle (which must be
// lowercase ASCII) using ASCII case-insensitive matching without allocating.
func containsFoldASCII(haystack, lowerNeedle string) bool {
	n := len(lowerNeedle)
	if n == 0 {
		return true
	}
	if len(haystack) < n {
		return false
	}
	first := lowerNeedle[0]
	limit := len(haystack) - n
	for i := 0; i <= limit; i++ {
		c := haystack[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != first {
			continue
		}
		matched := true
		for j := 1; j < n; j++ {
			b := haystack[i+j]
			if b >= 'A' && b <= 'Z' {
				b += 'a' - 'A'
			}
			if b != lowerNeedle[j] {
				matched = false
				break
			}
		}
		if matched {
			return true
		}
	}
	return false
}

type txControlKind uint8

const (
	txControlNone txControlKind = iota
	txControlBegin
	txControlCommit
	txControlRollback
	txControlSavepoint
	txControlRelease
	txControlRollbackTo
)

func classifyTxControl(keyword, rest string) txControlKind {
	switch keyword {
	case "BEGIN":
		return txControlBegin
	case "COMMIT", "END":
		return txControlCommit
	case "ROLLBACK":
		tok, afterTok := nextSQLToken(rest)
		if strings.EqualFold(tok, "TRANSACTION") {
			tok, afterTok = nextSQLToken(afterTok)
			// SQLite accepts an optional transaction name before TO:
			// ROLLBACK TRANSACTION [name] TO [SAVEPOINT] savepoint_name
			if tok != "" && !strings.EqualFold(tok, "TO") {
				tok, _ = nextSQLToken(afterTok)
			}
		}
		if strings.EqualFold(tok, "TO") {
			return txControlRollbackTo
		}
		return txControlRollback
	case "SAVEPOINT":
		return txControlSavepoint
	case "RELEASE":
		return txControlRelease
	default:
		return txControlNone
	}
}

// classifyStatementAndMutations classifies whether query must pass the write
// gate, which cached table domains it may mutate, and whether it is a raw SQL
// transaction-control statement.
func classifyStatementAndMutations(ctx context.Context, query string) (bool, mutationDomain, txControlKind) {
	if hasStatementSeparator(query) {
		trimmed := strings.TrimRight(strings.TrimSpace(query), "; \t\r\n")
		if !hasStatementSeparator(trimmed) {
			if kw, rest, ok := leadingKeywordAndRest(trimmed); ok {
				if ctrl := classifyTxControl(kw, rest); ctrl != txControlNone {
					return true, 0, ctrl
				}
			}
		}
		return true, mutAllDomains, txControlNone
	}
	keyword, rest, ok := leadingKeywordAndRest(query)
	if !ok {
		return false, 0, txControlNone
	}
	if readKeywords[keyword] {
		return false, 0, txControlNone
	}
	if ctrl := classifyTxControl(keyword, rest); ctrl != txControlNone {
		return true, 0, ctrl
	}
	switch keyword {
	case "INSERT", "UPDATE", "DELETE", "REPLACE", "WITH":
		var domains mutationDomain
		if containsFoldASCII(query, "usage_events") {
			if keyword == "INSERT" && isUsageEventAppendContext(ctx) &&
				!containsFoldASCII(query, "do update") && !containsFoldASCII(query, "replace") {
				domains |= mutUsageEventsAppend
			} else {
				domains |= mutUsageEventsDirty
			}
		}
		if containsFoldASCII(query, "discovered_resources") {
			domains |= mutDiscoveredResources
		}
		if containsFoldASCII(query, "client_key_aliases") {
			domains |= mutClientKeyAliases
		}
		if containsFoldASCII(query, "cpa_instances") {
			// cpa_instances cascades deletions to usage_events and metadata tables.
			// Only plain UPDATE or non-REPLACE INSERT cannot delete an existing row;
			// DELETE, REPLACE, INSERT/UPDATE OR REPLACE, and WITH CTEs may cascade.
			if (keyword == "UPDATE" || keyword == "INSERT") && !containsFoldASCII(query, "replace") {
				domains |= mutCPAInstances
			} else {
				domains |= mutAllDomains
			}
		}
		return true, domains, txControlNone
	default:
		return true, mutAllDomains, txControlNone
	}
}

type writeGate struct {
	mutex sync.Mutex

	// writers is the number of shared holders currently inside the gate.
	writers int
	// isMaintenanceHeld is true while the exclusive holder is inside.
	isMaintenanceHeld bool
	// isMaintenanceWaiting is true while an exclusive holder is queued, and it is
	// what makes new writers queue behind it instead of overtaking.
	isMaintenanceWaiting bool
	// writerQueue holds queued writers in arrival order. An entry is removed by its
	// own context being cancelled or by being granted.
	writerQueue []*gateWaiter
	// maintenanceQueue holds queued maintenance holders. It can hold at most one
	// entry in practice; the slice keeps the wake-up logic uniform.
	maintenanceQueue []*gateWaiter

	usageAppendSeq      atomic.Uint64
	usageDirtySeq       atomic.Uint64
	discoveredResSeq    atomic.Uint64
	clientKeyAliasesSeq atomic.Uint64
	cpaInstancesSeq     atomic.Uint64
	activeMutWriters    atomic.Int64
}

func (g *writeGate) beginMutation() {
	g.activeMutWriters.Add(1)
}

func (g *writeGate) endMutation(domains mutationDomain) {
	if domains&mutUsageEventsAppend != 0 {
		g.usageAppendSeq.Add(1)
	}
	if domains&mutUsageEventsDirty != 0 {
		g.usageDirtySeq.Add(1)
	}
	if domains&mutDiscoveredResources != 0 {
		g.discoveredResSeq.Add(1)
	}
	if domains&mutClientKeyAliases != 0 {
		g.clientKeyAliasesSeq.Add(1)
	}
	if domains&mutCPAInstances != 0 {
		g.cpaInstancesSeq.Add(1)
	}
	g.activeMutWriters.Add(-1)
}

func (g *writeGate) abortMutation() {
	g.activeMutWriters.Add(-1)
}

func (g *writeGate) snapshot() mutationSnapshot {
	// Read activeMutWriters before sequences, and verify activeWriters == 0 and
	// unchanged sequences across pre- and post-read snapshots. Raw SQL rollbacks
	// also advance their mutated domain sequences via endMutation so a read that
	// began before BEGIN and finished after ROLLBACK cannot cache uncommitted data.
	active := g.activeMutWriters.Load()
	return mutationSnapshot{
		usageAppendSeq:      g.usageAppendSeq.Load(),
		usageDirtySeq:       g.usageDirtySeq.Load(),
		discoveredResSeq:    g.discoveredResSeq.Load(),
		clientKeyAliasesSeq: g.clientKeyAliasesSeq.Load(),
		cpaInstancesSeq:     g.cpaInstancesSeq.Load(),
		activeWriters:       active,
	}
}

// gateWaiter is one queued acquisition.
type gateWaiter struct {
	granted chan struct{}
	err     error
}

func (g *writeGate) enterWrite(ctx context.Context) error {
	return g.acquire(ctx, false)
}

func (g *writeGate) enterMaintenance(ctx context.Context) error {
	return g.acquire(ctx, true)
}

func (g *writeGate) queuedCounts() (writers, maintenance int) {
	g.mutex.Lock()
	defer g.mutex.Unlock()
	return len(g.writerQueue), len(g.maintenanceQueue)
}

// acquire queues for the requested side and waits until it is granted or the
// caller's context ends.
func (g *writeGate) acquire(ctx context.Context, maintenance bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	g.mutex.Lock()
	if maintenance {
		if g.isMaintenanceHeld {
			// A second maintenance job cannot run at the same time on one database.
			g.mutex.Unlock()
			return errMaintenanceInProgress
		}
		if g.writers == 0 {
			g.isMaintenanceHeld = true
			g.mutex.Unlock()
			return nil
		}
		waiter := &gateWaiter{granted: make(chan struct{})}
		g.maintenanceQueue = append(g.maintenanceQueue, waiter)
		g.isMaintenanceWaiting = true
		g.mutex.Unlock()
		return g.wait(ctx, waiter, g.cancelMaintenanceWaiter)
	}

	if !g.isMaintenanceHeld && !g.isMaintenanceWaiting {
		g.writers++
		g.mutex.Unlock()
		return nil
	}
	waiter := &gateWaiter{granted: make(chan struct{})}
	g.writerQueue = append(g.writerQueue, waiter)
	g.mutex.Unlock()
	return g.wait(ctx, waiter, g.cancelWriterWaiter)
}

// wait blocks until the waiter is granted or the context ends. The cancel
// function removes the waiter from its queue under the gate's own lock.
func (g *writeGate) wait(ctx context.Context, waiter *gateWaiter, cancel func(*gateWaiter) bool) error {
	select {
	case <-waiter.granted:
		return waiter.err
	case <-ctx.Done():
		if cancel(waiter) {
			return ctx.Err()
		}
		// The grant won the race: the caller owns the gate now and must be told it
		// was granted even though its context has ended. Returning the context error
		// here would leak the grant and stall every later writer, so the acquisition
		// is reported as successful and the caller releases it normally.
		return nil
	}
}

// cancelWriterWaiter removes a queued writer. It reports false when the writer was
// granted in the meantime, which means the grant must be honoured.
func (g *writeGate) cancelWriterWaiter(waiter *gateWaiter) bool {
	g.mutex.Lock()
	defer g.mutex.Unlock()
	for index, queued := range g.writerQueue {
		if queued != waiter {
			continue
		}
		g.writerQueue = append(g.writerQueue[:index], g.writerQueue[index+1:]...)
		return true
	}
	return false
}

// cancelMaintenanceWaiter removes a queued maintenance holder. It reports false
// when it was granted in the meantime.
func (g *writeGate) cancelMaintenanceWaiter(waiter *gateWaiter) bool {
	g.mutex.Lock()
	defer g.mutex.Unlock()
	for index, queued := range g.maintenanceQueue {
		if queued != waiter {
			continue
		}
		g.maintenanceQueue = append(g.maintenanceQueue[:index], g.maintenanceQueue[index+1:]...)
		g.isMaintenanceWaiting = len(g.maintenanceQueue) > 0
		// A cancelled holder that was the one blocking the writer queue must hand the
		// gate on. Without this the writers behind it stay parked until some unrelated
		// event wakes them - which in a quiet deployment is never.
		if !g.isMaintenanceHeld && !g.isMaintenanceWaiting {
			g.grantQueuedWritersLocked()
		}
		return true
	}
	return false
}

func (g *writeGate) leaveWrite() {
	g.mutex.Lock()
	if g.writers > 0 {
		g.writers--
	}
	// A maintenance job waiting on this writer may now be able to start. Queued
	// writers are not admitted here: while maintenance is waiting they are behind
	// it, and admitting them would starve it.
	g.grantMaintenanceLocked()
	g.mutex.Unlock()
}

func (g *writeGate) leaveMaintenance() {
	g.mutex.Lock()
	g.isMaintenanceHeld = false
	g.grantMaintenanceLocked()
	// Only after maintenance is fully out may queued writers proceed, and only if
	// no maintenance job is queued behind them.
	if !g.isMaintenanceHeld && !g.isMaintenanceWaiting {
		g.grantQueuedWritersLocked()
	}
	g.mutex.Unlock()
}

// grantMaintenanceLocked hands exclusivity to the queued maintenance holder once
// no writer is inside the gate.
//
// Queued writers are deliberately not a precondition: a writer that arrived while
// maintenance was already waiting sits behind it by construction, so requiring an
// empty writer queue here would mean maintenance could never start as soon as one
// writer gave up waiting - the opposite of fairness.
func (g *writeGate) grantMaintenanceLocked() {
	if g.isMaintenanceHeld || len(g.maintenanceQueue) == 0 || g.writers != 0 {
		return
	}
	waiter := g.maintenanceQueue[0]
	g.maintenanceQueue = g.maintenanceQueue[1:]
	g.isMaintenanceWaiting = len(g.maintenanceQueue) > 0
	g.isMaintenanceHeld = true
	close(waiter.granted)
}

// grantQueuedWritersLocked admits every writer that was queued behind
// maintenance. They are all woken at once because shared holders do not exclude
// each other.
func (g *writeGate) grantQueuedWritersLocked() {
	queued := g.writerQueue
	g.writerQueue = nil
	for _, waiter := range queued {
		g.writers++
		close(waiter.granted)
	}
}

// errMaintenanceInProgress is returned to a second concurrent maintenance job.
// The maintenance service holds its own single-flight lock as well; this is the
// gate's own defence so the invariant does not depend on the caller.
var errMaintenanceInProgress = errors.New("another maintenance job is already running")

// maintenanceContextKey marks a context whose database work belongs to the
// exclusive maintenance holder itself. VACUUM runs on the same pool the gate
// protects, so without this marker it would wait for the shared side of a gate it
// is already holding - a self-deadlock on the one connection there is.
type maintenanceContextKey struct{}

// withMaintenanceContext marks a context as belonging to the maintenance holder.
// It is package-private so no other caller can opt itself out of the gate.
func withMaintenanceContext(ctx context.Context) context.Context {
	return context.WithValue(ctx, maintenanceContextKey{}, true)
}

func isMaintenanceContext(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	marked, _ := ctx.Value(maintenanceContextKey{}).(bool)
	return marked
}

// gatedConn wraps a driver connection with the write gate.
//
// Every read goes straight through. Writes and transactions take the shared side.
// A transaction keeps it until Commit or Rollback, because SQLite's write lock
// lives until the transaction ends: releasing the gate at each statement would let
// maintenance in while a transaction still held the file's write lock, which is
// exactly the SQLITE_BUSY the gate is supposed to make impossible.
//
// isGateHeldInTx records that a transaction on this connection already holds the
// shared side, so statements prepared through the transaction must not take it
// again. Go's RWMutex does not allow a reader to acquire a second read lock while
// a writer is waiting, so re-entering here would deadlock the transaction against
// the maintenance job that is waiting for it.
type txMutationState struct {
	hasMutation  bool
	dirtyDomains mutationDomain
}

func (s *txMutationState) record(gate *writeGate, domains mutationDomain) {
	if domains == 0 {
		return
	}
	if !s.hasMutation {
		s.hasMutation = true
		gate.beginMutation()
	}
	s.dirtyDomains |= domains
}

type gatedConn struct {
	inner          driver.Conn
	gate           *writeGate
	isGateHeldInTx bool
	activeTx       *txMutationState
	rawTx          *txMutationState
}

// startStatementMutation records domains against an open sql.Tx or raw SQL
// transaction when present. Otherwise it opens an autocommit mutation guard and
// returns the domains the caller must release via gate.endMutation.
func (c *gatedConn) startStatementMutation(domains mutationDomain) mutationDomain {
	if domains == 0 {
		return 0
	}
	if c.activeTx != nil {
		c.activeTx.record(c.gate, domains)
		return 0
	}
	if c.rawTx != nil {
		c.rawTx.record(c.gate, domains)
		return 0
	}
	c.gate.beginMutation()
	return domains
}

// finishRawTx settles raw SQL transaction mutation tracking. It always advances
// the mutated domain sequences (including on rollback) so a concurrent read
// whose pre-read snapshot preceded BEGIN and whose post-read snapshot followed
// ROLLBACK sees a changed sequence and refuses to cache rolled-back state.
func (c *gatedConn) finishRawTx() {
	if c.rawTx == nil {
		return
	}
	mut := *c.rawTx
	c.rawTx = nil
	if !mut.hasMutation {
		return
	}
	c.gate.endMutation(mut.dirtyDomains)
}

// isInnerInTransaction probes SQLite's autocommit state on c.inner without
// mutating connection state, starting a transaction, or issuing a rollback.
// SQLite checks db->autoCommit before applying `PRAGMA temp.synchronous = OFF`,
// failing with "Safety level may not be changed inside a transaction" when
// autocommit is off and executing as a no-op (temp schema is skipped) when on.
func (c *gatedConn) isInnerInTransaction() bool {
	if _, err := c.execInner(context.Background(), "PRAGMA temp.synchronous = OFF", nil); err != nil {
		return containsFoldASCII(err.Error(), "inside a transaction")
	}
	return false
}

func (c *gatedConn) reconcileRawTx(
	hasSep bool,
	txCtrl txControlKind,
	ownedDomains mutationDomain,
	execErr error,
) {
	if c.activeTx != nil {
		if ownedDomains != 0 {
			c.gate.endMutation(ownedDomains)
		}
		return
	}
	if hasSep && txCtrl == txControlNone {
		if c.isInnerInTransaction() {
			if c.rawTx == nil {
				c.rawTx = &txMutationState{}
			}
			if ownedDomains != 0 {
				// Transfer the held autocommit mutation guard into rawTx so
				// activeMutWriters never drops to zero while the transaction is open.
				if !c.rawTx.hasMutation {
					c.rawTx.hasMutation = true
					c.rawTx.dirtyDomains |= ownedDomains
					ownedDomains = 0
				} else {
					c.rawTx.dirtyDomains |= ownedDomains
				}
			}
		} else if c.rawTx != nil {
			c.finishRawTx()
		}
		if ownedDomains != 0 {
			c.gate.endMutation(ownedDomains)
		}
		return
	}
	if ownedDomains != 0 {
		c.gate.endMutation(ownedDomains)
	}
	if txCtrl != txControlNone {
		c.applyRawTxControl(txCtrl, execErr)
		return
	}
	if execErr != nil && c.rawTx != nil && !c.isInnerInTransaction() {
		c.finishRawTx()
	}
}

func (c *gatedConn) applyRawTxControl(ctrl txControlKind, execErr error) {
	if c.activeTx != nil || ctrl == txControlNone {
		return
	}
	switch ctrl {
	case txControlBegin:
		if execErr == nil {
			// If SQLite accepted a fresh BEGIN while a previous rawTx was tracked,
			// settle the stale state before tracking the new transaction.
			c.finishRawTx()
			c.rawTx = &txMutationState{}
		} else if c.rawTx != nil && !c.isInnerInTransaction() {
			c.finishRawTx()
		}
	case txControlCommit, txControlRollback:
		// A failed COMMIT (for instance a deferred foreign-key violation) leaves
		// the SQLite transaction open; only finish tracking once autocommit is on.
		if execErr == nil || !c.isInnerInTransaction() {
			c.finishRawTx()
		}
	case txControlSavepoint:
		if execErr == nil {
			if c.rawTx == nil {
				c.rawTx = &txMutationState{}
			}
		} else if c.rawTx != nil && !c.isInnerInTransaction() {
			c.finishRawTx()
		}
	case txControlRelease:
		// RELEASE ends the transaction only when it closes the outermost savepoint
		// outside an explicit BEGIN; verify autocommit directly so nested or
		// script-opened savepoints never release the mutation guard early.
		if c.rawTx != nil && !c.isInnerInTransaction() {
			c.finishRawTx()
		}
	case txControlRollbackTo:
		if execErr != nil && c.rawTx != nil && !c.isInnerInTransaction() {
			c.finishRawTx()
		}
	}
}

var (
	_ driver.Conn               = (*gatedConn)(nil)
	_ driver.ConnPrepareContext = (*gatedConn)(nil)
	_ driver.ConnBeginTx        = (*gatedConn)(nil)
	_ driver.ExecerContext      = (*gatedConn)(nil)
	_ driver.QueryerContext     = (*gatedConn)(nil)
	_ driver.Pinger             = (*gatedConn)(nil)
	_ driver.SessionResetter    = (*gatedConn)(nil)
	_ driver.Validator          = (*gatedConn)(nil)
)

func (c *gatedConn) Prepare(query string) (driver.Stmt, error) {
	stmt, err := c.inner.Prepare(query)
	if err != nil {
		return nil, err
	}
	return &gatedStmt{inner: stmt, conn: c, query: query}, nil
}

func (c *gatedConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	preparer, ok := c.inner.(driver.ConnPrepareContext)
	if !ok {
		return c.Prepare(query)
	}
	stmt, err := preparer.PrepareContext(ctx, query)
	if err != nil {
		return nil, err
	}
	return &gatedStmt{inner: stmt, conn: c, query: query}, nil
}

func (c *gatedConn) Close() error {
	if c.activeTx != nil {
		if c.activeTx.hasMutation {
			c.gate.endMutation(c.activeTx.dirtyDomains)
		}
		c.activeTx = nil
	}
	if c.rawTx != nil {
		c.finishRawTx()
	}
	// A connection closed with a transaction still open would otherwise leak the
	// shared side of the gate for the life of the process, stalling every later
	// writer. database/sql normally ends a transaction first, but this is the one
	// place able to observe the leak.
	if c.isGateHeldInTx {
		c.isGateHeldInTx = false
		c.gate.leaveWrite()
	}
	return c.inner.Close()
}

func (c *gatedConn) Begin() (driver.Tx, error) {
	return c.BeginTx(context.Background(), driver.TxOptions{})
}

func (c *gatedConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	if isMaintenanceContext(ctx) || c.isGateHeldInTx {
		return c.beginInner(ctx, opts, false)
	}
	// driver.TxOptions.ReadOnly is a hint, not a constraint: modernc.org/sqlite only
	// uses it to pick the BEGIN mode string, so a transaction opened with it can still
	// write and must still pass the gate. Skipping the gate on that flag would hand
	// the write path a hole that looks like a read-only optimisation.
	if err := c.gate.enterWrite(ctx); err != nil {
		return nil, err
	}
	return c.beginInner(ctx, opts, true)
}

func (c *gatedConn) beginInner(ctx context.Context, opts driver.TxOptions, holdsGate bool) (driver.Tx, error) {
	var tx driver.Tx
	var err error
	if beginner, ok := c.inner.(driver.ConnBeginTx); ok {
		tx, err = beginner.BeginTx(ctx, opts)
	} else {
		tx, err = c.inner.Begin()
	}
	if err != nil {
		if holdsGate {
			c.gate.leaveWrite()
		}
		return nil, err
	}
	if c.rawTx != nil {
		c.finishRawTx()
	}
	if holdsGate {
		c.isGateHeldInTx = true
	}
	mut := &txMutationState{}
	c.activeTx = mut
	return &gatedTx{inner: tx, conn: c, holdsGate: holdsGate, mut: mut}, nil
}

func (c *gatedConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	hasSep := hasStatementSeparator(query)
	isWrite, domains, txCtrl := classifyStatementAndMutations(ctx, query)
	if !isMaintenanceContext(ctx) && !c.isGateHeldInTx && isWrite {
		if err := c.gate.enterWrite(ctx); err != nil {
			return nil, err
		}
		defer c.gate.leaveWrite()
	}
	ownedDomains := c.startStatementMutation(domains)
	res, err := c.execInner(ctx, query, args)
	c.reconcileRawTx(hasSep, txCtrl, ownedDomains, err)
	return res, err
}

func (c *gatedConn) execInner(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if execer, ok := c.inner.(driver.ExecerContext); ok {
		return execer.ExecContext(ctx, query, args)
	}
	// modernc.org/sqlite implements the statement-level context interfaces but not
	// the deprecated connection-level ones, so this path is the normal one rather
	// than a fallback. Going through the statement is also what preserves
	// cancellation: the statement's own context handling is what interrupts a
	// long-running statement such as VACUUM when its job is cancelled.
	stmt, err := c.inner.Prepare(query)
	if err != nil {
		return nil, err
	}
	defer stmt.Close()
	if execer, ok := stmt.(driver.StmtExecContext); ok {
		return execer.ExecContext(ctx, args)
	}
	return stmt.Exec(namedValuesToValues(args))
}

func (c *gatedConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	hasSep := hasStatementSeparator(query)
	isWrite, domains, txCtrl := classifyStatementAndMutations(ctx, query)
	holdsGate := false
	if !isMaintenanceContext(ctx) && !c.isGateHeldInTx && isWrite {
		if err := c.gate.enterWrite(ctx); err != nil {
			return nil, err
		}
		holdsGate = true
	}
	rowMutDomains := c.startStatementMutation(domains)
	rows, err := c.queryInner(ctx, query, args)
	if err != nil {
		c.reconcileRawTx(hasSep, txCtrl, rowMutDomains, err)
		if holdsGate {
			c.gate.leaveWrite()
		}
		return nil, err
	}
	if txCtrl != txControlNone {
		c.applyRawTxControl(txCtrl, nil)
	}
	needsCloseReconcile := c.activeTx == nil && ((hasSep && txCtrl == txControlNone) || c.rawTx != nil)
	if !holdsGate && rowMutDomains == 0 && !needsCloseReconcile {
		return rows, nil
	}
	// The gate is held until the rows are closed, not merely until this call
	// returns: a statement that writes while streaming rows - `INSERT ... RETURNING`
	// or a pragma that reports its own result - still holds SQLite's write lock
	// across the read of that result.
	return &gatedRows{
		Rows:           rows,
		conn:           c,
		gate:           c.gate,
		holdsGate:      holdsGate,
		mutDomains:     rowMutDomains,
		reconcileSep:   hasSep && txCtrl == txControlNone,
		checkRawTxExit: needsCloseReconcile,
	}, nil
}

func (c *gatedConn) queryInner(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if queryer, ok := c.inner.(driver.QueryerContext); ok {
		return queryer.QueryContext(ctx, query, args)
	}
	stmt, err := c.inner.Prepare(query)
	if err != nil {
		return nil, err
	}
	if queryer, ok := stmt.(driver.StmtQueryContext); ok {
		rows, err := queryer.QueryContext(ctx, args)
		if err != nil {
			_ = stmt.Close()
			return nil, err
		}
		return &closingRows{Rows: rows, closer: stmt}, nil
	}
	rows, err := stmt.Query(namedValuesToValues(args))
	if err != nil {
		_ = stmt.Close()
		return nil, err
	}
	return &closingRows{Rows: rows, closer: stmt}, nil
}

// namedValuesToValues adapts arguments for the pre-context statement interface.
func namedValuesToValues(args []driver.NamedValue) []driver.Value {
	values := make([]driver.Value, len(args))
	for index, arg := range args {
		values[index] = arg.Value
	}
	return values
}

func (c *gatedConn) Ping(ctx context.Context) error {
	if pinger, ok := c.inner.(driver.Pinger); ok {
		return pinger.Ping(ctx)
	}
	return nil
}

func (c *gatedConn) ResetSession(ctx context.Context) error {
	if c.activeTx != nil {
		if c.activeTx.hasMutation {
			c.gate.endMutation(c.activeTx.dirtyDomains)
		}
		c.activeTx = nil
	}
	// Do not clear c.rawTx here: database/sql invokes ResetSession between pooled
	// Exec/Query calls, while a raw SQL transaction opened via `BEGIN` or
	// `SAVEPOINT` remains active on the underlying SQLite connection until
	// `COMMIT`/`ROLLBACK`/`RELEASE` or Close.
	c.isGateHeldInTx = false
	if resetter, ok := c.inner.(driver.SessionResetter); ok {
		return resetter.ResetSession(ctx)
	}
	return nil
}

func (c *gatedConn) IsValid() bool {
	if validator, ok := c.inner.(driver.Validator); ok {
		return validator.IsValid()
	}
	return true
}

// closingRows closes the statement that produced a fallback query's rows, since
// database/sql only ever closes the Rows itself.
type closingRows struct {
	driver.Rows
	closer io.Closer
}

// The optional row interfaces are forwarded as in gatedRows, for the same reason: a
// wrapper that satisfies driver.Rows alone would silently drop the column metadata the
// driver reports.
// ColumnTypeDatabaseTypeName returns an empty name when the wrapped rows cannot report
// one, matching the shape the driver interface requires.
func (r *closingRows) ColumnTypeDatabaseTypeName(index int) string {
	typed, ok := r.Rows.(driver.RowsColumnTypeDatabaseTypeName)
	if !ok {
		return ""
	}
	return typed.ColumnTypeDatabaseTypeName(index)
}

func (r *closingRows) ColumnTypeLength(index int) (int64, bool) {
	typed, ok := r.Rows.(driver.RowsColumnTypeLength)
	if !ok {
		return 0, false
	}
	return typed.ColumnTypeLength(index)
}

func (r *closingRows) ColumnTypeNullable(index int) (nullable, ok bool) {
	typed, ok := r.Rows.(driver.RowsColumnTypeNullable)
	if !ok {
		return false, false
	}
	return typed.ColumnTypeNullable(index)
}

func (r *closingRows) ColumnTypePrecisionScale(index int) (precision, scale int64, ok bool) {
	typed, ok := r.Rows.(driver.RowsColumnTypePrecisionScale)
	if !ok {
		return 0, 0, false
	}
	return typed.ColumnTypePrecisionScale(index)
}

func (r *closingRows) ColumnTypeScanType(index int) reflect.Type {
	typed, ok := r.Rows.(driver.RowsColumnTypeScanType)
	if !ok {
		return nil
	}
	return typed.ColumnTypeScanType(index)
}

func (r *closingRows) Close() error {
	rowsErr := r.Rows.Close()
	closeErr := r.closer.Close()
	if rowsErr != nil {
		return rowsErr
	}
	return closeErr
}

// gatedRows holds the shared side of the gate for as long as the rows are open.
type gatedRows struct {
	driver.Rows
	conn           *gatedConn
	gate           *writeGate
	holdsGate      bool
	mutDomains     mutationDomain
	reconcileSep   bool
	checkRawTxExit bool
	isEnded        bool
}

// The optional row interfaces are forwarded as in closingRows, for the same reason: a
// wrapper that satisfies driver.Rows alone would silently drop the column metadata the
// driver reports.
// ColumnTypeDatabaseTypeName returns an empty name when the wrapped rows cannot report
// one. The interface has no way to say "unknown", which is why the assertion is explicit
// rather than panicking: the caller is told nothing rather than something wrong.
func (r *gatedRows) ColumnTypeDatabaseTypeName(index int) string {
	typed, ok := r.Rows.(driver.RowsColumnTypeDatabaseTypeName)
	if !ok {
		return ""
	}
	return typed.ColumnTypeDatabaseTypeName(index)
}

func (r *gatedRows) ColumnTypeLength(index int) (int64, bool) {
	typed, ok := r.Rows.(driver.RowsColumnTypeLength)
	if !ok {
		return 0, false
	}
	return typed.ColumnTypeLength(index)
}

func (r *gatedRows) ColumnTypeNullable(index int) (nullable, ok bool) {
	typed, ok := r.Rows.(driver.RowsColumnTypeNullable)
	if !ok {
		return false, false
	}
	return typed.ColumnTypeNullable(index)
}

func (r *gatedRows) ColumnTypePrecisionScale(index int) (precision, scale int64, ok bool) {
	typed, ok := r.Rows.(driver.RowsColumnTypePrecisionScale)
	if !ok {
		return 0, 0, false
	}
	return typed.ColumnTypePrecisionScale(index)
}

func (r *gatedRows) ColumnTypeScanType(index int) reflect.Type {
	typed, ok := r.Rows.(driver.RowsColumnTypeScanType)
	if !ok {
		return nil
	}
	return typed.ColumnTypeScanType(index)
}

func (r *gatedRows) Close() error {
	err := r.Rows.Close()
	if !r.isEnded {
		r.isEnded = true
		if r.checkRawTxExit && r.conn != nil {
			r.conn.reconcileRawTx(r.reconcileSep, txControlNone, r.mutDomains, err)
			if r.conn.activeTx == nil && r.conn.rawTx != nil && !r.conn.isInnerInTransaction() {
				r.conn.finishRawTx()
			}
		} else if r.mutDomains != 0 {
			r.gate.endMutation(r.mutDomains)
		}
		if r.holdsGate {
			r.gate.leaveWrite()
		}
	}
	return err
}

// gatedTx releases the shared side exactly once, when the transaction ends.
type gatedTx struct {
	inner     driver.Tx
	conn      *gatedConn
	holdsGate bool
	mut       *txMutationState
	isDone    bool
}

func (t *gatedTx) Commit() error {
	err := t.inner.Commit()
	t.finish(true)
	return err
}

func (t *gatedTx) Rollback() error {
	err := t.inner.Rollback()
	t.finish(false)
	return err
}

func (t *gatedTx) finish(committed bool) {
	if t.isDone {
		return
	}
	t.isDone = true
	if t.conn.activeTx == t.mut {
		t.conn.activeTx = nil
	}
	if t.mut != nil && t.mut.hasMutation {
		if committed {
			t.conn.gate.endMutation(t.mut.dirtyDomains)
		} else {
			t.conn.gate.abortMutation()
		}
	}
	if t.holdsGate {
		t.conn.isGateHeldInTx = false
		t.conn.gate.leaveWrite()
	}
}

// gatedStmt applies the gate to a prepared statement used outside a transaction.
//
// Inside a transaction the statement must not touch the gate again: the
// transaction already holds it, and a second shared acquisition would deadlock
// against a waiting maintenance job.
type gatedStmt struct {
	inner driver.Stmt
	conn  *gatedConn
	query string
}

var (
	_ driver.Stmt             = (*gatedStmt)(nil)
	_ driver.StmtExecContext  = (*gatedStmt)(nil)
	_ driver.StmtQueryContext = (*gatedStmt)(nil)
)

func (s *gatedStmt) Close() error  { return s.inner.Close() }
func (s *gatedStmt) NumInput() int { return s.inner.NumInput() }

func (s *gatedStmt) Exec(args []driver.Value) (driver.Result, error) {
	hasSep := hasStatementSeparator(s.query)
	isWrite, domains, txCtrl := classifyStatementAndMutations(context.Background(), s.query)
	if !s.conn.isGateHeldInTx && isWrite {
		if err := s.conn.gate.enterWrite(context.Background()); err != nil {
			return nil, err
		}
		defer s.conn.gate.leaveWrite()
	}
	ownedDomains := s.conn.startStatementMutation(domains)
	res, err := s.inner.Exec(args)
	s.conn.reconcileRawTx(hasSep, txCtrl, ownedDomains, err)
	return res, err
}

func (s *gatedStmt) Query(args []driver.Value) (driver.Rows, error) {
	hasSep := hasStatementSeparator(s.query)
	isWrite, domains, txCtrl := classifyStatementAndMutations(context.Background(), s.query)
	holdsGate := false
	if !s.conn.isGateHeldInTx && isWrite {
		if err := s.conn.gate.enterWrite(context.Background()); err != nil {
			return nil, err
		}
		holdsGate = true
	}
	rowMutDomains := s.conn.startStatementMutation(domains)
	rows, err := s.inner.Query(args)
	if err != nil {
		s.conn.reconcileRawTx(hasSep, txCtrl, rowMutDomains, err)
		if holdsGate {
			s.conn.gate.leaveWrite()
		}
		return nil, err
	}
	if txCtrl != txControlNone {
		s.conn.applyRawTxControl(txCtrl, nil)
	}
	needsCloseReconcile := s.conn.activeTx == nil && ((hasSep && txCtrl == txControlNone) || s.conn.rawTx != nil)
	if !holdsGate && rowMutDomains == 0 && !needsCloseReconcile {
		return rows, nil
	}
	return &gatedRows{
		Rows:           rows,
		conn:           s.conn,
		gate:           s.conn.gate,
		holdsGate:      holdsGate,
		mutDomains:     rowMutDomains,
		reconcileSep:   hasSep && txCtrl == txControlNone,
		checkRawTxExit: needsCloseReconcile,
	}, nil
}

func (s *gatedStmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	hasSep := hasStatementSeparator(s.query)
	isWrite, domains, txCtrl := classifyStatementAndMutations(ctx, s.query)
	if !isMaintenanceContext(ctx) && !s.conn.isGateHeldInTx && isWrite {
		if err := s.conn.gate.enterWrite(ctx); err != nil {
			return nil, err
		}
		defer s.conn.gate.leaveWrite()
	}
	ownedDomains := s.conn.startStatementMutation(domains)
	res, err := s.execInner(ctx, args)
	s.conn.reconcileRawTx(hasSep, txCtrl, ownedDomains, err)
	return res, err
}

func (s *gatedStmt) execInner(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	if execer, ok := s.inner.(driver.StmtExecContext); ok {
		return execer.ExecContext(ctx, args)
	}
	return s.inner.Exec(namedValuesToValues(args))
}

func (s *gatedStmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	hasSep := hasStatementSeparator(s.query)
	isWrite, domains, txCtrl := classifyStatementAndMutations(ctx, s.query)
	holdsGate := false
	if !isMaintenanceContext(ctx) && !s.conn.isGateHeldInTx && isWrite {
		if err := s.conn.gate.enterWrite(ctx); err != nil {
			return nil, err
		}
		holdsGate = true
	}
	rowMutDomains := s.conn.startStatementMutation(domains)
	rows, err := s.queryInner(ctx, args)
	if err != nil {
		s.conn.reconcileRawTx(hasSep, txCtrl, rowMutDomains, err)
		if holdsGate {
			s.conn.gate.leaveWrite()
		}
		return nil, err
	}
	if txCtrl != txControlNone {
		s.conn.applyRawTxControl(txCtrl, nil)
	}
	needsCloseReconcile := s.conn.activeTx == nil && ((hasSep && txCtrl == txControlNone) || s.conn.rawTx != nil)
	if !holdsGate && rowMutDomains == 0 && !needsCloseReconcile {
		return rows, nil
	}
	return &gatedRows{
		Rows:           rows,
		conn:           s.conn,
		gate:           s.conn.gate,
		holdsGate:      holdsGate,
		mutDomains:     rowMutDomains,
		reconcileSep:   hasSep && txCtrl == txControlNone,
		checkRawTxExit: needsCloseReconcile,
	}, nil
}

func (s *gatedStmt) queryInner(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	if queryer, ok := s.inner.(driver.StmtQueryContext); ok {
		return queryer.QueryContext(ctx, args)
	}
	return s.inner.Query(namedValuesToValues(args))
}
