package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/crypto"
	"github.com/oh-my-cpa/oh-my-cpa/internal/domain"
	"github.com/oh-my-cpa/oh-my-cpa/internal/quota"
)

// claudeRateLimitFixture is a gateway with four Claude credentials and two Codex ones whose
// Anthropic upstream can be switched to answer every read with 429.
type claudeRateLimitFixture struct {
	mu                  sync.Mutex
	claudeRequests      map[string]int
	claudeURLs          map[string]int
	codexReads          map[string]int
	isRateLimited       bool
	isGrantsRefused     bool
	retryAfterSecond    int
	profileResponseBody string
	usageResponseBody   string
	grantsResponseBody  string
	onGrantsRequest     func()
}

func (f *claudeRateLimitFixture) setRateLimited(isRateLimited bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.isRateLimited = isRateLimited
}

func (f *claudeRateLimitFixture) totalClaudeRequests() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	total := 0
	for _, count := range f.claudeRequests {
		total += count
	}
	return total
}

func (f *claudeRateLimitFixture) requestsOf(authIndex string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.claudeRequests[authIndex]
}

func newClaudeRateLimitHandler(t *testing.T, fixture *claudeRateLimitFixture) *Handler {
	t.Helper()
	const managementKey = "management-secret"
	resetsAt := time.Now().Add(4 * time.Hour).UTC().Format(time.RFC3339)
	cpaServer := newFakeCPA(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Header.Get("Authorization") != "Bearer "+managementKey {
			writer.WriteHeader(http.StatusUnauthorized)
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/v8/management/credentials":
			_, _ = writer.Write([]byte(`{"files": [
				{"id": "c1", "name": "claude-1.json", "auth_index": "claude-1", "type": "claude", "provider": "claude", "organization_type": "claude_pro"},
				{"id": "c2", "name": "claude-2.json", "auth_index": "claude-2", "type": "claude", "provider": "claude"},
				{"id": "c3", "name": "claude-3.json", "auth_index": "claude-3", "type": "claude", "provider": "claude"},
				{"id": "c4", "name": "claude-4.json", "auth_index": "claude-4", "type": "claude", "provider": "claude"},
				{"id": "x1", "name": "codex-1.json", "auth_index": "codex-1", "type": "codex", "provider": "codex"},
				{"id": "x2", "name": "codex-2.json", "auth_index": "codex-2", "type": "codex", "provider": "codex"}
			]}`))
		case "/v8/management/requests/api-call":
			var payload struct {
				AuthIndex string `json:"auth_index"`
				URL       string `json:"url"`
			}
			_ = json.NewDecoder(request.Body).Decode(&payload)
			switch {
			case strings.HasPrefix(payload.URL, quota.ClaudeUsageURL) || payload.URL == quota.ClaudeProfileURL:
				fixture.mu.Lock()
				fixture.claudeRequests[payload.AuthIndex]++
				if fixture.claudeURLs != nil {
					fixture.claudeURLs[payload.URL]++
				}
				isRateLimited, retryAfter := fixture.isRateLimited, fixture.retryAfterSecond
				isRateLimited = isRateLimited || (fixture.isGrantsRefused && strings.Contains(payload.URL, "cedar_ember"))
				profileBody := fixture.profileResponseBody
				usageBody := fixture.usageResponseBody
				grantsBody := fixture.grantsResponseBody
				onGrantsRequest := fixture.onGrantsRequest
				fixture.mu.Unlock()
				if strings.Contains(payload.URL, "cedar_ember") && onGrantsRequest != nil {
					onGrantsRequest()
				}
				switch {
				case isRateLimited:
					_, _ = fmt.Fprintf(writer, `{"status_code": 429, "header": {"retry-after": ["%d"]}, "body": {"type": "error", "error": {"type": "rate_limit_error", "message": "Rate limited"}}}`, retryAfter)
				case payload.URL == quota.ClaudeProfileURL:
					if profileBody == "" {
						profileBody = `{"status_code": 200, "body": {"account": {"has_claude_max": true}}}`
					}
					_, _ = writer.Write([]byte(profileBody))
				case strings.Contains(payload.URL, "cedar_ember"):
					if grantsBody == "" {
						grantsBody = `{"status_code": 200, "body": {"cedar_ember": {"eligible": true, "grants": [{"id": "grant-1", "resets_total": 2, "resets_left": 1, "clears": ["five_hour"]}]}}}`
					}
					_, _ = writer.Write([]byte(grantsBody))
				default:
					if usageBody != "" {
						_, _ = writer.Write([]byte(usageBody))
					} else {
						_, _ = fmt.Fprintf(writer, `{"status_code": 200, "body": {"five_hour": {"utilization": 10, "resets_at": %q}}}`, resetsAt)
					}
				}
			case strings.Contains(payload.URL, "backend-api/wham/usage"):
				fixture.mu.Lock()
				fixture.codexReads[payload.AuthIndex]++
				fixture.mu.Unlock()
				_, _ = writer.Write([]byte(`{"status_code": 200, "body": {
					"plan_type": "pro",
					"rate_limit": {"primary_window": {"used_percent": 3, "limit_window_seconds": 18000, "reset_after_seconds": 18000}}
				}}`))
			default:
				_, _ = writer.Write([]byte(`{"status_code": 404, "body": {}}`))
			}
		default:
			writer.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(cpaServer.Close)

	handler := testHandler(t, "")
	cipher, err := crypto.New("01234567890123456789012345678901")
	if err != nil {
		t.Fatal(err)
	}
	ciphertext, nonce, err := cipher.Encrypt([]byte(managementKey))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := handler.repo.UpsertInstance(context.Background(), domain.CPAInstance{
		ID: "default", Name: "Default", BaseURL: cpaServer.URL,
		UsageAddr:               strings.TrimPrefix(cpaServer.URL, "http://"),
		ManagementKeyCiphertext: ciphertext, ManagementKeyNonce: nonce,
		CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	return handler
}

var claudeRateLimitCredentials = []string{"claude-1", "claude-2", "claude-3", "claude-4"}

// readQuotaRefreshStream reads a batch refresh's event stream: one `quota` frame per reading, then
// `done` with the count. A stream without `done` fails the test, since the console treats it as cut.
func readQuotaRefreshStream(t *testing.T, body io.Reader) ([]quota.NormalizedQuota, int) {
	t.Helper()
	var quotas []quota.NormalizedQuota
	total := -1
	for _, frame := range strings.Split(strings.TrimSpace(readAll(t, body)), "\n\n") {
		event, data, _ := strings.Cut(frame, "\n")
		data = strings.TrimPrefix(data, "data: ")
		switch event {
		case "event: quota":
			var reading quota.NormalizedQuota
			if err := json.Unmarshal([]byte(data), &reading); err != nil {
				t.Fatalf("quota frame %q: %v", data, err)
			}
			quotas = append(quotas, reading)
		case "event: done":
			var done struct {
				Total int `json:"total"`
			}
			if err := json.Unmarshal([]byte(data), &done); err != nil {
				t.Fatalf("done frame %q: %v", data, err)
			}
			total = done.Total
		default:
			t.Fatalf("unexpected frame %q", frame)
		}
	}
	if total < 0 {
		t.Fatal("batch refresh stream ended without its done frame")
	}
	return quotas, total
}

func readAll(t *testing.T, body io.Reader) string {
	t.Helper()
	raw, err := io.ReadAll(body)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestQuotaAutoRefreshPacesClaudeAfterRateLimits(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fixture := &claudeRateLimitFixture{claudeRequests: map[string]int{}, codexReads: map[string]int{}, isRateLimited: true, retryAfterSecond: 180}
	handler := newClaudeRateLimitHandler(t, fixture)
	base := time.Now()
	var clockMu sync.Mutex
	offset := time.Duration(0)
	handler.nowFn = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return base.Add(offset)
	}
	advanceTo := func(next time.Duration) {
		clockMu.Lock()
		offset = next
		clockMu.Unlock()
	}

	// Every credential's five-hour window reset two minutes ago, so all six are due at once:
	// the burst that drew a 429 for every Claude credential in production.
	observedAtMS := base.UnixMilli() - 5*time.Hour.Milliseconds()
	for _, authIndex := range append(append([]string(nil), claudeRateLimitCredentials...), "codex-1", "codex-2") {
		provider := strings.SplitN(authIndex, "-", 2)[0]
		saveAutoRefreshSnapshot(t, handler, authIndex, provider, observedAtMS, base.UnixMilli()-2*time.Minute.Milliseconds())
	}
	setAutoRefreshPolicy(t, handler, `{"interval_minutes":0,"refresh_on_reset":true}`)

	round, err := handler.runQuotaAutoRefreshRound(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// One Claude read is sent and refused at its first request; the other three wait for the
	// pause instead of drawing three more 429s, and Codex is read as before.
	if got := fixture.totalClaudeRequests(); got != 1 {
		t.Fatalf("Claude upstream requests = %d, want 1 (refused profile read, no usage read, no others)", got)
	}
	if round.Due != 6 || round.Refreshed != 2 || round.Failed != 1 || round.Deferred != 3 {
		t.Fatalf("first round = %+v, want 6 due, 2 Codex refreshed, 1 refused, 3 deferred", round)
	}
	refused := ""
	for _, authIndex := range claudeRateLimitCredentials {
		if fixture.requestsOf(authIndex) == 1 {
			refused = authIndex
		}
	}
	snapshots, err := handler.repo.GetLatestQuotaSnapshots(ctx, claudeRateLimitCredentials)
	if err != nil {
		t.Fatal(err)
	}
	for _, authIndex := range claudeRateLimitCredentials {
		if snapshots[authIndex].ObservedAtMS != observedAtMS {
			t.Fatalf("%s lost its last good reading: %+v", authIndex, snapshots[authIndex])
		}
	}

	// The Retry-After (180s) outlasts the two-minute floor, and nothing is due until it passes.
	fixture.setRateLimited(false)
	for _, at := range []time.Duration{0, 121 * time.Second} {
		advanceTo(at)
		if round, err := handler.runQuotaAutoRefreshRound(ctx); err != nil || round.Due != 0 {
			t.Fatalf("round at +%s = %+v err=%v, want nothing due inside Retry-After", at, round, err)
		}
	}
	if got := fixture.totalClaudeRequests(); got != 1 {
		t.Fatalf("Claude upstream requests inside Retry-After = %d, want 1", got)
	}

	// After it, the three deferred reads go out; the refused credential is still
	// inside its own backoff.
	advanceTo(181 * time.Second)
	round, err = handler.runQuotaAutoRefreshRound(ctx)
	if err != nil || round.Due != 3 || round.Refreshed != 3 {
		t.Fatalf("round after Retry-After = %+v err=%v, want the 3 deferred credentials read", round, err)
	}
	if fixture.requestsOf(refused) != 1 {
		t.Fatalf("%s was read again inside its backoff", refused)
	}

	// Past its backoff and the reset retry's own backoff, the refused credential recovers.
	advanceTo(11 * time.Minute)
	round, err = handler.runQuotaAutoRefreshRound(ctx)
	if err != nil || round.Due != 1 || round.Refreshed != 1 {
		t.Fatalf("recovery round = %+v err=%v, want %s read once", round, err, refused)
	}
	snapshots, err = handler.repo.GetLatestQuotaSnapshots(ctx, []string{refused})
	if err != nil {
		t.Fatal(err)
	}
	if snapshots[refused].ObservedAtMS == observedAtMS {
		t.Fatalf("%s recovered but kept the old reading", refused)
	}
	if at := handler.quotaReadGates.claudeGate().scheduledReadAt(refused); at > handler.now().UnixMilli() {
		t.Fatalf("%s still backed off after a successful read", refused)
	}
}

func TestQuotaBatchRefreshHonorsClaudeRateLimit(t *testing.T) {
	t.Parallel()
	fixture := &claudeRateLimitFixture{claudeRequests: map[string]int{}, claudeURLs: map[string]int{}, codexReads: map[string]int{}, isRateLimited: true, retryAfterSecond: 30}
	handler := newClaudeRateLimitHandler(t, fixture)
	nowMS := time.Now().UnixMilli()
	var clock atomic.Int64
	clock.Store(nowMS)
	handler.nowFn = func() time.Time { return time.UnixMilli(clock.Load()) }
	for _, authIndex := range claudeRateLimitCredentials {
		saveAutoRefreshSnapshot(t, handler, authIndex, "claude", nowMS-time.Hour.Milliseconds(), nowMS+time.Hour.Milliseconds())
	}

	// The console asks for the event stream; this batch is read through it.
	refresh := func() []quota.NormalizedQuota {
		t.Helper()
		body := `{"auth_indexes":["claude-1","claude-2","claude-3","claude-4","codex-1","codex-2"]}`
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodPost, "/api/v1/management/quota/refresh", bytes.NewBufferString(body))
		request.Header.Set("Accept", "text/event-stream")
		handler.refreshCredentialQuota(recorder, request)
		if recorder.Code != http.StatusOK || !strings.HasPrefix(recorder.Header().Get("Content-Type"), "text/event-stream") {
			t.Fatalf("batch refresh status = %d type = %q: %s", recorder.Code, recorder.Header().Get("Content-Type"), recorder.Body.String())
		}
		quotas, total := readQuotaRefreshStream(t, recorder.Body)
		if total != len(quotas) {
			t.Fatalf("done total = %d, streamed %d readings", total, len(quotas))
		}
		return quotas
	}

	for attempt := range 2 {
		quotas := refresh()
		// The first click sends one Claude request; the second falls inside the Retry-After and
		// sends none. Codex is read on both.
		if got := fixture.totalClaudeRequests(); got != 1 {
			t.Fatalf("click %d: Claude upstream requests = %d, want 1", attempt+1, got)
		}
		if len(quotas) != 6 {
			t.Fatalf("click %d: %d quotas in the response, want 6", attempt+1, len(quotas))
		}
		for _, q := range quotas {
			if q.AuthIndex == "claude-1" && (q.Plan == nil || q.Plan.PlanType != "pro") {
				t.Fatalf("click %d: Claude plan = %+v, want CPA Pro hint", attempt+1, q.Plan)
			}
			if q.Provider == "claude" && (q.Status != "stale" || len(q.Windows) != 1 || !strings.Contains(q.Error, "429")) {
				t.Fatalf("click %d: %s = status %q windows %d error %q, want the last reading marked stale with the 429", attempt+1, q.AuthIndex, q.Status, len(q.Windows), q.Error)
			}
		}
	}
	fixture.mu.Lock()
	codex1, codex2 := fixture.codexReads["codex-1"], fixture.codexReads["codex-2"]
	fixture.mu.Unlock()
	if codex1 != 2 || codex2 != 2 {
		t.Fatalf("Codex reads = %d/%d, want each credential read on both clicks", codex1, codex2)
	}

	// The CPA hint must not be cached as a profile observation. Every Claude
	// credential retries its profile once the pause ends.
	clock.Add((QUOTA_RATE_LIMIT_PROVIDER_PAUSE + time.Second).Milliseconds())
	fixture.setRateLimited(false)
	refresh()
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	if got := fixture.claudeURLs[quota.ClaudeProfileURL]; got != 1+len(claudeRateLimitCredentials) {
		t.Fatalf("Claude profile calls after recovery = %d, want the refused call and one retry per credential", got)
	}
}

func TestQuotaRateLimitBackoffDoublesToItsCap(t *testing.T) {
	t.Parallel()
	for consecutive, want := range map[int]time.Duration{
		1: 5 * time.Minute, 2: 10 * time.Minute, 3: 20 * time.Minute, 4: 30 * time.Minute, 12: 30 * time.Minute,
	} {
		if got := quotaRateLimitBackoff(consecutive); got != want {
			t.Errorf("backoff after %d consecutive 429s = %s, want %s", consecutive, got, want)
		}
	}
}

func TestClaudeQuotaRereadSendsOnlyTheUsageRequest(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fixture := &claudeRateLimitFixture{claudeRequests: map[string]int{}, claudeURLs: map[string]int{}, codexReads: map[string]int{}}
	handler := newClaudeRateLimitHandler(t, fixture)
	instance, err := handler.repo.GetInstance(ctx, defaultInstanceID())
	if err != nil {
		t.Fatal(err)
	}
	client, err := handler.clientForInstance(ctx, instance)
	if err != nil {
		t.Fatal(err)
	}
	file := management.AuthFile{AuthIndex: "claude-1", Name: "claude-1.json", Type: "claude", Provider: "claude"}
	read := func() *quota.NormalizedQuota {
		t.Helper()
		reading, err := handler.refreshQuotaReading(ctx, handler.newQuotaService(client), file, handler.loadPriorNormalizedQuota(ctx, "claude-1"))
		if err != nil {
			t.Fatal(err)
		}
		if err := handler.persistNormalizedQuotaSnapshot(ctx, reading); err != nil {
			t.Fatal(err)
		}
		return reading
	}

	first := read()
	second := read()
	fixture.mu.Lock()
	urls := fixture.claudeURLs
	fixture.mu.Unlock()
	grantsURL := quota.ClaudeUsageURL + "?cedar_ember=1&skip_spend=1"
	if urls[quota.ClaudeProfileURL] != 1 || urls[grantsURL] != 1 || urls[quota.ClaudeUsageURL] != 2 {
		t.Fatalf("Claude requests by URL = %v, want profile and grants once and usage on both reads", urls)
	}
	if second.Plan == nil || second.Plan.PlanType != first.Plan.PlanType || len(second.ResetGrants) != 1 {
		t.Fatalf("second read plan %+v grants %+v, want the first read's plan and grants carried", second.Plan, second.ResetGrants)
	}

	// Past the grants' age the grants are listed again; the plan is still recent.
	handler.nowFn = func() time.Time { return time.Now().Add(QUOTA_CLAUDE_RESET_GRANTS_MAX_AGE + time.Minute) }
	read()
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	if urls[quota.ClaudeProfileURL] != 1 || urls[grantsURL] != 2 || urls[quota.ClaudeUsageURL] != 3 {
		t.Fatalf("Claude requests by URL after an hour = %v, want the grants listed again and the profile not", urls)
	}
}

// The grants endpoint refuses more readily than usage. A refused listing is display-only: it must
// not pause the other credentials' reads, nor be retried on every read of its own credential.
func TestClaudeRefusedGrantsListingNeitherPausesNorRepeats(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fixture := &claudeRateLimitFixture{claudeRequests: map[string]int{}, claudeURLs: map[string]int{}, codexReads: map[string]int{}, isGrantsRefused: true, retryAfterSecond: 60}
	handler := newClaudeRateLimitHandler(t, fixture)
	instance, err := handler.repo.GetInstance(ctx, defaultInstanceID())
	if err != nil {
		t.Fatal(err)
	}
	client, err := handler.clientForInstance(ctx, instance)
	if err != nil {
		t.Fatal(err)
	}
	read := func(authIndex string) *quota.NormalizedQuota {
		t.Helper()
		file := management.AuthFile{AuthIndex: authIndex, Name: authIndex + ".json", Type: "claude", Provider: "claude"}
		reading, err := handler.refreshQuotaReading(ctx, handler.newQuotaService(client), file, handler.loadPriorNormalizedQuota(ctx, authIndex))
		if err != nil {
			t.Fatal(err)
		}
		if err := handler.persistNormalizedQuotaSnapshot(ctx, reading); err != nil {
			t.Fatal(err)
		}
		return reading
	}

	for _, authIndex := range []string{"claude-1", "claude-2", "claude-1"} {
		if reading := read(authIndex); reading.IsDeferred || reading.Status != "healthy" {
			t.Fatalf("%s read = status %q deferred %v error %q, want a healthy reading", authIndex, reading.Status, reading.IsDeferred, reading.Error)
		}
	}
	fixture.mu.Lock()
	grantsCalls := fixture.claudeURLs[quota.ClaudeUsageURL+"?cedar_ember=1&skip_spend=1"]
	fixture.mu.Unlock()
	if grantsCalls != 2 {
		t.Fatalf("grants listed %d times, want once per credential", grantsCalls)
	}

	// Overview projects the transient grants error while the failure cooldown holds.
	overview, err := handler.buildQuotaOverview(ctx, client)
	if err != nil {
		t.Fatal(err)
	}
	foundError := false
	for _, item := range overview.Quotas {
		if item.AuthIndex == "claude-1" {
			foundError = item.ResetGrantsError == quota.ClaudeResetGrantsErrorRateLimited
			if item.ResetGrantsObserved {
				t.Fatalf("claude-1 ResetGrantsObserved = true after failed initial grants read, want false")
			}
		}
	}
	if !foundError {
		t.Fatalf("overview did not project reset_grants_error=%q for claude-1", quota.ClaudeResetGrantsErrorRateLimited)
	}

	// Past the short failure cooldown (well before the 1-hour success TTL), the next refresh
	// retries grants, recovers them, and clears reset_grants_error.
	fixture.mu.Lock()
	fixture.isGrantsRefused = false
	fixture.mu.Unlock()
	handler.nowFn = func() time.Time { return time.Now().Add(QUOTA_CLAUDE_RESET_GRANTS_FAILURE_COOLDOWN + time.Second) }
	recovered := read("claude-1")
	if recovered.ResetGrantsError != "" || !recovered.ResetGrantsObserved || len(recovered.ResetGrants) != 1 {
		t.Fatalf("recovered claude-1 = observed:%v grants:%+v err:%q, want observed 1 grant and empty error", recovered.ResetGrantsObserved, recovered.ResetGrants, recovered.ResetGrantsError)
	}
	// A refresh carrying a stale prior.ResetGrantsError inside the fresh window still reflects
	// the gate's cleared error state once it enters the provider slot.
	stalePrior := handler.loadPriorNormalizedQuota(ctx, "claude-1")
	stalePrior.ResetGrantsError = quota.ClaudeResetGrantsErrorRateLimited
	rechecked, err := handler.refreshQuotaReading(ctx, handler.newQuotaService(client), management.AuthFile{AuthIndex: "claude-1", Name: "claude-1.json", Type: "claude", Provider: "claude"}, stalePrior)
	if err != nil {
		t.Fatal(err)
	}
	if rechecked.ResetGrantsError != "" {
		t.Fatalf("fresh-window refresh carried stale ResetGrantsError=%q, want empty from gate", rechecked.ResetGrantsError)
	}

	// Persisting a confirmed empty grants read retains ResetGrantsObserved across snapshot restore.
	if err := handler.persistNormalizedQuotaSnapshot(ctx, &quota.NormalizedQuota{
		AuthIndex:           "claude-2",
		Provider:            "claude",
		Status:              "healthy",
		ObservedAtMS:        handler.now().UnixMilli(),
		Windows:             recovered.Windows,
		ResetGrants:         []quota.ClaudeResetGrant{},
		ResetGrantsObserved: true,
	}); err != nil {
		t.Fatal(err)
	}
	restoredEmpty := handler.loadPriorNormalizedQuota(ctx, "claude-2")
	if restoredEmpty == nil || !restoredEmpty.ResetGrantsObserved || len(restoredEmpty.ResetGrants) != 0 {
		t.Fatalf("restored empty grants snapshot = %+v, want ResetGrantsObserved=true with 0 grants", restoredEmpty)
	}

	overviewAfter, err := handler.buildQuotaOverview(ctx, client)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range overviewAfter.Quotas {
		if item.AuthIndex == "claude-1" && (item.ResetGrantsError != "" || !item.ResetGrantsObserved) {
			t.Fatalf("overview after recovery = observed:%v err:%q, want observed=true and empty error", item.ResetGrantsObserved, item.ResetGrantsError)
		}
	}
}

func TestClaudeQueuedRefreshPreservesNewestResetGrants(t *testing.T) {
	t.Parallel()
	const authIndex = "claude-1"
	grantsURL := quota.ClaudeUsageURL + "?cedar_ember=1&skip_spend=1"
	file := management.AuthFile{AuthIndex: authIndex, Name: "claude-1.json", Type: "claude", Provider: "claude"}

	seedOldGrant := func(t *testing.T, handler *Handler, observedAtMS int64) {
		t.Helper()
		rem := 90.0
		resetAtMS := observedAtMS + 4*time.Hour.Milliseconds()
		if err := handler.persistNormalizedQuotaSnapshot(context.Background(), &quota.NormalizedQuota{
			AuthIndex:    authIndex,
			Provider:     "claude",
			Status:       "healthy",
			ObservedAtMS: observedAtMS,
			Plan:         &quota.QuotaPlan{PlanType: "max", Tier: "max"},
			Windows: []quota.QuotaWindow{{
				ID:               "five_hour",
				RemainingPercent: &rem,
				ResetAtMS:        &resetAtMS,
			}},
			ResetGrants: []quota.ClaudeResetGrant{{
				ID:          "old-grant",
				ResetsTotal: 2,
				ResetsLeft:  1,
				Clears:      []string{"five_hour"},
			}},
			ResetGrantsObserved: true,
		}); err != nil {
			t.Fatal(err)
		}
	}

	setup := func(t *testing.T, fixture *claudeRateLimitFixture) (*Handler, *management.Client, *time.Time, *sync.Mutex) {
		t.Helper()
		handler := newClaudeRateLimitHandler(t, fixture)
		var clockMu sync.Mutex
		now := time.Now().UTC().Truncate(time.Second)
		handler.nowFn = func() time.Time {
			clockMu.Lock()
			defer clockMu.Unlock()
			return now
		}
		seedOldGrant(t, handler, now.Add(-10*time.Minute).UnixMilli())
		instance, err := handler.repo.GetInstance(context.Background(), defaultInstanceID())
		if err != nil {
			t.Fatal(err)
		}
		client, err := handler.clientForInstance(context.Background(), instance)
		if err != nil {
			t.Fatal(err)
		}
		return handler, client, &now, &clockMu
	}

	t.Run("replaces old grant with new grant across queued refresh", func(t *testing.T) {
		ctx := context.Background()
		fixture := &claudeRateLimitFixture{claudeRequests: map[string]int{}, claudeURLs: map[string]int{}, codexReads: map[string]int{}}
		handler, client, now, clockMu := setup(t, fixture)

		priorFirst := handler.loadPriorNormalizedQuota(ctx, authIndex)
		priorQueued := handler.loadPriorNormalizedQuota(ctx, authIndex)

		first, err := handler.refreshQuotaReading(ctx, handler.newQuotaService(client), file, priorFirst)
		if err != nil {
			t.Fatal(err)
		}
		if err := handler.persistNormalizedQuotaSnapshot(ctx, first); err != nil {
			t.Fatal(err)
		}
		if len(first.ResetGrants) != 1 || first.ResetGrants[0].ID != "grant-1" || !first.ResetGrantsObserved || first.ResetGrantsError != "" {
			t.Fatalf("first read grants = %+v observed=%v err=%q, want grant-1", first.ResetGrants, first.ResetGrantsObserved, first.ResetGrantsError)
		}

		clockMu.Lock()
		*now = now.Add(time.Second)
		clockMu.Unlock()

		queued, err := handler.refreshQuotaReading(ctx, handler.newQuotaService(client), file, priorQueued)
		if err != nil {
			t.Fatal(err)
		}
		if err := handler.persistNormalizedQuotaSnapshot(ctx, queued); err != nil {
			t.Fatal(err)
		}
		if len(queued.ResetGrants) != 1 || queued.ResetGrants[0].ID != "grant-1" || !queued.ResetGrantsObserved || queued.ResetGrantsError != "" {
			t.Fatalf("queued read grants = %+v observed=%v err=%q, want grant-1", queued.ResetGrants, queued.ResetGrantsObserved, queued.ResetGrantsError)
		}

		persisted := handler.loadPriorNormalizedQuota(ctx, authIndex)
		if persisted == nil || len(persisted.ResetGrants) != 1 || persisted.ResetGrants[0].ID != "grant-1" || !persisted.ResetGrantsObserved || persisted.ObservedAtMS != queued.ObservedAtMS {
			t.Fatalf("persisted latest snapshot = %+v, want grant-1 at observed_at_ms=%d", persisted, queued.ObservedAtMS)
		}
		fixture.mu.Lock()
		grantsCalls := fixture.claudeURLs[grantsURL]
		fixture.mu.Unlock()
		if grantsCalls != 1 {
			t.Fatalf("supplementary grant requests = %d, want 1", grantsCalls)
		}
	})

	for _, tc := range []struct {
		name         string
		responseBody string
	}{
		{
			name:         "preserves confirmed empty grants list over old nonempty grant",
			responseBody: `{"status_code": 200, "body": {"cedar_ember": {"eligible": true, "grants": []}}}`,
		},
		{
			name:         "preserves zero grants when cedar_ember is absent over old nonempty grant",
			responseBody: `{"status_code": 200, "body": {}}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			fixture := &claudeRateLimitFixture{
				claudeRequests:     map[string]int{},
				claudeURLs:         map[string]int{},
				codexReads:         map[string]int{},
				grantsResponseBody: tc.responseBody,
			}
			handler, client, now, clockMu := setup(t, fixture)

			priorFirst := handler.loadPriorNormalizedQuota(ctx, authIndex)
			priorQueued := handler.loadPriorNormalizedQuota(ctx, authIndex)

			first, err := handler.refreshQuotaReading(ctx, handler.newQuotaService(client), file, priorFirst)
			if err != nil {
				t.Fatal(err)
			}
			if err := handler.persistNormalizedQuotaSnapshot(ctx, first); err != nil {
				t.Fatal(err)
			}
			if len(first.ResetGrants) != 0 || !first.ResetGrantsObserved || first.ResetGrantsError != "" {
				t.Fatalf("first read grants = %+v observed=%v err=%q, want observed empty list", first.ResetGrants, first.ResetGrantsObserved, first.ResetGrantsError)
			}

			clockMu.Lock()
			*now = now.Add(time.Second)
			clockMu.Unlock()

			queued, err := handler.refreshQuotaReading(ctx, handler.newQuotaService(client), file, priorQueued)
			if err != nil {
				t.Fatal(err)
			}
			if err := handler.persistNormalizedQuotaSnapshot(ctx, queued); err != nil {
				t.Fatal(err)
			}
			if len(queued.ResetGrants) != 0 || !queued.ResetGrantsObserved || queued.ResetGrantsError != "" {
				t.Fatalf("queued read grants = %+v observed=%v err=%q, want observed empty list", queued.ResetGrants, queued.ResetGrantsObserved, queued.ResetGrantsError)
			}

			persisted := handler.loadPriorNormalizedQuota(ctx, authIndex)
			if persisted == nil || len(persisted.ResetGrants) != 0 || !persisted.ResetGrantsObserved {
				t.Fatalf("persisted latest snapshot = %+v, want observed empty grants list", persisted)
			}
			snapshots, err := handler.repo.GetLatestQuotaSnapshots(ctx, []string{authIndex})
			if err != nil {
				t.Fatal(err)
			}
			if snapshots[authIndex].ResetGrantsJSON != "[]" {
				t.Fatalf("persisted reset_grants_json = %q, want \"[]\"", snapshots[authIndex].ResetGrantsJSON)
			}
			fixture.mu.Lock()
			grantsCalls := fixture.claudeURLs[grantsURL]
			fixture.mu.Unlock()
			if grantsCalls != 1 {
				t.Fatalf("supplementary grant requests = %d, want 1", grantsCalls)
			}
		})
	}

	t.Run("supplemental failure retains last successful grants and exposes error", func(t *testing.T) {
		ctx := context.Background()
		fixture := &claudeRateLimitFixture{
			claudeRequests:   map[string]int{},
			claudeURLs:       map[string]int{},
			codexReads:       map[string]int{},
			isGrantsRefused:  true,
			retryAfterSecond: 60,
		}
		handler, client, now, clockMu := setup(t, fixture)

		priorInitial := handler.loadPriorNormalizedQuota(ctx, authIndex)
		priorQueued := handler.loadPriorNormalizedQuota(ctx, authIndex)

		// Initial failure before any in-gate success preserves persisted old-grant and exposes error.
		failed, err := handler.refreshQuotaReading(ctx, handler.newQuotaService(client), file, priorInitial)
		if err != nil {
			t.Fatal(err)
		}
		if err := handler.persistNormalizedQuotaSnapshot(ctx, failed); err != nil {
			t.Fatal(err)
		}
		if len(failed.ResetGrants) != 1 || failed.ResetGrants[0].ID != "old-grant" || !failed.ResetGrantsObserved || failed.ResetGrantsError != quota.ClaudeResetGrantsErrorRateLimited {
			t.Fatalf("failed read = grants:%+v observed:%v err:%q, want old-grant with rate_limited", failed.ResetGrants, failed.ResetGrantsObserved, failed.ResetGrantsError)
		}

		// A queued refresh inside the failure cooldown retains old-grant, exposes the error, and skips upstream.
		clockMu.Lock()
		*now = now.Add(time.Second)
		clockMu.Unlock()
		queuedFailed, err := handler.refreshQuotaReading(ctx, handler.newQuotaService(client), file, priorQueued)
		if err != nil {
			t.Fatal(err)
		}
		if len(queuedFailed.ResetGrants) != 1 || queuedFailed.ResetGrants[0].ID != "old-grant" || !queuedFailed.ResetGrantsObserved || queuedFailed.ResetGrantsError != quota.ClaudeResetGrantsErrorRateLimited {
			t.Fatalf("queued failed read = grants:%+v observed:%v err:%q, want old-grant with rate_limited", queuedFailed.ResetGrants, queuedFailed.ResetGrantsObserved, queuedFailed.ResetGrantsError)
		}

		// Even if a cooldown refresh cannot load its prior snapshot (prior == nil), the gate's
		// preserved fallback keeps old-grant from being wiped out by a newer persisted snapshot.
		clockMu.Lock()
		*now = now.Add(time.Second)
		clockMu.Unlock()
		nilPriorFailed, err := handler.refreshQuotaReading(ctx, handler.newQuotaService(client), file, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := handler.persistNormalizedQuotaSnapshot(ctx, nilPriorFailed); err != nil {
			t.Fatal(err)
		}
		if len(nilPriorFailed.ResetGrants) != 1 || nilPriorFailed.ResetGrants[0].ID != "old-grant" || !nilPriorFailed.ResetGrantsObserved || nilPriorFailed.ResetGrantsError != quota.ClaudeResetGrantsErrorRateLimited {
			t.Fatalf("nil-prior cooldown read = grants:%+v observed:%v err:%q, want old-grant with rate_limited", nilPriorFailed.ResetGrants, nilPriorFailed.ResetGrantsObserved, nilPriorFailed.ResetGrantsError)
		}
		fixture.mu.Lock()
		if got := fixture.claudeURLs[grantsURL]; got != 1 {
			fixture.mu.Unlock()
			t.Fatalf("supplementary grant requests during failure cooldown = %d, want 1", got)
		}
		fixture.isGrantsRefused = false
		fixture.mu.Unlock()

		// Recover past failure cooldown with grant-1.
		clockMu.Lock()
		*now = now.Add(QUOTA_CLAUDE_RESET_GRANTS_FAILURE_COOLDOWN + time.Second)
		clockMu.Unlock()
		recovered, err := handler.refreshQuotaReading(ctx, handler.newQuotaService(client), file, priorQueued)
		if err != nil {
			t.Fatal(err)
		}
		if err := handler.persistNormalizedQuotaSnapshot(ctx, recovered); err != nil {
			t.Fatal(err)
		}
		if len(recovered.ResetGrants) != 1 || recovered.ResetGrants[0].ID != "grant-1" || !recovered.ResetGrantsObserved || recovered.ResetGrantsError != "" {
			t.Fatalf("recovered read = grants:%+v observed:%v err:%q, want grant-1 with empty error", recovered.ResetGrants, recovered.ResetGrantsObserved, recovered.ResetGrantsError)
		}

		// After the 1-hour success TTL expires, a supplemental failure still retains grant-1
		// (even if the caller holds an older prior snapshot with old-grant) and exposes the error.
		fixture.mu.Lock()
		fixture.isGrantsRefused = true
		fixture.mu.Unlock()
		clockMu.Lock()
		*now = now.Add(QUOTA_CLAUDE_RESET_GRANTS_MAX_AGE + time.Second)
		clockMu.Unlock()
		staleRetryFailed, err := handler.refreshQuotaReading(ctx, handler.newQuotaService(client), file, priorQueued)
		if err != nil {
			t.Fatal(err)
		}
		if err := handler.persistNormalizedQuotaSnapshot(ctx, staleRetryFailed); err != nil {
			t.Fatal(err)
		}
		if len(staleRetryFailed.ResetGrants) != 1 || staleRetryFailed.ResetGrants[0].ID != "grant-1" || !staleRetryFailed.ResetGrantsObserved || staleRetryFailed.ResetGrantsError != quota.ClaudeResetGrantsErrorRateLimited {
			t.Fatalf("post-TTL failed read = grants:%+v observed:%v err:%q, want grant-1 with rate_limited", staleRetryFailed.ResetGrants, staleRetryFailed.ResetGrantsObserved, staleRetryFailed.ResetGrantsError)
		}

		// A queued refresh inside the new failure cooldown also retains grant-1 and exposes the error
		// without issuing another supplementary grant request.
		clockMu.Lock()
		*now = now.Add(time.Second)
		clockMu.Unlock()
		queuedAfterPostTTLFail, err := handler.refreshQuotaReading(ctx, handler.newQuotaService(client), file, priorQueued)
		if err != nil {
			t.Fatal(err)
		}
		if len(queuedAfterPostTTLFail.ResetGrants) != 1 || queuedAfterPostTTLFail.ResetGrants[0].ID != "grant-1" || !queuedAfterPostTTLFail.ResetGrantsObserved || queuedAfterPostTTLFail.ResetGrantsError != quota.ClaudeResetGrantsErrorRateLimited {
			t.Fatalf("queued post-TTL failed read = grants:%+v observed:%v err:%q, want grant-1 with rate_limited", queuedAfterPostTTLFail.ResetGrants, queuedAfterPostTTLFail.ResetGrantsObserved, queuedAfterPostTTLFail.ResetGrantsError)
		}
		fixture.mu.Lock()
		grantsCalls := fixture.claudeURLs[grantsURL]
		fixture.mu.Unlock()
		if grantsCalls != 3 {
			t.Fatalf("supplementary grant requests = %d, want 3 (initial fail, recovery, post-TTL fail)", grantsCalls)
		}
	})

	t.Run("replaces cached reset grants when credential identity changes at same auth_index", func(t *testing.T) {
		ctx := context.Background()
		fixture := &claudeRateLimitFixture{claudeRequests: map[string]int{}, claudeURLs: map[string]int{}, codexReads: map[string]int{}}
		handler, client, now, clockMu := setup(t, fixture)

		originalFile := management.AuthFile{ID: "c1", AuthIndex: authIndex, Name: "claude-1.json", Email: "first@example.com", Type: "claude", Provider: "claude"}
		first, err := handler.refreshQuotaReading(ctx, handler.newQuotaService(client), originalFile, handler.loadPriorNormalizedQuota(ctx, authIndex))
		if err != nil {
			t.Fatal(err)
		}
		if len(first.ResetGrants) != 1 || first.ResetGrants[0].ID != "grant-1" {
			t.Fatalf("original credential grants = %+v, want grant-1", first.ResetGrants)
		}

		// CPA replaces the runtime credential at the same auth_index inside the 1-hour cache window.
		fixture.mu.Lock()
		fixture.grantsResponseBody = `{"status_code": 200, "body": {"cedar_ember": {"eligible": true, "grants": [{"id": "grant-replacement", "resets_total": 1, "resets_left": 1, "clears": ["five_hour"]}]}}}`
		fixture.mu.Unlock()
		clockMu.Lock()
		*now = now.Add(time.Second)
		clockMu.Unlock()

		replacementFile := management.AuthFile{ID: "c2", AuthIndex: authIndex, Name: "claude-replacement.json", Email: "second@example.com", Type: "claude", Provider: "claude"}
		replaced, err := handler.refreshQuotaReading(ctx, handler.newQuotaService(client), replacementFile, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(replaced.ResetGrants) != 1 || replaced.ResetGrants[0].ID != "grant-replacement" || !replaced.ResetGrantsObserved || replaced.ResetGrantsError != "" {
			t.Fatalf("replacement credential grants = %+v observed=%v err=%q, want grant-replacement", replaced.ResetGrants, replaced.ResetGrantsObserved, replaced.ResetGrantsError)
		}
		fixture.mu.Lock()
		grantsCalls := fixture.claudeURLs[grantsURL]
		fixture.mu.Unlock()
		if grantsCalls != 2 {
			t.Fatalf("supplementary grant requests after credential swap = %d, want 2", grantsCalls)
		}
	})

	t.Run("concurrent queued refresh before first persistence preserves newest grants", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		inFirstGrants := make(chan struct{})
		releaseFirstGrants := make(chan struct{})
		var once, releaseOnce sync.Once
		releaseFirst := func() { releaseOnce.Do(func() { close(releaseFirstGrants) }) }
		fixture := &claudeRateLimitFixture{
			claudeRequests: map[string]int{},
			claudeURLs:     map[string]int{},
			codexReads:     map[string]int{},
			onGrantsRequest: func() {
				once.Do(func() {
					close(inFirstGrants)
					<-releaseFirstGrants
				})
			},
		}
		handler, client, now, clockMu := setup(t, fixture)
		// Registered after setup so LIFO cleanup unblocks the fake CPA handler before closing the server.
		t.Cleanup(releaseFirst)

		priorFirst := handler.loadPriorNormalizedQuota(ctx, authIndex)
		priorQueued := handler.loadPriorNormalizedQuota(ctx, authIndex)

		type refreshResult struct {
			reading *quota.NormalizedQuota
			err     error
		}
		firstCh := make(chan refreshResult, 1)
		go func() {
			reading, err := handler.refreshQuotaReading(ctx, handler.newQuotaService(client), file, priorFirst)
			firstCh <- refreshResult{reading: reading, err: err}
		}()

		// Wait until the first refresh holds the Claude gate slot in its grants request.
		waitTimer := time.NewTimer(5 * time.Second)
		defer waitTimer.Stop()
		select {
		case <-inFirstGrants:
		case res := <-firstCh:
			t.Fatalf("first refresh finished before grants request: err=%v reading=%+v", res.err, res.reading)
		case <-waitTimer.C:
			t.Fatal("timed out waiting for first refresh to reach grants request")
		}

		queuedCh := make(chan refreshResult, 1)
		go func() {
			reading, err := handler.refreshQuotaReading(ctx, handler.newQuotaService(client), file, priorQueued)
			queuedCh <- refreshResult{reading: reading, err: err}
		}()

		// Advance clock and release the first refresh; the queued refresh enters the gate before
		// the first refresh persists its snapshot to SQLite.
		clockMu.Lock()
		*now = now.Add(time.Second)
		clockMu.Unlock()
		releaseFirst()

		joinRefresh := func(label string, ch <-chan refreshResult) *quota.NormalizedQuota {
			t.Helper()
			joinTimer := time.NewTimer(5 * time.Second)
			defer joinTimer.Stop()
			select {
			case res := <-ch:
				if res.err != nil {
					t.Fatalf("%s error: %v", label, res.err)
				}
				return res.reading
			case <-joinTimer.C:
				cancel()
				t.Fatalf("timed out waiting for %s to finish", label)
				return nil
			}
		}
		firstReading := joinRefresh("first refresh", firstCh)
		queuedReading := joinRefresh("queued refresh", queuedCh)
		// Persist in either order — even persisting queued before first keeps grant-1.
		if err := handler.persistNormalizedQuotaSnapshot(ctx, queuedReading); err != nil {
			t.Fatal(err)
		}
		if err := handler.persistNormalizedQuotaSnapshot(ctx, firstReading); err != nil {
			t.Fatal(err)
		}

		if queuedReading.ObservedAtMS <= firstReading.ObservedAtMS {
			t.Fatalf("queued ObservedAtMS = %d, want > first ObservedAtMS %d", queuedReading.ObservedAtMS, firstReading.ObservedAtMS)
		}
		if len(queuedReading.ResetGrants) != 1 || queuedReading.ResetGrants[0].ID != "grant-1" {
			t.Fatalf("queued concurrent read grants = %+v, want grant-1", queuedReading.ResetGrants)
		}
		persisted := handler.loadPriorNormalizedQuota(ctx, authIndex)
		if persisted == nil || len(persisted.ResetGrants) != 1 || persisted.ResetGrants[0].ID != "grant-1" || persisted.ObservedAtMS != queuedReading.ObservedAtMS {
			t.Fatalf("persisted snapshot after concurrent refresh = %+v, want grant-1 at observed_at_ms=%d", persisted, queuedReading.ObservedAtMS)
		}
		fixture.mu.Lock()
		grantsCalls := fixture.claudeURLs[grantsURL]
		fixture.mu.Unlock()
		if grantsCalls != 1 {
			t.Fatalf("supplementary grant requests = %d, want 1", grantsCalls)
		}
	})

	for _, tc := range []struct {
		name            string
		responseBody    string
		isGrantsRefused bool
		wantGrantIDs    []string
		wantGrantsErr   string
	}{
		{
			name:         "HTTP refresh wire response preserves new grant across queued requests",
			responseBody: "",
			wantGrantIDs: []string{"grant-1"},
		},
		{
			name:         "HTTP refresh wire response preserves observed empty grants across queued requests",
			responseBody: `{"status_code": 200, "body": {"cedar_ember": {"eligible": true, "grants": []}}}`,
			wantGrantIDs: nil,
		},
		{
			name:            "HTTP refresh wire response retains prior grant and exposes rate_limited across queued requests",
			isGrantsRefused: true,
			wantGrantIDs:    []string{"old-grant"},
			wantGrantsErr:   quota.ClaudeResetGrantsErrorRateLimited,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reqCtx, cancelReqs := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancelReqs()
			inFirstGrants := make(chan struct{})
			releaseFirstGrants := make(chan struct{})
			secondLoadedPrior := make(chan struct{})
			var firstInGrants atomic.Bool
			var grantsOnce, secondOnce, releaseOnce sync.Once
			releaseFirst := func() { releaseOnce.Do(func() { close(releaseFirstGrants) }) }
			fixture := &claudeRateLimitFixture{
				claudeRequests:     map[string]int{},
				claudeURLs:         map[string]int{},
				codexReads:         map[string]int{},
				isGrantsRefused:    tc.isGrantsRefused,
				retryAfterSecond:   60,
				grantsResponseBody: tc.responseBody,
				onGrantsRequest: func() {
					grantsOnce.Do(func() {
						firstInGrants.Store(true)
						close(inFirstGrants)
						<-releaseFirstGrants
					})
				},
			}
			handler, _, now, clockMu := setup(t, fixture)
			// Registered after setup so LIFO cleanup unblocks the fake CPA handler before closing the server.
			t.Cleanup(releaseFirst)
			baseNowFn := handler.nowFn
			handler.nowFn = func() time.Time {
				if firstInGrants.Load() {
					secondOnce.Do(func() { close(secondLoadedPrior) })
				}
				return baseNowFn()
			}

			postRefresh := func() *httptest.ResponseRecorder {
				rec := httptest.NewRecorder()
				req := httptest.NewRequest(http.MethodPost, "/api/v1/management/quota/refresh", bytes.NewBufferString(`{"auth_index":"claude-1"}`)).WithContext(reqCtx)
				handler.refreshCredentialQuota(rec, req)
				return rec
			}

			assertWireQuota := func(t *testing.T, label string, rawQuota map[string]any) {
				t.Helper()
				observed, ok := rawQuota["reset_grants_observed"].(bool)
				if !ok || !observed {
					t.Fatalf("%s: wire reset_grants_observed = %#v, want explicit true", label, rawQuota["reset_grants_observed"])
				}
				gotErr, _ := rawQuota["reset_grants_error"].(string)
				if gotErr != tc.wantGrantsErr {
					t.Fatalf("%s: wire reset_grants_error = %#v, want %q", label, rawQuota["reset_grants_error"], tc.wantGrantsErr)
				}
				if tc.wantGrantsErr == "" {
					if rawErr, hasErr := rawQuota["reset_grants_error"]; hasErr && rawErr != "" {
						t.Fatalf("%s: wire reset_grants_error = %#v, want absent/empty", label, rawErr)
					}
				}
				var gotIDs []string
				if rawGrants, hasGrants := rawQuota["reset_grants"]; hasGrants && rawGrants != nil {
					list, ok := rawGrants.([]any)
					if !ok {
						t.Fatalf("%s: wire reset_grants = %T, want array", label, rawGrants)
					}
					for _, item := range list {
						entry, ok := item.(map[string]any)
						if !ok {
							t.Fatalf("%s: wire grant entry = %T, want object", label, item)
						}
						id, _ := entry["id"].(string)
						gotIDs = append(gotIDs, id)
					}
				}
				if len(gotIDs) != len(tc.wantGrantIDs) {
					t.Fatalf("%s: wire reset_grants IDs = %v, want %v", label, gotIDs, tc.wantGrantIDs)
				}
				for i := range tc.wantGrantIDs {
					if gotIDs[i] != tc.wantGrantIDs[i] {
						t.Fatalf("%s: wire reset_grants IDs = %v, want %v", label, gotIDs, tc.wantGrantIDs)
					}
				}
			}

			firstRecCh := make(chan *httptest.ResponseRecorder, 1)
			go func() { firstRecCh <- postRefresh() }()

			firstTimer := time.NewTimer(5 * time.Second)
			defer firstTimer.Stop()
			select {
			case <-inFirstGrants:
			case rec := <-firstRecCh:
				t.Fatalf("first HTTP refresh finished before grants request: status=%d body=%s", rec.Code, rec.Body.String())
			case <-firstTimer.C:
				t.Fatal("timed out waiting for first HTTP refresh to reach grants request")
			}

			queuedRecCh := make(chan *httptest.ResponseRecorder, 1)
			go func() { queuedRecCh <- postRefresh() }()

			// Wait until the queued HTTP request has loaded old-grant from SQLite and entered
			// refreshQuotaReading before advancing the clock and releasing the first request.
			secondTimer := time.NewTimer(5 * time.Second)
			defer secondTimer.Stop()
			select {
			case <-secondLoadedPrior:
			case rec := <-queuedRecCh:
				t.Fatalf("queued HTTP refresh finished before reaching provider gate: status=%d body=%s", rec.Code, rec.Body.String())
			case <-secondTimer.C:
				t.Fatal("timed out waiting for queued HTTP refresh to load prior and enter gate")
			}
			clockMu.Lock()
			*now = now.Add(time.Second)
			clockMu.Unlock()
			releaseFirst()

			joinHTTP := func(label string, ch <-chan *httptest.ResponseRecorder) *httptest.ResponseRecorder {
				t.Helper()
				joinTimer := time.NewTimer(5 * time.Second)
				defer joinTimer.Stop()
				select {
				case rec := <-ch:
					return rec
				case <-joinTimer.C:
					cancelReqs()
					t.Fatalf("timed out waiting for %s to finish", label)
					return nil
				}
			}
			firstRec := joinHTTP("first HTTP refresh", firstRecCh)
			queuedRec := joinHTTP("queued HTTP refresh", queuedRecCh)

			for label, rec := range map[string]*httptest.ResponseRecorder{"first HTTP refresh": firstRec, "queued HTTP refresh": queuedRec} {
				if rec.Code != http.StatusOK {
					t.Fatalf("%s status = %d, want 200: %s", label, rec.Code, rec.Body.String())
				}
				var body struct {
					Status string         `json:"status"`
					Quota  map[string]any `json:"quota"`
				}
				if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
					t.Fatalf("%s decode error: %v", label, err)
				}
				if body.Status != "ok" {
					t.Fatalf("%s body.status = %q, want ok", label, body.Status)
				}
				assertWireQuota(t, label, body.Quota)
			}

			// Verify the persisted wire representation returned by GET /api/v1/management/quota.
			overviewRec := httptest.NewRecorder()
			overviewReq := httptest.NewRequest(http.MethodGet, "/api/v1/management/quota", nil)
			handler.getQuotaOverview(overviewRec, overviewReq)
			if overviewRec.Code != http.StatusOK {
				t.Fatalf("overview status = %d, want 200: %s", overviewRec.Code, overviewRec.Body.String())
			}
			var overviewBody struct {
				Quotas []map[string]any `json:"quotas"`
			}
			if err := json.Unmarshal(overviewRec.Body.Bytes(), &overviewBody); err != nil {
				t.Fatalf("overview decode error: %v", err)
			}
			foundClaude := false
			for _, item := range overviewBody.Quotas {
				if item["auth_index"] == authIndex {
					foundClaude = true
					assertWireQuota(t, "overview HTTP wire response", item)
				}
			}
			if !foundClaude {
				t.Fatalf("overview response missing %s", authIndex)
			}

			fixture.mu.Lock()
			grantsCalls := fixture.claudeURLs[grantsURL]
			fixture.mu.Unlock()
			if grantsCalls != 1 {
				t.Fatalf("supplementary grant requests = %d, want 1", grantsCalls)
			}
		})
	}
}

func TestClaudeQueuedRefreshPreservesNewestPlan(t *testing.T) {
	t.Parallel()
	const authIndex = "claude-1"
	file := management.AuthFile{AuthIndex: authIndex, Name: "claude-1.json", Type: "claude", Provider: "claude"}

	seedOldPlan := func(t *testing.T, handler *Handler, observedAtMS int64) {
		t.Helper()
		rem := 90.0
		resetAtMS := observedAtMS + 4*time.Hour.Milliseconds()
		oldLimitUSD := 25.0
		oldUsedUSD := 5.0
		oldRemUSD := 20.0
		if err := handler.persistNormalizedQuotaSnapshot(context.Background(), &quota.NormalizedQuota{
			AuthIndex:    authIndex,
			Provider:     "claude",
			Status:       "healthy",
			ObservedAtMS: observedAtMS,
			Plan: &quota.QuotaPlan{
				PlanType:  "pro",
				PlanLabel: "Claude Pro",
				Tier:      "premium",
				ExtraUsage: &quota.QuotaExtraUsage{
					IsEnabled:         true,
					MonthlyLimitCents: 2000,
					UsedCreditsCents:  500,
				},
				Balances: []quota.QuotaBalance{{
					ID:           "iguana_necktie",
					LimitUSD:     &oldLimitUSD,
					UsedUSD:      &oldUsedUSD,
					RemainingUSD: &oldRemUSD,
				}},
			},
			Windows: []quota.QuotaWindow{{
				ID:               "five_hour",
				RemainingPercent: &rem,
				ResetAtMS:        &resetAtMS,
			}},
		}); err != nil {
			t.Fatal(err)
		}
	}

	setup := func(t *testing.T, fixture *claudeRateLimitFixture) (*Handler, *management.Client, *time.Time, *sync.Mutex) {
		t.Helper()
		handler := newClaudeRateLimitHandler(t, fixture)
		var clockMu sync.Mutex
		now := time.Now().UTC().Truncate(time.Second)
		handler.nowFn = func() time.Time {
			clockMu.Lock()
			defer clockMu.Unlock()
			return now
		}
		seedOldPlan(t, handler, now.Add(-10*time.Minute).UnixMilli())
		instance, err := handler.repo.GetInstance(context.Background(), defaultInstanceID())
		if err != nil {
			t.Fatal(err)
		}
		client, err := handler.clientForInstance(context.Background(), instance)
		if err != nil {
			t.Fatal(err)
		}
		return handler, client, &now, &clockMu
	}

	t.Run("preserves upgraded plan across queued refresh while updating usage and extra usage", func(t *testing.T) {
		ctx := context.Background()
		resetsAt := time.Now().Add(4 * time.Hour).UTC().Format(time.RFC3339)
		fixture := &claudeRateLimitFixture{
			claudeRequests: map[string]int{},
			claudeURLs:     map[string]int{},
			codexReads:     map[string]int{},
			usageResponseBody: fmt.Sprintf(`{"status_code": 200, "body": {
				"five_hour": {"utilization": 10, "resets_at": %q},
				"extra_usage": {"is_enabled": true, "monthly_limit": 5000, "used_credits": 1200},
				"iguana_necktie": {"utilization": 10, "limit_dollars": 50, "used_dollars": 5, "remaining_dollars": 45, "resets_at": %q}
			}}`, resetsAt, resetsAt),
		}
		handler, client, now, clockMu := setup(t, fixture)

		priorFirst := handler.loadPriorNormalizedQuota(ctx, authIndex)
		priorQueued := handler.loadPriorNormalizedQuota(ctx, authIndex)

		first, err := handler.refreshQuotaReading(ctx, handler.newQuotaService(client), file, priorFirst)
		if err != nil {
			t.Fatal(err)
		}
		if err := handler.persistNormalizedQuotaSnapshot(ctx, first); err != nil {
			t.Fatal(err)
		}
		if first.Plan == nil || first.Plan.PlanType != "max" || first.Plan.PlanLabel != "Claude Max" || first.Plan.Tier != "elite" {
			t.Fatalf("first read plan = %+v, want max/Claude Max/elite", first.Plan)
		}
		if first.Plan.ExtraUsage == nil || !first.Plan.ExtraUsage.IsEnabled || first.Plan.ExtraUsage.UsedCreditsCents != 1200 || len(first.Plan.Balances) != 1 {
			t.Fatalf("first read usage-only fields = extra:%+v balances:%+v, want enabled 1200 and 1 balance", first.Plan.ExtraUsage, first.Plan.Balances)
		}

		// Second usage read changes utilization, disables extra_usage, and drops the dollar balance.
		fixture.mu.Lock()
		fixture.usageResponseBody = fmt.Sprintf(`{"status_code": 200, "body": {
			"five_hour": {"utilization": 45, "resets_at": %q},
			"extra_usage": {"is_enabled": false, "monthly_limit": 0, "used_credits": 0}
		}}`, resetsAt)
		fixture.mu.Unlock()

		clockMu.Lock()
		*now = now.Add(time.Second)
		clockMu.Unlock()

		queued, err := handler.refreshQuotaReading(ctx, handler.newQuotaService(client), file, priorQueued)
		if err != nil {
			t.Fatal(err)
		}
		if err := handler.persistNormalizedQuotaSnapshot(ctx, queued); err != nil {
			t.Fatal(err)
		}
		if queued.Plan == nil || queued.Plan.PlanType != "max" || queued.Plan.PlanLabel != "Claude Max" || queued.Plan.Tier != "elite" {
			t.Fatalf("queued read plan = %+v, want max/Claude Max/elite", queued.Plan)
		}
		if len(queued.Windows) != 1 || queued.Windows[0].UsedPercent == nil || *queued.Windows[0].UsedPercent != 45 {
			t.Fatalf("queued read windows = %+v, want five_hour used_percent=45", queued.Windows)
		}
		if queued.Plan.ExtraUsage == nil || queued.Plan.ExtraUsage.IsEnabled || queued.Plan.ExtraUsage.UsedCreditsCents != 0 || len(queued.Plan.Balances) != 0 {
			t.Fatalf("queued read usage-only fields = extra:%+v balances:%+v, want disabled extra_usage and no balances", queued.Plan.ExtraUsage, queued.Plan.Balances)
		}

		persisted := handler.loadPriorNormalizedQuota(ctx, authIndex)
		if persisted == nil || persisted.ObservedAtMS != queued.ObservedAtMS ||
			persisted.Plan == nil || persisted.Plan.PlanType != "max" || persisted.Plan.PlanLabel != "Claude Max" || persisted.Plan.Tier != "elite" ||
			len(persisted.Windows) != 1 || persisted.Windows[0].UsedPercent == nil || *persisted.Windows[0].UsedPercent != 45 ||
			persisted.Plan.ExtraUsage == nil || persisted.Plan.ExtraUsage.IsEnabled || len(persisted.Plan.Balances) != 0 {
			t.Fatalf("persisted latest snapshot = %+v, want max at observed_at_ms=%d with updated usage", persisted, queued.ObservedAtMS)
		}

		// A normal refresh of an unchanged profile within the freshness window still skips
		// the profile request and drops extra_usage when omitted by the usage response.
		fixture.mu.Lock()
		fixture.usageResponseBody = fmt.Sprintf(`{"status_code": 200, "body": {"five_hour": {"utilization": 60, "resets_at": %q}}}`, resetsAt)
		fixture.mu.Unlock()
		clockMu.Lock()
		*now = now.Add(time.Second)
		clockMu.Unlock()

		steady, err := handler.refreshQuotaReading(ctx, handler.newQuotaService(client), file, handler.loadPriorNormalizedQuota(ctx, authIndex))
		if err != nil {
			t.Fatal(err)
		}
		if steady.Plan == nil || steady.Plan.PlanType != "max" || steady.Plan.ExtraUsage != nil || len(steady.Plan.Balances) != 0 ||
			len(steady.Windows) != 1 || steady.Windows[0].UsedPercent == nil || *steady.Windows[0].UsedPercent != 60 {
			t.Fatalf("steady read = plan:%+v windows:%+v, want max without extra_usage and used_percent=60", steady.Plan, steady.Windows)
		}

		fixture.mu.Lock()
		profileCalls := fixture.claudeURLs[quota.ClaudeProfileURL]
		usageCalls := fixture.claudeURLs[quota.ClaudeUsageURL]
		fixture.mu.Unlock()
		if profileCalls != 1 || usageCalls != 3 {
			t.Fatalf("Claude requests profile=%d usage=%d, want profile=1 usage=3", profileCalls, usageCalls)
		}

		// Past the profile freshness window, the profile is re-read and reflects a new plan.
		fixture.mu.Lock()
		fixture.profileResponseBody = `{"status_code": 200, "body": {"account": {"has_claude_pro": true}}}`
		fixture.mu.Unlock()
		clockMu.Lock()
		*now = now.Add(QUOTA_CLAUDE_PROFILE_MAX_AGE + time.Second)
		clockMu.Unlock()

		afterTTL, err := handler.refreshQuotaReading(ctx, handler.newQuotaService(client), file, handler.loadPriorNormalizedQuota(ctx, authIndex))
		if err != nil {
			t.Fatal(err)
		}
		if afterTTL.Plan == nil || afterTTL.Plan.PlanType != "pro" || afterTTL.Plan.PlanLabel != "Claude Pro" {
			t.Fatalf("post-TTL read plan = %+v, want pro/Claude Pro", afterTTL.Plan)
		}
		fixture.mu.Lock()
		profileCallsAfterTTL := fixture.claudeURLs[quota.ClaudeProfileURL]
		fixture.mu.Unlock()
		if profileCallsAfterTTL != 2 {
			t.Fatalf("profile requests after TTL = %d, want 2", profileCallsAfterTTL)
		}
	})

	t.Run("failed profile read does not lock out profile refresh for six hours", func(t *testing.T) {
		ctx := context.Background()
		resetsAt := time.Now().Add(4 * time.Hour).UTC().Format(time.RFC3339)
		fixture := &claudeRateLimitFixture{
			claudeRequests:      map[string]int{},
			claudeURLs:          map[string]int{},
			codexReads:          map[string]int{},
			profileResponseBody: `{"status_code": 500, "body": {"error": {"message": "profile unavailable"}}}`,
			usageResponseBody:   fmt.Sprintf(`{"status_code": 200, "body": {"five_hour": {"utilization": 25, "resets_at": %q}}}`, resetsAt),
		}
		handler, client, now, clockMu := setup(t, fixture)

		prior := handler.loadPriorNormalizedQuota(ctx, authIndex)
		first, err := handler.refreshQuotaReading(ctx, handler.newQuotaService(client), file, prior)
		if err != nil {
			t.Fatal(err)
		}
		// Before any live profile has been observed in-process (for example after a restart, when
		// SQLite cannot prove credential ownership across auth_index reuse), a failed profile read
		// must not carry forward the unverified SQLite prior plan or stale usage-only fields.
		if first.Status != "healthy" || first.Plan != nil {
			t.Fatalf("failed-profile read before in-process observation = status:%q plan:%+v, want healthy with nil plan", first.Status, first.Plan)
		}

		// Recovery on the very next refresh retries /api/oauth/profile rather than waiting 6 hours.
		fixture.mu.Lock()
		fixture.profileResponseBody = `{"status_code": 200, "body": {"account": {"has_claude_max": true}}}`
		fixture.mu.Unlock()
		clockMu.Lock()
		*now = now.Add(time.Second)
		clockMu.Unlock()

		recovered, err := handler.refreshQuotaReading(ctx, handler.newQuotaService(client), file, prior)
		if err != nil {
			t.Fatal(err)
		}
		if recovered.Plan == nil || recovered.Plan.PlanType != "max" {
			t.Fatalf("recovered read plan = %+v, want max", recovered.Plan)
		}

		// Once profile succeeds, subsequent reads within 6h skip /api/oauth/profile.
		clockMu.Lock()
		*now = now.Add(time.Second)
		clockMu.Unlock()
		cached, err := handler.refreshQuotaReading(ctx, handler.newQuotaService(client), file, prior)
		if err != nil {
			t.Fatal(err)
		}
		if cached.Plan == nil || cached.Plan.PlanType != "max" {
			t.Fatalf("cached read plan = %+v, want max", cached.Plan)
		}

		// Past TTL, a transient profile 500 keeps the gate's last successful max plan over stale prior pro
		// without stamping profileAtMS, so the next refresh retries and observes ultra.
		fixture.mu.Lock()
		fixture.profileResponseBody = `{"status_code": 500, "body": {"error": {"message": "profile unavailable"}}}`
		fixture.mu.Unlock()
		clockMu.Lock()
		*now = now.Add(QUOTA_CLAUDE_PROFILE_MAX_AGE + time.Second)
		clockMu.Unlock()
		postTTLFail, err := handler.refreshQuotaReading(ctx, handler.newQuotaService(client), file, prior)
		if err != nil {
			t.Fatal(err)
		}
		if postTTLFail.Plan == nil || postTTLFail.Plan.PlanType != "max" {
			t.Fatalf("post-TTL failed profile plan = %+v, want gate fallback max", postTTLFail.Plan)
		}

		fixture.mu.Lock()
		fixture.profileResponseBody = `{"status_code": 200, "body": {"organization": {"rate_limit_tier": "default_claude_max_20x"}}}`
		fixture.mu.Unlock()
		clockMu.Lock()
		*now = now.Add(time.Second)
		clockMu.Unlock()
		upgraded, err := handler.refreshQuotaReading(ctx, handler.newQuotaService(client), file, prior)
		if err != nil {
			t.Fatal(err)
		}
		if upgraded.Plan == nil || upgraded.Plan.PlanType != "ultra" {
			t.Fatalf("post-failure retry plan = %+v, want ultra", upgraded.Plan)
		}

		fixture.mu.Lock()
		profileCalls := fixture.claudeURLs[quota.ClaudeProfileURL]
		fixture.mu.Unlock()
		if profileCalls != 4 {
			t.Fatalf("profile requests = %d, want 4 (initial 500, max recovery, post-TTL 500, ultra retry)", profileCalls)
		}
	})

	t.Run("preserves successful profile observation when usage fails", func(t *testing.T) {
		ctx := context.Background()
		resetsAt := time.Now().Add(4 * time.Hour).UTC().Format(time.RFC3339)
		fixture := &claudeRateLimitFixture{
			claudeRequests:    map[string]int{},
			claudeURLs:        map[string]int{},
			codexReads:        map[string]int{},
			usageResponseBody: fmt.Sprintf(`{"status_code": 200, "body": {"five_hour": {"utilization": 20, "resets_at": %q}}}`, resetsAt),
		}
		handler, client, now, clockMu := setup(t, fixture)

		staleProPrior := handler.loadPriorNormalizedQuota(ctx, authIndex)
		first, err := handler.refreshQuotaReading(ctx, handler.newQuotaService(client), file, staleProPrior)
		if err != nil {
			t.Fatal(err)
		}
		if err := handler.persistNormalizedQuotaSnapshot(ctx, first); err != nil {
			t.Fatal(err)
		}
		if first.Plan == nil || first.Plan.PlanType != "max" {
			t.Fatalf("first read plan = %+v, want max", first.Plan)
		}

		// Expire the cached Max plan, return Ultra on live profile, then fail usage with 500.
		fixture.mu.Lock()
		fixture.profileResponseBody = `{"status_code": 200, "body": {"organization": {"rate_limit_tier": "default_claude_max_20x"}}}`
		fixture.usageResponseBody = `{"status_code": 500, "body": {"error": {"message": "usage unavailable"}}}`
		fixture.mu.Unlock()
		clockMu.Lock()
		*now = now.Add(QUOTA_CLAUDE_PROFILE_MAX_AGE + time.Second)
		clockMu.Unlock()

		usageFailed, err := handler.refreshQuotaReading(ctx, handler.newQuotaService(client), file, first)
		if err != nil {
			t.Fatal(err)
		}
		if err := handler.persistNormalizedQuotaSnapshot(ctx, usageFailed); err != nil {
			t.Fatal(err)
		}
		if usageFailed.Status != "stale" || usageFailed.ObservedAtMS != first.ObservedAtMS ||
			usageFailed.Plan == nil || usageFailed.Plan.PlanType != "ultra" {
			t.Fatalf("usage-failed read = status:%q observed_at_ms:%d plan:%+v, want stale at %d with ultra",
				usageFailed.Status, usageFailed.ObservedAtMS, usageFailed.Plan, first.ObservedAtMS)
		}
		// Failed usage read must not overwrite the persisted snapshot or advance its ObservedAtMS.
		persistedAfterFail := handler.loadPriorNormalizedQuota(ctx, authIndex)
		if persistedAfterFail == nil || persistedAfterFail.ObservedAtMS != first.ObservedAtMS || persistedAfterFail.Plan.PlanType != "max" {
			t.Fatalf("persisted snapshot changed after failed usage read: %+v", persistedAfterFail)
		}

		// Next refresh within the new profile TTL skips profile (even if profile would fail)
		// and recovers usage while reporting Ultra.
		fixture.mu.Lock()
		fixture.profileResponseBody = `{"status_code": 500, "body": {"error": {"message": "profile unavailable"}}}`
		fixture.usageResponseBody = fmt.Sprintf(`{"status_code": 200, "body": {"five_hour": {"utilization": 30, "resets_at": %q}}}`, resetsAt)
		fixture.mu.Unlock()
		clockMu.Lock()
		*now = now.Add(time.Second)
		clockMu.Unlock()

		recoveredWithinTTL, err := handler.refreshQuotaReading(ctx, handler.newQuotaService(client), file, staleProPrior)
		if err != nil {
			t.Fatal(err)
		}
		if recoveredWithinTTL.Status != "healthy" || recoveredWithinTTL.Plan == nil || recoveredWithinTTL.Plan.PlanType != "ultra" {
			t.Fatalf("recovered read within TTL = status:%q plan:%+v, want healthy ultra", recoveredWithinTTL.Status, recoveredWithinTTL.Plan)
		}

		// Even after the Ultra profile cache expires again and profile fails (500) while usage recovers,
		// the gate falls back to Ultra rather than regressing to Max or stale Pro.
		clockMu.Lock()
		*now = now.Add(QUOTA_CLAUDE_PROFILE_MAX_AGE + time.Second)
		clockMu.Unlock()
		recoveredPostTTL, err := handler.refreshQuotaReading(ctx, handler.newQuotaService(client), file, staleProPrior)
		if err != nil {
			t.Fatal(err)
		}
		if recoveredPostTTL.Status != "healthy" || recoveredPostTTL.Plan == nil || recoveredPostTTL.Plan.PlanType != "ultra" {
			t.Fatalf("recovered read post-TTL with profile 500 = status:%q plan:%+v, want healthy ultra", recoveredPostTTL.Status, recoveredPostTTL.Plan)
		}

		fixture.mu.Lock()
		profileCalls := fixture.claudeURLs[quota.ClaudeProfileURL]
		fixture.mu.Unlock()
		if profileCalls != 3 {
			t.Fatalf("profile requests = %d, want 3 (initial max, live ultra before usage 500, post-TTL 500)", profileCalls)
		}
	})

	t.Run("rejects malformed HTTP 200 profile payload instead of caching Free", func(t *testing.T) {
		ctx := context.Background()
		resetsAt := time.Now().Add(4 * time.Hour).UTC().Format(time.RFC3339)
		fixture := &claudeRateLimitFixture{
			claudeRequests:    map[string]int{},
			claudeURLs:        map[string]int{},
			codexReads:        map[string]int{},
			usageResponseBody: fmt.Sprintf(`{"status_code": 200, "body": {"five_hour": {"utilization": 20, "resets_at": %q}}}`, resetsAt),
		}
		handler, client, now, clockMu := setup(t, fixture)

		staleProPrior := handler.loadPriorNormalizedQuota(ctx, authIndex)
		first, err := handler.refreshQuotaReading(ctx, handler.newQuotaService(client), file, staleProPrior)
		if err != nil {
			t.Fatal(err)
		}
		if first.Plan == nil || first.Plan.PlanType != "max" {
			t.Fatalf("first read plan = %+v, want max", first.Plan)
		}

		// Past TTL, malformed or evidenceless HTTP 200 profile bodies must not be decoded as Free or cached for 6h.
		for name, badProfileBody := range map[string]string{
			"wrong bool type":    `{"status_code": 200, "body": {"account": {"has_claude_max": "invalid"}}}`,
			"empty object":       `{"status_code": 200, "body": {}}`,
			"null account flags": `{"status_code": 200, "body": {"account": {"has_claude_pro": null, "has_claude_max": null}}}`,
		} {
			fixture.mu.Lock()
			fixture.profileResponseBody = badProfileBody
			fixture.mu.Unlock()
			clockMu.Lock()
			*now = now.Add(QUOTA_CLAUDE_PROFILE_MAX_AGE + time.Second)
			clockMu.Unlock()

			malformed, err := handler.refreshQuotaReading(ctx, handler.newQuotaService(client), file, staleProPrior)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if malformed.Plan == nil || malformed.Plan.PlanType != "max" {
				t.Fatalf("%s: profile read plan = %+v, want preserved max (not free)", name, malformed.Plan)
			}
		}

		// The next refresh immediately retries /api/oauth/profile and observes Ultra.
		fixture.mu.Lock()
		fixture.profileResponseBody = `{"status_code": 200, "body": {"organization": {"rate_limit_tier": "default_claude_max_20x"}}}`
		fixture.mu.Unlock()
		clockMu.Lock()
		*now = now.Add(time.Second)
		clockMu.Unlock()

		recovered, err := handler.refreshQuotaReading(ctx, handler.newQuotaService(client), file, staleProPrior)
		if err != nil {
			t.Fatal(err)
		}
		if recovered.Plan == nil || recovered.Plan.PlanType != "ultra" {
			t.Fatalf("recovered read after malformed profile = %+v, want ultra", recovered.Plan)
		}

		// A valid Free profile response still resolves to Free and caches normally.
		fixture.mu.Lock()
		fixture.profileResponseBody = `{"status_code": 200, "body": {"account": {"has_claude_pro": false, "has_claude_max": false}}}`
		fixture.mu.Unlock()
		clockMu.Lock()
		*now = now.Add(QUOTA_CLAUDE_PROFILE_MAX_AGE + time.Second)
		clockMu.Unlock()

		validFree, err := handler.refreshQuotaReading(ctx, handler.newQuotaService(client), file, staleProPrior)
		if err != nil {
			t.Fatal(err)
		}
		if validFree.Plan == nil || validFree.Plan.PlanType != "free" {
			t.Fatalf("valid free profile read = %+v, want free", validFree.Plan)
		}
		clockMu.Lock()
		*now = now.Add(time.Second)
		clockMu.Unlock()
		cachedFree, err := handler.refreshQuotaReading(ctx, handler.newQuotaService(client), file, staleProPrior)
		if err != nil {
			t.Fatal(err)
		}
		if cachedFree.Plan == nil || cachedFree.Plan.PlanType != "free" {
			t.Fatalf("cached free read = %+v, want free", cachedFree.Plan)
		}

		fixture.mu.Lock()
		profileCalls := fixture.claudeURLs[quota.ClaudeProfileURL]
		fixture.mu.Unlock()
		if profileCalls != 6 {
			t.Fatalf("profile requests = %d, want 6 (max, 3 malformed/empty 200s, ultra recovery, valid free)", profileCalls)
		}
	})

	t.Run("replaces cached plan and suppresses stale prior fallback when credential identity changes at same auth_index", func(t *testing.T) {
		ctx := context.Background()
		resetsAt := time.Now().Add(4 * time.Hour).UTC().Format(time.RFC3339)
		fixture := &claudeRateLimitFixture{
			claudeRequests: map[string]int{},
			claudeURLs:     map[string]int{},
			codexReads:     map[string]int{},
			usageResponseBody: fmt.Sprintf(`{"status_code": 200, "body": {
				"five_hour": {"utilization": 20, "resets_at": %q},
				"extra_usage": {"is_enabled": false, "monthly_limit": 0, "used_credits": 0}
			}}`, resetsAt),
		}
		handler, client, now, clockMu := setup(t, fixture)

		originalFile := management.AuthFile{ID: "c1", AuthIndex: authIndex, Name: "claude-1.json", Email: "first@example.com", Type: "claude", Provider: "claude"}
		first, err := handler.refreshQuotaReading(ctx, handler.newQuotaService(client), originalFile, handler.loadPriorNormalizedQuota(ctx, authIndex))
		if err != nil {
			t.Fatal(err)
		}
		if err := handler.persistNormalizedQuotaSnapshot(ctx, first); err != nil {
			t.Fatal(err)
		}
		if first.Plan == nil || first.Plan.PlanType != "max" {
			t.Fatalf("original credential plan = %+v, want max", first.Plan)
		}

		// CPA swaps credential B into the same auth_index while SQLite still holds credential A's Max snapshot.
		// When B's profile returns 500 and usage includes extra_usage, B must NOT inherit A's Max plan.
		replacementFile := management.AuthFile{ID: "c2", AuthIndex: authIndex, Name: "claude-replacement.json", Email: "second@example.com", Type: "claude", Provider: "claude"}
		fixture.mu.Lock()
		fixture.profileResponseBody = `{"status_code": 500, "body": {"error": {"message": "profile unavailable"}}}`
		fixture.mu.Unlock()
		clockMu.Lock()
		*now = now.Add(time.Second)
		clockMu.Unlock()

		priorFromA := handler.loadPriorNormalizedQuota(ctx, authIndex)
		replacedFail, err := handler.refreshQuotaReading(ctx, handler.newQuotaService(client), replacementFile, priorFromA)
		if err != nil {
			t.Fatal(err)
		}
		if replacedFail.Plan == nil || replacedFail.Plan.PlanType != "" || replacedFail.Plan.Tier != "unknown" || replacedFail.Plan.ExtraUsage == nil {
			t.Fatalf("replacement credential with failed profile = %+v, want unknown tier carrying extra_usage without old credential plan", replacedFail.Plan)
		}

		// A queued/second refresh of B still carrying A's pre-gate prior must also suppress A's plan while B's profile remains unobserved.
		clockMu.Lock()
		*now = now.Add(time.Second)
		clockMu.Unlock()
		replacedSecondFail, err := handler.refreshQuotaReading(ctx, handler.newQuotaService(client), replacementFile, priorFromA)
		if err != nil {
			t.Fatal(err)
		}
		if replacedSecondFail.Plan == nil || replacedSecondFail.Plan.PlanType != "" || replacedSecondFail.Plan.Tier != "unknown" {
			t.Fatalf("second replacement refresh with failed profile = %+v, want unknown tier without old credential plan", replacedSecondFail.Plan)
		}

		// When both profile and usage return 500 for replacement credential B, stale prior A's plan,
		// windows, and ObservedAtMS must all be withheld.
		fixture.mu.Lock()
		prevUsageBody := fixture.usageResponseBody
		fixture.usageResponseBody = `{"status_code": 500, "body": {"error": {"message": "usage unavailable"}}}`
		fixture.mu.Unlock()
		clockMu.Lock()
		*now = now.Add(time.Second)
		clockMu.Unlock()
		replacedBothFail, err := handler.refreshQuotaReading(ctx, handler.newQuotaService(client), replacementFile, priorFromA)
		if err != nil {
			t.Fatal(err)
		}
		if replacedBothFail.Status != "error" || replacedBothFail.ObservedAtMS == priorFromA.ObservedAtMS ||
			len(replacedBothFail.Windows) != 0 || replacedBothFail.Plan != nil {
			t.Fatalf("replacement credential with profile+usage 500 = status:%q observed_at_ms:%d windows:%d plan:%+v, want error with no prior windows/time/plan",
				replacedBothFail.Status, replacedBothFail.ObservedAtMS, len(replacedBothFail.Windows), replacedBothFail.Plan)
		}

		// When replacement B's profile succeeds (Pro) while usage still fails (500), B caches Pro
		// without treating profile success as proof that A's SQLite snapshot belongs to B. Even on
		// a second consecutive usage failure carrying A's snapshot (with A's ExtraUsage/Balances
		// and Windows), B keeps Pro without inheriting A's windows, ExtraUsage, or Balances.
		priorAWithUsage := *priorFromA
		priorAPlan := *priorFromA.Plan
		aLimitUSD := 40.0
		priorAPlan.ExtraUsage = &quota.QuotaExtraUsage{IsEnabled: true, MonthlyLimitCents: 3000, UsedCreditsCents: 700}
		priorAPlan.Balances = []quota.QuotaBalance{{ID: "iguana_necktie", LimitUSD: &aLimitUSD}}
		priorAWithUsage.Plan = &priorAPlan

		fixture.mu.Lock()
		fixture.profileResponseBody = `{"status_code": 200, "body": {"account": {"has_claude_pro": true}}}`
		fixture.mu.Unlock()
		clockMu.Lock()
		*now = now.Add(time.Second)
		clockMu.Unlock()
		bProfileOkUsageFail1, err := handler.refreshQuotaReading(ctx, handler.newQuotaService(client), replacementFile, &priorAWithUsage)
		if err != nil {
			t.Fatal(err)
		}
		if bProfileOkUsageFail1.Status != "error" || bProfileOkUsageFail1.ObservedAtMS == priorAWithUsage.ObservedAtMS ||
			len(bProfileOkUsageFail1.Windows) != 0 || bProfileOkUsageFail1.Plan == nil || bProfileOkUsageFail1.Plan.PlanType != "pro" ||
			bProfileOkUsageFail1.Plan.ExtraUsage != nil || len(bProfileOkUsageFail1.Plan.Balances) != 0 {
			t.Fatalf("B profile-ok usage-fail #1 = status:%q observed_at_ms:%d windows:%d plan:%+v, want error pro without A's windows/extra_usage/balances",
				bProfileOkUsageFail1.Status, bProfileOkUsageFail1.ObservedAtMS, len(bProfileOkUsageFail1.Windows), bProfileOkUsageFail1.Plan)
		}

		clockMu.Lock()
		*now = now.Add(time.Second)
		clockMu.Unlock()
		bProfileOkUsageFail2, err := handler.refreshQuotaReading(ctx, handler.newQuotaService(client), replacementFile, &priorAWithUsage)
		if err != nil {
			t.Fatal(err)
		}
		if bProfileOkUsageFail2.Status != "error" || bProfileOkUsageFail2.ObservedAtMS == priorAWithUsage.ObservedAtMS ||
			len(bProfileOkUsageFail2.Windows) != 0 || bProfileOkUsageFail2.Plan == nil || bProfileOkUsageFail2.Plan.PlanType != "pro" ||
			bProfileOkUsageFail2.Plan.ExtraUsage != nil || len(bProfileOkUsageFail2.Plan.Balances) != 0 {
			t.Fatalf("B profile-ok usage-fail #2 = status:%q observed_at_ms:%d windows:%d plan:%+v, want error pro without A's windows/extra_usage/balances",
				bProfileOkUsageFail2.Status, bProfileOkUsageFail2.ObservedAtMS, len(bProfileOkUsageFail2.Windows), bProfileOkUsageFail2.Plan)
		}

		// Once B's usage succeeds, B's own usable reading clears suppression and reuses cached Pro (including for nil prior).
		fixture.mu.Lock()
		fixture.usageResponseBody = prevUsageBody
		fixture.mu.Unlock()
		clockMu.Lock()
		*now = now.Add(time.Second)
		clockMu.Unlock()
		replaced, err := handler.refreshQuotaReading(ctx, handler.newQuotaService(client), replacementFile, &priorAWithUsage)
		if err != nil {
			t.Fatal(err)
		}
		if replaced.Status != "healthy" || replaced.Plan == nil || replaced.Plan.PlanType != "pro" {
			t.Fatalf("replacement credential plan = status:%q plan:%+v, want healthy pro", replaced.Status, replaced.Plan)
		}
		clockMu.Lock()
		*now = now.Add(time.Second)
		clockMu.Unlock()
		reusedNilPrior, err := handler.refreshQuotaReading(ctx, handler.newQuotaService(client), replacementFile, nil)
		if err != nil {
			t.Fatal(err)
		}
		if reusedNilPrior.Plan == nil || reusedNilPrior.Plan.PlanType != "pro" {
			t.Fatalf("nil-prior fresh read plan = %+v, want pro from gate cache", reusedNilPrior.Plan)
		}

		// Even if forgetExcept observes a swap to credential C before C's first refresh, C suppresses B's prior plan on profile 500.
		thirdFile := management.AuthFile{ID: "c3", AuthIndex: authIndex, Name: "claude-third.json", Email: "third@example.com", Type: "claude", Provider: "claude"}
		handler.quotaReadGates.forgetExcept(map[string]management.AuthFile{authIndex: thirdFile})
		fixture.mu.Lock()
		fixture.profileResponseBody = `{"status_code": 500, "body": {"error": {"message": "profile unavailable"}}}`
		fixture.mu.Unlock()
		clockMu.Lock()
		*now = now.Add(time.Second)
		clockMu.Unlock()
		thirdFail, err := handler.refreshQuotaReading(ctx, handler.newQuotaService(client), thirdFile, replaced)
		if err != nil {
			t.Fatal(err)
		}
		if thirdFail.Plan == nil || thirdFail.Plan.PlanType != "" || thirdFail.Plan.Tier != "unknown" {
			t.Fatalf("post-forgetExcept swapped credential with failed profile = %+v, want unknown tier without prior credential plan", thirdFail.Plan)
		}

		fixture.mu.Lock()
		profileCalls := fixture.claudeURLs[quota.ClaudeProfileURL]
		fixture.mu.Unlock()
		if profileCalls != 6 {
			t.Fatalf("profile requests across credential swaps = %d, want 6", profileCalls)
		}
	})

	t.Run("deferred reading during provider pause returns cached profile plan", func(t *testing.T) {
		ctx := context.Background()
		resetsAt := time.Now().Add(4 * time.Hour).UTC().Format(time.RFC3339)
		fixture := &claudeRateLimitFixture{
			claudeRequests:    map[string]int{},
			claudeURLs:        map[string]int{},
			codexReads:        map[string]int{},
			usageResponseBody: fmt.Sprintf(`{"status_code": 200, "body": {"five_hour": {"utilization": 20, "resets_at": %q}}}`, resetsAt),
		}
		handler, client, now, clockMu := setup(t, fixture)

		file := file
		file.OrganizationType = "claude_pro"
		first, err := handler.refreshQuotaReading(ctx, handler.newQuotaService(client), file, handler.loadPriorNormalizedQuota(ctx, authIndex))
		if err != nil {
			t.Fatal(err)
		}
		if err := handler.persistNormalizedQuotaSnapshot(ctx, first); err != nil {
			t.Fatal(err)
		}
		if first.Plan == nil || first.Plan.PlanType != "max" {
			t.Fatalf("first read plan = %+v, want max", first.Plan)
		}

		// Expire the cached Max plan: live profile returns Ultra, then /api/oauth/usage returns HTTP 429,
		// atomically publishing the provider pause and the cached Ultra profile plan.
		fixture.mu.Lock()
		fixture.profileResponseBody = `{"status_code": 200, "body": {"organization": {"rate_limit_tier": "default_claude_max_20x"}}}`
		fixture.usageResponseBody = `{"status_code": 429, "header": {"retry-after": ["60"]}, "body": {"type": "error", "error": {"type": "rate_limit_error", "message": "Rate limited"}}}`
		fixture.mu.Unlock()
		clockMu.Lock()
		*now = now.Add(QUOTA_CLAUDE_PROFILE_MAX_AGE + time.Second)
		clockMu.Unlock()

		staleMaxPrior := handler.loadPriorNormalizedQuota(ctx, authIndex)
		rateLimited, err := handler.refreshQuotaReading(ctx, handler.newQuotaService(client), file, staleMaxPrior)
		if err != nil {
			t.Fatal(err)
		}
		if rateLimited.Status != "stale" || rateLimited.Plan == nil || rateLimited.Plan.PlanType != "ultra" {
			t.Fatalf("rate-limited read = status:%q plan:%+v, want stale ultra", rateLimited.Status, rateLimited.Plan)
		}

		requestsBeforeDeferred := fixture.totalClaudeRequests()

		// A manual refresh inside the provider pause is deferred without upstream calls, keeps stale
		// usage windows from prior, and reflects the gate's cached Ultra plan without mutating prior.Plan.
		clockMu.Lock()
		*now = now.Add(time.Second)
		clockMu.Unlock()
		deferredManual, err := handler.refreshQuotaReading(ctx, handler.newQuotaService(client), file, staleMaxPrior)
		if err != nil {
			t.Fatal(err)
		}
		if !deferredManual.IsDeferred || deferredManual.Status != "stale" || deferredManual.ObservedAtMS != staleMaxPrior.ObservedAtMS ||
			len(deferredManual.Windows) != 1 || deferredManual.Plan == nil || deferredManual.Plan.PlanType != "ultra" {
			t.Fatalf("deferred manual read = deferred:%v status:%q observed_at_ms:%d windows:%d plan:%+v, want deferred stale ultra at %d with 1 window",
				deferredManual.IsDeferred, deferredManual.Status, deferredManual.ObservedAtMS, len(deferredManual.Windows), deferredManual.Plan, staleMaxPrior.ObservedAtMS)
		}
		if staleMaxPrior.Plan.PlanType != "max" {
			t.Fatalf("deferred read mutated staleMaxPrior.Plan: %+v", staleMaxPrior.Plan)
		}

		// After the provider pause expires, an automatic refresh still inside credential backoff is
		// also deferred and returns the cached Ultra plan without upstream calls.
		clockMu.Lock()
		*now = now.Add(QUOTA_RATE_LIMIT_PROVIDER_PAUSE + time.Second)
		clockMu.Unlock()
		deferredAuto, err := handler.refreshAutomaticQuotaReading(ctx, handler.newQuotaService(client), file, staleMaxPrior)
		if err != nil {
			t.Fatal(err)
		}
		if !deferredAuto.IsDeferred || deferredAuto.Status != "stale" || deferredAuto.Plan == nil || deferredAuto.Plan.PlanType != "ultra" {
			t.Fatalf("deferred automatic read = deferred:%v status:%q plan:%+v, want deferred stale ultra",
				deferredAuto.IsDeferred, deferredAuto.Status, deferredAuto.Plan)
		}

		requestsAfterDeferred := fixture.totalClaudeRequests()
		if requestsAfterDeferred != requestsBeforeDeferred {
			t.Fatalf("deferred reads sent upstream requests: before=%d after=%d", requestsBeforeDeferred, requestsAfterDeferred)
		}
	})

	t.Run("forgetExcept replacement during in-flight refresh drops stale completion", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		inFirstGrants := make(chan struct{})
		releaseFirstGrants := make(chan struct{})
		var grantsOnce, releaseOnce sync.Once
		releaseFirst := func() { releaseOnce.Do(func() { close(releaseFirstGrants) }) }
		fixture := &claudeRateLimitFixture{
			claudeRequests: map[string]int{},
			claudeURLs:     map[string]int{},
			codexReads:     map[string]int{},
			onGrantsRequest: func() {
				grantsOnce.Do(func() {
					close(inFirstGrants)
					<-releaseFirstGrants
				})
			},
		}
		handler, client, now, clockMu := setup(t, fixture)
		t.Cleanup(releaseFirst)

		fileA := management.AuthFile{ID: "c1", AuthIndex: authIndex, Name: "claude-a.json", Email: "a@example.com", Type: "claude", Provider: "claude"}
		fileB := management.AuthFile{ID: "c2", AuthIndex: authIndex, Name: "claude-b.json", Email: "b@example.com", Type: "claude", Provider: "claude"}

		type refreshResult struct {
			reading *quota.NormalizedQuota
			err     error
		}
		resACh := make(chan refreshResult, 1)
		go func() {
			reading, err := handler.refreshQuotaReading(ctx, handler.newQuotaService(client), fileA, handler.loadPriorNormalizedQuota(ctx, authIndex))
			resACh <- refreshResult{reading: reading, err: err}
		}()

		timer := time.NewTimer(5 * time.Second)
		defer timer.Stop()
		select {
		case <-inFirstGrants:
		case res := <-resACh:
			t.Fatalf("A finished before blocking in grants: err=%v reading=%+v", res.err, res.reading)
		case <-timer.C:
			t.Fatal("timed out waiting for A to block in grants")
		}

		// Reconcile replacement credential B while A is still in flight, then release A.
		handler.quotaReadGates.forgetExcept(map[string]management.AuthFile{authIndex: fileB})
		releaseFirst()
		select {
		case resA := <-resACh:
			if resA.err != nil {
				t.Fatalf("A refresh error: %v", resA.err)
			}
		case <-timer.C:
			cancel()
			t.Fatal("timed out waiting for A to finish")
		}

		// Next refresh for B—even with sparse identity metadata—must NOT reuse A's Max plan.
		fixture.mu.Lock()
		fixture.profileResponseBody = `{"status_code": 200, "body": {"account": {"has_claude_pro": true}}}`
		fixture.mu.Unlock()
		clockMu.Lock()
		*now = now.Add(time.Second)
		clockMu.Unlock()

		sparseB := management.AuthFile{AuthIndex: authIndex, Type: "claude", Provider: "claude"}
		resB, err := handler.refreshQuotaReading(ctx, handler.newQuotaService(client), sparseB, handler.loadPriorNormalizedQuota(ctx, authIndex))
		if err != nil {
			t.Fatal(err)
		}
		if resB.Plan == nil || resB.Plan.PlanType != "pro" {
			t.Fatalf("B after concurrent forgetExcept = %+v, want fresh pro (not A's max)", resB.Plan)
		}
		fixture.mu.Lock()
		profileCalls := fixture.claudeURLs[quota.ClaudeProfileURL]
		fixture.mu.Unlock()
		if profileCalls != 2 {
			t.Fatalf("profile requests = %d, want 2 (A and B both fetched profile)", profileCalls)
		}
	})

	t.Run("concurrent queued refresh before first persistence preserves newest plan", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		resetsAt := time.Now().Add(4 * time.Hour).UTC().Format(time.RFC3339)
		inFirstGrants := make(chan struct{})
		releaseFirstGrants := make(chan struct{})
		var once, releaseOnce sync.Once
		releaseFirst := func() { releaseOnce.Do(func() { close(releaseFirstGrants) }) }
		fixture := &claudeRateLimitFixture{
			claudeRequests:    map[string]int{},
			claudeURLs:        map[string]int{},
			codexReads:        map[string]int{},
			usageResponseBody: fmt.Sprintf(`{"status_code": 200, "body": {"five_hour": {"utilization": 15, "resets_at": %q}}}`, resetsAt),
			onGrantsRequest: func() {
				once.Do(func() {
					close(inFirstGrants)
					<-releaseFirstGrants
				})
			},
		}
		handler, client, now, clockMu := setup(t, fixture)
		t.Cleanup(releaseFirst)

		priorFirst := handler.loadPriorNormalizedQuota(ctx, authIndex)
		priorQueued := handler.loadPriorNormalizedQuota(ctx, authIndex)

		type refreshResult struct {
			reading *quota.NormalizedQuota
			err     error
		}
		firstCh := make(chan refreshResult, 1)
		go func() {
			reading, err := handler.refreshQuotaReading(ctx, handler.newQuotaService(client), file, priorFirst)
			firstCh <- refreshResult{reading: reading, err: err}
		}()

		waitTimer := time.NewTimer(5 * time.Second)
		defer waitTimer.Stop()
		select {
		case <-inFirstGrants:
		case res := <-firstCh:
			t.Fatalf("first refresh finished before grants request: err=%v reading=%+v", res.err, res.reading)
		case <-waitTimer.C:
			t.Fatal("timed out waiting for first refresh to reach grants request")
		}

		queuedCh := make(chan refreshResult, 1)
		go func() {
			reading, err := handler.refreshQuotaReading(ctx, handler.newQuotaService(client), file, priorQueued)
			queuedCh <- refreshResult{reading: reading, err: err}
		}()

		fixture.mu.Lock()
		fixture.usageResponseBody = fmt.Sprintf(`{"status_code": 200, "body": {"five_hour": {"utilization": 55, "resets_at": %q}}}`, resetsAt)
		fixture.mu.Unlock()
		clockMu.Lock()
		*now = now.Add(time.Second)
		clockMu.Unlock()
		releaseFirst()

		joinRefresh := func(label string, ch <-chan refreshResult) *quota.NormalizedQuota {
			t.Helper()
			joinTimer := time.NewTimer(5 * time.Second)
			defer joinTimer.Stop()
			select {
			case res := <-ch:
				if res.err != nil {
					t.Fatalf("%s error: %v", label, res.err)
				}
				return res.reading
			case <-joinTimer.C:
				cancel()
				t.Fatalf("timed out waiting for %s to finish", label)
				return nil
			}
		}
		firstReading := joinRefresh("first refresh", firstCh)
		queuedReading := joinRefresh("queued refresh", queuedCh)

		if err := handler.persistNormalizedQuotaSnapshot(ctx, queuedReading); err != nil {
			t.Fatal(err)
		}
		if err := handler.persistNormalizedQuotaSnapshot(ctx, firstReading); err != nil {
			t.Fatal(err)
		}

		if queuedReading.ObservedAtMS <= firstReading.ObservedAtMS {
			t.Fatalf("queued ObservedAtMS = %d, want > first ObservedAtMS %d", queuedReading.ObservedAtMS, firstReading.ObservedAtMS)
		}
		if queuedReading.Plan == nil || queuedReading.Plan.PlanType != "max" {
			t.Fatalf("queued concurrent read plan = %+v, want max", queuedReading.Plan)
		}
		if len(queuedReading.Windows) != 1 || queuedReading.Windows[0].UsedPercent == nil || *queuedReading.Windows[0].UsedPercent != 55 {
			t.Fatalf("queued concurrent read windows = %+v, want used_percent=55", queuedReading.Windows)
		}
		persisted := handler.loadPriorNormalizedQuota(ctx, authIndex)
		if persisted == nil || persisted.ObservedAtMS != queuedReading.ObservedAtMS ||
			persisted.Plan == nil || persisted.Plan.PlanType != "max" {
			t.Fatalf("persisted snapshot after concurrent refresh = %+v, want max at observed_at_ms=%d", persisted, queuedReading.ObservedAtMS)
		}
		fixture.mu.Lock()
		profileCalls := fixture.claudeURLs[quota.ClaudeProfileURL]
		usageCalls := fixture.claudeURLs[quota.ClaudeUsageURL]
		fixture.mu.Unlock()
		if profileCalls != 1 || usageCalls != 2 {
			t.Fatalf("Claude requests profile=%d usage=%d, want profile=1 usage=2", profileCalls, usageCalls)
		}
	})

	t.Run("HTTP refresh wire response preserves new plan across queued requests", func(t *testing.T) {
		reqCtx, cancelReqs := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancelReqs()
		resetsAt := time.Now().Add(4 * time.Hour).UTC().Format(time.RFC3339)
		inFirstGrants := make(chan struct{})
		releaseFirstGrants := make(chan struct{})
		secondLoadedPrior := make(chan struct{})
		var firstInGrants atomic.Bool
		var grantsOnce, secondOnce, releaseOnce sync.Once
		releaseFirst := func() { releaseOnce.Do(func() { close(releaseFirstGrants) }) }
		fixture := &claudeRateLimitFixture{
			claudeRequests:    map[string]int{},
			claudeURLs:        map[string]int{},
			codexReads:        map[string]int{},
			usageResponseBody: fmt.Sprintf(`{"status_code": 200, "body": {"five_hour": {"utilization": 20, "resets_at": %q}}}`, resetsAt),
			onGrantsRequest: func() {
				grantsOnce.Do(func() {
					firstInGrants.Store(true)
					close(inFirstGrants)
					<-releaseFirstGrants
				})
			},
		}
		handler, _, now, clockMu := setup(t, fixture)
		t.Cleanup(releaseFirst)
		baseNowFn := handler.nowFn
		handler.nowFn = func() time.Time {
			if firstInGrants.Load() {
				secondOnce.Do(func() { close(secondLoadedPrior) })
			}
			return baseNowFn()
		}

		postRefresh := func() *httptest.ResponseRecorder {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/management/quota/refresh", bytes.NewBufferString(`{"auth_index":"claude-1"}`)).WithContext(reqCtx)
			handler.refreshCredentialQuota(rec, req)
			return rec
		}

		assertWirePlanAndUsage := func(t *testing.T, label string, rawQuota map[string]any, wantUsedPercent float64) {
			t.Helper()
			for _, forbidden := range []string{"ClaudeProfileObserved", "claude_profile_observed"} {
				if _, exists := rawQuota[forbidden]; exists {
					t.Fatalf("%s: internal field %q leaked into wire JSON: %#v", label, forbidden, rawQuota)
				}
			}
			plan, ok := rawQuota["plan"].(map[string]any)
			if !ok {
				t.Fatalf("%s: wire plan = %#v, want object", label, rawQuota["plan"])
			}
			if plan["plan_type"] != "max" || plan["plan_label"] != "Claude Max" || plan["tier"] != "elite" {
				t.Fatalf("%s: wire plan = %#v, want max/Claude Max/elite", label, plan)
			}
			windows, ok := rawQuota["windows"].([]any)
			if !ok || len(windows) == 0 {
				t.Fatalf("%s: wire windows = %#v, want non-empty array", label, rawQuota["windows"])
			}
			foundFiveHour := false
			for _, item := range windows {
				win, ok := item.(map[string]any)
				if !ok {
					t.Fatalf("%s: wire window entry = %T, want object", label, item)
				}
				if win["id"] == "five_hour" {
					foundFiveHour = true
					used, ok := win["used_percent"].(float64)
					if !ok || used != wantUsedPercent {
						t.Fatalf("%s: wire five_hour used_percent = %#v, want %v", label, win["used_percent"], wantUsedPercent)
					}
				}
			}
			if !foundFiveHour {
				t.Fatalf("%s: wire windows missing five_hour: %#v", label, windows)
			}
		}

		firstRecCh := make(chan *httptest.ResponseRecorder, 1)
		go func() { firstRecCh <- postRefresh() }()

		firstTimer := time.NewTimer(5 * time.Second)
		defer firstTimer.Stop()
		select {
		case <-inFirstGrants:
		case rec := <-firstRecCh:
			t.Fatalf("first HTTP refresh finished before grants request: status=%d body=%s", rec.Code, rec.Body.String())
		case <-firstTimer.C:
			t.Fatal("timed out waiting for first HTTP refresh to reach grants request")
		}

		queuedRecCh := make(chan *httptest.ResponseRecorder, 1)
		go func() { queuedRecCh <- postRefresh() }()

		secondTimer := time.NewTimer(5 * time.Second)
		defer secondTimer.Stop()
		select {
		case <-secondLoadedPrior:
		case rec := <-queuedRecCh:
			t.Fatalf("queued HTTP refresh finished before reaching provider gate: status=%d body=%s", rec.Code, rec.Body.String())
		case <-secondTimer.C:
			t.Fatal("timed out waiting for queued HTTP refresh to load prior and enter gate")
		}
		fixture.mu.Lock()
		fixture.usageResponseBody = fmt.Sprintf(`{"status_code": 200, "body": {"five_hour": {"utilization": 65, "resets_at": %q}}}`, resetsAt)
		fixture.mu.Unlock()
		clockMu.Lock()
		*now = now.Add(time.Second)
		clockMu.Unlock()
		releaseFirst()

		joinHTTP := func(label string, ch <-chan *httptest.ResponseRecorder) *httptest.ResponseRecorder {
			t.Helper()
			joinTimer := time.NewTimer(5 * time.Second)
			defer joinTimer.Stop()
			select {
			case rec := <-ch:
				return rec
			case <-joinTimer.C:
				cancelReqs()
				t.Fatalf("timed out waiting for %s to finish", label)
				return nil
			}
		}
		firstRec := joinHTTP("first HTTP refresh", firstRecCh)
		queuedRec := joinHTTP("queued HTTP refresh", queuedRecCh)

		for _, check := range []struct {
			label           string
			rec             *httptest.ResponseRecorder
			wantUsedPercent float64
		}{
			{label: "first HTTP refresh", rec: firstRec, wantUsedPercent: 20},
			{label: "queued HTTP refresh", rec: queuedRec, wantUsedPercent: 65},
		} {
			if check.rec.Code != http.StatusOK {
				t.Fatalf("%s status = %d, want 200: %s", check.label, check.rec.Code, check.rec.Body.String())
			}
			var body struct {
				Status string         `json:"status"`
				Quota  map[string]any `json:"quota"`
			}
			if err := json.Unmarshal(check.rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("%s decode error: %v", check.label, err)
			}
			if body.Status != "ok" {
				t.Fatalf("%s body.status = %q, want ok", check.label, body.Status)
			}
			assertWirePlanAndUsage(t, check.label, body.Quota, check.wantUsedPercent)
		}

		overviewRec := httptest.NewRecorder()
		overviewReq := httptest.NewRequest(http.MethodGet, "/api/v1/management/quota", nil)
		handler.getQuotaOverview(overviewRec, overviewReq)
		if overviewRec.Code != http.StatusOK {
			t.Fatalf("overview status = %d, want 200: %s", overviewRec.Code, overviewRec.Body.String())
		}
		var overviewBody struct {
			Quotas []map[string]any `json:"quotas"`
		}
		if err := json.Unmarshal(overviewRec.Body.Bytes(), &overviewBody); err != nil {
			t.Fatalf("overview decode error: %v", err)
		}
		foundClaude := false
		for _, item := range overviewBody.Quotas {
			if item["auth_index"] == authIndex {
				foundClaude = true
				assertWirePlanAndUsage(t, "overview HTTP wire response", item, 65)
			}
		}
		if !foundClaude {
			t.Fatalf("overview response missing %s", authIndex)
		}

		fixture.mu.Lock()
		profileCalls := fixture.claudeURLs[quota.ClaudeProfileURL]
		usageCalls := fixture.claudeURLs[quota.ClaudeUsageURL]
		fixture.mu.Unlock()
		if profileCalls != 1 || usageCalls != 2 {
			t.Fatalf("Claude requests profile=%d usage=%d, want profile=1 usage=2", profileCalls, usageCalls)
		}
	})
}
