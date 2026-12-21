package api

import (
	"context"
	"errors"
	"net/http"
	"time"
)

// providerWriteGate serialises every whole-list read-modify-write this console
// performs against the CPA provider configuration.
//
// CPA stores each provider family as one list and exposes no per-entry write:
// changing one provider means reading the list, editing one element, and PUTting
// the whole list back. Two of those interleaved read an identical snapshot and
// the later PUT discards the earlier one, so the earlier operator's toggle is
// silently reverted while both requests report success. A per-entry guarantee
// cannot be built on top of a whole-list write, so the window in which the list
// is being replaced has to be exclusive.
//
// The gate is deliberately one global permit rather than one per family. The
// cost is negligible for a console where a write is a single round trip, and it
// also covers the configuration source writer, which replaces the whole
// configuration document rather than one family inside it.
//
// Acquisition is bounded and cancellable: a caller that cannot enter the window
// within the timeout is told the console is busy instead of parking a goroutine
// on the lock. Nothing is written to CPA when acquisition fails, which is what
// makes that refusal safe for the client to retry.
type providerWriteGate struct {
	permits chan struct{}
	// acquireTimeout is the admission bound for one request, not the budget for
	// the operation itself; the gateway call that runs after admission keeps its
	// own client timeout.
	acquireTimeout time.Duration
	// beforeAcquire is a test seam run immediately before the permit wait. It lets
	// a concurrency test prove the second writer reached the gate before asserting
	// that it could not pass it. Production leaves it nil.
	beforeAcquire func()
}

const (
	// providerWriteAcquireTimeout bounds how long a request waits for admission.
	// It is short on purpose: the client retries a refused write, so waiting
	// longer server-side only converts a fast, retryable refusal into a slow
	// one while the operator watches a switch that has not settled.
	providerWriteAcquireTimeout = 5 * time.Second
	// providerWriteBusyCode is the machine-readable refusal the client matches
	// on. It distinguishes "the console is busy, try again" from "this write
	// failed", which have different retry behaviour.
	providerWriteBusyCode = "write_busy"
	// providerPartialCommitCode tells the client that CPA accepted the provider
	// write but the local overlay could not be stored. The operation is not safe
	// to retry blindly, because a create may already have added its row.
	providerPartialCommitCode = "provider_commit_partial"
	// The codes below label the refusals a provider save can answer before CPA is
	// written. They exist so the editor can name the problem in the operator's
	// language; the English message stays for logs, agent clients and older
	// consoles. Each code names one thing the operator has to change.
	providerKeyRequiredCode             = "provider_key_required"
	providerDuplicateKeyCode            = "provider_duplicate_key"
	providerCredentialExistsCode        = "provider_credential_exists"
	providerStaleIdentityCode           = "provider_stale_identity"
	providerArchiveFailedCode           = "provider_archive_failed"
	providerMixedKeyStatusCode          = "provider_mixed_key_status_unsupported"
	providerModelExclusionsCode         = "provider_model_exclusions_unsupported"
	providerDistinctPolicyCode          = "provider_distinct_policy_unsupported"
	providerKeyOverridesUnsupportedCode = "provider_key_overrides_unsupported"
	providerMetadataUnverifiedCode      = "provider_metadata_unverified"
	providerBalanceKeyAmbiguousCode     = "provider_balance_key_ambiguous"
	providerHiddenDuplicateConflictCode = "provider_hidden_duplicate_conflict"
	providerRevisionProofMissingCode    = "provider_revision_proof_missing"
	// providerPartialCommitMessage is the stable user-facing refusal for that
	// state, shared by the response and its regression coverage.
	providerPartialCommitMessage = "provider configuration changed, but local metadata could not be saved; reload before retrying"
	// providerMetadataWriteTimeout bounds the local overlay write after CPA has
	// accepted the provider list. It is independent of the client request, because
	// abandoning that write after the gateway committed is what leaves the two
	// sides disagreeing.
	providerMetadataWriteTimeout = 5 * time.Second
	// providerReconcileReadTimeout bounds CPA readback calls during deferred
	// pending-remap reconciliation so slow gateway reads cannot starve the
	// detached SQLite commit deadline or hold providerWrites indefinitely.
	providerReconcileReadTimeout = 5 * time.Second
	// providerPostWriteRefreshTimeout bounds the best-effort provider catalog
	// refresh after a committed write or rename so a slow unrelated family cannot
	// hold providerWrites across multiple management-client timeouts.
	providerPostWriteRefreshTimeout = 2 * time.Second
)

var errProviderWriteBusy = errors.New("another provider configuration write is in progress")

func newProviderWriteGate() providerWriteGate {
	return providerWriteGate{
		permits:        make(chan struct{}, 1),
		acquireTimeout: providerWriteAcquireTimeout,
	}
}

// acquire enters the write window, or reports why it could not.
func (g *providerWriteGate) acquire(ctx context.Context) error {
	if g == nil || g.permits == nil {
		// A Handler assembled without the gate keeps working rather than
		// failing every write; only the serialisation guarantee is absent.
		return nil
	}
	timer := time.NewTimer(g.acquireTimeout)
	defer timer.Stop()
	if g.beforeAcquire != nil {
		g.beforeAcquire()
	}
	select {
	case g.permits <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return errProviderWriteBusy
	}
}

// tryAcquire enters the write window immediately when idle, returning false if
// another write already holds the permit (including a re-entrant caller).
func (g *providerWriteGate) tryAcquire() bool {
	if g == nil || g.permits == nil {
		return true
	}
	select {
	case g.permits <- struct{}{}:
		return true
	default:
		return false
	}
}

// isBusy reports whether a configuration write currently holds the gate.
func (g *providerWriteGate) isBusy() bool {
	return g != nil && len(g.permits) > 0
}

// release exits the write window. It is safe to call only after a successful
// acquire or tryAcquire.
func (g *providerWriteGate) release() {
	if g == nil || g.permits == nil {
		return
	}
	select {
	case <-g.permits:
	default:
	}
}

// providerWriteError carries the HTTP status a failed read-modify-write should
// report. The gateway failures it wraps are translated by writeCPAFacadeError,
// which owns that mapping; everything decided locally (an index that no longer
// exists, an unsupported family) states its own status here.
type providerWriteError struct {
	status  int
	message string
	// code is set only for refusals the console explains in its own words.
	// A refusal without one keeps the facade's message-only shape.
	code string
}

func (e *providerWriteError) Error() string { return e.message }

func newProviderWriteError(status int, message string) error {
	return &providerWriteError{status: status, message: message}
}

// newProviderWriteErrorWithCode answers a refusal the client can act on without
// reading English prose. The message is still the human-readable fallback for
// logs, agents and consoles that predate the code.
func newProviderWriteErrorWithCode(status int, message, code string) error {
	return &providerWriteError{status: status, message: message, code: code}
}

// providerPartialCommitError marks the narrow window where CPA has accepted a
// provider write but the console's local overlay could not be persisted.
type providerPartialCommitError struct {
	err error
}

func (e *providerPartialCommitError) Error() string {
	return "provider configuration changed, but local metadata could not be saved: " + e.err.Error()
}

func (e *providerPartialCommitError) Unwrap() error { return e.err }

// writeProviderWriteError reports the outcome of a gated write. A failure that
// came from CPA keeps the facade's existing translation; the local refusals and
// the busy gate answer for themselves.
func writeProviderWriteError(writer http.ResponseWriter, err error) {
	writeExplicit := func(writeErr *providerWriteError) {
		if writeErr.code != "" {
			writeJSON(writer, writeErr.status, map[string]string{
				"error": writeErr.message,
				"code":  writeErr.code,
			})
			return
		}
		writeError(writer, writeErr.status, writeErr.message)
	}
	var partialErr *providerPartialCommitError
	if errors.As(err, &partialErr) {
		var innerWriteErr *providerWriteError
		if errors.As(partialErr.err, &innerWriteErr) {
			writeExplicit(innerWriteErr)
			return
		}
		writeJSON(writer, http.StatusInternalServerError, map[string]string{
			"error": providerPartialCommitMessage,
			"code":  providerPartialCommitCode,
		})
		return
	}
	var writeErr *providerWriteError
	if errors.As(err, &writeErr) {
		writeExplicit(writeErr)
		return
	}
	if errors.Is(err, errProviderWriteBusy) {
		writeJSON(writer, http.StatusServiceUnavailable, map[string]string{
			"error": "another provider configuration write is in progress; retry shortly",
			"code":  providerWriteBusyCode,
		})
		return
	}
	writeCPAFacadeError(writer, err)
}

// gatedProviderListWrite performs a family's whole-list read-modify-write inside
// the write window.
//
// It takes the permit itself, so callers must not already hold it: the permit is
// a single slot, and re-entering would deadlock against the caller's own
// acquisition and surface as a busy refusal.
//
// The read is inside the window with the write, not before it: a list read
// outside the window is a snapshot another writer may already have replaced, so
// reading first and locking later would reproduce the very lost update this
// gate exists to prevent. `mutate` receives a pointer because appending to a
// list is as much a modification as editing an element. `afterUpdate` runs after
// the gateway has accepted the list but while the permit is still held, so the
// console's local overlays can be recorded in the same admission as the write
// they describe. The overlay write gets a short context detached from the client
// request, so a client disconnect cannot abandon local reconciliation after CPA
// has already committed.
func gatedProviderListWrite[T any](
	h *Handler,
	ctx context.Context,
	families []string,
	read func(context.Context) (T, error),
	update func(context.Context, T) error,
	mutate func(*T) error,
	afterUpdate func(context.Context, T) error,
) error {
	if err := h.providerWrites.acquire(ctx); err != nil {
		return err
	}
	// Released on every exit path, including a panic in one of the callbacks: a
	// permit leaked here would refuse every later write until the process
	// restarted.
	defer h.providerWrites.release()

	if err := h.flushCoordinatorUnderProviderGate(ctx); err != nil {
		return err
	}
	if err := h.reconcilePendingConnectionRemapsLocked(ctx, families...); err != nil {
		return err
	}
	if err := h.ensureSharedProviderAuthIndexesLoaded(); err != nil {
		return newProviderWriteError(http.StatusInternalServerError, "failed to load shared provider auth index tracking")
	}

	if check, ok := ctx.Value(providerPreconditionKey{}).(func(context.Context) error); ok {
		if err := check(ctx); err != nil {
			return err
		}
	}
	list, err := read(ctx)
	if err != nil {
		return err
	}
	if err := mutate(&list); err != nil {
		return err
	}
	if err := update(ctx, list); err != nil {
		return err
	}
	// The credential lists have changed, so the masks the request list resolves from
	// them are stale. Dropping them here means a re-keyed or renamed credential
	// reads correctly on the next page rather than at the end of the TTL.
	h.providerKeyMasks.invalidate()
	h.identityArchive.reset()
	if afterUpdate != nil {
		overlayCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), providerMetadataWriteTimeout)
		err := afterUpdate(overlayCtx, list)
		cancel()
		if err != nil {
			h.invalidateCoordinator("management-providers", "management-providers-sanitized", "management-routing", "management-config", stateScopeIdentityDirectory)
			return &providerPartialCommitError{err: err}
		}
	}
	h.invalidateCoordinator("management-providers", "management-providers-sanitized", "management-routing", "management-config", stateScopeIdentityDirectory)
	// Refresh and archive the updated provider list (including any regenerated runtime
	// auth_indexes and new custom names/icons) immediately so subsequent reads do not race.
	if client, clientErr := h.capabilityClient(ctx); clientErr == nil {
		refreshCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), providerPostWriteRefreshTimeout)
		items, known := h.readProviderItemsUpstreamWithStatus(refreshCtx, client)
		h.enrichAndArchiveProviders(refreshCtx, items, known)
		cancel()
	}
	return nil
}

// A typed operation can pin resource identity inside the existing write window.
type providerPreconditionKey struct{}
