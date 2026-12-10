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
			if reads := modelReads.Load(); reads == 0 || reads > 4 {
				t.Fatalf("dispatched %d credential reads after cancellation; want at most one in-flight wave", reads)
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
	key.runtimeView = &ConfigAPIKey{
		APIKey:  "sk-runtime",
		Headers: map[string]string{"X-Mode": "orig"},
		Models:  []ModelAlias{{Name: "rt-1"}},
	}
	clonedKeys := CloneConfigAPIKeys([]ConfigAPIKey{key})
	clonedKeys[0].Headers["X-A"] = "2"
	clonedKeys[0].Models[0].Name = "m2"
	*clonedKeys[0].ConnectionPoolContext().Group.Enabled = false
	clonedKeys[0].pool.rawGroup.(map[string]any)["enabled"] = false
	clonedKeys[0].ProviderRuntimeView().Headers["X-Mode"] = "mutated"
	clonedKeys[0].ProviderRuntimeView().Models[0].Name = "rt-mutated"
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
	if key.ProviderRuntimeView().Headers["X-Mode"] != "orig" || key.ProviderRuntimeView().Models[0].Name != "rt-1" {
		t.Fatalf("ConfigAPIKey.Clone shared mutable runtimeView: %+v", key.runtimeView)
	}
	// Copying from a source without pool metadata preserves an existing pool on the destination.
	destWithPool := key.Clone()
	destWithPool.CopyRuntimeMetadataFrom(ConfigAPIKey{APIKey: "sk-no-pool"})
	if destWithPool.ConnectionPoolContext().Group == nil || !*destWithPool.ConnectionPoolContext().Group.Enabled {
		t.Fatalf("CopyRuntimeMetadataFrom cleared destination pool when source.pool was nil")
	}

	var compat OpenAICompatibility
	if err := json.Unmarshal([]byte(`{"name":"relay","base-url":"https://relay.example.test","api-key-entries":[{"api-key":"sk-2","extra-entry":1}],"extra-compat":"yes"}`), &compat); err != nil {
		t.Fatal(err)
	}
	compat.runtimeView = &OpenAICompatibility{
		Name:    "relay",
		Headers: map[string]string{"X-Mode": "orig"},
		Models:  []ModelAlias{{Name: "compat-rt"}},
	}
	clonedCompat := CloneOpenAICompatibility([]OpenAICompatibility{compat})
	clonedCompat[0].APIKeyEntries[0].APIKey = "mutated"
	clonedCompat[0].ProviderRuntimeView().Headers["X-Mode"] = "mutated"
	clonedCompat[0].ProviderRuntimeView().Models[0].Name = "compat-mutated"
	encodedCompat, err := json.Marshal(clonedCompat[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encodedCompat), `"extra-compat":"yes"`) || !strings.Contains(string(encodedCompat), `"extra-entry":1`) {
		t.Fatalf("OpenAICompatibility.Clone lost wireExtras: %s", encodedCompat)
	}
	if compat.APIKeyEntries[0].APIKey != "sk-2" {
		t.Fatalf("OpenAICompatibility.Clone mutated original: %+v", compat)
	}
	if compat.ProviderRuntimeView().Headers["X-Mode"] != "orig" || compat.ProviderRuntimeView().Models[0].Name != "compat-rt" {
		t.Fatalf("OpenAICompatibility.Clone shared mutable runtimeView: %+v", compat.runtimeView)
	}
}

func TestCredentialCacheInFlightInvalidationKeyIsolationAndRuntimeReload(t *testing.T) {
	t.Parallel()

	var mu sync.Mutex
	activeKey := "key-v1"
	modelResponse := `{"models":[{"id":"old-model"}]}`
	runtimeBody := `{"version":"r1"}`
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
		case "/v8/management/config.yaml", "/v0/management/config.yaml":
			mu.Lock()
			etag := configETag
			mu.Unlock()
			writer.Header().Set("Content-Type", "application/yaml")
			writer.Header().Set("ETag", etag)
			_, _ = writer.Write([]byte("config-version: 8\nport: 8317\n"))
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
		case "/v0/management/config":
			mu.Lock()
			body := runtimeBody
			mu.Unlock()
			_, _ = writer.Write([]byte(body))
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

	cache := newCredentialCacheStore()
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

	// 4. Post-write reload grace + RuntimeConfigRevision prevents caching pre-reload
	// models under the saved ETag, ignores stale pre-save runtime reads, and
	// invalidates once hot reload completes.
	if _, err := clientA.RuntimeConfigRevision(context.Background()); err != nil {
		t.Fatalf("initial RuntimeConfigRevision failed: %v", err)
	}
	staleReadSeq := clientA.runtimeConfigReadSeq()
	clientA.invalidateCredentialModelsAfterConfigWrite(`"etag-v2"`)
	mu.Lock()
	configETag = `"etag-v2"`
	modelResponse = `{"models":[{"id":"pre-reload-excluded"}]}`
	mu.Unlock()
	modelReads.Store(0)
	// First sweep before hot reload returns pre-reload model, must NOT cache it under etag-v2.
	preReload, hitPre1, err := clientA.cachedAuthFileModels(context.Background(), file, `etag:"etag-v2"`)
	if err != nil {
		t.Fatal(err)
	}
	if hitPre1 || len(preReload) != 1 || preReload[0].ID != "pre-reload-excluded" {
		t.Fatalf("unexpected pre-reload result: hit=%v models=%v", hitPre1, preReload)
	}
	// A delayed runtime revision observation AND a delayed config ETag from
	// before the save must neither corrupt lastRuntimeRev nor replace etag-v2.
	clientA.observeRuntimeConfigRevision("delayed-r0", staleReadSeq)
	clientA.observeConfigETagIfSeq(`"etag-v1"`, staleReadSeq)
	// A fresh post-save runtime check that STILL observes pre-reload r1 must
	// also keep the reload grace armed (not treat delayed-r0 -> r1 as a reload).
	if _, err := clientA.RuntimeConfigRevision(context.Background()); err != nil {
		t.Fatalf("unchanged post-save RuntimeConfigRevision failed: %v", err)
	}
	// Repeating the lookup before runtime reload must still miss and hit CPA.
	preReload2, hitPre2, err := clientA.cachedAuthFileModels(context.Background(), file, `etag:"etag-v2"`)
	if err != nil {
		t.Fatal(err)
	}
	if hitPre2 || modelReads.Load() != 2 || len(preReload2) != 1 || preReload2[0].ID != "pre-reload-excluded" {
		t.Fatalf("pre-reload repeat must miss while reload grace is active: hit=%v reads=%d models=%v", hitPre2, modelReads.Load(), preReload2)
	}
	// CPA finishes async hot reload: RuntimeConfigRevision advances R1 -> R2.
	mu.Lock()
	runtimeBody = `{"version":"r2"}`
	modelResponse = `{"models":[{"id":"post-reload-clean"}]}`
	mu.Unlock()
	if _, err := clientA.RuntimeConfigRevision(context.Background()); err != nil {
		t.Fatalf("post-reload RuntimeConfigRevision failed: %v", err)
	}
	postReload, hit, err := clientA.cachedAuthFileModels(context.Background(), file, `etag:"etag-v2"`)
	if err != nil {
		t.Fatal(err)
	}
	if hit || len(postReload) != 1 || postReload[0].ID != "post-reload-clean" {
		t.Fatalf("expected fresh post-reload model after runtime revision change, hit=%v models=%v", hit, postReload)
	}
	// Subsequent sweep after reload hits cache with zero extra upstream calls.
	cachedPost, hit2, err := clientA.cachedAuthFileModels(context.Background(), file, `etag:"etag-v2"`)
	if err != nil {
		t.Fatal(err)
	}
	if !hit2 || len(cachedPost) != 1 || cachedPost[0].ID != "post-reload-clean" {
		t.Fatalf("expected cache hit after post-reload fetch, hit=%v models=%v", hit2, cachedPost)
	}

	// 5. External strong ETag transition also arms the reload guard when runtime
	// tracking is active, and clears once RuntimeConfigRevision advances R2 -> R3.
	extSeq := clientA.runtimeConfigReadSeq()
	clientA.observeConfigETagIfSeq(`"etag-v3"`, extSeq)
	mu.Lock()
	modelResponse = `{"models":[{"id":"ext-pre-reload"}]}`
	mu.Unlock()
	if _, hitExt1, err := clientA.cachedAuthFileModels(context.Background(), file, `etag:"etag-v3"`); err != nil || hitExt1 {
		t.Fatalf("first external-edit read: hit=%v err=%v", hitExt1, err)
	}
	if _, hitExt2, err := clientA.cachedAuthFileModels(context.Background(), file, `etag:"etag-v3"`); err != nil || hitExt2 {
		t.Fatalf("external-edit repeat before runtime reload must not cache: hit=%v err=%v", hitExt2, err)
	}
	mu.Lock()
	runtimeBody = `{"version":"r3"}`
	modelResponse = `{"models":[{"id":"ext-post-reload"}]}`
	mu.Unlock()
	if _, err := clientA.RuntimeConfigRevision(context.Background()); err != nil {
		t.Fatalf("r3 RuntimeConfigRevision failed: %v", err)
	}
	if got, hit3, err := clientA.cachedAuthFileModels(context.Background(), file, `etag:"etag-v3"`); err != nil || hit3 || len(got) != 1 || got[0].ID != "ext-post-reload" {
		t.Fatalf("post-r3 read: hit=%v err=%v models=%v", hit3, err, got)
	}
	if got, hit4, err := clientA.cachedAuthFileModels(context.Background(), file, `etag:"etag-v3"`); err != nil || !hit4 || len(got) != 1 || got[0].ID != "ext-post-reload" {
		t.Fatalf("post-r3 cached read: hit=%v err=%v models=%v", hit4, err, got)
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
