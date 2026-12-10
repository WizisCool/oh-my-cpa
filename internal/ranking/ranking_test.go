package ranking

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	appcrypto "github.com/oh-my-cpa/oh-my-cpa/internal/crypto"
	"github.com/oh-my-cpa/oh-my-cpa/internal/domain"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
	"github.com/oh-my-cpa/oh-my-cpa/internal/usage"
)

const testServerID = "550e8400-e29b-41d4-a716-446655440000"
const testServerID2 = "660e8400-e29b-41d4-a716-446655440000"

var minimalWebP = []byte{'R', 'I', 'F', 'F', 0x16, 0x00, 0x00, 0x00, 'W', 'E', 'B', 'P', 'V', 'P', '8', ' ', 0x0a, 0x00, 0x00, 0x00, 0x30, 0x01, 0x00, 0x9d, 0x01, 0x2a, 0x01, 0x00, 0x01, 0x00}

func TestValidateAndNormalizeServiceURL(t *testing.T) {
	t.Parallel()
	validCases := map[string]string{
		"":                                   DefaultServiceURL,
		"  ":                                 DefaultServiceURL,
		"https://ranking.router-for.ai/":     "https://ranking.router-for.ai",
		"HTTPS://Rank.Example.COM/sub/path/": "https://rank.example.com/sub/path",
		"http://127.0.0.1:8080/":             "http://127.0.0.1:8080",
		"http://localhost:8080":              "http://localhost:8080",
		"http://192.168.1.50:9000/ranking/":  "http://192.168.1.50:9000/ranking",
		"http://[::1]:8080":                  "http://[::1]:8080",
	}
	for input, want := range validCases {
		got, err := ValidateAndNormalizeServiceURL(input)
		if err != nil {
			t.Errorf("ValidateAndNormalizeServiceURL(%q) unexpected error: %v", input, err)
			continue
		}
		if got != want {
			t.Errorf("ValidateAndNormalizeServiceURL(%q) = %q, want %q", input, got, want)
		}
	}

	invalidCases := []string{
		"ftp://ranking.example.com",
		"file:///etc/passwd",
		"http://8.8.8.8:8080",
		"http://169.254.169.254/latest/meta-data",
		"https://169.254.169.254",
		"https://[fe80::1]/",
		"http://0.0.0.0:8080",
		"https://user:pass@ranking.example.com",
		"https://ranking.example.com?token=1",
		"https://ranking.example.com#frag",
		"https://ranking.example.com\\evil",
		"https://ranking.example.com/\n",
	}
	for _, raw := range invalidCases {
		if got, err := ValidateAndNormalizeServiceURL(raw); err == nil {
			t.Errorf("ValidateAndNormalizeServiceURL(%q) = %q, want error", raw, got)
		}
	}
}

func TestBuildDailyReportModelFoldingAndWeightedAverages(t *testing.T) {
	t.Parallel()
	agg := []repository.RankingModelAggregate{
		{
			Model:           "openai/GPT-5",
			TotalTokens:     1500,
			InputTokens:     1000,
			OutputTokens:    500,
			CacheReadTokens: 400,
			ReasoningTokens: 100,
			RequestCount:    10,
			SuccessCount:    9,
			TTFTSumMS:       2000, // 200ms over 10
			TTFTSamples:     10,
			LatencySumMS:    10000, // 1000ms over 10
			LatencySamples:  10,
		},
		{
			Model:           "  gpt-5 ",
			TotalTokens:     300,
			InputTokens:     200,
			OutputTokens:    100,
			CacheReadTokens: 100,
			RequestCount:    2,
			SuccessCount:    2,
			TTFTSumMS:       1000, // 500ms over 2 -> combined weighted avg = 3000/12 = 250ms (NOT (200+500)/2 = 350!)
			TTFTSamples:     2,
			LatencySumMS:    0,
			LatencySamples:  0, // unmeasured -> combined latency avg = 10000/10 = 1000ms (NOT 10000/12!)
		},
		{
			// Must NOT strip "-high" because upstream catalog keeps explicit aliases like gemini-4-carbon-high.
			Model:          "gemini-4-carbon-high",
			TotalTokens:    500,
			InputTokens:    300,
			OutputTokens:   200,
			RequestCount:   1,
			SuccessCount:   1,
			TTFTSamples:    0,
			LatencySamples: 0,
		},
		{
			Model:        "unknown",
			TotalTokens:  9999,
			RequestCount: 5,
			SuccessCount: 5,
		},
	}

	built, err := BuildDailyReport(agg, 1)
	if err != nil {
		t.Fatalf("BuildDailyReport: %v", err)
	}
	if built.ModelCount != 2 || built.TotalRequests != 13 || built.TotalTokens != 2300 {
		t.Fatalf("unexpected totals: models=%d req=%d tok=%d", built.ModelCount, built.TotalRequests, built.TotalTokens)
	}
	byModel := map[string]ReportItem{}
	for _, item := range built.Payload.Items {
		byModel[item.Model] = item
	}
	gpt, ok := byModel["GPT-5"]
	if !ok {
		t.Fatalf("expected merged GPT-5 entry (highest-token spelling), got %+v", built.Payload.Items)
	}
	if gpt.TotalTokens != "1800" || gpt.InputTokens != "1200" || gpt.OutputTokens != "600" || gpt.CacheReadTokens != "500" || gpt.RequestCount != "12" || gpt.SuccessCount != "11" {
		t.Fatalf("unexpected merged gpt counts: %+v", gpt)
	}
	if gpt.TTFTAvgMS == nil || *gpt.TTFTAvgMS != 250 || gpt.TTFTSamples != "12" {
		t.Fatalf("expected weighted TTFT 250ms over 12, got avg=%v samples=%s", gpt.TTFTAvgMS, gpt.TTFTSamples)
	}
	if gpt.LatencyAvgMS == nil || *gpt.LatencyAvgMS != 1000 || gpt.LatencySamples != "10" {
		t.Fatalf("expected weighted latency 1000ms over 10, got avg=%v samples=%s", gpt.LatencyAvgMS, gpt.LatencySamples)
	}
	gem, ok := byModel["gemini-4-carbon-high"]
	if !ok {
		t.Fatalf("expected gemini-4-carbon-high preserved verbatim, got %+v", built.Payload.Items)
	}
	if gem.TTFTAvgMS != nil || gem.TTFTSamples != "0" || gem.LatencyAvgMS != nil || gem.LatencySamples != "0" {
		t.Fatalf("missing timing samples must remain null / '0': %+v", gem)
	}

	// ContentDigest must stay identical across different revision numbers.
	builtRev2, err := BuildDailyReport(agg, 2)
	if err != nil {
		t.Fatalf("BuildDailyReport rev 2: %v", err)
	}
	if built.ContentDigest != builtRev2.ContentDigest {
		t.Fatalf("content digest changed across revisions: %s vs %s", built.ContentDigest, builtRev2.ContentDigest)
	}
}

func TestBuildDailyReportDropsOutOfRangeDurationAverages(t *testing.T) {
	t.Parallel()
	agg := []repository.RankingModelAggregate{
		{
			Model:          "sub-ms-ttft",
			TotalTokens:    100,
			InputTokens:    100,
			RequestCount:   2,
			SuccessCount:   2,
			TTFTSumMS:      1, // 0.5ms mean < 1ms upstream minimum
			TTFTSamples:    2,
			LatencySumMS:   400,
			LatencySamples: 2,
		},
		{
			Model:          "zero-ttft",
			TotalTokens:    100,
			InputTokens:    100,
			RequestCount:   1,
			SuccessCount:   1,
			TTFTSumMS:      0,
			TTFTSamples:    1,
			LatencySumMS:   3_600_000, // exact upstream 1h ceiling must be kept
			LatencySamples: 1,
		},
		{
			Model:          "over-limit-timings",
			TotalTokens:    100,
			InputTokens:    100,
			RequestCount:   1,
			SuccessCount:   1,
			TTFTSumMS:      3_600_001, // > 1h upstream ceiling
			TTFTSamples:    1,
			LatencySumMS:   3_600_001, // > 1h upstream ceiling
			LatencySamples: 1,
		},
		{
			Model:          "exact-min-ttft",
			TotalTokens:    100,
			InputTokens:    100,
			RequestCount:   1,
			SuccessCount:   1,
			TTFTSumMS:      1, // exact 1ms minimum must be kept
			TTFTSamples:    1,
			LatencySumMS:   2,
			LatencySamples: 1,
		},
	}

	built, err := BuildDailyReport(agg, 1)
	if err != nil {
		t.Fatalf("BuildDailyReport: %v", err)
	}
	byModel := make(map[string]ReportItem, len(built.Payload.Items))
	for _, item := range built.Payload.Items {
		byModel[item.Model] = item
	}

	if item := byModel["sub-ms-ttft"]; item.TTFTAvgMS != nil || item.TTFTSamples != "0" || item.LatencyAvgMS == nil || *item.LatencyAvgMS != 200 || item.LatencySamples != "2" {
		t.Fatalf("sub-ms-ttft: %+v", item)
	}
	if item := byModel["zero-ttft"]; item.TTFTAvgMS != nil || item.TTFTSamples != "0" || item.LatencyAvgMS == nil || *item.LatencyAvgMS != 3_600_000 || item.LatencySamples != "1" {
		t.Fatalf("zero-ttft: %+v", item)
	}
	if item := byModel["over-limit-timings"]; item.TTFTAvgMS != nil || item.TTFTSamples != "0" || item.LatencyAvgMS != nil || item.LatencySamples != "0" {
		t.Fatalf("over-limit-timings: %+v", item)
	}
	if item := byModel["exact-min-ttft"]; item.TTFTAvgMS == nil || *item.TTFTAvgMS != 1 || item.TTFTSamples != "1" || item.LatencyAvgMS == nil || *item.LatencyAvgMS != 2 {
		t.Fatalf("exact-min-ttft: %+v", item)
	}
}

func TestBuildDailyReportCapsAt1024Models(t *testing.T) {
	t.Parallel()
	agg := make([]repository.RankingModelAggregate, 0, 1100)
	for i := 0; i < 1100; i++ {
		agg = append(agg, repository.RankingModelAggregate{
			Model:        fmt.Sprintf("model-%04d", i),
			TotalTokens:  int64(i + 1),
			InputTokens:  int64(i + 1),
			RequestCount: 1,
			SuccessCount: 1,
		})
	}
	built, err := BuildDailyReport(agg, 1)
	if err != nil {
		t.Fatalf("BuildDailyReport: %v", err)
	}
	if len(built.Payload.Items) != MaxReportItems || built.DroppedModels != 76 {
		t.Fatalf("got %d items (dropped %d), want %d (dropped 76)", len(built.Payload.Items), built.DroppedModels, MaxReportItems)
	}
	// Highest-volume model must be kept.
	if built.Payload.Items[0].Model != "model-1099" {
		t.Fatalf("expected model-1099 first, got %s", built.Payload.Items[0].Model)
	}
}

type fakeRankingServer struct {
	server *httptest.Server
	mu     sync.Mutex

	startCalls        int
	lastStartBody     map[string]any
	lastAuthHeader    string
	completeMode      string // pending | created | ok | denied | expired | disabled | withdrawn | closed | seat_limit | rate_limited
	completeName      string
	completeAvatar    string
	completeAvatarURL string
	completeID        string
	withdrawn         bool
	disabled          bool

	// Per UTC day state on server
	dayRevisions     map[string]int64
	dayDigests       map[string][32]byte
	dayPayloads      map[string]ReportPayload
	reportAttempts   int
	nextReportErr    func(attempt int, utcDay string, rev int64) (int, map[string]any, string)
	leaderboardCalls atomic.Int32
	leaderboard304s  atomic.Int32
	reportEncoding   string
	avatarBytes      []byte
	redirectAll      bool
}

func newFakeRankingServer(t *testing.T) *fakeRankingServer {
	t.Helper()
	f := &fakeRankingServer{
		completeMode:      "created",
		completeName:      "Alice",
		completeAvatar:    "1",
		completeAvatarURL: "https://avatars.githubusercontent.com/u/9919?v=4",
		completeID:        "42",
		dayRevisions:      make(map[string]int64),
		dayDigests:        make(map[string][32]byte),
		dayPayloads:       make(map[string]ReportPayload),
		avatarBytes:       minimalWebP,
	}
	f.server = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeRankingServer) handle(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.redirectAll {
		http.Redirect(w, r, "https://evil.example.test/steal", http.StatusTemporaryRedirect)
		return
	}

	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/v1/clients/register/start":
		f.startCalls++
		f.lastAuthHeader = r.Header.Get("Authorization")
		if !validFakeBearer(f.lastAuthHeader) {
			writeFakeErr(w, http.StatusUnauthorized, "invalid_credential", "Invalid credential")
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.lastStartBody = body
		reqID := fmt.Sprintf("req-%d", f.startCalls)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"request_id":    reqID,
			"authorize_url": f.server.URL + "/auth/github/authorize?request_id=" + reqID,
		})

	case r.Method == http.MethodPost && r.URL.Path == "/v1/clients/register/complete":
		if !validFakeBearer(r.Header.Get("Authorization")) {
			writeFakeErr(w, http.StatusUnauthorized, "invalid_credential", "Invalid credential")
			return
		}
		switch f.completeMode {
		case "pending":
			w.Header().Set("Retry-After", "2")
			w.WriteHeader(http.StatusAccepted)
		case "denied":
			writeFakeErr(w, http.StatusForbidden, "github_authorization_denied", "GitHub authorization was denied")
		case "expired":
			writeFakeErr(w, http.StatusGone, "registration_request_expired", "Registration request has expired")
		case "disabled":
			writeFakeErr(w, http.StatusForbidden, "client_disabled", "Client is disabled")
		case "withdrawn":
			writeFakeErr(w, http.StatusForbidden, "client_withdrawn", "Client has withdrawn")
		case "closed":
			writeFakeErr(w, http.StatusServiceUnavailable, "registration_closed", "Registration closed")
		case "seat_limit":
			writeFakeErr(w, http.StatusConflict, "github_account_seat_limit", "GitHub account seat limit reached")
		case "rate_limited":
			writeFakeErr(w, http.StatusTooManyRequests, "rate_limited", "Too many requests")
		case "ok":
			f.withdrawn = false
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(map[string]string{
				"client_id":    f.completeID,
				"display_name": f.completeName,
				"avatar_id":    f.completeAvatar,
				"avatar_url":   f.completeAvatarURL,
			})
		default:
			f.withdrawn = false
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]string{
				"client_id":    f.completeID,
				"display_name": f.completeName,
				"avatar_id":    f.completeAvatar,
				"avatar_url":   f.completeAvatarURL,
			})
		}

	case r.Method == http.MethodPost && r.URL.Path == "/v1/clients/withdraw":
		if !validFakeBearer(r.Header.Get("Authorization")) {
			writeFakeErr(w, http.StatusUnauthorized, "invalid_credential", "Invalid credential")
			return
		}
		f.withdrawn = true
		w.WriteHeader(http.StatusNoContent)

	case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/v1/clients/report/"):
		f.reportAttempts++
		if !validFakeBearer(r.Header.Get("Authorization")) {
			writeFakeErr(w, http.StatusUnauthorized, "invalid_credential", "Invalid credential")
			return
		}
		if f.withdrawn {
			writeFakeErr(w, http.StatusForbidden, "client_withdrawn", "Client has withdrawn")
			return
		}
		if f.disabled {
			writeFakeErr(w, http.StatusForbidden, "client_disabled", "Client is disabled")
			return
		}
		utcDay := strings.TrimPrefix(r.URL.Path, "/v1/clients/report/")
		var reader io.Reader = r.Body
		f.reportEncoding = r.Header.Get("Content-Encoding")
		if strings.EqualFold(r.Header.Get("Content-Encoding"), "gzip") {
			gz, err := gzip.NewReader(r.Body)
			if err != nil {
				writeFakeErr(w, http.StatusUnprocessableEntity, "invalid_report", "bad gzip")
				return
			}
			defer gz.Close()
			reader = gz
		}
		raw, _ := io.ReadAll(reader)
		var payload ReportPayload
		if err := json.Unmarshal(raw, &payload); err != nil {
			writeFakeErr(w, http.StatusUnprocessableEntity, "invalid_report", "bad json")
			return
		}
		rev, _ := strconv.ParseInt(payload.Revision, 10, 64)
		if f.nextReportErr != nil {
			status, body, retryAfter := f.nextReportErr(f.reportAttempts, utcDay, rev)
			if status > 0 {
				if retryAfter != "" {
					w.Header().Set("Retry-After", retryAfter)
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(status)
				_ = json.NewEncoder(w).Encode(body)
				return
			}
		}
		digest := sha256.Sum256(raw)
		if cur, ok := f.dayRevisions[utcDay]; ok {
			if rev < cur || (rev == cur && f.dayDigests[utcDay] != digest) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusConflict)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"error":    map[string]string{"code": "revision_conflict", "message": "Report revision conflicts"},
					"revision": strconv.FormatInt(cur, 10),
				})
				return
			}
			if rev == cur && f.dayDigests[utcDay] == digest {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]string{"revision": strconv.FormatInt(cur, 10)})
				return
			}
		}
		f.dayRevisions[utcDay] = rev
		f.dayDigests[utcDay] = digest
		f.dayPayloads[utcDay] = payload
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"revision": strconv.FormatInt(rev, 10)})

	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/leaderboards/"):
		f.leaderboardCalls.Add(1)
		const etag = `"board-v1"`
		if r.Header.Get("If-None-Match") == etag {
			f.leaderboard304s.Add(1)
			w.Header().Set("ETag", etag)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/v1/leaderboards/"), "/")
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("ETag", etag)
		end := "2026-06-16"
		entry := LeaderboardEntry{
			Rank:        1,
			ClientID:    f.completeID,
			DisplayName: f.completeName,
			AvatarID:    f.completeAvatar,
			AvatarURL:   &f.completeAvatarURL,
			// One malformed slug and one repeat, both dropped on the way in.
			ReportingClients: []string{"keeper", "Not A Slug", "oh-my-cpa", "oh-my-cpa"},
			Metric:           "88.50",
		}
		if parts[0] == BoardCost {
			// Spend past float64's exact range still reads to the cent.
			entry.Metric = "90071992547409.93"
		}
		_ = json.NewEncoder(w).Encode(LeaderboardResponse{
			Board:       parts[0],
			Period:      parts[1],
			Start:       "2026-06-15",
			End:         &end,
			GeneratedAt: "2026-06-15T12:00:00Z",
			Entries:     []LeaderboardEntry{entry},
		})

	case r.Method == http.MethodGet && r.URL.Path == "/avatars/catalog.json":
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"default_avatar_id": 1,
			"avatars": []map[string]any{
				{"avatar_id": 1, "path": "images/001.webp"},
				{"avatar_id": 12, "path": "images/012.webp"},
				{"avatar_id": 99, "path": "../etc/passwd"}, // must be filtered out
			},
		})

	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/avatars/images/"):
		w.Header().Set("Content-Type", "image/webp")
		w.Header().Set("ETag", `"avatar-1"`)
		_, _ = w.Write(f.avatarBytes)

	default:
		writeFakeErr(w, http.StatusNotFound, "not_found", "Not found")
	}
}

func validFakeBearer(header string) bool {
	if !strings.HasPrefix(header, "Bearer ") {
		return false
	}
	token := strings.TrimPrefix(header, "Bearer ")
	if len(token) != 43 {
		return false
	}
	decoded, err := base64.RawURLEncoding.Strict().DecodeString(token)
	return err == nil && len(decoded) == 32
}

func writeFakeErr(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]string{"code": code, "message": msg},
	})
}

var rankingTestDBCounter atomic.Uint64

func setupTestRankingService(t *testing.T, serverURL string, nowRef *time.Time, serverIDRef *string, ingestActive *bool) (*Service, *repository.Repository) {
	t.Helper()
	ctx := context.Background()
	db, err := repository.Open(ctx, fmt.Sprintf("file:omc_ranking_%d?mode=memory&cache=shared", rankingTestDBCounter.Add(1)))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	cipher, err := appcrypto.New("01234567890123456789012345678901")
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}
	repo := repository.New(db)
	ct, nonce, _ := cipher.Encrypt([]byte("cpa-key"))
	_ = repo.UpsertInstance(ctx, domain.CPAInstance{
		ID: "default", Name: "Default", BaseURL: "http://127.0.0.1:8317",
		ManagementKeyCiphertext: ct, ManagementKeyNonce: nonce,
		CreatedAt: *nowRef, UpdatedAt: *nowRef,
	})
	svc, err := NewService(Options{
		Repo:       repo,
		Cipher:     cipher,
		ServiceURL: serverURL,
		ResolveServerID: func(context.Context) (string, error) {
			return *serverIDRef, nil
		},
		IsIngestActive: func() bool {
			return *ingestActive
		},
		Now: func() time.Time { return *nowRef },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	return svc, repo
}

func seedUsageEvent(t *testing.T, repo *repository.Repository, id, model string, ts time.Time, tokens int64, ttftMS *int64, latencyMS int64, failed bool) {
	t.Helper()
	if _, err := repo.InsertUsageEvents(context.Background(), []usage.Event{{
		InstanceID:   "default",
		EventKey:     id,
		APIGroupKey:  "key-1",
		Provider:     "openai",
		Model:        model,
		RequestID:    id,
		TimestampMS:  ts.UnixMilli(),
		Generate:     true,
		Failed:       failed,
		LatencyMS:    latencyMS,
		TTFTMS:       ttftMS,
		InputTokens:  tokens / 2,
		OutputTokens: tokens - tokens/2,
		TotalTokens:  tokens,
	}}); err != nil {
		t.Fatalf("seedUsageEvent: %v", err)
	}
}

func TestRankingFullLifecycleSyncConflictsWithdrawRejoinAndSecurity(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fake := newFakeRankingServer(t)
	now := time.Date(2026, 6, 15, 14, 0, 0, 0, time.UTC)
	serverID := testServerID
	ingestActive := true
	svc, repo := setupTestRankingService(t, fake.server.URL, &now, &serverID, &ingestActive)

	// 1. Default opt-out: no network calls on background sync.
	if _, err := svc.SyncNow(ctx, SyncOptions{Manual: false}); err != nil {
		t.Fatalf("background sync while not_joined: %v", err)
	}
	if fake.reportAttempts != 0 {
		t.Fatalf("expected 0 report attempts before opt-in, got %d", fake.reportAttempts)
	}

	// 2. Start registration omits avatar_id (so the service shows the GitHub avatar) and omits
	// return_to (so the console settles via register/complete polling regardless of origin).
	status, err := svc.StartRegistration(ctx)
	if err != nil {
		t.Fatalf("StartRegistration: %v", err)
	}
	if _, hasAvatar := fake.lastStartBody["avatar_id"]; hasAvatar {
		t.Fatalf("expected avatar_id omitted from register/start, got %+v", fake.lastStartBody)
	}
	if _, hasReturnTo := fake.lastStartBody["return_to"]; hasReturnTo {
		t.Fatalf("expected return_to omitted from register/start, got %+v", fake.lastStartBody)
	}
	if status.ParticipationState != repository.RankingStatePendingOAuth || status.PendingOAuth == nil {
		t.Fatalf("expected pending_oauth status, got %+v", status)
	}
	firstAuth := fake.lastAuthHeader

	// 3. Poll complete: 202 Pending -> then 201 Created.
	fake.completeMode = "pending"
	pendingOut, err := svc.CompleteRegistration(ctx)
	if err != nil || pendingOut.Outcome != "pending" || pendingOut.RetryAfterSeconds != 2 {
		t.Fatalf("expected pending(2s), got %+v err=%v", pendingOut, err)
	}
	fake.completeMode = "created"
	doneOut, err := svc.CompleteRegistration(ctx)
	if err != nil || doneOut.Outcome != "completed" || !doneOut.Created || doneOut.Status.ClientID != "42" || !doneOut.Status.ReportingEnabled ||
		doneOut.Status.AvatarURL != "https://avatars.githubusercontent.com/u/9919?v=4" {
		t.Fatalf("expected completed(created) with the GitHub avatar, got %+v err=%v", doneOut, err)
	}

	// 5. Seed both UTC yesterday and UTC today usage -> dual-day sync uploads both at revision 1!
	ttft200 := int64(200)
	seedUsageEvent(t, repo, "y-1", "claude-sonnet-4-5", now.Add(-20*time.Hour), 1000, &ttft200, 900, false)
	seedUsageEvent(t, repo, "t-1", "gpt-5", now.Add(-1*time.Hour), 2000, &ttft200, 1100, false)

	beforeSync := doneOut.Status.ConfigRevision
	syncRes, err := svc.SyncNow(ctx, SyncOptions{Manual: true})
	if err != nil {
		t.Fatalf("SyncNow dual-day: %v", err)
	}
	if len(syncRes.SyncedDays) != 2 {
		t.Fatalf("expected 2 synced days (yesterday + today), got %+v", syncRes)
	}
	// A report is not a settings change: a pause sent with the revision read before it still applies.
	reportingOff, reportingOn := false, true
	paused, err := svc.UpdateSettings(ctx, UpdateSettingsInput{ReportingEnabled: &reportingOff, ConfigRevision: &beforeSync})
	if err != nil {
		t.Fatalf("pause with the revision read before a sync: %v", err)
	}
	afterPause := paused.ConfigRevision
	if _, err := svc.UpdateSettings(ctx, UpdateSettingsInput{ReportingEnabled: &reportingOn, ConfigRevision: &afterPause}); err != nil {
		t.Fatalf("resume after pause: %v", err)
	}
	if fake.dayRevisions["2026-06-14"] != 1 || fake.dayRevisions["2026-06-15"] != 1 {
		t.Fatalf("unexpected server revisions: %+v", fake.dayRevisions)
	}

	// 6. Repeat sync with unchanged usage -> skipped (0 extra PUTs).
	attemptsBefore := fake.reportAttempts
	syncRes, err = svc.SyncNow(ctx, SyncOptions{Manual: true})
	if err != nil || len(syncRes.SyncedDays) != 0 || fake.reportAttempts != attemptsBefore {
		t.Fatalf("expected unchanged days skipped: res=%+v attempts %d->%d err=%v", syncRes, attemptsBefore, fake.reportAttempts, err)
	}

	// 7. Add new event on today, simulate transient 503 on first attempt -> persists pending revision 2 -> retries EXACT revision 2 idempotently!
	seedUsageEvent(t, repo, "t-2", "gpt-5", now.Add(-10*time.Minute), 500, &ttft200, 800, false)
	failOnce := true
	fake.nextReportErr = func(attempt int, utcDay string, rev int64) (int, map[string]any, string) {
		if failOnce {
			failOnce = false
			return http.StatusServiceUnavailable, map[string]any{
				"error": map[string]string{"code": "report_overloaded", "message": "busy"},
			}, "1"
		}
		return 0, nil, ""
	}
	_, _ = svc.SyncNow(ctx, SyncOptions{Manual: true})
	dayAfter503, found, _ := repo.GetRankingDayState(ctx, "2026-06-15")
	if !found || dayAfter503.PendingRevision == nil || *dayAfter503.PendingRevision != 2 || dayAfter503.LastStatus != repository.RankingDayRetrying {
		t.Fatalf("expected pending revision 2 retained after 503, got %+v", dayAfter503)
	}
	// Retry succeeds with exact revision 2.
	fake.nextReportErr = nil
	retryRes, err := svc.SyncNow(ctx, SyncOptions{Manual: true})
	if err != nil || len(retryRes.SyncedDays) != 1 || fake.dayRevisions["2026-06-15"] != 2 {
		t.Fatalf("expected idempotent retry of revision 2, res=%+v serverRevs=%+v err=%v", retryRes, fake.dayRevisions, err)
	}

	// 8. Simulate server-side 409 revision_conflict (server at revision 5) -> enters conflict hold, refuses auto-overwrite; ForceConflictOverride sends revision 6!
	fake.mu.Lock()
	fake.dayRevisions["2026-06-15"] = 5
	fake.mu.Unlock()
	seedUsageEvent(t, repo, "t-3", "gpt-5", now.Add(-5*time.Minute), 300, &ttft200, 700, false)
	_, _ = svc.SyncNow(ctx, SyncOptions{Manual: true})
	conflictState, _, _ := repo.GetRankingDayState(ctx, "2026-06-15")
	if conflictState.LastStatus != repository.RankingDayConflict || conflictState.RemoteConflictRevision == nil || *conflictState.RemoteConflictRevision != 5 {
		t.Fatalf("expected conflict hold with remote rev 5, got %+v", conflictState)
	}
	// Normal sync must respect hold and NOT overwrite.
	beforeHold := fake.reportAttempts
	_, _ = svc.SyncNow(ctx, SyncOptions{Manual: false})
	if fake.reportAttempts != beforeHold {
		t.Fatalf("background sync should hold on conflict, but made %d extra attempts", fake.reportAttempts-beforeHold)
	}
	// An override names its day: it never forces every default day at once.
	if _, err := svc.SyncNow(ctx, SyncOptions{Manual: true, ForceConflictOverride: true}); !errors.Is(err, ErrInvalidParameter) || fake.reportAttempts != beforeHold {
		t.Fatalf("expected an untargeted override refused before any upload, got %v", err)
	}
	// Explicit ForceConflictOverride advances to 6 and succeeds.
	forceRes, err := svc.SyncNow(ctx, SyncOptions{Manual: true, ForceConflictOverride: true, TargetDay: "today"})
	if err != nil || len(forceRes.SyncedDays) != 1 || fake.dayRevisions["2026-06-15"] != 6 {
		t.Fatalf("expected force conflict override at rev 6, res=%+v revs=%+v err=%v", forceRes, fake.dayRevisions, err)
	}

	// 9. CPA server_id change immediately halts reporting with server_id_mismatch.
	serverID = testServerID2
	if _, err := svc.SyncNow(ctx, SyncOptions{Manual: true}); !errors.Is(err, ErrServerIDMismatch) {
		t.Fatalf("expected ErrServerIDMismatch, got %v", err)
	}
	stMismatch, _ := svc.GetStatus(ctx)
	if stMismatch.ParticipationState != repository.RankingStateServerIDMismatch || stMismatch.ReportingEnabled {
		t.Fatalf("expected paused server_id_mismatch state, got %+v", stMismatch)
	}

	// Restore serverID, pause/resume check, then Withdraw -> preserves credential -> Rejoin reuses SAME credential!
	serverID = testServerID
	cfg, _ := repo.GetRankingConfig(ctx)
	cfg.ParticipationState = repository.RankingStateActive
	cfg.ReportingEnabled = true
	_, _ = repo.UpsertRankingConfig(ctx, cfg)

	stWithdrawn, err := svc.Withdraw(ctx)
	if err != nil || stWithdrawn.ParticipationState != repository.RankingStateWithdrawn || !stWithdrawn.HasCredential || stWithdrawn.ReportingEnabled {
		t.Fatalf("unexpected withdrawn status: %+v err=%v", stWithdrawn, err)
	}
	if _, err := svc.StartRegistration(ctx); err != nil {
		t.Fatalf("rejoin StartRegistration: %v", err)
	}
	if fake.lastAuthHeader != firstAuth {
		t.Fatal("rejoin must reuse preserved writer credential instead of minting a new one")
	}
	// An avatar URL off GitHub's account-avatar shape is dropped rather than stored or proxied.
	fake.completeMode = "ok"
	fake.completeName = "Alice Updated"
	fake.completeAvatarURL = "https://evil.example.test/u/9919"
	rejoinOut, err := svc.CompleteRegistration(ctx)
	if err != nil || rejoinOut.Outcome != "completed" || rejoinOut.Status.DisplayName != "Alice Updated" || rejoinOut.Status.AvatarURL != "" {
		t.Fatalf("unexpected rejoin outcome: %+v err=%v", rejoinOut, err)
	}

	// 10. Public leaderboard caching + ETag 304 + avatar catalog path traversal filtering + WebP validation.
	lb1, myID, err := svc.GetLeaderboard(ctx, BoardCost, PeriodToday, false)
	if err != nil || myID != "42" || len(lb1.Entries) != 1 || lb1.Entries[0].Metric != "90071992547409.93" ||
		lb1.Entries[0].AvatarURL != nil || !slices.Equal(lb1.Entries[0].ReportingClients, []string{"keeper", "oh-my-cpa"}) {
		t.Fatalf("unexpected leaderboard: %+v myID=%q err=%v", lb1, myID, err)
	}
	// Cached hit -> no upstream call.
	callsAfterFirst := fake.leaderboardCalls.Load()
	if _, _, err := svc.GetLeaderboard(ctx, BoardCost, PeriodToday, false); err != nil || fake.leaderboardCalls.Load() != callsAfterFirst {
		t.Fatalf("expected cached leaderboard hit, calls %d -> %d err=%v", callsAfterFirst, fake.leaderboardCalls.Load(), err)
	}
	// Force refresh hits upstream with If-None-Match and handles 304 cleanly.
	lb2, _, err := svc.GetLeaderboard(ctx, BoardCost, PeriodToday, true)
	if err != nil || fake.leaderboardCalls.Load() != callsAfterFirst+1 || fake.leaderboard304s.Load() != 1 || len(lb2.Entries) != 1 {
		t.Fatalf("expected 304 revalidated leaderboard, got %+v err=%v", lb2, err)
	}

	// A copy fetched before a UTC midnight is never served after it, however young: the period turned.
	now = time.Date(2026, 6, 15, 23, 59, 50, 0, time.UTC)
	if _, _, err := svc.GetLeaderboard(ctx, BoardCost, PeriodToday, true); err != nil {
		t.Fatalf("pre-cut leaderboard: %v", err)
	}
	callsBeforeCut := fake.leaderboardCalls.Load()
	now = time.Date(2026, 6, 16, 0, 0, 5, 0, time.UTC)
	if _, _, err := svc.GetLeaderboard(ctx, BoardCost, PeriodToday, false); err != nil || fake.leaderboardCalls.Load() != callsBeforeCut+1 {
		t.Fatalf("expected a read across the UTC cut to reach upstream, calls %d -> %d err=%v", callsBeforeCut, fake.leaderboardCalls.Load(), err)
	}
	now = time.Date(2026, 6, 15, 14, 0, 0, 0, time.UTC)

	cat, err := svc.GetAvatarCatalog(ctx, false)
	if err != nil || len(cat.Avatars) != 2 {
		t.Fatalf("expected 2 valid avatars (path traversal filtered out), got %+v err=%v", cat, err)
	}
	img, err := svc.GetAvatarImage(ctx, "1")
	if err != nil || img.ContentType != "image/webp" || len(img.Data) == 0 {
		t.Fatalf("unexpected avatar image: ct=%q len=%d err=%v", img.ContentType, len(img.Data), err)
	}

	// 11. Authenticated endpoint redirects must be refused so Bearer secret never leaks!
	fake.mu.Lock()
	fake.redirectAll = true
	fake.mu.Unlock()
	if _, err := svc.Withdraw(ctx); err == nil || !strings.Contains(err.Error(), "redirect") {
		t.Fatalf("expected redirect refusal on authenticated endpoint, got %v", err)
	}
}

func TestRankingRegressionHoldAndExpiredDayAndIngestDisabled(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fake := newFakeRankingServer(t)
	now := time.Date(2026, 6, 15, 14, 0, 0, 0, time.UTC)
	serverID := testServerID
	ingestActive := true
	svc, repo := setupTestRankingService(t, fake.server.URL, &now, &serverID, &ingestActive)

	// Register and sync 2 events on today.
	if _, err := svc.StartRegistration(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CompleteRegistration(ctx); err != nil {
		t.Fatal(err)
	}
	seedUsageEvent(t, repo, "r-1", "gpt-5", now.Add(-2*time.Hour), 1000, nil, 500, false)
	seedUsageEvent(t, repo, "r-2", "gpt-5", now.Add(-1*time.Hour), 1000, nil, 500, false)
	if _, err := svc.SyncNow(ctx, SyncOptions{Manual: true}); err != nil {
		t.Fatal(err)
	}

	// Simulate local DB regression (delete 1 event directly) -> must enter regression_hold and NOT overwrite remote!
	if _, err := repo.SQL().ExecContext(ctx, `DELETE FROM usage_events WHERE request_id = 'r-2'`); err != nil {
		t.Fatal(err)
	}
	beforeReg := fake.reportAttempts
	if _, err := svc.SyncNow(ctx, SyncOptions{Manual: true}); err != nil {
		t.Fatalf("SyncNow regression: %v", err)
	}
	if fake.reportAttempts != beforeReg {
		t.Fatalf("regression guard failed: sent %d PUT(s)", fake.reportAttempts-beforeReg)
	}
	st, _, _ := repo.GetRankingDayState(ctx, "2026-06-15")
	if st.LastStatus != repository.RankingDayRegressionHold {
		t.Fatalf("expected regression_hold, got %+v", st)
	}

	// 410 expired_day on yesterday marks yesterday expired and stops retrying.
	seedUsageEvent(t, repo, "y-exp", "gpt-5", now.Add(-25*time.Hour), 500, nil, 500, false)
	fake.nextReportErr = func(attempt int, utcDay string, rev int64) (int, map[string]any, string) {
		if utcDay == "2026-06-14" {
			return http.StatusGone, map[string]any{"error": map[string]string{"code": "expired_day", "message": "closed"}}, ""
		}
		return 0, nil, ""
	}
	_, _ = svc.SyncNow(ctx, SyncOptions{Manual: true, TargetDay: "yesterday"})
	ySt, _, _ := repo.GetRankingDayState(ctx, "2026-06-14")
	if ySt.LastStatus != repository.RankingDayExpired {
		t.Fatalf("expected expired status for yesterday, got %+v", ySt)
	}
	attemptsAfterExpire := fake.reportAttempts
	_, _ = svc.SyncNow(ctx, SyncOptions{Manual: false})
	if fake.reportAttempts != attemptsAfterExpire {
		t.Fatal("expired day must not be retried")
	}

	// Usage ingest disabled blocks reporting cleanly.
	ingestActive = false
	if _, err := svc.SyncNow(ctx, SyncOptions{Manual: true}); !errors.Is(err, ErrUsageIngestDisabled) {
		t.Fatalf("expected ErrUsageIngestDisabled, got %v", err)
	}
}

func TestRankingErrorCodesGzipAndResetSafety(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fake := newFakeRankingServer(t)
	now := time.Date(2026, 6, 15, 14, 0, 0, 0, time.UTC)
	serverID := testServerID
	ingestActive := true
	svc, repo := setupTestRankingService(t, fake.server.URL, &now, &serverID, &ingestActive)

	// Denied and expired OAuth outcomes preserve local credential and reset pending state.
	if _, err := svc.StartRegistration(ctx); err != nil {
		t.Fatal(err)
	}
	fake.completeMode = "denied"
	outDenied, err := svc.CompleteRegistration(ctx)
	if err != nil || outDenied.Outcome != "denied" || outDenied.Status.PendingOAuth != nil || !outDenied.Status.HasCredential {
		t.Fatalf("unexpected denied outcome: %+v err=%v", outDenied, err)
	}
	if _, err := svc.StartRegistration(ctx); err != nil {
		t.Fatal(err)
	}
	fake.completeMode = "expired"
	outExpired, err := svc.CompleteRegistration(ctx)
	if err != nil || outExpired.Outcome != "expired" || outExpired.Status.PendingOAuth != nil || !outExpired.Status.HasCredential {
		t.Fatalf("unexpected expired outcome: %+v err=%v", outExpired, err)
	}

	// 409 github_account_seat_limit is a terminal registration failure: clear pending OAuth so clients stop polling.
	if _, err := svc.StartRegistration(ctx); err != nil {
		t.Fatal(err)
	}
	fake.completeMode = "seat_limit"
	outSeatLimit, err := svc.CompleteRegistration(ctx)
	if err != nil || outSeatLimit.Outcome != "seat_limit" || outSeatLimit.ErrorCode != "github_account_seat_limit" ||
		outSeatLimit.Status.PendingOAuth != nil || outSeatLimit.Status.ParticipationState != repository.RankingStateNotJoined || !outSeatLimit.Status.HasCredential {
		t.Fatalf("unexpected seat_limit outcome: %+v err=%v", outSeatLimit, err)
	}

	for _, code := range []string{
		"github_account_seat_limit",
		"invalid_report",
		"request_too_large",
		"request_timeout",
		"registration_rate_limited",
		"registration_capacity",
		"client_request_rate_limited",
		"report_rate_limited",
		"report_capacity",
		"report_overloaded",
		"too_many_items",
		"invalid_day",
		"invalid_parameter",
		"invalid_source",
	} {
		if got := sanitizeUpstreamErrorCode(code); got != code {
			t.Fatalf("sanitizeUpstreamErrorCode(%q) = %q, want %q", code, got, code)
		}
	}
	if got := sanitizeUpstreamErrorCode("secret-echo-attempt"); got != "ranking_upstream_error" {
		t.Fatalf("unknown upstream code was not sanitized: %q", got)
	}

	// An ordinary upstream error keeps the pending registration and the settings revision.
	started, err := svc.StartRegistration(ctx)
	if err != nil {
		t.Fatal(err)
	}
	fake.completeMode = "rate_limited"
	outLimited, err := svc.CompleteRegistration(ctx)
	if err != nil || outLimited.Outcome != "error" || outLimited.Status.PendingOAuth == nil || outLimited.Status.ConfigRevision != started.ConfigRevision {
		t.Fatalf("unexpected rate-limited outcome: %+v err=%v", outLimited, err)
	}

	// Complete registration and seed enough distinct models to exercise gzip (>1024 bytes).
	fake.completeMode = "created"
	if _, err := svc.CompleteRegistration(ctx); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 12; i++ {
		seedUsageEvent(t, repo, fmt.Sprintf("gz-%d", i), fmt.Sprintf("claude-sonnet-4-5-variant-%02d", i), now.Add(-time.Hour), 1000, nil, 400, false)
	}
	res, err := svc.SyncNow(ctx, SyncOptions{Manual: true, TargetDay: "today"})
	if err != nil || len(res.SyncedDays) != 1 || fake.reportEncoding != "gzip" || len(fake.dayPayloads["2026-06-15"].Items) != 12 ||
		fake.dayPayloads["2026-06-15"].ReportingClient != ReportingClient {
		t.Fatalf("gzip report sync failed: res=%+v encoding=%q items=%d err=%v", res, fake.reportEncoding, len(fake.dayPayloads["2026-06-15"].Items), err)
	}

	// 422 future_day keeps pending payload and sets retrying status.
	seedUsageEvent(t, repo, "future-1", "gpt-5", now.Add(-10*time.Minute), 100, nil, 200, false)
	fake.nextReportErr = func(attempt int, utcDay string, rev int64) (int, map[string]any, string) {
		return http.StatusUnprocessableEntity, map[string]any{"error": map[string]string{"code": "future_day", "message": "future"}}, ""
	}
	_, _ = svc.SyncNow(ctx, SyncOptions{Manual: true, TargetDay: "today"})
	stFuture, _, _ := repo.GetRankingDayState(ctx, "2026-06-15")
	if stFuture.LastStatus != repository.RankingDayRetrying || stFuture.PendingRevision == nil || stFuture.NextRetryAtMS == nil {
		t.Fatalf("expected retrying with pending preserved on future_day, got %+v", stFuture)
	}

	// 403 client_disabled halts seat immediately.
	fake.nextReportErr = nil
	fake.disabled = true
	var disabledErr *UpstreamError
	if _, err := svc.SyncNow(ctx, SyncOptions{Manual: true, TargetDay: "today"}); !errors.As(err, &disabledErr) || disabledErr.Code != "client_disabled" {
		t.Fatalf("expected the manual sync that halts the seat to report client_disabled, got %v", err)
	}
	stDis, _ := svc.GetStatus(ctx)
	if stDis.ParticipationState != repository.RankingStateDisabled || stDis.ReportingEnabled {
		t.Fatalf("expected disabled seat state, got %+v", stDis)
	}

	// ResetLocal clears the binding without changing the startup endpoint.
	stReset, err := svc.ResetLocal(ctx)
	if err != nil || stReset.HasCredential || stReset.ClientID != "" || stReset.ServiceURL != fake.server.URL || stReset.ParticipationState != repository.RankingStateNotJoined {
		t.Fatalf("unexpected reset status: %+v err=%v", stReset, err)
	}
}

func TestRankingDeploymentEndpointDoesNotReuseOldBinding(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	oldServer, newServer := newFakeRankingServer(t), newFakeRankingServer(t)
	now := time.Date(2026, 6, 15, 14, 0, 0, 0, time.UTC)
	serverID, ingestActive := testServerID, true
	original, repo := setupTestRankingService(t, oldServer.server.URL, &now, &serverID, &ingestActive)
	if _, err := original.StartRegistration(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := original.CompleteRegistration(ctx); err != nil {
		t.Fatal(err)
	}
	restart := func(endpoint string) *Service {
		t.Helper()
		svc, err := NewService(Options{
			Repo: repo, Cipher: original.cipher, ServiceURL: endpoint,
			ResolveServerID: original.resolveServerID, IsIngestActive: original.isIngestActive,
			Now: original.nowFn,
		})
		if err != nil {
			t.Fatal(err)
		}
		return svc
	}

	// Blank deployment settings always use the public default, not the database.
	status, err := restart("  ").GetStatus(ctx)
	if err != nil || status.ServiceURL != DefaultServiceURL || !status.IsDefaultService || status.ReportingEnabled {
		t.Fatalf("blank endpoint: status=%+v err=%v", status, err)
	}

	switched := restart(newServer.server.URL + "/")
	status, err = switched.GetStatus(ctx)
	if err != nil || status.ServiceURL != newServer.server.URL || status.ParticipationState != stateServiceURLMismatch ||
		status.ReportingEnabled || status.ClientID != "" || status.PendingOAuth != nil {
		t.Fatalf("changed endpoint: status=%+v err=%v", status, err)
	}
	if _, myID, err := switched.GetLeaderboard(ctx, BoardCost, PeriodToday, false); err != nil || myID != "" || newServer.leaderboardCalls.Load() != 1 {
		t.Fatalf("expected public leaderboard from new service without old seat, myID=%q err=%v", myID, err)
	}
	if _, err := switched.StartRegistration(ctx); !errors.Is(err, ErrServiceURLMismatch) {
		t.Fatalf("start on changed endpoint: %v", err)
	}
	if _, err := switched.CompleteRegistration(ctx); !errors.Is(err, ErrServiceURLMismatch) {
		t.Fatalf("complete on changed endpoint: %v", err)
	}
	if _, err := switched.Withdraw(ctx); !errors.Is(err, ErrServiceURLMismatch) {
		t.Fatalf("withdraw on changed endpoint: %v", err)
	}
	if _, err := switched.SyncNow(ctx, SyncOptions{Manual: true}); !errors.Is(err, ErrServiceURLMismatch) {
		t.Fatalf("manual sync on changed endpoint: %v", err)
	}
	if _, err := switched.SyncNow(ctx, SyncOptions{}); err != nil {
		t.Fatalf("background sync on changed endpoint: %v", err)
	}
	restored, err := restart(oldServer.server.URL).GetStatus(ctx)
	if err != nil || !restored.ReportingEnabled || restored.ClientID != "42" {
		t.Fatalf("restoring the endpoint should recover the old binding: status=%+v err=%v", restored, err)
	}

	reset, err := switched.ResetLocal(ctx)
	if err != nil || reset.ServiceURL != newServer.server.URL || reset.HasCredential ||
		reset.ParticipationState != repository.RankingStateNotJoined {
		t.Fatalf("reset on changed endpoint: status=%+v err=%v", reset, err)
	}
	if _, err := switched.StartRegistration(ctx); err != nil {
		t.Fatal(err)
	}
	if newServer.startCalls != 1 || newServer.lastAuthHeader == oldServer.lastAuthHeader {
		t.Fatal("new endpoint should receive only the fresh writer credential")
	}
}

func TestRankingSyncResendsPendingOverrideAndSkipsPrunedDays(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fake := newFakeRankingServer(t)
	now := time.Date(2026, 6, 15, 14, 0, 0, 0, time.UTC)
	serverID := testServerID
	ingestActive := true
	svc, repo := setupTestRankingService(t, fake.server.URL, &now, &serverID, &ingestActive)

	if _, err := svc.StartRegistration(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CompleteRegistration(ctx); err != nil {
		t.Fatal(err)
	}
	seedUsageEvent(t, repo, "p-1", "gpt-5", now.Add(-time.Hour), 1000, nil, 400, false)
	if _, err := svc.SyncNow(ctx, SyncOptions{Manual: true, TargetDay: "today"}); err != nil {
		t.Fatal(err)
	}

	// Simulate remote conflict at rev 5 -> operator forces override to rev 6 -> transient 503 on rev 6 ->
	// next ForceConflictOverride retry MUST resend exact persisted rev 6 (not recompute a lower revision).
	fake.mu.Lock()
	fake.dayRevisions["2026-06-15"] = 5
	fake.mu.Unlock()
	seedUsageEvent(t, repo, "p-2", "gpt-5", now.Add(-30*time.Minute), 500, nil, 300, false)
	_, _ = svc.SyncNow(ctx, SyncOptions{Manual: true, TargetDay: "today"})

	var attemptedRevs []int64
	fake.nextReportErr = func(attempt int, utcDay string, rev int64) (int, map[string]any, string) {
		attemptedRevs = append(attemptedRevs, rev)
		if len(attemptedRevs) == 1 {
			return http.StatusServiceUnavailable, map[string]any{"error": map[string]string{"code": "internal_error", "message": "temporary"}}, "1"
		}
		return 0, nil, ""
	}
	_, _ = svc.SyncNow(ctx, SyncOptions{Manual: true, TargetDay: "today", ForceConflictOverride: true})
	if _, err := svc.SyncNow(ctx, SyncOptions{Manual: true, TargetDay: "today", ForceConflictOverride: true}); err != nil {
		t.Fatalf("second force override retry failed: %v", err)
	}
	if len(attemptedRevs) != 2 || attemptedRevs[0] != 6 || attemptedRevs[1] != 6 {
		t.Fatalf("expected persisted pending override revision 6 to be resent identically, got %v", attemptedRevs)
	}

	// Advance usage detail lifecycle horizon past yesterday so yesterday is pruned -> must skip upload cleanly.
	dayStartYesterday := time.Date(2026, 6, 14, 0, 0, 0, 0, time.UTC)
	seedUsageEvent(t, repo, "y-pruned", "gpt-5", dayStartYesterday.Add(2*time.Hour), 800, nil, 300, false)
	if _, err := repo.SQL().ExecContext(ctx, `
		INSERT INTO data_lifecycle_state (policy, horizon_ms, deleted_rows, last_run_at_ms)
		VALUES (?, ?, 0, ?)
		ON CONFLICT(policy) DO UPDATE SET horizon_ms = excluded.horizon_ms`,
		repository.LifecycleUsageDetail, dayStartYesterday.Add(24*time.Hour).UnixMilli(), now.UnixMilli(),
	); err != nil {
		t.Fatal(err)
	}
	beforePruned := fake.reportAttempts
	resPruned, err := svc.SyncNow(ctx, SyncOptions{Manual: true, TargetDay: "yesterday"})
	if err != nil || len(resPruned.SkippedDays) != 1 || fake.reportAttempts != beforePruned {
		t.Fatalf("expected pruned yesterday to skip upload without upstream call, res=%+v delta=%d err=%v", resPruned, fake.reportAttempts-beforePruned, err)
	}

	// Background sync must also notice live CPA server_id changes immediately (bypassing GetStatus cache).
	_, _ = svc.GetStatus(ctx)
	serverID = testServerID2
	if _, err := svc.SyncNow(ctx, SyncOptions{Manual: false}); !errors.Is(err, ErrServerIDMismatch) {
		t.Fatalf("expected background sync to detect live server_id change immediately, got %v", err)
	}
}

func TestRankingUpstreamErrorCodeSanitization(t *testing.T) {
	t.Parallel()
	resp := &http.Response{StatusCode: http.StatusBadRequest, Header: http.Header{}}
	up := parseUpstreamError(resp, []byte(`{"error":{"code":"unknown_custom_leak_secret","message":"Bearer sk-secret"}}`), "sk-secret")
	if up.Code != "ranking_upstream_error" {
		t.Fatalf("expected unknown upstream error code to normalize to ranking_upstream_error, got %q", up.Code)
	}
	if strings.Contains(up.Message, "sk-secret") {
		t.Fatalf("expected secret redacted from upstream error message, got %q", up.Message)
	}
	// sanitizeTransportErr must preserve ErrRedirectBlocked and ErrUpstreamRequestFailed sentinels.
	redErr := sanitizeTransportErr(fmt.Errorf("Get: %w: cross-origin", ErrRedirectBlocked))
	if !errors.Is(redErr, ErrRedirectBlocked) {
		t.Fatalf("expected ErrRedirectBlocked preserved, got %v", redErr)
	}
	netErr := sanitizeTransportErr(errors.New("dial tcp timeout Bearer sk-secret"), "sk-secret")
	if !errors.Is(netErr, ErrUpstreamRequestFailed) || strings.Contains(netErr.Error(), "sk-secret") {
		t.Fatalf("expected ErrUpstreamRequestFailed with redaction, got %v", netErr)
	}
}

func TestRankingRegistrationGateSkipsPendingAndAbortsActivationOnGateFailure(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fake := newFakeRankingServer(t)
	now := time.Date(2026, 6, 15, 14, 0, 0, 0, time.UTC)
	serverID := testServerID
	ingestActive := true
	svc, _ := setupTestRankingService(t, fake.server.URL, &now, &serverID, &ingestActive)

	if _, err := svc.StartRegistration(ctx); err != nil {
		t.Fatal(err)
	}
	gateCalls := 0
	fake.completeMode = "pending"
	outPending, err := svc.CompleteRegistrationWithGate(ctx, func(RegisterCompleteResult) error {
		gateCalls++
		return nil
	})
	if err != nil || outPending.Outcome != "pending" || gateCalls != 0 {
		t.Fatalf("pending poll must not invoke activation gate: out=%+v calls=%d err=%v", outPending, gateCalls, err)
	}

	fake.completeMode = "created"
	gateErr := errors.New("audit unavailable")
	if _, err := svc.CompleteRegistrationWithGate(ctx, func(RegisterCompleteResult) error {
		gateCalls++
		return gateErr
	}); !errors.Is(err, gateErr) {
		t.Fatalf("expected gate error, got %v", err)
	}
	if gateCalls != 1 {
		t.Fatalf("expected 1 gate call, got %d", gateCalls)
	}
	st, err := svc.GetStatus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if st.ParticipationState == repository.RankingStateActive || st.ClientID != "" {
		t.Fatalf("seat must not activate when gate fails, got %+v", st)
	}
}

func TestRankingLeaderboardRejectsMismatchedBoardOrPeriod(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/leaderboards/cost/today":
			_, _ = w.Write([]byte(`{"board":"usage","period":"today","start":"2026-06-15","generated_at":"2026-06-15T00:00:00Z","entries":[]}`))
		case "/v1/leaderboards/cost/week":
			_, _ = w.Write([]byte(`{"board":"   ","period":"  ","start":"2026-06-15","generated_at":"2026-06-15T00:00:00Z","entries":[]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	client := NewClient(srv.Client().Transport, 5*time.Second)

	if _, err := client.GetLeaderboard(context.Background(), srv.URL, BoardCost, PeriodToday, ""); !errors.Is(err, ErrUpstreamProtocol) {
		t.Fatalf("expected ErrUpstreamProtocol for mismatched board, got %v", err)
	}
	lb, err := client.GetLeaderboard(context.Background(), srv.URL, BoardCost, PeriodWeek, "")
	if err != nil || lb.Board != BoardCost || lb.Period != PeriodWeek {
		t.Fatalf("expected whitespace-only board/period to default cleanly, got %+v err=%v", lb, err)
	}
}

func TestRankingCodeRabbitHardeningRegressions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// 1. Oversized (100 KiB) HTTP 413 error page preserves HTTP 413 *UpstreamError instead of transport error.
	oversizedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		_, _ = w.Write([]byte(strings.Repeat("x", 100*1024)))
	}))
	t.Cleanup(oversizedSrv.Close)
	client := NewClient(oversizedSrv.Client().Transport, 5*time.Second)
	_, err := client.PutDailyReport(ctx, oversizedSrv.URL, "writer-secret-token", "2026-06-15", 1, []byte(`{"schema_version":1,"revision":"1","items":[]}`))
	var upErr *UpstreamError
	if !errors.As(err, &upErr) || upErr.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected *UpstreamError with HTTP 413 on oversized error body, got %v", err)
	}

	// 1a. An avatar must carry the image its RIFF header declares, and an origin names its default port.
	headerOnly := []byte{'R', 'I', 'F', 'F', 0x04, 0x00, 0x00, 0x00, 'W', 'E', 'B', 'P'}
	overlongChunk := append([]byte(nil), minimalWebP...)
	overlongChunk[16] = 0x0e
	// A whole image chunk followed by a chunk that declares bytes the body does not hold.
	truncatedTail := append(append([]byte(nil), minimalWebP...), 'J', 'U', 'N', 'K', 0x04, 0x00, 0x00, 0x00)
	binary.LittleEndian.PutUint32(truncatedTail[4:8], uint32(len(truncatedTail)-8))
	if !isValidWebP(minimalWebP) || isValidWebP(headerOnly) || isValidWebP(minimalWebP[:len(minimalWebP)-4]) || isValidWebP(overlongChunk) || isValidWebP(truncatedTail) {
		t.Fatal("expected the complete WebP accepted and header-only, truncated, overlong-chunk or truncated-tail payloads refused")
	}
	// 1b. Only GitHub's canonical account avatar URL is read, and the proxy asks for its own size.
	for raw, want := range map[string]GitHubAvatarRef{
		"https://avatars.githubusercontent.com/u/9919":     {UserID: "9919"},
		"https://avatars.githubusercontent.com/u/9919?v=4": {UserID: "9919", Version: "4"},
	} {
		if got, ok := ParseGitHubAvatarURL(raw); !ok || got != want || got.String() != raw {
			t.Fatalf("ParseGitHubAvatarURL(%q) = %+v, %v", raw, got, ok)
		}
	}
	for _, raw := range []string{
		"http://avatars.githubusercontent.com/u/9919",
		"https://avatars.githubusercontent.com.evil.test/u/9919",
		"https://user@avatars.githubusercontent.com/u/9919",
		"https://avatars.githubusercontent.com/u/0",
		"https://avatars.githubusercontent.com/u/9919/../1",
		"https://avatars.githubusercontent.com/u/9919?s=4000",
		"https://avatars.githubusercontent.com/u/9919?v=4&s=1",
		"https://avatars.githubusercontent.com/u/9919#v=4",
		"https://avatars.githubusercontent.com/in/15368",
	} {
		if _, ok := ParseGitHubAvatarURL(raw); ok {
			t.Fatalf("expected %q refused", raw)
		}
	}
	var pngAvatar bytes.Buffer
	if err := png.Encode(&pngAvatar, image.NewGray(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	var avatarQuery string
	var avatarFetches atomic.Int32
	githubSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		avatarQuery = r.URL.RequestURI()
		avatarFetches.Add(1)
		switch r.URL.Path {
		case "/u/9919":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write(pngAvatar.Bytes())
		case "/u/7":
			_, _ = w.Write([]byte("<svg xmlns='http://www.w3.org/2000/svg'/>"))
		case "/u/6":
			_, _ = w.Write(minimalWebP)
		case "/u/5":
			_, _ = w.Write(pngAvatar.Bytes()[:pngAvatar.Len()-16])
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(githubSrv.Close)
	githubClient := NewClient(githubSrv.Client().Transport, 5*time.Second)
	githubClient.githubAvatarOrigin = githubSrv.URL
	avatar, err := githubClient.GetGitHubAvatar(ctx, GitHubAvatarRef{UserID: "9919", Version: "4"})
	if err != nil || avatar.ContentType != "image/png" || avatarQuery != "/u/9919?s=112&v=4" {
		t.Fatalf("expected a sniffed PNG fetched at the proxy size, got %q from %q err=%v", avatar.ContentType, avatarQuery, err)
	}
	for _, userID := range []string{"7", "6", "5"} {
		if _, err := githubClient.GetGitHubAvatar(ctx, GitHubAvatarRef{UserID: userID}); !errors.Is(err, ErrUpstreamProtocol) {
			t.Fatalf("expected avatar %s refused as not a whole PNG, JPEG or GIF, got %v", userID, err)
		}
	}
	if _, err := githubClient.GetGitHubAvatar(ctx, GitHubAvatarRef{UserID: "8"}); !errors.As(err, &upErr) || upErr.StatusCode != http.StatusNotFound {
		t.Fatalf("expected a missing avatar reported as upstream 404, got %v", err)
	}
	// Only a versioned avatar is kept: GitHub changes the version whenever the image changes.
	avatarNow := time.Date(2026, 6, 15, 14, 0, 0, 0, time.UTC)
	avatarServerID, avatarIngest := testServerID, true
	avatarSvc, _ := setupTestRankingService(t, githubSrv.URL, &avatarNow, &avatarServerID, &avatarIngest)
	avatarSvc.client.githubAvatarOrigin = githubSrv.URL
	avatarFetches.Store(0)
	for _, ref := range []GitHubAvatarRef{{UserID: "9919", Version: "4"}, {UserID: "9919", Version: "4"}, {UserID: "9919"}, {UserID: "9919"}} {
		if _, err := avatarSvc.GetGitHubAvatar(ctx, ref); err != nil {
			t.Fatalf("GetGitHubAvatar(%+v): %v", ref, err)
		}
	}
	if got := avatarFetches.Load(); got != 3 {
		t.Fatalf("expected the versioned avatar fetched once and the unversioned one each time, got %d fetches", got)
	}
	if err := validateAuthorizeURL("https://rank.example:443", "https://rank.example/auth/github?state=1"); err != nil {
		t.Fatalf("expected the default port to match an origin that omits it: %v", err)
	}
	if err := validateAuthorizeURL("https://rank.example", "https://rank.example:8443/auth/github"); err == nil {
		t.Fatal("expected a different port to be refused")
	}

	// 1b. StartRegistration rejects authorize_url echoing the writer secret, plainly or percent-encoded.
	percentEncoded := func(value string) string {
		var encoded strings.Builder
		for _, b := range []byte(value) {
			fmt.Fprintf(&encoded, "%%%02X", b)
		}
		return encoded.String()
	}
	malformedTail := func(value string) string { return percentEncoded(value) + "&unused=%ZZ" }
	for _, encode := range []func(string) string{func(value string) string { return value }, percentEncoded, malformedTail} {
		echoStartSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			secret := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{
				"request_id":    "req-leak",
				"authorize_url": "http://" + r.Host + "/auth/github?token=" + encode(secret),
			})
		}))
		t.Cleanup(echoStartSrv.Close)
		echoStartClient := NewClient(echoStartSrv.Client().Transport, 5*time.Second)
		if _, startErr := echoStartClient.StartRegistration(ctx, echoStartSrv.URL, "writer-secret-token", testServerID); !errors.Is(startErr, ErrUpstreamProtocol) {
			t.Fatalf("expected ErrUpstreamProtocol when start response echoes writer secret, got %v", startErr)
		}
	}

	// 1c. Plaintext http://localhost:<port> dials a 127.0.0.1 listener cleanly even on dual-stack hosts.
	localhostSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"board":"cost","period":"today","start":"2026-06-15","generated_at":"2026-06-15T00:00:00Z","entries":[]}`))
	}))
	t.Cleanup(localhostSrv.Close)
	_, port, splitErr := net.SplitHostPort(localhostSrv.Listener.Addr().String())
	if splitErr != nil {
		t.Fatal(splitErr)
	}
	localhostClient := NewClient(localhostSrv.Client().Transport, 5*time.Second)
	if _, lhErr := localhostClient.GetLeaderboard(ctx, "http://localhost:"+port, BoardCost, PeriodToday, ""); lhErr != nil {
		t.Fatalf("expected http://localhost:%s to dial 127.0.0.1 listener cleanly, got %v", port, lhErr)
	}

	// 2. beforePoll aborts BEFORE any upstream register/complete HTTP request is sent.
	var completeHits int
	echoSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/clients/register/start":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{
				"request_id":    "req-gate-1",
				"authorize_url": "http://" + r.Host + "/auth/github?request_id=req-gate-1",
			})
		case "/v1/clients/register/complete":
			completeHits++
			secret := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			// Echo the Bearer credential inside display_name!
			_ = json.NewEncoder(w).Encode(map[string]string{
				"client_id":    "88",
				"display_name": "leaked-" + secret,
				"avatar_id":    "1",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(echoSrv.Close)
	now := time.Date(2026, 6, 15, 14, 0, 0, 0, time.UTC)
	serverID := testServerID
	ingestActive := true
	svc, repo := setupTestRankingService(t, echoSrv.URL, &now, &serverID, &ingestActive)

	// 3. GetStatus skips usage_events aggregation while not_joined.
	seedUsageEvent(t, repo, "nj-1", "gpt-5", now.Add(-time.Hour), 1000, nil, 300, false)
	stNotJoined, err := svc.GetStatus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if stNotJoined.Today.LocalRequests != 0 || stNotJoined.Today.LocalTokens != 0 {
		t.Fatalf("expected not_joined GetStatus to skip full daily usage scan, got %+v", stNotJoined.Today)
	}

	if _, err := svc.StartRegistration(ctx); err != nil {
		t.Fatal(err)
	}
	pollGateErr := errors.New("pre-poll audit failed")
	if _, err := svc.CompleteRegistrationWithGates(ctx, func(reqID string) error {
		if reqID != "req-gate-1" {
			t.Fatalf("unexpected reqID %q", reqID)
		}
		return pollGateErr
	}, nil); !errors.Is(err, pollGateErr) {
		t.Fatalf("expected pollGateErr, got %v", err)
	}
	if completeHits != 0 {
		t.Fatalf("beforePoll failure must abort BEFORE upstream HTTP request, hits=%d", completeHits)
	}

	// 4. Successful profile echoing writer secret in display_name is rejected BEFORE activation gate or save.
	activateCalled := false
	_, err = svc.CompleteRegistrationWithGates(ctx, nil, func(RegisterCompleteResult) error {
		activateCalled = true
		return nil
	})
	if !errors.Is(err, ErrUpstreamProtocol) || activateCalled {
		t.Fatalf("expected echoed writer credential rejected with ErrUpstreamProtocol before gate, err=%v activateCalled=%v", err, activateCalled)
	}
	cfg, _ := repo.GetRankingConfig(ctx)
	if cfg.DisplayName != "" || cfg.ClientID != "" {
		t.Fatalf("echoed credential must never be stored in config, got %+v", cfg)
	}

	// 5. SummarizeRankingModels matches BuildDailyReport uncapped totals.
	aggs := []repository.RankingModelAggregate{
		{Model: "provider/gpt-5", TotalTokens: 1000, InputTokens: 600, OutputTokens: 400, RequestCount: 3, SuccessCount: 3},
		{Model: "GPT-5", TotalTokens: 500, InputTokens: 300, OutputTokens: 200, RequestCount: 2, SuccessCount: 2},
		{Model: "unknown", TotalTokens: 999, RequestCount: 1},
	}
	built, err := BuildDailyReport(aggs, 1)
	if err != nil {
		t.Fatal(err)
	}
	reqs, toks, mods := SummarizeRankingModels(aggs)
	if reqs != built.SourceTotalRequests || toks != built.SourceTotalTokens || mods != built.ModelCount {
		t.Fatalf("SummarizeRankingModels (%d,%d,%d) != BuildDailyReport (%d,%d,%d)", reqs, toks, mods, built.SourceTotalRequests, built.SourceTotalTokens, built.ModelCount)
	}
}

func TestRankingUnsavedConflictHoldBlocksResendUntilPersisted(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fake := newFakeRankingServer(t)
	now := time.Date(2026, 6, 15, 14, 0, 0, 0, time.UTC)
	serverID := testServerID
	ingestActive := true
	svc, repo := setupTestRankingService(t, fake.server.URL, &now, &serverID, &ingestActive)

	if _, err := svc.StartRegistration(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CompleteRegistration(ctx); err != nil {
		t.Fatal(err)
	}
	seedUsageEvent(t, repo, "c-1", "gpt-5", now.Add(-time.Hour), 1000, nil, 300, false)
	if _, err := svc.SyncNow(ctx, SyncOptions{Manual: true, TargetDay: "today"}); err != nil {
		t.Fatal(err)
	}

	// Seed an unsaved conflict hold directly as if 409 hold persistence failed while DB still has a pending payload.
	remoteRev := int64(7)
	holdKey := fake.server.URL + "|" + testServerID + "|2026-06-15"
	svc.unsavedConflictHolds[holdKey] = repository.RankingDayState{
		UTCDay:                 "2026-06-15",
		ServiceURL:             fake.server.URL,
		ServerID:               testServerID,
		CommittedRevision:      1,
		RemoteConflictRevision: &remoteRev,
		LastStatus:             repository.RankingDayConflict,
		LastErrorCode:          "revision_conflict",
		LastErrorMessage:       "conflict",
		UpdatedAtMS:            now.UnixMilli(),
	}
	// Put a stale pending payload in DB that must NOT be replayed.
	staleRev := int64(2)
	if err := repo.UpsertRankingDayState(ctx, repository.RankingDayState{
		UTCDay:             "2026-06-15",
		ServiceURL:         fake.server.URL,
		ServerID:           testServerID,
		PendingRevision:    &staleRev,
		PendingDigest:      "stale",
		PendingPayloadJSON: `{"schema_version":1,"revision":"2","items":[]}`,
		CommittedRevision:  1,
		LastStatus:         repository.RankingDayRetrying,
		UpdatedAtMS:        now.UnixMilli(),
	}, now); err != nil {
		t.Fatal(err)
	}

	before := fake.reportAttempts
	res, err := svc.SyncNow(ctx, SyncOptions{Manual: false, TargetDay: "today"})
	if err != nil {
		t.Fatalf("SyncNow after unsaved hold: %v", err)
	}
	if fake.reportAttempts != before || len(res.SkippedDays) != 1 {
		t.Fatalf("unsaved conflict hold must persist and block resend without hitting upstream: delta=%d res=%+v", fake.reportAttempts-before, res)
	}
	persisted, found, err := repo.GetRankingDayState(ctx, "2026-06-15")
	if err != nil || !found || persisted.LastStatus != repository.RankingDayConflict || persisted.PendingRevision != nil {
		t.Fatalf("expected conflict hold persisted with pending cleared, got %+v found=%v err=%v", persisted, found, err)
	}
}

// leaderboardGate is a ranking upstream that decides each leaderboard answer when the request
// arrives, then holds it until the test releases it, so overlapping revalidations can be made to
// answer in any order.
type leaderboardGate struct {
	mu       sync.Mutex
	etag     string
	metric   string
	calls    atomic.Int32
	arrivals chan leaderboardArrival
}

type leaderboardArrival struct {
	ifNoneMatch string
	release     chan struct{}
}

func newLeaderboardGate(t *testing.T) (*leaderboardGate, string) {
	t.Helper()
	gate := &leaderboardGate{etag: `"ranking-one"`, metric: "100", arrivals: make(chan leaderboardArrival)}
	shutdown := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gate.calls.Add(1)
		gate.mu.Lock()
		etag, metric := gate.etag, gate.metric
		gate.mu.Unlock()
		arrival := leaderboardArrival{ifNoneMatch: r.Header.Get("If-None-Match"), release: make(chan struct{})}
		// A read the test did not start answers at once instead of hanging the server.
		select {
		case gate.arrivals <- arrival:
			select {
			case <-arrival.release:
			case <-shutdown:
			}
		case <-shutdown:
		case <-time.After(2 * time.Second):
		}
		w.Header().Set("ETag", etag)
		if arrival.ifNoneMatch == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(LeaderboardResponse{
			Board: BoardCost, Period: PeriodToday, Start: "2026-06-15", GeneratedAt: "2026-06-15T12:00:00Z",
			Entries: []LeaderboardEntry{{Rank: 1, ClientID: "7", DisplayName: "Runner", AvatarID: "1", Metric: metric}},
		})
	}))
	t.Cleanup(func() {
		close(shutdown)
		srv.Close()
	})
	return gate, srv.URL
}

func (g *leaderboardGate) publish(etag, metric string) {
	g.mu.Lock()
	g.etag, g.metric = etag, metric
	g.mu.Unlock()
}

type leaderboardResult struct {
	board LeaderboardResponse
	err   error
}

// start begins a revalidation and returns once its request has reached the upstream.
func (g *leaderboardGate) start(t *testing.T, svc *Service, force bool, wantIfNoneMatch string) (chan struct{}, chan leaderboardResult) {
	t.Helper()
	done := make(chan leaderboardResult, 1)
	go func() {
		board, _, err := svc.GetLeaderboard(context.Background(), BoardCost, PeriodToday, force)
		done <- leaderboardResult{board, err}
	}()
	var arrival leaderboardArrival
	select {
	case arrival = <-g.arrivals:
	case got := <-done:
		t.Fatalf("revalidation answered without reaching the upstream: %+v err=%v", got.board, got.err)
	}
	if arrival.ifNoneMatch != wantIfNoneMatch {
		t.Fatalf("If-None-Match = %q, want %q", arrival.ifNoneMatch, wantIfNoneMatch)
	}
	return arrival.release, done
}

func requireLeaderboard(t *testing.T, label string, got leaderboardResult, wantMetric, wantETag string) {
	t.Helper()
	if got.err != nil || len(got.board.Entries) != 1 || got.board.Entries[0].Metric != wantMetric || got.board.ETag != wantETag {
		t.Fatalf("%s: got %+v err=%v, want metric %s etag %s", label, got.board, got.err, wantMetric, wantETag)
	}
}

func TestRankingLeaderboardRevalidationsAnsweringOutOfOrderKeepTheNewestCopy(t *testing.T) {
	t.Parallel()
	setup := func(t *testing.T) (*leaderboardGate, *Service, *time.Time) {
		t.Helper()
		gate, url := newLeaderboardGate(t)
		now := time.Date(2026, 6, 15, 14, 0, 0, 0, time.UTC)
		serverID, ingestActive := testServerID, true
		svc, _ := setupTestRankingService(t, url, &now, &serverID, &ingestActive)
		release, done := gate.start(t, svc, false, "")
		close(release)
		requireLeaderboard(t, "warm", <-done, "100", `"ranking-one"`)
		return gate, svc, &now
	}
	cachedRead := func(t *testing.T, gate *leaderboardGate, svc *Service, wantMetric, wantETag string, wantCalls int32) {
		t.Helper()
		board, _, err := svc.GetLeaderboard(context.Background(), BoardCost, PeriodToday, false)
		requireLeaderboard(t, "cached read", leaderboardResult{board, err}, wantMetric, wantETag)
		if calls := gate.calls.Load(); calls != wantCalls {
			t.Fatalf("upstream reads = %d, want %d", calls, wantCalls)
		}
	}

	t.Run("late 304 after a newer 200", func(t *testing.T) {
		gate, svc, _ := setup(t)
		releaseA, doneA := gate.start(t, svc, true, `"ranking-one"`)
		gate.publish(`"ranking-two"`, "200")
		releaseB, doneB := gate.start(t, svc, true, `"ranking-one"`)
		close(releaseB)
		requireLeaderboard(t, "fresh 200", <-doneB, "200", `"ranking-two"`)
		close(releaseA)
		requireLeaderboard(t, "late 304", <-doneA, "200", `"ranking-two"`)
		cachedRead(t, gate, svc, "200", `"ranking-two"`, 3)
	})

	t.Run("late older 200 after a newer 200", func(t *testing.T) {
		gate, svc, _ := setup(t)
		gate.publish(`"ranking-two"`, "200")
		releaseA, doneA := gate.start(t, svc, true, `"ranking-one"`)
		gate.publish(`"ranking-three"`, "300")
		releaseB, doneB := gate.start(t, svc, true, `"ranking-one"`)
		close(releaseB)
		requireLeaderboard(t, "fresh 200", <-doneB, "300", `"ranking-three"`)
		close(releaseA)
		<-doneA
		cachedRead(t, gate, svc, "300", `"ranking-three"`, 3)
	})

	t.Run("304 in order renews the cached copy", func(t *testing.T) {
		gate, svc, now := setup(t)
		*now = now.Add(defaultLeaderboardTTL * 2 / 3)
		release, done := gate.start(t, svc, true, `"ranking-one"`)
		close(release)
		requireLeaderboard(t, "304", <-done, "100", `"ranking-one"`)
		// Past the first fetch's lifetime, inside the renewed one.
		*now = now.Add(defaultLeaderboardTTL * 2 / 3)
		cachedRead(t, gate, svc, "100", `"ranking-one"`, 2)
	})

	t.Run("earlier 200 still supersedes a concurrent 304 for the old copy", func(t *testing.T) {
		gate, svc, now := setup(t)
		*now = now.Add(5 * time.Second)
		gate.publish(`"ranking-two"`, "200")
		releaseA, doneA := gate.start(t, svc, true, `"ranking-one"`)
		gate.publish(`"ranking-one"`, "100")
		releaseB, doneB := gate.start(t, svc, true, `"ranking-one"`)
		close(releaseB)
		requireLeaderboard(t, "concurrent 304", <-doneB, "100", `"ranking-one"`)
		close(releaseA)
		requireLeaderboard(t, "newer 200", <-doneA, "200", `"ranking-two"`)
		cachedRead(t, gate, svc, "200", `"ranking-two"`, 3)
	})

	t.Run("a revalidation started before the cache was cleared does not refill it", func(t *testing.T) {
		gate, svc, _ := setup(t)
		gate.publish(`"ranking-two"`, "200")
		release, done := gate.start(t, svc, true, `"ranking-one"`)
		svc.invalidateLeaderboardCache()
		close(release)
		requireLeaderboard(t, "in-flight 200", <-done, "200", `"ranking-two"`)
		release, done = gate.start(t, svc, false, "")
		close(release)
		requireLeaderboard(t, "read after clearing", <-done, "200", `"ranking-two"`)
	})
}

func TestRankingSingleflightAndAvatarLRUCache(t *testing.T) {
	t.Parallel()
	gate, url := newLeaderboardGate(t)
	now := time.Date(2026, 6, 15, 14, 0, 0, 0, time.UTC)
	serverID, ingestActive := testServerID, true
	svc, _ := setupTestRankingService(t, url, &now, &serverID, &ingestActive)

	// Multiple concurrent cold callers collapse into a single upstream request.
	const callers = 8
	results := make(chan leaderboardResult, callers)
	for range callers {
		go func() {
			snap, _, err := svc.GetLeaderboardSnapshot(context.Background(), BoardCost, PeriodToday, false)
			var lb LeaderboardResponse
			if snap != nil {
				lb = snap.Data
			}
			results <- leaderboardResult{lb, err}
		}()
	}
	arrival := <-gate.arrivals
	close(arrival.release)
	for range callers {
		requireLeaderboard(t, "singleflight caller", <-results, "100", `"ranking-one"`)
	}
	if calls := gate.calls.Load(); calls != 1 {
		t.Fatalf("concurrent cold callers triggered %d upstream fetches, want 1", calls)
	}

	// A cache invalidation separates singleflight generations so a post-invalidation caller
	// starts a new upstream fetch instead of joining an older pre-invalidation flight.
	svc.invalidateLeaderboardCache()
	gate.publish(`"ranking-stale"`, "150")
	staleDone := make(chan leaderboardResult, 1)
	go func() {
		snap, _, err := svc.GetLeaderboardSnapshot(context.Background(), BoardCost, PeriodToday, false)
		var lb LeaderboardResponse
		if snap != nil {
			lb = snap.Data
		}
		staleDone <- leaderboardResult{lb, err}
	}()
	staleArrival := <-gate.arrivals
	svc.invalidateLeaderboardCache()
	gate.publish(`"ranking-fresh"`, "250")
	freshDone := make(chan leaderboardResult, 1)
	go func() {
		snap, _, err := svc.GetLeaderboardSnapshot(context.Background(), BoardCost, PeriodToday, false)
		var lb LeaderboardResponse
		if snap != nil {
			lb = snap.Data
		}
		freshDone <- leaderboardResult{lb, err}
	}()
	freshArrival := <-gate.arrivals
	close(freshArrival.release)
	requireLeaderboard(t, "post-invalidation caller", <-freshDone, "250", `"ranking-fresh"`)
	close(staleArrival.release)
	<-staleDone

	// Avatar LRU cache evicts the least-recently-used entry instead of wiping the whole cache.
	lru := newAvatarLRUCache(2, 1024)
	lru.Set("a", AvatarImage{Data: []byte("aaa")})
	lru.Set("b", AvatarImage{Data: []byte("bbb")})
	if _, ok := lru.Get("a"); !ok {
		t.Fatal("expected key a in LRU")
	}
	lru.Set("c", AvatarImage{Data: []byte("ccc")})
	if _, ok := lru.Get("b"); ok {
		t.Fatal("expected least-recently-used key b to be evicted")
	}
	if _, ok := lru.Get("a"); !ok {
		t.Fatal("expected recently accessed key a to stay cached")
	}
	if _, ok := lru.Get("c"); !ok {
		t.Fatal("expected newly inserted key c to stay cached")
	}

	// ComputeSnapshotVersion changes when standings change even if generated_at is omitted or reused.
	baseLB := LeaderboardResponse{
		Board: BoardUsage, Period: PeriodToday, Start: "2026-06-15", GeneratedAt: "",
		Entries: []LeaderboardEntry{
			{Rank: 1, ClientID: "a", DisplayName: "Alpha", Metric: "100"},
			{Rank: 2, ClientID: "b", DisplayName: "Beta", Metric: "50"},
		},
	}
	v1 := ComputeSnapshotVersion(baseLB)
	v1Again := ComputeSnapshotVersion(baseLB)
	if v1 == "" || v1 != v1Again {
		t.Fatalf("expected stable non-empty snapshot version, got %q / %q", v1, v1Again)
	}
	changedLB := baseLB
	changedLB.Entries = []LeaderboardEntry{
		{Rank: 1, ClientID: "b", DisplayName: "Beta", Metric: "50"},
	}
	if v2 := ComputeSnapshotVersion(changedLB); v2 == v1 {
		t.Fatalf("expected snapshot version to change when standings change with empty generated_at, got %q", v2)
	}
}

func BenchmarkRankingLeaderboardSnapshotWarm(b *testing.B) {
	entries := make([]LeaderboardEntry, 2000)
	for i := range entries {
		entries[i] = LeaderboardEntry{
			Rank:             i + 1,
			ClientID:         strconv.Itoa(10000 + i),
			DisplayName:      fmt.Sprintf("Participant-%04d", i+1),
			AvatarID:         strconv.Itoa((i % 12) + 1),
			ReportingClients: []string{"oh-my-cpa"},
			Metric:           strconv.Itoa((2000 - i) * 1234567),
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("ETag", `"bench-etag"`)
		_ = json.NewEncoder(w).Encode(LeaderboardResponse{
			Board: BoardUsage, Period: PeriodToday, Start: "2026-06-15", GeneratedAt: "2026-06-15T12:00:00Z",
			Entries: entries,
		})
	}))
	defer srv.Close()

	ctx := context.Background()
	db, err := repository.Open(ctx, fmt.Sprintf("file:omc_ranking_bench_%d?mode=memory&cache=shared", rankingTestDBCounter.Add(1)))
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()
	repo := repository.New(db)
	now := time.Date(2026, 6, 15, 14, 0, 0, 0, time.UTC)
	svc, err := NewService(Options{
		Repo:       repo,
		ServiceURL: srv.URL,
		Now:        func() time.Time { return now },
	})
	if err != nil {
		b.Fatal(err)
	}
	if _, _, err := svc.GetLeaderboardSnapshot(ctx, BoardUsage, PeriodToday, false); err != nil {
		b.Fatal(err)
	}

	b.ResetTimer()
	b.ReportAllocs()
	for b.Loop() {
		snap, _, err := svc.GetLeaderboardSnapshot(ctx, BoardUsage, PeriodToday, false)
		if err != nil || len(snap.Data.Entries) != 2000 {
			b.Fatalf("unexpected snapshot: err=%v", err)
		}
	}
}
