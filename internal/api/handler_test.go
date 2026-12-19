package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/auth"
	"github.com/oh-my-cpa/oh-my-cpa/internal/config"
	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/discovery"
	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/crypto"
	"github.com/oh-my-cpa/oh-my-cpa/internal/release"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
)

var apiTestDBCounter atomic.Uint64

func apiMemoryDSN() string {
	return fmt.Sprintf("file:omc_api_%d?mode=memory&cache=shared", apiTestDBCounter.Add(1))
}

func testHandler(t *testing.T, basePath string) *Handler {
	t.Helper()
	db, err := repository.Open(context.Background(), apiMemoryDSN())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	cipher, err := crypto.New("01234567890123456789012345678901")
	if err != nil {
		t.Fatal(err)
	}
	authManager, err := auth.New("management-secret", basePath, "")
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(config.Config{BasePath: basePath, Version: "test"}, repository.New(db), cipher, nil, authManager)
	zeroDelay := time.Duration(0)
	handler.claudeResetGrantsDelay = &zeroDelay
	return handler
}

func TestRouterSeparatesSPAFromAPIAndRedirectsBasePath(t *testing.T) {
	t.Parallel()
	handler := testHandler(t, "/omc")
	server := httptest.NewServer(handler.Router())
	defer server.Close()

	client := &http.Client{CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Get(server.URL + "/omc")
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusPermanentRedirect {
		t.Fatalf("/omc status = %d, want 308", response.StatusCode)
	}
	if location := response.Header.Get("Location"); location != "/omc/" {
		t.Fatalf("redirect location = %q", location)
	}
	response.Body.Close()

	response, err = http.Get(server.URL + "/omc/some/route")
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK {
		t.Fatalf("SPA status = %d", response.StatusCode)
	}
	if contentType := response.Header.Get("Content-Type"); !strings.HasPrefix(contentType, "text/html") {
		t.Fatalf("SPA content type = %q", contentType)
	}
	body, readErr := io.ReadAll(response.Body)
	response.Body.Close()
	if readErr != nil {
		t.Fatal(readErr)
	}
	// The whole document, not a prefix: the runtime config sits after the installable-app and
	// theme preamble, whose length is the document's business rather than this assertion's.
	if !strings.Contains(string(body), `"basePath":"/omc"`) && !strings.Contains(string(body), `basePath: "/omc"`) {
		t.Fatalf("SPA did not include runtime base path: %.512s", body)
	}

	// The application API is protected, while the static shell remains public.
	response, err = http.Get(server.URL + "/omc/api/v1/not-found")
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated API status = %d, want 401", response.StatusCode)
	}
	var payload map[string]any
	if err := json.NewDecoder(response.Body).Decode(&payload); err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if _, ok := payload["error"]; !ok {
		t.Fatalf("unauthenticated API payload = %#v", payload)
	}

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	authenticatedClient := &http.Client{Jar: jar}
	loginResponse, err := authenticatedClient.Post(server.URL+"/omc/api/auth/login", "application/json", bytes.NewBufferString(`{"password":"management-secret"}`))
	if err != nil {
		t.Fatal(err)
	}
	if loginResponse.StatusCode != http.StatusOK {
		t.Fatalf("login status = %d, want 200", loginResponse.StatusCode)
	}
	if cookie := loginResponse.Header.Get("Set-Cookie"); !strings.Contains(cookie, "omc_session=") || !strings.Contains(cookie, "HttpOnly") || !strings.Contains(cookie, "SameSite=Strict") {
		t.Fatalf("session cookie attributes = %q", cookie)
	}
	if strings.Contains(loginResponse.Header.Get("Set-Cookie"), "Secure") {
		t.Fatalf("local HTTP session unexpectedly marked Secure: %q", loginResponse.Header.Get("Set-Cookie"))
	}
	if cache := loginResponse.Header.Get("Cache-Control"); cache != "no-store" {
		t.Fatalf("login cache-control = %q", cache)
	}
	loginResponse.Body.Close()
	if expires := loginResponse.Cookies()[0].Expires; expires.After(time.Now().Add(auth.SessionLifetime)) {
		t.Fatalf("ordinary session cookie expires %v, beyond the %v session", expires, auth.SessionLifetime)
	}

	// Asking to stay signed in is the only thing that buys the long session.
	remembered, err := http.Post(server.URL+"/omc/api/auth/login", "application/json", bytes.NewBufferString(`{"password":"management-secret","remember":true}`))
	if err != nil {
		t.Fatal(err)
	}
	remembered.Body.Close()
	if remembered.StatusCode != http.StatusOK || len(remembered.Cookies()) != 1 {
		t.Fatalf("remembered login = %d with %d cookies", remembered.StatusCode, len(remembered.Cookies()))
	}
	if expires := remembered.Cookies()[0].Expires; expires.Before(time.Now().Add(auth.RememberedSessionLifetime - time.Minute)) {
		t.Fatalf("remembered session cookie expires %v, want about %v from now", expires, auth.RememberedSessionLifetime)
	}

	sessionResponse, err := authenticatedClient.Get(server.URL + "/omc/api/auth/session")
	if err != nil {
		t.Fatal(err)
	}
	if sessionResponse.StatusCode != http.StatusOK {
		t.Fatalf("session status = %d, want 200", sessionResponse.StatusCode)
	}
	if cache := sessionResponse.Header.Get("Cache-Control"); cache != "no-store" {
		t.Fatalf("session cache-control = %q", cache)
	}
	var sessionPayload map[string]bool
	if err := json.NewDecoder(sessionResponse.Body).Decode(&sessionPayload); err != nil {
		t.Fatal(err)
	}
	sessionResponse.Body.Close()
	if !sessionPayload["authenticated"] {
		t.Fatalf("session payload = %#v", sessionPayload)
	}

	response, err = authenticatedClient.Get(server.URL + "/omc/api/v1/not-found")
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("authenticated API miss status = %d, want 404", response.StatusCode)
	}
	if err := json.NewDecoder(response.Body).Decode(&payload); err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if _, ok := payload["error"]; !ok {
		t.Fatalf("authenticated API miss payload = %#v", payload)
	}

	invalidCookieRequest, err := http.NewRequest(http.MethodGet, server.URL+"/omc/api/v1/not-found", nil)
	if err != nil {
		t.Fatal(err)
	}
	invalidCookieRequest.AddCookie(&http.Cookie{Name: "omc_session", Value: "invalid"})
	invalidCookieResponse, err := http.DefaultClient.Do(invalidCookieRequest)
	if err != nil {
		t.Fatal(err)
	}
	if invalidCookieResponse.StatusCode != http.StatusUnauthorized {
		t.Fatalf("invalid-cookie API status = %d, want 401", invalidCookieResponse.StatusCode)
	}
	invalidCookieResponse.Body.Close()

	logoutResponse, err := authenticatedClient.Post(server.URL+"/omc/api/auth/logout", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	if logoutResponse.StatusCode != http.StatusOK {
		t.Fatalf("logout status = %d, want 200", logoutResponse.StatusCode)
	}
	if cache := logoutResponse.Header.Get("Cache-Control"); cache != "no-store" {
		t.Fatalf("logout cache-control = %q", cache)
	}
	logoutResponse.Body.Close()
	response, err = authenticatedClient.Get(server.URL + "/omc/api/v1/not-found")
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("post-logout API status = %d, want 401", response.StatusCode)
	}
	response.Body.Close()

	response, err = http.Get(server.URL + "/omc/assets/does-not-exist.js")
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("asset miss status = %d, want 404", response.StatusCode)
	}
	response.Body.Close()

	// A missing icon must stop at the static handler. If it falls through to
	// the SPA fallback, the browser receives index.html with a 200 response and
	// reports a broken provider icon instead of a missing asset.
	response, err = http.Get(server.URL + "/omc/lobe-icons/does-not-exist.svg")
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("missing lobe icon status = %d, want 404", response.StatusCode)
	}
	if contentType := response.Header.Get("Content-Type"); strings.HasPrefix(contentType, "text/html") {
		t.Fatalf("missing lobe icon content type = %q, want non-HTML", contentType)
	}
	response.Body.Close()

	headResponse, err := http.Head(server.URL + "/omc/")
	if err != nil {
		t.Fatal(err)
	}
	if headResponse.StatusCode != http.StatusOK {
		t.Fatalf("SPA HEAD status = %d, want 200", headResponse.StatusCode)
	}
	headResponse.Body.Close()
}

func TestResourceResponseDoesNotExposeCredentialBearingURLs(t *testing.T) {
	t.Parallel()
	cipher, err := crypto.New("01234567890123456789012345678901")
	if err != nil {
		t.Fatal(err)
	}
	cpaServer := newFakeCPA(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/v8/management/credentials":
			_, _ = writer.Write([]byte(`{"files":[]}`))
		case "/v8/management/config/api-keys/codex":
			_, _ = writer.Write([]byte(`[{"name":"codex-1","base-url":"https://user:password@provider.example.test/api","proxy-url":"socks5://proxy-user:proxy-password@proxy.example.test:1080","keys":[{"api-key":"sk-codex"}]}]`))
		case "/v8/management/config/api-keys/openai-compatibility":
			_, _ = writer.Write([]byte(`[]`))
		default:
			if strings.HasPrefix(request.URL.Path, "/v8/management/config/api-keys/") {
				_, _ = writer.Write([]byte(`[]`))
				return
			}
			writer.WriteHeader(http.StatusNotFound)
		}
	}))
	defer cpaServer.Close()
	client, err := management.NewClient(cpaServer.URL, "management-secret", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	resources, _, err := discovery.NewDiscoverer(cipher).Discover(context.Background(), client, "default")
	if err != nil {
		t.Fatal(err)
	}
	serialized, err := json.Marshal(toResourceResponse(resources[0]))
	if err != nil {
		t.Fatal(err)
	}
	text := string(serialized)
	for _, secret := range []string{"user", "password", "proxy-user", "proxy-password"} {
		if strings.Contains(text, secret) {
			t.Fatalf("resource response contains credential %q: %s", secret, text)
		}
	}
	if !strings.Contains(text, `"proxy_configured":"true"`) || strings.Contains(text, "proxy_url") {
		t.Fatalf("resource response proxy metadata = %s", text)
	}
}

func TestHTTPSSessionCookieIsSecure(t *testing.T) {
	t.Parallel()
	manager, err := auth.New("test-management-key", "/omc", "https://example.test/omc")
	if err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	if err := manager.Issue(response, auth.SessionLifetime); err != nil {
		t.Fatal(err)
	}
	if cookie := response.Header().Get("Set-Cookie"); !strings.Contains(cookie, "Secure") {
		t.Fatalf("HTTPS session cookie is not Secure: %q", cookie)
	}
}

func TestRootBasePathServesAPIAtRoot(t *testing.T) {
	t.Parallel()
	handler := testHandler(t, "")
	request := httptest.NewRequest(http.MethodGet, "/api/healthz", nil)
	response := httptest.NewRecorder()
	handler.Router().ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("root health status = %d", response.Code)
	}
}

func TestProtectedMutationRequiresSameOrigin(t *testing.T) {
	t.Parallel()
	handler := testHandler(t, "/omc")
	server := httptest.NewServer(handler.Router())
	defer server.Close()
	client := signedInClient(t, server.URL+"/omc/api/auth/login", "management-secret")
	request, err := http.NewRequest(http.MethodPost, server.URL+"/omc/api/v1/instances/default/discover", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Origin", "https://attacker.example")
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin mutation status = %d, want 403", response.StatusCode)
	}
	response.Body.Close()
}

func TestInjectRuntimeConfigReplacesTemplateScript(t *testing.T) {
	t.Parallel()
	input := `<html><head><script>if (!window.__OMCPA_CONFIG__) { window.__OMCPA_CONFIG__ = {basePath: "/omc"}; }</script></head></html>`
	output, err := injectRuntimeConfig(input, config.Config{BasePath: "/nested/omc"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(output, "window.__OMCPA_CONFIG__") != 1 {
		t.Fatalf("config declaration count in output = %d: %s", strings.Count(output, "window.__OMCPA_CONFIG__"), output)
	}
	if !strings.Contains(output, `<base href="/nested/omc/">`) {
		t.Fatalf("missing base tag: %s", output)
	}
	if !strings.Contains(output, `"demo":false`) {
		t.Fatalf("a self-hosted page must declare that it is not the demo: %s", output)
	}
}

// The reading language a deployment configured travels with the document, so the sign-in page a
// visitor who has made no request of their own already reads in it.
func TestInjectRuntimeConfigCarriesTheDeploymentLanguage(t *testing.T) {
	t.Parallel()
	input := `<html><head><script>if (!window.__OMCPA_CONFIG__) { window.__OMCPA_CONFIG__ = {}; }</script></head></html>`
	output, err := injectRuntimeConfig(input, config.Config{DefaultLanguage: "en"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output, `"defaultLanguage":"en"`) {
		t.Fatalf("configured language missing from the injected configuration: %s", output)
	}
}

// The console marks itself as a demonstration from the injected configuration
// rather than from an API call, so the marker is right in the first frame and a
// visitor never sees a non-demo layout flash before it.
func TestInjectRuntimeConfigMarksTheDemo(t *testing.T) {
	t.Parallel()
	input := `<html><head><script>if (!window.__OMCPA_CONFIG__) { window.__OMCPA_CONFIG__ = {basePath: "/omc"}; }</script></head></html>`
	output, err := injectRuntimeConfig(input, config.Config{BasePath: "/", IsDemoMode: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output, `"demo":true`) {
		t.Fatalf("demo flag missing from the injected configuration: %s", output)
	}
	if !strings.Contains(output, `"basePath":""`) {
		t.Fatalf("the demo serves at the site root: %s", output)
	}
}

type bootstrapTestRelease struct {
	ReleaseManager
	blockCh chan struct{}
	entered chan struct{}
	done    chan struct{}
	wg      sync.WaitGroup
	count   int64
}

func (r *bootstrapTestRelease) Status(context.Context, string, string) (release.ProductStatus, error) {
	return release.ProductStatus{}, nil
}

func (r *bootstrapTestRelease) Stargazers(context.Context, bool) (int64, bool) {
	r.wg.Add(1)
	defer r.wg.Done()
	if r.entered != nil {
		select {
		case r.entered <- struct{}{}:
		default:
		}
	}
	if r.blockCh != nil {
		<-r.blockCh
	}
	if r.done != nil {
		select {
		case r.done <- struct{}{}:
		default:
		}
	}
	return r.count, true
}

func TestSPABootstrapDeadlineAndNormalCompletion(t *testing.T) {
	t.Parallel()

	// 1. Normal completion control: authenticated HTML embeds completed preferences + repository stars.
	normalHandler := testHandler(t, "/omc")
	normalHandler.release = &bootstrapTestRelease{count: 42}
	normalServer := httptest.NewServer(normalHandler.Router())
	defer normalServer.Close()
	normalClient := signedInClient(t, normalServer.URL+"/omc/api/auth/login", "management-secret")

	resp, err := normalClient.Get(normalServer.URL + "/omc/dashboard")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("normal bootstrap status = %d, want 200", resp.StatusCode)
	}
	if got := resp.Header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("normal bootstrap Cache-Control = %q, want no-store", got)
	}
	html := string(body)
	if !strings.Contains(html, "window.__OMCPA_BOOTSTRAP__") || !strings.Contains(html, `"stargazers_count":42`) || !strings.Contains(html, `"preferences"`) {
		t.Fatalf("normal bootstrap missing expected embedded DTO fields: %.1024s", html)
	}

	// 2. Blocked Stargazers worker: HTML returns within spaBootstrapTimeout before release,
	// includes completed fields, and late worker exit cannot mutate the returned snapshot.
	blockCh := make(chan struct{})
	var releaseOnce sync.Once
	releaseWorker := func() { releaseOnce.Do(func() { close(blockCh) }) }

	stub := &bootstrapTestRelease{
		blockCh: blockCh,
		entered: make(chan struct{}, 4),
		count:   999,
	}
	timeoutHandler := testHandler(t, "/omc")
	timeoutHandler.release = stub
	timeoutServer := httptest.NewServer(timeoutHandler.Router())
	// Release the blocked worker BEFORE timeoutServer.Close() runs in LIFO defer order
	// so server shutdown cannot hang on an in-flight handler if a timeout assertion fails.
	defer timeoutServer.Close()
	defer releaseWorker()
	timeoutClient := signedInClient(t, timeoutServer.URL+"/omc/api/auth/login", "management-secret")

	reqCtx, cancelReq := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancelReq()
	httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodGet, timeoutServer.URL+"/omc/dashboard", nil)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	resp, err = timeoutClient.Do(httpReq)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("GET /omc/dashboard failed or exceeded independent 3s timeout: %v", err)
	}
	body, err = io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("timeout bootstrap status = %d, want 200", resp.StatusCode)
	}
	if got := resp.Header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("timeout bootstrap Cache-Control = %q, want no-store", got)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("authenticated HTML waited past bootstrap deadline: %v", elapsed)
	}
	timeoutHTML := string(body)
	if !strings.Contains(timeoutHTML, "window.__OMCPA_BOOTSTRAP__") || !strings.Contains(timeoutHTML, `"preferences"`) || !strings.Contains(timeoutHTML, `"updates"`) {
		t.Fatalf("timeout bootstrap missing completed fields: %.1024s", timeoutHTML)
	}
	if strings.Contains(timeoutHTML, `"stargazers_count":999`) {
		t.Fatalf("blocked worker should not have populated stargazers_count before release")
	}

	// Also verify buildSPABootstrap directly returns an immutable snapshot within an
	// independent deadline when the late worker is blocked.
	req := httptest.NewRequest(http.MethodGet, "/omc/dashboard", nil)
	for _, c := range timeoutClient.Jar.Cookies(resp.Request.URL) {
		req.AddCookie(c)
	}
	snapCh := make(chan *spaBootstrapPayload, 1)
	go func() {
		snapCh <- timeoutHandler.buildSPABootstrap(req, "/dashboard")
	}()
	var snap *spaBootstrapPayload
	select {
	case snap = <-snapCh:
	case <-time.After(3 * time.Second):
		t.Fatal("buildSPABootstrap waited past independent 3s deadline on blocked worker")
	}
	if snap == nil || snap.Preferences == nil || snap.Repository != nil {
		t.Fatalf("expected frozen snapshot with preferences and nil repository, got %+v", snap)
	}
	for range 2 {
		select {
		case <-stub.entered:
		case <-time.After(2 * time.Second):
			t.Fatal("blocked stargazer worker did not enter")
		}
	}
	releaseWorker()
	workersDone := make(chan struct{})
	go func() {
		stub.wg.Wait()
		close(workersDone)
	}()
	select {
	case <-workersDone:
	case <-time.After(2 * time.Second):
		t.Fatal("blocked stargazer workers did not exit after release")
	}
	if snap.Repository != nil {
		t.Fatalf("late worker mutated returned bootstrap snapshot: %+v", snap.Repository)
	}
}
