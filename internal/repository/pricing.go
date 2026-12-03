package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/pricing"
)

// ModelPrice is the shared price row type; the repository stores and reports
// exactly the domain struct the pricing package validates.
type ModelPrice = pricing.ModelPrice

// PricingSyncState is the durable result of the last OpenRouter sync. Running
// is an in-memory property of the service and is never trusted from disk.
type PricingSyncState = pricing.SyncState

// pricingSyncStateSelect reads last_success_at_ms through a typeof() guard: SQLite
// does not enforce column types, so the defective upsert below once stored TEXT in an
// INTEGER column, and one unreadable bookkeeping field must not take the whole
// pricing page down. Migration 016 repairs the stored rows; the guard keeps a dirty
// row non-fatal.
const pricingSyncStateSelect = `SELECT source,
	CASE WHEN typeof(last_success_at_ms) = 'integer' THEN last_success_at_ms ELSE NULL END AS last_success_at_ms,
	last_error, last_matched, last_unmatched, updated_at_ms,
	CASE WHEN typeof(auto_sync_interval_hours) = 'integer' THEN auto_sync_interval_hours ELSE 24 END AS auto_sync_interval_hours,
 (SELECT updated_at_ms FROM pricing_catalog_state WHERE id=1)
	FROM pricing_sync_state`

func scanPricingSyncState(row *sql.Row, state *pricing.SyncState) error {
	var lastSuccess sql.NullInt64
	var updatedAt sql.NullInt64
	var autoSyncHours sql.NullInt64
	if err := row.Scan(&state.Source, &lastSuccess, &state.LastError, &state.LastMatched, &state.LastUnmatched, &updatedAt, &autoSyncHours, &state.CatalogUpdatedAtMS); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return err
		}
		return fmt.Errorf("scan pricing sync state: %w", err)
	}
	if lastSuccess.Valid {
		value := lastSuccess.Int64
		state.LastSuccessAtMS = &value
	}
	if updatedAt.Valid {
		state.UpdatedAtMS = updatedAt.Int64
	}
	if autoSyncHours.Valid {
		state.AutoSyncIntervalHours = autoSyncHours.Int64
	} else {
		state.AutoSyncIntervalHours = 24
	}
	return nil
}

// ListModelPrices returns every price row ordered by model.
func (r *Repository) ListModelPrices(ctx context.Context) ([]ModelPrice, error) {
	if err := r.requirePricingSchema(ctx); err != nil {
		return nil, err
	}
	withEndpoint, err := r.hasEndpointProvenance(ctx)
	if err != nil {
		return nil, err
	}
	query := `SELECT model, prompt_price_per_1m, completion_price_per_1m, cache_read_price_per_1m,
 cache_write_price_per_1m, price_multiplier, tiers_json, source, upstream_id, match_kind, synced_at_ms, updated_at_ms
 FROM model_prices ORDER BY model`
	if withEndpoint {
		query = `SELECT model, prompt_price_per_1m, completion_price_per_1m, cache_read_price_per_1m,
 cache_write_price_per_1m, price_multiplier, tiers_json, source, upstream_id, endpoint_provider, endpoint_tag, match_kind, synced_at_ms, updated_at_ms
 FROM model_prices ORDER BY model`
	}
	rows, err := r.SQL().QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("list model prices: %w", err)
	}
	defer rows.Close()
	result := make([]ModelPrice, 0, 64)
	for rows.Next() {
		var row ModelPrice
		var tiers string
		if withEndpoint {
			err = rows.Scan(&row.Model, &row.PromptPricePer1M, &row.CompletionPer1M, &row.CacheReadPer1M, &row.CacheWritePer1M,
				&row.PriceMultiplier, &tiers, &row.Source, &row.UpstreamID, &row.EndpointProvider, &row.EndpointTag, &row.MatchKind, &row.SyncedAtMS, &row.UpdatedAtMS)
		} else {
			err = rows.Scan(&row.Model, &row.PromptPricePer1M, &row.CompletionPer1M, &row.CacheReadPer1M, &row.CacheWritePer1M,
				&row.PriceMultiplier, &tiers, &row.Source, &row.UpstreamID, &row.MatchKind, &row.SyncedAtMS, &row.UpdatedAtMS)
		}
		if err != nil {
			return nil, fmt.Errorf("scan model price: %w", err)
		}
		if row.Tiers, err = pricing.DecodeTiers(tiers); err != nil {
			return nil, fmt.Errorf("model price %q: %w", row.Model, err)
		}
		result = append(result, row)
	}
	return result, rows.Err()
}

// modelPriceUpsert writes one row. The guard is appended by the caller: a sync
// must not replace a custom row or a row pinned to another model, while an
// operator's own mode change replaces whatever is there.
const modelPriceUpsert = `INSERT INTO model_prices (
	model, prompt_price_per_1m, completion_price_per_1m, cache_read_price_per_1m, cache_write_price_per_1m,
	price_multiplier, tiers_json, source, upstream_id, match_kind, synced_at_ms, updated_at_ms
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(model) DO UPDATE SET
	prompt_price_per_1m = excluded.prompt_price_per_1m,
	completion_price_per_1m = excluded.completion_price_per_1m,
	cache_read_price_per_1m = excluded.cache_read_price_per_1m,
	cache_write_price_per_1m = excluded.cache_write_price_per_1m,
	price_multiplier = excluded.price_multiplier,
	tiers_json = excluded.tiers_json,
	source = excluded.source,
	upstream_id = excluded.upstream_id,
	match_kind = excluded.match_kind,
	synced_at_ms = excluded.synced_at_ms,
	updated_at_ms = excluded.updated_at_ms`

const modelPriceUpsertWithEndpoint = `INSERT INTO model_prices (
	model, prompt_price_per_1m, completion_price_per_1m, cache_read_price_per_1m, cache_write_price_per_1m,
	price_multiplier, tiers_json, source, upstream_id, endpoint_provider, endpoint_tag, match_kind, synced_at_ms, updated_at_ms
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(model) DO UPDATE SET
	prompt_price_per_1m = excluded.prompt_price_per_1m,
	completion_price_per_1m = excluded.completion_price_per_1m,
	cache_read_price_per_1m = excluded.cache_read_price_per_1m,
	cache_write_price_per_1m = excluded.cache_write_price_per_1m,
	price_multiplier = excluded.price_multiplier,
	tiers_json = excluded.tiers_json,
	source = excluded.source,
	upstream_id = excluded.upstream_id,
	endpoint_provider = excluded.endpoint_provider,
	endpoint_tag = excluded.endpoint_tag,
	match_kind = excluded.match_kind,
	synced_at_ms = excluded.synced_at_ms,
	updated_at_ms = excluded.updated_at_ms`

func execModelPriceUpsert(ctx context.Context, tx *sql.Tx, row ModelPrice, guard string, now int64, withEndpoint bool) error {
	if err := row.ValidateWrite(); err != nil {
		return fmt.Errorf("model price %q: %w", row.Model, err)
	}
	tiers, err := pricing.EncodeTiers(row.Tiers)
	if err != nil {
		return err
	}
	// Bookkeeping is server-authoritative. UpdatedAtMS is shown as when the rate
	// last changed, so a browser clock must not be able to misdate it; the value
	// is stamped here rather than trusted from the request payload.
	if withEndpoint {
		_, err = tx.ExecContext(ctx, modelPriceUpsertWithEndpoint+guard,
			row.Model, row.PromptPricePer1M, row.CompletionPer1M, row.CacheReadPer1M, row.CacheWritePer1M,
			row.PriceMultiplier, tiers, row.Source, row.UpstreamID, row.EndpointProvider, row.EndpointTag, row.MatchKind, row.SyncedAtMS, now)
	} else {
		_, err = tx.ExecContext(ctx, modelPriceUpsert+guard,
			row.Model, row.PromptPricePer1M, row.CompletionPer1M, row.CacheReadPer1M, row.CacheWritePer1M,
			row.PriceMultiplier, tiers, row.Source, row.UpstreamID, row.MatchKind, row.SyncedAtMS, now)
	}
	if err != nil {
		return fmt.Errorf("upsert model price %q: %w", row.Model, err)
	}
	return nil
}

// UpsertModelPrices writes a batch of synced rows in one transaction. The guard
// keeps an automatic write from replacing a custom row, or a row an operator
// pinned to a different OpenRouter model, so a concurrent operator edit wins.
func (r *Repository) UpsertModelPrices(ctx context.Context, rows []ModelPrice) error {
	if err := r.requirePricingSchema(ctx); err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	withEndpoint, err := r.hasEndpointProvenance(ctx)
	if err != nil {
		return err
	}
	now := time.Now().UnixMilli()
	tx, err := r.SQL().BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin upsert model prices: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, row := range rows {
		if err := execModelPriceUpsert(ctx, tx, row, `
	WHERE excluded.source = 'manual' OR (model_prices.source <> 'manual' AND NOT EXISTS (
		SELECT 1 FROM pricing_model_links l WHERE l.model = excluded.model AND l.upstream_id <> excluded.upstream_id))`, now, withEndpoint); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	r.bumpAnalyticsMetaRevision()
	return nil
}

// ApplyModelPrice is an operator's mode change: the row replaces whatever is
// stored (a custom row included) and the pin is set or cleared in the same
// transaction, so the change mints exactly one price version.
func (r *Repository) ApplyModelPrice(ctx context.Context, row ModelPrice, link string) error {
	if err := r.requirePricingSchema(ctx); err != nil {
		return err
	}
	withEndpoint, err := r.hasEndpointProvenance(ctx)
	if err != nil {
		return err
	}
	tx, err := r.SQL().BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin apply model price: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	now := time.Now().UnixMilli()
	if err := execModelPriceUpsert(ctx, tx, row, "", now, withEndpoint); err != nil {
		return err
	}
	link = strings.TrimSpace(link)
	if link == "" {
		_, err = tx.ExecContext(ctx, `DELETE FROM pricing_model_links WHERE model = ?`, row.Model)
	} else {
		_, err = tx.ExecContext(ctx, `INSERT INTO pricing_model_links(model, upstream_id, updated_at_ms) VALUES (?, ?, ?)
 ON CONFLICT(model) DO UPDATE SET upstream_id = excluded.upstream_id, updated_at_ms = excluded.updated_at_ms`, row.Model, link, now)
	}
	if err != nil {
		return fmt.Errorf("save model link %q: %w", row.Model, err)
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	r.bumpAnalyticsMetaRevision()
	return nil
}

// ListModelLinks returns every operator pin, model → OpenRouter id.
func (r *Repository) ListModelLinks(ctx context.Context) (map[string]string, error) {
	if err := r.requirePricingSchema(ctx); err != nil {
		return nil, err
	}
	rows, err := r.SQL().QueryContext(ctx, `SELECT model, upstream_id FROM pricing_model_links`)
	if err != nil {
		return nil, fmt.Errorf("list model links: %w", err)
	}
	defer rows.Close()
	links := make(map[string]string)
	for rows.Next() {
		var model, upstream string
		if err := rows.Scan(&model, &upstream); err != nil {
			return nil, err
		}
		links[model] = upstream
	}
	return links, rows.Err()
}

// SeedModelPriceHistoryBackfill writes one price version per row, effective at
// effectiveFromMS, beside the current rows UpsertModelPrices maintains.
//
// It exists for fabricated history. The request-time price lock resolves a
// version by the request's own timestamp, and the trigger that shadows every
// price write stamps the moment of the write, so a fixture that fills days the
// process never observed would find no version and report every fabricated
// request as unpriced - a demo whose cost column reads zero. Writing the version
// the fixture is pretending existed keeps the same lock in charge instead of
// letting the fixture write a cost column directly.
//
// The rows must already be priceable: the caller is expected to have written the
// current rows first, and the effective time must precede the oldest fabricated
// request.
func (r *Repository) SeedModelPriceHistoryBackfill(ctx context.Context, rows []ModelPrice, effectiveFromMS int64) error {
	if err := r.requirePricingSchema(ctx); err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	if effectiveFromMS <= 0 {
		return errors.New("price backfill requires a positive effective time")
	}
	withEndpoint, err := r.hasEndpointProvenance(ctx)
	if err != nil {
		return err
	}
	tx, err := r.SQL().BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin price backfill: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, row := range rows {
		if err := row.ValidateWrite(); err != nil {
			return fmt.Errorf("model price %q: %w", row.Model, err)
		}
		tiers, err := pricing.EncodeTiers(row.Tiers)
		if err != nil {
			return err
		}
		var errExec error
		if withEndpoint {
			_, errExec = tx.ExecContext(ctx, `
				INSERT INTO model_price_versions (
					model, effective_from_ms, available, prompt_price_per_1m, completion_price_per_1m,
					cache_read_price_per_1m, cache_write_price_per_1m, price_multiplier, source, tiers_json,
					upstream_id, endpoint_provider, endpoint_tag, channel
				) VALUES (?, ?, 1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				row.Model, effectiveFromMS, row.PromptPricePer1M, row.CompletionPer1M,
				row.CacheReadPer1M, row.CacheWritePer1M, row.PriceMultiplier, row.Source, tiers,
				row.UpstreamID, row.EndpointProvider, row.EndpointTag, row.Channel)
		} else {
			_, errExec = tx.ExecContext(ctx, `
				INSERT INTO model_price_versions (
					model, effective_from_ms, available, prompt_price_per_1m, completion_price_per_1m,
					cache_read_price_per_1m, cache_write_price_per_1m, price_multiplier, source, tiers_json, upstream_id, channel
				) VALUES (?, ?, 1, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				row.Model, effectiveFromMS, row.PromptPricePer1M, row.CompletionPer1M,
				row.CacheReadPer1M, row.CacheWritePer1M, row.PriceMultiplier, row.Source, tiers, row.UpstreamID, row.Channel)
		}
		if errExec != nil {
			return fmt.Errorf("backfill model price version %q: %w", row.Model, errExec)
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	r.bumpAnalyticsMetaRevision()
	return nil
}

// DeleteModelPrice retires the current price and the model's pin together; the
// delete trigger writes the tombstone version that stops the rate leaking
// forward.
func (r *Repository) DeleteModelPrice(ctx context.Context, model string) (bool, error) {
	if err := r.requirePricingSchema(ctx); err != nil {
		return false, err
	}
	model = strings.TrimSpace(model)
	tx, err := r.SQL().BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("begin delete model price: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	result, err := tx.ExecContext(ctx, `DELETE FROM model_prices WHERE model = ?`, model)
	if err != nil {
		return false, fmt.Errorf("delete model price: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM pricing_model_links WHERE model = ?`, model); err != nil {
		return false, fmt.Errorf("delete model link: %w", err)
	}
	// A model priced again later starts with nothing acknowledged. Older schemas
	// have no reviews to clear.
	if r.hasMigration(ctx, tx, pricingReviewMigration) {
		if _, err := tx.ExecContext(ctx, `DELETE FROM pricing_match_reviews WHERE model = ?`, model); err != nil {
			return false, fmt.Errorf("delete match review: %w", err)
		}
	}
	deleted, _ := result.RowsAffected()
	if err := tx.Commit(); err != nil {
		return false, err
	}
	if deleted > 0 {
		r.bumpAnalyticsMetaRevision()
	}
	return deleted > 0, nil
}

// GetPricingSyncState returns the OpenRouter sync bookkeeping; sql.ErrNoRows
// means the source has never been synced.
func (r *Repository) GetPricingSyncState(ctx context.Context, source string) (PricingSyncState, error) {
	if err := r.requirePricingSchema(ctx); err != nil {
		return PricingSyncState{}, err
	}
	var state PricingSyncState
	err := scanPricingSyncState(r.SQL().QueryRowContext(ctx, pricingSyncStateSelect+` WHERE source = ?`, source), &state)
	return state, err
}

// SavePricingSyncState persists the last sync outcome. A failed sync keeps the
// previous success fields untouched and only records the error.
func (r *Repository) SavePricingSyncState(ctx context.Context, state PricingSyncState) error {
	if err := r.requirePricingSchema(ctx); err != nil {
		return err
	}
	state.Source = strings.TrimSpace(state.Source)
	if state.Source == "" {
		return errors.New("pricing sync source is required")
	}
	var lastSuccess any
	if state.LastSuccessAtMS != nil {
		lastSuccess = *state.LastSuccessAtMS
	}
	// Every UPDATE term must read from excluded/ or the target row: an earlier
	// revision put a seventh placeholder in COALESCE() here and passed the source
	// name for it, so each repeat sync overwrote last_success_at_ms with TEXT and
	// the pricing page could no longer read its own state.
	// COALESCE against the existing row still keeps the last good success when a
	// sync fails, without any placeholder in the UPDATE clause.
	autoInterval := state.AutoSyncIntervalHours
	if autoInterval <= 0 {
		autoInterval = 24
	}
	_, err := r.SQL().ExecContext(ctx, `INSERT INTO pricing_sync_state (
		source, running, last_success_at_ms, last_error, last_matched, last_unmatched, auto_sync_interval_hours, updated_at_ms
	) VALUES (?, 0, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(source) DO UPDATE SET
		running = 0,
		last_success_at_ms = COALESCE(excluded.last_success_at_ms, pricing_sync_state.last_success_at_ms),
		last_error = excluded.last_error,
		last_matched = excluded.last_matched,
		last_unmatched = excluded.last_unmatched,
		updated_at_ms = excluded.updated_at_ms`,
		state.Source, lastSuccess, state.LastError, state.LastMatched, state.LastUnmatched, autoInterval, time.Now().UnixMilli())
	if err != nil {
		return fmt.Errorf("save pricing sync state: %w", err)
	}
	return nil
}

// UpdatePricingSyncSchedule sets the background auto sync interval in hours.
// 0 disables background auto sync.
func (r *Repository) UpdatePricingSyncSchedule(ctx context.Context, source string, intervalHours int64) error {
	if err := r.requirePricingSchema(ctx); err != nil {
		return err
	}
	source = strings.TrimSpace(source)
	if source == "" {
		return errors.New("pricing sync source is required")
	}
	if intervalHours < 0 || intervalHours > 168 {
		return fmt.Errorf("invalid auto sync interval: %d hours (must be 0-168)", intervalHours)
	}
	_, err := r.SQL().ExecContext(ctx, `INSERT INTO pricing_sync_state (
		source, running, last_success_at_ms, last_error, last_matched, last_unmatched, auto_sync_interval_hours, updated_at_ms
	) VALUES (?, 0, NULL, '', 0, 0, ?, ?)
	ON CONFLICT(source) DO UPDATE SET
		auto_sync_interval_hours = excluded.auto_sync_interval_hours,
		updated_at_ms = excluded.updated_at_ms`,
		source, intervalHours, time.Now().UnixMilli())
	if err != nil {
		return fmt.Errorf("update pricing sync schedule: %w", err)
	}
	return nil
}

// requirePricingSchema refuses to touch pricing tables until the migration that
// gives them provider membership is present.
// pricingReviewMigration adds pricing_match_reviews.
const pricingReviewMigration = 31

// upstreamMetadataMigration adds OpenRouter specification columns to pricing_upstream_catalog.
const upstreamMetadataMigration = 66

// endpointProvenanceMigration adds endpoint_provider and endpoint_tag columns.
const endpointProvenanceMigration = 76

func (r *Repository) hasEndpointProvenance(ctx context.Context) (bool, error) {
	if r == nil || r.SQL() == nil {
		return false, errors.New("repository is not initialized")
	}
	r.pricingSchemaCacheMu.Lock()
	ready := r.endpointProvenanceReady
	r.pricingSchemaCacheMu.Unlock()
	if ready {
		return true, nil
	}
	var applied int
	if err := r.SQL().QueryRowContext(ctx, `SELECT COUNT(1) FROM schema_migrations WHERE version = ?`, endpointProvenanceMigration).Scan(&applied); err != nil {
		return false, fmt.Errorf("endpoint provenance schema check: %w", err)
	}
	if applied == 0 {
		return false, nil
	}
	r.pricingSchemaCacheMu.Lock()
	r.endpointProvenanceReady = true
	r.pricingSchemaCacheMu.Unlock()
	return true, nil
}

// hasMigration reports whether a migration is recorded, reading through the
// caller's transaction; an unreadable state counts as absent.
func (r *Repository) hasMigration(ctx context.Context, tx *sql.Tx, version int) bool {
	var applied int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM schema_migrations WHERE version = ?`, version).Scan(&applied); err != nil {
		return false
	}
	return applied > 0
}

func (r *Repository) requirePricingReviewSchema(ctx context.Context) error {
	if err := r.requirePricingSchema(ctx); err != nil {
		return err
	}
	r.pricingSchemaCacheMu.Lock()
	ready := r.pricingReviewReady
	r.pricingSchemaCacheMu.Unlock()
	if ready {
		return nil
	}
	var applied int
	if err := r.SQL().QueryRowContext(ctx, `SELECT COUNT(1) FROM schema_migrations WHERE version = ?`, pricingReviewMigration).Scan(&applied); err != nil {
		return fmt.Errorf("pricing review schema check: %w", err)
	}
	if applied == 0 {
		return fmt.Errorf("pricing match review migration %d is not applied", pricingReviewMigration)
	}
	r.pricingSchemaCacheMu.Lock()
	r.pricingReviewReady = true
	r.pricingSchemaCacheMu.Unlock()
	return nil
}

// ListMatchReviews returns the candidate each model's operator has already
// seen, model → OpenRouter id.
func (r *Repository) ListMatchReviews(ctx context.Context) (map[string]string, error) {
	if err := r.requirePricingReviewSchema(ctx); err != nil {
		return nil, err
	}
	rows, err := r.SQL().QueryContext(ctx, `SELECT model, upstream_id FROM pricing_match_reviews`)
	if err != nil {
		return nil, fmt.Errorf("list match reviews: %w", err)
	}
	defer rows.Close()
	reviews := make(map[string]string)
	for rows.Next() {
		var model, upstream string
		if err := rows.Scan(&model, &upstream); err != nil {
			return nil, err
		}
		reviews[model] = upstream
	}
	return reviews, rows.Err()
}

// SaveMatchReview records the candidate an operator has seen for a model; an
// empty id clears the record.
func (r *Repository) SaveMatchReview(ctx context.Context, model, upstreamID string) error {
	if err := r.requirePricingReviewSchema(ctx); err != nil {
		return err
	}
	model = strings.TrimSpace(model)
	upstreamID = strings.TrimSpace(upstreamID)
	if model == "" {
		return errors.New("match review model is required")
	}
	var err error
	if upstreamID == "" {
		_, err = r.SQL().ExecContext(ctx, `DELETE FROM pricing_match_reviews WHERE model = ?`, model)
	} else {
		_, err = r.SQL().ExecContext(ctx, `INSERT INTO pricing_match_reviews(model, upstream_id, reviewed_at_ms) VALUES (?, ?, ?)
 ON CONFLICT(model) DO UPDATE SET upstream_id = excluded.upstream_id, reviewed_at_ms = excluded.reviewed_at_ms`,
			model, upstreamID, time.Now().UnixMilli())
	}
	if err != nil {
		return fmt.Errorf("save match review %q: %w", model, err)
	}
	return nil
}

func (r *Repository) requireUpstreamMetadataSchema(ctx context.Context) error {
	if err := r.requirePricingSchema(ctx); err != nil {
		return err
	}
	r.pricingSchemaCacheMu.Lock()
	ready := r.upstreamMetadataReady
	r.pricingSchemaCacheMu.Unlock()
	if ready {
		return nil
	}
	var applied int
	if err := r.SQL().QueryRowContext(ctx, `SELECT COUNT(1) FROM schema_migrations WHERE version = ?`, upstreamMetadataMigration).Scan(&applied); err != nil {
		return fmt.Errorf("upstream metadata schema check: %w", err)
	}
	if applied == 0 {
		return fmt.Errorf("upstream model metadata schema migration %d is not applied", upstreamMetadataMigration)
	}
	r.pricingSchemaCacheMu.Lock()
	r.upstreamMetadataReady = true
	r.pricingSchemaCacheMu.Unlock()
	return nil
}

func (r *Repository) requirePricingSchema(ctx context.Context) error {
	if r == nil || r.SQL() == nil {
		return errors.New("repository is not initialized")
	}
	r.pricingSchemaCacheMu.Lock()
	ready := r.pricingSchemaReady
	r.pricingSchemaCacheMu.Unlock()
	if ready {
		return nil
	}
	var applied int
	if err := r.SQL().QueryRowContext(ctx, `SELECT COUNT(1) FROM schema_migrations WHERE version = 29`).Scan(&applied); err != nil {
		return fmt.Errorf("pricing schema check: %w", err)
	}
	if applied == 0 {
		return errors.New("model pricing schema migration 29 is not applied")
	}
	r.pricingSchemaCacheMu.Lock()
	r.pricingSchemaReady = true
	r.pricingSchemaCacheMu.Unlock()
	return nil
}

// UsageCostStats is the window cost estimate plus its coverage.
type UsageCostStats struct {
	CostUSD        float64
	PricedEvents   int64
	UnpricedEvents int64
	// Buckets carries the same cost, aligned to the dashboard's bucket grid.
	Buckets []UsageCostBucket
}

// UsageCostBucket is one bucket of locked request costs.
type UsageCostBucket struct {
	StartMS   int64
	CostNanos int64
}

// QueryUsageCost sums locked request costs, never the mutable price catalog.
func (r *Repository) QueryUsageCost(ctx context.Context, instanceID string, fromMS, toMS int64) (UsageCostStats, error) {
	return r.QueryUsageCostWindow(ctx, instanceID, fromMS, toMS, 0)
}

// QueryUsageCostWindow sums locked request costs and, when bucketMS is positive,
// also groups them onto the dashboard grid.
func (r *Repository) QueryUsageCostWindow(ctx context.Context, instanceID string, fromMS, toMS, bucketMS int64) (UsageCostStats, error) {
	return r.QueryUsageCostWindowFiltered(ctx, instanceID, fromMS, toMS, bucketMS, "")
}

// QueryUsageCostWindowFiltered sums locked request costs, optionally filtered by
// client API key fingerprint (api_group_key).
//
// The cost is a measure of the usage facts: a request's cost is immutable once
// stored, so its sum per bucket never needs recomputing and outlives the request
// record it was locked on.
func (r *Repository) QueryUsageCostWindowFiltered(ctx context.Context, instanceID string, fromMS, toMS, bucketMS int64, apiKey string) (UsageCostStats, error) {
	facts, err := r.QueryUsageFacts(ctx, UsageFactQuery{
		InstanceID: instanceID, FromMS: fromMS, ToMS: toMS, BucketMS: max(bucketMS, 0), Filters: ClientKeyFilter(apiKey),
	})
	if err != nil {
		return UsageCostStats{}, fmt.Errorf("query usage cost: %w", err)
	}
	totals := facts.Totals()
	stats := UsageCostStats{
		CostUSD:        float64(totals.CostNanos) / 1e9,
		PricedEvents:   totals.PricedRequests,
		UnpricedEvents: totals.Requests - totals.PricedRequests,
	}
	if bucketMS <= 0 {
		return stats, nil
	}
	for _, row := range facts.Rows {
		stats.Buckets = append(stats.Buckets, UsageCostBucket{StartMS: row.StartMS, CostNanos: row.CostNanos})
	}
	return stats, nil
}
