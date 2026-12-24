package api

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/auth"
	"github.com/oh-my-cpa/oh-my-cpa/internal/config"
	"github.com/oh-my-cpa/oh-my-cpa/internal/crypto"
	"github.com/oh-my-cpa/oh-my-cpa/internal/domain"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
)

func TestTieredPrivateHTTPCachingAndSecretBoundaries(t *testing.T) {
	t.Parallel()
	const managementKey = "cache-test-mgmt-secret"
	cpaServer := newFakeCPA(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/v8/management/config":
			writer.Header().Set("ETag", `"cfg-v1"`)
			_, _ = writer.Write([]byte(`{"access":{"api-keys":["sk-caller-secret-001"]},"api-keys":{"codex":[{"name":"codex-a","base-url":"https://` + "fixture-user:fixture-pass" + `@api.example.invalid/v1?api_key=secret-qs","headers":{"Authorization":"Bearer hdr-secret-001"},"keys":[{"api-key":"sk-provider-secret-001"}]}],"claude":[],"gemini":[],"vertex":[],"aistudio":[],"iflow":[],"openai-compatibility":[]}}`))
		case "/v8/management/config/api-keys/codex":
			writer.Header().Set("ETag", `"codex-v1"`)
			_, _ = writer.Write([]byte(`[{"name":"codex-a","base-url":"https://` + "fixture-user:fixture-pass" + `@api.example.invalid/v1?api_key=secret-qs","headers":{"Authorization":"Bearer hdr-secret-001"},"keys":[{"api-key":"sk-provider-secret-001"}]}]`))
		case "/v8/management/credentials":
			_, _ = writer.Write([]byte(`{"files":[{"id":"auth-1","auth_index":"a1","type":"codex","provider":"codex","status":"ok","account_type":"oauth"}]}`))
		case "/v8/management/observability/usage/api-keys":
			_, _ = writer.Write([]byte(`{}`))
		case "/v8/management/plugins":
			_, _ = writer.Write([]byte(`{"plugins_enabled":true,"plugins":[]}`))
		default:
			if strings.HasPrefix(request.URL.Path, "/v8/management/config/api-keys/") {
				writer.Header().Set("ETag", `"fam-v1"`)
				_, _ = writer.Write([]byte(`[]`))
				return
			}
			writer.WriteHeader(http.StatusNotFound)
		}
	}))
	defer cpaServer.Close()

	db, err := repository.Open(context.Background(), apiMemoryDSN())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	repo := repository.New(db)
	cipher, err := crypto.New("01234567890123456789012345678901")
	if err != nil {
		t.Fatal(err)
	}
	ciphertext, nonce, err := cipher.Encrypt([]byte(managementKey))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := repo.UpsertInstance(context.Background(), domain.CPAInstance{
		ID: "default", Name: "Cache CPA", BaseURL: cpaServer.URL,
		ManagementKeyCiphertext: ciphertext, ManagementKeyNonce: nonce,
		Status: "ok", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	authManager, err := auth.New(managementKey, "/omc", "")
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(config.Config{BasePath: "/omc", Version: "test-cache", RequestTimeout: 2 * time.Second}, repo, cipher, nil, authManager)
	server := httptest.NewServer(handler.Router())
	defer server.Close()

	clientA := signedInClient(t, server.URL+"/omc/api/auth/login", managementKey)
	clientB := signedInClient(t, server.URL+"/omc/api/auth/login", managementKey)

	// Tier 1: Strictly secret-free read endpoints emit private, no-cache + Vary: Cookie + strong ETag
	// and serve 304 Not Modified to the same authenticated session while isolating distinct sessions.
	cacheablePaths := []string{
		"/omc/api/v1/preferences",
		"/omc/api/v1/preferences/omc_token_style",
		"/omc/api/v1/exchange-rates",
		"/omc/api/v1/fonts",
		"/omc/api/v1/custom-icons",
		"/omc/api/v1/management/overview",
		"/omc/api/v1/management/identity-directory",
		"/omc/api/v1/management/auth-files",
		"/omc/api/v1/management/plugins",
		"/omc/api/v1/management/providers",
		"/omc/api/v1/management/api-keys",
		"/omc/api/v1/management/system/updates",
		"/omc/api/v1/management/system/repository",
		"/omc/api/v1/usage/facets?from=1700000000000&to=1700086400000",
	}
	for _, path := range cacheablePaths {
		t.Run("private-cache:"+path, func(t *testing.T) {
			resp1, err := clientA.Get(server.URL + path)
			if err != nil {
				t.Fatal(err)
			}
			body1, _ := io.ReadAll(resp1.Body)
			resp1.Body.Close()
			if resp1.StatusCode != http.StatusOK {
				t.Fatalf("GET %s = %d %s", path, resp1.StatusCode, body1)
			}
			if cc := resp1.Header.Get("Cache-Control"); cc != "private, no-cache" {
				t.Fatalf("GET %s Cache-Control = %q, want private, no-cache", path, cc)
			}
			if !strings.Contains(strings.ToLower(strings.Join(resp1.Header.Values("Vary"), ",")), "cookie") {
				t.Fatalf("GET %s Vary = %v, want Cookie", path, resp1.Header.Values("Vary"))
			}
			etagA := resp1.Header.Get("ETag")
			if etagA == "" || !strings.HasPrefix(etagA, `"`) || !strings.HasSuffix(etagA, `"`) {
				t.Fatalf("GET %s ETag = %q, want quoted strong ETag", path, etagA)
			}

			// Same session with matching ETag receives 304 Not Modified with empty body
			// and preserves Vary: Cookie and Vary: Accept-Encoding (RFC 9110 §15.4.5).
			req304, _ := http.NewRequest(http.MethodGet, server.URL+path, nil)
			req304.Header.Set("If-None-Match", etagA)
			resp304, err := clientA.Do(req304)
			if err != nil {
				t.Fatal(err)
			}
			body304, _ := io.ReadAll(resp304.Body)
			resp304.Body.Close()
			if resp304.StatusCode != http.StatusNotModified || len(body304) != 0 {
				t.Fatalf("GET %s revalidation = %d len=%d, want 304 empty body", path, resp304.StatusCode, len(body304))
			}
			vary304 := strings.ToLower(strings.Join(resp304.Header.Values("Vary"), ","))
			if !strings.Contains(vary304, "cookie") || !strings.Contains(vary304, "accept-encoding") {
				t.Fatalf("GET %s 304 Vary = %v, want Cookie and Accept-Encoding", path, resp304.Header.Values("Vary"))
			}

			// Quoted ETag containing commas and `*` must NOT match as a wildcard.
			reqQuotedComma, _ := http.NewRequest(http.MethodGet, server.URL+path, nil)
			reqQuotedComma.Header.Set("If-None-Match", `"a,*,b"`)
			respQuotedComma, err := clientA.Do(reqQuotedComma)
			if err != nil {
				t.Fatal(err)
			}
			respQuotedComma.Body.Close()
			if respQuotedComma.StatusCode != http.StatusOK {
				t.Fatalf("GET %s quoted-comma If-None-Match returned %d, want 200", path, respQuotedComma.StatusCode)
			}

			// Per RFC 9110 §8.8.3, backslashes inside entity-tags are ordinary characters,
			// so `"\", <etagA>` must split into two tags and match <etagA> -> 304.
			reqBackslashTag, _ := http.NewRequest(http.MethodGet, server.URL+path, nil)
			reqBackslashTag.Header.Set("If-None-Match", `"\`+`", `+etagA)
			respBackslashTag, err := clientA.Do(reqBackslashTag)
			if err != nil {
				t.Fatal(err)
			}
			respBackslashTag.Body.Close()
			if respBackslashTag.StatusCode != http.StatusNotModified {
				t.Fatalf("GET %s backslash-tag If-None-Match returned %d, want 304", path, respBackslashTag.StatusCode)
			}

			// Weakened proxy ETag (`W/"..."`) also matches for reverse-proxy compatibility.
			reqWeak, _ := http.NewRequest(http.MethodGet, server.URL+path, nil)
			reqWeak.Header.Set("If-None-Match", "W/"+etagA)
			respWeak, err := clientA.Do(reqWeak)
			if err != nil {
				t.Fatal(err)
			}
			respWeak.Body.Close()
			if respWeak.StatusCode != http.StatusNotModified {
				t.Fatalf("GET %s weak ETag revalidation = %d, want 304", path, respWeak.StatusCode)
			}

			// Distinct authenticated session sending clientA's ETag must NOT get 304.
			reqB, _ := http.NewRequest(http.MethodGet, server.URL+path, nil)
			reqB.Header.Set("If-None-Match", etagA)
			respB, err := clientB.Do(reqB)
			if err != nil {
				t.Fatal(err)
			}
			respB.Body.Close()
			if respB.StatusCode != http.StatusOK {
				t.Fatalf("cross-session ETag on %s returned %d, want 200", path, respB.StatusCode)
			}
			if etagB := respB.Header.Get("ETag"); etagB == "" || etagB == etagA {
				t.Fatalf("cross-session ETag on %s collided: A=%q B=%q", path, etagA, etagB)
			}
		})
	}

	// Mutation invalidation: updating a preference must produce a new ETag and return 200.
	prefResp1, _ := clientA.Get(server.URL + "/omc/api/v1/preferences")
	prefETag1 := prefResp1.Header.Get("ETag")
	prefResp1.Body.Close()
	putResp, putPayload := doJSON(t, clientA, http.MethodPut, server.URL+"/omc/api/v1/preferences/omc_token_style", `"full"`)
	if putResp.StatusCode != http.StatusOK || putResp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("PUT preference = %d CC=%q body=%s", putResp.StatusCode, putResp.Header.Get("Cache-Control"), putPayload)
	}
	reqAfterMut, _ := http.NewRequest(http.MethodGet, server.URL+"/omc/api/v1/preferences", nil)
	reqAfterMut.Header.Set("If-None-Match", prefETag1)
	respAfterMut, err := clientA.Do(reqAfterMut)
	if err != nil {
		t.Fatal(err)
	}
	afterBody, _ := io.ReadAll(respAfterMut.Body)
	respAfterMut.Body.Close()
	if respAfterMut.StatusCode != http.StatusOK || !strings.Contains(string(afterBody), `"full"`) || respAfterMut.Header.Get("ETag") == prefETag1 {
		t.Fatalf("preference after mutation = %d ETag=%q (old %q) body=%s", respAfterMut.StatusCode, respAfterMut.Header.Get("ETag"), prefETag1, afterBody)
	}

	// Ordinary sanitized provider responses must strip custom headers and URL credentials before caching.
	provResp, provBody := getJSON(t, clientA, server.URL+"/omc/api/v1/management/providers")
	if provResp.StatusCode != http.StatusOK {
		t.Fatalf("GET providers = %d %s", provResp.StatusCode, provBody)
	}
	for _, secret := range []string{"sk-provider-secret-001", "hdr-secret-001", "fixture-user:fixture-pass", "secret-qs"} {
		if strings.Contains(string(provBody), secret) {
			t.Fatalf("sanitized provider response leaked %q: %s", secret, provBody)
		}
	}

	// Playground transcripts/presets must stay strictly no-store on both single-key reads
	// and unfiltered list reads when present, while filtered core reads stay cacheable.
	putPGResp, putPGBody := doJSON(t, clientA, http.MethodPut, server.URL+"/omc/api/v1/preferences/playground_session", `{"turns":[{"id":"t1"}]}`)
	if putPGResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT playground_session = %d %s", putPGResp.StatusCode, putPGBody)
	}
	pgKeyResp, _ := getJSON(t, clientA, server.URL+"/omc/api/v1/preferences/playground_session")
	if pgKeyResp.Header.Get("Cache-Control") != "no-store" || pgKeyResp.Header.Get("ETag") != "" {
		t.Fatalf("GET playground_session must stay no-store, got CC=%q ETag=%q", pgKeyResp.Header.Get("Cache-Control"), pgKeyResp.Header.Get("ETag"))
	}
	pgListResp, _ := getJSON(t, clientA, server.URL+"/omc/api/v1/preferences")
	if pgListResp.Header.Get("Cache-Control") != "no-store" || pgListResp.Header.Get("ETag") != "" {
		t.Fatalf("unfiltered GET preferences carrying playground_session must stay no-store, got CC=%q ETag=%q", pgListResp.Header.Get("Cache-Control"), pgListResp.Header.Get("ETag"))
	}
	coreListResp, _ := getJSON(t, clientA, server.URL+"/omc/api/v1/preferences?exclude=playground_session,playground_presets")
	if coreListResp.Header.Get("Cache-Control") != "private, no-cache" || coreListResp.Header.Get("ETag") == "" {
		t.Fatalf("core GET preferences excluding playground keys must be cacheable, got CC=%q ETag=%q", coreListResp.Header.Get("Cache-Control"), coreListResp.Header.Get("ETag"))
	}

	// Tier 0: Secret-bearing and auth endpoints must stay strictly Cache-Control: no-store without ETag.
	noStorePaths := []string{
		"/omc/api/auth/session",
		"/omc/api/healthz",
		"/omc/api/v1/management/cpa-credential",
		"/omc/api/v1/management/providers?include_keys=true",
		"/omc/api/v1/management/api-keys?include_keys=true",
	}
	for _, path := range noStorePaths {
		t.Run("no-store:"+path, func(t *testing.T) {
			resp, err := clientA.Get(server.URL + path)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if cc := resp.Header.Get("Cache-Control"); cc != "no-store" {
				t.Fatalf("GET %s Cache-Control = %q, want no-store", path, cc)
			}
			if etag := resp.Header.Get("ETag"); etag != "" {
				t.Fatalf("GET %s must not emit cache ETag, got %q", path, etag)
			}
		})
	}
}
