package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// AnalyticsWatermark combines process-local Repository mutation counters with
// lightweight O(1) SQLite index edge probes. Supported runtime writes (events,
// inbox changes, fact folds, retention/lifecycle, pricing/backfills, timezone,
// TPS mode, and client key aliases) bump the atomic revisions; startup schema
// backfills run inside Open() before Repository is constructed. The SQLite edge
// probes additionally detect direct SQL appends, head/tail truncations, fact
// checkpoints, inbox appends, and lifecycle horizon updates. Out-of-band raw
// SQL in-place UPDATEs or interior DELETEs that leave all edge watermarks
// unchanged are bounded by cache TTL rather than detected synchronously.
type AnalyticsWatermark struct {
	Revision          uint64
	MetaRevision      uint64
	MaxEventID        int64
	MinEventID        int64
	MaxTimestampMS    int64
	FactsCheckpointID int64
	DetailHorizonMS   int64
	MaxFactBucketMS   int64
	MaxInboxID        int64
}

// SealedBaseMatches reports whether two watermarks share the same historical
// base (no metadata/pricing/alias/tz/tps change, no retention shift, no fact
// fold or deletion, and no decrease in max event id). When other.MaxEventID >
// w.MaxEventID, callers must pair this check with MinUsageEventTimestampAfterID
// to verify no late-arriving historical event landed at or before the sealed end.
func (w AnalyticsWatermark) SealedBaseMatches(other AnalyticsWatermark) bool {
	return w.MetaRevision == other.MetaRevision &&
		w.MinEventID == other.MinEventID &&
		w.FactsCheckpointID == other.FactsCheckpointID &&
		w.DetailHorizonMS == other.DetailHorizonMS &&
		w.MaxFactBucketMS == other.MaxFactBucketMS &&
		other.MaxEventID >= w.MaxEventID
}

// AnalyticsWatermark reads the current analytics revision and lightweight
// SQLite index watermarks for instanceID in a single query.
func (r *Repository) AnalyticsWatermark(ctx context.Context, instanceID string) (AnalyticsWatermark, error) {
	if r == nil || r.SQL() == nil {
		return AnalyticsWatermark{}, errors.New("repository is not initialized")
	}
	// Capture atomic revisions before querying SQLite so a concurrent write
	// committing after our read is never missed as a matching revision.
	wm := AnalyticsWatermark{
		Revision:     r.AnalyticsRevision(),
		MetaRevision: r.AnalyticsMetaRevision(),
	}
	err := r.SQL().QueryRowContext(ctx, `
		SELECT
			COALESCE((SELECT MAX(id) FROM usage_events), 0),
			COALESCE((SELECT MIN(id) FROM usage_events), 0),
			COALESCE((SELECT MAX(timestamp_ms) FROM usage_events INDEXED BY idx_usage_events_instance_time WHERE instance_id = ?1), 0),
			COALESCE((SELECT last_usage_event_id FROM usage_aggregation_checkpoints WHERE name = '`+CheckpointFacts+`'), 0),
			COALESCE((SELECT horizon_ms FROM data_lifecycle_state WHERE policy = '`+LifecycleUsageDetail+`'), 0),
			COALESCE((SELECT MAX(bucket_start_ms) FROM `+usageFactsFineTable+` WHERE instance_id = ?1), 0),
			COALESCE((SELECT MAX(id) FROM usage_inboxes), 0)
	`, instanceID).Scan(
		&wm.MaxEventID,
		&wm.MinEventID,
		&wm.MaxTimestampMS,
		&wm.FactsCheckpointID,
		&wm.DetailHorizonMS,
		&wm.MaxFactBucketMS,
		&wm.MaxInboxID,
	)
	if err != nil {
		return AnalyticsWatermark{}, fmt.Errorf("read analytics watermark: %w", err)
	}
	return wm, nil
}

// MinUsageEventTimestampAfterID returns the minimum timestamp_ms among
// usage_events for instanceID with id > afterID. Sealed historical segments use
// it to confirm that newly appended live events all fall after the segment end.
func (r *Repository) MinUsageEventTimestampAfterID(ctx context.Context, instanceID string, afterID int64) (minTS int64, found bool, err error) {
	if r == nil || r.SQL() == nil {
		return 0, false, errors.New("repository is not initialized")
	}
	var value sql.NullInt64
	if err := r.SQL().QueryRowContext(ctx, `
		SELECT MIN(timestamp_ms)
		FROM usage_events INDEXED BY idx_usage_events_instance_id
		WHERE instance_id = ?1 AND id > ?2
	`, instanceID, afterID).Scan(&value); err != nil {
		return 0, false, fmt.Errorf("read min usage event timestamp after id %d: %w", afterID, err)
	}
	if !value.Valid {
		return 0, false, nil
	}
	return value.Int64, true, nil
}

// UsageTimeRange is an inclusive millisecond interval [FromMS, ToMS].
type UsageTimeRange struct {
	FromMS int64
	ToMS   int64
}

// HasUsageEventsInRanges reports whether usage_events for instanceID contains
// any row inside any of the supplied inclusive ranges.
func (r *Repository) HasUsageEventsInRanges(ctx context.Context, instanceID string, ranges []UsageTimeRange) (bool, error) {
	if r == nil || r.SQL() == nil {
		return false, errors.New("repository is not initialized")
	}
	for _, span := range ranges {
		if span.ToMS < span.FromMS {
			continue
		}
		var exists bool
		if err := r.SQL().QueryRowContext(ctx, `
			SELECT EXISTS(
				SELECT 1 FROM usage_events INDEXED BY idx_usage_events_instance_time
				WHERE instance_id = ?1 AND timestamp_ms >= ?2 AND timestamp_ms <= ?3
				LIMIT 1
			)
		`, instanceID, span.FromMS, span.ToMS).Scan(&exists); err != nil {
			return false, fmt.Errorf("probe usage events in range [%d,%d]: %w", span.FromMS, span.ToMS, err)
		}
		if exists {
			return true, nil
		}
	}
	return false, nil
}

// Grain bucket widths in milliseconds.
const (
	HourBucketMS int64 = 60 * 60 * 1000
	DayBucketMS  int64 = 24 * 60 * 60 * 1000
)

// UsageTotals aggregates one window of CPA activity.
type UsageTotals struct {
	Requests            int64
	Failures            int64
	InputTokens         int64
	OutputTokens        int64
	ReasoningTokens     int64
	CachedTokens        int64
	CacheReadTokens     int64
	CacheCreationTokens int64
	TotalTokens         int64
	LatencySumMS        int64
	TTFTSumMS           int64
	TTFTCount           int64
}

func (t *UsageTotals) add(other UsageTotals) {
	t.Requests += other.Requests
	t.Failures += other.Failures
	t.InputTokens += other.InputTokens
	t.OutputTokens += other.OutputTokens
	t.ReasoningTokens += other.ReasoningTokens
	t.CachedTokens += other.CachedTokens
	t.CacheReadTokens += other.CacheReadTokens
	t.CacheCreationTokens += other.CacheCreationTokens
	t.TotalTokens += other.TotalTokens
	t.LatencySumMS += other.LatencySumMS
	t.TTFTSumMS += other.TTFTSumMS
	t.TTFTCount += other.TTFTCount
}

// Add folds other into m.
func (m *UsageMeasures) Add(other UsageMeasures) {
	m.add(other)
}

// UsageBucket is one sparkline point.
type UsageBucket struct {
	StartMS int64
	UsageMeasures
}

// UsageAnalytics answers a dashboard window.
type UsageAnalytics struct {
	Totals  UsageMeasures
	Buckets []UsageBucket
	// FromMS, ToMS and BucketMS are the window that was read; see UsageFactResult.
	FromMS   int64
	ToMS     int64
	BucketMS int64
	// FromRollup counts requests answered from the permanent facts; the rest
	// came from request records. Exposed so the UI can be honest about lag.
	FromRollup int64
	FromEvents int64
}

// QueryUsageAnalytics answers a window for the whole deployment.
func (r *Repository) QueryUsageAnalytics(ctx context.Context, instanceID string, fromMS, toMS, bucketMS int64) (UsageAnalytics, error) {
	return r.QueryUsageAnalyticsFiltered(ctx, instanceID, fromMS, toMS, bucketMS, "")
}

// QueryUsageAnalyticsFiltered answers a window, optionally narrowed to a single
// client API key fingerprint (api_group_key). Totals, the series and the cost
// come from one read, so they cannot disagree about what the window held.
func (r *Repository) QueryUsageAnalyticsFiltered(ctx context.Context, instanceID string, fromMS, toMS, bucketMS int64, apiKey string) (UsageAnalytics, error) {
	result := UsageAnalytics{Buckets: []UsageBucket{}}
	if toMS <= fromMS {
		return result, fmt.Errorf("analytics window must be positive")
	}
	if bucketMS <= 0 {
		return result, fmt.Errorf("invalid analytics bucket width %d", bucketMS)
	}
	facts, err := r.QueryUsageFacts(ctx, UsageFactQuery{
		InstanceID: instanceID, FromMS: fromMS, ToMS: toMS, BucketMS: bucketMS, Filters: ClientKeyFilter(apiKey),
	})
	if err != nil {
		return UsageAnalytics{}, err
	}
	result.FromMS, result.ToMS, result.BucketMS = facts.FromMS, facts.ToMS, facts.BucketMS
	result.FromRollup, result.FromEvents = facts.FactRequests, facts.DetailRequests
	for _, row := range facts.Rows {
		result.Totals.add(row.UsageMeasures)
		result.Buckets = append(result.Buckets, UsageBucket{StartMS: row.StartMS, UsageMeasures: row.UsageMeasures})
	}
	return result, nil
}

// UsageDayWindow is one local calendar day, expressed as the exact instant range it
// covers on the viewer's calendar.
//
// The window carries its own bounds rather than leaving the caller to recompute them
// because the two must not be derived twice: the day a request is attributed to and
// the day a drill-down opens are the same interval, and a second derivation is a
// second chance to disagree.
type UsageDayWindow struct {
	Day string
	// FromMS and ToMS are inclusive. ToMS of the final day is the read instant
	// rather than the end of that day, so records timestamped in the future cannot
	// contribute to today's total.
	FromMS int64
	ToMS   int64
}

// UsageDayTotals is one local day's token volume.
//
// It is deliberately not a `UsageBucket`: a day and a sparkline bucket are different
// concepts that happen to share a shape, and one shared type would invite a daily
// series into a trend line.
type UsageDayTotals struct {
	Day        string
	FromMS     int64
	ToMS       int64
	Tokens     int64
	Requests   int64
	Failures   int64
	Input      int64
	Output     int64
	Reasoning  int64
	CacheRead  int64
	CacheWrite int64
}

// QueryDailyTokenTotals aggregates usage per local day.
//
// Days are supplied by the caller as exact instant ranges, built from the
// deployment's IANA zone. Every civil UTC offset in use is a multiple of fifteen
// minutes, so a local day is a whole number of fine fact buckets: the span is read
// once on the quarter-hour grid and folded into days here. That keeps the calendar
// exact across fractional offsets (India's :30, Nepal's :45) and daylight-saving
// transitions, which grouping by an offset-shifted hour could not, and it keeps
// days readable after their request records have rolled out of retention.
//
// The final day may stop at the read instant instead of at midnight; the read
// handles that edge from request records, so a record timestamped in the future
// cannot inflate today's total.
func (r *Repository) QueryDailyTokenTotals(ctx context.Context, instanceID string, days []UsageDayWindow) ([]UsageDayTotals, error) {
	result := make([]UsageDayTotals, 0, len(days))
	for _, window := range days {
		result = append(result, UsageDayTotals{Day: window.Day, FromMS: window.FromMS, ToMS: window.ToMS})
	}
	if r == nil || r.SQL() == nil {
		return nil, errors.New("repository is not initialized")
	}
	if len(days) == 0 {
		return result, nil
	}
	isOnFactGrid := true
	for index, window := range days {
		if window.ToMS < window.FromMS {
			return nil, fmt.Errorf("day window %s is negative", window.Day)
		}
		if window.FromMS%QuarterHourBucketMS != 0 {
			isOnFactGrid = false
		}
		if index > 0 && window.FromMS != days[index-1].ToMS+1 {
			isOnFactGrid = false
		}
	}
	assign := func(index int, measures UsageMeasures) {
		result[index].Requests += measures.Requests
		result[index].Failures += measures.Failures
		result[index].Input += measures.InputTokens
		result[index].Output += measures.OutputTokens
		result[index].Reasoning += measures.ReasoningTokens
		result[index].CacheRead += measures.CacheReadTokens
		result[index].CacheWrite += measures.CacheCreationTokens
		result[index].Tokens += measures.TotalTokens
	}

	// Ranges that are not contiguous whole buckets cannot share one grid, so each
	// is read as its own window. No deployment timezone produces such days; the
	// path keeps an arbitrary caller exact rather than approximately right.
	if !isOnFactGrid {
		for index, window := range days {
			facts, err := r.QueryUsageFacts(ctx, UsageFactQuery{InstanceID: instanceID, FromMS: window.FromMS, ToMS: window.ToMS})
			if err != nil {
				return nil, fmt.Errorf("read daily token totals: %w", err)
			}
			assign(index, facts.Totals())
		}
		return result, nil
	}

	facts, err := r.QueryUsageFacts(ctx, UsageFactQuery{
		InstanceID: instanceID, FromMS: days[0].FromMS, ToMS: days[len(days)-1].ToMS, BucketMS: QuarterHourBucketMS,
	})
	if err != nil {
		return nil, fmt.Errorf("read daily token totals: %w", err)
	}
	// Rows arrive in bucket order and days are contiguous, so one forward walk
	// places every bucket.
	index := 0
	for _, row := range facts.Rows {
		for index < len(days)-1 && row.StartMS > days[index].ToMS {
			index++
		}
		assign(index, row.UsageMeasures)
	}
	return result, nil
}
