package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/domain"
	"github.com/oh-my-cpa/oh-my-cpa/internal/pricing"
	"github.com/oh-my-cpa/oh-my-cpa/internal/usage"
)

func performanceRepository(tb testing.TB, n int) *Repository {
	tb.Helper()
	db, err := Open(context.Background(), filepath.Join(tb.TempDir(), "usage.db"))
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = db.Close() })
	_, err = db.SQL.Exec(`INSERT INTO cpa_instances
        (id, name, base_url, usage_addr, management_key_ciphertext, management_key_nonce, status, created_at, updated_at)
        VALUES ('default','Default','http://localhost','localhost',x'00',x'00','ok',0,0)`)
	if err != nil {
		tb.Fatal(err)
	}
	_, err = db.SQL.Exec(`WITH RECURSIVE seq(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM seq WHERE n < ?)
        INSERT INTO usage_events (instance_id,event_key,api_group_key,timestamp_ms,created_at_ms)
        SELECT 'default', 'event-'||n, 'group', 1700000000000+n, 1700000000000 FROM seq`, n)
	if err != nil {
		tb.Fatal(err)
	}
	_, err = db.SQL.Exec(`INSERT INTO usage_inboxes (instance_id,source_mode,message_hash,raw_message,status,popped_at)
        SELECT instance_id, 'http_pull', event_key, '{}',
        CASE WHEN id % 3 = 0 THEN 'pending' WHEN id % 3 = 1 THEN 'processed' ELSE 'discarded' END, timestamp_ms
        FROM usage_events`)
	if err != nil {
		tb.Fatal(err)
	}
	return New(db)
}

func BenchmarkUsageStatus(b *testing.B) {
	for _, n := range []int{1000, 100000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			repo := performanceRepository(b, n)
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, err := repo.StatsUsagePipeline(context.Background()); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkUsageSpan(b *testing.B) {
	for _, n := range []int{1000, 100000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			repo := performanceRepository(b, n)
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, _, err := repo.UsageEventSpan(context.Background(), "default"); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestUsageStatusAndSpan(t *testing.T) {
	t.Parallel()
	repo := performanceRepository(t, 9)
	ctx := context.Background()
	stats, err := repo.StatsUsagePipeline(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Events != 9 || stats.Pending != 3 || stats.Processed != 3 || stats.Discarded != 3 || stats.ErrorEvents != 0 {
		t.Fatalf("unexpected counts: %+v", stats)
	}
	first, last, err := repo.UsageEventSpan(ctx, "default")
	if err != nil || first != 1700000000001 || last != 1700000000009 {
		t.Fatalf("span %d %d: %v", first, last, err)
	}
	if stats.FirstEventMS == nil || stats.LastEventMS == nil || *stats.FirstEventMS != first || *stats.LastEventMS != last {
		t.Fatalf("stats span: %+v", stats)
	}
	first, last, err = repo.UsageEventSpan(ctx, "missing")
	if err != nil || first != 0 || last != 0 {
		t.Fatalf("missing span %d %d: %v", first, last, err)
	}
	if _, err := repo.SQL().Exec(`DELETE FROM usage_events; DELETE FROM usage_inboxes`); err != nil {
		t.Fatal(err)
	}
	stats, err = repo.StatsUsagePipeline(ctx)
	if err != nil || stats.Events != 0 || stats.FirstEventMS != nil || stats.LastEventMS != nil || stats.Pending != 0 {
		t.Fatalf("empty stats %+v: %v", stats, err)
	}
}

func BenchmarkUsageEventWindow(b *testing.B) {
	repo := performanceRepository(b, 100000)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := repo.QueryUsageAnalytics(context.Background(), "default", 1700000000000, 1700000100000, 60000); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkUsageFacets measures realistic 30/90-day windows. The strategy benchmark
// also exercises high cardinality before accepting query changes.
func BenchmarkUsageFacets(b *testing.B) {
	repo := performanceRepository(b, 100000)
	seedFacetDimensions(b, repo, 20)
	const dayMS = int64(24 * 60 * 60 * 1000)
	if _, err := repo.SQL().Exec(`UPDATE usage_events SET timestamp_ms = 1700000000000 + ((id - 1) % 90) * ?`, dayMS); err != nil {
		b.Fatal(err)
	}
	for _, days := range []int64{30, 90} {
		b.Run(fmt.Sprintf("%dd", days), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if _, err := repo.GetUsageFacets(context.Background(), "default", 1700000000000, 1700000000000+days*dayMS-1); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkUsageModelBuckets measures the dashboard's heaviest read in both shapes it takes: a
// grid finer than the fact grain, which has to bucket request records, and a grid on the fact
// grain after the fold, which reads the permanent facts. The second is what every window longer
// than a few hours pays, on every poll, so the gap between the two is the reason the facts exist.
func BenchmarkUsageModelBuckets(b *testing.B) {
	for _, n := range []int{1000, 100000} {
		for _, shape := range []struct {
			name     string
			bucketMS int64
			isFolded bool
		}{{"records", 60000, false}, {"facts", QuarterHourBucketMS, true}} {
			b.Run(fmt.Sprintf("%s/%d", shape.name, n), func(b *testing.B) {
				repo := performanceRepository(b, n)
				// The fixture writes one model for every event, so spread them over twenty to make
				// the grouping and the ranking do real work rather than collapsing to one group.
				if _, err := repo.SQL().Exec(`UPDATE usage_events SET model = 'model-' || (id % 20), timestamp_ms = 1700000000000 + id * 1000`); err != nil {
					b.Fatal(err)
				}
				for shape.isFolded {
					folded, err := repo.AggregateUsageFacts(context.Background(), 20000)
					if err != nil {
						b.Fatal(err)
					}
					if folded < 20000 {
						break
					}
				}
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					if _, err := repo.QueryUsageModelBuckets(context.Background(), "default",
						1700000000000, 1700100000000, shape.bucketMS, UsageModelBucketOptions{}); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}

// BenchmarkUsageFactsCube reads the Insights cube - every dimension, on civil days -
// over ninety days of folded facts with forty live dimension combinations per
// quarter hour. UTC reads whole days from the daily table and Asia/Shanghai from the
// local-day grain, which the benchmark builds the way the fold loop would.
func BenchmarkUsageFactsCube(b *testing.B) {
	repo := performanceRepository(b, 0)
	const days = 90
	const combinations = 40
	fromMS := int64(1700006400000) // a UTC midnight
	for _, grain := range []struct {
		table    string
		bucketMS int64
	}{{usageFactsFineTable, QuarterHourBucketMS}, {usageFactsDailyTable, DayBucketMS}} {
		if _, err := repo.SQL().Exec(`
			WITH RECURSIVE buckets(start_ms) AS (
				SELECT ?1 UNION ALL SELECT start_ms + ?2 FROM buckets WHERE start_ms + ?2 < ?1 + ?3
			), combos(n) AS (
				SELECT 0 UNION ALL SELECT n + 1 FROM combos WHERE n + 1 < ?4
			)
			INSERT INTO `+grain.table+` (instance_id, bucket_start_ms, api_group_key, model, model_alias, auth_index,
				provider, auth_type, requests, input_tokens, output_tokens, total_tokens, cost_nanos, priced_requests, costed_requests)
			SELECT 'default', start_ms, 'hmac:key-' || (n % 20), 'model-' || (n % 8), 'alias-' || (n % 5),
				'auth-' || (n % 10), 'provider-' || (n % 3), 'oauth', 3, 300, 200, 500, 1000, 3, 3
			FROM buckets, combos`,
			fromMS, grain.bucketMS, int64(days)*DayBucketMS, combinations); err != nil {
			b.Fatal(err)
		}
	}
	if _, err := repo.SQL().Exec(`
		INSERT INTO usage_aggregation_checkpoints (name, last_usage_event_id, stats_updated_at_ms, created_at_ms, updated_at_ms)
		VALUES (?, 0, 0, 0, 0) ON CONFLICT(name) DO NOTHING`, CheckpointFacts); err != nil {
		b.Fatal(err)
	}
	shanghai, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		b.Fatal(err)
	}
	repo.Timezone().Apply(shanghai)
	if _, err := repo.EnsureLocalUsageFacts(context.Background()); err != nil {
		b.Fatal(err)
	}
	dimensions := []UsageDimension{UsageDimensionKey, UsageDimensionCallPoint, UsageDimensionModel,
		UsageDimensionProvider, UsageDimensionCredential, UsageDimensionAuthType}
	for _, location := range []*time.Location{time.UTC, shanghai} {
		b.Run(location.String(), func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				if _, err := repo.QueryUsageFacts(context.Background(), UsageFactQuery{
					InstanceID: "default", FromMS: fromMS, ToMS: fromMS + int64(days)*DayBucketMS - 1,
					Calendar: &UsageCalendar{Location: location, Unit: UsageCalendarDay}, Dimensions: dimensions,
				}); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkCommitUsageDecoded(b *testing.B) {
	ctx := context.Background()
	repo := performanceRepository(b, 0)
	if err := repo.UpsertModelPrices(ctx, []pricing.ModelPrice{
		{Model: "gpt-5", PromptPricePer1M: 1.25, CompletionPer1M: 10, CacheReadPer1M: 0.125, CacheWritePer1M: 1.25, PriceMultiplier: 1, Source: pricing.SourceOpenRouter},
		{Model: "claude-sonnet-4-5", PromptPricePer1M: 3, CompletionPer1M: 15, CacheReadPer1M: 0.3, CacheWritePer1M: 3.75, PriceMultiplier: 1, Source: pricing.SourceOpenRouter},
	}); err != nil {
		b.Fatal(err)
	}
	if err := repo.UpsertChannelMultiplier(ctx, pricing.ChannelMultiplier{Channel: "codex", Multiplier: 0.8}); err != nil {
		b.Fatal(err)
	}
	const batchSize = 200
	payloads := make([]string, batchSize)
	for i := range payloads {
		payloads[i] = `{"request_id":"req"}`
	}
	accounting := &usage.TokenAccounting{
		Version: 2,
		Status:  "complete",
		RawTokens: usage.TokenStats{
			InputTokens:  1200,
			OutputTokens: 300,
			TotalTokens:  1500,
		},
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		if _, err := repo.AppendUsageInbox(ctx, "default", "subscribe", payloads, time.UnixMilli(1700000000000)); err != nil {
			b.Fatal(err)
		}
		inbox, err := repo.ClaimUsageInboxBatch(ctx, batchSize)
		if err != nil || len(inbox) != batchSize {
			b.Fatalf("claim batch: len=%d err=%v", len(inbox), err)
		}
		decoded := make([]UsageDecoded, batchSize)
		for idx, item := range inbox {
			model := "gpt-5"
			provider := "codex"
			if idx%2 == 1 {
				model = "claude-sonnet-4-5"
				provider = "claude"
			}
			decoded[idx] = UsageDecoded{
				InboxID: item.ID,
				Event: usage.Event{
					InstanceID:      "default",
					EventKey:        fmt.Sprintf("ev-%d-%d", i, idx),
					RequestID:       fmt.Sprintf("req-%d-%d", i, idx),
					APIGroupKey:     fmt.Sprintf("hmac:key-%d", idx%10),
					APIGroupLabel:   "api_key",
					APIKeyMask:      "sk-••••1234",
					Provider:        provider,
					AuthType:        "apikey",
					AuthIndex:       fmt.Sprintf("auth-%d", idx%6),
					Model:           model,
					TimestampMS:     1700000000000 + int64(i*batchSize+idx)*100,
					Generate:        true,
					LatencyMS:       420,
					InputTokens:     1000,
					CacheReadTokens: 200,
					OutputTokens:    300,
					TotalTokens:     1500,
					Accounting:      accounting,
				},
			}
		}
		b.StartTimer()
		if committed, err := repo.CommitUsageDecoded(ctx, decoded); err != nil || committed != batchSize {
			b.Fatalf("commit decoded: committed=%d err=%v", committed, err)
		}
	}
}

func BenchmarkAggregateUsageFacts(b *testing.B) {
	ctx := context.Background()
	shanghai, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		b.Fatal(err)
	}
	const batchSize = 20000
	repo := performanceRepository(b, 0)
	repo.Timezone().Apply(shanghai)
	if _, err := repo.EnsureLocalUsageFacts(ctx); err != nil {
		b.Fatal(err)
	}
	if _, err := repo.SQL().Exec(`
		WITH RECURSIVE seq(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM seq WHERE n <= ?)
		INSERT INTO usage_events (
			instance_id, event_key, api_group_key, model, model_alias, auth_index, provider, auth_type,
			timestamp_ms, created_at_ms, input_tokens, output_tokens, total_tokens, cost_nanos, pricing_status, token_accounting
		)
		SELECT 'default', 'ev-' || n, 'hmac:key-' || (n % 20), 'model-' || (n % 12),
			CASE WHEN n % 3 = 0 THEN 'fast' ELSE NULL END, 'auth-' || (n % 8), 'provider-' || (n % 4), 'apikey',
			1700006400000 + n * 3000, 1700006400000, 1000, 250, 1250, 500000, 'priced',
			'{"version":2,"status":"complete","raw_tokens":{"input_tokens":1000,"output_tokens":250,"total_tokens":1250}}'
		FROM seq`, batchSize); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		if _, err := repo.SQL().Exec(`
			DELETE FROM usage_facts_15m;
			DELETE FROM usage_facts_daily;
			DELETE FROM usage_facts_local_daily;
			UPDATE usage_aggregation_checkpoints SET last_usage_event_id = 0 WHERE name = ?`, CheckpointFacts); err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
		folded, err := repo.AggregateUsageFacts(ctx, batchSize)
		if err != nil || folded != batchSize {
			b.Fatalf("folded=%d err=%v", folded, err)
		}
	}
}

func BenchmarkListUsageEventsWithArrivedCount(b *testing.B) {
	ctx := context.Background()
	const n = 100000
	repo := performanceRepository(b, n)
	if _, err := repo.SQL().Exec(`
		UPDATE usage_events
		SET api_group_key = 'hmac:key-' || (id % 20),
		    api_group_label = 'api_key',
		    api_key_mask = 'sk-••••1234',
		    model = 'model-' || (id % 12),
		    provider = 'provider-' || (id % 4),
		    auth_index = 'auth-' || (id % 16),
		    timestamp_ms = 1700000000000 + id * 500`); err != nil {
		b.Fatal(err)
	}
	for idx := 0; idx < 64; idx++ {
		if _, err := repo.SQL().Exec(`
			INSERT INTO discovered_resources (
				id, instance_id, resource_key, cpa_resource_type, cpa_auth_index, cpa_resource_name,
				cpa_driver, protocol_driver, protocol_display, status, last_seen_at, created_at, updated_at
			) VALUES (?, 'default', ?, 'auth_file', ?, ?, 'codex', 'codex', 'Codex', 'triaged', 0, 0, 0)`,
			fmt.Sprintf("res-%d", idx), fmt.Sprintf("key-%d", idx), fmt.Sprintf("auth-%d", idx), fmt.Sprintf("cred-%d.json", idx)); err != nil {
			b.Fatal(err)
		}
	}
	filter := UsageEventFilter{
		InstanceID: "default",
		FromMS:     1700000000000,
		ToMS:       1700060000000,
		SinceID:    int64(n - 5),
		Limit:      100,
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		page, err := repo.ListUsageEvents(ctx, filter)
		if err != nil || len(page.Items) != 100 || page.ArrivedCount != 5 {
			b.Fatalf("items=%d arrived=%d err=%v", len(page.Items), page.ArrivedCount, err)
		}
	}
}

func BenchmarkClientKeyMasksFor(b *testing.B) {
	ctx := context.Background()
	const n = 100000
	repo := performanceRepository(b, n)
	if _, err := repo.SQL().Exec(`
		UPDATE usage_events
		SET api_group_key = 'hmac:key-' || (id % 20),
		    api_group_label = 'api_key',
		    api_key_mask = 'sk-••••' || printf('%04d', id % 20),
		    timestamp_ms = 1700000000000 + id * 500`); err != nil {
		b.Fatal(err)
	}
	fingerprints := make([]string, 20)
	for i := range fingerprints {
		fingerprints[i] = fmt.Sprintf("hmac:key-%d", i)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		masks, err := repo.ClientKeyMasksFor(ctx, "default", fingerprints)
		if err != nil || len(masks) != 20 {
			b.Fatalf("masks=%d err=%v", len(masks), err)
		}
	}
}

func BenchmarkPricingUsage(b *testing.B) {
	ctx := context.Background()
	const n = 100000
	repo := performanceRepository(b, 0)
	fromMS := int64(1700006400000)
	if _, err := repo.SQL().Exec(`
		WITH RECURSIVE seq(k) AS (VALUES(1) UNION ALL SELECT k+1 FROM seq WHERE k <= ?)
		INSERT INTO usage_events (instance_id, event_key, api_group_key, model, provider, timestamp_ms, created_at_ms, cost_nanos, pricing_status)
		SELECT 'default', 'event-'||k, 'group', 'model-'||(k%25), 'provider-'||(k%6),
			? + k * 20000, 1700000000000,
			CASE WHEN k % 5 = 0 THEN NULL ELSE 250000 END,
			CASE WHEN k % 5 = 0 THEN 'unpriced' ELSE 'priced' END
		FROM seq`, n, fromMS); err != nil {
		b.Fatal(err)
	}
	// Fold all but the newest 500 records so the database matches normal steady-state operation.
	for {
		folded, err := repo.AggregateUsageFacts(ctx, 20000)
		if err != nil {
			b.Fatal(err)
		}
		if folded < 20000 {
			break
		}
	}
	if _, err := repo.SQL().Exec(`
		WITH RECURSIVE seq(k) AS (VALUES(1) UNION ALL SELECT k+1 FROM seq WHERE k <= 500)
		INSERT INTO usage_events (instance_id, event_key, api_group_key, model, provider, timestamp_ms, created_at_ms, cost_nanos, pricing_status)
		SELECT 'default', 'tail-'||k, 'group', 'model-'||(k%25), 'provider-'||(k%6), ? + (? + k) * 20000, 1700000000000, 250000, 'priced'
		FROM seq`, fromMS, n); err != nil {
		b.Fatal(err)
	}
	querySince := fromMS + 3*DayBucketMS + 7*60*1000 // non-midnight 30d rolling cutoff
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		byModel, err := repo.QueryPricingUsageByModel(ctx, querySince)
		if err != nil || len(byModel) != 25 {
			b.Fatalf("byModel=%d err=%v", len(byModel), err)
		}
		byChannel, err := repo.QueryPricingUsageByChannel(ctx, querySince)
		if err != nil || len(byChannel) != 6 {
			b.Fatalf("byChannel=%d err=%v", len(byChannel), err)
		}
	}
}

func BenchmarkUsageClientAgents(b *testing.B) {
	ctx := context.Background()
	repo := performanceRepository(b, 0)
	const dayMS = int64(24 * 60 * 60 * 1000)
	if _, err := repo.SQL().Exec(`
		WITH RECURSIVE seq(k) AS (VALUES(1) UNION ALL SELECT k+1 FROM seq WHERE k <= 100000)
		INSERT INTO usage_events (
			instance_id, event_key, api_group_key, generate, timestamp_ms, created_at_ms,
			client_agent, client_prefix, user_agent, input_tokens, output_tokens, total_tokens, cost_nanos, pricing_status
		)
		SELECT
			'default', 'event-'||k, 'group', 1, 1700006400000 + ((k - 1) % 90) * ?, 1700000000000,
			CASE k % 8
				WHEN 0 THEN 'pi'
				WHEN 1 THEN 'claude-code'
				WHEN 2 THEN 'codex-cli'
				WHEN 3 THEN 'hindsight'
				WHEN 4 THEN 'oh-my-cpa'
				WHEN 5 THEN 'opencode'
				WHEN 6 THEN 'openai-sdk'
				ELSE 'node-http'
			END,
			CASE k % 8
				WHEN 0 THEN 'pi'
				WHEN 1 THEN 'claude-cli/2.'
				WHEN 2 THEN 'codex_cli_rs'
				WHEN 3 THEN 'hindsight'
				WHEN 4 THEN 'Oh-My-CPA'
				WHEN 5 THEN 'opencode'
				WHEN 6 THEN 'OpenAI'
				ELSE 'node'
			END,
			CASE k % 8
				WHEN 0 THEN 'pi/1.5.' || (k % 25)
				WHEN 1 THEN 'claude-cli/2.1.' || (k % 40)
				WHEN 2 THEN 'codex_cli_rs/0.47.' || (k % 30)
				WHEN 3 THEN 'hindsight/1.2.' || (k % 15)
				WHEN 4 THEN 'Oh-My-CPA/0.4.' || (k % 10)
				WHEN 5 THEN 'opencode/latest/1.19.' || (k % 20)
				WHEN 6 THEN 'OpenAI/Python'
				ELSE 'node/22.11.' || (k % 12)
			END,
			900, 300, 1200, 150000, 'priced'
		FROM seq`, dayMS); err != nil {
		b.Fatal(err)
	}
	for _, days := range []int64{7, 30} {
		b.Run(fmt.Sprintf("%dd-unfolded", days), func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				res, err := repo.QueryUsageClientAgents(ctx, "default", 1700006400000, 1700006400000+days*dayMS-1, nil)
				if err != nil || len(res.Items) < 8 {
					b.Fatalf("items=%d err=%v", len(res.Items), err)
				}
			}
		})
	}
	b.Run("FilterRareClient30d", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			page, err := repo.ListUsageEvents(ctx, UsageEventFilter{
				InstanceID:   "default",
				FromMS:       1700006400000,
				ToMS:         1700006400000 + 30*dayMS - 1,
				ClientAgents: []string{"hindsight"},
				Limit:        50,
			})
			if err != nil || len(page.Items) != 50 {
				b.Fatalf("items=%d err=%v", len(page.Items), err)
			}
		}
	})
	for {
		folded, err := repo.AggregateUsageFacts(ctx, 20000)
		if err != nil {
			b.Fatal(err)
		}
		if folded < 20000 {
			break
		}
	}
	if _, err := repo.SQL().Exec(`
		WITH RECURSIVE seq(k) AS (VALUES(1) UNION ALL SELECT k+1 FROM seq WHERE k <= 200)
		INSERT INTO usage_events (
			instance_id, event_key, api_group_key, generate, timestamp_ms, created_at_ms,
			client_agent, client_prefix, input_tokens, output_tokens, total_tokens, cost_nanos, pricing_status
		)
		SELECT 'default', 'tail-'||k, 'group', 1, 1700006400000 + (k % 90) * ?, 1700000000000,
		       'claude-code', 'claude-cli/2.', 900, 300, 1200, 150000, 'priced'
		FROM seq`, dayMS); err != nil {
		b.Fatal(err)
	}
	for _, days := range []int64{30, 90} {
		b.Run(fmt.Sprintf("%dd-folded", days), func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				res, err := repo.QueryUsageClientAgents(ctx, "default", 1700006400000, 1700006400000+days*dayMS-1, nil)
				if err != nil || len(res.Items) < 8 {
					b.Fatalf("items=%d err=%v", len(res.Items), err)
				}
			}
		})
	}
}

func BenchmarkUsageClientAgentsCachedClaude(b *testing.B) {
	ctx := context.Background()
	repo := performanceRepository(b, 0)
	const dayMS = int64(24 * 60 * 60 * 1000)
	if _, err := repo.SQL().Exec(`DELETE FROM usage_events; DELETE FROM usage_inboxes`); err != nil {
		b.Fatal(err)
	}
	if _, err := repo.SQL().Exec(`
		WITH RECURSIVE seq(k) AS (VALUES(1) UNION ALL SELECT k+1 FROM seq WHERE k < 100000)
		INSERT INTO usage_events(
			instance_id, event_key, api_group_key, provider, executor_type, endpoint, model,
			generate, timestamp_ms, created_at_ms, client_agent,
			input_tokens, output_tokens, reasoning_tokens, cached_tokens, cache_read_tokens, cache_creation_tokens, total_tokens
		)
		SELECT 'default', 'cached-'||k, 'group', 'claude', 'ClaudeExecutor', 'POST /v1/messages', 'claude-sonnet',
		       1, 1700000000000 + ((k-1)%90)*?, 1700000000000, 'claude-code',
		       50, 100, 20, 900, 900, 100, 1150
		FROM seq`, dayMS); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := repo.QueryUsageClientAgents(ctx, "default", 1700000000000, 1700000000000+30*dayMS-1, nil)
		if err != nil || len(res.Items) < 1 {
			b.Fatalf("items=%d err=%v", len(res.Items), err)
		}
	}
}

func TestCachedClientsFitDefaultQueryTimeout(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("skipping 100k cached legacy scan timeout check in -short mode")
	}
	repo := performanceRepository(t, 0)
	const dayMS = int64(24 * 60 * 60 * 1000)
	if _, err := repo.SQL().Exec(`DELETE FROM usage_events; DELETE FROM usage_inboxes`); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.SQL().Exec(`
		WITH RECURSIVE seq(k) AS (VALUES(1) UNION ALL SELECT k+1 FROM seq WHERE k < 100000)
		INSERT INTO usage_events(
			instance_id, event_key, api_group_key, provider, executor_type, endpoint, model,
			generate, timestamp_ms, created_at_ms, client_agent,
			input_tokens, output_tokens, reasoning_tokens, cached_tokens, cache_read_tokens, cache_creation_tokens, total_tokens
		)
		SELECT 'default', 'cached-'||k, 'group', 'claude', 'ClaudeExecutor', 'POST /v1/messages', 'claude-sonnet',
		       1, 1700000000000 + ((k-1)%90)*?, 1700000000000, 'claude-code',
		       50, 100, 20, 900, 900, 100, 1150
		FROM seq`, dayMS); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	start := time.Now()
	res, err := repo.QueryUsageClientAgents(ctx, "default", 1700000000000, 1700000000000+90*dayMS, nil)
	elapsed := time.Since(start)
	t.Logf("100k cached Claude rows (90d full window): elapsed=%s items=%d err=%v", elapsed, len(res.Items), err)
	if err != nil {
		t.Fatalf("100k cached legacy records must fit well inside default 15s query budget: %v", err)
	}
	if len(res.Items) != 1 || res.Items[0].Requests != 100000 || res.Items[0].NetTokens != 100000*150 {
		t.Fatalf("unexpected cached Claude totals: %+v", res.Items)
	}
}

func TestListUsageEventsCacheCoherence(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := performanceRepository(t, 12)
	if _, err := repo.SQL().Exec(`
		UPDATE usage_events
		SET auth_index = 'auth-1',
		    api_group_key = 'hmac:key-1',
		    api_group_label = 'api_key',
		    model = 'gpt-5',
		    timestamp_ms = 1700000000000 + id * 1000`); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.SQL().Exec(`
		INSERT INTO discovered_resources (
			id, instance_id, resource_key, cpa_resource_type, cpa_auth_index, cpa_resource_name,
			cpa_driver, protocol_driver, protocol_display, status, last_seen_at, created_at, updated_at
		) VALUES ('res-1', 'default', 'rk-1', 'auth_file', 'auth-1', 'cred-v1.json', 'codex', 'codex', 'Codex', 'triaged', 0, 0, 0)`); err != nil {
		t.Fatal(err)
	}

	filter := UsageEventFilter{
		InstanceID: "default",
		FromMS:     1700000000000,
		ToMS:       1700000020000,
		Limit:      5,
	}
	first, err := repo.ListUsageEvents(ctx, filter)
	if err != nil || len(first.Items) != 5 || !first.HasMore {
		t.Fatalf("first page: len=%d hasMore=%v err=%v", len(first.Items), first.HasMore, err)
	}
	if first.Items[0].ResourceName == nil || *first.Items[0].ResourceName != "cred-v1.json" {
		t.Fatalf("expected cred-v1.json, got %v", first.Items[0].ResourceName)
	}

	// Mutating returned pointers must not corrupt the cached page.
	mutatedName := "mutated.json"
	*first.Items[0].ResourceName = mutatedName
	second, err := repo.ListUsageEvents(ctx, filter)
	if err != nil || len(second.Items) == 0 {
		t.Fatalf("second page: len=%d err=%v", len(second.Items), err)
	}
	if second.Items[0].ResourceName == nil || *second.Items[0].ResourceName != "cred-v1.json" {
		t.Fatalf("cached page leaked caller mutation: %v", second.Items[0].ResourceName)
	}

	// Sliding window right with witness still >= FromMS reuses exact page; sliding past drops rows cleanly.
	slidSafe := filter
	slidSafe.FromMS = 1700000005000
	slidSafe.ToMS = 1700000030000
	pageSafe, err := repo.ListUsageEvents(ctx, slidSafe)
	if err != nil || len(pageSafe.Items) != 5 || pageSafe.Items[0].ID != second.Items[0].ID || !pageSafe.HasMore {
		t.Fatalf("slid safe page mismatch: len=%d hasMore=%v err=%v", len(pageSafe.Items), pageSafe.HasMore, err)
	}
	slidDrop := filter
	slidDrop.FromMS = 1700000010000
	slidDrop.ToMS = 1700000030000
	pageDrop, err := repo.ListUsageEvents(ctx, slidDrop)
	if err != nil || len(pageDrop.Items) != 3 || pageDrop.HasMore {
		t.Fatalf("slid drop page mismatch: len=%d hasMore=%v err=%v", len(pageDrop.Items), pageDrop.HasMore, err)
	}

	// Updating discovered_resources invalidates cached pages immediately.
	if _, err := repo.SQL().Exec(`UPDATE discovered_resources SET cpa_resource_name = 'cred-v2.json' WHERE id = 'res-1'`); err != nil {
		t.Fatal(err)
	}
	afterResUpdate, err := repo.ListUsageEvents(ctx, filter)
	if err != nil || len(afterResUpdate.Items) == 0 {
		t.Fatalf("afterResUpdate page: len=%d err=%v", len(afterResUpdate.Items), err)
	}
	if afterResUpdate.Items[0].ResourceName == nil || *afterResUpdate.Items[0].ResourceName != "cred-v2.json" {
		t.Fatalf("discovered_resources update not reflected: %v", afterResUpdate.Items[0].ResourceName)
	}

	// Appending a new event invalidates both exact and sliding page caches.
	if _, err := repo.InsertUsageEvents(ctx, []usage.Event{
		{
			InstanceID:  "default",
			EventKey:    "new-top-event",
			APIGroupKey: "hmac:key-1",
			Model:       "gpt-5",
			AuthIndex:   "auth-1",
			TimestampMS: 1700000019000,
			Generate:    true,
		},
	}); err != nil {
		t.Fatal(err)
	}
	afterInsert, err := repo.ListUsageEvents(ctx, filter)
	if err != nil || len(afterInsert.Items) != 5 || afterInsert.Items[0].EventKey != "new-top-event" {
		t.Fatalf("inserted top event not reflected: %+v err=%v", afterInsert.Items, err)
	}

	// Cached missing GetInstance result must be invalidated as soon as UpsertInstance inserts the row.
	if _, err := repo.GetInstance(ctx, "fresh-inst"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("missing instance err = %v, want sql.ErrNoRows", err)
	}
	now := time.Now().UTC()
	if err := repo.UpsertInstance(ctx, domain.CPAInstance{
		ID:                      "fresh-inst",
		Name:                    "Fresh",
		BaseURL:                 "http://fresh.local",
		UsageAddr:               "fresh.local",
		ManagementKeyCiphertext: []byte{1},
		ManagementKeyNonce:      []byte{2},
		Status:                  "ok",
		CreatedAt:               now,
		UpdatedAt:               now,
	}); err != nil {
		t.Fatalf("UpsertInstance fresh-inst: %v", err)
	}
	gotInst, err := repo.GetInstance(ctx, "fresh-inst")
	if err != nil || gotInst.ID != "fresh-inst" || gotInst.Name != "Fresh" {
		t.Fatalf("GetInstance after UpsertInstance = %+v, err=%v", gotInst, err)
	}

	// Appending a row whose timestamp ties the sliding witness (same timestamp_ms,
	// higher id) must invalidate the cached page and appear in the limit-2 window.
	if _, err := repo.InsertUsageEvents(ctx, []usage.Event{
		{InstanceID: "fresh-inst", EventKey: "tie-10", Model: "gpt-5", TimestampMS: 2000, Generate: true},
		{InstanceID: "fresh-inst", EventKey: "tie-20", Model: "gpt-5", TimestampMS: 2000, Generate: true},
		{InstanceID: "fresh-inst", EventKey: "tie-30", Model: "gpt-5", TimestampMS: 3000, Generate: true},
	}); err != nil {
		t.Fatal(err)
	}
	tieFilter := UsageEventFilter{InstanceID: "fresh-inst", FromMS: 1000, ToMS: 4000, Limit: 2}
	tieBefore, err := repo.ListUsageEvents(ctx, tieFilter)
	if err != nil || len(tieBefore.Items) != 2 || tieBefore.Items[0].EventKey != "tie-30" || tieBefore.Items[1].EventKey != "tie-20" || !tieBefore.HasMore {
		t.Fatalf("tieBefore mismatch: %+v hasMore=%v err=%v", tieBefore.Items, tieBefore.HasMore, err)
	}
	if _, err := repo.InsertUsageEvents(ctx, []usage.Event{
		{InstanceID: "fresh-inst", EventKey: "tie-31", Model: "gpt-5", TimestampMS: 2000, Generate: true},
	}); err != nil {
		t.Fatal(err)
	}
	tieAfter, err := repo.ListUsageEvents(ctx, tieFilter)
	if err != nil || len(tieAfter.Items) != 2 || tieAfter.Items[0].EventKey != "tie-30" || tieAfter.Items[1].EventKey != "tie-31" {
		t.Fatalf("tieAfter did not reflect equal-timestamp append: %+v err=%v", tieAfter.Items, err)
	}

	// Deleting a cpa_instances row via WITH CTE cascades to usage_events and must flush usage caches.
	if _, err := repo.SQL().Exec(`WITH doomed AS (SELECT 'fresh-inst' AS id) DELETE FROM cpa_instances WHERE id IN (SELECT id FROM doomed)`); err != nil {
		t.Fatal(err)
	}
	afterCascade, err := repo.ListUsageEvents(ctx, tieFilter)
	if err != nil || len(afterCascade.Items) != 0 {
		t.Fatalf("CTE cpa_instances cascade did not flush usage cache: len=%d err=%v", len(afterCascade.Items), err)
	}

	// Raw SQL transactions must keep activeMutWriters > 0 until COMMIT/ROLLBACK so
	// reads executed inside an uncommitted raw transaction never poison caches.
	const (
		facetFromMS = int64(1700000000000)
		facetToMS   = int64(1700000030000)
	)
	warmFacets, err := repo.GetUsageFacets(ctx, "default", facetFromMS, facetToMS)
	if err != nil || len(warmFacets.Models) != 1 || warmFacets.Models[0].Value != "gpt-5" {
		t.Fatalf("warm facets unexpected: %+v err=%v", warmFacets.Models, err)
	}
	if _, err := repo.SQL().Exec(`BEGIN`); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.SQL().Exec(`UPDATE usage_events SET model = 'uncommitted-model'`); err != nil {
		t.Fatal(err)
	}
	inTxFacets, err := repo.GetUsageFacets(ctx, "default", facetFromMS, facetToMS)
	if err != nil || len(inTxFacets.Models) != 1 || inTxFacets.Models[0].Value != "uncommitted-model" {
		t.Fatalf("in-tx facets unexpected: %+v err=%v", inTxFacets.Models, err)
	}
	if _, err := repo.SQL().Exec(`ROLLBACK`); err != nil {
		t.Fatal(err)
	}
	afterRollbackFacets, err := repo.GetUsageFacets(ctx, "default", facetFromMS, facetToMS)
	if err != nil || len(afterRollbackFacets.Models) != 1 || afterRollbackFacets.Models[0].Value != "gpt-5" {
		t.Fatalf("rolled-back raw tx poisoned facet cache: %+v err=%v", afterRollbackFacets.Models, err)
	}

	// Raw SAVEPOINT / ROLLBACK TO / RELEASE must likewise never cache rolled-back writes.
	if _, err := repo.SQL().Exec(`SAVEPOINT sp_test`); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.SQL().Exec(`UPDATE usage_events SET model = 'sp-uncommitted'`); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.GetUsageFacets(ctx, "default", facetFromMS, facetToMS); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.SQL().Exec(`ROLLBACK TO SAVEPOINT sp_test`); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.SQL().Exec(`RELEASE SAVEPOINT sp_test`); err != nil {
		t.Fatal(err)
	}
	afterSavepointFacets, err := repo.GetUsageFacets(ctx, "default", facetFromMS, facetToMS)
	if err != nil || len(afterSavepointFacets.Models) != 1 || afterSavepointFacets.Models[0].Value != "gpt-5" {
		t.Fatalf("rolled-back savepoint poisoned facet cache: %+v err=%v", afterSavepointFacets.Models, err)
	}

	// Raw BEGIN / UPDATE / COMMIT must invalidate stale caches on commit.
	if _, err := repo.SQL().Exec(`BEGIN;`); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.SQL().Exec(`UPDATE usage_events SET model = 'committed-model'`); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.SQL().Exec(`COMMIT;`); err != nil {
		t.Fatal(err)
	}
	afterCommitFacets, err := repo.GetUsageFacets(ctx, "default", facetFromMS, facetToMS)
	if err != nil || len(afterCommitFacets.Models) != 1 || afterCommitFacets.Models[0].Value != "committed-model" {
		t.Fatalf("committed raw tx did not invalidate facet cache: %+v err=%v", afterCommitFacets.Models, err)
	}

	// Raw rollback must advance affected sequences so a snapshot spanning BEGIN..ROLLBACK
	// cannot store the rolled-back state into any cache.
	spanBefore, ok := repo.mutationSnap()
	if !ok || spanBefore.activeWriters != 0 {
		t.Fatalf("expected clean snapshot before script rollback, got %+v ok=%v", spanBefore, ok)
	}
	// Multi-statement script leaving a transaction open must keep activeMutWriters > 0
	// until the transaction closes, and must not allow rolled-back writes to be cached.
	if _, err := repo.SQL().Exec(`BEGIN; UPDATE usage_events SET model = 'script-temp'`); err != nil {
		t.Fatal(err)
	}
	if midSnap, _ := repo.mutationSnap(); midSnap.activeWriters <= 0 {
		t.Fatalf("expected activeWriters > 0 after open multi-statement BEGIN script, got %+v", midSnap)
	}
	if _, err := repo.GetUsageFacets(ctx, "default", facetFromMS, facetToMS); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.SQL().Exec(`ROLLBACK`); err != nil {
		t.Fatal(err)
	}
	spanAfter, _ := repo.mutationSnap()
	if spanAfter.activeWriters != 0 || spanAfter.usageDirtySeq == spanBefore.usageDirtySeq {
		t.Fatalf("raw rollback must release writers and advance dirty seq: before=%+v after=%+v", spanBefore, spanAfter)
	}
	afterScriptRollback, err := repo.GetUsageFacets(ctx, "default", facetFromMS, facetToMS)
	if err != nil || len(afterScriptRollback.Models) != 1 || afterScriptRollback.Models[0].Value != "committed-model" {
		t.Fatalf("script rollback poisoned facet cache: %+v err=%v", afterScriptRollback.Models, err)
	}

	// A failed raw COMMIT (deferred foreign key violation) leaves SQLite in the
	// transaction; tracking must stay active until ROLLBACK completes.
	if _, err := repo.SQL().Exec(`BEGIN`); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.SQL().Exec(`PRAGMA defer_foreign_keys = ON`); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.SQL().Exec(`UPDATE usage_events SET model = 'deferred-fk-temp'`); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.SQL().Exec(`UPDATE usage_events SET instance_id = 'no-such-instance' WHERE id = (SELECT MIN(id) FROM usage_events)`); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.SQL().Exec(`COMMIT`); err == nil {
		t.Fatal("expected deferred foreign key violation on raw COMMIT")
	}
	if midSnap, _ := repo.mutationSnap(); midSnap.activeWriters <= 0 {
		t.Fatalf("failed raw COMMIT cleared tracking while transaction remained open: %+v", midSnap)
	}
	if _, err := repo.GetUsageFacets(ctx, "default", facetFromMS, facetToMS); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.SQL().Exec(`ROLLBACK`); err != nil {
		t.Fatal(err)
	}
	afterFailedCommitRollback, err := repo.GetUsageFacets(ctx, "default", facetFromMS, facetToMS)
	if err != nil || len(afterFailedCommitRollback.Models) != 1 || afterFailedCommitRollback.Models[0].Value != "committed-model" {
		t.Fatalf("failed raw COMMIT + ROLLBACK poisoned facet cache: %+v err=%v", afterFailedCommitRollback.Models, err)
	}

	// INSERT OR ROLLBACK inside a raw transaction ends the transaction on error;
	// tracking must reconcile back to activeWriters == 0 cleanly.
	if _, err := repo.SQL().Exec(`BEGIN`); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.SQL().Exec(`UPDATE usage_events SET model = 'or-rollback-temp'`); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.SQL().Exec(`INSERT OR ROLLBACK INTO cpa_instances (id, name, base_url, usage_addr, management_key_ciphertext, management_key_nonce, status, created_at, updated_at) VALUES ('default','Dup','http://x','x',x'00',x'00','ok',0,0)`); err == nil {
		t.Fatal("expected PRIMARY KEY conflict on INSERT OR ROLLBACK")
	}
	if snapPostOrRollback, _ := repo.mutationSnap(); snapPostOrRollback.activeWriters != 0 {
		t.Fatalf("INSERT OR ROLLBACK left activeWriters leaked: %+v", snapPostOrRollback)
	}

	// Non-mutating autocommit probe must preserve connection-level pragmas such as
	// `PRAGMA defer_foreign_keys = ON;` (even with a trailing semicolon).
	if _, err := repo.SQL().Exec(`PRAGMA defer_foreign_keys = ON;`); err != nil {
		t.Fatal(err)
	}
	var deferFK int
	if err := repo.SQL().QueryRow(`PRAGMA defer_foreign_keys`).Scan(&deferFK); err != nil {
		t.Fatal(err)
	}
	if deferFK != 1 {
		t.Fatalf("PRAGMA defer_foreign_keys = %d, want 1 (autocommit probe mutated connection state)", deferFK)
	}
	if _, err := repo.SQL().Exec(`PRAGMA defer_foreign_keys = OFF`); err != nil {
		t.Fatal(err)
	}

	// Nested savepoint opened inside a multi-statement script must keep mutation
	// tracking active after releasing only the inner savepoint until the outer
	// savepoint rolls back or releases.
	if _, err := repo.SQL().Exec(`SAVEPOINT outer_sp`); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.SQL().Exec(`SAVEPOINT inner_sp; UPDATE usage_events SET model = 'nested-sp-pending'`); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.SQL().Exec(`RELEASE inner_sp`); err != nil {
		t.Fatal(err)
	}
	if midSnap, _ := repo.mutationSnap(); midSnap.activeWriters <= 0 {
		t.Fatalf("releasing inner savepoint cleared tracking while outer savepoint was still open: %+v", midSnap)
	}
	if _, err := repo.GetUsageFacets(ctx, "default", facetFromMS, facetToMS); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.SQL().Exec(`ROLLBACK`); err != nil {
		t.Fatal(err)
	}
	afterNestedRollback, err := repo.GetUsageFacets(ctx, "default", facetFromMS, facetToMS)
	if err != nil || len(afterNestedRollback.Models) != 1 || afterNestedRollback.Models[0].Value != "committed-model" {
		t.Fatalf("nested script savepoint rollback poisoned facet cache: %+v err=%v", afterNestedRollback.Models, err)
	}
}
