package management

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func newOAuthCatalogClient(t *testing.T, files, aliases string, aliasStatus int) (*Client, *atomic.Int64) {
	t.Helper()
	aliasReads := &atomic.Int64{}
	server := newV8Server(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/v8/management/credentials":
			_, _ = fmt.Fprintf(writer, `{"files":%s}`, files)
		case "/v8/management/credentials/models":
			_, _ = writer.Write([]byte(`{"models":[{"id":"gemini-3.8-flash"}]}`))
		case "/v8/management/config/oauth/model-alias":
			aliasReads.Add(1)
			writer.WriteHeader(aliasStatus)
			_, _ = writer.Write([]byte(aliases))
		default:
			if strings.HasPrefix(request.URL.Path, "/v8/management/config/api-keys/") {
				_, _ = writer.Write([]byte(`[]`))
				return
			}
			_, _ = writer.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(server.Close)
	client, err := NewClient(server.URL, "fixture-key", time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	return client, aliasReads
}

func TestOAuthCatalogAppliesCredentialModelAliases(t *testing.T) {
	t.Parallel()
	// A credential's own aliases live only in its file, which the management list
	// does not project. Without them the hidden upstream is never billable, and a
	// price for the model CPA actually reports cannot be saved.
	const defaultFiles = `[{"name":"workbuddy.json","provider":"workbuddy","models":[{"id":"deepseek-v4.1-flash"}]}]`
	const credentialFile = `{"access":"secret","model_aliases":[{"name":"deepseek-v4.1-flash-sg","alias":"deepseek-v4.1-flash","display-name":"deepseek-v4.1-flash","force-mapping":true}]}`
	for _, test := range []struct {
		name     string
		files    string
		provider string
		download string
		// downloads overrides the payload for named credentials, so a sibling can
		// state no aliases of its own.
		downloads map[string]string
		status    int
		// wantRefused asserts the snapshot is refused, so the last complete catalog
		// and its rates stay published.
		wantRefused bool
		wantModels  map[string]string
		wantRoutes  []ConfiguredModelRoute
	}{
		{
			name: "credential alias", provider: `{}`, download: credentialFile, status: http.StatusOK,
			wantModels: map[string]string{"deepseek-v4.1-flash": "deepseek-v4.1-flash-sg", "deepseek-v4.1-flash-sg": "deepseek-v4.1-flash-sg"},
			wantRoutes: []ConfiguredModelRoute{{CallPoint: "deepseek-v4.1-flash", UpstreamModel: "deepseek-v4.1-flash-sg"}},
		},
		{
			// Credential rules are resolved first, so they win a shared call point.
			name: "credential alias before provider alias", provider: `{"workbuddy":[{"name":"deepseek-v4.1-pro","alias":"deepseek-v4.1-flash"}]}`, download: credentialFile, status: http.StatusOK,
			wantModels: map[string]string{"deepseek-v4.1-flash": "deepseek-v4.1-flash-sg", "deepseek-v4.1-flash-sg": "deepseek-v4.1-flash-sg"},
			wantRoutes: []ConfiguredModelRoute{{CallPoint: "deepseek-v4.1-flash", UpstreamModel: "deepseek-v4.1-flash-sg"}},
		},
		{
			// A rule one credential stores never retargets its sibling's call point.
			name: "sibling credential keeps its own target",
			files: `[{"name":"aliased.json","provider":"workbuddy","models":[{"id":"deepseek-v4.1-flash"}]},` +
				`{"name":"plain.json","provider":"workbuddy","models":[{"id":"deepseek-v4.1-flash"}]}]`,
			provider: `{}`, download: credentialFile, status: http.StatusOK,
			downloads:  map[string]string{"plain.json": `{}`},
			wantModels: map[string]string{"deepseek-v4.1-flash": "", "deepseek-v4.1-flash-sg": "deepseek-v4.1-flash-sg"},
			wantRoutes: []ConfiguredModelRoute{{CallPoint: "deepseek-v4.1-flash", UpstreamModel: "deepseek-v4.1-flash-sg"}, {CallPoint: "deepseek-v4.1-flash", UpstreamModel: "deepseek-v4.1-flash"}},
		},
		{
			// An unreadable credential file is a failed source: publishing without it
			// would prune the hidden upstream and retire its rate.
			name: "unreadable credential file", provider: `{}`, download: `{"error":"unavailable"}`, status: http.StatusServiceUnavailable,
			wantRefused: true,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			files := test.files
			if files == "" {
				files = defaultFiles
			}
			server := newV8Server(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				writer.Header().Set("Content-Type", "application/json")
				switch request.URL.Path {
				case "/v8/management/credentials":
					_, _ = writer.Write([]byte(`{"files":` + files + `}`))
				case "/v8/management/credentials/download":
					name := request.URL.Query().Get("name")
					if name == "" {
						t.Error("downloaded an unnamed credential")
					}
					payload, overridden := test.downloads[name]
					if !overridden {
						payload = test.download
					}
					writer.WriteHeader(test.status)
					_, _ = writer.Write([]byte(payload))
				case "/v8/management/config/oauth/model-alias":
					_, _ = writer.Write([]byte(test.provider))
				default:
					if strings.HasPrefix(request.URL.Path, "/v8/management/config/api-keys/") {
						_, _ = writer.Write([]byte(`[]`))
						return
					}
					_, _ = writer.Write([]byte(`{}`))
				}
			}))
			t.Cleanup(server.Close)
			client, err := NewClient(server.URL, "fixture-key", time.Second, false)
			if err != nil {
				t.Fatal(err)
			}
			snapshot, err := client.ListConfiguredModelSnapshot(context.Background())
			if test.wantRefused {
				if err == nil || snapshot.Models != nil {
					t.Fatalf("published a catalog without the credential's aliases: %+v, %v", snapshot, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("credential aliases failed the catalog: %v", err)
			}
			if !reflect.DeepEqual(snapshot.Models, test.wantModels) {
				t.Fatalf("catalog=%v, want=%v", snapshot.Models, test.wantModels)
			}
			if len(snapshot.Providers) != 1 {
				t.Fatalf("providers=%+v", snapshot.Providers)
			}
			provider := snapshot.Providers[0]
			if !reflect.DeepEqual(provider.Routes, test.wantRoutes) {
				t.Fatalf("routes=%+v, want=%+v", provider.Routes, test.wantRoutes)
			}
			if !reflect.DeepEqual(provider.Models, []string{"deepseek-v4.1-flash"}) {
				t.Fatalf("invented callable upstream: %+v", provider.Models)
			}
			wantPricing := []string{"deepseek-v4.1-flash"}
			for _, route := range test.wantRoutes {
				if route.UpstreamModel != route.CallPoint {
					wantPricing = append(wantPricing, route.UpstreamModel)
				}
			}
			if !reflect.DeepEqual(provider.ListPricingModelIDs(), slices.Compact(wantPricing)) {
				t.Fatalf("pricing membership=%v, want=%v", provider.ListPricingModelIDs(), wantPricing)
			}
		})
	}
}

func TestOAuthCatalogKeepsReportedModelsWhenTheReadBudgetIsSpent(t *testing.T) {
	t.Parallel()
	// A reported model list is membership the gateway already answered for, so an
	// exhausted enrichment budget may drop the optional alias read but never the
	// models themselves.
	files := []AuthFile{}
	for index := range MODEL_PROVENANCE_READ_LIMIT + 1 {
		files = append(files, AuthFile{Name: fmt.Sprintf("scale-%d.json", index), Provider: "grok"})
	}
	files = append(files, AuthFile{Name: "inline.json", Provider: "grok", Models: []AuthModel{{ID: "inline-model"}}})
	encoded, err := json.Marshal(files)
	if err != nil {
		t.Fatal(err)
	}
	client, _ := newOAuthCatalogClient(t, string(encoded), `{}`, http.StatusOK)
	snapshot, err := client.ListConfiguredModelProvenance(context.Background())
	if err == nil {
		t.Fatal("an exhausted budget must stay partial")
	}
	if snapshot.Models["inline-model"] != "inline-model" {
		t.Fatalf("exhausted budget discarded reported membership: %v", snapshot.Models)
	}
}

func TestOAuthCatalogRetainsBillableUpstreamModels(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name    string
		files   string
		aliases string
		want    map[string]string
	}{
		{"replacement alias", `[{"provider":"antigravity","models":[{"id":"gemini-3.8-flash"}]}]`, `{"antigravity":[{"name":"gemini-3.8-flash-high","alias":"gemini-3.8-flash","fork":false}]}`, map[string]string{"gemini-3.8-flash": "gemini-3.8-flash-high", "gemini-3.8-flash-high": "gemini-3.8-flash-high"}},
		{"forked alias", `[{"provider":"antigravity","models":[{"id":"gemini-3.8-flash"},{"id":"gemini-3.8-flash-high"}]}]`, `{"antigravity":[{"name":"gemini-3.8-flash-high","alias":"gemini-3.8-flash","fork":true}]}`, map[string]string{"gemini-3.8-flash": "gemini-3.8-flash-high", "gemini-3.8-flash-high": "gemini-3.8-flash-high"}},
		{"fetched credential models", `[{"name":"antigravity.json","type":" Antigravity "}]`, `{"antigravity":[{"name":"gemini-3.8-flash-high","alias":"gemini-3.8-flash"}]}`, map[string]string{"gemini-3.8-flash": "gemini-3.8-flash-high", "gemini-3.8-flash-high": "gemini-3.8-flash-high"}},
		{"inactive rules", `[{"provider":"antigravity","models":[{"id":"other"}]}]`, `{"antigravity":[{"name":"gemini-3.8-flash-high","alias":"gemini-3.8-flash"}],"codex":[{"name":"gpt-5","alias":"fast"}]}`, map[string]string{"other": "other"}},
		{"disabled credential", `[{"provider":"antigravity","disabled":true,"models":[{"id":"gemini-3.8-flash"}]}]`, `{"antigravity":[{"name":"gemini-3.8-flash-high","alias":"gemini-3.8-flash"}]}`, map[string]string{}},
		{"provider scoped conflicts", `[{"provider":"claude","models":[{"id":"fast"}]},{"provider":"codex","models":[{"id":"fast"}]}]`, `{"claude":[{"name":"claude-sonnet","alias":"fast"}],"codex":[{"name":"gpt-5","alias":"fast"}]}`, map[string]string{"fast": "", "claude-sonnet": "claude-sonnet", "gpt-5": "gpt-5"}},
		{"case insensitive alias", `[{"provider":"Antigravity","models":[{"id":"GEMINI-3.8-FLASH"}]}]`, `{"antigravity":[{"name":"gemini-3.8-flash-high","alias":"gemini-3.8-flash"}]}`, map[string]string{"GEMINI-3.8-FLASH": "gemini-3.8-flash-high", "gemini-3.8-flash-high": "gemini-3.8-flash-high"}},
		{"case-only alias", `[{"provider":"zai","models":[{"id":"GLM-5"}]}]`, `{"zai":[{"name":"glm-5","alias":"GLM-5","fork":false}]}`, map[string]string{"GLM-5": "glm-5", "glm-5": "glm-5"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			client, aliasReads := newOAuthCatalogClient(t, test.files, test.aliases, http.StatusOK)
			snapshot, err := client.ListConfiguredModelSnapshot(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(snapshot.Models, test.want) {
				t.Fatalf("catalog=%v, want=%v", snapshot.Models, test.want)
			}
			wantReads := int64(1)
			if test.name == "disabled credential" {
				wantReads = 0
			}
			if aliasReads.Load() != wantReads {
				t.Fatalf("alias reads=%d, want=%d", aliasReads.Load(), wantReads)
			}
			for _, provider := range snapshot.Providers {
				if test.name == "replacement alias" {
					if got := provider.ListPricingModelIDs(); !reflect.DeepEqual(got, []string{"gemini-3.8-flash", "gemini-3.8-flash-high"}) {
						t.Fatalf("missing pricing membership: %v", got)
					}
					if !reflect.DeepEqual(provider.Models, []string{"gemini-3.8-flash"}) {
						t.Fatalf("invented callable upstream: %+v", provider)
					}
					if !reflect.DeepEqual(provider.Routes, []ConfiguredModelRoute{{CallPoint: "gemini-3.8-flash", UpstreamModel: "gemini-3.8-flash-high"}}) {
						t.Fatalf("lost routing identity: %+v", provider.Routes)
					}
				}
			}
		})
	}
}

func TestOAuthCatalogRefusesUnreadableAliasRules(t *testing.T) {
	t.Parallel()
	client, _ := newOAuthCatalogClient(t, `[{"provider":"antigravity","models":[{"id":"gemini-3.8-flash"}]}]`, `{"error":"fixture failure"}`, http.StatusServiceUnavailable)
	snapshot, err := client.ListConfiguredModelSnapshot(context.Background())
	if err == nil || snapshot.Models != nil {
		t.Fatalf("published partial catalog: %+v, %v", snapshot, err)
	}
	var httpErr *HTTPError
	if !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("alias read failure lost classification: %v", err)
	}
}

// catalogTransportFunc observes dispatch even when net/http would reject an
// already-cancelled request before it could reach the test server.
type catalogTransportFunc func(*http.Request) (*http.Response, error)

func (transport catalogTransportFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return transport(request)
}

func TestOAuthCatalogCancellationStopsCredentialDiscovery(t *testing.T) {
	t.Parallel()
	for _, isProvenance := range []bool{false, true} {
		t.Run(fmt.Sprintf("provenance=%t", isProvenance), func(t *testing.T) {
			files := []AuthFile{}
			for index := range 32 {
				files = append(files, AuthFile{Name: fmt.Sprintf("scale-%d.json", index), Provider: "grok"})
			}
			files = append(files, AuthFile{Provider: "codex", Models: []AuthModel{{ID: "inline-model"}}})
			encoded, err := json.Marshal(files)
			if err != nil {
				t.Fatal(err)
			}
			client, _ := newOAuthCatalogClient(t, string(encoded), `{}`, http.StatusOK)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var modelReads atomic.Int64
			transport := client.httpClient.Transport
			client.httpClient.Transport = catalogTransportFunc(func(request *http.Request) (*http.Response, error) {
				if request.URL.Path == "/v8/management/credentials/models" {
					modelReads.Add(1)
					cancel()
					return nil, ctx.Err()
				}
				return transport.RoundTrip(request)
			})
			var snapshot ConfiguredModelSnapshot
			if isProvenance {
				snapshot, err = client.ListConfiguredModelProvenance(ctx)
			} else {
				snapshot, err = client.ListConfiguredModelSnapshot(ctx)
			}
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("lost cancellation: %v", err)
			}
			if reads := modelReads.Load(); reads == 0 || reads > credentialCatalogSweepConcurrency {
				t.Fatalf("dispatched %d credential reads after cancellation; want at most one in-flight wave (<= %d)", reads, credentialCatalogSweepConcurrency)
			}
			if isProvenance {
				if snapshot.Models["inline-model"] != "inline-model" {
					t.Fatal("cancellation discarded already-known inline membership")
				}
			} else if snapshot.Models != nil || snapshot.Providers != nil {
				t.Fatal("pricing must refuse the entire incomplete catalog")
			}
		})
	}
}

func TestOAuthCatalogStripsCredentialPrefixAndReadsHyphenatedAliases(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name           string
		files          string
		providerRules  string
		credentialFile string
		wantModels     map[string]string
		wantRoutes     []ConfiguredModelRoute
		wantPricingIDs []string
	}{
		{
			name:           "prefixed call points resolve provider alias and bare upstream",
			files:          `[{"name":"antigravity.json","provider":"antigravity","models":[{"id":"team/gemini-4-hydrogen"},{"id":"team/claude-opus-4-6"}]}]`,
			providerRules:  `{"antigravity":[{"name":"gemini-4-hydrogen-xhigh","alias":"gemini-4-hydrogen"}]}`,
			credentialFile: `{"prefix":"team"}`,
			wantModels: map[string]string{
				"team/gemini-4-hydrogen":  "gemini-4-hydrogen-xhigh",
				"gemini-4-hydrogen-xhigh": "gemini-4-hydrogen-xhigh",
				"team/claude-opus-4-6":    "claude-opus-4-6",
				"claude-opus-4-6":         "claude-opus-4-6",
			},
			wantRoutes: []ConfiguredModelRoute{
				{UpstreamModel: "gemini-4-hydrogen-xhigh", CallPoint: "team/gemini-4-hydrogen"},
				{UpstreamModel: "claude-opus-4-6", CallPoint: "team/claude-opus-4-6"},
			},
			wantPricingIDs: []string{"claude-opus-4-6", "gemini-4-hydrogen-xhigh", "team/claude-opus-4-6", "team/gemini-4-hydrogen"},
		},
		{
			name:           "hyphenated credential model-aliases are honored",
			files:          `[{"name":"workbuddy.json","provider":"workbuddy","models":[{"id":"deepseek-v4.1-flash"}]}]`,
			providerRules:  `{}`,
			credentialFile: `{"model-aliases":[{"name":"deepseek-v4.1-flash-sg","alias":"deepseek-v4.1-flash"}]}`,
			wantModels: map[string]string{
				"deepseek-v4.1-flash":    "deepseek-v4.1-flash-sg",
				"deepseek-v4.1-flash-sg": "deepseek-v4.1-flash-sg",
			},
			wantRoutes: []ConfiguredModelRoute{
				{UpstreamModel: "deepseek-v4.1-flash-sg", CallPoint: "deepseek-v4.1-flash"},
			},
			wantPricingIDs: []string{"deepseek-v4.1-flash", "deepseek-v4.1-flash-sg"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := newV8Server(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				writer.Header().Set("Content-Type", "application/json")
				switch request.URL.Path {
				case "/v8/management/credentials":
					_, _ = writer.Write([]byte(`{"files":` + tc.files + `}`))
				case "/v8/management/credentials/download":
					_, _ = writer.Write([]byte(tc.credentialFile))
				case "/v8/management/config/oauth/model-alias":
					_, _ = writer.Write([]byte(tc.providerRules))
				default:
					if strings.HasPrefix(request.URL.Path, "/v8/management/config/api-keys/") {
						_, _ = writer.Write([]byte(`[]`))
						return
					}
					_, _ = writer.Write([]byte(`{}`))
				}
			}))
			t.Cleanup(server.Close)
			client, err := NewClient(server.URL, "fixture-key", time.Second, false)
			if err != nil {
				t.Fatal(err)
			}
			snapshot, err := client.ListConfiguredModelSnapshot(context.Background())
			if err != nil {
				t.Fatalf("ListConfiguredModelSnapshot failed: %v", err)
			}
			if !reflect.DeepEqual(snapshot.Models, tc.wantModels) {
				t.Fatalf("models = %v, want %v", snapshot.Models, tc.wantModels)
			}
			if len(snapshot.Providers) != 1 {
				t.Fatalf("providers = %+v", snapshot.Providers)
			}
			provider := snapshot.Providers[0]
			if !reflect.DeepEqual(provider.Routes, tc.wantRoutes) {
				t.Fatalf("routes = %+v, want %+v", provider.Routes, tc.wantRoutes)
			}
			if got := provider.ListPricingModelIDs(); !reflect.DeepEqual(got, tc.wantPricingIDs) {
				t.Fatalf("pricing ids = %v, want %v", got, tc.wantPricingIDs)
			}
		})
	}
}

func TestOAuthCatalogWatermarkCacheSkipsUnchangedCredentials(t *testing.T) {
	t.Parallel()
	const fleetSize = 120

	var (
		mu            sync.Mutex
		files         = make([]AuthFile, fleetSize)
		downloads     = make(map[string]string, fleetSize)
		modelsByName  = make(map[string]string, fleetSize)
		configETag    = `"etag-v1"`
		failModelsFor string
		modelReads    atomic.Int64
		downloadReads atomic.Int64
		blockSlowOnce atomic.Bool
		slowStarted   = make(chan struct{})
		slowRelease   = make(chan struct{})
	)
	for i := range fleetSize {
		name := fmt.Sprintf("acct-%03d.json", i)
		files[i] = AuthFile{
			Name:      name,
			AuthIndex: fmt.Sprintf("idx-%03d", i),
			Provider:  "codex",
			UpdatedAt: json.RawMessage(`"2026-04-01T00:00:00Z"`),
		}
		downloads[name] = `{"prefix":"team"}`
		modelsByName[name] = `{"models":[{"id":"team/gpt-5"}]}`
	}

	server := newV8Server(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/v8/management/credentials":
			mu.Lock()
			snapshot := slices.Clone(files)
			mu.Unlock()
			_ = json.NewEncoder(writer).Encode(map[string]any{"files": snapshot})
		case "/v8/management/config/oauth/model-alias":
			mu.Lock()
			etag := configETag
			mu.Unlock()
			writer.Header().Set("ETag", etag)
			_, _ = writer.Write([]byte(`{}`))
		case "/v8/management/credentials/models":
			name := request.URL.Query().Get("name")
			modelReads.Add(1)
			if name == "acct-000.json" && blockSlowOnce.CompareAndSwap(true, false) {
				close(slowStarted)
				<-slowRelease
			}
			mu.Lock()
			shouldFail := failModelsFor == name
			body := modelsByName[name]
			mu.Unlock()
			if shouldFail {
				writer.WriteHeader(http.StatusServiceUnavailable)
				_, _ = writer.Write([]byte(`{"error":"temporary"}`))
				return
			}
			if body == "" {
				body = `{"models":[{"id":"team/gpt-5"}]}`
			}
			_, _ = writer.Write([]byte(body))
		case "/v8/management/credentials/download":
			name := request.URL.Query().Get("name")
			downloadReads.Add(1)
			mu.Lock()
			body := downloads[name]
			mu.Unlock()
			if body == "" {
				body = `{}`
			}
			_, _ = writer.Write([]byte(body))
		case "/v8/management/credentials/fields":
			_, _ = writer.Write([]byte(`{"status":"ok"}`))
		case "/v8/management/routing/model-definitions/refresh":
			_, _ = writer.Write([]byte(`{"ok":true,"catalogs":{}}`))
		default:
			if strings.HasPrefix(request.URL.Path, "/v8/management/config/api-keys/") {
				_, _ = writer.Write([]byte(`[]`))
				return
			}
			_, _ = writer.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(server.Close)
	var releaseSlowOnce sync.Once
	releaseSlow := func() {
		releaseSlowOnce.Do(func() { close(slowRelease) })
	}
	// Registered after server.Close so LIFO cleanup unblocks any parked handler
	// before httptest.Server.Close waits for active requests to finish.
	t.Cleanup(releaseSlow)

	now := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)
	var clockMu sync.Mutex
	cache := newCredentialCacheStore()
	cache.now = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	client, err := NewClient(server.URL, "fixture-key", 5*time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	client.credCache = cache

	// 1. Cold full sweep fetches all 120 credentials once.
	snap1, err := client.ListConfiguredModelSnapshot(context.Background())
	if err != nil {
		t.Fatalf("cold sweep failed: %v", err)
	}
	if modelReads.Load() != fleetSize || downloadReads.Load() != fleetSize {
		t.Fatalf("cold sweep reads: models=%d downloads=%d, want %d/%d", modelReads.Load(), downloadReads.Load(), fleetSize, fleetSize)
	}
	if snap1.Models["team/gpt-5"] != "gpt-5" {
		t.Fatalf("cold sweep models = %v", snap1.Models)
	}

	// 2. Idle repeat sweeps (both pricing snapshot and provenance) make ZERO per-credential calls.
	modelReads.Store(0)
	downloadReads.Store(0)
	for range 3 {
		if _, err := client.ListConfiguredModelSnapshot(context.Background()); err != nil {
			t.Fatalf("idle pricing sweep failed: %v", err)
		}
		if _, err := client.ListAllConfiguredModelProvenance(context.Background()); err != nil {
			t.Fatalf("idle provenance sweep failed: %v", err)
		}
	}
	if modelReads.Load() != 0 || downloadReads.Load() != 0 {
		t.Fatalf("idle sweeps hit CPA: models=%d downloads=%d, want 0/0", modelReads.Load(), downloadReads.Load())
	}

	// 3. Mutate 1 credential, delete 1 credential, and add 1 new credential:
	// only the 2 changed/added credentials are fetched, and the deleted one is pruned.
	mu.Lock()
	files[0].UpdatedAt = json.RawMessage(`"2026-04-01T00:05:00Z"`)
	modelsByName["acct-000.json"] = `{"models":[{"id":"team/gpt-5-mini"}]}`
	downloads["acct-000.json"] = `{"prefix":"team","model_aliases":[{"name":"gpt-5-mini-real","alias":"gpt-5-mini"}]}`
	files = append(files[:fleetSize-1], AuthFile{
		Name:      "acct-new.json",
		AuthIndex: "idx-new",
		Provider:  "codex",
		UpdatedAt: json.RawMessage(`"2026-04-01T00:06:00Z"`),
	})
	downloads["acct-new.json"] = `{}`
	modelsByName["acct-new.json"] = `{"models":[{"id":"gpt-5-new"}]}`
	mu.Unlock()

	snapDelta, err := client.ListConfiguredModelSnapshot(context.Background())
	if err != nil {
		t.Fatalf("delta sweep failed: %v", err)
	}
	if modelReads.Load() != 2 || downloadReads.Load() != 2 {
		t.Fatalf("delta sweep reads: models=%d downloads=%d, want 2/2", modelReads.Load(), downloadReads.Load())
	}
	if snapDelta.Models["team/gpt-5-mini"] != "gpt-5-mini-real" || snapDelta.Models["gpt-5-new"] != "gpt-5-new" {
		t.Fatalf("delta sweep missed updated/new models: %v", snapDelta.Models)
	}
	gw := cache.gateway(client.cacheScope(), false)
	gw.mu.RLock()
	_, deletedStillInModels := gw.models[fmt.Sprintf("acct-%03d.json", fleetSize-1)]
	_, deletedStillInMeta := gw.meta[fmt.Sprintf("acct-%03d.json", fleetSize-1)]
	gw.mu.RUnlock()
	if deletedStillInModels || deletedStillInMeta {
		t.Fatal("deleted credential was not pruned from cache")
	}

	// 4. Global config ETag change refreshes models ONLY; zero /credentials/download calls.
	// Advance clock past configWriteReloadGrace after the transition so the
	// post-reload sweep populates the cache for steps 5-6.
	modelReads.Store(0)
	downloadReads.Store(0)
	mu.Lock()
	configETag = `"etag-v2"`
	mu.Unlock()
	if _, err := client.ListConfiguredModelSnapshot(context.Background()); err != nil {
		t.Fatalf("etag-change sweep failed: %v", err)
	}
	if modelReads.Load() != fleetSize || downloadReads.Load() != 0 {
		t.Fatalf("config etag change reads: models=%d downloads=%d, want %d/0", modelReads.Load(), downloadReads.Load(), fleetSize)
	}
	clockMu.Lock()
	now = now.Add(configWriteReloadGrace + time.Second)
	clockMu.Unlock()

	// 5. RefreshModelCatalogs invalidates cached models ONLY, keeping file downloads cached.
	modelReads.Store(0)
	downloadReads.Store(0)
	if _, _, err := client.RefreshModelCatalogs(context.Background()); err != nil {
		t.Fatalf("RefreshModelCatalogs failed: %v", err)
	}
	if _, err := client.ListConfiguredModelSnapshot(context.Background()); err != nil {
		t.Fatalf("post-catalog-refresh sweep failed: %v", err)
	}
	if modelReads.Load() != fleetSize || downloadReads.Load() != 0 {
		t.Fatalf("post-catalog-refresh reads: models=%d downloads=%d, want %d/0", modelReads.Load(), downloadReads.Load(), fleetSize)
	}

	// 6. Explicit OMC field patch evicts ONLY that credential even if updated_at is unchanged.
	modelReads.Store(0)
	downloadReads.Store(0)
	if _, err := client.PatchAuthFileFields(context.Background(), "acct-001.json", map[string]any{"prefix": "p"}); err != nil {
		t.Fatalf("PatchAuthFileFields failed: %v", err)
	}
	if _, err := client.ListConfiguredModelSnapshot(context.Background()); err != nil {
		t.Fatalf("post-patch sweep failed: %v", err)
	}
	if modelReads.Load() != 1 || downloadReads.Load() != 1 {
		t.Fatalf("post-patch reads: models=%d downloads=%d, want 1/1", modelReads.Load(), downloadReads.Load())
	}

	// 7. Failed read is never cached and retries cleanly.
	client.invalidateCredentialCache("acct-002.json")
	modelReads.Store(0)
	downloadReads.Store(0)
	mu.Lock()
	failModelsFor = "acct-002.json"
	mu.Unlock()
	if _, err := client.ListConfiguredModelSnapshot(context.Background()); err == nil {
		t.Fatal("expected failed snapshot when acct-002.json returns 503")
	}
	mu.Lock()
	failModelsFor = ""
	mu.Unlock()
	if _, err := client.ListConfiguredModelSnapshot(context.Background()); err != nil {
		t.Fatalf("retry after transient failure failed: %v", err)
	}
	if modelReads.Load() != 2 {
		t.Fatalf("transient failure should retry once, got %d model reads", modelReads.Load())
	}

	// 8. Concurrent waiters share one in-flight call, and cancelling one waiter
	// does not abort the other live waiter.
	client.invalidateCredentialCache("acct-000.json")
	modelReads.Store(0)
	blockSlowOnce.Store(true)
	ctxA, cancelA := context.WithCancel(context.Background())
	defer cancelA()
	errACh := make(chan error, 1)
	errBCh := make(chan error, 1)
	mu.Lock()
	acct0 := files[0]
	mu.Unlock()
	go func() {
		_, err := client.AuthFileModelsForFile(ctxA, acct0)
		errACh <- err
	}()
	select {
	case <-slowStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for slow /credentials/models GET to start")
	}
	go func() {
		_, err := client.AuthFileModelsForFile(context.Background(), acct0)
		errBCh <- err
	}()
	// Wait until caller B has joined the active singleflight call before canceling A.
	joinDeadline := time.Now().Add(2 * time.Second)
	for {
		joined := false
		gw.modelsFlight.mu.Lock()
		for _, call := range gw.modelsFlight.calls {
			if call.waiters >= 2 {
				joined = true
				break
			}
		}
		gw.modelsFlight.mu.Unlock()
		if joined {
			break
		}
		if time.Now().After(joinDeadline) {
			t.Fatal("timed out waiting for caller B to join the active singleflight call")
		}
		time.Sleep(2 * time.Millisecond)
	}
	cancelA()
	if err := <-errACh; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled waiter A got %v, want context.Canceled", err)
	}
	releaseSlow()
	if err := <-errBCh; err != nil {
		t.Fatalf("surviving waiter B failed after A cancelled: %v", err)
	}
	if modelReads.Load() != 1 {
		t.Fatalf("concurrent singleflight made %d upstream reads, want 1", modelReads.Load())
	}

	// 9. Advancing past staggered TTL expires cached entries smoothly.
	modelReads.Store(0)
	downloadReads.Store(0)
	clockMu.Lock()
	now = now.Add(2 * time.Hour)
	clockMu.Unlock()
	if _, err := client.ListConfiguredModelSnapshot(context.Background()); err != nil {
		t.Fatalf("post-TTL sweep failed: %v", err)
	}
	if modelReads.Load() != fleetSize || downloadReads.Load() != fleetSize {
		t.Fatalf("post-TTL reads: models=%d downloads=%d, want %d/%d", modelReads.Load(), downloadReads.Load(), fleetSize, fleetSize)
	}
}

func TestStructuralClonesIsolateNestedFieldsAndWireExtras(t *testing.T) {
	t.Parallel()
	weight := int64(7)
	reqSignIn := true
	origFile := AuthFile{
		Name:               "codex.json",
		Status:             "active",
		Weight:             &weight,
		Models:             []AuthModel{{ID: "gpt-5"}},
		Quota:              map[string]any{"nested": map[string]any{"k": "v"}},
		ModelQuotas:        map[string]map[string]any{"gpt-5": {"rem": 90}},
		UpdatedAt:          json.RawMessage(`"2026-04-01T00:00:00Z"`),
		ModTime:            json.RawMessage(`"2026-04-01T00:00:00Z"`),
		unavailableOmitted: true,
		CredentialRecoverySummary: CredentialRecoverySummary{
			RequiresSignIn: &reqSignIn,
			RefreshError:   &CredentialRefreshError{Code: "token_expired", HTTPStatus: 401},
		},
	}
	clonedFiles := CloneAuthFiles([]AuthFile{origFile})
	clonedFiles[0].Models[0].ID = "mutated"
	*clonedFiles[0].Weight = 99
	clonedFiles[0].Quota["nested"].(map[string]any)["k"] = "changed"
	clonedFiles[0].ModelQuotas["gpt-5"]["rem"] = 0
	if origFile.Models[0].ID != "gpt-5" || *origFile.Weight != 7 || origFile.Quota["nested"].(map[string]any)["k"] != "v" || origFile.ModelQuotas["gpt-5"]["rem"] != 90 {
		t.Fatalf("AuthFile.Clone did not isolate nested mutations: %+v", origFile)
	}
	if !clonedFiles[0].unavailableOmitted {
		t.Fatal("AuthFile.Clone dropped unexported unavailableOmitted flag")
	}

	var key ConfigAPIKey
	if err := json.Unmarshal([]byte(`{"api-key":"sk-1","headers":{"X-A":"1"},"models":[{"name":"m1","extra-model-field":true}],"unknown-field":"kept"}`), &key); err != nil {
		t.Fatal(err)
	}
	groupEnabled := true
	key.pool = &configKeyPool{
		group:     &ConnectionPoolConfig{Enabled: &groupEnabled},
		rawGroup:  map[string]any{"enabled": true},
		hasGroup:  true,
		groupName: "grp",
		groupSize: 2,
	}
	key.runtimeBaseURL = "https://api.example.test"
	clonedKeys := CloneConfigAPIKeys([]ConfigAPIKey{key})
	clonedKeys[0].Headers["X-A"] = "2"
	clonedKeys[0].Models[0].Name = "m2"
	*clonedKeys[0].ConnectionPoolContext().Group.Enabled = false
	clonedKeys[0].pool.rawGroup.(map[string]any)["enabled"] = false
	encoded, err := json.Marshal(clonedKeys[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"unknown-field":"kept"`) || !strings.Contains(string(encoded), `"extra-model-field":true`) {
		t.Fatalf("ConfigAPIKey.Clone lost wireExtras: %s", encoded)
	}
	if key.Headers["X-A"] != "1" || key.Models[0].Name != "m1" {
		t.Fatalf("ConfigAPIKey.Clone mutated original: %+v", key)
	}
	if !*key.ConnectionPoolContext().Group.Enabled || key.pool.rawGroup.(map[string]any)["enabled"] != true {
		t.Fatalf("ConfigAPIKey.Clone shared mutable connection-pool metadata: %+v", key.pool)
	}
	if view := clonedKeys[0].ProviderRuntimeView(); view.BaseURL != "https://api.example.test" {
		t.Fatalf("ConfigAPIKey.Clone lost runtimeBaseURL: %+v", view)
	}
	// Copying from a source without pool metadata preserves an existing pool on the destination.
	destWithPool := key.Clone()
	destWithPool.CopyRuntimeMetadataFrom(ConfigAPIKey{APIKey: "sk-no-pool"})
	if destWithPool.ConnectionPoolContext().Group == nil || !*destWithPool.ConnectionPoolContext().Group.Enabled {
		t.Fatalf("CopyRuntimeMetadataFrom cleared destination pool when source.pool was nil")
	}

	var compat OpenAICompatibility
	if err := json.Unmarshal([]byte(`{"name":"relay","base-url":"https://relay.example.test","auth_index":"grp-idx","api-key-entries":[{"api-key":"sk-2","auth_index":"key-idx","extra-entry":1}],"extra-compat":"yes"}`), &compat); err != nil {
		t.Fatal(err)
	}
	clonedCompat := CloneOpenAICompatibility([]OpenAICompatibility{compat})
	clonedCompat[0].APIKeyEntries[0].APIKey = "mutated"
	encodedCompat, err := json.Marshal(clonedCompat[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encodedCompat), `"extra-compat":"yes"`) || !strings.Contains(string(encodedCompat), `"extra-entry":1`) {
		t.Fatalf("OpenAICompatibility.Clone lost wireExtras: %s", encodedCompat)
	}
	if strings.Contains(string(encodedCompat), `"auth_index"`) {
		t.Fatalf("OpenAICompatibility leaked auth_index into wireExtras: %s", encodedCompat)
	}
	if compat.APIKeyEntries[0].APIKey != "sk-2" || compat.AuthIndex != "grp-idx" || compat.APIKeyEntries[0].AuthIndex != "key-idx" {
		t.Fatalf("OpenAICompatibility.Clone mutated original or dropped auth_index: %+v", compat)
	}
}

func TestCredentialCacheInFlightInvalidationKeyIsolationAndConfigETag(t *testing.T) {
	t.Parallel()

	var mu sync.Mutex
	activeKey := "key-v1"
	modelResponse := `{"models":[{"id":"old-model"}]}`
	configETag := `"etag-v1"`
	truncatedFieldsReply := false
	dropFieldsConnection := false
	lastPatchedFieldName := ""

	blockFirst := make(chan struct{})
	firstStarted := make(chan struct{})
	var firstStartedOnce sync.Once
	var blockFirstActive atomic.Bool
	var modelReads atomic.Int64

	server := newV8Server(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		mu.Lock()
		expectedKey := activeKey
		mu.Unlock()
		if request.Header.Get("Authorization") != "Bearer "+expectedKey {
			http.Error(writer, `{"error":"unauthorized"}`, http.StatusUnauthorized)
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/v8/management/config.yaml":
			const rawYAML = "config-version: 8\nport: 8317\n"
			writer.Header().Set("Content-Type", "application/yaml")
			if request.URL.Query().Get("raw") == "true" {
				writer.Header().Set("ETag", storedConfigVersion(rawYAML))
			} else {
				mu.Lock()
				etag := configETag
				mu.Unlock()
				writer.Header().Set("ETag", etag)
			}
			_, _ = writer.Write([]byte(rawYAML))
		case "/v8/management/oauth/import":
			_, _ = writer.Write([]byte(`{"auth_file":`))
		case "/v8/management/credentials/models":
			if blockFirstActive.CompareAndSwap(true, false) {
				firstStartedOnce.Do(func() { close(firstStarted) })
				<-blockFirst
				modelReads.Add(1)
				_, _ = writer.Write([]byte(`{"models":[{"id":"stale-in-flight"}]}`))
				return
			}
			modelReads.Add(1)
			mu.Lock()
			body := modelResponse
			mu.Unlock()
			_, _ = writer.Write([]byte(body))
		case "/v8/management/routing/model-definitions/refresh":
			_, _ = writer.Write([]byte(`{"ok":true,"catalogs":{}}`))
		case "/v8/management/credentials/fields":
			var body map[string]any
			_ = json.NewDecoder(request.Body).Decode(&body)
			mu.Lock()
			if n, ok := body["name"].(string); ok {
				lastPatchedFieldName = n
			}
			trunc := truncatedFieldsReply
			drop := dropFieldsConnection
			mu.Unlock()
			if drop {
				if hj, ok := writer.(http.Hijacker); ok {
					if conn, _, hijackErr := hj.Hijack(); hijackErr == nil {
						_ = conn.Close()
						return
					}
				}
			}
			if trunc {
				_, _ = writer.Write([]byte(`{"status":`))
				return
			}
			_, _ = writer.Write([]byte(`{"status":"ok"}`))
		case "/v8/management/credentials/status":
			_, _ = writer.Write([]byte(`{"status":"ok"}`))
		case "/v8/management/config/oauth/model-alias":
			mu.Lock()
			etag := configETag
			mu.Unlock()
			if request.Method == http.MethodPut {
				writer.Header().Set("ETag", `"etag-v2"`)
				_, _ = writer.Write([]byte(`{"status":"ok"}`))
				return
			}
			writer.Header().Set("ETag", etag)
			_, _ = writer.Write([]byte(`{"value":{}}`))
		default:
			_, _ = writer.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(server.Close)
	var releaseFirstOnce sync.Once
	releaseFirst := func() { releaseFirstOnce.Do(func() { close(blockFirst) }) }
	t.Cleanup(releaseFirst)

	now := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)
	var clockMu sync.Mutex
	cache := newCredentialCacheStore()
	cache.now = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	clientA, err := NewClient(server.URL, "key-v1", 5*time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	clientA.credCache = cache

	file := AuthFile{
		Name:      "acct.json",
		Provider:  "codex",
		UpdatedAt: json.RawMessage(`"2026-04-01T00:00:00Z"`),
	}

	// 1. Invalidation retires an in-flight GET: post-refresh caller does NOT
	// join the pre-refresh flight, and the stale flight does NOT repopulate or
	// evict the newer cache entry.
	blockFirstActive.Store(true)
	type staleOutcome struct {
		models []AuthModel
		err    error
	}
	oldResCh := make(chan staleOutcome, 1)
	go func() {
		m, err := clientA.AuthFileModelsForFile(context.Background(), file)
		oldResCh <- staleOutcome{models: m, err: err}
	}()
	select {
	case <-firstStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for first in-flight GET")
	}
	mu.Lock()
	modelResponse = `{"models":[{"id":"fresh-after-refresh"}]}`
	mu.Unlock()
	if _, _, err := clientA.RefreshModelCatalogs(context.Background()); err != nil {
		t.Fatalf("RefreshModelCatalogs failed: %v", err)
	}
	freshModels, err := clientA.AuthFileModelsForFile(context.Background(), file)
	if err != nil {
		t.Fatalf("post-refresh read failed: %v", err)
	}
	if len(freshModels) != 1 || freshModels[0].ID != "fresh-after-refresh" {
		t.Fatalf("post-refresh caller got %v, want fresh-after-refresh", freshModels)
	}
	// Release the pre-refresh flight; its stale response must not overwrite or evict cache.
	releaseFirst()
	oldOutcome := <-oldResCh
	if oldOutcome.err != nil || len(oldOutcome.models) != 1 || oldOutcome.models[0].ID != "stale-in-flight" {
		t.Fatalf("old waiter got (%v, %v), want (stale-in-flight, nil)", oldOutcome.models, oldOutcome.err)
	}
	readsBeforeCheck := modelReads.Load()
	afterStale, hitAfterStale, err := clientA.cachedAuthFileModels(context.Background(), file, "")
	if err != nil {
		t.Fatalf("read after stale completion failed: %v", err)
	}
	if !hitAfterStale || modelReads.Load() != readsBeforeCheck || len(afterStale) != 1 || afterStale[0].ID != "fresh-after-refresh" {
		t.Fatalf("fresh entry did not survive stale completion: hit=%v reads=%d->%d models=%v", hitAfterStale, readsBeforeCheck, modelReads.Load(), afterStale)
	}

	// 2. Different management key on same gateway cannot read clientA's warm cache,
	// and revoking clientA's key (401) purges clientA's warm cache immediately.
	clientWrong, err := NewClient(server.URL, "wrong-key", 5*time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	clientWrong.credCache = cache
	if _, err := clientWrong.AuthFileModelsForFile(context.Background(), file); err == nil {
		t.Fatal("client with wrong management key must not receive a warm cache hit")
	}
	mu.Lock()
	activeKey = "key-rotated"
	mu.Unlock()
	if _, err := clientA.AuthFiles(context.Background()); err == nil {
		t.Fatal("expected 401 after key rotation")
	}
	if _, err := clientA.AuthFileModelsForFile(context.Background(), file); err == nil {
		t.Fatal("revoked client must not serve cached models after 401 purged its bucket")
	}
	mu.Lock()
	activeKey = "key-v1"
	mu.Unlock()

	// 3. Accepted write with undecodable JSON reply still evicts the cached entry,
	// while a pre-dispatch admission refusal preserves the cache entry.
	if _, err := clientA.ConfigYAML(context.Background()); err != nil {
		t.Fatalf("establish baseline config ETag failed: %v", err)
	}
	modelReads.Store(0)
	if _, err := clientA.AuthFileModelsForFile(context.Background(), file); err != nil {
		t.Fatal(err)
	}
	if modelReads.Load() != 1 {
		t.Fatalf("expected 1 read to warm cache, got %d", modelReads.Load())
	}
	admitErr := errors.New("refused before dispatch")
	if _, err := clientA.PatchAuthFileStatusWithAdmission(context.Background(), "acct.json", "idx-1", true, func() error { return admitErr }); !errors.Is(err, admitErr) {
		t.Fatalf("expected admit error, got %v", err)
	}
	if _, err := clientA.AuthFileModelsForFile(context.Background(), file); err != nil {
		t.Fatal(err)
	}
	if modelReads.Load() != 1 {
		t.Fatalf("pre-dispatch refusal must not evict cache, got %d reads", modelReads.Load())
	}
	mu.Lock()
	truncatedFieldsReply = true
	mu.Unlock()
	if _, err := clientA.PatchAuthFileFields(context.Background(), "acct.json", map[string]any{"name": "spoofed.json", "prefix": "p"}); !errors.Is(err, errUnreadableAnswer) {
		t.Fatalf("expected errUnreadableAnswer on truncated reply, got %v", err)
	}
	mu.Lock()
	sentName := lastPatchedFieldName
	truncatedFieldsReply = false
	mu.Unlock()
	if sentName != "acct.json" {
		t.Fatalf("PatchAuthFileFields sent name %q, want authoritative %q", sentName, "acct.json")
	}
	if _, err := clientA.AuthFileModelsForFile(context.Background(), file); err != nil {
		t.Fatal(err)
	}
	if modelReads.Load() != 2 {
		t.Fatalf("accepted write with decode error must evict cache, got %d reads", modelReads.Load())
	}
	// Unknown write outcome (connection dropped before response headers) also evicts cache.
	mu.Lock()
	dropFieldsConnection = true
	mu.Unlock()
	if _, err := clientA.PatchAuthFileFields(context.Background(), "acct.json", map[string]any{"prefix": "q"}); err == nil {
		t.Fatal("expected transport error when CPA drops connection before headers")
	}
	mu.Lock()
	dropFieldsConnection = false
	mu.Unlock()
	if _, err := clientA.AuthFileModelsForFile(context.Background(), file); err != nil {
		t.Fatal(err)
	}
	if modelReads.Load() != 3 {
		t.Fatalf("dispatched write with connection drop must evict cache, got %d reads", modelReads.Load())
	}
	if _, err := clientA.ImportVertexCredential(context.Background(), []byte(`{}`), "global"); !errors.Is(err, errUnreadableAnswer) {
		t.Fatalf("expected errUnreadableAnswer on truncated vertex import reply, got %v", err)
	}
	if _, err := clientA.AuthFileModelsForFile(context.Background(), file); err != nil {
		t.Fatal(err)
	}
	if modelReads.Load() != 4 {
		t.Fatalf("accepted vertex import with undecodable reply must evict gateway cache, got %d reads", modelReads.Load())
	}

	// 4. Config writes invalidate cached models immediately, ignore delayed
	// pre-write ETag observations via writeSeq, defer caching during
	// configWriteReloadGrace so pre-reload models cannot stick under the new
	// ETag, and resume caching once the grace window elapses.
	if _, err := clientA.ConfigYAML(context.Background()); err != nil {
		t.Fatalf("initial ConfigYAML failed: %v", err)
	}
	staleReadSeq := clientA.configReadSeq()
	clientA.invalidateCredentialModelsAfterConfigWrite(`"etag-v2"`)
	mu.Lock()
	configETag = `"etag-v2"`
	modelResponse = `{"models":[{"id":"pre-reload-stale"}]}`
	mu.Unlock()
	modelReads.Store(0)
	// A delayed pre-write ETag observation must not overwrite etag-v2 or trigger spurious invalidation.
	clientA.observeConfigETagIfSeq(`"etag-v1"`, staleReadSeq)
	// Inside the grace window, a fetch observing pre-reload models must NOT be cached.
	duringGrace, hitGrace, err := clientA.cachedAuthFileModels(context.Background(), file, `etag:"etag-v2"`)
	if err != nil {
		t.Fatal(err)
	}
	if hitGrace || len(duringGrace) != 1 || duringGrace[0].ID != "pre-reload-stale" {
		t.Fatalf("expected uncached pre-reload read during grace, hit=%v models=%v", hitGrace, duringGrace)
	}
	// CPA's async hot reload completes while still inside the grace window:
	// the next read must NOT hit the stale pre-reload response.
	mu.Lock()
	modelResponse = `{"models":[{"id":"post-write-clean"}]}`
	mu.Unlock()
	stillGrace, hitStillGrace, err := clientA.cachedAuthFileModels(context.Background(), file, `etag:"etag-v2"`)
	if err != nil {
		t.Fatal(err)
	}
	if hitStillGrace || modelReads.Load() != 2 || len(stillGrace) != 1 || stillGrace[0].ID != "post-write-clean" {
		t.Fatalf("expected uncached post-reload read inside grace, hit=%v reads=%d models=%v", hitStillGrace, modelReads.Load(), stillGrace)
	}
	// Once configWriteReloadGrace elapses, reads under etag-v2 populate cache cleanly.
	clockMu.Lock()
	now = now.Add(configWriteReloadGrace + time.Second)
	clockMu.Unlock()
	modelReads.Store(0)
	postWrite, hit1, err := clientA.cachedAuthFileModels(context.Background(), file, `etag:"etag-v2"`)
	if err != nil {
		t.Fatal(err)
	}
	if hit1 || len(postWrite) != 1 || postWrite[0].ID != "post-write-clean" {
		t.Fatalf("expected fresh post-grace model, hit=%v models=%v", hit1, postWrite)
	}
	// Repeating the lookup under etag-v2 hits cache with zero extra upstream calls.
	cachedPost, hit2, err := clientA.cachedAuthFileModels(context.Background(), file, `etag:"etag-v2"`)
	if err != nil {
		t.Fatal(err)
	}
	if !hit2 || modelReads.Load() != 1 || len(cachedPost) != 1 || cachedPost[0].ID != "post-write-clean" {
		t.Fatalf("expected cache hit after post-grace fetch, hit=%v reads=%d models=%v", hit2, modelReads.Load(), cachedPost)
	}
	// StoredConfigYAML (pre-write backup read) must NOT publish its ETag into the
	// model cache or re-arm configWriteReloadGrace on an already settled bucket.
	if _, err := clientA.StoredConfigYAML(context.Background()); err != nil {
		t.Fatalf("StoredConfigYAML failed: %v", err)
	}
	afterBackupRead, hitAfterBackup, err := clientA.cachedAuthFileModels(context.Background(), file, "")
	if err != nil {
		t.Fatal(err)
	}
	if !hitAfterBackup || modelReads.Load() != 1 || len(afterBackupRead) != 1 || afterBackupRead[0].ID != "post-write-clean" {
		t.Fatalf("StoredConfigYAML polluted model cache ETag or evicted bucket: hit=%v reads=%d models=%v", hitAfterBackup, modelReads.Load(), afterBackupRead)
	}

	// 5. External strong ETag transition invalidates cached models immediately,
	// defers caching during configWriteReloadGrace, and caches cleanly after grace.
	extSeq := clientA.configReadSeq()
	clientA.observeConfigETagIfSeq(`"etag-v3"`, extSeq)
	mu.Lock()
	modelResponse = `{"models":[{"id":"ext-pre-reload"}]}`
	mu.Unlock()
	if got, hitGraceExt, err := clientA.cachedAuthFileModels(context.Background(), file, `etag:"etag-v3"`); err != nil || hitGraceExt || len(got) != 1 || got[0].ID != "ext-pre-reload" {
		t.Fatalf("ext-edit grace read: hit=%v err=%v models=%v", hitGraceExt, err, got)
	}
	mu.Lock()
	modelResponse = `{"models":[{"id":"ext-post-edit"}]}`
	mu.Unlock()
	clockMu.Lock()
	now = now.Add(configWriteReloadGrace + time.Second)
	clockMu.Unlock()
	if got, hit3, err := clientA.cachedAuthFileModels(context.Background(), file, `etag:"etag-v3"`); err != nil || hit3 || len(got) != 1 || got[0].ID != "ext-post-edit" {
		t.Fatalf("post-ext-edit read: hit=%v err=%v models=%v", hit3, err, got)
	}
	if got, hit4, err := clientA.cachedAuthFileModels(context.Background(), file, `etag:"etag-v3"`); err != nil || !hit4 || len(got) != 1 || got[0].ID != "ext-post-edit" {
		t.Fatalf("post-ext-edit cached read: hit=%v err=%v models=%v", hit4, err, got)
	}

	// 6. Pruning a deleted credential's credGen advances shared generations so a
	// pre-deletion in-flight fetch (captured with credGen 0) cannot repopulate.
	gw := cache.gateway(clientA.cacheScope(), false)
	gw.mu.RLock()
	preDeleteMGen := gw.modelsGen
	preDeleteCGen := gw.credGen["deleted.json"]
	gw.mu.RUnlock()
	clientA.invalidateCredentialCache("deleted.json")
	cache.prune(clientA.cacheScope(), map[string]struct{}{"acct.json": {}})
	cache.putModelsIfGen(clientA.cacheScope(), "deleted.json", "wm", "", false, []AuthModel{{ID: "zombie"}}, preDeleteMGen, preDeleteCGen)
	if _, ok := cache.getModels(clientA.cacheScope(), "deleted.json", "wm", ""); ok {
		t.Fatal("pre-deletion in-flight fetch repopulated cache after prune removed credGen")
	}
}

func TestListConfiguredModelSnapshotIgnoresDelayedPreWriteAliasETag(t *testing.T) {
	t.Parallel()

	aliasStarted := make(chan struct{})
	releaseAlias := make(chan struct{})
	var (
		mu         sync.Mutex
		modelReads atomic.Int32
		configETag = `"etag-v1"`
		modelsBody = `{"models":[{"id":"pre-write-model"}]}`
	)
	warmedFile := AuthFile{
		Name:      "acct.json",
		Provider:  "codex",
		UpdatedAt: json.RawMessage(`"2026-04-01T00:00:00Z"`),
	}
	uncachedFile := AuthFile{
		Name:      "acct-cold.json",
		Provider:  "codex",
		UpdatedAt: json.RawMessage(`"2026-04-01T00:00:00Z"`),
	}

	server := newV8Server(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v8/management/credentials":
			_, _ = w.Write([]byte(`{"files":[{"name":"acct.json","provider":"codex","updated_at":"2026-04-01T00:00:00Z"},{"name":"acct-cold.json","provider":"codex","updated_at":"2026-04-01T00:00:00Z"}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v8/management/config/oauth/model-alias":
			// Hold the first alias read across a concurrent config write so it
			// returns the stale pre-write ETag after the cache advanced to v2.
			close(aliasStarted)
			<-releaseAlias
			w.Header().Set("ETag", `"etag-v1"`)
			_, _ = w.Write([]byte(`{}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v8/management/credentials/models":
			modelReads.Add(1)
			mu.Lock()
			body := modelsBody
			mu.Unlock()
			_, _ = w.Write([]byte(body))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v8/management/config/api-keys/"):
			mu.Lock()
			tag := configETag
			mu.Unlock()
			w.Header().Set("ETag", tag)
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"not_found"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)

	client, err := NewClient(server.URL, "key", 5*time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)
	var clockMu sync.Mutex
	cache := newCredentialCacheStore()
	cache.now = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	client.credCache = cache

	type snapshotResult struct {
		snapshot ConfiguredModelSnapshot
		err      error
	}
	snapshotDone := make(chan snapshotResult, 1)
	go func() {
		snapshot, snapErr := client.listConfiguredModelSnapshot(context.Background(), 10, false)
		snapshotDone <- snapshotResult{snapshot: snapshot, err: snapErr}
	}()

	<-aliasStarted
	// A config write completes, the reload grace elapses, and acct.json is warmed
	// under etag-v2 while the delayed pre-write alias read is still in flight.
	mu.Lock()
	configETag = `"etag-v2"`
	modelsBody = `{"models":[{"id":"post-write-model"}]}`
	mu.Unlock()
	client.invalidateCredentialModelsAfterConfigWrite(`"etag-v2"`)
	clockMu.Lock()
	now = now.Add(configWriteReloadGrace + time.Second)
	clockMu.Unlock()
	warmed, hitWarm, err := client.cachedAuthFileModels(context.Background(), warmedFile, "")
	if err != nil || hitWarm || len(warmed) != 1 || warmed[0].ID != "post-write-model" {
		t.Fatalf("warm under etag-v2 = (%v, hit=%v, err=%v), want fresh post-write-model", warmed, hitWarm, err)
	}

	// Release the stale etag-v1 alias read; it must hit the fresh etag-v2 entry
	// for acct.json AND store the cold acct-cold.json fetch under etag-v2.
	close(releaseAlias)
	res := <-snapshotDone
	if res.err != nil {
		t.Fatalf("listConfiguredModelSnapshot error = %v", res.err)
	}
	if _, ok := res.snapshot.Models["post-write-model"]; !ok {
		t.Fatalf("expected post-write-model from fresh v2 cache, got %v", res.snapshot.Models)
	}
	// Expect exactly 2 reads total: 1 warm read for acct.json + 1 cold read for acct-cold.json.
	if got := modelReads.Load(); got != 2 {
		t.Fatalf("delayed pre-write alias ETag caused unexpected refetch: modelReads = %d, want 2", got)
	}

	gw := cache.gateway(client.cacheScope(), false)
	gw.mu.RLock()
	gotLastKey := gw.lastConfigKey
	gotWarmKey := gw.models["acct.json"].configKey
	gotColdKey := gw.models["acct-cold.json"].configKey
	gw.mu.RUnlock()
	if gotLastKey != `etag:"etag-v2"` || gotWarmKey != `etag:"etag-v2"` || gotColdKey != `etag:"etag-v2"` {
		t.Fatalf("cache keys reverted after stale alias read: lastConfigKey=%q warm=%q cold=%q", gotLastKey, gotWarmKey, gotColdKey)
	}
	for _, f := range []AuthFile{warmedFile, uncachedFile} {
		after, hitAfter, err := client.cachedAuthFileModels(context.Background(), f, "")
		if err != nil || !hitAfter || len(after) != 1 || after[0].ID != "post-write-model" || modelReads.Load() != 2 {
			t.Fatalf("post-snapshot read(%s) = (%v, hit=%v, reads=%d, err=%v), want cached post-write-model", f.Name, after, hitAfter, modelReads.Load(), err)
		}
	}
}

func TestListConfiguredModelSnapshotRefetchesOnUntaggedAliasChangeWithStrongETag(t *testing.T) {
	t.Parallel()

	var (
		mu         sync.Mutex
		modelReads atomic.Int32
		aliasETag  = `"etag-v1"`
		aliasBody  = `{"codex":[{"name":"gpt-5","alias":"alias-v1"}]}`
		modelsBody = `{"models":[{"id":"alias-v1"}]}`
	)
	server := newV8Server(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v8/management/credentials":
			_, _ = w.Write([]byte(`{"files":[{"name":"acct.json","provider":"codex","updated_at":"2026-04-01T00:00:00Z"}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v8/management/config/oauth/model-alias":
			mu.Lock()
			tag, body := aliasETag, aliasBody
			mu.Unlock()
			if tag != "" {
				w.Header().Set("ETag", tag)
			}
			_, _ = w.Write([]byte(body))
		case r.Method == http.MethodGet && r.URL.Path == "/v8/management/credentials/models":
			modelReads.Add(1)
			mu.Lock()
			body := modelsBody
			mu.Unlock()
			_, _ = w.Write([]byte(body))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v8/management/config/api-keys/"):
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"not_found"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)

	client, err := NewClient(server.URL, "key", 5*time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	client.credCache = newCredentialCacheStore()

	// 1. Seed cache under a strong ETag.
	snap1, err := client.listConfiguredModelSnapshot(context.Background(), 10, false)
	if err != nil {
		t.Fatalf("initial snapshot error = %v", err)
	}
	if snap1.Models["alias-v1"] != "gpt-5" || modelReads.Load() != 1 {
		t.Fatalf("initial snapshot = (%v, reads=%d), want alias-v1 -> gpt-5 with 1 read", snap1.Models, modelReads.Load())
	}

	// 2. External alias change arrives from an untagged alias response (no ETag):
	// the digest key must bypass the stale etag-v1 cache entry and refetch models.
	mu.Lock()
	aliasETag = ""
	aliasBody = `{"codex":[{"name":"gpt-5","alias":"alias-v2"}]}`
	modelsBody = `{"models":[{"id":"alias-v2"}]}`
	mu.Unlock()

	snap2, err := client.listConfiguredModelSnapshot(context.Background(), 10, false)
	if err != nil {
		t.Fatalf("second snapshot error = %v", err)
	}
	if snap2.Models["alias-v2"] != "gpt-5" || modelReads.Load() != 2 {
		t.Fatalf("untagged alias change must refetch models: models=%v reads=%d, want alias-v2 -> gpt-5 and 2 reads", snap2.Models, modelReads.Load())
	}

	// 3. Repeating with unchanged untagged aliases hits the digest-keyed cache.
	snap3, err := client.listConfiguredModelSnapshot(context.Background(), 10, false)
	if err != nil {
		t.Fatalf("third snapshot error = %v", err)
	}
	if snap3.Models["alias-v2"] != "gpt-5" || modelReads.Load() != 2 {
		t.Fatalf("repeat untagged snapshot should hit cache: models=%v reads=%d", snap3.Models, modelReads.Load())
	}
}

func TestExtractAuthFileUserAgent(t *testing.T) {
	t.Parallel()
	overlong := strings.Repeat("a", maxCredentialUserAgentRunes+1)
	for _, tc := range []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "canonical User-Agent",
			raw:  `{"type":"codex","headers":{"User-Agent":"example-quota-client/1.0","Authorization":"Bearer secret"}}`,
			want: "example-quota-client/1.0",
		},
		{
			name: "lowercase user-agent trimmed",
			raw:  `{"headers":{"user-agent":"  custom-client/2.0  "}}`,
			want: "custom-client/2.0",
		},
		{
			name: "canonical wins deterministically over lowercase",
			raw:  `{"headers":{"user-agent":"lower/1.0","User-Agent":"canonical/1.0"}}`,
			want: "canonical/1.0",
		},
		{
			name: "blank canonical falls through to valid case-insensitive entry",
			raw:  `{"headers":{"User-Agent":"   ","user-agent":"fallback-lower/1.0"}}`,
			want: "fallback-lower/1.0",
		},
		{
			name: "non-canonical duplicates sort deterministically",
			raw:  `{"headers":{"user-agent":"lower/1.0","USER-AGENT":"upper/1.0"}}`,
			want: "upper/1.0",
		},
		{
			name: "unrelated headers only",
			raw:  `{"headers":{"Authorization":"Bearer secret","X-Custom":"1"}}`,
			want: "",
		},
		{
			name: "empty and null headers",
			raw:  `{"headers":{"User-Agent":""}}`,
			want: "",
		},
		{
			name: "non-object headers ignored safely",
			raw:  `{"headers":"unused"}`,
			want: "",
		},
		{
			name: "non-string User-Agent ignored",
			raw:  `{"headers":{"User-Agent":123}}`,
			want: "",
		},
		{
			name: "CRLF injection rejected",
			raw:  `{"headers":{"User-Agent":"evil/1.0\r\nX-Injected: 1"}}`,
			want: "",
		},
		{
			name: "control character rejected",
			raw:  `{"headers":{"User-Agent":"evil\u0000/1.0"}}`,
			want: "",
		},
		{
			name: "overlong User-Agent rejected",
			raw:  `{"headers":{"User-Agent":"` + overlong + `"}}`,
			want: "",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ExtractAuthFileUserAgent([]byte(tc.raw)); got != tc.want {
				t.Fatalf("ExtractAuthFileUserAgent(%s) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}

func TestCredentialUserAgentCacheAndInvalidation(t *testing.T) {
	t.Parallel()
	var (
		mu            sync.Mutex
		downloadReads atomic.Int64
		storedByName  = map[string]string{
			"codex-custom.json":    `{"type":"codex","model_aliases":[{"name":"gpt-5","alias":"fast"}],"headers":{"User-Agent":"example-quota-client/1.0","Authorization":"Bearer secret"}}`,
			"codex-malformed.json": `{"type":"codex","model_aliases":[{"name":"gpt-5","alias":"safe"}],"headers":"unused"}`,
		}
	)
	server := newV8Server(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v8/management/credentials/download":
			downloadReads.Add(1)
			name := r.URL.Query().Get("name")
			mu.Lock()
			body, ok := storedByName[name]
			mu.Unlock()
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"error":"not_found"}`))
				return
			}
			_, _ = w.Write([]byte(body))
		case r.Method == http.MethodPatch && r.URL.Path == "/v8/management/credentials/fields":
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)

	client, err := NewClient(server.URL, "key", 5*time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	client.credCache = newCredentialCacheStore()

	// 1. RuntimeOnly and unnamed credentials never download.
	for _, skip := range []AuthFile{
		{Name: "codex-custom.json", RuntimeOnly: true},
		{Name: "   "},
	} {
		ua, err := client.CredentialUserAgentForFile(context.Background(), skip)
		if err != nil || ua != "" {
			t.Fatalf("CredentialUserAgentForFile(%+v) = (%q, %v), want (\"\", nil)", skip, ua, err)
		}
	}
	if downloadReads.Load() != 0 {
		t.Fatalf("expected 0 downloads for skipped credentials, got %d", downloadReads.Load())
	}

	// 2. Watermark-keyed cache shares one download between UA and model aliases.
	file := AuthFile{
		Name:      "codex-custom.json",
		AuthIndex: "cx-1",
		Provider:  "codex",
		Type:      "codex",
		UpdatedAt: json.RawMessage(`"2026-12-17T10:00:00Z"`),
	}
	ua, err := client.CredentialUserAgentForFile(context.Background(), file)
	if err != nil || ua != "example-quota-client/1.0" {
		t.Fatalf("initial UA = (%q, %v), want example-quota-client/1.0", ua, err)
	}
	aliases, err := client.CredentialModelAliasesForFile(context.Background(), file)
	if err != nil || len(aliases) != 1 || aliases[0].Alias != "fast" {
		t.Fatalf("shared cache aliases = (%+v, %v), want [fast]", aliases, err)
	}
	if downloadReads.Load() != 1 {
		t.Fatalf("downloadReads = %d, want 1 shared download", downloadReads.Load())
	}

	// 3. PatchAuthFileFields invalidates the cache immediately even with the same watermark.
	mu.Lock()
	storedByName["codex-custom.json"] = `{"type":"codex","headers":{"User-Agent":"rotated-client/2.0"}}`
	mu.Unlock()
	if _, err := client.PatchAuthFileFields(context.Background(), "codex-custom.json", map[string]any{"headers": map[string]any{"User-Agent": "rotated-client/2.0"}}); err != nil {
		t.Fatalf("PatchAuthFileFields error: %v", err)
	}
	ua, err = client.CredentialUserAgentForFile(context.Background(), file)
	if err != nil || ua != "rotated-client/2.0" {
		t.Fatalf("post-patch UA = (%q, %v), want rotated-client/2.0", ua, err)
	}
	if downloadReads.Load() != 2 {
		t.Fatalf("downloadReads = %d, want 2 after patch invalidation", downloadReads.Load())
	}

	// 4. External file change (new modtime) misses cache automatically.
	mu.Lock()
	storedByName["codex-custom.json"] = `{"type":"codex"}`
	mu.Unlock()
	file.ModTime = json.RawMessage(`"2026-12-17T10:05:00Z"`)
	ua, err = client.CredentialUserAgentForFile(context.Background(), file)
	if err != nil || ua != "" {
		t.Fatalf("post-external-clear UA = (%q, %v), want empty", ua, err)
	}
	if downloadReads.Load() != 3 {
		t.Fatalf("downloadReads = %d, want 3 after watermark change", downloadReads.Load())
	}

	// 5. Non-object "headers" never breaks alias discovery and resolves to empty UA.
	malformed := AuthFile{Name: "codex-malformed.json", AuthIndex: "cx-2", Provider: "codex", Type: "codex", UpdatedAt: json.RawMessage(`"2026-12-17T10:00:00Z"`)}
	aliases, err = client.CredentialModelAliasesForFile(context.Background(), malformed)
	if err != nil || len(aliases) != 1 || aliases[0].Alias != "safe" {
		t.Fatalf("malformed headers broke alias discovery: aliases=%+v err=%v", aliases, err)
	}
	ua, err = client.CredentialUserAgentForFile(context.Background(), malformed)
	if err != nil || ua != "" {
		t.Fatalf("malformed headers UA = (%q, %v), want empty", ua, err)
	}
}
