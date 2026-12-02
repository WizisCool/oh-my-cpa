package demo

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/ranking"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
)

const (
	demoRankingSeatClientID    = "104"
	demoRankingSeatDisplayName = "Demo Studio"
	demoRankingSeatAvatarID    = "4"
)

type demoSeatSeed struct {
	clientID    string
	displayName string
	avatarID    string
	// clients are the management panels the seat reports through, in the service's lexical order.
	clients     []string
	tokensDay   int64
	requestsDay int64
	successPct  float64
	cachePct    float64
	ttftMS      float64
	latencyMS   float64
}

var (
	omcOnly      = []string{ranking.ReportingClient}
	keeperOnly   = []string{"keeper"}
	ecpaOnly     = []string{"easy-cliproxyapi"}
	omcAndKeeper = []string{"keeper", ranking.ReportingClient}
	// A panel the console has no mark for reads as its own slug.
	selfBuilt = []string{"homelab-panel"}
)

var demoSeats = []demoSeatSeed{
	{clientID: "101", displayName: "Atlas Gateway", avatarID: "1", clients: omcAndKeeper, tokensDay: 842_500_000, requestsDay: 4820, successPct: 99.65, cachePct: 74.20, ttftMS: 245.40, latencyMS: 1420.50},
	{clientID: "102", displayName: "Northwind Lab", avatarID: "2", clients: keeperOnly, tokensDay: 615_200_000, requestsDay: 3910, successPct: 99.41, cachePct: 68.80, ttftMS: 280.10, latencyMS: 1680.00},
	{clientID: "103", displayName: "Kestrel Mesh", avatarID: "3", clients: omcOnly, tokensDay: 504_800_000, requestsDay: 3120, successPct: 99.78, cachePct: 79.10, ttftMS: 212.80, latencyMS: 1190.40},
	{clientID: demoRankingSeatClientID, displayName: demoRankingSeatDisplayName, avatarID: demoRankingSeatAvatarID, clients: omcOnly, tokensDay: 389_400_000, requestsDay: 2640, successPct: 99.18, cachePct: 71.40, ttftMS: 268.50, latencyMS: 1540.20},
	{clientID: "105", displayName: "Meridian Ops", avatarID: "5", clients: ecpaOnly, tokensDay: 312_900_000, requestsDay: 2190, successPct: 98.95, cachePct: 62.50, ttftMS: 318.20, latencyMS: 1890.00},
	{clientID: "106", displayName: "Solstice Proxy", avatarID: "6", clients: omcOnly, tokensDay: 248_100_000, requestsDay: 1840, successPct: 99.52, cachePct: 81.60, ttftMS: 194.60, latencyMS: 1120.80},
	{clientID: "107", displayName: "Harbor Compute", avatarID: "7", clients: selfBuilt, tokensDay: 194_600_000, requestsDay: 1420, successPct: 98.40, cachePct: 58.30, ttftMS: 356.00, latencyMS: 2150.40},
	{clientID: "108", displayName: "Canopy Agents", avatarID: "8", clients: omcOnly, tokensDay: 146_300_000, requestsDay: 1120, successPct: 99.10, cachePct: 66.90, ttftMS: 295.70, latencyMS: 1710.00},
	{clientID: "109", displayName: "Cobalt Foundry", avatarID: "9", clients: keeperOnly, tokensDay: 108_700_000, requestsDay: 890, successPct: 97.90, cachePct: 52.10, ttftMS: 410.30, latencyMS: 2380.60},
	{clientID: "110", displayName: "Linden Cluster", avatarID: "10", clients: omcOnly, tokensDay: 78_500_000, requestsDay: 640, successPct: 99.25, cachePct: 64.00, ttftMS: 262.90, latencyMS: 1495.00},
}

// RankingStatus returns a deterministic read-only status snapshot for demo mode.
func RankingStatus(nowUTC time.Time) ranking.Status {
	nowUTC = nowUTC.UTC()
	today := nowUTC.Format("2006-01-02")
	yesterday := nowUTC.AddDate(0, 0, -1).Format("2006-01-02")
	syncMS := nowUTC.Add(-4 * time.Minute).UnixMilli()
	ySyncMS := nowUTC.Add(-6 * time.Hour).UnixMilli()
	return ranking.Status{
		ServiceURL:         ranking.DefaultServiceURL,
		IsDefaultService:   true,
		ParticipationState: repository.RankingStateActive,
		ReportingEnabled:   true,
		HasCredential:      true,
		ClientID:           demoRankingSeatClientID,
		DisplayName:        demoRankingSeatDisplayName,
		AvatarID:           demoRankingSeatAvatarID,
		BoundServerID:      fixtureCPAServerID,
		CPAServerID:        fixtureCPAServerID,
		CPAServerIDChecked: true,
		ServerIDMatched:    true,
		UsageIngestActive:  true,
		LastSyncAtMS:       &syncMS,
		Today: ranking.DaySyncStatus{
			UTCDay:            today,
			Status:            repository.RankingDaySynced,
			CommittedRevision: 18,
			CommittedRequests: 2640,
			CommittedTokens:   389_400_000,
			CommittedModels:   5,
			CommittedAtMS:     &syncMS,
			LocalRequests:     2640,
			LocalTokens:       389_400_000,
			LocalModels:       5,
			LocalSource:       "usage_events",
			LastAttemptAtMS:   &syncMS,
		},
		Yesterday: ranking.DaySyncStatus{
			UTCDay:            yesterday,
			Status:            repository.RankingDaySynced,
			CommittedRevision: 42,
			CommittedRequests: 2910,
			CommittedTokens:   418_700_000,
			CommittedModels:   5,
			CommittedAtMS:     &ySyncMS,
			LocalRequests:     2910,
			LocalTokens:       418_700_000,
			LocalModels:       5,
			LocalSource:       "usage_events",
			LastAttemptAtMS:   &ySyncMS,
		},
		ConfigRevision: 1,
		IsDemo:         true,
	}
}

// RankingLeaderboard returns a deterministic offline fixture for any supported board and period.
func RankingLeaderboard(board, period string, nowUTC time.Time) (ranking.LeaderboardResponse, string) {
	nowUTC = nowUTC.UTC()
	start, end := demoPeriodBounds(period, nowUTC)
	scale := demoPeriodMultiplier(period)
	genAt := nowUTC.Truncate(5 * time.Minute).Format(time.RFC3339)

	type scoredRow struct {
		seed    demoSeatSeed
		tokens  int64
		reqs    int64
		score   float64
		cache   float64
		success float64
		ttft    float64
		latency float64
	}

	rows := make([]scoredRow, 0, len(demoSeats))
	for i, s := range demoSeats {
		// Subtle deterministic per-period drift so switching periods changes ordering realistically.
		drift := 1.0 + float64((i+len(period))%5-2)*0.03
		tokens := int64(math.Round(float64(s.tokensDay) * scale * drift))
		reqs := int64(math.Round(float64(s.requestsDay) * scale * drift))
		cache := math.Min(98.5, math.Max(15.0, s.cachePct+float64((len(period)+i)%3-1)*0.6))
		success := math.Min(99.95, math.Max(92.0, s.successPct))
		ttft := math.Max(80.0, s.ttftMS+float64((len(period)+i)%3-1)*4.5)
		latency := math.Max(400.0, s.latencyMS+float64((len(period)+i)%3-1)*18.0)
		// Approximate overall composite score (0-100).
		usagePts := 40.0 * float64(len(demoSeats)-i) / float64(len(demoSeats))
		relPts := 30.0 * (success / 100.0) * 0.96
		cachePts := 20.0 * (cache / 100.0)
		ttftPts := 10.0 * (1.0 / (1.0 + ttft/275.0))
		overall := math.Round((usagePts+relPts+cachePts+ttftPts)*100) / 100
		rows = append(rows, scoredRow{
			seed: s, tokens: tokens, reqs: reqs, score: overall,
			cache: math.Round(cache*100) / 100, success: math.Round(success*100) / 100,
			ttft: math.Round(ttft*100) / 100, latency: math.Round(latency*100) / 100,
		})
	}

	switch board {
	case ranking.BoardUsage:
		sort.Slice(rows, func(i, j int) bool { return rows[i].tokens > rows[j].tokens })
	case ranking.BoardCache:
		sort.Slice(rows, func(i, j int) bool { return rows[i].cache > rows[j].cache })
	case ranking.BoardSuccess:
		sort.Slice(rows, func(i, j int) bool { return rows[i].success > rows[j].success })
	case ranking.BoardTTFT:
		sort.Slice(rows, func(i, j int) bool { return rows[i].ttft < rows[j].ttft })
	default:
		board = ranking.BoardOverall
		sort.Slice(rows, func(i, j int) bool { return rows[i].score > rows[j].score })
	}

	entries := make([]ranking.LeaderboardEntry, 0, len(rows))
	for idx, r := range rows {
		var metric string
		switch board {
		case ranking.BoardUsage:
			metric = strconv.FormatInt(r.tokens, 10)
		case ranking.BoardCache:
			metric = fmt.Sprintf("%.2f", r.cache)
		case ranking.BoardSuccess:
			metric = fmt.Sprintf("%.2f", r.success)
		case ranking.BoardTTFT:
			metric = fmt.Sprintf("%.2f", r.ttft)
		default:
			metric = fmt.Sprintf("%.2f", r.score)
		}
		entry := ranking.LeaderboardEntry{
			Rank:             idx + 1,
			ClientID:         r.seed.clientID,
			DisplayName:      r.seed.displayName,
			AvatarID:         r.seed.avatarID,
			ReportingClients: append([]string{}, r.seed.clients...),
			Metric:           metric,
		}
		if board == ranking.BoardOverall {
			cacheStr := fmt.Sprintf("%.2f", r.cache)
			ttftStr := fmt.Sprintf("%.2f", r.ttft)
			latStr := fmt.Sprintf("%.2f", r.latency)
			entry.Details = &ranking.OverallDetails{
				TotalTokens:   strconv.FormatInt(r.tokens, 10),
				RequestCount:  strconv.FormatInt(r.reqs, 10),
				SuccessRate:   fmt.Sprintf("%.2f", r.success),
				CacheReadRate: &cacheStr,
				TTFTMeanMS:    &ttftStr,
				LatencyMeanMS: &latStr,
			}
		}
		entries = append(entries, entry)
	}

	return ranking.LeaderboardResponse{
		Board:       board,
		Period:      period,
		Start:       start,
		End:         end,
		GeneratedAt: genAt,
		Entries:     entries,
	}, demoRankingSeatClientID
}

// RankingAvatarCatalog returns a deterministic offline avatar catalog for demo mode.
func RankingAvatarCatalog() ranking.AvatarCatalog {
	items := make([]ranking.AvatarCatalogItem, 0, 12)
	for i := 1; i <= 12; i++ {
		items = append(items, ranking.AvatarCatalogItem{
			AvatarID: int64(i),
			Path:     fmt.Sprintf("images/%03d.webp", i),
		})
	}
	return ranking.AvatarCatalog{
		DefaultAvatarID: 1,
		Avatars:         items,
	}
}

// RankingAvatarSVG renders a clean deterministic geometric SVG badge for demo avatars.
func RankingAvatarSVG(avatarID int64) []byte {
	palettes := [][2]string{
		{"#E0F2FE", "#0284C7"},
		{"#DCFCE7", "#15803D"},
		{"#FEF3C7", "#B45309"},
		{"#EDE9FE", "#6D28D9"},
		{"#FCE7F3", "#BE185D"},
		{"#FFEDD5", "#C2410C"},
		{"#CCFBF1", "#0F766E"},
		{"#E0E7FF", "#4338CA"},
		{"#F3E8FF", "#7E22CE"},
		{"#DBEAFE", "#1D4ED8"},
		{"#ECFCCB", "#4D7C0F"},
		{"#FFE4E6", "#BE123C"},
	}
	pair := palettes[(int(avatarID)-1)%len(palettes)]
	if avatarID <= 0 {
		pair = palettes[0]
	}
	svg := fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64" width="64" height="64"><rect width="64" height="64" rx="16" fill="%s"/><circle cx="32" cy="24" r="11" fill="%s"/><path d="M14 54c2-11 10-16 18-16s16 5 18 16" fill="%s"/></svg>`, pair[0], pair[1], pair[1])
	return []byte(svg)
}

func demoPeriodBounds(period string, nowUTC time.Time) (string, *string) {
	today := time.Date(nowUTC.Year(), nowUTC.Month(), nowUTC.Day(), 0, 0, 0, 0, time.UTC)
	fmtDay := func(t time.Time) string { return t.Format("2006-01-02") }
	ptr := func(s string) *string { return &s }
	switch period {
	case ranking.PeriodYesterday:
		return fmtDay(today.AddDate(0, 0, -1)), ptr(fmtDay(today))
	case ranking.PeriodWeek:
		offset := (int(today.Weekday()) + 6) % 7 // Monday = 0
		thisMonday := today.AddDate(0, 0, -offset)
		return fmtDay(thisMonday.AddDate(0, 0, -7)), ptr(fmtDay(thisMonday))
	case ranking.PeriodMonth:
		thisMonth := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, time.UTC)
		return fmtDay(thisMonth.AddDate(0, -1, 0)), ptr(fmtDay(thisMonth))
	case ranking.PeriodYear:
		thisYear := time.Date(today.Year(), 1, 1, 0, 0, 0, 0, time.UTC)
		return fmtDay(thisYear), ptr(fmtDay(thisYear.AddDate(1, 0, 0)))
	case ranking.PeriodAll:
		return "0001-01-01", nil
	default:
		return fmtDay(today), ptr(fmtDay(today.AddDate(0, 0, 1)))
	}
}

func demoPeriodMultiplier(period string) float64 {
	switch period {
	case ranking.PeriodYesterday:
		return 1.08
	case ranking.PeriodWeek:
		return 6.8
	case ranking.PeriodMonth:
		return 28.5
	case ranking.PeriodYear:
		return 142.0
	case ranking.PeriodAll:
		return 240.0
	default:
		return 1.0
	}
}
