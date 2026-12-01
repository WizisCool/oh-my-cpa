package ranking

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
)

const (
	// Upstream ranking reports reject TTFT averages below 1 ms and any duration
	// average above 3,600,000 ms (1 hour) with 422 invalid_report.
	minTTFTAverageMS = 1.0
	maxDurationAvgMS = 3_600_000.0
)

// BuiltReport is a validated, deterministic daily snapshot ready for persistence
// and transmission to PUT /v1/clients/report/{utc_day}.
type BuiltReport struct {
	Payload             ReportPayload
	PayloadJSON         string
	ContentDigest       string
	TotalRequests       int64
	TotalTokens         int64
	SourceTotalRequests int64
	SourceTotalTokens   int64
	ModelCount          int64
	DroppedModels       int
	TruncatedBySize     bool
}

// NormalizePreCatalogModel mirrors upstream's unconditional pre-catalog
// normalization (trim whitespace, strip path prefix through the last '/',
// validate non-empty UTF-8 <= 128 bytes without control characters).
//
// It intentionally does NOT strip thinking/mode suffixes such as "-high" so
// upstream's catalog alias matching (e.g. "gemini-4-carbon-high") stays exact.
func NormalizePreCatalogModel(raw string) (string, bool) {
	name := strings.TrimSpace(raw)
	if slash := strings.LastIndexByte(name, '/'); slash >= 0 {
		name = name[slash+1:]
	}
	if name == "" || strings.EqualFold(name, "unknown") {
		return "", false
	}
	if !utf8.ValidString(name) || len(name) > 128 || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return "", false
	}
	return name, true
}

type mergedModelBucket struct {
	displayName      string
	topTokens        int64
	totalTokens      int64
	inputTokens      int64
	outputTokens     int64
	cacheReadTokens  int64
	cacheWriteTokens int64
	reasoningTokens  int64
	requestCount     int64
	successCount     int64
	ttftSumMS        int64
	ttftSamples      int64
	latencySumMS     int64
	latencySamples   int64
}

// SummarizeRankingModels computes uncapped total requests, tokens, and distinct
// eligible model count without JSON serialization or SHA-256 digest work.
func SummarizeRankingModels(aggregates []repository.RankingModelAggregate) (requests, tokens, modelCount int64) {
	type summaryBucket struct {
		totalTokens      int64
		inputTokens      int64
		outputTokens     int64
		cacheReadTokens  int64
		cacheWriteTokens int64
		reasoningTokens  int64
		requestCount     int64
	}
	merged := make(map[string]*summaryBucket, len(aggregates))
	for _, agg := range aggregates {
		if agg.RequestCount <= 0 {
			continue
		}
		name, ok := NormalizePreCatalogModel(agg.Model)
		if !ok {
			continue
		}
		key := asciiLower(name)
		b := merged[key]
		if b == nil {
			b = &summaryBucket{}
			merged[key] = b
		}
		b.totalTokens = saturatingAdd(b.totalTokens, max(0, agg.TotalTokens))
		b.inputTokens = saturatingAdd(b.inputTokens, max(0, agg.InputTokens))
		b.outputTokens = saturatingAdd(b.outputTokens, max(0, agg.OutputTokens))
		b.cacheReadTokens = saturatingAdd(b.cacheReadTokens, max(0, agg.CacheReadTokens))
		b.cacheWriteTokens = saturatingAdd(b.cacheWriteTokens, max(0, agg.CacheWriteTokens))
		b.reasoningTokens = saturatingAdd(b.reasoningTokens, max(0, agg.ReasoningTokens))
		b.requestCount = saturatingAdd(b.requestCount, max(0, agg.RequestCount))
	}
	for _, b := range merged {
		cacheSum := saturatingAdd(b.cacheReadTokens, b.cacheWriteTokens)
		if b.inputTokens < cacheSum {
			b.inputTokens = cacheSum
		}
		if b.outputTokens < b.reasoningTokens {
			b.outputTokens = b.reasoningTokens
		}
		classified := saturatingAdd(b.inputTokens, b.outputTokens)
		if b.totalTokens < classified {
			b.totalTokens = classified
		}
		requests = saturatingAdd(requests, b.requestCount)
		tokens = saturatingAdd(tokens, b.totalTokens)
	}
	return requests, tokens, int64(len(merged))
}

// BuildDailyReport folds local per-model aggregates into a protocol-compliant
// UTC daily snapshot with deterministic ordering, weighted timing averages,
// content digest (independent of revision), and item/size ceiling enforcement.
func BuildDailyReport(aggregates []repository.RankingModelAggregate, revision int64) (BuiltReport, error) {
	if revision < 0 {
		return BuiltReport{}, fmt.Errorf("invalid report revision %d", revision)
	}
	merged := make(map[string]*mergedModelBucket, len(aggregates))
	for _, agg := range aggregates {
		if agg.RequestCount <= 0 {
			continue
		}
		name, ok := NormalizePreCatalogModel(agg.Model)
		if !ok {
			continue
		}
		key := asciiLower(name)
		bucket := merged[key]
		if bucket == nil {
			bucket = &mergedModelBucket{displayName: name, topTokens: agg.TotalTokens}
			merged[key] = bucket
		} else if agg.TotalTokens > bucket.topTokens || (agg.TotalTokens == bucket.topTokens && name < bucket.displayName) {
			bucket.displayName = name
			bucket.topTokens = agg.TotalTokens
		}
		bucket.totalTokens = saturatingAdd(bucket.totalTokens, max(0, agg.TotalTokens))
		bucket.inputTokens = saturatingAdd(bucket.inputTokens, max(0, agg.InputTokens))
		bucket.outputTokens = saturatingAdd(bucket.outputTokens, max(0, agg.OutputTokens))
		bucket.cacheReadTokens = saturatingAdd(bucket.cacheReadTokens, max(0, agg.CacheReadTokens))
		bucket.cacheWriteTokens = saturatingAdd(bucket.cacheWriteTokens, max(0, agg.CacheWriteTokens))
		bucket.reasoningTokens = saturatingAdd(bucket.reasoningTokens, max(0, agg.ReasoningTokens))
		bucket.requestCount = saturatingAdd(bucket.requestCount, max(0, agg.RequestCount))
		bucket.successCount = saturatingAdd(bucket.successCount, min(max(0, agg.SuccessCount), max(0, agg.RequestCount)))
		if agg.TTFTSamples > 0 && agg.TTFTSumMS > 0 {
			samples := min(agg.TTFTSamples, agg.RequestCount)
			bucket.ttftSamples = saturatingAdd(bucket.ttftSamples, samples)
			bucket.ttftSumMS = saturatingAdd(bucket.ttftSumMS, agg.TTFTSumMS)
		}
		if agg.LatencySamples > 0 && agg.LatencySumMS >= 0 {
			samples := min(agg.LatencySamples, agg.RequestCount)
			bucket.latencySamples = saturatingAdd(bucket.latencySamples, samples)
			bucket.latencySumMS = saturatingAdd(bucket.latencySumMS, agg.LatencySumMS)
		}
	}

	buckets := make([]*mergedModelBucket, 0, len(merged))
	for _, b := range merged {
		// Enforce upstream non-negative cross-field invariants conservatively.
		cacheSum := saturatingAdd(b.cacheReadTokens, b.cacheWriteTokens)
		if b.inputTokens < cacheSum {
			b.inputTokens = cacheSum
		}
		if b.outputTokens < b.reasoningTokens {
			b.outputTokens = b.reasoningTokens
		}
		classified := saturatingAdd(b.inputTokens, b.outputTokens)
		if b.totalTokens < classified {
			b.totalTokens = classified
		}
		if b.successCount > b.requestCount {
			b.successCount = b.requestCount
		}
		if b.ttftSamples > b.requestCount {
			b.ttftSamples = b.requestCount
		}
		if b.latencySamples > b.requestCount {
			b.latencySamples = b.requestCount
		}
		buckets = append(buckets, b)
	}

	// Prioritize highest-volume models if a deployment exceeds upstream's 1,024-item cap.
	slices.SortFunc(buckets, func(a, b *mergedModelBucket) int {
		if c := cmp.Compare(b.totalTokens, a.totalTokens); c != 0 {
			return c
		}
		if c := cmp.Compare(b.requestCount, a.requestCount); c != 0 {
			return c
		}
		return cmp.Compare(a.displayName, b.displayName)
	})
	var sourceTotalRequests, sourceTotalTokens int64
	for _, b := range buckets {
		sourceTotalRequests = saturatingAdd(sourceTotalRequests, b.requestCount)
		sourceTotalTokens = saturatingAdd(sourceTotalTokens, b.totalTokens)
	}
	dropped := 0
	if len(buckets) > MaxReportItems {
		dropped = len(buckets) - MaxReportItems
		buckets = buckets[:MaxReportItems]
	}

	items := make([]ReportItem, 0, len(buckets))
	for _, b := range buckets {
		var ttftAvg *float64
		ttftSamples := b.ttftSamples
		if ttftSamples > 0 {
			v := roundDurationMean(float64(b.ttftSumMS) / float64(ttftSamples))
			if v >= minTTFTAverageMS && v <= maxDurationAvgMS {
				ttftAvg = &v
			} else {
				ttftSamples = 0
			}
		}
		var latencyAvg *float64
		latencySamples := b.latencySamples
		if latencySamples > 0 {
			v := roundDurationMean(float64(b.latencySumMS) / float64(latencySamples))
			if v <= maxDurationAvgMS {
				latencyAvg = &v
			} else {
				latencySamples = 0
			}
		}
		items = append(items, ReportItem{
			Model:            b.displayName,
			TotalTokens:      strconv.FormatInt(b.totalTokens, 10),
			InputTokens:      strconv.FormatInt(b.inputTokens, 10),
			OutputTokens:     strconv.FormatInt(b.outputTokens, 10),
			CacheReadTokens:  strconv.FormatInt(b.cacheReadTokens, 10),
			CacheWriteTokens: strconv.FormatInt(b.cacheWriteTokens, 10),
			ReasoningTokens:  strconv.FormatInt(b.reasoningTokens, 10),
			RequestCount:     strconv.FormatInt(b.requestCount, 10),
			SuccessCount:     strconv.FormatInt(b.successCount, 10),
			TTFTAvgMS:        ttftAvg,
			TTFTSamples:      strconv.FormatInt(ttftSamples, 10),
			LatencyAvgMS:     latencyAvg,
			LatencySamples:   strconv.FormatInt(latencySamples, 10),
		})
	}

	// Respect upstream's 512 KiB uncompressed payload ceiling by dropping lowest-volume tail items if ever exceeded.
	truncatedBySize := false
	for {
		payload := ReportPayload{
			SchemaVersion:   SchemaVersion,
			Revision:        strconv.FormatInt(revision, 10),
			ReportingClient: ReportingClient,
			Items:           items,
		}
		encoded, err := json.Marshal(payload)
		if err != nil {
			return BuiltReport{}, fmt.Errorf("encode ranking report: %w", err)
		}
		if len(encoded) <= MaxReportBytes || len(items) == 0 {
			// Compute revision-independent digest over canonical model-sorted items.
			canonicalItems := append([]ReportItem(nil), items...)
			slices.SortFunc(canonicalItems, func(a, b ReportItem) int {
				return cmp.Compare(a.Model, b.Model)
			})
			digestBytes, err := json.Marshal(canonicalItems)
			if err != nil {
				return BuiltReport{}, fmt.Errorf("encode ranking content digest: %w", err)
			}
			sum := sha256.Sum256(digestBytes)

			var totalRequests, totalTokens int64
			for i := range items {
				req, _ := strconv.ParseInt(items[i].RequestCount, 10, 64)
				tok, _ := strconv.ParseInt(items[i].TotalTokens, 10, 64)
				totalRequests = saturatingAdd(totalRequests, req)
				totalTokens = saturatingAdd(totalTokens, tok)
			}
			return BuiltReport{
				Payload:             payload,
				PayloadJSON:         string(encoded),
				ContentDigest:       hex.EncodeToString(sum[:]),
				TotalRequests:       totalRequests,
				TotalTokens:         totalTokens,
				SourceTotalRequests: sourceTotalRequests,
				SourceTotalTokens:   sourceTotalTokens,
				ModelCount:          int64(len(items)),
				DroppedModels:       dropped,
				TruncatedBySize:     truncatedBySize,
			}, nil
		}
		items = items[:len(items)-1]
		dropped++
		truncatedBySize = true
	}
}

func asciiLower(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		b.WriteByte(c)
	}
	return b.String()
}

func saturatingAdd(a, b int64) int64 {
	if a < 0 {
		a = 0
	}
	if b <= 0 {
		return a
	}
	if a > math.MaxInt64-b {
		return math.MaxInt64
	}
	return a + b
}

func roundDurationMean(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return 0
	}
	rounded := math.Round(v*100) / 100
	if rounded == 0 {
		return 0
	}
	return rounded
}
