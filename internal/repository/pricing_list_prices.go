package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/oh-my-cpa/oh-my-cpa/internal/pricing"
)

// ReplaceListPriceCatalog stores one complete download of the makers' published
// list prices and the moment it was fetched. Rows are reduced to identity and
// rates, so the table is a cache of a reproducible download rather than history:
// a successful sync replaces it whole, and a failed one keeps it.
func (r *Repository) ReplaceListPriceCatalog(ctx context.Context, records []pricing.ListPriceRecord, fetchedAtMS int64) error {
	if len(records) == 0 {
		return fmt.Errorf("refusing to store an empty list price catalog")
	}
	tx, err := r.SQL().BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin list price replace: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DELETE FROM pricing_list_price_catalog`); err != nil {
		return fmt.Errorf("clear list price catalog: %w", err)
	}
	written := 0
	statement, err := tx.PrepareContext(ctx, `INSERT INTO pricing_list_price_catalog (
		provider, model_key, region, model_id, canonical_model_id, version,
		prompt_price_per_1m, completion_price_per_1m, cache_read_price_per_1m, cache_write_price_per_1m
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT(provider, model_key) DO NOTHING`)
	if err != nil {
		return fmt.Errorf("prepare list price insert: %w", err)
	}
	defer statement.Close()
	for _, record := range records {
		if record.Provider == "" || record.ModelID == "" || record.Prompt <= 0 || record.Completion <= 0 {
			continue
		}
		if _, err := statement.ExecContext(ctx,
			record.Provider, pricing.NormalizeModelKey(pricing.UpstreamSlug(record.ModelID)),
			regionOrDefault(record.Region), record.ModelID, record.CanonicalModelID, pricing.ModelVersion(record.ModelID),
			record.Prompt, record.Completion, record.CacheRead, record.CacheWrite,
		); err != nil {
			return fmt.Errorf("store list price %q/%q: %w", record.Provider, record.ModelID, err)
		}
		written++
	}
	if written == 0 {
		// Every row was refused, so this download is not a smaller catalog: committing
		// it would delete a good snapshot and record a fetch that produced nothing. The
		// deferred rollback keeps the previous one.
		return fmt.Errorf("refusing to store a list price catalog with no usable row")
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO pricing_list_price_state (id, fetched_at_ms)
		VALUES (1, ?) ON CONFLICT(id) DO UPDATE SET fetched_at_ms = excluded.fetched_at_ms`,
		fetchedAtMS); err != nil {
		return fmt.Errorf("record list price fetch time: %w", err)
	}
	return tx.Commit()
}

func regionOrDefault(region string) string {
	if region == pricing.ListPriceRegionChina {
		return pricing.ListPriceRegionChina
	}
	return pricing.ListPriceRegionGlobal
}

// ListListPriceCatalog returns the stored list prices and when they were fetched.
// A database that has never completed a download has neither, which is not an
// error: the caller falls back to asking the network.
func (r *Repository) ListListPriceCatalog(ctx context.Context) ([]pricing.ListPriceRecord, int64, error) {
	var fetchedAtMS int64
	if err := r.SQL().QueryRowContext(ctx, `SELECT fetched_at_ms FROM pricing_list_price_state WHERE id = 1`).Scan(&fetchedAtMS); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, 0, nil
		}
		return nil, 0, fmt.Errorf("read list price state: %w", err)
	}
	rows, err := r.SQL().QueryContext(ctx, `SELECT provider, region, model_id, canonical_model_id,
		prompt_price_per_1m, completion_price_per_1m, cache_read_price_per_1m, cache_write_price_per_1m
		FROM pricing_list_price_catalog ORDER BY provider, model_key`)
	if err != nil {
		return nil, 0, fmt.Errorf("list list prices: %w", err)
	}
	defer rows.Close()
	records := make([]pricing.ListPriceRecord, 0, 4096)
	for rows.Next() {
		var record pricing.ListPriceRecord
		if err := rows.Scan(&record.Provider, &record.Region, &record.ModelID, &record.CanonicalModelID,
			&record.Prompt, &record.Completion, &record.CacheRead, &record.CacheWrite); err != nil {
			return nil, 0, fmt.Errorf("scan list price: %w", err)
		}
		records = append(records, record)
	}
	if err := rows.Err(); err != nil {
		// A partially read table is not a smaller catalog: adopting it would drop every
		// model it did not reach and skip the download that would have restored them.
		return nil, 0, fmt.Errorf("iterate list prices: %w", err)
	}
	return records, fetchedAtMS, nil
}
