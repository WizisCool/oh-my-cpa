package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// QuotaPriorityBoostRecord persists either an active OMC-managed weekly-expiry
// priority boost (BoostedAtMS != nil && SuppressedUntilMS == nil) or a manual-override
// suppression marker (BoostedAtMS == nil && SuppressedUntilMS != nil) so OMC does not
// fight an operator who edited a credential's priority during the current weekly cycle.
// PendingPriority is a priority write whose outcome is not confirmed yet; CPA holds
// either it or BoostedPriority unless an operator changed it.
type QuotaPriorityBoostRecord struct {
	AuthIndex         string `json:"auth_index"`
	FileName          string `json:"file_name"`
	Provider          string `json:"provider"`
	AccountID         string `json:"account_id,omitempty"`
	OriginalPriority  int    `json:"original_priority"`
	BoostedPriority   int    `json:"boosted_priority"`
	PendingPriority   *int   `json:"pending_priority,omitempty"`
	ResetAtMS         int64  `json:"reset_at_ms"`
	BoostedAtMS       *int64 `json:"boosted_at_ms,omitempty"`
	SuppressedUntilMS *int64 `json:"suppressed_until_ms,omitempty"`
	UpdatedAtMS       int64  `json:"updated_at_ms"`
}

// IsActiveBoost reports whether OMC currently owns an active priority boost on this credential.
func (r QuotaPriorityBoostRecord) IsActiveBoost() bool {
	return r.BoostedAtMS != nil && r.SuppressedUntilMS == nil
}

// IsSuppressedAt reports whether automatic re-boosting is suppressed for the current cycle.
func (r QuotaPriorityBoostRecord) IsSuppressedAt(nowMS int64) bool {
	return r.SuppressedUntilMS != nil && *r.SuppressedUntilMS > nowMS
}

const quotaPriorityBoostSelectColumns = `
	auth_index, file_name, provider, account_id, original_priority, boosted_priority,
	pending_priority, reset_at_ms, boosted_at_ms, suppressed_until_ms, updated_at_ms
`

func scanQuotaPriorityBoostRow(scanner interface{ Scan(dest ...any) error }) (QuotaPriorityBoostRecord, error) {
	var rec QuotaPriorityBoostRecord
	var pendingPriority, boostedAt, suppressedUntil sql.NullInt64
	err := scanner.Scan(
		&rec.AuthIndex,
		&rec.FileName,
		&rec.Provider,
		&rec.AccountID,
		&rec.OriginalPriority,
		&rec.BoostedPriority,
		&pendingPriority,
		&rec.ResetAtMS,
		&boostedAt,
		&suppressedUntil,
		&rec.UpdatedAtMS,
	)
	if err != nil {
		return QuotaPriorityBoostRecord{}, err
	}
	if pendingPriority.Valid {
		pending := int(pendingPriority.Int64)
		rec.PendingPriority = &pending
	}
	if boostedAt.Valid {
		v := boostedAt.Int64
		rec.BoostedAtMS = &v
	}
	if suppressedUntil.Valid {
		v := suppressedUntil.Int64
		rec.SuppressedUntilMS = &v
	}
	return rec, nil
}

// GetQuotaPriorityBoost loads the stored boost or suppression state for one auth_index.
func (r *Repository) GetQuotaPriorityBoost(ctx context.Context, authIndex string) (*QuotaPriorityBoostRecord, error) {
	if r == nil || r.SQL() == nil {
		return nil, errors.New("repository is not initialized")
	}
	authIndex = strings.TrimSpace(authIndex)
	if authIndex == "" {
		return nil, nil
	}
	row := r.SQL().QueryRowContext(ctx, `
		SELECT `+quotaPriorityBoostSelectColumns+`
		FROM quota_priority_boosts
		WHERE auth_index = ?`, authIndex)
	rec, err := scanQuotaPriorityBoostRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read quota priority boost: %w", err)
	}
	return &rec, nil
}

// ListQuotaPriorityBoosts returns all stored boost and suppression rows.
func (r *Repository) ListQuotaPriorityBoosts(ctx context.Context) ([]QuotaPriorityBoostRecord, error) {
	if r == nil || r.SQL() == nil {
		return nil, errors.New("repository is not initialized")
	}
	rows, err := r.SQL().QueryContext(ctx, `
		SELECT `+quotaPriorityBoostSelectColumns+`
		FROM quota_priority_boosts
		ORDER BY reset_at_ms ASC, auth_index ASC`)
	if err != nil {
		return nil, fmt.Errorf("list quota priority boosts: %w", err)
	}
	defer rows.Close()
	var out []QuotaPriorityBoostRecord
	for rows.Next() {
		rec, scanErr := scanQuotaPriorityBoostRow(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("scan quota priority boost: %w", scanErr)
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate quota priority boosts: %w", err)
	}
	return out, nil
}

// HasActiveQuotaPriorityBoosts reports whether any credential currently has an active boost.
func (r *Repository) HasActiveQuotaPriorityBoosts(ctx context.Context) (bool, error) {
	if r == nil || r.SQL() == nil {
		return false, errors.New("repository is not initialized")
	}
	var exists int
	err := r.SQL().QueryRowContext(ctx, `
		SELECT 1 FROM quota_priority_boosts
		WHERE boosted_at_ms IS NOT NULL AND suppressed_until_ms IS NULL
		LIMIT 1`).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("check active quota priority boosts: %w", err)
	}
	return true, nil
}

// BatchActiveQuotaPriorityBoosts returns active boosts keyed by auth_index.
func (r *Repository) BatchActiveQuotaPriorityBoosts(ctx context.Context, authIndexes []string) (map[string]QuotaPriorityBoostRecord, error) {
	if r == nil || r.SQL() == nil {
		return nil, errors.New("repository is not initialized")
	}
	out := make(map[string]QuotaPriorityBoostRecord)
	clean := make([]string, 0, len(authIndexes))
	seen := make(map[string]struct{}, len(authIndexes))
	for _, idx := range authIndexes {
		idx = strings.TrimSpace(idx)
		if idx == "" {
			continue
		}
		if _, ok := seen[idx]; ok {
			continue
		}
		seen[idx] = struct{}{}
		clean = append(clean, idx)
	}
	if len(clean) == 0 {
		return out, nil
	}
	const chunkSize = 500
	for start := 0; start < len(clean); start += chunkSize {
		end := min(start+chunkSize, len(clean))
		chunk := clean[start:end]
		placeholders := strings.TrimRight(strings.Repeat("?,", len(chunk)), ",")
		args := make([]any, len(chunk))
		for i, v := range chunk {
			args[i] = v
		}
		rows, err := r.SQL().QueryContext(ctx, `
			SELECT `+quotaPriorityBoostSelectColumns+`
			FROM quota_priority_boosts
			WHERE auth_index IN (`+placeholders+`)
			  AND boosted_at_ms IS NOT NULL
			  AND suppressed_until_ms IS NULL`, args...)
		if err != nil {
			return nil, fmt.Errorf("batch active quota priority boosts: %w", err)
		}
		for rows.Next() {
			rec, scanErr := scanQuotaPriorityBoostRow(rows)
			if scanErr != nil {
				_ = rows.Close()
				return nil, fmt.Errorf("scan active quota priority boost: %w", scanErr)
			}
			out[rec.AuthIndex] = rec
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("iterate active quota priority boosts: %w", err)
		}
		_ = rows.Close()
	}
	return out, nil
}

// SaveQuotaPriorityBoost inserts or updates the state row for one auth_index.
func (r *Repository) SaveQuotaPriorityBoost(ctx context.Context, rec QuotaPriorityBoostRecord) error {
	if r == nil || r.SQL() == nil {
		return errors.New("repository is not initialized")
	}
	rec.AuthIndex = strings.TrimSpace(rec.AuthIndex)
	if rec.AuthIndex == "" {
		return errors.New("auth_index is required")
	}
	var pendingVal any
	if rec.PendingPriority != nil {
		pendingVal = *rec.PendingPriority
	}
	var boostedVal any
	if rec.BoostedAtMS != nil {
		boostedVal = *rec.BoostedAtMS
	}
	var suppressedVal any
	if rec.SuppressedUntilMS != nil {
		suppressedVal = *rec.SuppressedUntilMS
	}
	if _, err := r.SQL().ExecContext(ctx, `
		INSERT INTO quota_priority_boosts (
			auth_index, file_name, provider, account_id, original_priority, boosted_priority,
			pending_priority, reset_at_ms, boosted_at_ms, suppressed_until_ms, updated_at_ms
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(auth_index) DO UPDATE SET
			file_name = excluded.file_name,
			provider = excluded.provider,
			account_id = excluded.account_id,
			original_priority = excluded.original_priority,
			boosted_priority = excluded.boosted_priority,
			pending_priority = excluded.pending_priority,
			reset_at_ms = excluded.reset_at_ms,
			boosted_at_ms = excluded.boosted_at_ms,
			suppressed_until_ms = excluded.suppressed_until_ms,
			updated_at_ms = excluded.updated_at_ms`,
		rec.AuthIndex,
		rec.FileName,
		rec.Provider,
		rec.AccountID,
		rec.OriginalPriority,
		rec.BoostedPriority,
		pendingVal,
		rec.ResetAtMS,
		boostedVal,
		suppressedVal,
		rec.UpdatedAtMS,
	); err != nil {
		return fmt.Errorf("save quota priority boost: %w", err)
	}
	return nil
}

// SuppressActiveQuotaPriorityBoost converts an active boost into a cycle-scoped
// suppression marker when an operator manually edits the credential's priority.
func (r *Repository) SuppressActiveQuotaPriorityBoost(ctx context.Context, authIndex string, nowMS int64) error {
	if r == nil || r.SQL() == nil {
		return errors.New("repository is not initialized")
	}
	authIndex = strings.TrimSpace(authIndex)
	if authIndex == "" {
		return nil
	}
	if _, err := r.SQL().ExecContext(ctx, `
		UPDATE quota_priority_boosts
		SET boosted_at_ms = NULL,
		    pending_priority = NULL,
		    suppressed_until_ms = reset_at_ms,
		    updated_at_ms = ?
		WHERE auth_index = ?
		  AND boosted_at_ms IS NOT NULL
		  AND suppressed_until_ms IS NULL`, nowMS, authIndex); err != nil {
		return fmt.Errorf("suppress quota priority boost: %w", err)
	}
	return nil
}

// SettleQuotaPriorityBoostPending records the priority CPA was confirmed to hold and
// clears the pending write. It changes only an active boost with a pending write and
// reports whether it did.
func (r *Repository) SettleQuotaPriorityBoostPending(ctx context.Context, authIndex string, settledPriority int, nowMS int64) (bool, error) {
	if r == nil || r.SQL() == nil {
		return false, errors.New("repository is not initialized")
	}
	result, err := r.SQL().ExecContext(ctx, `
		UPDATE quota_priority_boosts
		SET boosted_priority = ?,
		    pending_priority = NULL,
		    updated_at_ms = ?
		WHERE auth_index = ?
		  AND pending_priority IS NOT NULL
		  AND boosted_at_ms IS NOT NULL
		  AND suppressed_until_ms IS NULL`, settledPriority, nowMS, strings.TrimSpace(authIndex))
	if err != nil {
		return false, fmt.Errorf("settle quota priority boost: %w", err)
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("settle quota priority boost: %w", err)
	}
	return changed == 1, nil
}

// DeleteQuotaPriorityBoost removes the stored boost or suppression row for one auth_index.
func (r *Repository) DeleteQuotaPriorityBoost(ctx context.Context, authIndex string) error {
	if r == nil || r.SQL() == nil {
		return errors.New("repository is not initialized")
	}
	authIndex = strings.TrimSpace(authIndex)
	if authIndex == "" {
		return nil
	}
	if _, err := r.SQL().ExecContext(ctx, `DELETE FROM quota_priority_boosts WHERE auth_index = ?`, authIndex); err != nil {
		return fmt.Errorf("delete quota priority boost: %w", err)
	}
	return nil
}

// PruneExpiredQuotaPriorityBoostSuppressions deletes expired cycle-suppression markers
// once their weekly reset instant has passed.
func (r *Repository) PruneExpiredQuotaPriorityBoostSuppressions(ctx context.Context, nowMS int64) error {
	if r == nil || r.SQL() == nil {
		return errors.New("repository is not initialized")
	}
	if _, err := r.SQL().ExecContext(ctx, `
		DELETE FROM quota_priority_boosts
		WHERE boosted_at_ms IS NULL
		  AND suppressed_until_ms IS NOT NULL
		  AND suppressed_until_ms <= ?`, nowMS); err != nil {
		return fmt.Errorf("prune expired quota priority boost suppressions: %w", err)
	}
	return nil
}
