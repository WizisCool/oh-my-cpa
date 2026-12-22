package management

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// generationGateway models a gateway's /v8/management/config/config-version
// response and management routes. Every non-plugin /v0/management path answers 404.
type generationGateway struct {
	mu            sync.Mutex
	hasV8         bool
	configVersion string // body for config-version when hasV8 is true; defaults to "8"
	disabled      bool   // no v8 management tree: every management path answers 404
	probeErr      int    // status the probe answers when non-zero
	paths         []string
}

func (g *generationGateway) serve(writer http.ResponseWriter, request *http.Request) {
	g.mu.Lock()
	g.paths = append(g.paths, request.Method+" "+request.URL.Path)
	hasV8, configVersion, disabled, probeErr := g.hasV8, g.configVersion, g.disabled, g.probeErr
	g.mu.Unlock()
	writer.Header().Set("Content-Type", "application/json")
	if disabled || strings.HasPrefix(request.URL.Path, "/v8/") && !hasV8 {
		http.NotFound(writer, request)
		return
	}
	switch request.URL.Path {
	case "/v8/management/config/config-version":
		if probeErr != 0 {
			writer.WriteHeader(probeErr)
			return
		}
		if configVersion == "" {
			configVersion = "8"
		}
		_, _ = writer.Write([]byte(configVersion))
	case "/v8/management/observability/usage/queue":
		_, _ = writer.Write([]byte(`[{"model":"gpt"}]`))
	case "/v8/management/config.yaml":
		writer.Header().Set("Content-Type", "application/yaml")
		_, _ = writer.Write([]byte("config-version: 8\n"))
	default:
		http.NotFound(writer, request)
	}
}

func (g *generationGateway) seen() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.paths...)
}

func (g *generationGateway) set(hasV8 bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.hasV8 = hasV8
}

func isolateManagementCache(t *testing.T, client *Client) {
	t.Helper()
	client.forgetManagementV8()
	t.Cleanup(client.forgetManagementV8)
}

func newGenerationClient(t *testing.T, gateway *generationGateway) *Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(gateway.serve))
	t.Cleanup(server.Close)
	client, err := NewClient(server.URL, "management-secret", time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	isolateManagementCache(t, client)
	return client
}

func TestV8GatewayIsProbedOnceAndServedOnV8Routes(t *testing.T) {
	t.Parallel()
	gateway := &generationGateway{hasV8: true}
	client := newGenerationClient(t, gateway)

	if status := client.ManagementAPI(context.Background()); status != ManagementAPIV8 {
		t.Fatalf("ManagementAPI = %s", status)
	}
	records, _, err := client.UsageQueue(context.Background(), 5)
	if err != nil || len(records) != 1 {
		t.Fatalf("UsageQueue = %v, %v", records, err)
	}
	if _, _, err := client.UsageQueue(context.Background(), 5); err != nil {
		t.Fatal(err)
	}
	seen := gateway.seen()
	want := []string{
		"GET /v8/management/config/config-version",
		"GET /v8/management/observability/usage/queue",
		"GET /v8/management/observability/usage/queue",
	}
	if strings.Join(seen, "|") != strings.Join(want, "|") {
		t.Fatalf("requests = %v, want %v (one probe, then v8 routes only)", seen, want)
	}
}

// A gateway answering a non-8 config-version on /v8/management/config/config-version
// is refused before any operation reaches it, using only the v8 probe.
func TestUnsupportedConfigVersionIsRefusedBeforeAnyRequest(t *testing.T) {
	t.Parallel()
	gateway := &generationGateway{hasV8: true, configVersion: "7"}
	client := newGenerationClient(t, gateway)

	if _, _, err := client.UsageQueue(context.Background(), 1); !errors.Is(err, ErrManagementV8Required) {
		t.Fatalf("UsageQueue err = %v, want ErrManagementV8Required", err)
	}
	if _, err := client.ClientAPIKeys(context.Background()); !errors.Is(err, ErrManagementV8Required) {
		t.Fatalf("ClientAPIKeys err = %v, want ErrManagementV8Required", err)
	}
	if status := client.ManagementAPI(context.Background()); status != ManagementAPIUnsupported {
		t.Fatalf("ManagementAPI = %s", status)
	}
	want := "GET /v8/management/config/config-version"
	if seen := strings.Join(gateway.seen(), "|"); seen != want {
		t.Fatalf("only the v8 probe may reach an unsupported gateway, got %v", seen)
	}
}

// When /v8/management/config/config-version answers 404 (disabled management or
// absent v8 routes), the probe stops immediately without touching /v0/management
// and classifies the gateway as disabled.
func TestMissingV8ManagementRoutesAreReportedAsDisabled(t *testing.T) {
	t.Parallel()
	gateway := &generationGateway{hasV8: true, disabled: true}
	client := newGenerationClient(t, gateway)

	if status := client.ManagementAPI(context.Background()); status != ManagementAPIDisabled {
		t.Fatalf("ManagementAPI = %s, want disabled", status)
	}
	if _, _, err := client.UsageQueue(context.Background(), 1); !errors.Is(err, ErrManagementDisabled) {
		t.Fatalf("UsageQueue err = %v, want ErrManagementDisabled", err)
	}
	want := "GET /v8/management/config/config-version"
	if seen := strings.Join(gateway.seen(), "|"); seen != want {
		t.Fatalf("only the v8 probe may reach a gateway without v8 management, got %v", seen)
	}
}

// While the probe gets no answer, gated requests go straight through instead of
// each paying another probe first; the health status keeps re-asking.
func TestUndecidedProbeIsNotRepeatedPerRequest(t *testing.T) {
	t.Parallel()
	gateway := &generationGateway{hasV8: true, probeErr: http.StatusServiceUnavailable}
	client := newGenerationClient(t, gateway)

	for range 3 {
		if _, _, err := client.UsageQueue(context.Background(), 1); err != nil {
			t.Fatal(err)
		}
	}
	if count := strings.Count(strings.Join(gateway.seen(), "|"), "config-version"); count != 1 {
		t.Fatalf("gated requests re-probed an undecided gateway: %v", gateway.seen())
	}
	gateway.mu.Lock()
	gateway.probeErr = 0
	gateway.mu.Unlock()
	if status := client.ManagementAPI(context.Background()); status != ManagementAPIV8 {
		t.Fatalf("the health status must re-probe inside the undecided window, got %s", status)
	}
}

// A v8 route answering "missing" drops the cached answer, so a gateway whose v8
// management tree disappears behind the same URL is re-probed and then refused.
func TestMissingV8RouteForcesReprobe(t *testing.T) {
	t.Parallel()
	gateway := &generationGateway{hasV8: true}
	client := newGenerationClient(t, gateway)

	if _, _, err := client.UsageQueue(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	gateway.set(false)
	if _, _, err := client.UsageQueue(context.Background(), 1); !IsMissingCapability(err) {
		t.Fatalf("the first call after v8 routes disappear reports the missing route, got %v", err)
	}
	if _, _, err := client.UsageQueue(context.Background(), 1); !errors.Is(err, ErrManagementDisabled) {
		t.Fatalf("the next call must be refused by a fresh probe, got %v", err)
	}
	if count := strings.Count(strings.Join(gateway.seen(), "|"), "config-version"); count != 2 {
		t.Fatalf("expected a re-probe after the missing route, saw %d probes: %v", count, gateway.seen())
	}
}

func TestProbeRejectsCatchAllAndDoesNotCacheFailures(t *testing.T) {
	t.Parallel()
	catchAll := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		_, _ = writer.Write([]byte(`{}`))
	}))
	defer catchAll.Close()
	client, err := NewClient(catchAll.URL, "management-secret", time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	client.forgetManagementV8()
	t.Cleanup(client.forgetManagementV8)
	if hasV8, err := client.SupportsManagementV8(context.Background()); err != nil || hasV8 {
		t.Fatalf("a 2xx that is not config-version 8 must not count as v8: %v %v", hasV8, err)
	}

	gateway := &generationGateway{hasV8: true, probeErr: http.StatusUnauthorized}
	flaky := newGenerationClient(t, gateway)
	if status := flaky.ManagementAPI(context.Background()); status != ManagementAPIUnknown {
		t.Fatalf("an unauthorized probe is not an answer, got %s", status)
	}
	// An undecided probe lets the request through, so it fails with its own cause.
	var httpErr *HTTPError
	if _, _, err := flaky.UsageQueue(context.Background(), 1); errors.Is(err, ErrManagementV8Required) || errors.As(err, &httpErr) && httpErr.StatusCode == http.StatusUnauthorized {
		t.Fatalf("an undecided probe must not block the request: %v", err)
	}
	gateway.mu.Lock()
	gateway.probeErr = 0
	gateway.mu.Unlock()
	if hasV8, err := flaky.SupportsManagementV8(context.Background()); err != nil || !hasV8 {
		t.Fatalf("a failed probe must not be cached: %v %v", hasV8, err)
	}
}

// Every management client request path uses the /v8/management tree; no
// management client operation falls back to /v0/management.
func TestNoManagementClientRequestsUseV0(t *testing.T) {
	t.Parallel()
	gateway := &generationGateway{hasV8: true}
	client := newGenerationClient(t, gateway)
	_, _ = client.AuthFiles(context.Background())
	_, _, _ = client.Logs(context.Background(), LogsQuery{})
	_, _ = client.RequestErrorLogs(context.Background())
	_, _, _ = client.LatestVersion(context.Background())
	_, _, _ = client.ServerID(context.Background())
	_, _ = client.PluginList(context.Background())
	_, _ = client.PluginStore(context.Background(), false)
	_, _ = client.OAuthStatus(context.Background(), "state-1")
	_ = client.ResetQuota(context.Background(), "idx-1")
	_, _ = client.StoredConfigYAML(context.Background())
	_, _ = client.EditableConfigAPIKeys(context.Background(), ConfigFamilyCodex)
	_, _ = client.EditableOpenAICompatibility(context.Background())
	for _, path := range gateway.seen() {
		if !strings.Contains(path, " /v8/management/") {
			t.Errorf("%s left the v8 tree", path)
		}
	}
}

func TestV8GateCoalescesConcurrentProbesAndPreservesKeyIsolation(t *testing.T) {
	t.Parallel()
	var (
		probeStarted = make(chan struct{})
		releaseProbe = make(chan struct{})
		releaseOnce  sync.Once
		once         sync.Once
		validProbes  atomic.Int64
		otherProbes  atomic.Int64
	)
	unblockProbe := func() { releaseOnce.Do(func() { close(releaseProbe) }) }
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/v8/management/config/config-version" {
			http.NotFound(writer, request)
			return
		}
		if request.Header.Get("Authorization") == "Bearer key-valid" {
			validProbes.Add(1)
			once.Do(func() { close(probeStarted) })
			select {
			case <-releaseProbe:
			case <-request.Context().Done():
				return
			}
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte("8"))
			return
		}
		otherProbes.Add(1)
		writer.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(server.Close)
	t.Cleanup(unblockProbe)

	validClientA, err := NewClient(server.URL, "key-valid", 2*time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	validClientB, err := NewClient(server.URL, "key-valid", 2*time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	wrongClient, err := NewClient(server.URL, "key-wrong", 2*time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	isolateManagementCache(t, validClientA)

	// Start 6 concurrent probes sharing the same gateway + key, plus 1 caller
	// that cancels mid-flight (must not cancel the shared probe for the rest).
	cancelCtx, cancelWaiter := context.WithCancel(context.Background())
	cancelErrCh := make(chan error, 1)
	go func() {
		_, err := validClientA.SupportsManagementV8(cancelCtx)
		cancelErrCh <- err
	}()
	select {
	case <-probeStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for initial v8 probe")
	}

	var wg sync.WaitGroup
	errs := make(chan error, 6)
	for i := range 6 {
		wg.Add(1)
		c := validClientA
		if i%2 == 1 {
			c = validClientB
		}
		go func(client *Client) {
			defer wg.Done()
			ok, err := client.SupportsManagementV8(context.Background())
			if err != nil {
				errs <- err
				return
			}
			if !ok {
				errs <- errors.New("expected v8 support")
			}
		}(c)
	}

	// Wait deterministically until all 7 callers (1 cancelled + 6 coalesced) have
	// joined the in-flight probe before cancelling the initiator or releasing CPA.
	flightKey := validClientA.cacheScope() + "\x00" + strconv.FormatUint(validClientA.managementV8Gen(), 10)
	waitDeadline := time.Now().Add(2 * time.Second)
	for {
		apiSupportCache.flights.mu.Lock()
		waiters := 0
		if call := apiSupportCache.flights.calls[flightKey]; call != nil {
			waiters = call.waiters
		}
		apiSupportCache.flights.mu.Unlock()
		if waiters == 7 {
			break
		}
		if time.Now().After(waitDeadline) {
			t.Fatalf("timed out waiting for coalesced v8 probe waiters: got %d, want 7", waiters)
		}
		time.Sleep(time.Millisecond)
	}

	// Distinct management key must not share the valid key's in-flight probe.
	otherDone := make(chan ManagementAPIStatus, 1)
	go func() {
		otherDone <- wrongClient.ManagementAPI(context.Background())
	}()
	select {
	case status := <-otherDone:
		if status != ManagementAPIUnknown {
			t.Fatalf("wrong-key probe status = %s, want unknown", status)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("wrong-key probe blocked on valid-key in-flight probe")
	}
	if got := otherProbes.Load(); got != 1 {
		t.Fatalf("wrong-key probe count = %d, want 1", got)
	}

	// Cancel the first waiter while the other 6 remain waiting.
	cancelWaiter()
	select {
	case err := <-cancelErrCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled waiter err = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancelled waiter did not return")
	}

	unblockProbe()
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("coalesced v8 probe failed: %v", err)
	}
	if got := validProbes.Load(); got != 1 {
		t.Fatalf("valid-key config-version probes = %d, want 1", got)
	}
}

func TestV8GateDoesNotEvictOnExpectedV8DomainNotFound(t *testing.T) {
	t.Parallel()
	var (
		mu             sync.Mutex
		configVerCalls int
		dropV8Tree     bool
	)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		mu.Lock()
		isDropped := dropV8Tree
		if request.URL.Path == "/v8/management/config/config-version" {
			configVerCalls++
		}
		mu.Unlock()
		if isDropped {
			http.NotFound(writer, request)
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		switch {
		case request.URL.Path == "/v8/management/config/config-version":
			_, _ = writer.Write([]byte("8"))
		case strings.HasPrefix(request.URL.Path, "/v8/management/config/"):
			// CPA v8 normal unset optional config path response.
			writer.WriteHeader(http.StatusNotFound)
			_, _ = writer.Write([]byte(`{"error":"not_found"}`))
		case request.URL.Path == "/v8/management/routing/session-affinity":
			writer.WriteHeader(http.StatusNotFound)
			_, _ = writer.Write([]byte(`{"error":"auth not found"}`))
		case request.URL.Path == "/v8/management/plugins":
			_, _ = writer.Write([]byte(`{"plugins":[]}`))
		case strings.HasPrefix(request.URL.Path, "/v8/management/plugins/"):
			writer.WriteHeader(http.StatusNotFound)
			_, _ = writer.Write([]byte(`{"error":"plugin_not_found"}`))
		case request.URL.Path == "/v8/management/observability/usage/queue":
			_, _ = writer.Write([]byte(`[]`))
		default:
			http.NotFound(writer, request)
		}
	}))
	t.Cleanup(server.Close)

	client, err := NewClient(server.URL, "management-secret", time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	isolateManagementCache(t, client)

	// Initial probe caches ManagementAPIV8.
	if ok, err := client.SupportsManagementV8(context.Background()); err != nil || !ok {
		t.Fatalf("SupportsManagementV8 = (%t, %v), want (true, nil)", ok, err)
	}

	// Expected v8 404 responses for unset config sections, unknown credentials,
	// and unknown plugins must NOT evict the cached v8 probe.
	for _, family := range ConfigKeyFamilies {
		if entries, err := client.EditableConfigAPIKeys(context.Background(), family); err != nil || len(entries) != 0 {
			t.Fatalf("EditableConfigAPIKeys(%s) = (%v, %v), want empty nil", family, entries, err)
		}
	}
	if _, err := client.EditableOpenAICompatibility(context.Background()); err != nil {
		t.Fatalf("EditableOpenAICompatibility failed: %v", err)
	}
	if _, err := client.OAuthModelAliases(context.Background()); err != nil {
		t.Fatalf("OAuthModelAliases failed: %v", err)
	}
	if _, err := client.OAuthExcludedModels(context.Background()); err != nil {
		t.Fatalf("OAuthExcludedModels failed: %v", err)
	}
	if _, err := client.OAuthRequestScopedErrors(context.Background()); err != nil {
		t.Fatalf("OAuthRequestScopedErrors failed: %v", err)
	}
	if _, err := client.ReleaseSessionAffinity(context.Background(), SessionAffinityReleaseSelector{AuthIndex: "missing"}); !errors.Is(err, ErrSessionAffinityCredentialNotFound) {
		t.Fatalf("ReleaseSessionAffinity err = %v, want ErrSessionAffinityCredentialNotFound", err)
	}
	if _, err := client.FetchPluginQuota(context.Background(), "missing-plugin", "idx-1"); !IsMissingCapability(err) {
		t.Fatalf("FetchPluginQuota err = %v, want missing capability", err)
	}
	if _, _, err := client.UsageQueue(context.Background(), 1); err != nil {
		t.Fatalf("UsageQueue failed: %v", err)
	}
	mu.Lock()
	afterExpected404s := configVerCalls
	mu.Unlock()
	if afterExpected404s != 1 {
		t.Fatalf("expected v8 domain 404s triggered re-probe: config-version calls = %d, want 1", afterExpected404s)
	}

	// Real rollback (plain 404 on a v8 route) MUST still evict and force a re-probe.
	mu.Lock()
	dropV8Tree = true
	mu.Unlock()
	if _, _, err := client.UsageQueue(context.Background(), 1); !IsMissingCapability(err) {
		t.Fatalf("first call after v8 removal = %v, want missing capability", err)
	}
	if _, _, err := client.UsageQueue(context.Background(), 1); !errors.Is(err, ErrManagementDisabled) {
		t.Fatalf("second call after v8 removal = %v, want ErrManagementDisabled", err)
	}
	mu.Lock()
	afterRollback := configVerCalls
	mu.Unlock()
	if afterRollback != 2 {
		t.Fatalf("expected rollback to trigger one re-probe: config-version calls = %d, want 2", afterRollback)
	}
}

func TestV8GateConfigETagCheckExtendsSupportTTL(t *testing.T) {
	t.Parallel()
	const strongTag = `"1111111111111111111111111111111111111111111111111111111111111111"`
	var configVerCalls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/v8/management/config/config-version" {
			http.NotFound(writer, request)
			return
		}
		configVerCalls.Add(1)
		if request.Header.Get("If-None-Match") == strongTag {
			writer.Header().Set("ETag", strongTag)
			writer.WriteHeader(http.StatusNotModified)
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		writer.Header().Set("ETag", strongTag)
		_, _ = writer.Write([]byte("8"))
	}))
	t.Cleanup(server.Close)

	client, err := NewClient(server.URL, "management-secret", time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	isolateManagementCache(t, client)

	if ok, err := client.SupportsManagementV8(context.Background()); err != nil || !ok {
		t.Fatalf("SupportsManagementV8 = (%t, %v), want (true, nil)", ok, err)
	}
	// Backdate cached expiry to near-expiry, then run ConfigETagCheck -> 304
	// should slide expiresAt forward without issuing a separate probe.
	nearExpiry := time.Now().Add(time.Second)
	apiSupportCache.Lock()
	apiSupportCache.entries[client.baseURL] = apiSupportEntry{status: ManagementAPIV8, expiresAt: nearExpiry}
	apiSupportCache.Unlock()

	res, err := client.ConfigETagCheck(context.Background(), strongTag)
	if err != nil || !res.Reliable || res.Changed {
		t.Fatalf("ConfigETagCheck = (%+v, %v), want reliable unchanged", res, err)
	}
	apiSupportCache.Lock()
	extended := apiSupportCache.entries[client.baseURL].expiresAt
	apiSupportCache.Unlock()
	if !extended.After(nearExpiry.Add(time.Minute)) {
		t.Fatalf("ConfigETagCheck 304 did not extend v8 TTL: before=%v after=%v", nearExpiry, extended)
	}
	if got := configVerCalls.Load(); got != 2 {
		t.Fatalf("config-version calls = %d, want 2 (initial probe + conditional check)", got)
	}
}
