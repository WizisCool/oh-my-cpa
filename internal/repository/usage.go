package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/security"
	"github.com/oh-my-cpa/oh-my-cpa/internal/usage"
)

// Inbox lifecycle states.
const (
	// InboxPending is captured but not yet decoded, or retried after a failure.
	InboxPending = "pending"
	// InboxProcessed produced a usage event.
	InboxProcessed = "processed"
	// InboxDiscarded exhausted its retries; the raw payload is kept for review.
	InboxDiscarded = "discarded"
)

// maxInboxAttempts bounds retries before a poison message is parked out of the
// working set. The raw payload stays on disk for inspection.
const maxInboxAttempts = 12

// UsageInbox is one captured CPA payload.
type UsageInbox struct {
	ID           int64
	InstanceID   string
	SourceMode   string
	MessageHash  string
	RawMessage   string
	Status       string
	AttemptCount int
	LastError    string
	EventKey     string
	PoppedAtMS   int64
}

// AppendUsageInbox persists freshly popped payloads in one transaction.
//
// This is the durability boundary: CPA's queue is destructive, so a payload
// that is not stored here is gone for good. Keep it a single fast write and do
// not decode inside this critical path.
func (r *Repository) AppendUsageInbox(ctx context.Context, instanceID, sourceMode string, payloads []string, poppedAt time.Time) (int, error) {
	if r == nil || r.SQL() == nil {
		return 0, errors.New("repository is not initialized")
	}
	if len(payloads) == 0 {
		return 0, nil
	}
	tx, err := r.SQL().BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin usage inbox append: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	statement, err := tx.PrepareContext(ctx, `
		INSERT INTO usage_inboxes (
			instance_id, source_mode, message_hash, raw_message,
			raw_message_ciphertext, raw_message_nonce, status, popped_at
		) VALUES (?, ?, ?, ?, ?, ?, '`+InboxPending+`', ?)`)
	if err != nil {
		return 0, fmt.Errorf("prepare usage inbox insert: %w", err)
	}
	defer statement.Close()

	poppedMS := poppedAt.UnixMilli()
	written := 0
	for _, payload := range payloads {
		if strings.TrimSpace(payload) == "" || strings.TrimSpace(payload) == "null" {
			continue
		}
		projection := security.RedactPayload(payload)
		messageHash := usage.Hash(projection)
		var ciphertext, nonce []byte
		if r.db.cipher != nil {
			ciphertext, nonce, err = r.db.cipher.Encrypt([]byte(payload))
			if err != nil {
				return written, fmt.Errorf("encrypt usage inbox row: %w", err)
			}
			// The decoder reads the encrypted payload whenever there is one, so the
			// redacted projection would be a second copy nothing reads. Payloads are
			// the largest thing this database stores; keeping one copy halves them.
			projection = ""
		}
		if _, errExec := statement.ExecContext(ctx, instanceID, sourceMode, messageHash, projection, ciphertext, nonce, poppedMS); errExec != nil {
			return written, fmt.Errorf("insert usage inbox row: %w", errExec)
		}
		written++
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit usage inbox append: %w", err)
	}
	if written > 0 {
		r.bumpAnalyticsRevision()
	}
	return written, nil
}

// ClaimUsageInboxBatch loads pending rows oldest-first for decoding.
func (r *Repository) ClaimUsageInboxBatch(ctx context.Context, limit int) ([]UsageInbox, error) {
	if r == nil || r.SQL() == nil {
		return nil, errors.New("repository is not initialized")
	}
	if limit <= 0 {
		limit = 200
	}
	rows, err := r.SQL().QueryContext(ctx, `
		SELECT id, instance_id, source_mode, message_hash, raw_message,
		       raw_message_ciphertext, raw_message_nonce, status, attempt_count,
		       COALESCE(last_error, ''), popped_at
		FROM usage_inboxes
		WHERE status = '`+InboxPending+`'
		ORDER BY id ASC
		LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("claim usage inbox batch: %w", err)
	}
	defer rows.Close()

	var items []UsageInbox
	for rows.Next() {
		var item UsageInbox
		var ciphertext, nonce []byte
		if errScan := rows.Scan(&item.ID, &item.InstanceID, &item.SourceMode, &item.MessageHash,
			&item.RawMessage, &ciphertext, &nonce, &item.Status, &item.AttemptCount,
			&item.LastError, &item.PoppedAtMS); errScan != nil {
			return nil, fmt.Errorf("scan usage inbox row: %w", errScan)
		}
		if len(ciphertext) > 0 {
			if r.db.cipher == nil {
				return nil, errors.New("usage inbox encryption key is unavailable")
			}
			plaintext, errDecrypt := r.db.cipher.Decrypt(ciphertext, nonce)
			if errDecrypt != nil {
				return nil, fmt.Errorf("decrypt usage inbox row: %w", errDecrypt)
			}
			item.RawMessage = string(plaintext)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate usage inbox rows: %w", err)
	}
	return items, nil
}

// LatestUsageInboxID reports the highest inbox row written so far.
//
// It is the barrier a manual sync waits on: rows at or below the value observed
// right after a capture pass are exactly the rows that pass could have produced,
// so waiting for them to leave `pending` is a bounded wait even while CPA keeps
// delivering new records.
func (r *Repository) LatestUsageInboxID(ctx context.Context) (int64, error) {
	if r == nil || r.SQL() == nil {
		return 0, errors.New("repository is not initialized")
	}
	var latest sql.NullInt64
	if err := r.SQL().QueryRowContext(ctx, `SELECT MAX(id) FROM usage_inboxes`).Scan(&latest); err != nil {
		return 0, fmt.Errorf("read latest usage inbox id: %w", err)
	}
	return latest.Int64, nil
}

// CountPendingUsageInboxBefore counts inbox rows at or below watermark that still
// await decoding. Rows above the watermark are deliberately excluded: they were
// captured after the pass being waited on, so they belong to the next refresh.
func (r *Repository) CountPendingUsageInboxBefore(ctx context.Context, watermark int64) (int64, error) {
	return r.countUsageInboxBefore(ctx, InboxPending, watermark)
}

// CountUndecodableUsageInboxBefore counts inbox rows at or below watermark whose
// payload could not be decoded. They are terminal: no event will ever appear for
// them, so a wait that only watched `pending` would call the barrier satisfied
// while silently dropping records.
func (r *Repository) CountUndecodableUsageInboxBefore(ctx context.Context, watermark int64) (int64, error) {
	return r.countUsageInboxBefore(ctx, InboxDiscarded, watermark)
}

// CountUndecodableUsageInboxBetween counts undecodable inbox rows above floor and
// at or below watermark: the rows one capture pass produced, whoever discarded them.
func (r *Repository) CountUndecodableUsageInboxBetween(ctx context.Context, floor, watermark int64) (int64, error) {
	return r.countUsageInboxBetween(ctx, InboxDiscarded, floor, watermark)
}

// CountProcessedUsageInboxBetween counts this capture pass's decoded rows,
// including those the background processor committed before its barrier began.
func (r *Repository) CountProcessedUsageInboxBetween(ctx context.Context, floor, watermark int64) (int64, error) {
	return r.countUsageInboxBetween(ctx, InboxProcessed, floor, watermark)
}

func (r *Repository) countUsageInboxBetween(ctx context.Context, status string, floor, watermark int64) (int64, error) {
	if r == nil || r.SQL() == nil {
		return 0, errors.New("repository is not initialized")
	}
	if watermark <= floor {
		return 0, nil
	}
	var count int64
	if err := r.SQL().QueryRowContext(ctx, `
		SELECT COUNT(1) FROM usage_inboxes
		WHERE status = ? AND id > ? AND id <= ?`, status, floor, watermark).Scan(&count); err != nil {
		return 0, fmt.Errorf("count %s usage inbox rows: %w", status, err)
	}
	return count, nil
}

func (r *Repository) countUsageInboxBefore(ctx context.Context, status string, watermark int64) (int64, error) {
	if r == nil || r.SQL() == nil {
		return 0, errors.New("repository is not initialized")
	}
	if watermark <= 0 {
		return 0, nil
	}
	var count int64
	if err := r.SQL().QueryRowContext(ctx, `
		SELECT COUNT(1) FROM usage_inboxes
		WHERE status = ? AND id <= ?`, status, watermark).Scan(&count); err != nil {
		return 0, fmt.Errorf("count %s usage inbox rows: %w", status, err)
	}
	return count, nil
}

// UsageDecoded pairs an inbox row with the event decoded from it.
type UsageDecoded struct {
	InboxID int64
	Event   usage.Event
}

// CommitUsageDecoded inserts events and marks their inbox rows processed in one
// transaction.
//
// Doing this in two steps would leave a crash window where a payload is stored
// but flagged pending, and replaying it would double count the request.
func (r *Repository) CommitUsageDecoded(ctx context.Context, decoded []UsageDecoded) (int, error) {
	if r == nil || r.SQL() == nil {
		return 0, errors.New("repository is not initialized")
	}
	if len(decoded) == 0 {
		return 0, nil
	}
	ctx = withUsageEventAppendContext(ctx)
	tx, err := r.SQL().BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin usage commit: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	insert, err := tx.PrepareContext(ctx, usageEventInsertPrefix+usageEventPlaceholders)
	if err != nil {
		return 0, fmt.Errorf("prepare usage event insert: %w", err)
	}
	defer insert.Close()

	mark, err := tx.PrepareContext(ctx, `
		UPDATE usage_inboxes
		SET status = '`+InboxProcessed+`', event_key = ?, processed_at = ?, last_error = NULL
		WHERE id = ?`)
	if err != nil {
		return 0, fmt.Errorf("prepare usage inbox update: %w", err)
	}
	defer mark.Close()

	createdMS := time.Now().UnixMilli()
	prices := newPriceBook(tx)
	args := make([]any, 0, usageEventColumnCount)
	committed := 0
	for _, item := range decoded {
		event := r.sanitizeUsageEvent(item.Event)
		locked, err := lockUsagePrice(ctx, prices, event)
		if err != nil {
			return 0, err
		}
		args = appendUsageEventValues(args[:0], event, locked, createdMS)
		if _, errExec := insert.ExecContext(ctx, args...); errExec != nil {
			return 0, fmt.Errorf("insert usage event %s: %w", event.EventKey, errExec)
		}
		if _, errExec := mark.ExecContext(ctx, event.EventKey, createdMS, item.InboxID); errExec != nil {
			return 0, fmt.Errorf("mark usage inbox %d: %w", item.InboxID, errExec)
		}
		committed++
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit usage events: %w", err)
	}
	if committed > 0 {
		r.bumpAnalyticsRevision()
	}
	return committed, nil
}

// MarkUsageUndecodable records a failed decode attempt for a batch of rows and
// returns how many were updated.
func (r *Repository) MarkUsageUndecodable(ctx context.Context, ids []int64, reason string) (int, error) {
	if r == nil || r.SQL() == nil {
		return 0, errors.New("repository is not initialized")
	}
	if len(ids) == 0 {
		return 0, nil
	}
	tx, err := r.SQL().BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin undecodable inbox update: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	stmt, err := tx.PrepareContext(ctx, `
		UPDATE usage_inboxes
		SET attempt_count = attempt_count + 1,
		    last_error = ?,
		    status = CASE WHEN attempt_count + 1 >= ? THEN ? ELSE ? END
		WHERE id = ?`)
	if err != nil {
		return 0, fmt.Errorf("prepare undecodable inbox update: %w", err)
	}
	defer stmt.Close()

	redacted := security.RedactText(truncate(reason, 500))
	for index, id := range ids {
		if _, errExec := stmt.ExecContext(ctx, redacted, maxInboxAttempts, InboxDiscarded, InboxPending, id); errExec != nil {
			return index, fmt.Errorf("mark usage inbox failure: %w", errExec)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit undecodable inbox update: %w", err)
	}
	r.bumpAnalyticsRevision()
	return len(ids), nil
}

// MarkUsageInboxProcessed links a captured payload to the event it produced.
func (r *Repository) MarkUsageInboxProcessed(ctx context.Context, id int64, eventKey string) error {
	if r == nil || r.SQL() == nil {
		return errors.New("repository is not initialized")
	}
	if _, err := r.SQL().ExecContext(ctx, `
		UPDATE usage_inboxes
		SET status = ?, event_key = ?, processed_at = ?, last_error = NULL
		WHERE id = ?`,
		InboxProcessed, eventKey, time.Now().UnixMilli(), id); err != nil {
		return fmt.Errorf("mark usage inbox processed: %w", err)
	}
	r.bumpAnalyticsRevision()
	return nil
}

// MarkUsageInboxFailure records a decode attempt and parks poison payloads as
// discarded so a single bad message cannot stall the pipeline forever.
func (r *Repository) MarkUsageInboxFailure(ctx context.Context, id int64, reason string) error {
	if r == nil || r.SQL() == nil {
		return errors.New("repository is not initialized")
	}
	// One statement is enough: on the right-hand side attempt_count still holds
	// the pre-update value, so the threshold is evaluated against the new count.
	if _, err := r.SQL().ExecContext(ctx, `
		UPDATE usage_inboxes
		SET attempt_count = attempt_count + 1,
		    last_error = ?,
		    status = CASE WHEN attempt_count + 1 >= ? THEN ? ELSE ? END
		WHERE id = ?`,
		security.RedactText(truncate(reason, 500)), maxInboxAttempts, InboxDiscarded, InboxPending, id); err != nil {
		return fmt.Errorf("mark usage inbox failure: %w", err)
	}
	r.bumpAnalyticsRevision()
	return nil
}

// UsagePipelineStats summarises what the pipeline has stored so far.
type UsagePipelineStats struct {
	Events       int64
	ErrorEvents  int64
	Pending      int64
	Processed    int64
	Discarded    int64
	FirstEventMS *int64
	LastEventMS  *int64
	// CheckpointFacts is the highest request record id folded into the usage facts.
	CheckpointFacts int64
}

// StatsUsagePipeline reports pipeline fill state for the status endpoint.
func (r *Repository) StatsUsagePipeline(ctx context.Context) (UsagePipelineStats, error) {
	var stats UsagePipelineStats
	if r == nil || r.SQL() == nil {
		return stats, errors.New("repository is not initialized")
	}
	// Standalone COUNT(*) uses SQLite's page-level OP_Count counter rather than
	// stepping every row, and endpoint seeks read the first/last B-tree entry in O(1).
	var firstMS, lastMS int64
	err := r.SQL().QueryRowContext(ctx, `
		SELECT (SELECT COUNT(*) FROM usage_events),
		       COALESCE((SELECT timestamp_ms FROM usage_events ORDER BY timestamp_ms ASC LIMIT 1), 0),
		       COALESCE((SELECT timestamp_ms FROM usage_events ORDER BY timestamp_ms DESC LIMIT 1), 0)`).Scan(&stats.Events, &firstMS, &lastMS)
	if err != nil {
		return stats, fmt.Errorf("read usage event stats: %w", err)
	}
	// An empty table has no span to report, so the bounds stay null and the UI
	// can distinguish "no data yet" from "data at epoch zero".
	if stats.Events > 0 {
		stats.FirstEventMS = &firstMS
		stats.LastEventMS = &lastMS
	}
	if err := r.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM error_events`).Scan(&stats.ErrorEvents); err != nil {
		return stats, fmt.Errorf("read error event stats: %w", err)
	}
	if err := r.SQL().QueryRowContext(ctx, `
		SELECT
			(SELECT COUNT(*) FROM usage_inboxes WHERE status = '`+InboxPending+`'),
			(SELECT COUNT(*) FROM usage_inboxes WHERE status = '`+InboxProcessed+`'),
			(SELECT COUNT(*) FROM usage_inboxes WHERE status = '`+InboxDiscarded+`')`).Scan(&stats.Pending, &stats.Processed, &stats.Discarded); err != nil {
		return stats, fmt.Errorf("read usage inbox stats: %w", err)
	}
	if stats.CheckpointFacts, err = r.UsageCheckpoint(ctx, CheckpointFacts); err != nil {
		return stats, err
	}
	return stats, nil
}

// CountPendingUsageInbox reports how many captured payloads still wait to be
// decoded.
//
// The dashboard asks on every full load, so this is the one number it needs and
// nothing else: StatsUsagePipeline also counts every request record and every
// decoded payload, which is a scan that grows with the store.
func (r *Repository) CountPendingUsageInbox(ctx context.Context) (int64, error) {
	if r == nil || r.SQL() == nil {
		return 0, errors.New("repository is not initialized")
	}
	var pending int64
	if err := r.SQL().QueryRowContext(ctx,
		`SELECT COUNT(*) FROM usage_inboxes WHERE status = '`+InboxPending+`'`).Scan(&pending); err != nil {
		return 0, fmt.Errorf("count pending usage inbox: %w", err)
	}
	return pending, nil
}

// CaptureErrorEvent decodes and stores one CPA errors-channel payload.
//
// Error notifications never enter the usage inbox: they have no request_id, so
// replaying them through the usage decoder would burn retries and then discard
// perfectly good data.
func (r *Repository) CaptureErrorEvent(ctx context.Context, instanceID, raw string, observedAt time.Time) error {
	if r == nil || r.SQL() == nil {
		return errors.New("repository is not initialized")
	}
	event, err := usage.DecodeErrorEventWithFingerprinter(raw, instanceID, observedAt, r.db.Cipher())
	if err != nil {
		return err
	}
	return r.InsertErrorEvent(ctx, event)
}

// PendingUsageInboxCount reports backlog for the ingest status endpoint.
func (r *Repository) PendingUsageInboxCount(ctx context.Context) (int64, error) {
	return r.CountPendingUsageInbox(ctx)
}

// usageEventInsertPrefix and usageEventValues are the one column list both insert
// paths write, so the two cannot drift apart.
const usageEventInsertPrefix = `
		INSERT INTO usage_events (
			instance_id, event_key, api_group_key, api_group_label, api_key_mask, provider, endpoint, auth_type, request_id,
			client_ip, x_forwarded_for, user_agent, client_agent, client_prefix, model, model_alias, reasoning_effort,
			service_tier, effective_service_tier, response_service_tier, executor_type, timestamp_ms, source, auth_index, account_id,
			failed, generate, latency_ms, ttft_ms,
			input_tokens, output_tokens, reasoning_tokens, cached_tokens,
			cache_read_tokens, cache_creation_tokens, total_tokens, created_at_ms, cost_nanos, price_version_id, pricing_status,
			stream, channel_version_id, price_tier, response_model, model_substituted,
			fail_status_code, fail_body, fail_code, response_headers, access_provider, is_native_key,
			billed_service_tier, billed_service_tier_source, token_accounting, structured_usage,
			upstream_endpoint, upstream_origin, upstream_transport
		) VALUES `

const usageEventColumnCount = 58

var usageEventPlaceholders = "(" + strings.TrimSuffix(strings.Repeat("?, ", usageEventColumnCount), ", ") + ")"

// 4 rows * 54 columns = 216 bind parameters: modernc.org/sqlite's (*conn).bind
// scans args quadratically per parameter, so smaller chunks avoid O(N^2) bind
// overhead while still amortizing statement parsing across multi-row inserts.
const usageEventInsertChunkRows = 4

func appendUsageEventValues(dst []any, event usage.Event, locked lockedPrice, createdMS int64) []any {
	var accountingVal any
	if event.Accounting != nil {
		accountingVal = encodeTokenAccounting(event.Accounting)
	}
	var structuredVal any
	if event.StructuredUsage != nil || len(event.PluginMeasurements) > 0 {
		value := structuredUsageValue{details: event.StructuredUsage}
		if len(event.PluginMeasurements) > 0 {
			value.plugin = usage.ResolvePluginUsage(event.ExecutorType, event.PluginMeasurements)
		}
		structuredVal = value
	}
	return append(dst,
		event.InstanceID, event.EventKey, event.APIGroupKey, event.APIGroupLabel, event.APIKeyMask,
		event.Provider, event.Endpoint,
		event.AuthType, event.RequestID, event.ClientIP, event.XForwardedFor, event.UserAgent, event.ClientAgent, event.ClientPrefix,
		event.Model, event.ModelAlias, event.ReasoningEffort, event.ServiceTier, event.EffectiveServiceTier,
		event.ResponseServiceTier, event.ExecutorType, event.TimestampMS, event.Source,
		event.AuthIndex, event.AccountID, boolInt(event.Failed), boolInt(event.Generate), event.LatencyMS,
		event.TTFTMS, event.InputTokens, event.OutputTokens, event.ReasoningTokens,
		event.CachedTokens, event.CacheReadTokens, event.CacheCreationTokens,
		event.TotalTokens, createdMS, locked.cost, locked.version, locked.status, boolPtrInt(event.Stream),
		locked.channelVersion, locked.tier, event.ResponseModel, boolInt(event.ModelSubstituted),
		event.FailStatusCode, event.FailBody, event.FailCode, event.ResponseHeaders, event.AccessProvider, boolInt(event.IsNativeKey),
		locked.serviceTier, locked.serviceTierSource, accountingVal, structuredVal,
		event.UpstreamEndpoint, event.UpstreamOrigin, event.UpstreamTransport,
	)
}

func (r *Repository) insertSanitizedUsageEventsTx(ctx context.Context, tx *sql.Tx, sanitized []usage.Event, createdMS int64) (int64, error) {
	prices := newPriceBook(tx)
	var fullChunkStmt *sql.Stmt
	if len(sanitized) >= usageEventInsertChunkRows {
		fullChunkSQL := usageEventInsertPrefix + strings.TrimSuffix(strings.Repeat(usageEventPlaceholders+", ", usageEventInsertChunkRows), ", ")
		stmt, errPrep := tx.PrepareContext(ctx, fullChunkSQL)
		if errPrep != nil {
			return 0, fmt.Errorf("prepare usage event insert: %w", errPrep)
		}
		defer stmt.Close()
		fullChunkStmt = stmt
	}
	var lastID int64
	args := make([]any, 0, min(len(sanitized), usageEventInsertChunkRows)*usageEventColumnCount)
	for start := 0; start < len(sanitized); start += usageEventInsertChunkRows {
		chunk := sanitized[start:min(start+usageEventInsertChunkRows, len(sanitized))]
		args = args[:0]
		for _, event := range chunk {
			locked, err := lockUsagePrice(ctx, prices, event)
			if err != nil {
				return 0, err
			}
			args = appendUsageEventValues(args, event, locked, createdMS)
		}
		var (
			result  sql.Result
			errExec error
		)
		if len(chunk) == usageEventInsertChunkRows && fullChunkStmt != nil {
			result, errExec = fullChunkStmt.ExecContext(ctx, args...)
		} else {
			result, errExec = tx.ExecContext(ctx, usageEventInsertPrefix+strings.TrimSuffix(strings.Repeat(usageEventPlaceholders+", ", len(chunk)), ", "), args...)
		}
		if errExec != nil {
			return lastID, fmt.Errorf("insert usage event: %w", errExec)
		}
		// Rows of one statement take consecutive ids, so the last one is the highest.
		if id, errLast := result.LastInsertId(); errLast == nil && id > lastID {
			lastID = id
		}
	}
	return lastID, nil
}

// InsertUsageEvents stores decoded events and returns the highest row id, which
// the aggregation checkpoint uses as its watermark.
func (r *Repository) InsertUsageEvents(ctx context.Context, events []usage.Event) (int64, error) {
	if r == nil || r.SQL() == nil {
		return 0, errors.New("repository is not initialized")
	}
	if len(events) == 0 {
		return 0, nil
	}
	ctx = withUsageEventAppendContext(ctx)
	tx, err := r.SQL().BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin usage event insert: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	createdMS := time.Now().UnixMilli()
	sanitized := make([]usage.Event, len(events))
	for i, event := range events {
		sanitized[i] = r.sanitizeUsageEvent(event)
	}
	lastID, err := r.insertSanitizedUsageEventsTx(ctx, tx, sanitized, createdMS)
	if err != nil {
		return lastID, err
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit usage event insert: %w", err)
	}
	r.bumpAnalyticsRevision()
	return lastID, nil
}

// InsertErrorEvent stores one credential error notification.
func (r *Repository) InsertErrorEvent(ctx context.Context, event usage.ErrorEvent) error {
	if r == nil || r.SQL() == nil {
		return errors.New("repository is not initialized")
	}
	_, err := r.SQL().ExecContext(ctx, `
		INSERT INTO error_events (
			instance_id, event_key, request_id, provider, model, auth_id, auth_index,
			status_code, code, body, retryable, auth_status, auth_disabled, auth_unavailable,
			quota_exceeded, quota_reason, next_retry_after_ms, next_recover_at_ms,
			backoff_level, timestamp_ms, created_at_ms, cooldown_model, model_quota_exceeded,
			model_quota_reason, model_next_retry_after_ms, model_next_recover_at_ms, model_backoff_level,
			auth_quota_aggregate, model_quota_inherited
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(event_key) DO NOTHING`,
		security.RedactText(truncate(event.InstanceID, 256)),
		security.RedactText(truncate(event.EventKey, 256)),
		security.RedactText(truncate(event.RequestID, 256)),
		security.RedactText(truncate(event.Provider, 256)),
		security.RedactText(truncate(event.Model, 256)),
		security.FingerprintOrRedacted(r.db.Cipher(), "error-auth-id", event.AuthID),
		security.RedactText(truncate(event.AuthIndex, 256)), event.StatusCode,
		security.RedactText(truncate(event.Code, 256)), security.RedactText(truncate(event.Body, 4000)),
		boolInt(event.Retryable), security.RedactText(truncate(event.AuthStatus, 512)),
		boolInt(event.AuthDisabled), boolInt(event.AuthUnavailable), boolInt(event.QuotaExceeded),
		security.RedactText(truncate(event.QuotaReason, 512)), event.NextRetryAfterMS,
		event.NextRecoverAtMS, event.BackoffLevel, event.TimestampMS, time.Now().UnixMilli(),
		security.RedactText(truncate(event.CooldownModel, 256)), boolInt(event.ModelQuotaExceeded),
		security.RedactText(truncate(event.ModelQuotaReason, 512)), event.ModelNextRetryAfterMS,
		event.ModelNextRecoverAtMS, event.ModelBackoffLevel, boolInt(event.AuthQuotaAggregate), boolInt(event.ModelQuotaInherited))
	if err != nil {
		return fmt.Errorf("insert error event: %w", err)
	}
	return nil
}

// UsageCheckpoint reads the last folded event id for a grain.
func (r *Repository) UsageCheckpoint(ctx context.Context, name string) (int64, error) {
	if r == nil || r.SQL() == nil {
		return 0, errors.New("repository is not initialized")
	}
	var lastID int64
	err := r.SQL().QueryRowContext(ctx, `
		SELECT last_usage_event_id FROM usage_aggregation_checkpoints WHERE name = ?`, name).Scan(&lastID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("read usage checkpoint %s: %w", name, err)
	}
	return lastID, nil
}

// SetUsageCheckpoint advances a grain's watermark. It only ever moves forward so
// a racing aggregation pass cannot rewind progress.
func (r *Repository) SetUsageCheckpoint(ctx context.Context, name string, lastEventID int64) error {
	if r == nil || r.SQL() == nil {
		return errors.New("repository is not initialized")
	}
	if lastEventID <= 0 {
		return nil
	}
	nowMS := time.Now().UnixMilli()
	_, err := r.SQL().ExecContext(ctx, `
		INSERT INTO usage_aggregation_checkpoints (name, last_usage_event_id, stats_updated_at_ms, created_at_ms, updated_at_ms)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET
			last_usage_event_id = CASE WHEN excluded.last_usage_event_id > usage_aggregation_checkpoints.last_usage_event_id
				THEN excluded.last_usage_event_id ELSE usage_aggregation_checkpoints.last_usage_event_id END,
			stats_updated_at_ms = excluded.stats_updated_at_ms,
			updated_at_ms = excluded.updated_at_ms`,
		name, lastEventID, nowMS, nowMS, nowMS)
	if err != nil {
		return fmt.Errorf("advance usage checkpoint %s: %w", name, err)
	}
	r.bumpAnalyticsMetaRevision()
	return nil
}

func boolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func boolPtrInt(value *bool) any {
	if value == nil {
		return nil
	}
	if *value {
		return 1
	}
	return 0
}

// sanitizeUsageEvent applies the persistence boundary's shape and privacy rules.
// Client addresses are canonicalized diagnostic values, not anonymized list
// fields: the list projection omits them, while the protected detail view can
// show the exact peer and proxy chain.
func (r *Repository) sanitizeUsageEvent(event usage.Event) usage.Event {
	rawEndpoint := event.Endpoint
	event.InstanceID = persistedText(event.InstanceID, 256)
	event.EventKey = persistedText(event.EventKey, 256)
	event.RequestID = persistedText(event.RequestID, 256)
	event.Provider = persistedText(event.Provider, 256)
	event.Endpoint = security.PublicEndpoint(rawEndpoint)
	event.AuthType = persistedText(event.AuthType, 128)
	event.AuthIndex = persistedText(event.AuthIndex, 256)
	event.AccountID = persistedText(event.AccountID, 256)
	event.AccessProvider = persistedText(event.AccessProvider, 256)
	event.Model = persistedText(event.Model, 256)
	event.ModelAlias = persistedPointer(event.ModelAlias, 256)
	event.ReasoningEffort = persistedText(event.ReasoningEffort, 128)
	event.ServiceTier = persistedText(event.ServiceTier, 128)
	event.EffectiveServiceTier = persistedText(event.EffectiveServiceTier, 128)
	event.ResponseServiceTier = persistedText(event.ResponseServiceTier, 128)
	event.ResponseModel = persistedText(event.ResponseModel, 256)
	// Redaction can blank the served model; a verdict about a name the record no
	// longer carries would be a flag the console cannot explain.
	event.ModelSubstituted = event.ModelSubstituted && event.ResponseModel != ""
	if !event.Failed || event.FailStatusCode < 100 || event.FailStatusCode > 599 {
		event.FailStatusCode = 0
	}
	event.FailCode = usage.NormalizeFailureCode(event.FailCode)
	if !event.Failed {
		event.FailBody = ""
		event.FailCode = ""
	}
	event.FailBody = persistedText(event.FailBody, usage.MaxFailBodyRunes)
	if event.ResponseHeaders != "" {
		event.ResponseHeaders = usage.EncodeResponseHeaders(usage.DecodeResponseHeaders(event.ResponseHeaders))
	}
	event.UpstreamEndpoint = usage.NormalizeUpstreamEndpoint(event.UpstreamEndpoint)
	event.UpstreamOrigin = usage.NormalizeUpstreamOrigin(event.UpstreamOrigin)
	event.UpstreamTransport = usage.NormalizeUpstreamTransport(event.UpstreamTransport)
	event.ExecutorType = persistedText(event.ExecutorType, 128)
	event.Source = r.persistedFingerprint("usage-source", event.Source)
	event.APIGroupKey, event.APIGroupLabel = r.persistedAPIGroup(event.APIGroupKey, event.APIGroupLabel, event.Provider, event.Endpoint)
	// The mask is non-reversible by construction, so it must bypass
	// persistedText/RedactText: those match the "sk-..." shape and would replace
	// the label with the redaction marker.
	event.APIKeyMask = boundedMask(event.APIKeyMask)
	rawUserAgent := pointerValue(event.UserAgent)
	event.ClientIP = persistedPointerWith(event.ClientIP, security.NormalizeClientIP)
	event.XForwardedFor = persistedPointerWith(event.XForwardedFor, security.NormalizeForwardedFor)
	event.UserAgent = security.MinimizeUserAgent(rawUserAgent)
	event.ClientAgent, event.ClientPrefix = usage.PersistedClientAttribution(event.ClientAgent, event.ClientPrefix, rawUserAgent, rawEndpoint)
	event.LatencyMS = nonNegative(event.LatencyMS)
	event.TTFTMS = nonNegativePointer(event.TTFTMS)
	event.InputTokens = nonNegative(event.InputTokens)
	event.OutputTokens = nonNegative(event.OutputTokens)
	event.ReasoningTokens = nonNegative(event.ReasoningTokens)
	event.CachedTokens = nonNegative(event.CachedTokens)
	event.CacheReadTokens = nonNegative(event.CacheReadTokens)
	event.CacheCreationTokens = nonNegative(event.CacheCreationTokens)
	event.TotalTokens = nonNegative(event.TotalTokens)
	return event
}

func (r *Repository) persistedAPIGroup(value, label, provider, endpoint string) (string, string) {
	value = strings.TrimSpace(value)
	switch strings.ToLower(strings.TrimSpace(label)) {
	case "api_key", "apikey":
		return r.persistedFingerprint("usage-api-key", value), "api_key"
	case "provider":
		value = persistedText(value, 256)
		if value == "" {
			return "unknown", "unknown"
		}
		return value, "provider"
	case "endpoint":
		if safe := security.PublicEndpoint(value); safe != "" {
			return safe, "endpoint"
		}
		return "unknown", "unknown"
	case "unknown":
		if value == "" {
			return "unknown", "unknown"
		}
	}
	if value == "" {
		return "unknown", "unknown"
	}
	if strings.HasPrefix(value, "hmac:") || value == security.RedactedValue {
		return value, "api_key"
	}
	if safe := security.PublicEndpoint(value); safe != "" {
		return safe, "endpoint"
	}
	if strings.TrimSpace(provider) != "" && strings.TrimSpace(provider) == value {
		return persistedText(provider, 256), "provider"
	}
	if strings.TrimSpace(endpoint) != "" && strings.TrimSpace(endpoint) == value {
		if safe := security.PublicEndpoint(endpoint); safe != "" {
			return safe, "endpoint"
		}
	}
	return r.persistedFingerprint("usage-api-key", value), "api_key"
}

func (r *Repository) persistedFingerprint(purpose, value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	if strings.HasPrefix(value, "hmac:") || value == security.RedactedValue {
		return value
	}
	return security.FingerprintOrRedacted(r.db.Cipher(), purpose, value)
}

// UsageClientKeyPurpose is the HMAC purpose behind `usage_events.api_group_key`.
//
// It is exported because a client key has to be fingerprinted with exactly this
// purpose for anything to be joinable to the usage records: the HMAC key and
// purpose together define the output, so the same key under a different purpose
// is an unrelated value. The key-management page used to fingerprint its list
// under "client-key", which produced an identity that matched no request record.
const UsageClientKeyPurpose = "usage-api-key"

// UsageClientKeyFingerprint derives the identity a client key has in the usage
// records, so a name can be attached to the requests that key actually served.
//
// Returning an error rather than a fallback is deliberate. `persistedFingerprint`
// substitutes the fixed `[redacted]` marker when the cipher is unavailable, and
// that value is shared by every key whose fingerprint failed - an alias written
// under it would show one key's name on another key's requests. Callers that
// attach a name must refuse the write instead.
func (r *Repository) UsageClientKeyFingerprint(value string) (string, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "", fmt.Errorf("%w: client key is empty", ErrClientKeyAliasInvalid)
	}
	// An already-fingerprinted value is passed through, which is what makes the
	// repository's own persisted rows idempotent and lets a caller verify a value
	// it took from storage without re-hashing it.
	if strings.HasPrefix(trimmed, "hmac:") {
		return trimmed, nil
	}
	if r == nil || r.SQL() == nil {
		return "", errors.New("repository is not initialized")
	}
	fingerprint, err := security.Fingerprint(r.db.Cipher(), UsageClientKeyPurpose, trimmed)
	if err != nil {
		return "", fmt.Errorf("fingerprint client key: %w", err)
	}
	if fingerprint == "" || fingerprint == security.RedactedValue {
		return "", fmt.Errorf("%w: client key fingerprint is unavailable", ErrClientKeyAliasInvalid)
	}
	return fingerprint, nil
}

// boundedMask accepts a value already shaped like a display mask, normalizing
// the legacy filler so reinserted or imported rows keep working. Anything else
// (a raw key, a fingerprint, empty) is dropped rather than stored, so a caller
// that forgets to mask cannot leak a secret through this column. Shape checking
// is defense in depth: provenance comes from masking at ingestion.
func boundedMask(value string) string {
	value = security.NormalizeMask(value)
	if !security.IsMask(value) || len([]rune(value)) > 128 {
		return ""
	}
	return value
}

func persistedText(value string, limit int) string {
	value = security.RedactText(strings.TrimSpace(value))
	if limit > 0 && len([]rune(value)) > limit {
		return string([]rune(value)[:limit])
	}
	return value
}

func persistedPointer(value *string, limit int) *string {
	if value == nil {
		return nil
	}
	cleaned := persistedText(*value, limit)
	if cleaned == "" {
		return nil
	}
	return &cleaned
}

func persistedPointerWith(value *string, mask func(string) *string) *string {
	if value == nil {
		return nil
	}
	return mask(*value)
}

func pointerValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func nonNegative(value int64) int64 {
	if value < 0 {
		return 0
	}
	return value
}

func nonNegativePointer(value *int64) *int64 {
	if value == nil {
		return nil
	}
	cleaned := nonNegative(*value)
	return &cleaned
}

func truncate(value string, limit int) string {
	if limit <= 0 || len(value) <= limit {
		return value
	}
	return value[:limit] + "…"
}
