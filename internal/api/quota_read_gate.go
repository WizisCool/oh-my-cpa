package api

import (
	"context"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/quota"
)

// Claude quota read pacing. Anthropic answers a burst of usage reads from one host with 429 for
// every credential in it, so Claude reads go one at a time, across the manual refresh, the
// background loop, the warmup probe and the Agent capability alike. Other providers keep the
// callers' own concurrency.
const (
	QUOTA_CLAUDE_READ_CONCURRENCY = 1
	// After a 429 every Claude read waits at least this long, or the Retry-After the provider
	// named when that is longer. It is what stops the rest of a round or a batch from sending the
	// requests the first refusal already answered.
	QUOTA_RATE_LIMIT_PROVIDER_PAUSE = 2 * time.Minute
	// The refused credential itself is not read on a schedule again until its own backoff has
	// passed: the base doubles with each consecutive 429 and stays below the reset-driven retry
	// window, so a read after a window reset is delayed rather than abandoned.
	QUOTA_RATE_LIMIT_BACKOFF_BASE = 5 * time.Minute
	QUOTA_RATE_LIMIT_BACKOFF_MAX  = 30 * time.Minute
	// A Claude read is three requests - profile, usage and reset grants - and all three count
	// against the same limit. Only usage changes between reads, so the plan is re-read every
	// six hours and the grants every hour, and a steady refresh costs one request. A failed
	// grants read uses a short cooldown rather than the full hour so a transient 429 recovers
	// promptly without hammering Anthropic on immediate retries.
	QUOTA_CLAUDE_PROFILE_MAX_AGE               = 6 * time.Hour
	QUOTA_CLAUDE_RESET_GRANTS_MAX_AGE          = time.Hour
	QUOTA_CLAUDE_RESET_GRANTS_FAILURE_COOLDOWN = 2 * time.Minute
)

// quotaReadGates holds the pacing of every provider that needs one. The zero value is ready.
type quotaReadGates struct {
	once   sync.Once
	claude *quotaProviderGate
}

// forFile is the gate a read of file passes through, or nil for a provider read at the caller's
// concurrency. A disabled credential is never read upstream, so it needs no gate either.
func (g *quotaReadGates) forFile(file management.AuthFile) *quotaProviderGate {
	if file.Disabled || quota.DetectProvider(file.Type, file.Provider) != "claude" {
		return nil
	}
	return g.claudeGate()
}

func (g *quotaReadGates) claudeGate() *quotaProviderGate {
	g.once.Do(func() { g.claude = newQuotaProviderGate(QUOTA_CLAUDE_READ_CONCURRENCY) })
	return g.claude
}

// forgetExcept drops pacing state of credentials CPA no longer lists.
func (g *quotaReadGates) forgetExcept(current map[string]management.AuthFile) {
	g.claudeGate().forgetExcept(current)
}

func (g *quotaReadGates) claudeResetGrantsError(authIndex string) string {
	return g.claudeGate().resetGrantsError(authIndex)
}

func (g *quotaReadGates) claudeResetGrantsErrorForFile(file management.AuthFile) string {
	return g.claudeGate().resetGrantsErrorForFile(file)
}

// quotaProviderGate bounds one provider's reads and remembers its rate limits. It lives in
// memory: a restart forgets a pause, and the first read after it learns the limit again.
type quotaProviderGate struct {
	slots          chan struct{}
	mu             sync.Mutex
	pausedUntilMS  int64
	backoffs       map[string]quotaCredentialBackoff
	nextGeneration uint64
	// supplementary remembers when each credential's profile and grants were last read. A
	// restart forgets it, and the first read after it reads all three again.
	supplementary map[string]quotaSupplementaryReads
}

type quotaCredentialIdentity struct {
	id      string
	name    string
	email   string
	account string
}

func credentialIdentityOf(file management.AuthFile) quotaCredentialIdentity {
	return quotaCredentialIdentity{
		id:      strings.TrimSpace(file.ID),
		name:    strings.TrimSpace(file.Name),
		email:   strings.TrimSpace(file.Email),
		account: strings.TrimSpace(file.Account),
	}
}

func (id quotaCredentialIdentity) matches(other quotaCredentialIdentity) bool {
	if id.id != "" && other.id != "" && id.id != other.id {
		return false
	}
	if id.name != "" && other.name != "" && id.name != other.name {
		return false
	}
	if id.email != "" && other.email != "" && !strings.EqualFold(id.email, other.email) {
		return false
	}
	if id.account != "" && other.account != "" && id.account != other.account {
		return false
	}
	return true
}

func (id quotaCredentialIdentity) merge(other quotaCredentialIdentity) quotaCredentialIdentity {
	if id.id == "" {
		id.id = other.id
	}
	if id.name == "" {
		id.name = other.name
	}
	if id.email == "" {
		id.email = other.email
	}
	if id.account == "" {
		id.account = other.account
	}
	return id
}

type quotaSupplementaryReads struct {
	identity              quotaCredentialIdentity
	generation            uint64
	profileAtMS           int64
	profilePlan           *quota.QuotaPlan
	priorOwnedFromMS      int64
	resetGrantsAtMS       int64
	resetGrants           []quota.ClaudeResetGrant
	resetGrantsObserved   bool
	resetGrantsFailedAtMS int64
	resetGrantsError      string
}

func (g *quotaProviderGate) nextGenLocked() uint64 {
	g.nextGeneration++
	return g.nextGeneration
}

type quotaCredentialBackoff struct {
	consecutive int
	untilMS     int64
}

func newQuotaProviderGate(concurrency int) *quotaProviderGate {
	return &quotaProviderGate{
		slots:         make(chan struct{}, concurrency),
		backoffs:      make(map[string]quotaCredentialBackoff),
		supplementary: make(map[string]quotaSupplementaryReads),
	}
}

// acquire waits for a read slot, or for ctx to end.
func (g *quotaProviderGate) acquire(ctx context.Context) (release func(), err error) {
	select {
	case g.slots <- struct{}{}:
		return func() { <-g.slots }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// deferredState checks whether file's read must be deferred under the provider pause (or the
// credential's own backoff when includeBackoff is true) and pairs the deferral deadline with the
// gate's identity-checked cached profile plan under the same lock.
func (g *quotaProviderGate) deferredState(authIndex string, file management.AuthFile, prior *quota.NormalizedQuota, nowMS int64, includeBackoff bool) (untilMS int64, profilePlan *quota.QuotaPlan, suppressPrior bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	untilMS = g.pausedUntilMS
	if includeBackoff {
		untilMS = max(untilMS, g.backoffs[authIndex].untilMS)
	}
	if untilMS <= nowMS {
		return 0, nil, false
	}
	identity := credentialIdentityOf(file)
	if reads, ok := g.supplementary[authIndex]; ok {
		if !reads.identity.matches(identity) {
			return untilMS, nil, true
		}
		if reads.profileAtMS > 0 {
			profilePlan = quota.CloneClaudeProfilePlan(reads.profilePlan)
		}
		suppressPrior = reads.priorOwnedFromMS > 0 && (prior == nil || prior.ObservedAtMS < reads.priorOwnedFromMS)
	}
	return untilMS, profilePlan, suppressPrior
}

// scheduledReadAt is the earliest instant an automatic read may be sent for authIndex: the
// provider pause or the credential's own backoff, whichever ends later.
func (g *quotaProviderGate) scheduledReadAt(authIndex string) int64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return max(g.pausedUntilMS, g.backoffs[authIndex].untilMS)
}

// shouldSuppressPrior reports whether prior belongs to a different credential
// replaced at authIndex in this process, without mutating gate state.
func (g *quotaProviderGate) shouldSuppressPrior(authIndex string, file management.AuthFile, prior *quota.NormalizedQuota) bool {
	if g == nil || prior == nil {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	reads, ok := g.supplementary[authIndex]
	if !ok {
		return false
	}
	if !reads.identity.matches(credentialIdentityOf(file)) {
		return true
	}
	return reads.priorOwnedFromMS > 0 && prior.ObservedAtMS < reads.priorOwnedFromMS
}

// noteHeaderSnapshotOwned records that file owns the committed snapshot at
// observedAtMS after a header update. When replacing a previous credential at
// authIndex, it resets cached profile/grants freshness to unread so the next
// full refresh still fetches them live while letting subsequent partial headers
// carry forward the replacement credential's own windows.
func (g *quotaProviderGate) noteHeaderSnapshotOwned(authIndex string, file management.AuthFile, observedAtMS int64) {
	if g == nil || authIndex == "" || observedAtMS <= 0 {
		return
	}
	identity := credentialIdentityOf(file)
	g.mu.Lock()
	defer g.mu.Unlock()
	reads, ok := g.supplementary[authIndex]
	switch {
	case !ok, !reads.identity.matches(identity):
		g.supplementary[authIndex] = quotaSupplementaryReads{
			identity:         identity,
			generation:       g.nextGenLocked(),
			priorOwnedFromMS: observedAtMS,
		}
	default:
		merged := reads.identity.merge(identity)
		changed := merged != reads.identity
		reads.identity = merged
		if reads.priorOwnedFromMS > observedAtMS {
			reads.priorOwnedFromMS = observedAtMS
			changed = true
		}
		if changed {
			g.supplementary[authIndex] = reads
		}
	}
}

// readOptions leaves out the supplementary reads whose last answer is recent. Both profile and
// reset-grants reuse pair the gate's freshness window with the gate's last successful
// observation (plus any active grants failure code) so a queued refresh carrying an older prior
// snapshot cannot regress either the subscription plan or reset grants. When CPA swaps another
// credential into the same auth_index, cached supplementary state for that index is dropped and
// stale prior plans from the replaced credential are suppressed until the replacement completes
// its own usable usage read. The returned generation tags this slot's identity epoch so a
// concurrent forgetExcept reconciliation cannot be overwritten by an in-flight completion.
func (g *quotaProviderGate) readOptions(authIndex string, file management.AuthFile, prior *quota.NormalizedQuota, nowMS int64) (quota.ReadOptions, uint64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	identity := credentialIdentityOf(file)
	reads, ok := g.supplementary[authIndex]
	switch {
	case !ok:
		reads = quotaSupplementaryReads{
			identity:   identity,
			generation: g.nextGenLocked(),
		}
		g.supplementary[authIndex] = reads
	case !reads.identity.matches(identity):
		reads = quotaSupplementaryReads{
			identity:         identity,
			generation:       g.nextGenLocked(),
			priorOwnedFromMS: math.MaxInt64,
		}
		g.supplementary[authIndex] = reads
	default:
		merged := reads.identity.merge(identity)
		if merged != reads.identity {
			reads.identity = merged
			g.supplementary[authIndex] = reads
		}
	}
	var profilePlan *quota.QuotaPlan
	if reads.profileAtMS > 0 {
		profilePlan = quota.CloneClaudeProfilePlan(reads.profilePlan)
	}
	isProfileFresh := profilePlan != nil && nowMS-reads.profileAtMS < QUOTA_CLAUDE_PROFILE_MAX_AGE.Milliseconds()
	isResetGrantsSuccessFresh := reads.resetGrantsAtMS > 0 && nowMS-reads.resetGrantsAtMS < QUOTA_CLAUDE_RESET_GRANTS_MAX_AGE.Milliseconds()
	isResetGrantsFailureFresh := reads.resetGrantsFailedAtMS > 0 && nowMS-reads.resetGrantsFailedAtMS < QUOTA_CLAUDE_RESET_GRANTS_FAILURE_COOLDOWN.Milliseconds()
	isResetGrantsFresh := isResetGrantsSuccessFresh || isResetGrantsFailureFresh

	var resetGrants *quota.ClaudeResetGrantsState
	switch {
	case reads.resetGrantsAtMS > 0:
		resetGrants = &quota.ClaudeResetGrantsState{
			Grants:   quota.CloneClaudeResetGrants(reads.resetGrants),
			Observed: true,
			Error:    reads.resetGrantsError,
		}
	case isResetGrantsFailureFresh:
		state := &quota.ClaudeResetGrantsState{Error: reads.resetGrantsError}
		if prior != nil && prior.ResetGrantsObserved {
			state.Grants = quota.CloneClaudeResetGrants(prior.ResetGrants)
			state.Observed = true
		} else if reads.resetGrantsObserved {
			state.Grants = quota.CloneClaudeResetGrants(reads.resetGrants)
			state.Observed = true
		}
		resetGrants = state
	}
	suppressPriorProfile := reads.priorOwnedFromMS > 0 && (prior == nil || prior.ObservedAtMS < reads.priorOwnedFromMS)
	return quota.ReadOptions{
		IsClaudeProfileFresh:       isProfileFresh,
		ClaudeProfilePlan:          profilePlan,
		SuppressPriorClaudeProfile: suppressPriorProfile,
		IsClaudeResetGrantsFresh:   isResetGrantsFresh,
		ClaudeResetGrants:          resetGrants,
	}, reads.generation
}

// completeRead publishes a read's pacing outcome and supplementary observations atomically under
// one lock so a concurrent deferred reader cannot observe a provider pause without also seeing
// the live profile plan observed before the refusal. A refused read pauses the provider and
// backs the credential off; a usable one ends the credential's backoff. A live profile
// observation is recorded whenever /api/oauth/profile succeeded—even if the subsequent usage
// read failed or was rate-limited—while failed or malformed profile reads remain retryable.
// Suppression of stale SQLite prior snapshots converges to the replacement's first usable usage
// read, and completions whose generation was superseded by a credential removal or replacement
// are discarded. Reset grants are updated only on usable readings.
func (g *quotaProviderGate) completeRead(authIndex string, file management.AuthFile, expectedGen uint64, options quota.ReadOptions, reading *quota.NormalizedQuota, nowMS int64) {
	if reading == nil {
		return
	}
	isUsable, _ := quota.ReadOutcome(reading, nil)
	var observedProfilePlan *quota.QuotaPlan
	if !options.IsClaudeProfileFresh && reading.ClaudeProfileObserved {
		observedProfilePlan = quota.CloneClaudeProfilePlan(reading.Plan)
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	if reading.RateLimit != nil {
		retryAfterMS := reading.RateLimit.RetryAfter.Milliseconds()
		g.pausedUntilMS = max(g.pausedUntilMS, nowMS+max(retryAfterMS, QUOTA_RATE_LIMIT_PROVIDER_PAUSE.Milliseconds()))
		backoff := g.backoffs[authIndex]
		backoff.consecutive++
		backoff.untilMS = nowMS + max(retryAfterMS, quotaRateLimitBackoff(backoff.consecutive).Milliseconds())
		g.backoffs[authIndex] = backoff
	} else if isUsable {
		delete(g.backoffs, authIndex)
	}

	if !isUsable && observedProfilePlan == nil {
		return
	}
	identity := credentialIdentityOf(file)
	reads, ok := g.supplementary[authIndex]
	if !ok || reads.generation != expectedGen || !reads.identity.matches(identity) {
		return
	}
	reads.identity = reads.identity.merge(identity)
	if observedProfilePlan != nil {
		reads.profileAtMS = nowMS
		reads.profilePlan = observedProfilePlan
	}
	if isUsable {
		if reads.priorOwnedFromMS == math.MaxInt64 {
			if reading.ObservedAtMS > 0 {
				reads.priorOwnedFromMS = reading.ObservedAtMS
			} else {
				reads.priorOwnedFromMS = nowMS
			}
		}
		if !options.IsClaudeResetGrantsFresh {
			if reading.ResetGrantsError != "" {
				reads.resetGrantsFailedAtMS = nowMS
				reads.resetGrantsError = reading.ResetGrantsError
				if reads.resetGrantsAtMS == 0 && reading.ResetGrantsObserved {
					reads.resetGrants = quota.CloneClaudeResetGrants(reading.ResetGrants)
					reads.resetGrantsObserved = true
				}
			} else if reading.ResetGrantsObserved {
				reads.resetGrantsAtMS = nowMS
				reads.resetGrants = quota.CloneClaudeResetGrants(reading.ResetGrants)
				reads.resetGrantsObserved = true
				reads.resetGrantsFailedAtMS = 0
				reads.resetGrantsError = ""
			}
		}
	}
	g.supplementary[authIndex] = reads
}

func (g *quotaProviderGate) resetGrantsError(authIndex string) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.supplementary[authIndex].resetGrantsError
}

func (g *quotaProviderGate) resetGrantsErrorForFile(file management.AuthFile) string {
	authIndex := strings.TrimSpace(file.AuthIndex)
	if authIndex == "" {
		return ""
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	reads, ok := g.supplementary[authIndex]
	if !ok || !reads.identity.matches(credentialIdentityOf(file)) {
		return ""
	}
	return reads.resetGrantsError
}

// quotaRateLimitBackoff is the wait after the given number of consecutive 429s.
func quotaRateLimitBackoff(consecutive int) time.Duration {
	backoff := QUOTA_RATE_LIMIT_BACKOFF_BASE
	for range consecutive - 1 {
		if backoff >= QUOTA_RATE_LIMIT_BACKOFF_MAX {
			break
		}
		backoff *= 2
	}
	return min(backoff, QUOTA_RATE_LIMIT_BACKOFF_MAX)
}

// forgetExcept drops backoffs of credentials CPA no longer lists.
func (g *quotaProviderGate) forgetExcept(current map[string]management.AuthFile) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for authIndex := range g.backoffs {
		if _, ok := current[authIndex]; !ok {
			delete(g.backoffs, authIndex)
		}
	}
	for authIndex, reads := range g.supplementary {
		file, ok := current[authIndex]
		if !ok {
			delete(g.supplementary, authIndex)
			continue
		}
		identity := credentialIdentityOf(file)
		if !reads.identity.matches(identity) {
			g.supplementary[authIndex] = quotaSupplementaryReads{
				identity:         identity,
				generation:       g.nextGenLocked(),
				priorOwnedFromMS: math.MaxInt64,
			}
		}
	}
}

func deferredReadingWithGateState(svc *quota.Service, file management.AuthFile, prior *quota.NormalizedQuota, untilMS int64, profilePlan *quota.QuotaPlan, suppressPrior bool) *quota.NormalizedQuota {
	effectivePrior := prior
	if suppressPrior {
		effectivePrior = nil
	}
	deferred := svc.DeferredReading(file, effectivePrior, time.UnixMilli(untilMS))
	if profilePlan != nil {
		deferred.Plan = quota.ApplyClaudeProfileIdentity(deferred.Plan, profilePlan)
	}
	return deferred
}

// readThroughGate runs read under file's provider gate. While the provider is paused it sends
// nothing and answers with the previous reading marked stale (with the gate's cached profile
// plan applied when available), so a manual click inside a Retry-After cannot spend the request
// the provider asked us to hold.
//
// An automatic read also waits out the credential's own backoff. A warmup probe, a pending
// activation confirmation and the background loop are all questions nobody is waiting on, and
// repeating one during a backoff only deepens the limit it is trying to observe.
func (h *Handler) readThroughGate(ctx context.Context, svc *quota.Service, file management.AuthFile, prior *quota.NormalizedQuota, isAutomatic bool, read func(quota.ReadOptions) (*quota.NormalizedQuota, error)) (*quota.NormalizedQuota, error) {
	gate := h.quotaReadGates.forFile(file)
	if gate == nil {
		return read(quota.ReadOptions{})
	}
	authIndex := strings.TrimSpace(file.AuthIndex)
	if untilMS, profilePlan, suppressPrior := gate.deferredState(authIndex, file, prior, h.now().UnixMilli(), false); untilMS > 0 {
		return deferredReadingWithGateState(svc, file, prior, untilMS, profilePlan, suppressPrior), nil
	}
	release, err := gate.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	// The read that held the slot may have been the one refused.
	if untilMS, profilePlan, suppressPrior := gate.deferredState(authIndex, file, prior, h.now().UnixMilli(), isAutomatic); untilMS > 0 {
		return deferredReadingWithGateState(svc, file, prior, untilMS, profilePlan, suppressPrior), nil
	}
	options, generation := gate.readOptions(authIndex, file, prior, h.now().UnixMilli())
	reading, err := read(options)
	if err == nil {
		nowMS := h.now().UnixMilli()
		gate.completeRead(authIndex, file, generation, options, reading, nowMS)
	}
	return reading, err
}

// holdsCallerSlot reports whether a batch read of file takes one of the caller's shared slots.
// A gated provider is already bounded by its gate; holding a shared slot while waiting for it
// would leave every other provider in the batch queued behind Claude.
func (h *Handler) holdsCallerSlot(file management.AuthFile) bool {
	return h.quotaReadGates.forFile(file) == nil
}
