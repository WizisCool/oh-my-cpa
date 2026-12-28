package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/auth"
	"github.com/oh-my-cpa/oh-my-cpa/internal/config"
	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/crypto"
	"github.com/oh-my-cpa/oh-my-cpa/internal/domain"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
)

type recordedCPARequest struct {
	Method string
	Path   string
	Query  string
	Body   string
}

type cpaRecorder struct {
	mu       sync.Mutex
	requests []recordedCPARequest
}

func (r *cpaRecorder) record(request *http.Request) {
	body, _ := io.ReadAll(request.Body)
	request.Body = io.NopCloser(bytes.NewReader(body))
	r.mu.Lock()
	defer r.mu.Unlock()
	r.requests = append(r.requests, recordedCPARequest{
		Method: request.Method,
		Path:   request.URL.Path,
		Query:  request.URL.RawQuery,
		Body:   string(body),
	})
}

func (r *cpaRecorder) all() []recordedCPARequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]recordedCPARequest(nil), r.requests...)
}

func (r *cpaRecorder) last(t *testing.T, method, path string) recordedCPARequest {
	t.Helper()
	var found *recordedCPARequest
	for index := range r.requests {
		if r.requests[index].Method == method && r.requests[index].Path == path {
			candidate := r.requests[index]
			found = &candidate
		}
	}
	if found == nil {
		t.Fatalf("no CPA %s %s recorded in %#v", method, path, r.requests)
	}
	return *found
}

// startAuthFilesTestServer wires the real router to a fake CPA Management API
// through a configured default instance, exactly as the running product does.
func startAuthFilesTestServer(t *testing.T, managementKey string, handler func(http.ResponseWriter, *http.Request)) (*http.Client, string, *cpaRecorder) {
	t.Helper()
	recorder := &cpaRecorder{}
	cpaServer := newFakeCPA(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		recorder.record(request)
		if managementKey != "" && request.Header.Get("Authorization") != "Bearer "+managementKey {
			writer.WriteHeader(http.StatusUnauthorized)
			_, _ = writer.Write([]byte(`{"error":"unauthorized"}`))
			return
		}
		handler(writer, request)
	}))
	t.Cleanup(cpaServer.Close)

	db, err := repository.Open(context.Background(), authFilesMemoryDSN("auth_files_facade"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	repo := repository.New(db)
	cipher, err := crypto.New("01234567890123456789012345678901")
	if err != nil {
		t.Fatal(err)
	}
	ciphertext, nonce, err := cipher.Encrypt([]byte("management-secret-value"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := repo.UpsertInstance(context.Background(), domain.CPAInstance{
		ID: "default", Name: "Test CPA", BaseURL: cpaServer.URL,
		ManagementKeyCiphertext: ciphertext, ManagementKeyNonce: nonce,
		CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	authManager, err := auth.New("management-secret-value", "/omc", "")
	if err != nil {
		t.Fatal(err)
	}
	appHandler := NewHandler(config.Config{BasePath: "/omc", Version: "test", RequestTimeout: 5 * time.Second}, repo, cipher, nil, authManager)
	server := httptest.NewServer(appHandler.Router())
	t.Cleanup(server.Close)

	client := signedInClient(t, server.URL+"/omc/api/auth/login", "management-secret-value")
	return client, server.URL, recorder
}

func doJSON(t *testing.T, client *http.Client, method, url, body string) (*http.Response, []byte) {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = bytes.NewBufferString(body)
	}
	request, err := http.NewRequest(method, url, reader)
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response, raw
}

func authFilesMemoryDSN(purpose string) string {
	return dashboardMemoryDSN(purpose)
}

func TestManagementAuthFilesFacadeProjectsAndForwards(t *testing.T) {
	t.Parallel()
	const refreshToken = "super-secret-refresh-token"
	const filesFixture = `{"files":[
	{"id":"claude-id","name":"claude.json","auth_index":"idx-1","type":"claude","provider":"claude","status":"ok","email":"owner@example.test","success":10,"failed":2,
	"models":[{"id":"claude-sonnet","display_name":"Sonnet"}],"recent_requests":[{"time":"2026-01-01T00:00:00Z","success":3,"failed":1}],
	"quota":{"observed_at":"2026-01-01T00:00:00Z","signals":{"state":"ok"}},"model_quotas":{"claude-sonnet":{"signals":{"state":"throttled"}}},
	"priority":5,"weight":3,"note":"primary","created_at":"2026-01-01T00:00:00Z","updated_at":1767225600,"last_refresh":null,
	"path":"/var/cpa/secrets/claude.json","account":"REFRESH_TOKEN_SECRET","metadata":{"refresh_token":"REFRESH_TOKEN_SECRET"}},
	{"name":"a-missing.json","provider":"gemini","oauth_provider":" Harbor-CN ","status":"failed","runtime_only":true}]}`
	runtimePriority := 5
	runtimeWeight := 3
	runtimeNote := "primary"
	safeFields := map[string]any{
		"type":            "claude",
		"prefix":          "team-a",
		"proxy_url":       "",
		"expired":         "2027-01-02T03:04:05Z",
		"disable_cooling": true,
		"websockets":      false,
		"using_api":       false,
		"excluded_models": []string{"old-model"},
	}

	handler := func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		switch {
		case request.URL.Path == "/v8/management/credentials/models":
			_, _ = writer.Write([]byte(`{"models":[{"id":"gemini-pro","display_name":"Gemini Pro"},{"id":"","display_name":"skip me"}]}`))
		case request.URL.Path == "/v8/management/credentials/download":
			payload := make(map[string]any, len(safeFields)+1)
			for key, value := range safeFields {
				payload[key] = value
			}
			payload["refresh_token"] = refreshToken
			_ = json.NewEncoder(writer).Encode(payload)
		case request.URL.Path == "/v8/management/credentials/status",
			request.URL.Path == "/v8/management/credentials/fields":
			if request.URL.Path == "/v8/management/credentials/fields" {
				var forwarded map[string]any
				if err := json.NewDecoder(request.Body).Decode(&forwarded); err != nil {
					t.Fatalf("decode fields patch: %v", err)
				}
				if value, ok := forwarded["priority"].(float64); ok {
					runtimePriority = int(value)
				}
				if value, ok := forwarded["weight"].(float64); ok {
					runtimeWeight = int(value)
				}
				if value, ok := forwarded["note"].(string); ok {
					runtimeNote = value
				}
				for _, key := range []string{"priority", "weight", "prefix", "proxy_url", "expired", "disable_cooling", "websockets", "using_api", "excluded_models"} {
					if value, ok := forwarded[key]; ok {
						safeFields[key] = value
					}
				}
			}
			_, _ = writer.Write([]byte(`{"status":"success"}`))
		case request.URL.Path == "/v8/management/credentials" && request.Method == http.MethodGet:
			var response managementAuthFilesResponse
			if err := json.Unmarshal([]byte(filesFixture), &response); err != nil {
				t.Fatal(err)
			}
			for index := range response.Files {
				if response.Files[index].Name != "claude.json" {
					continue
				}
				response.Files[index].Priority = runtimePriority
				response.Files[index].Weight = int64(runtimeWeight)
				response.Files[index].Note = runtimeNote
			}
			_ = json.NewEncoder(writer).Encode(response)
		case request.URL.Path == "/v8/management/credentials" && request.Method == http.MethodDelete:
			_, _ = writer.Write([]byte(`{"status":"ok","deleted":2,"files":["claude.json","second.json"]}`))
		default:
			_, _ = writer.Write([]byte(`{"status":"success"}`))
		}
	}
	client, baseURL, recorder := startAuthFilesTestServer(t, "management-secret-value", handler)
	base := baseURL + "/omc/api/v1/management/auth-files"

	response, raw := doJSON(t, client, http.MethodGet, base, "")
	if response.StatusCode != http.StatusOK {
		t.Fatalf("list status = %d body = %s", response.StatusCode, raw)
	}
	var listed managementAuthFilesResponse
	if err := json.Unmarshal(raw, &listed); err != nil {
		t.Fatal(err)
	}
	if listed.Total != 2 || len(listed.Files) != 2 {
		t.Fatalf("listed = %#v", listed)
	}
	// The login entry reaches the console in the form plugins declare entries in, so it can be
	// matched against them; the other file reports none and the field stays absent.
	if listed.Files[0].Name != "a-missing.json" || !listed.Files[0].RuntimeOnly || listed.Files[0].OAuthProvider != "harbor-cn" || listed.Files[1].OAuthProvider != "" {
		t.Fatalf("first file = %#v", listed.Files[0])
	}
	claude := listed.Files[1]
	if claude.Name != "claude.json" || claude.AuthIndex != "idx-1" || claude.Type != "claude" || claude.Email != "owner@example.test" {
		t.Fatalf("projection = %#v", claude)
	}
	if claude.Success != 10 || claude.Failed != 2 || claude.Priority != 5 || claude.Weight != 3 || claude.Note != "primary" {
		t.Fatalf("stats projection = %#v", claude)
	}
	if len(claude.RecentRequests) != 1 || claude.RecentRequests[0].Success != 3 || claude.RecentRequests[0].Failed != 1 {
		t.Fatalf("recent requests = %#v", claude.RecentRequests)
	}
	if claude.Quota == nil || claude.Quota.Signals["state"] != "ok" {
		t.Fatalf("quota = %#v", claude.Quota)
	}
	if claude.ModelQuotas["claude-sonnet"].Signals["state"] != "throttled" {
		t.Fatalf("model quotas = %#v", claude.ModelQuotas)
	}
	if len(claude.Models) != 1 || claude.Models[0].ID != "claude-sonnet" {
		t.Fatalf("models = %#v", claude.Models)
	}
	for _, secret := range []string{"REFRESH_TOKEN_SECRET", "management-secret-value", "/var/cpa", `"path"`, `"metadata"`} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("auth-files list leaked %q: %s", secret, raw)
		}
	}

	response, raw = doJSON(t, client, http.MethodGet, base+"?name=claude.json", "")
	if response.StatusCode != http.StatusOK {
		t.Fatalf("filtered list status = %d body = %s", response.StatusCode, raw)
	}
	if err := json.Unmarshal(raw, &listed); err != nil {
		t.Fatal(err)
	}
	if listed.Total != 1 || listed.Files[0].Name != "claude.json" {
		t.Fatalf("filtered list = %#v", listed)
	}

	response, raw = doJSON(t, client, http.MethodGet, base+"?auth_index=idx-1", "")
	if response.StatusCode != http.StatusOK {
		t.Fatalf("auth index filter status = %d body = %s", response.StatusCode, raw)
	}
	if err := json.Unmarshal(raw, &listed); err != nil {
		t.Fatal(err)
	}
	if listed.Total != 1 || listed.Files[0].AuthIndex != "idx-1" {
		t.Fatalf("auth index filter = %#v", listed)
	}

	response, raw = doJSON(t, client, http.MethodPatch, base+"/status", `{"name":"claude.json","auth_index":"idx-1","disabled":true}`)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status patch = %d body = %s", response.StatusCode, raw)
	}
	var forwardedStatus map[string]any
	if err := json.Unmarshal([]byte(recorder.last(t, http.MethodPatch, "/v8/management/credentials/status").Body), &forwardedStatus); err != nil {
		t.Fatal(err)
	}
	if forwardedStatus["name"] != "claude.json" || forwardedStatus["auth_index"] != "idx-1" || forwardedStatus["disabled"] != true {
		t.Fatalf("forwarded status body = %#v", forwardedStatus)
	}

	response, raw = doJSON(t, client, http.MethodPatch, base+"/fields", `{"name":"claude.json","priority":10,"websockets":false,"note":"renamed","excluded_models":["x"],"proxy_url":"","using-api":true,"expired":"2028-02-03T04:05:06Z"}`)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("fields patch = %d body = %s", response.StatusCode, raw)
	}
	var forwardedFields map[string]any
	if err := json.Unmarshal([]byte(recorder.last(t, http.MethodPatch, "/v8/management/credentials/fields").Body), &forwardedFields); err != nil {
		t.Fatal(err)
	}
	if forwardedFields["name"] != "claude.json" || forwardedFields["priority"] != float64(10) || forwardedFields["note"] != "renamed" {
		t.Fatalf("forwarded fields body = %#v", forwardedFields)
	}
	if _, exists := forwardedFields["using-api"]; exists {
		t.Fatalf("kebab-case alias was not canonicalised: %#v", forwardedFields)
	}
	if forwardedFields["using_api"] != true {
		t.Fatalf("using_api alias = %#v", forwardedFields["using_api"])
	}
	for _, secret := range []string{refreshToken, "REFRESH_TOKEN_SECRET", "/var/cpa"} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("fields patch leaked %q: %s", secret, raw)
		}
	}
	var mutation struct {
		Status string                       `json:"status"`
		File   managementAuthFileResponse   `json:"file"`
		Fields managementAuthFileSafeFields `json:"fields"`
	}
	if err := json.Unmarshal(raw, &mutation); err != nil {
		t.Fatal(err)
	}
	if mutation.Status != "ok" || mutation.File.Priority != 10 || mutation.File.Note != "renamed" {
		t.Fatalf("field update was not read back from CPA: %s", raw)
	}
	if mutation.Fields.UsingAPI != true || mutation.Fields.Expired != "2028-02-03T04:05:06Z" || !equalStringSlices(mutation.Fields.ExcludedModels, []string{"x"}) {
		t.Fatalf("safe fields were not read back from CPA: %#v", mutation.Fields)
	}

	response, raw = doJSON(t, client, http.MethodGet, base+"/safe-fields?name=claude.json&auth_index=idx-1", "")
	if response.StatusCode != http.StatusOK {
		t.Fatalf("safe fields status = %d body = %s", response.StatusCode, raw)
	}
	for _, secret := range []string{refreshToken, "REFRESH_TOKEN_SECRET", "/var/cpa"} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("safe fields leaked %q: %s", secret, raw)
		}
	}
	var safe managementAuthFileSafeFields
	if err := json.Unmarshal(raw, &safe); err != nil {
		t.Fatal(err)
	}
	if safe.Name != "claude.json" || safe.UsingAPI != true || safe.Expired != "2028-02-03T04:05:06Z" || !equalStringSlices(safe.ExcludedModels, []string{"x"}) {
		t.Fatalf("safe fields response = %#v", safe)
	}

	for _, proxyURL := range []string{"http://proxy-user:proxy-password@proxy.example.test:8080", "socks5h://proxy-user:proxy-password@proxy.example.test:1080"} {
		body, _ := json.Marshal(map[string]any{"name": "claude.json", "auth_index": "idx-1", "proxy_url": proxyURL})
		response, raw = doJSON(t, client, http.MethodPatch, base+"/fields", string(body))
		if response.StatusCode != http.StatusOK {
			t.Fatalf("proxy patch status = %d", response.StatusCode)
		}
		if safeFields["proxy_url"] != proxyURL {
			t.Fatal("CPA must retain the exact proxy authentication")
		}
		if strings.Contains(string(raw), "proxy-user") || strings.Contains(string(raw), "proxy-password") {
			t.Fatal("proxy auth escaped through patch readback")
		}
		response, raw = doJSON(t, client, http.MethodGet, base+"/safe-fields?name=claude.json&auth_index=idx-1", "")
		if response.StatusCode != http.StatusOK {
			t.Fatalf("proxy readback status = %d", response.StatusCode)
		}
		if strings.Contains(string(raw), "proxy-user") || strings.Contains(string(raw), "proxy-password") {
			t.Fatal("proxy auth escaped through safe fields")
		}
		if !strings.Contains(string(raw), "proxy.example.test") {
			t.Fatal("safe routing host must remain visible")
		}
		var masked managementAuthFileSafeFields
		if err := json.Unmarshal(raw, &masked); err != nil {
			t.Fatal(err)
		}
		masked.ProxyURL = strings.Replace(masked.ProxyURL, "proxy.example.test", "other.example.test", 1)
		body, _ = json.Marshal(map[string]any{"name": "claude.json", "proxy_url": masked.ProxyURL})
		response, _ = doJSON(t, client, http.MethodPatch, base+"/fields", string(body))
		if response.StatusCode != 400 || safeFields["proxy_url"] != proxyURL {
			t.Fatal("masked authentication must never be written back to CPA")
		}

		body, _ = json.Marshal(map[string]any{
			"name":      "claude.json",
			"proxy_url": "http://proxy-user:%5Bredacted%5D@other.example.test:8080",
		})
		response, _ = doJSON(t, client, http.MethodPatch, base+"/fields", string(body))
		if response.StatusCode != 400 || safeFields["proxy_url"] != proxyURL {
			t.Fatal("a percent-encoded masked password must never be written back to CPA")
		}

	}

	response, raw = doJSON(t, client, http.MethodPost, base+"?name=uploaded.json", `{"type":"gemini","token":"secret-token"}`)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("raw upload = %d body = %s", response.StatusCode, raw)
	}
	upload := recorder.last(t, http.MethodPost, "/v8/management/credentials")
	if !strings.Contains(upload.Query, "name=uploaded.json") {
		t.Fatalf("upload query = %q", upload.Query)
	}
	if !strings.Contains(upload.Body, "secret-token") {
		t.Fatalf("upload body was not forwarded verbatim: %q", upload.Body)
	}

	uploadBody := &bytes.Buffer{}
	form := multipart.NewWriter(uploadBody)
	part, err := form.CreateFormFile("file", "good.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write([]byte(`{"type":"claude"}`)); err != nil {
		t.Fatal(err)
	}
	part, err = form.CreateFormFile("file", "bad.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write([]byte(`["not an object"]`)); err != nil {
		t.Fatal(err)
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	multipartRequest, err := http.NewRequest(http.MethodPost, base, uploadBody)
	if err != nil {
		t.Fatal(err)
	}
	multipartRequest.Header.Set("Content-Type", form.FormDataContentType())
	multipartResponse, err := client.Do(multipartRequest)
	if err != nil {
		t.Fatal(err)
	}
	defer multipartResponse.Body.Close()
	multipartRaw, err := io.ReadAll(multipartResponse.Body)
	if err != nil {
		t.Fatal(err)
	}
	if multipartResponse.StatusCode != http.StatusMultiStatus {
		t.Fatalf("multipart upload status = %d body = %s", multipartResponse.StatusCode, multipartRaw)
	}
	var partial map[string]any
	if err := json.Unmarshal(multipartRaw, &partial); err != nil {
		t.Fatal(err)
	}
	if partial["uploaded"] != float64(1) {
		t.Fatalf("multipart result = %#v", partial)
	}
	if failed, ok := partial["failed"].([]any); !ok || len(failed) != 1 {
		t.Fatalf("multipart failures = %#v", partial["failed"])
	}

	response, raw = doJSON(t, client, http.MethodDelete, base, `{"name":"claude.json","names":["claude.json","second.json"]}`)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("delete = %d body = %s", response.StatusCode, raw)
	}
	var forwardedDelete struct {
		Names []string `json:"names"`
	}
	if err := json.Unmarshal([]byte(recorder.last(t, http.MethodDelete, "/v8/management/credentials").Body), &forwardedDelete); err != nil {
		t.Fatal(err)
	}
	if len(forwardedDelete.Names) != 2 || forwardedDelete.Names[0] != "claude.json" || forwardedDelete.Names[1] != "second.json" {
		t.Fatalf("forwarded delete names = %#v", forwardedDelete.Names)
	}

	downloadResponse, err := client.Get(base + "/download?name=claude.json")
	if err != nil {
		t.Fatal(err)
	}
	downloadRaw, err := io.ReadAll(downloadResponse.Body)
	downloadResponse.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if downloadResponse.StatusCode != http.StatusOK {
		t.Fatalf("download status = %d body = %s", downloadResponse.StatusCode, downloadRaw)
	}
	if downloadResponse.Header.Get("Content-Disposition") != `attachment; filename="claude.json"` {
		t.Fatalf("download disposition = %q", downloadResponse.Header.Get("Content-Disposition"))
	}
	if downloadResponse.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("download cache-control = %q", downloadResponse.Header.Get("Cache-Control"))
	}
	if !strings.Contains(string(downloadRaw), refreshToken) {
		t.Fatalf("download should return the raw auth file for the admin: %s", downloadRaw)
	}

	response, raw = doJSON(t, client, http.MethodGet, base+"/models?name=a-missing.json", "")
	if response.StatusCode != http.StatusOK {
		t.Fatalf("models = %d body = %s", response.StatusCode, raw)
	}
	if !strings.Contains(string(raw), "gemini-pro") || strings.Contains(string(raw), "skip me") {
		t.Fatalf("models projection = %s", raw)
	}
}

func TestManagementAuthFileFieldsPatchRequiresReadback(t *testing.T) {
	t.Parallel()
	handler := func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		if request.Method == http.MethodPatch && request.URL.Path == "/v8/management/credentials/fields" {
			_, _ = writer.Write([]byte(`{"status":"ok"}`))
			return
		}
		_, _ = writer.Write([]byte(`{"files":[{"id":"test.json","name":"test.json","auth_index":"idx-1","provider":"codex","priority":1,"weight":1}]}`))
	}
	client, baseURL, _ := startAuthFilesTestServer(t, "management-secret-value", handler)
	response, raw := doJSON(t, client, http.MethodPatch,
		baseURL+"/omc/api/v1/management/auth-files/fields",
		`{"name":"test.json","auth_index":"idx-1","priority":9}`)
	if response.StatusCode != http.StatusBadGateway {
		t.Fatalf("unverified patch status = %d body = %s", response.StatusCode, raw)
	}
	if !strings.Contains(string(raw), "priority") {
		t.Fatalf("unverified patch did not identify the field: %s", raw)
	}
	response, raw = doJSON(t, client, http.MethodPatch, baseURL+"/omc/api/v1/management/auth-files/fields",
		`{"name":"test.json","auth_index":"idx-1","headers":{"X-Route":"not-persisted"}}`)
	if response.StatusCode != http.StatusBadGateway || !strings.Contains(string(raw), "headers") || strings.Contains(string(raw), "not-persisted") {
		t.Fatalf("unverified header patch = %d %s", response.StatusCode, raw)
	}
	// The list reports both values as 1, but neither is present in the downloaded file.
	for _, field := range []string{"priority", "weight"} {
		body := fmt.Sprintf(`{"name":"test.json","auth_index":"idx-1","%s":1,"headers":{"X-Remove":""}}`, field)
		response, raw = doJSON(t, client, http.MethodPatch, baseURL+"/omc/api/v1/management/auth-files/fields", body)
		if response.StatusCode != http.StatusBadGateway || !strings.Contains(string(raw), field) {
			t.Errorf("missing saved %s = %d %s", field, response.StatusCode, raw)
		}
	}
}

func TestAuthFileSchedulingAndHeaderProjection(t *testing.T) {
	t.Parallel()
	fields, err := projectManagementAuthFileSafeFields("test.json", []byte(`{
		"priority":null,"weight":0,"headers":{"X-Route":"east","X-Unused":null,"Authorization":"private-value"}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	wire, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	if fields.Priority != nil || fields.Weight == nil || *fields.Weight != 0 {
		t.Errorf("expected unset priority and explicit zero weight, got %s", wire)
	}
	if !strings.Contains(string(wire), `"header_names":["Authorization","X-Route"]`) || strings.Contains(string(wire), "private-value") || strings.Contains(string(wire), "east") {
		t.Errorf("expected only header names in safe fields, got %s", wire)
	}
	for _, tc := range []struct {
		body string
		want string
	}{
		{`{"priority":null}`, ""},
		{`{"priority":0}`, "priority"},
		{`{"headers":{"X-Route":" east ","X-Removed":""}}`, ""},
		{`{"headers":{"X-Route":"west"}}`, "headers"},
		{`{"headers":{"X-Route":""}}`, "headers"},
		{`{"headers":null}`, "headers"},
	} {
		var raw map[string]json.RawMessage
		if err := json.Unmarshal([]byte(tc.body), &raw); err != nil {
			t.Fatal(err)
		}
		patch, err := normalizeManagementAuthFileFields(raw)
		if err != nil {
			t.Fatal(err)
		}
		if !managementAuthFileNeedsSafeReadback(patch) {
			t.Errorf("expected a saved file read for %s", tc.body)
		}
		if got := managementAuthFileFieldMismatch(patch, management.AuthFile{}, fields); got != tc.want {
			t.Errorf("mismatch for %s = %q, want %q", tc.body, got, tc.want)
		}
	}
}

func TestAuthFileProjectionPreservesUnrelatedFields(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		input    string
		priority *int
		weight   *int64
	}{
		{`{"prefix":"team","priority":""}`, nil, nil},
		{`{"prefix":"team","priority":1.0}`, new(1), nil},
		{`{"prefix":"team","priority":" 0 "}`, new(0), nil},
		{`{"prefix":"team","weight":""}`, nil, new(int64(1))},
		{`{"prefix":"team","weight":" 0 "}`, nil, new(int64(0))},
		{`{"prefix":"team","weight":"bad"}`, nil, nil},
		{`{"prefix":"team","weight":true}`, nil, nil},
		{`{"prefix":"team","headers":"unused"}`, nil, nil},
	} {
		fields, err := projectManagementAuthFileSafeFields("test.json", []byte(tc.input))
		if err != nil {
			t.Errorf("%s: %v", tc.input, err)
			continue
		}
		weightMatches := (fields.Weight == nil) == (tc.weight == nil) && (fields.Weight == nil || *fields.Weight == *tc.weight)
		if fields.Prefix != "team" || !equalOptionalInt(fields.Priority, tc.priority) || !weightMatches {
			t.Errorf("%s: unexpected prefix, priority, or weight", tc.input)
		}
	}
}

func TestManagementAuthFilesFacadeGuardrails(t *testing.T) {
	t.Parallel()
	client, baseURL, _ := startAuthFilesTestServer(t, "management-secret-value", func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(request.URL.Path, "/models") {
			writer.WriteHeader(http.StatusNotFound)
			_, _ = writer.Write([]byte(`{"error":"not found"}`))
			return
		}
		_, _ = writer.Write([]byte(`{"files":[]}`))
	})
	base := baseURL + "/omc/api/v1/management/auth-files"

	for _, probe := range []struct {
		method, url, body string
		want              int
	}{
		{http.MethodGet, base + "/models?name=..%2Fescape.json", "", http.StatusBadRequest},
		{http.MethodGet, base + "/models?name=a%5Cb.json", "", http.StatusBadRequest},
		{http.MethodPost, base + "?name=notes.txt", `{"a":1}`, http.StatusBadRequest},
		{http.MethodPost, base + "?name=valid.json", `[1,2]`, http.StatusBadRequest},
		{http.MethodPost, base + "?name=valid.json", `null`, http.StatusBadRequest},
		{http.MethodPatch, base + "/fields", `{"name":"a.json","api_key":"nope"}`, http.StatusBadRequest},
		{http.MethodPatch, base + "/fields", `{"name":"a.json","priority":"fast"}`, http.StatusBadRequest},
		{http.MethodPatch, base + "/fields", `{"name":"a.json","headers":{"Invalid Name":"value"}}`, http.StatusBadRequest},
		{http.MethodPatch, base + "/fields", `{"name":"a.json","headers":{"X-Route":"a\r\nb"}}`, http.StatusBadRequest},
		{http.MethodPatch, base + "/fields", `{"name":"a.json","note":123}`, http.StatusBadRequest},
		{http.MethodPatch, base + "/fields", `{"name":"a.json"}`, http.StatusBadRequest},
		{http.MethodPatch, base + "/status", `{"name":"a.json"}`, http.StatusBadRequest},
		{http.MethodPatch, base + "/status", `{"name":"..","disabled":true}`, http.StatusBadRequest},
		{http.MethodDelete, base, `{"names":[]}`, http.StatusBadRequest},
		{http.MethodGet, base + "/download?name=notes.txt", "", http.StatusBadRequest},
	} {
		response, raw := doJSON(t, client, probe.method, probe.url, probe.body)
		if response.StatusCode != probe.want {
			t.Fatalf("%s %s status = %d want %d body = %s", probe.method, probe.url, response.StatusCode, probe.want, raw)
		}
	}

	// A missing CPA capability must not be reported as an empty list.
	response, raw := doJSON(t, client, http.MethodGet, base+"/models?name=a.json", "")
	if response.StatusCode != http.StatusNotImplemented {
		t.Fatalf("capability status = %d body = %s", response.StatusCode, raw)
	}
	var failure map[string]string
	if err := json.Unmarshal(raw, &failure); err != nil {
		t.Fatal(err)
	}
	if failure["code"] != "capability_missing" {
		t.Fatalf("capability failure = %#v", failure)
	}

	// An unconfigured instance must be reported explicitly rather than empty.
	db, err := repository.Open(context.Background(), authFilesMemoryDSN("auth_files_facade"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	cipher, err := crypto.New("01234567890123456789012345678901")
	if err != nil {
		t.Fatal(err)
	}
	authManager, err := auth.New("management-secret-value", "/omc", "")
	if err != nil {
		t.Fatal(err)
	}
	emptyHandler := NewHandler(config.Config{BasePath: "/omc", Version: "test", RequestTimeout: time.Second}, repository.New(db), cipher, nil, authManager)
	emptyServer := httptest.NewServer(emptyHandler.Router())
	defer emptyServer.Close()
	emptyClient := signedInClient(t, emptyServer.URL+"/omc/api/auth/login", "management-secret-value")
	unconfigured, raw := doJSON(t, emptyClient, http.MethodGet, emptyServer.URL+"/omc/api/v1/management/auth-files", "")
	if unconfigured.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("unconfigured status = %d body = %s", unconfigured.StatusCode, raw)
	}

	unauthenticated, err := http.Get(emptyServer.URL + "/omc/api/v1/management/auth-files")
	if err != nil {
		t.Fatal(err)
	}
	unauthenticated.Body.Close()
	if unauthenticated.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", unauthenticated.StatusCode)
	}
}

func TestManagementAuthFileListProjectionSurvivesUnexpectedTimeFormats(t *testing.T) {
	t.Parallel()
	client, baseURL, _ := startAuthFilesTestServer(t, "management-secret-value", func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"files":[
			{"name":"string-time.json","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-02T00:00:00Z","last_refresh":"2026-01-03T00:00:00Z"},
			{"name":"number-time.json","created_at":1767225600,"updated_at":1767225600.5,"last_refresh":null},
			{"name":"alias-time.json","last_refresh":"2026-01-02T00:00:00Z","lastRefresh":1767571200},
			{"name":"invalid-time.json","last_refresh":"OPAQUE-SECRET","lastRefreshedAt":"0001-01-01T00:00:00Z"},
			{"name":"absent-time.json"}
		]}`))
	})
	response, raw := doJSON(t, client, http.MethodGet, baseURL+"/omc/api/v1/management/auth-files", "")
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body = %s", response.StatusCode, raw)
	}
	if strings.Contains(string(raw), "OPAQUE-SECRET") {
		t.Fatalf("invalid last_refresh leaked raw text: %s", raw)
	}
	var listed managementAuthFilesResponse
	if err := json.Unmarshal(raw, &listed); err != nil {
		t.Fatal(err)
	}
	if listed.Total != 5 {
		t.Fatalf("files = %#v", listed.Files)
	}
	byName := make(map[string]managementAuthFileResponse, len(listed.Files))
	for _, item := range listed.Files {
		byName[item.Name] = item
	}
	if byName["string-time.json"].LastRefresh != "2026-01-03T00:00:00Z" {
		t.Fatalf("string-time last_refresh = %q", byName["string-time.json"].LastRefresh)
	}
	if byName["alias-time.json"].LastRefresh != "2026-01-05T00:00:00Z" {
		t.Fatalf("alias-time last_refresh = %q, want newest alias", byName["alias-time.json"].LastRefresh)
	}
	for _, emptyName := range []string{"number-time.json", "invalid-time.json", "absent-time.json"} {
		if got := byName[emptyName].LastRefresh; got != "" {
			t.Fatalf("%s last_refresh = %q, want empty", emptyName, got)
		}
	}
	if listed.Files[0].Name != "absent-time.json" || listed.Files[4].Name != "string-time.json" {
		t.Fatalf("unexpected ordering: %#v", listed.Files)
	}
}

func TestManagementAuthFilesPartialDeletion(t *testing.T) {
	t.Parallel()
	handler := func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		if request.URL.Path == "/v8/management/credentials" && request.Method == http.MethodDelete {
			writer.WriteHeader(http.StatusOK)
			_, _ = writer.Write([]byte(`{"deleted":1,"files":["ok.json"],"failed":[{"name":"missing.json","error":"file not found with secret_key=TOP_SECRET_123","upstream_secret":"LEAK_ME"}]}`))
			return
		}
		writer.WriteHeader(http.StatusOK)
		_, _ = writer.Write([]byte(`{"status":"success"}`))
	}
	client, baseURL, _ := startAuthFilesTestServer(t, "management-secret-value", handler)
	base := baseURL + "/omc/api/v1/management/auth-files"

	response, raw := doJSON(t, client, http.MethodDelete, base, `{"names":["ok.json","missing.json"]}`)
	if response.StatusCode != http.StatusMultiStatus {
		t.Fatalf("expected status 207, got %d: %s", response.StatusCode, raw)
	}
	var res struct {
		Status  string   `json:"status"`
		Deleted int      `json:"deleted"`
		Files   []string `json:"files"`
		Failed  []struct {
			Name  string `json:"name"`
			Error string `json:"error"`
		} `json:"failed"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatal(err)
	}
	if res.Status != "partial" {
		t.Fatalf("expected status partial, got %v", res.Status)
	}
	if res.Deleted != 1 {
		t.Fatalf("expected deleted 1, got %v", res.Deleted)
	}
	if len(res.Files) != 1 || res.Files[0] != "ok.json" {
		t.Fatalf("expected files to contain only confirmed deleted ['ok.json'], got %#v", res.Files)
	}
	if len(res.Failed) != 1 || res.Failed[0].Name != "missing.json" {
		t.Fatalf("expected 1 failure for missing.json, got %#v", res.Failed)
	}
	if res.Failed[0].Error != "file not found" {
		t.Fatalf("expected sanitized error 'file not found', got %q", res.Failed[0].Error)
	}
	if strings.Contains(string(raw), "TOP_SECRET_123") || strings.Contains(string(raw), "LEAK_ME") {
		t.Fatalf("expected deletion response to sanitize arbitrary upstream fields and error secrets, leaked: %s", raw)
	}
}

func TestManagementAuthFilesAllFailureDeletion(t *testing.T) {
	t.Parallel()
	handler := func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		if request.URL.Path == "/v8/management/credentials" && request.Method == http.MethodDelete {
			writer.WriteHeader(http.StatusOK)
			_, _ = writer.Write([]byte(`{"deleted":0,"files":[],"failed":[{"name":"fail1.json","error":"permission denied"},{"name":"fail2.json","error":"permission denied"}]}`))
			return
		}
		writer.WriteHeader(http.StatusOK)
		_, _ = writer.Write([]byte(`{"status":"success"}`))
	}
	client, baseURL, _ := startAuthFilesTestServer(t, "management-secret-value", handler)
	base := baseURL + "/omc/api/v1/management/auth-files"

	response, raw := doJSON(t, client, http.MethodDelete, base, `{"names":["fail1.json","fail2.json"]}`)
	if response.StatusCode != http.StatusMultiStatus {
		t.Fatalf("expected status 207, got %d: %s", response.StatusCode, raw)
	}
	var res struct {
		Status  string   `json:"status"`
		Deleted int      `json:"deleted"`
		Files   []string `json:"files"`
		Failed  []struct {
			Name  string `json:"name"`
			Error string `json:"error"`
		} `json:"failed"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatal(err)
	}
	if res.Status != "failure" {
		t.Fatalf("expected status failure, got %v", res.Status)
	}
	if res.Deleted != 0 {
		t.Fatalf("expected deleted 0, got %v", res.Deleted)
	}
	if len(res.Files) != 0 {
		t.Fatalf("expected files to be empty on all failure, got %#v", res.Files)
	}
	if len(res.Failed) != 2 {
		t.Fatalf("expected 2 failures, got %#v", res.Failed)
	}
}

func TestManagementAuthFilesEmptyOrContradictoryResponse(t *testing.T) {
	t.Parallel()
	// Empty response {} must not imply success
	handler := func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		if request.URL.Path == "/v8/management/credentials" && request.Method == http.MethodDelete {
			writer.WriteHeader(http.StatusOK)
			_, _ = writer.Write([]byte(`{}`))
			return
		}
		writer.WriteHeader(http.StatusOK)
		_, _ = writer.Write([]byte(`{"status":"success"}`))
	}
	client, baseURL, _ := startAuthFilesTestServer(t, "management-secret-value", handler)
	base := baseURL + "/omc/api/v1/management/auth-files"

	response, raw := doJSON(t, client, http.MethodDelete, base, `{"names":["unconfirmed.json"]}`)
	if response.StatusCode != http.StatusMultiStatus {
		t.Fatalf("expected status 207 for unconfirmed, got %d: %s", response.StatusCode, raw)
	}
	var res struct {
		Status  string `json:"status"`
		Deleted int    `json:"deleted"`
		Failed  []struct {
			Name  string `json:"name"`
			Error string `json:"error"`
		} `json:"failed"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatal(err)
	}
	if res.Status != "failure" || res.Deleted != 0 || len(res.Failed) != 1 {
		t.Fatalf("expected failure for unconfirmed deletion, got %#v", res)
	}
	if res.Failed[0].Error != "deletion unconfirmed by upstream" {
		t.Fatalf("expected 'deletion unconfirmed by upstream', got %q", res.Failed[0].Error)
	}
}

func TestNormalizeDeleteResponseTableDriven(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name              string
		requested         []string
		cpaResp           map[string]any
		expectedStatus    string
		expectedDeleted   []string
		expectedFailCount int
	}{
		{
			name:              "single file documented ok",
			requested:         []string{"test.json"},
			cpaResp:           map[string]any{"status": "ok"},
			expectedStatus:    "ok",
			expectedDeleted:   []string{"test.json"},
			expectedFailCount: 0,
		},
		{
			name:              "contradictory status ok with deleted 0",
			requested:         []string{"test.json"},
			cpaResp:           map[string]any{"status": "ok", "deleted": 0},
			expectedStatus:    "failure",
			expectedDeleted:   []string{},
			expectedFailCount: 1,
		},
		{
			name:              "malformed files and failed",
			requested:         []string{"test.json"},
			cpaResp:           map[string]any{"files": "not-an-array", "failed": 123},
			expectedStatus:    "failure",
			expectedDeleted:   []string{},
			expectedFailCount: 1,
		},
		{
			name:              "batch count-only response without files",
			requested:         []string{"a.json", "b.json"},
			cpaResp:           map[string]any{"deleted": 2},
			expectedStatus:    "failure",
			expectedDeleted:   []string{},
			expectedFailCount: 2,
		},
		{
			name:              "case distinct names",
			requested:         []string{"File.json", "file.json"},
			cpaResp:           map[string]any{"files": []any{"File.json"}},
			expectedStatus:    "partial",
			expectedDeleted:   []string{"File.json"},
			expectedFailCount: 1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			deleted, failures, status := normalizeDeleteResponse(tc.requested, tc.cpaResp)
			if status != tc.expectedStatus {
				t.Fatalf("expected status %s, got %s", tc.expectedStatus, status)
			}
			if len(deleted) != len(tc.expectedDeleted) {
				t.Fatalf("expected deleted %#v, got %#v", tc.expectedDeleted, deleted)
			}
			if len(failures) != tc.expectedFailCount {
				t.Fatalf("expected %d failures, got %d (%#v)", tc.expectedFailCount, len(failures), failures)
			}
		})
	}
}

func TestAuthFileProjectionTruncatesDeterministically(t *testing.T) {
	t.Parallel()
	signals := make(map[string]any, 70)
	for index := 0; index < 70; index++ {
		signals[fmt.Sprintf("signal-%02d", index)] = index
	}
	for raw, want := range map[string]string{" Harbor-CN ": "harbor-cn", "harbor-intl": "harbor-intl", "harbor cn": "", "../harbor": "", "": ""} {
		if got := projectOAuthEntryIdentifier(raw); got != want {
			t.Fatalf("projectOAuthEntryIdentifier(%q) = %q, want %q", raw, got, want)
		}
	}

	quota := projectQuota(map[string]any{"signals": signals})
	if quota == nil || len(quota.Signals) != 64 {
		t.Fatalf("signals = %#v, want 64 entries", quota)
	}
	if _, ok := quota.Signals["signal-63"]; !ok {
		t.Fatalf("deterministic cap lost signal-63: %#v", quota.Signals)
	}
	if _, ok := quota.Signals["signal-64"]; ok {
		t.Fatalf("deterministic cap kept signal-64: %#v", quota.Signals)
	}

	modelQuotas := make(map[string]map[string]any, 500)
	for index := 0; index < 500; index++ {
		modelQuotas[fmt.Sprintf("model-%03d", index)] = map[string]any{"signals": map[string]any{"state": "ok"}}
	}
	projected := projectModelQuotas(modelQuotas)
	if len(projected) != managementOverviewBucketCount*managementOverviewBucketCount {
		t.Fatalf("model quotas len = %d, want %d", len(projected), managementOverviewBucketCount*managementOverviewBucketCount)
	}
	if _, ok := projected["model-000"]; !ok {
		t.Fatalf("deterministic cap lost model-000: %#v", projected)
	}
	if _, ok := projected["model-399"]; !ok {
		t.Fatalf("deterministic cap lost model-399: %#v", projected)
	}
	if _, ok := projected["model-400"]; ok {
		t.Fatalf("deterministic cap kept model-400: %#v", projected)
	}
}

// The projection caps signals at 64 and model quotas at 20x20. Those caps decide
// what the console can display, so they are asserted here on the serialized
// response: a unit test of the projection helpers cannot see a handler that stops
// calling them, or a DTO tag that drops the bounded map.
func TestManagementAuthFilesEndpointBoundsQuotaProjection(t *testing.T) {
	t.Parallel()
	signals := make(map[string]any, 70)
	for index := 0; index < 70; index++ {
		signals[fmt.Sprintf("signal-%02d", index)] = fmt.Sprintf("value-%02d", index)
	}
	modelQuotas := make(map[string]map[string]any, 500)
	for index := 0; index < 500; index++ {
		modelQuotas[fmt.Sprintf("model-%03d", index)] = map[string]any{
			"signals": map[string]any{"state": "ok"},
		}
	}
	quotaJSON, _ := json.Marshal(map[string]any{"observed_at": "2026-01-01T00:00:00Z", "signals": signals})
	modelQuotasJSON, _ := json.Marshal(modelQuotas)

	filesFixture := `{"files":[{"name":"capped.json","auth_index":"idx-cap","type":"claude","provider":"claude",` +
		`"quota":` + string(quotaJSON) + `,"model_quotas":` + string(modelQuotasJSON) + `}]}`

	client, baseURL, _ := startDashboardTestServer(t, func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/v8/management/credentials" {
			writer.WriteHeader(http.StatusNotFound)
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(filesFixture))
	})
	response, raw := doJSON(t, client, http.MethodGet, baseURL+"/omc/api/v1/management/auth-files", "")
	if response.StatusCode != http.StatusOK {
		t.Fatalf("list status = %d body = %s", response.StatusCode, raw)
	}

	var listed managementAuthFilesResponse
	if err := json.Unmarshal(raw, &listed); err != nil {
		t.Fatalf("decode list response: %v", err)
	}
	if len(listed.Files) != 1 {
		t.Fatalf("files = %d, want 1", len(listed.Files))
	}
	file := listed.Files[0]
	if file.Quota == nil {
		t.Fatalf("quota missing from the response: %s", raw)
	}
	if len(file.Quota.Signals) != 64 {
		t.Fatalf("signals = %d, want the 64-entry cap", len(file.Quota.Signals))
	}
	for _, key := range []string{"signal-63"} {
		if _, ok := file.Quota.Signals[key]; !ok {
			t.Fatalf("bounded signals lost %q", key)
		}
	}
	for _, key := range []string{"signal-64", "signal-69"} {
		if _, ok := file.Quota.Signals[key]; ok {
			t.Fatalf("bounded signals kept %q beyond the cap", key)
		}
	}
	if len(file.ModelQuotas) != managementOverviewBucketCount*managementOverviewBucketCount {
		t.Fatalf("model quotas = %d, want %d", len(file.ModelQuotas), managementOverviewBucketCount*managementOverviewBucketCount)
	}
	if _, ok := file.ModelQuotas["model-399"]; !ok {
		t.Fatalf("bounded model quotas lost model-399")
	}
	if _, ok := file.ModelQuotas["model-400"]; ok {
		t.Fatalf("bounded model quotas kept model-400 beyond the cap")
	}
}

func TestManagementAuthFilesProjectsOnlyKnownClaudePlanMetadata(t *testing.T) {
	t.Parallel()
	filesFixture := fmt.Sprintf(`{"files":[
		{"name":"live.json","provider":"claude","organization_type":" CLAUDE_TEAM ","rate_limit_tier":"default_claude_max_5x","subscription_status":"active"},
		{"name":"disk.json","type":"claude","rate_limit_tier":"default_claude_pro"},
		{"name":"unsafe.json","provider":"claude","organization_type":%q,"rate_limit_tier":"default_claude_max_5x_opaque_value"},
		{"name":"other.json","provider":"gemini","organization_type":"claude_max","rate_limit_tier":"default_claude_max_20x"},
		{"name":"legacy.json","provider":"claude"},
		{"name":"malformed.json","provider":"claude","organization_type":{},"rate_limit_tier":42}
	]}`, strings.Repeat("x", managementAuthFileFieldLimit+1))
	client, baseURL, _ := startDashboardTestServer(t, func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/v8/management/credentials" {
			writer.WriteHeader(http.StatusNotFound)
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(filesFixture))
	})
	response, raw := doJSON(t, client, http.MethodGet, baseURL+"/omc/api/v1/management/auth-files", "")
	if response.StatusCode != http.StatusOK {
		t.Fatalf("list status = %d body = %s", response.StatusCode, raw)
	}
	var listed struct {
		Files []map[string]json.RawMessage `json:"files"`
	}
	if err := json.Unmarshal(raw, &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Files) != 6 {
		t.Fatalf("got %d projected files, want 6", len(listed.Files))
	}
	for _, item := range listed.Files {
		var wantOrg, wantTier string
		switch string(item["name"]) {
		case `"live.json"`:
			wantOrg, wantTier = `"claude_team"`, `"default_claude_max_5x"`
		case `"disk.json"`:
			wantTier = `"default_claude_pro"`
		}
		if string(item["organization_type"]) != wantOrg || string(item["rate_limit_tier"]) != wantTier || item["subscription_status"] != nil {
			t.Fatalf("unexpected plan projection for %s: organization_type=%s rate_limit_tier=%s subscription_status=%s", item["name"], item["organization_type"], item["rate_limit_tier"], item["subscription_status"])
		}
	}
}

func TestManagementAuthFilesProjectsAndValidatesTOSAppealLinks(t *testing.T) {
	t.Parallel()
	longLabel := strings.Repeat("a", managementAuthFileFieldLimit+64)
	longURL := "https://support.google.com/accounts/contact/suspended?" + strings.Repeat("x", managementAuthFileFieldLimit)
	filesFixture := fmt.Sprintf(`{"files":[
		{"name":"ag-valid.json","provider":"antigravity","disabled":true,"status":"disabled","status_message":"tos_violation","tos_appeal_url":"  HTTPS://support.google.com/accounts/contact/suspended?hl=en&case=123  ","tos_appeal_url_text":"  Submit an appeal  "},
		{"name":"ag-secret-query.json","provider":"antigravity","disabled":true,"status_message":"tos_violation","tos_appeal_url":"https://support.google.com/accounts/contact/suspended?access_token=TOP_SECRET_TOKEN&access_tokens=PLURAL_SECRET_TOKEN&hl=en&ref=sk-0000000000#token=FRAG_SECRET","tos_appeal_url_text":"Submit an appeal"},
		{"name":"ag-long-label.json","provider":"antigravity","disabled":true,"status_message":"tos_violation","tos_appeal_url":"http://appeal.example.test/review","tos_appeal_url_text":%q},
		{"name":"ag-js.json","provider":"antigravity","disabled":true,"status_message":"tos_violation","tos_appeal_url":"javascript:alert(1)","tos_appeal_url_text":"Should drop"},
		{"name":"ag-data.json","provider":"antigravity","disabled":true,"status_message":"tos_violation","tos_appeal_url":"data:text/html,hi","tos_appeal_url_text":"Should drop"},
		{"name":"ag-relative.json","provider":"antigravity","disabled":true,"status_message":"tos_violation","tos_appeal_url":"/appeal","tos_appeal_url_text":"Should drop"},
		{"name":"ag-userinfo.json","provider":"antigravity","disabled":true,"status_message":"tos_violation","tos_appeal_url":"https://user:secret@support.google.com/appeal","tos_appeal_url_text":"Should drop"},
		{"name":"ag-long-url.json","provider":"antigravity","disabled":true,"status_message":"tos_violation","tos_appeal_url":%q,"tos_appeal_url_text":"Should drop"}
	]}`, longLabel, longURL)

	client, baseURL, _ := startAuthFilesTestServer(t, "management-secret-value", func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/v8/management/credentials" {
			writer.WriteHeader(http.StatusNotFound)
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(filesFixture))
	})
	response, raw := doJSON(t, client, http.MethodGet, baseURL+"/omc/api/v1/management/auth-files", "")
	if response.StatusCode != http.StatusOK {
		t.Fatalf("list status = %d body = %s", response.StatusCode, raw)
	}
	var listed managementAuthFilesResponse
	if err := json.Unmarshal(raw, &listed); err != nil {
		t.Fatalf("decode list response: %v", err)
	}
	byName := make(map[string]managementAuthFileResponse, len(listed.Files))
	for _, item := range listed.Files {
		byName[item.Name] = item
	}

	valid := byName["ag-valid.json"]
	if valid.TOSAppealURL != "https://support.google.com/accounts/contact/suspended?case=123&hl=en" {
		t.Fatalf("valid appeal url = %q", valid.TOSAppealURL)
	}
	if valid.TOSAppealURLText != "Submit an appeal" {
		t.Fatalf("valid appeal text = %q", valid.TOSAppealURLText)
	}

	stripped := byName["ag-secret-query.json"]
	if stripped.TOSAppealURL != "https://support.google.com/accounts/contact/suspended?hl=en" {
		t.Fatalf("secret query appeal url = %q", stripped.TOSAppealURL)
	}
	for _, secret := range []string{"TOP_SECRET_TOKEN", "PLURAL_SECRET_TOKEN", "sk-0000000000", "FRAG_SECRET"} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("appeal url leaked secret %q: %s", secret, raw)
		}
	}

	bounded := byName["ag-long-label.json"]
	if bounded.TOSAppealURL != "http://appeal.example.test/review" {
		t.Fatalf("http appeal url = %q", bounded.TOSAppealURL)
	}
	if len([]rune(bounded.TOSAppealURLText)) != managementAuthFileFieldLimit {
		t.Fatalf("appeal text rune len = %d, want %d", len([]rune(bounded.TOSAppealURLText)), managementAuthFileFieldLimit)
	}

	for _, name := range []string{"ag-js.json", "ag-data.json", "ag-relative.json", "ag-userinfo.json", "ag-long-url.json"} {
		item := byName[name]
		if item.TOSAppealURL != "" || item.TOSAppealURLText != "" {
			t.Fatalf("%s should drop unsafe/oversized appeal fields, got url=%q text=%q", name, item.TOSAppealURL, item.TOSAppealURLText)
		}
	}
}
