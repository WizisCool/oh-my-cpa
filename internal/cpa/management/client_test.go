package management

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestClientUsesManagementAuthorizationAndDecodesResponses(t *testing.T) {
	t.Parallel()
	const key = "management-secret"
	server := newV8Server(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/v8/management/config/api-keys/codex" {
			t.Fatalf("request path = %q", request.URL.Path)
		}
		if got := request.Header.Get("Authorization"); got != "Bearer "+key {
			t.Fatalf("authorization = %q", got)
		}
		writer.Header().Set("Content-Type", "application/json")
		writer.Header().Set("X-CLIProxyAPI-Version", "8.1.29")
		_, _ = writer.Write([]byte(`[{"name":"codex-1","base-url":"https://api.example.test","keys":[{"api-key":"secret","auth_index":"a1"}]}]`))
	}))
	defer server.Close()

	client, err := NewClient(server.URL, key, time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := client.EditableConfigAPIKeys(context.Background(), ConfigFamilyCodex)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].AuthIndex != "a1" {
		t.Fatalf("decoded response = %#v", entries)
	}
	if !client.HasManagementKey() {
		t.Fatal("management key should be present")
	}
}

func TestClientAuthFilesDecodesV7ObservationsAndMetadata(t *testing.T) {
	t.Parallel()
	const key = "management-secret"
	server := newV8Server(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/v8/management/credentials" {
			t.Fatalf("request path = %q", request.URL.Path)
		}
		writer.Header().Set("X-CPA-Version", "7.1.2")
		writer.Header().Set("X-CPA-Build-Date", "2025-01-01")
		_, _ = writer.Write([]byte(`{"files":[{"id":"auth-1","auth_index":"a1","type":"gemini","provider":"gemini","success":12,"failed":2,"recent_requests":[{"time":"2025-01-01T00:00:00Z","success":3,"failed":1}],"quota":{"signals":{"remaining":"9"}},"model_quotas":{"gemini-2.0":{"signals":{"remaining":"4"}}},"status":"ok"}]}`))
	}))
	defer server.Close()
	client, err := NewClient(server.URL, key, time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	files, meta, err := client.AuthFilesWithMeta(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if meta.Header.Get("X-CPA-Version") != "7.1.2" || meta.Header.Get("X-CPA-Build-Date") != "2025-01-01" {
		t.Fatalf("response metadata = %#v", meta.Header)
	}
	if len(files.Files) != 1 {
		t.Fatalf("files = %#v", files.Files)
	}
	file := files.Files[0]
	if file.Type != "gemini" || file.Success != 12 || file.Failed != 2 || len(file.RecentRequests) != 1 || file.Quota["signals"] == nil {
		t.Fatalf("decoded v7 auth file = %#v", file)
	}
}

func TestClientAuthFilesDecodesOptionalClaudePlanMetadata(t *testing.T) {
	t.Parallel()
	server := newV8Server(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v8/management/credentials" {
			t.Errorf("request path = %q", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(`{"files":[
			{"provider":"claude","organization_type":"claude_team","rate_limit_tier":"default_claude_max_5x"},
			{"type":"claude","rate_limit_tier":"default_claude_max_20x"},
			{"provider":"claude","organization_type":{},"rate_limit_tier":null},
			{"provider":"claude"}
		]}`))
	}))
	defer server.Close()
	client, err := NewClient(server.URL, "test-key", time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	res, err := client.AuthFiles(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := [][2]string{{"claude_team", "default_claude_max_5x"}, {"", "default_claude_max_20x"}, {}, {}}
	if len(res.Files) != len(want) {
		t.Fatalf("files = %d, want %d", len(res.Files), len(want))
	}
	for i, file := range res.Files {
		if got := [2]string{file.OrganizationType, file.RateLimitTier}; got != want[i] {
			t.Errorf("file %d plan fields = %q, want %q", i, got, want[i])
		}
	}
}

func TestClientAuthFilesToleratesUnexpectedTimeFieldShapes(t *testing.T) {
	t.Parallel()
	server := newV8Server(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		_, _ = writer.Write([]byte(`{"files":[
			{"name":"rfc3339.json","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-02T00:00:00Z","last_refresh":"2026-01-03T00:00:00Z"},
			{"name":"epoch.json","created_at":1767225600,"updated_at":1767225600.5,"last_refresh":null},
			{"name":"object.json","created_at":{"seconds":1},"updated_at":true,"last_refresh":""},
			{"name":"absent.json"}
		]}`))
	}))
	defer server.Close()
	client, err := NewClient(server.URL, "management-secret", time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	files, err := client.AuthFiles(context.Background())
	if err != nil {
		t.Fatalf("mixed time formats must not fail the whole decode: %v", err)
	}
	if len(files.Files) != 4 {
		t.Fatalf("files = %#v", files.Files)
	}
	if string(files.Files[0].CreatedAt) != `"2026-01-01T00:00:00Z"` {
		t.Fatalf("string time = %s", files.Files[0].CreatedAt)
	}
	if string(files.Files[1].UpdatedAt) != "1767225600.5" || string(files.Files[1].LastRefresh) != "null" {
		t.Fatalf("numeric/null times = %s / %s", files.Files[1].UpdatedAt, files.Files[1].LastRefresh)
	}
	if string(files.Files[2].CreatedAt) != `{"seconds":1}` {
		t.Fatalf("object time = %s", files.Files[2].CreatedAt)
	}
	if len(files.Files[3].CreatedAt) != 0 || files.Files[3].Name != "absent.json" {
		t.Fatalf("absent time = %#v", files.Files[3])
	}
	if files.Files[0].SafeLastRefresh() != "2026-01-03T00:00:00Z" || files.Files[1].SafeLastRefresh() != "" || files.Files[2].SafeLastRefresh() != "" || files.Files[3].SafeLastRefresh() != "" {
		t.Fatalf("unexpected SafeLastRefresh values: %q %q %q %q", files.Files[0].SafeLastRefresh(), files.Files[1].SafeLastRefresh(), files.Files[2].SafeLastRefresh(), files.Files[3].SafeLastRefresh())
	}
}

func TestAuthFileSafeLastRefreshFormatsAliasesAndNewest(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"rfc3339_offset", `{"name":"a.json","last_refresh":"2026-11-01T10:30:45.750+02:00"}`, "2026-11-01T08:30:45Z"},
		{"naive_iso", `{"name":"a.json","last_refresh":"2026-11-01T08:30:45"}`, "2026-11-01T08:30:45Z"},
		{"unix_seconds", `{"name":"a.json","last_refresh":1767225600}`, "2026-01-01T00:00:00Z"},
		{"unix_float_seconds", `{"name":"a.json","last_refresh":1767225600.5}`, "2026-01-01T00:00:00Z"},
		{"unix_millis", `{"name":"a.json","last_refresh":1767225600500}`, "2026-01-01T00:00:00Z"},
		{"unix_string_seconds", `{"name":"a.json","last_refresh":"1767225600"}`, "2026-01-01T00:00:00Z"},
		{"unix_string_float", `{"name":"a.json","last_refresh":"1767225600.5"}`, "2026-01-01T00:00:00Z"},
		{"alias_lastRefresh", `{"name":"a.json","lastRefresh":"2026-02-03T04:05:06Z"}`, "2026-02-03T04:05:06Z"},
		{"alias_last_refreshed_at", `{"name":"a.json","last_refreshed_at":1767225600}`, "2026-01-01T00:00:00Z"},
		{"alias_lastRefreshedAt", `{"name":"a.json","lastRefreshedAt":"2026-03-04T05:06:07Z"}`, "2026-03-04T05:06:07Z"},
		{"newest_across_aliases", `{"name":"a.json","last_refresh":"2026-01-01T00:00:00Z","lastRefresh":"2026-01-05T12:00:00Z","last_refreshed_at":"2026-01-03T00:00:00Z","lastRefreshedAt":1767312000}`, "2026-01-05T12:00:00Z"},
		{"valid_alias_wins_over_invalid_canonical", `{"name":"a.json","last_refresh":"SYNTHETIC-SECRET","lastRefresh":"2026-01-06T00:00:00Z"}`, "2026-01-06T00:00:00Z"},
		{"rejects_zero_epoch_and_go_zero_time", `{"name":"a.json","last_refresh":"0001-01-01T00:00:00Z","lastRefresh":"1970-01-01T00:00:00Z","last_refreshed_at":0,"lastRefreshedAt":-10}`, ""},
		{"rejects_subsecond_epoch_and_overflow", `{"name":"a.json","last_refresh":0.5,"lastRefresh":9999999999999999}`, ""},
		{"rejects_non_timestamp_and_secret", `{"name":"a.json","last_refresh":"https://provider.test/?token=SECRET","lastRefresh":{"seconds":1},"last_refreshed_at":true}`, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var file AuthFile
			if err := json.Unmarshal([]byte(tc.raw), &file); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if got := file.SafeLastRefresh(); got != tc.want {
				t.Fatalf("SafeLastRefresh() = %q, want %q", got, tc.want)
			}
			if cloned := file.Clone().SafeLastRefresh(); cloned != tc.want {
				t.Fatalf("Clone().SafeLastRefresh() = %q, want %q", cloned, tc.want)
			}
		})
	}
}

func TestClientAuthFileMutationsUseFixedEndpoints(t *testing.T) {
	t.Parallel()
	type observation struct {
		method   string
		path     string
		rawQuery string
		body     string
		ctype    string
	}
	var seen []observation
	server := newV8Server(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		// A status change can make CPA save the configuration file, so the client
		// first reads the exact stored bytes via ?raw=true to check whether it is
		// still a legacy file and capture a backup.
		if request.URL.Path == "/v8/management/config.yaml" && request.URL.Query().Get("raw") == "true" {
			const rawYAML = "config-version: 8\n"
			writer.Header().Set("ETag", storedConfigVersion(rawYAML))
			_, _ = writer.Write([]byte(rawYAML))
			return
		}
		body, _ := io.ReadAll(request.Body)
		seen = append(seen, observation{method: request.Method, path: request.URL.Path, rawQuery: request.URL.RawQuery, body: string(body), ctype: request.Header.Get("Content-Type")})
		writer.Header().Set("Content-Type", "application/json")
		if request.URL.Path == "/v8/management/credentials/download" {
			_, _ = writer.Write([]byte(`{"token":"raw-file-content"}`))
			return
		}
		_, _ = writer.Write([]byte(`{"status":"success"}`))
	}))
	defer server.Close()
	client, err := NewClient(server.URL, "management-secret", time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := client.PatchAuthFileStatus(ctx, "a b.json", "idx 1", true); err != nil {
		t.Fatal(err)
	}
	if _, err := client.PatchAuthFileFields(ctx, "a b.json", map[string]any{"priority": 10, "note": "x"}); err != nil {
		t.Fatal(err)
	}
	if _, err := client.UploadAuthFile(ctx, "up.json", []byte(`{"type":"gemini"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := client.DeleteAuthFiles(ctx, []string{"a b.json", "c.json"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := client.DownloadAuthFile(ctx, "a b.json"); err != nil {
		t.Fatal(err)
	}
	if _, err := client.AuthFileModels(ctx, "a b.json"); err != nil {
		t.Fatal(err)
	}

	want := []observation{
		{method: http.MethodPatch, path: "/v8/management/credentials/status", body: `{"auth_index":"idx 1","disabled":true,"name":"a b.json"}`, ctype: "application/json"},
		{method: http.MethodPatch, path: "/v8/management/credentials/fields", body: `{"name":"a b.json","note":"x","priority":10}`, ctype: "application/json"},
		{method: http.MethodPost, path: "/v8/management/credentials", rawQuery: "name=up.json", body: `{"type":"gemini"}`, ctype: "application/json"},
		{method: http.MethodDelete, path: "/v8/management/credentials", body: `{"names":["a b.json","c.json"]}`, ctype: "application/json"},
		{method: http.MethodGet, path: "/v8/management/credentials/download", rawQuery: "name=a+b.json"},
		{method: http.MethodGet, path: "/v8/management/credentials/models", rawQuery: "name=a+b.json"},
	}
	if len(seen) != len(want) {
		t.Fatalf("request count = %d, want %d: %#v", len(seen), len(want), seen)
	}
	for index := range want {
		if seen[index].method != want[index].method || seen[index].path != want[index].path {
			t.Fatalf("request %d = %s %s, want %s %s", index, seen[index].method, seen[index].path, want[index].method, want[index].path)
		}
		if want[index].rawQuery != "" && seen[index].rawQuery != want[index].rawQuery {
			t.Fatalf("request %d query = %q, want %q", index, seen[index].rawQuery, want[index].rawQuery)
		}
		if want[index].body != "" && seen[index].body != want[index].body {
			t.Fatalf("request %d body = %q, want %q", index, seen[index].body, want[index].body)
		}
		if want[index].ctype != "" && seen[index].ctype != want[index].ctype {
			t.Fatalf("request %d content-type = %q, want %q", index, seen[index].ctype, want[index].ctype)
		}
	}
}

func TestClientDoesNotLeakKeyInHTTPError(t *testing.T) {
	t.Parallel()
	const key = "management-secret"
	server := newV8Server(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.WriteHeader(http.StatusUnauthorized)
		_, _ = writer.Write([]byte(`{"error":"management-secret was rejected"}`))
	}))
	defer server.Close()
	client, err := NewClient(server.URL, key, time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	var response AuthFilesResponse
	err = client.DoJSON(context.Background(), http.MethodGet, "/credentials", &response)
	if err == nil {
		t.Fatal("expected authorization error")
	}
	if strings.Contains(err.Error(), key) || !strings.Contains(err.Error(), "[redacted]") {
		t.Fatalf("error leaked management key or failed to redact echo: %v", err)
	}
	_, err = client.AuthFiles(context.Background())
	var credentialError *HTTPError
	if !errors.As(err, &credentialError) || credentialError.StatusCode != http.StatusUnauthorized || credentialError.Body != "" || strings.Contains(err.Error(), key) {
		t.Fatalf("credential error must preserve only the HTTP status: %v", err)
	}
}

func TestClientApiCall(t *testing.T) {
	t.Parallel()
	const key = "management-secret"
	server := newV8Server(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/v8/management/requests/api-call" {
			t.Fatalf("request path = %q", request.URL.Path)
		}
		if request.Method != http.MethodPost {
			t.Fatalf("request method = %q", request.Method)
		}
		if got := request.Header.Get("Authorization"); got != "Bearer "+key {
			t.Fatalf("authorization = %q", got)
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"status_code":200,"header":{"content-type":["application/json"]},"body":{"plan_type":"pro"}}`))
	}))
	defer server.Close()

	client, err := NewClient(server.URL, key, time.Second, false)
	if err != nil {
		t.Fatal(err)
	}

	resp, err := client.ApiCall(context.Background(), ApiCallRequest{
		AuthIndex: "auth-123",
		Method:    "GET",
		URL:       "https://chatgpt.com/backend-api/wham/usage",
	})
	if err != nil {
		t.Fatalf("ApiCall failed: %v", err)
	}
	if resp.StatusCode != 200 {
		t.Fatalf("expected status 200, got %d", resp.StatusCode)
	}
	if !strings.Contains(string(resp.Body), `"plan_type":"pro"`) {
		t.Fatalf("unexpected body: %s", string(resp.Body))
	}
}

func TestClientApiCallNormalizedBody(t *testing.T) {
	t.Parallel()
	// 1. JSON object shape
	respObj := ApiCallResponse{
		StatusCode: 200,
		Body:       json.RawMessage(`{"plan_type":"pro"}`),
	}
	b1, err := respObj.NormalizedBody()
	if err != nil || !strings.Contains(string(b1), `"plan_type":"pro"`) {
		t.Fatalf("NormalizedBody for object failed: %s, err: %v", string(b1), err)
	}

	// 2. JSON-encoded string shape (escaped quotes)
	respStr := ApiCallResponse{
		StatusCode: 200,
		Body:       json.RawMessage(`"{\"plan_type\":\"plus\"}"`),
	}
	b2, err := respStr.NormalizedBody()
	if err != nil || !strings.Contains(string(b2), `"plan_type":"plus"`) {
		t.Fatalf("NormalizedBody for string failed: %s, err: %v", string(b2), err)
	}
}

func TestNewClientValidatesURLAndKey(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name string
		base string
		key  string
	}{
		{name: "missing url", base: "", key: "secret"},
		{name: "bad scheme", base: "ftp://example.test", key: "secret"},
		{name: "userinfo", base: "http://user:password@example.test", key: "secret"},
		{name: "missing key", base: "http://example.test", key: ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := NewClient(test.base, test.key, time.Second, false); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}

func TestListAllConfiguredModels(t *testing.T) {
	t.Parallel()
	server := newV8Server(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v8/management/config/oauth/model-alias":
			_, _ = w.Write([]byte(`{}`))
		case "/v8/management/credentials":
			_, _ = w.Write([]byte(`{"files":[{"models":[{"id":"claude-3-7-sonnet"}]}]}`))
		case "/v8/management/config/api-keys/codex":
			_, _ = w.Write([]byte(`[{"name":"codex-1","base-url":"https://codex.example.test/v1","keys":[{"api-key":"ck1","models":[{"name":"gpt-5","alias":"gpt-5-alias"}]},{"api-key":"ck2","excluded-models":["*"],"models":[{"name":"disabled-codex"}]}]}]`))
		case "/v8/management/config/api-keys/openai-compatibility":
			_, _ = w.Write([]byte(`[{"name":"oai-1","base-url":"https://oai.example.test/v1","models":[{"name":"deepseek-chat"}]},{"name":"oai-2","base-url":"https://oai2.example.test/v1","disabled":true,"models":[{"name":"disabled-openai"}]}]`))
		case "/v8/management/config/api-keys/claude":
			_, _ = w.Write([]byte(`[{"name":"claude-1","keys":[{"api-key":"ak1","models":[{"name":"claude-3-5-sonnet"}]},{"api-key":"ak2","excluded-models":["*"],"models":[{"name":"disabled-claude"}]}]}]`))
		case "/v8/management/config/api-keys/gemini":
			_, _ = w.Write([]byte(`[{"name":"gemini-1","keys":[{"api-key":"gk1","models":[{"name":"gemini-2.5-flash"}]},{"api-key":"gk2","excluded-models":["*"],"models":[{"name":"disabled-gemini"}]}]}]`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"not_found"}`))
		}
	}))
	defer server.Close()

	client, err := NewClient(server.URL, "key", time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	models, err := client.ListAllConfiguredModels(context.Background())
	if err != nil {
		t.Fatalf("ListAllConfiguredModels failed: %v", err)
	}
	want := []string{"claude-3-5-sonnet", "claude-3-7-sonnet", "deepseek-chat", "gemini-2.5-flash", "gpt-5", "gpt-5-alias"}
	if strings.Join(models, ",") != strings.Join(want, ",") {
		t.Fatalf("models = %v, want %v", models, want)
	}
	catalog, err := client.ListConfiguredModelCatalog(context.Background())
	if err != nil {
		t.Fatalf("ListConfiguredModelCatalog failed: %v", err)
	}
	if catalog["gpt-5-alias"] != "gpt-5" || catalog["gpt-5"] != "gpt-5" {
		t.Fatalf("alias catalog mapping = %v", catalog)
	}
	snapshot, err := client.ListConfiguredModelSnapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	foundConfig, foundOAuth := false, false
	for _, provider := range snapshot.Providers {
		if provider.ID == "codex-0" {
			foundConfig = provider.Family == "codex" && strings.Join(provider.Models, ",") == "gpt-5,gpt-5-alias"
		}
		if provider.IsOAuth {
			foundOAuth = strings.Join(provider.Models, ",") == "claude-3-7-sonnet"
		}
		for _, model := range provider.Models {
			if strings.HasPrefix(model, "disabled-") {
				t.Fatalf("disabled membership: %+v", provider)
			}
		}
	}
	if !foundConfig || !foundOAuth {
		t.Fatalf("provider membership: %+v", snapshot.Providers)
	}
}

// The catalog is read from several sources in one pass, so a gateway that does not
// have one of the endpoints has to stay classifiable as such.
//
// `/auth-files` is the endpoint that makes this concrete: a CPA release that
// predates it answers 404, and the console has to read that as "this gateway cannot
// tell us" rather than as a broken read. The catalog is still refused whole - the
// pricing service replaces its model table from this snapshot, so publishing the
// providers that happened to answer would prune the rates of the ones that did not
// - and the refusal has to keep the original failures reachable for `errors.As`.
func TestConfiguredModelCatalogKeepsItsFailuresTypeable(t *testing.T) {
	t.Parallel()
	// Everything answers, so the aggregate carries exactly the one failure under
	// test rather than a pile of unrelated ones.
	newGateway := func(status int) *httptest.Server {
		return newV8Server(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			writer.Header().Set("Content-Type", "application/json")
			if request.URL.Path == "/v8/management/credentials" {
				writer.WriteHeader(status)
				_, _ = writer.Write([]byte(`{"error":"cannot list auth files"}`))
				return
			}
			if strings.HasPrefix(request.URL.Path, "/v8/management/config/api-keys/") {
				_, _ = writer.Write([]byte(`[]`))
				return
			}
			_, _ = writer.Write([]byte(`{}`))
		}))
	}

	for _, testCase := range []struct {
		name      string
		status    int
		isMissing bool
	}{
		{name: "the endpoint is not there", status: http.StatusNotFound, isMissing: true},
		{name: "the gateway failed", status: http.StatusInternalServerError},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			server := newGateway(testCase.status)
			defer server.Close()
			client, err := NewClient(server.URL, "key", time.Second, false)
			if err != nil {
				t.Fatal(err)
			}

			catalog, err := client.ListConfiguredModelCatalog(context.Background())
			if err == nil {
				t.Fatal("a failed source must fail the catalog")
			}
			if catalog != nil {
				t.Fatalf("a refused catalog must not publish a partial one, got %v", catalog)
			}
			if IsMissingCapability(err) != testCase.isMissing {
				t.Fatalf("IsMissingCapability = %t, want %t (error %v)", IsMissingCapability(err), testCase.isMissing, err)
			}
			// The aggregated message is persisted as the pricing sync's last error and
			// rendered in a one-line strip, and it has to name the source that failed.
			if strings.Contains(err.Error(), "\n") {
				t.Fatalf("the catalog message must stay a single line, got %q", err.Error())
			}
			if !strings.Contains(err.Error(), "auth-files") {
				t.Fatalf("the message must name the source that failed, got %q", err.Error())
			}
		})
	}

	// A gateway that cannot be reached at all is the other half of the
	// classification: every source fails, and none of them is a missing endpoint.
	reachable := newGateway(http.StatusOK)
	url := reachable.URL
	reachable.Close()
	client, err := NewClient(url, "key", time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := client.ListConfiguredModelCatalog(context.Background())
	if err == nil {
		t.Fatal("an unreachable gateway must fail the catalog")
	}
	if catalog != nil {
		t.Fatalf("an unreachable gateway must not publish a catalog, got %v", catalog)
	}
	if IsMissingCapability(err) {
		t.Fatalf("a transport failure must not be reported as a missing capability, got %v", err)
	}
}

func TestPricingEndpointHostDoesNotCarryCredentials(t *testing.T) {
	t.Parallel()
	for _, testCase := range []struct{ input, want string }{
		{"https://ignored:ignored@api.deepseek.example.test:8443/v1?token=ignored", "api.deepseek.example.test"},
		{"https://api.example.test/v1", "api.example.test"},
		{"not a URL", ""}, {"file:///secret", ""},
	} {
		if host := pricingEndpointHost(testCase.input); host != testCase.want {
			t.Fatalf("host = %q, want %q", host, testCase.want)
		}
	}
}

func TestConfiguredModelRoutesRetainPrefixesAndAliases(t *testing.T) {
	t.Parallel()
	for _, rawPrefix := range []string{"team", "/team/", " /team/ ", "team/"} {
		routes := configuredModelRoutes([]ModelAlias{{Name: " gpt-5 ", Alias: " fast "}, {Name: "claude-sonnet"}, {Alias: "invalid"}}, rawPrefix)
		if len(routes) != 2 || routes[0].UpstreamModel != "gpt-5" || routes[0].CallPoint != "team/fast" || routes[1].CallPoint != "team/claude-sonnet" {
			t.Fatalf("prefix %q -> routes = %#v", rawPrefix, routes)
		}
	}
	unprefixed := configuredModelRoutes([]ModelAlias{{Name: "gpt-5"}}, "  /  ")
	if len(unprefixed) != 1 || unprefixed[0].CallPoint != "gpt-5" {
		t.Fatalf("blank/slash prefix -> routes = %#v", unprefixed)
	}
}

func TestListConfiguredModelSnapshotNormalizesRoutePrefixAndFailsOnMissingFamilyRoute(t *testing.T) {
	t.Parallel()
	t.Run("normalizes_route_prefix_without_mutating_stored_prefix", func(t *testing.T) {
		server := newV8Server(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/v8/management/config/oauth/model-alias":
				_, _ = w.Write([]byte(`{}`))
			case "/v8/management/credentials":
				_, _ = w.Write([]byte(`{"files":[]}`))
			case "/v8/management/config/api-keys/claude":
				_, _ = w.Write([]byte(`[{"name":"claude-1","prefix":" /team/ ","keys":[{"api-key":"ak1","models":[{"name":"claude-sonnet"}]}]}]`))
			case "/v8/management/config/api-keys/openai-compatibility":
				_, _ = w.Write([]byte(`[{"name":"relay","base-url":"https://relay.test/v1","prefix":"/edge/","models":[{"name":"deepseek-chat"}],"keys":[{"api-key":"ok1"}]}]`))
			default:
				if strings.HasPrefix(r.URL.Path, "/v8/management/config/api-keys/") {
					w.WriteHeader(http.StatusNotFound)
					_, _ = w.Write([]byte(`{"error":"not_found"}`))
					return
				}
				_, _ = w.Write([]byte(`{}`))
			}
		}))
		t.Cleanup(server.Close)

		client, err := NewClient(server.URL, "key", time.Second, false)
		if err != nil {
			t.Fatal(err)
		}
		snapshot, err := client.ListConfiguredModelSnapshot(context.Background())
		if err != nil {
			t.Fatalf("ListConfiguredModelSnapshot failed: %v", err)
		}
		byID := map[string]ConfiguredModelProvider{}
		for _, p := range snapshot.Providers {
			byID[p.ID] = p
		}
		if p := byID["claude-0"]; p.Prefix != " /team/ " || len(p.Routes) != 1 || p.Routes[0].CallPoint != "team/claude-sonnet" {
			t.Fatalf("claude provider = %+v, want stored Prefix preserved and CallPoint team/claude-sonnet", p)
		}
		if p := byID["openai-compat-0"]; p.Prefix != "/edge/" || len(p.Routes) != 1 || p.Routes[0].CallPoint != "edge/deepseek-chat" {
			t.Fatalf("openai-compat provider = %+v, want stored Prefix preserved and CallPoint edge/deepseek-chat", p)
		}
	})

	t.Run("plain_404_on_v8_family_route_fails_snapshot_instead_of_empty", func(t *testing.T) {
		server := newV8Server(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/v8/management/config/oauth/model-alias":
				_, _ = w.Write([]byte(`{}`))
			case "/v8/management/credentials":
				_, _ = w.Write([]byte(`{"files":[]}`))
			case "/v8/management/config/api-keys/claude":
				// Plain 404 (not CPA's {"error":"not_found"} unset-path marker).
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"error":"route missing"}`))
			default:
				if strings.HasPrefix(r.URL.Path, "/v8/management/config/api-keys/") {
					_, _ = w.Write([]byte(`[]`))
					return
				}
				_, _ = w.Write([]byte(`{}`))
			}
		}))
		t.Cleanup(server.Close)

		client, err := NewClient(server.URL, "key", time.Second, false)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := client.ListConfiguredModelSnapshot(context.Background()); err == nil {
			t.Fatal("expected plain 404 family route failure to fail ListConfiguredModelSnapshot")
		} else if !strings.Contains(err.Error(), "claude") {
			t.Fatalf("expected error to name claude family, got %v", err)
		}
	})
}

func TestServerIDReadsEndpointNormalizesAndFallsBackToHeader(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		raw  string
		want string
		ok   bool
	}{
		{"20fb88e4-73ab-44db-b5b5-4e7120ba3368", "20fb88e4-73ab-44db-b5b5-4e7120ba3368", true},
		{"  20FB88E4-73AB-44DB-B5B5-4E7120BA3368  ", "20fb88e4-73ab-44db-b5b5-4e7120ba3368", true},
		{"00000000-0000-0000-0000-000000000000", "", false},
		{"20fb88e473ab44dbb5b54e7120ba3368", "", false},
		{"urn:uuid:20fb88e4-73ab-44db-b5b5-4e7120ba3368", "", false},
		{"not-a-uuid", "", false},
		{"", "", false},
	} {
		got, ok := NormalizeServerID(tc.raw)
		if ok != tc.ok || got != tc.want {
			t.Fatalf("NormalizeServerID(%q) = (%q, %t), want (%q, %t)", tc.raw, got, ok, tc.want, tc.ok)
		}
	}

	const validUpper = "20FB88E4-73AB-44DB-B5B5-4E7120BA3368"
	const validLower = "20fb88e4-73ab-44db-b5b5-4e7120ba3368"

	cases := []struct {
		name        string
		status      int
		headerID    string
		body        string
		wantID      string
		wantMissing bool
	}{
		{name: "normalizes uppercase body", status: http.StatusOK, headerID: validLower, body: `{"server-id":"` + validUpper + `"}`, wantID: validLower},
		{name: "falls back to header on empty body", status: http.StatusOK, headerID: validUpper, body: `{"server-id":""}`, wantID: validLower},
		{name: "drops malformed body value", status: http.StatusOK, headerID: validLower, body: `{"server-id":"not-a-uuid"}`, wantID: ""},
		{name: "drops nil uuid body", status: http.StatusOK, headerID: "", body: `{"server-id":"00000000-0000-0000-0000-000000000000"}`, wantID: ""},
		{name: "reports missing capability on older gateway", status: http.StatusNotFound, body: `{"error":"not found"}`, wantMissing: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := newV8Server(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				if request.URL.Path != "/v8/management/server/server-id" {
					writer.WriteHeader(http.StatusNotFound)
					return
				}
				if tc.headerID != "" {
					writer.Header().Set(ServerIDHeader, tc.headerID)
				}
				writer.Header().Set("Content-Type", "application/json")
				writer.WriteHeader(tc.status)
				_, _ = writer.Write([]byte(tc.body))
			}))
			defer server.Close()

			client, err := NewClient(server.URL, "secret", time.Second, false)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(client.forgetManagementV8)

			identity, _, err := client.ServerID(context.Background())
			if tc.wantMissing {
				if !IsMissingCapability(err) {
					t.Fatalf("expected missing capability error, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("ServerID failed: %v", err)
			}
			if identity.ServerID != tc.wantID {
				t.Fatalf("ServerID = %q, want %q", identity.ServerID, tc.wantID)
			}
		})
	}
}

func TestAuthFileIDTokenDecodesRawJWTAndNestedOpenAIClaims(t *testing.T) {
	t.Parallel()
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`))
	payload := base64.RawURLEncoding.EncodeToString([]byte(`{
		"email":"owner@example.test",
		"https://api.openai.com/auth":{
			"chatgpt_account_id":"acct_jwt_123",
			"chatgpt_plan_type":"ProMax",
			"chatgpt_subscription_active_until":"2026-12-01T00:00:00Z"
		}
	}`))
	rawJWT, err := json.Marshal(header + "." + payload + ".sig")
	if err != nil {
		t.Fatal(err)
	}
	file := AuthFile{IDToken: rawJWT}
	if got := file.CodexChatgptAccountID(); got != "acct_jwt_123" {
		t.Fatalf("CodexChatgptAccountID = %q, want acct_jwt_123", got)
	}
	if got := file.CodexPlanType(); got != "promax" {
		t.Fatalf("CodexPlanType = %q, want promax", got)
	}
	if untilMS, ok := file.CodexSubscriptionActiveUntil(); !ok || untilMS != time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC).UnixMilli() {
		t.Fatalf("CodexSubscriptionActiveUntil = (%d, %v), want 2026-12-01T00:00:00Z", untilMS, ok)
	}

	malformed := AuthFile{IDToken: json.RawMessage(`"not-a-jwt"`)}
	if got := malformed.CodexChatgptAccountID(); got != "" {
		t.Fatalf("malformed id_token account id = %q, want empty", got)
	}
}

func TestReleaseSessionAffinityClientContract(t *testing.T) {
	t.Parallel()
	var seenMethod, seenPath, seenQuery string
	var status int
	var responseBody string

	server := newV8Server(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenMethod = r.Method
		seenPath = r.URL.Path
		seenQuery = r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(responseBody))
	}))
	defer server.Close()

	client, err := NewClient(server.URL, "secret", time.Second, false)
	if err != nil {
		t.Fatal(err)
	}

	// Rejects empty and mutually exclusive selectors without contacting CPA.
	for _, invalid := range []SessionAffinityReleaseSelector{
		{},
		{SessionID: "sess-1", AuthIndex: "idx-1"},
		{SessionID: "sess-1", Name: "cred.json"},
	} {
		if _, err := client.ReleaseSessionAffinity(context.Background(), invalid); !errors.Is(err, ErrInvalidSessionAffinitySelector) {
			t.Fatalf("selector %+v: got err=%v, want ErrInvalidSessionAffinitySelector", invalid, err)
		}
	}

	// Releases a single session_id.
	status = http.StatusOK
	responseBody = `{"status":"ok","session_id":"sess-42","removed":2,"cache_removed":1,"lcp_removed":1,"active":true}`
	res, err := client.ReleaseSessionAffinity(context.Background(), SessionAffinityReleaseSelector{SessionID: " sess-42 "})
	if err != nil {
		t.Fatalf("session_id release: %v", err)
	}
	if seenMethod != http.MethodDelete || seenPath != "/v8/management/routing/session-affinity" || seenQuery != "session_id=sess-42" {
		t.Fatalf("request = %s %s?%s", seenMethod, seenPath, seenQuery)
	}
	if res.SessionID != "sess-42" || res.Removed != 2 || res.CacheRemoved != 1 || res.LCPRemoved != 1 || !res.Active {
		t.Fatalf("result = %+v", res)
	}

	// Releases all bindings for a credential by auth_index and name.
	responseBody = `{"status":"ok","auth_index":"idx-7","removed":5,"cache_removed":3,"lcp_removed":2,"active":true}`
	res, err = client.ReleaseSessionAffinity(context.Background(), SessionAffinityReleaseSelector{AuthIndex: "idx-7", Name: "codex.json"})
	if err != nil {
		t.Fatalf("credential release: %v", err)
	}
	if seenQuery != "auth_index=idx-7&name=codex.json" || res.AuthIndex != "idx-7" || res.Removed != 5 {
		t.Fatalf("query=%q result=%+v", seenQuery, res)
	}

	// Distinguishes CPA's 404 "auth not found" from an older CPA missing the route.
	status = http.StatusNotFound
	responseBody = `{"error":"auth not found"}`
	if _, err := client.ReleaseSessionAffinity(context.Background(), SessionAffinityReleaseSelector{AuthIndex: "missing"}); !errors.Is(err, ErrSessionAffinityCredentialNotFound) {
		t.Fatalf("unknown credential err = %v, want ErrSessionAffinityCredentialNotFound", err)
	}

	// Plain-text 404 or 405/501 on older CPA builds stays a missing capability.
	for _, tc := range []struct {
		name     string
		code     int
		body     string
		selector SessionAffinityReleaseSelector
	}{
		{"plain_404_credential", http.StatusNotFound, "404 page not found", SessionAffinityReleaseSelector{AuthIndex: "idx-7"}},
		{"json_404_session", http.StatusNotFound, `{"error":"not_found"}`, SessionAffinityReleaseSelector{SessionID: "sess-1"}},
		{"method_not_allowed", http.StatusMethodNotAllowed, "", SessionAffinityReleaseSelector{AuthIndex: "idx-7"}},
		{"not_implemented", http.StatusNotImplemented, "", SessionAffinityReleaseSelector{SessionID: "sess-1"}},
	} {
		status = tc.code
		responseBody = tc.body
		_, err := client.ReleaseSessionAffinity(context.Background(), tc.selector)
		if !IsMissingCapability(err) || errors.Is(err, ErrSessionAffinityCredentialNotFound) {
			t.Fatalf("%s: err = %v, want IsMissingCapability=true", tc.name, err)
		}
	}
}

func TestAuthFilesCoalescesInFlightPerGatewayAndKeyAndInvalidatesOnMutations(t *testing.T) {
	t.Parallel()
	const validKey = "secret-v1"
	const otherKey = "secret-v2"

	var (
		mu             sync.Mutex
		disabled       bool
		blockFirstRead = true
		firstEntered   = make(chan struct{})
		releaseFirst   = make(chan struct{})
		enterOnce      sync.Once
		validReads     atomic.Int64
		otherReads     atomic.Int64
	)

	server := newV8Server(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-CPA-Version", "8.1.33")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v8/management/credentials":
			auth := r.Header.Get("Authorization")
			if auth == "Bearer "+otherKey {
				otherReads.Add(1)
				_, _ = w.Write([]byte(`{"files":[{"name":"other.json","auth_index":"idx-other","provider":"codex"}]}`))
				return
			}
			if auth != "Bearer "+validKey {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			validReads.Add(1)
			mu.Lock()
			shouldBlock := blockFirstRead
			if shouldBlock {
				blockFirstRead = false
			}
			mu.Unlock()
			if shouldBlock {
				enterOnce.Do(func() { close(firstEntered) })
				select {
				case <-releaseFirst:
				case <-r.Context().Done():
					return
				}
			}
			mu.Lock()
			isDisabled := disabled
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"files": []map[string]any{{
					"name":       "codex-1.json",
					"auth_index": "idx-1",
					"provider":   "codex",
					"disabled":   isDisabled,
				}},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v8/management/routing/cooldown/reset":
			mu.Lock()
			disabled = true
			mu.Unlock()
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	var releaseOnce sync.Once
	unblockFirst := func() { releaseOnce.Do(func() { close(releaseFirst) }) }
	t.Cleanup(unblockFirst)

	store := newCredentialCacheStore()
	newScopedClient := func(key string) *Client {
		c, err := NewClient(server.URL, key, 2*time.Second, false)
		if err != nil {
			t.Fatal(err)
		}
		c.credCache = store
		return c
	}

	clientA := newScopedClient(validKey)
	clientB := newScopedClient(validKey)
	clientOther := newScopedClient(otherKey)

	// Warm v8 gate so only /credentials requests are measured below.
	if ok, err := clientA.SupportsManagementV8(context.Background()); err != nil || !ok {
		t.Fatalf("SupportsManagementV8 = (%t, %v)", ok, err)
	}

	// 1. Concurrent AuthFiles, AuthFilesWithMeta, and Health across separate Client
	// instances sharing (baseURL, managementKey) coalesce into 1 upstream call.
	cancelCtx, cancelFirst := context.WithCancel(context.Background())
	firstErrCh := make(chan error, 1)
	go func() {
		_, err := clientA.AuthFiles(cancelCtx)
		firstErrCh <- err
	}()
	select {
	case <-firstEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for first AuthFiles request")
	}

	var (
		wg         sync.WaitGroup
		respB      AuthFilesResponse
		metaB      ResponseMeta
		respC      AuthFilesResponse
		healthErr  error
		errB, errC error
		sharedB    bool
	)
	wg.Add(3)
	go func() {
		defer wg.Done()
		respB, metaB, sharedB, errB = clientB.AuthFilesWithMetaShared(context.Background())
	}()
	go func() {
		defer wg.Done()
		respC, errC = clientA.AuthFiles(context.Background())
	}()
	go func() {
		defer wg.Done()
		healthErr = clientB.Health(context.Background())
	}()

	// Wait deterministically until all 4 waiters (first + B + C + Health) have
	// joined the active in-flight call so later mutation/cancellation checks
	// cannot race with goroutine scheduling under -race / CPU load.
	flightKey := strconv.FormatUint(clientA.AuthFilesCacheGen(), 10)
	waitDeadline := time.Now().Add(2 * time.Second)
	for {
		gw := clientA.credentialCache().gateway(clientA.cacheScope(), false)
		waiters := 0
		if gw != nil {
			gw.authFilesFlight.mu.Lock()
			if call := gw.authFilesFlight.calls[flightKey]; call != nil {
				waiters = call.waiters
			}
			gw.authFilesFlight.mu.Unlock()
		}
		if waiters == 4 {
			break
		}
		if time.Now().After(waitDeadline) {
			t.Fatalf("timed out waiting for coalesced AuthFiles waiters: got %d, want 4", waiters)
		}
		time.Sleep(time.Millisecond)
	}

	// Verify:
	// (a) distinct management key does NOT join validKey's blocked flight.
	otherResp, err := clientOther.AuthFiles(context.Background())
	if err != nil || len(otherResp.Files) != 1 || otherResp.Files[0].Name != "other.json" {
		t.Fatalf("distinct management key AuthFiles = (%+v, %v), want other.json", otherResp, err)
	}
	if got := otherReads.Load(); got != 1 {
		t.Fatalf("distinct key reads = %d, want 1", got)
	}

	// (b) WithFreshAuthFiles bypasses the blocked flight and starts a new request.
	freshResp, err := clientA.AuthFiles(WithFreshAuthFiles(context.Background()))
	if err != nil || len(freshResp.Files) != 1 {
		t.Fatalf("WithFreshAuthFiles = (%+v, %v)", freshResp, err)
	}
	if got := validReads.Load(); got != 2 {
		t.Fatalf("validReads after WithFreshAuthFiles = %d, want 2", got)
	}

	// (c) Mutation (ResetQuota) advances authFilesGen so a post-mutation read
	// immediately fetches fresh state without joining the pre-mutation blocked flight.
	if err := clientA.ResetQuota(context.Background(), "idx-1"); err != nil {
		t.Fatalf("ResetQuota failed: %v", err)
	}
	postMutation, err := clientB.AuthFiles(context.Background())
	if err != nil || len(postMutation.Files) != 1 || !postMutation.Files[0].Disabled {
		t.Fatalf("post-mutation AuthFiles returned stale state: (%+v, %v)", postMutation, err)
	}
	if got := validReads.Load(); got != 3 {
		t.Fatalf("validReads after post-mutation read = %d, want 3", got)
	}

	// (d) Cancelling the first waiter does not cancel the shared flight for B/C/Health.
	cancelFirst()
	if err := <-firstErrCh; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled waiter err = %v, want context.Canceled", err)
	}

	unblockFirst()
	wg.Wait()
	if errB != nil || errC != nil || healthErr != nil {
		t.Fatalf("coalesced reads failed: errB=%v errC=%v healthErr=%v", errB, errC, healthErr)
	}
	if !sharedB {
		t.Fatal("expected clientB to report shared=true after joining clientA's in-flight request")
	}
	if metaB.Header.Get("X-CPA-Version") != "8.1.33" {
		t.Fatalf("metaB X-CPA-Version = %q, want 8.1.33", metaB.Header.Get("X-CPA-Version"))
	}
	if metaB.Duration <= 0 {
		t.Fatalf("expected positive upstream Duration on coalesced ResponseMeta, got %v", metaB.Duration)
	}
	// Mutating respB must not corrupt respC (isolated deep clones).
	respB.Files[0].Name = "mutated.json"
	if respC.Files[0].Name != "codex-1.json" {
		t.Fatalf("shared callers aliased AuthFile slice: respC.Name = %q", respC.Files[0].Name)
	}
	if got := validReads.Load(); got != 3 {
		t.Fatalf("total validReads = %d, want 3 (1 coalesced burst + 1 fresh + 1 post-mutation)", got)
	}

	// (e) AuthFilesCacheGen remains strictly monotonic even across gateway-map eviction.
	genBeforeEvict := clientA.AuthFilesCacheGen()
	for i := range maxCredentialCacheGateways + 2 {
		scope := gatewayCacheScope(server.URL, "evict-key-"+strconv.Itoa(i))
		store.gateway(scope, true)
	}
	genAfterEvict := clientA.AuthFilesCacheGen()
	if genAfterEvict <= genBeforeEvict {
		t.Fatalf("AuthFilesCacheGen recycled after eviction: after=%d <= before=%d", genAfterEvict, genBeforeEvict)
	}
	clientA.invalidateAuthFilesCache()
	if genAfterSecondMut := clientA.AuthFilesCacheGen(); genAfterSecondMut <= genAfterEvict {
		t.Fatalf("AuthFilesCacheGen did not advance after post-eviction invalidation: %d <= %d", genAfterSecondMut, genAfterEvict)
	}
}
