package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/auth"
	"github.com/oh-my-cpa/oh-my-cpa/internal/config"
	appcrypto "github.com/oh-my-cpa/oh-my-cpa/internal/crypto"
	"github.com/oh-my-cpa/oh-my-cpa/internal/domain"
	"github.com/oh-my-cpa/oh-my-cpa/internal/ranking"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
	"github.com/oh-my-cpa/oh-my-cpa/internal/usage"
)

var testRankingWebP = []byte{'R', 'I', 'F', 'F', 0x16, 0x00, 0x00, 0x00, 'W', 'E', 'B', 'P', 'V', 'P', '8', ' ', 0x0a, 0x00, 0x00, 0x00, 0x30, 0x01, 0x00, 0x9d, 0x01, 0x2a, 0x01, 0x00, 0x01, 0x00}

func startRankingAPITestServer(t *testing.T, serverID string) (*http.Client, string, *repository.Repository, *httptest.Server, *string) {
	t.Helper()
	ctx := context.Background()
	db, err := repository.Open(ctx, filepath.Join(t.TempDir(), "ranking-api.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	repo := repository.New(db)
	cipher, err := appcrypto.New("01234567890123456789012345678901")
	if err != nil {
		t.Fatal(err)
	}
	ct, nonce, err := cipher.Encrypt([]byte("cpa-management-key"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := repo.UpsertInstance(ctx, domain.CPAInstance{
		ID:                      "default",
		Name:                    "Default",
		BaseURL:                 "http://127.0.0.1:8317",
		ManagementKeyCiphertext: ct,
		ManagementKeyNonce:      nonce,
		CreatedAt:               now,
		UpdatedAt:               now,
	}); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var capturedSecret string
	completeReady := false
	fakeRanking := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if authHdr := r.Header.Get("Authorization"); strings.HasPrefix(authHdr, "Bearer ") {
			capturedSecret = strings.TrimPrefix(authHdr, "Bearer ")
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/clients/register/start":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{
				"request_id":    "req-api-1",
				"authorize_url": "http://" + r.Host + "/auth/github/authorize?request_id=req-api-1",
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/clients/register/complete":
			if !completeReady {
				completeReady = true
				w.Header().Set("Retry-After", "2")
				w.WriteHeader(http.StatusAccepted)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]string{
				"client_id":    "77",
				"display_name": "Console Pilot",
				"avatar_id":    "3",
				"avatar_url":   "https://avatars.githubusercontent.com/u/9919?v=4",
			})
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/v1/clients/report/"):
			var payload struct {
				Revision string `json:"revision"`
			}
			_ = json.NewDecoder(r.Body).Decode(&payload)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"revision": payload.Revision})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/clients/withdraw":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/leaderboards/"):
			parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/v1/leaderboards/"), "/")
			end := now.AddDate(0, 0, 1).Format("2006-01-02")
			cacheRate := "60.00"
			ttft := "190.00"
			lat := "1100.00"
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(ranking.LeaderboardResponse{
				Board:       parts[0],
				Period:      parts[1],
				Start:       now.Format("2006-01-02"),
				End:         &end,
				GeneratedAt: now.Format(time.RFC3339),
				Entries: []ranking.LeaderboardEntry{
					{
						Rank:        1,
						ClientID:    "77",
						DisplayName: "Console Pilot",
						AvatarID:    "3",
						Metric:      "91.25",
						Details: &ranking.OverallDetails{
							TotalTokens:   "50000",
							RequestCount:  "12",
							SuccessRate:   "100.00",
							CacheReadRate: &cacheRate,
							TTFTMeanMS:    &ttft,
							LatencyMeanMS: &lat,
						},
					},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/avatars/catalog.json":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"default_avatar_id": 1,
				"avatars": []map[string]any{
					{"avatar_id": 1, "path": "images/001.webp"},
					{"avatar_id": 3, "path": "images/003.webp"},
				},
			})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/avatars/images/"):
			w.Header().Set("Content-Type", "image/webp")
			w.Header().Set("ETag", `"av-etag"`)
			_, _ = w.Write(testRankingWebP)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(fakeRanking.Close)

	authManager, err := auth.New("management-secret", "/omc", "")
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(config.Config{BasePath: "/omc", Version: "test"}, repo, cipher, nil, authManager)
	rankingSvc, err := ranking.NewService(ranking.Options{
		Repo:       repo,
		Cipher:     cipher,
		ServiceURL: fakeRanking.URL,
		ResolveServerID: func(context.Context) (string, error) {
			return serverID, nil
		},
		IsIngestActive: func() bool { return true },
	})
	if err != nil {
		t.Fatal(err)
	}
	handler.SetRanking(rankingSvc)

	srv := httptest.NewServer(handler.Router())
	t.Cleanup(srv.Close)

	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}
	resp, body := doJSON(t, client, http.MethodPost, srv.URL+"/omc/api/auth/login", `{"password":"management-secret"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login failed: %d %s", resp.StatusCode, body)
	}
	return client, srv.URL, repo, fakeRanking, &capturedSecret
}

func TestManagementRankingFullHTTPFlowAndSecretRedaction(t *testing.T) {
	const cpaServerID = "550e8400-e29b-41d4-a716-446655440000"
	client, baseURL, repo, fakeRanking, capturedSecret := startRankingAPITestServer(t, cpaServerID)

	// Seed one usage event for UTC today.
	now := time.Now().UTC()
	ttft := int64(210)
	if _, err := repo.InsertUsageEvents(context.Background(), []usage.Event{{
		InstanceID:   "default",
		EventKey:     "rank-api-ev-1",
		APIGroupKey:  "k-1",
		Provider:     "openai",
		Model:        "gpt-5",
		RequestID:    "rank-api-ev-1",
		TimestampMS:  now.UnixMilli(),
		Generate:     true,
		LatencyMS:    1100,
		TTFTMS:       &ttft,
		InputTokens:  600,
		OutputTokens: 400,
		TotalTokens:  1000,
	}}); err != nil {
		t.Fatal(err)
	}

	// 1. Default status is opt-out not_joined and shows live CPA server_id.
	resp, body := doJSON(t, client, http.MethodGet, baseURL+"/omc/api/v1/management/ranking/status", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status GET = %d %s", resp.StatusCode, body)
	}
	var st RankingStatusDTO
	if err := json.Unmarshal(body, &st); err != nil {
		t.Fatal(err)
	}
	if st.ParticipationState != repository.RankingStateNotJoined || st.ReportingEnabled || st.CPAServerID != cpaServerID || st.ServiceURL != fakeRanking.URL {
		t.Fatalf("unexpected initial status: %+v", st)
	}

	// 2. Preview exposes today's anonymized aggregate without opting in.
	resp, body = doJSON(t, client, http.MethodGet, baseURL+"/omc/api/v1/management/ranking/preview?day=today", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("preview GET = %d %s", resp.StatusCode, body)
	}
	var preview RankingPreviewResponseDTO
	if err := json.Unmarshal(body, &preview); err != nil || preview.TotalRequests != 1 || preview.TotalTokens != 1000 || len(preview.Items) != 1 ||
		preview.ReportingClient != ranking.ReportingClient {
		t.Fatalf("unexpected preview: %+v err=%v", preview, err)
	}

	// Neither mutation can override the startup endpoint, even before joining.
	for _, route := range []struct{ method, path string }{
		{http.MethodPut, "settings"}, {http.MethodPost, "reset"},
	} {
		resp, body = doJSON(t, client, route.method, baseURL+"/omc/api/v1/management/ranking/"+route.path, `{"service_url":"https://other.example"}`)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("%s %s = %d %s, want 400 for service_url", route.method, route.path, resp.StatusCode, body)
		}
	}

	// 4. Register start -> complete (pending -> created).
	resp, body = doJSON(t, client, http.MethodPost, baseURL+"/omc/api/v1/management/ranking/register/start", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("register start = %d %s", resp.StatusCode, body)
	}
	if *capturedSecret == "" {
		t.Fatal("register start sent no writer credential to the ranking service")
	}
	if strings.Contains(string(body), *capturedSecret) {
		t.Fatal("register start response exposed writer secret")
	}

	resp, body = doJSON(t, client, http.MethodPost, baseURL+"/omc/api/v1/management/ranking/register/complete", `{}`)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"outcome":"pending"`) {
		t.Fatalf("first complete = %d %s, want pending", resp.StatusCode, body)
	}
	resp, body = doJSON(t, client, http.MethodPost, baseURL+"/omc/api/v1/management/ranking/register/complete", `{}`)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"outcome":"completed"`) ||
		!strings.Contains(string(body), `"avatar_url":"https://avatars.githubusercontent.com/u/9919?v=4"`) {
		t.Fatalf("second complete = %d %s, want completed with the GitHub avatar", resp.StatusCode, body)
	}
	if strings.Contains(string(body), *capturedSecret) {
		t.Fatal("register complete response exposed writer secret")
	}

	// 5. Leaderboard annotates my_entry, and the avatar proxies refuse what they cannot name.
	resp, body = doJSON(t, client, http.MethodGet, baseURL+"/omc/api/v1/management/ranking/leaderboard?board=overall&period=today", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("leaderboard GET = %d %s", resp.StatusCode, body)
	}
	var lb RankingLeaderboardResponseDTO
	// A seat whose panels named none still lists them, as an empty array the console can map over.
	if err := json.Unmarshal(body, &lb); err != nil || lb.MyEntry == nil || lb.MyEntry.ClientID != "77" || lb.MyEntry.Rank != 1 ||
		!strings.Contains(string(body), `"reporting_clients":[]`) {
		t.Fatalf("unexpected leaderboard DTO: %+v err=%v", lb, err)
	}

	resp, body = doJSON(t, client, http.MethodGet, baseURL+"/omc/api/v1/management/ranking/avatars/github/0?v=4", "")
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("GitHub avatar with a malformed user id = %d %s, want 400", resp.StatusCode, body)
	}
	imgResp, err := client.Get(baseURL + "/omc/api/v1/management/ranking/avatars/3")
	if err != nil {
		t.Fatal(err)
	}
	imgBytes, _ := io.ReadAll(imgResp.Body)
	imgResp.Body.Close()
	if imgResp.StatusCode != http.StatusOK || imgResp.Header.Get("Content-Type") != "image/webp" || len(imgBytes) != len(testRankingWebP) {
		t.Fatalf("avatar image = %d ct=%q len=%d", imgResp.StatusCode, imgResp.Header.Get("Content-Type"), len(imgBytes))
	}

	// 6. Sync uploads today's snapshot.
	resp, body = doJSON(t, client, http.MethodPost, baseURL+"/omc/api/v1/management/ranking/sync", `{}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("sync POST = %d %s", resp.StatusCode, body)
	}
	var syncRes RankingSyncResponseDTO
	if err := json.Unmarshal(body, &syncRes); err != nil || len(syncRes.SyncedDays) != 1 || syncRes.Status.Today.CommittedRevision != 1 {
		t.Fatalf("unexpected sync result: %+v err=%v", syncRes, err)
	}

	// 7. Pause -> Withdraw -> Reset.
	resp, _ = doJSON(t, client, http.MethodPut, baseURL+"/omc/api/v1/management/ranking/settings", `{"reporting_enabled":false}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("pause PUT = %d", resp.StatusCode)
	}
	resp, body = doJSON(t, client, http.MethodPost, baseURL+"/omc/api/v1/management/ranking/withdraw", `{}`)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"participation_state":"withdrawn"`) {
		t.Fatalf("withdraw POST = %d %s", resp.StatusCode, body)
	}
	resp, body = doJSON(t, client, http.MethodPost, baseURL+"/omc/api/v1/management/ranking/reset", "")
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"has_credential":false`) {
		t.Fatalf("reset POST = %d %s", resp.StatusCode, body)
	}

	// 8. Verify writer secret never appears in audit events!
	resp, body = doJSON(t, client, http.MethodGet, baseURL+"/omc/api/v1/management/audit/events?limit=50", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("audit GET = %d", resp.StatusCode)
	}
	if strings.Contains(string(body), *capturedSecret) {
		t.Fatal("audit trail exposed ranking writer secret")
	}
}

func TestManagementRankingDemoModeIsolation(t *testing.T) {
	handler := demoHandler(t, "/omc")
	srv := httptest.NewServer(handler.Router())
	t.Cleanup(srv.Close)

	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}

	// Read routes work offline in demo mode across all boards & periods.
	for _, path := range []string{
		"/omc/api/v1/management/ranking/status",
		"/omc/api/v1/management/ranking/leaderboard?board=overall&period=today",
		"/omc/api/v1/management/ranking/leaderboard?board=ttft&period=all",
		"/omc/api/v1/management/ranking/avatars/4",
		"/omc/api/v1/management/ranking/preview?day=today",
	} {
		resp, err := client.Get(srv.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("demo GET %s = %d, want 200", path, resp.StatusCode)
		}
		if strings.Contains(path, "/preview") && !strings.Contains(string(body), `"reporting_client":"`+ranking.ReportingClient+`"`) {
			t.Fatalf("demo preview omits the reporting client: %s", body)
		}
	}

	// All mutation routes are refused with 403 demo_operation_refused.
	mutations := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPut, "/omc/api/v1/management/ranking/settings", `{"reporting_enabled":true}`},
		{http.MethodPost, "/omc/api/v1/management/ranking/register/start", `{}`},
		{http.MethodPost, "/omc/api/v1/management/ranking/register/complete", `{}`},
		{http.MethodDelete, "/omc/api/v1/management/ranking/register/pending", ``},
		{http.MethodPost, "/omc/api/v1/management/ranking/sync", `{}`},
		{http.MethodPost, "/omc/api/v1/management/ranking/withdraw", `{}`},
		{http.MethodPost, "/omc/api/v1/management/ranking/reset", `{}`},
		{http.MethodGet, "/omc/api/v1/management/ranking/avatars/github/9919", ``},
	}
	for _, tc := range mutations {
		resp, body := doJSON(t, client, tc.method, srv.URL+tc.path, tc.body)
		if resp.StatusCode != http.StatusForbidden || !strings.Contains(string(body), demoRefusedCode) {
			t.Fatalf("demo %s %s = %d %s, want 403 %s", tc.method, tc.path, resp.StatusCode, body, demoRefusedCode)
		}
	}
	_ = strconv.Itoa(0)
}

func TestWriteRankingErrorClassification(t *testing.T) {
	var h Handler
	cases := []struct {
		name       string
		err        error
		wantStatus int
		wantCode   string
	}{
		{
			name: "upstream 401 maps to 502 without logging operator out",
			err: &ranking.UpstreamError{
				StatusCode: http.StatusUnauthorized,
				Code:       "invalid_credential",
				Message:    "invalid writer credential",
			},
			wantStatus: http.StatusBadGateway,
			wantCode:   "invalid_credential",
		},
		{
			name:       "upstream transport failure maps to 502",
			err:        fmt.Errorf("%w: dial tcp timeout", ranking.ErrUpstreamRequestFailed),
			wantStatus: http.StatusBadGateway,
			wantCode:   "ranking_request_failed",
		},
		{
			name:       "upstream protocol error maps to 502",
			err:        fmt.Errorf("%w: invalid json", ranking.ErrUpstreamProtocol),
			wantStatus: http.StatusBadGateway,
			wantCode:   "ranking_protocol_error",
		},
		{
			name:       "redirect blocked maps to 502",
			err:        fmt.Errorf("%w: cross-origin redirect", ranking.ErrRedirectBlocked),
			wantStatus: http.StatusBadGateway,
			wantCode:   "ranking_redirect_blocked",
		},
		{
			name:       "local database error maps to 500 internal error",
			err:        errors.New("sqlite: no such table: usage_ranking_config"),
			wantStatus: http.StatusInternalServerError,
			wantCode:   "ranking_internal_error",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			h.writeRankingError(recorder, tc.err)
			if recorder.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body=%s)", recorder.Code, tc.wantStatus, recorder.Body.String())
			}
			if !strings.Contains(recorder.Body.String(), `"`+tc.wantCode+`"`) {
				t.Fatalf("body %s missing code %q", recorder.Body.String(), tc.wantCode)
			}
		})
	}
}

func TestRankingReturnToURLLandsOnGitHubReturnPage(t *testing.T) {
	cases := []struct {
		name, basePath, publicURL, origin, want string
	}{
		{"origin under base path", "/omc", "", "https://console.example:8443", "https://console.example:8443/omc/ranking/github-return"},
		{"origin at root", "/", "", "http://127.0.0.1:8080", "http://127.0.0.1:8080/ranking/github-return"},
		{"public url when origin is absent", "/omc", "https://public.example/ignored", "", "https://public.example/omc/ranking/github-return"},
		{"origin with userinfo falls back", "/", "https://public.example", "https://user@evil.example", "https://public.example/ranking/github-return"},
		{"nothing usable", "/", "", "null", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := &Handler{cfg: config.Config{BasePath: tc.basePath, PublicURL: tc.publicURL}}
			request := httptest.NewRequest(http.MethodPost, "/api/v1/management/ranking/register/start", nil)
			if tc.origin != "" {
				request.Header.Set("Origin", tc.origin)
			}
			if got := h.rankingReturnToURL(request); got != tc.want {
				t.Fatalf("rankingReturnToURL() = %q, want %q", got, tc.want)
			}
		})
	}
}
