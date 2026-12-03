package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// QuotaAutoPauseRecord persists either an active OMC-managed proactive pause
// (PausedAtMS != nil && SuppressedUntilMS == nil) or an early-resume suppression
// marker (PausedAtMS == nil && SuppressedUntilMS != nil) for one credential auth_index.
type QuotaAutoPauseRecord struct {
	AuthIndex         string  `json:"auth_index"`
	FileName          string  `json:"file_name"`
	Provider          string  `json:"provider"`
	AccountID         string  `json:"account_id,omitempty"`
	ReasonWindow      string  `json:"reason_window"`
	UsedPercent       float64 `json:"used_percent"`
	ThresholdPercent  int     `json:"threshold_percent"`
	PausedAtMS        *int64  `json:"paused_at_ms,omitempty"`
	ResetAtMS         int64   `json:"reset_at_ms"`
	RecoverAtMS       int64   `json:"recover_at_ms"`
	SuppressedUntilMS *int64  `json:"suppressed_until_ms,omitempty"`
	UpdatedAtMS       int64   `json:"updated_at_ms"`
}

// IsActivePause reports whether OMC currently owns an active auto-pause on this credential.
func (r QuotaAutoPauseRecord) IsActivePause() bool {
	return r.PausedAtMS != nil && r.SuppressedUntilMS == nil
}

const quotaAutoPauseSelectColumns = `
	auth_index, file_name, provider, account_id, reason_window, used_percent,
	threshold_percent, paused_at_ms, reset_at_ms, recover_at_ms, suppressed_until_ms, updated_at_ms
`

func scanQuotaAutoPauseRow(scanner interface{ Scan(dest ...any) error }) (QuotaAutoPauseRecord, error) {
	var rec QuotaAutoPauseRecord
	var pausedAt, suppressedUntil sql.NullInt64
	err := scanner.Scan(
		&rec.AuthIndex,
		&rec.FileName,
		&rec.Provider,
		&rec.AccountID,
		&rec.ReasonWindow,
		&rec.UsedPercent,
		&rec.ThresholdPercent,
		&pausedAt,
		&rec.ResetAtMS,
		&rec.RecoverAtMS,
		&suppressedUntil,
		&rec.UpdatedAtMS,
	)
	if err != nil {
		return QuotaAutoPauseRecord{}, err
	}
	if pausedAt.Valid {
		v := pausedAt.Int64
		rec.PausedAtMS = &v
	}
	if suppressedUntil.Valid {
		v := suppressedUntil.Int64
		rec.SuppressedUntilMS = &v
	}
	return rec, nil
}

// GetQuotaAutoPause loads the stored state for one auth_index, or nil if none exists.
func (r *Repository) GetQuotaAutoPause(ctx context.Context, authIndex string) (*QuotaAutoPauseRecord, error) {
	if r == nil || r.SQL() == nil {
		return nil, errors.New("repository is not initialized")
	}
	authIndex = strings.TrimSpace(authIndex)
	if authIndex == "" {
		return nil, nil
	}
	row := r.SQL().QueryRowContext(ctx, `
		SELECT `+quotaAutoPauseSelectColumns+`
		FROM quota_auto_pauses
		WHERE auth_index = ?`, authIndex)
	rec, err := scanQuotaAutoPauseRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read quota auto pause: %w", err)
	}
	return &rec, nil
}

// BatchActiveQuotaAutoPauses returns active pauses keyed by auth_index.
func (r *Repository) BatchActiveQuotaAutoPauses(ctx context.Context, authIndexes []string) (map[string]QuotaAutoPauseRecord, error) {
	if r == nil || r.SQL() == nil {
		return nil, errors.New("repository is not initialized")
	}
	out := make(map[string]QuotaAutoPauseRecord)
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
	const chunkSize = 400
	for start := 0; start < len(clean); start += chunkSize {
		end := min(start+chunkSize, len(clean))
		chunk := clean[start:end]
		placeholders := strings.Repeat("?,", len(chunk)-1) + "?"
		args := make([]any, len(chunk))
		for i, idx := range chunk {
			args[i] = idx
		}
		rows, err := r.SQL().QueryContext(ctx, `
			SELECT `+quotaAutoPauseSelectColumns+`
			FROM quota_auto_pauses
			WHERE paused_at_ms IS NOT NULL
			  AND suppressed_until_ms IS NULL
			  AND auth_index IN (`+placeholders+`)`, args...)
		if err != nil {
			return nil, fmt.Errorf("batch active quota auto pauses: %w", err)
		}
		for rows.Next() {
			rec, scanErr := scanQuotaAutoPauseRow(rows)
			if scanErr != nil {
				_ = rows.Close()
				return nil, fmt.Errorf("scan quota auto pause: %w", scanErr)
			}
			out[rec.AuthIndex] = rec
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("iterate quota auto pauses: %w", err)
		}
		_ = rows.Close()
	}
	return out, nil
}

// HasActiveQuotaAutoPauses reports whether any credential currently has an active OMC pause.
func (r *Repository) HasActiveQuotaAutoPauses(ctx context.Context) (bool, error) {
	if r == nil || r.SQL() == nil {
		return false, errors.New("repository is not initialized")
	}
	var exists int
	err := r.SQL().QueryRowContext(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM quota_auto_pauses
			WHERE paused_at_ms IS NOT NULL AND suppressed_until_ms IS NULL
		)`).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("check active quota auto pauses: %w", err)
	}
	return exists == 1, nil
}

// ListDueQuotaAutoPauses returns active pauses whose recovery instant has arrived.
func (r *Repository) ListDueQuotaAutoPauses(ctx context.Context, nowMS int64) ([]QuotaAutoPauseRecord, error) {
	if r == nil || r.SQL() == nil {
		return nil, errors.New("repository is not initialized")
	}
	rows, err := r.SQL().QueryContext(ctx, `
		SELECT `+quotaAutoPauseSelectColumns+`
		FROM quota_auto_pauses
		WHERE paused_at_ms IS NOT NULL
		  AND suppressed_until_ms IS NULL
		  AND recover_at_ms <= ?
		ORDER BY recover_at_ms ASC`, nowMS)
	if err != nil {
		return nil, fmt.Errorf("list due quota auto pauses: %w", err)
	}
	defer rows.Close()

	var out []QuotaAutoPauseRecord
	for rows.Next() {
		rec, err := scanQuotaAutoPauseRow(rows)
		if err != nil {
			return nil, fmt.Errorf("scan due quota auto pause: %w", err)
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate due quota auto pauses: %w", err)
	}
	return out, nil
}

// SaveQuotaAutoPause inserts or updates the state row for one auth_index.
func (r *Repository) SaveQuotaAutoPause(ctx context.Context, rec QuotaAutoPauseRecord) error {
	if r == nil || r.SQL() == nil {
		return errors.New("repository is not initialized")
	}
	rec.AuthIndex = strings.TrimSpace(rec.AuthIndex)
	if rec.AuthIndex == "" {
		return errors.New("auth_index is required")
	}
	var pausedVal any
	if rec.PausedAtMS != nil {
		pausedVal = *rec.PausedAtMS
	}
	var suppressedVal any
	if rec.SuppressedUntilMS != nil {
		suppressedVal = *rec.SuppressedUntilMS
	}
	if _, err := r.SQL().ExecContext(ctx, `
		INSERT INTO quota_auto_pauses (
			auth_index, file_name, provider, account_id, reason_window, used_percent,
			threshold_percent, paused_at_ms, reset_at_ms, recover_at_ms, suppressed_until_ms, updated_at_ms
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(auth_index) DO UPDATE SET
			file_name = excluded.file_name,
			provider = excluded.provider,
			account_id = excluded.account_id,
			reason_window = excluded.reason_window,
			used_percent = excluded.used_percent,
			threshold_percent = excluded.threshold_percent,
			paused_at_ms = excluded.paused_at_ms,
			reset_at_ms = excluded.reset_at_ms,
			recover_at_ms = excluded.recover_at_ms,
			suppressed_until_ms = excluded.suppressed_until_ms,
			updated_at_ms = excluded.updated_at_ms`,
		rec.AuthIndex,
		rec.FileName,
		rec.Provider,
		rec.AccountID,
		rec.ReasonWindow,
		rec.UsedPercent,
		rec.ThresholdPercent,
		pausedVal,
		rec.ResetAtMS,
		rec.RecoverAtMS,
		suppressedVal,
		rec.UpdatedAtMS,
	); err != nil {
		return fmt.Errorf("save quota auto pause: %w", err)
	}
	return nil
}

// SuppressActiveQuotaAutoPause marks an active pause as manually resumed early so
// re-pausing stays suppressed for the remainder of that reset cycle.
func (r *Repository) SuppressActiveQuotaAutoPause(ctx context.Context, authIndex string, nowMS int64) error {
	if r == nil || r.SQL() == nil {
		return errors.New("repository is not initialized")
	}
	authIndex = strings.TrimSpace(authIndex)
	if authIndex == "" {
		return nil
	}
	if _, err := r.SQL().ExecContext(ctx, `
		UPDATE quota_auto_pauses
		SET paused_at_ms = NULL,
		    suppressed_until_ms = reset_at_ms,
		    updated_at_ms = ?
		WHERE auth_index = ?
		  AND paused_at_ms IS NOT NULL
		  AND suppressed_until_ms IS NULL`, nowMS, authIndex); err != nil {
		return fmt.Errorf("suppress quota auto pause: %w", err)
	}
	return nil
}

// ClearActiveQuotaAutoPause removes any active pause when the operator explicitly
// disables a credential manually, ensuring OMC will not later auto-resume it.
func (r *Repository) ClearActiveQuotaAutoPause(ctx context.Context, authIndex string) error {
	if r == nil || r.SQL() == nil {
		return errors.New("repository is not initialized")
	}
	authIndex = strings.TrimSpace(authIndex)
	if authIndex == "" {
		return nil
	}
	if _, err := r.SQL().ExecContext(ctx, `
		DELETE FROM quota_auto_pauses
		WHERE auth_index = ?
		  AND paused_at_ms IS NOT NULL`, authIndex); err != nil {
		return fmt.Errorf("clear active quota auto pause: %w", err)
	}
	return nil
}

// DeleteQuotaAutoPause deletes the row for authIndex unconditionally.
func (r *Repository) DeleteQuotaAutoPause(ctx context.Context, authIndex string) error {
	if r == nil || r.SQL() == nil {
		return errors.New("repository is not initialized")
	}
	authIndex = strings.TrimSpace(authIndex)
	if authIndex == "" {
		return nil
	}
	if _, err := r.SQL().ExecContext(ctx, `DELETE FROM quota_auto_pauses WHERE auth_index = ?`, authIndex); err != nil {
		return fmt.Errorf("delete quota auto pause: %w", err)
	}
	return nil
}

// DeleteQuotaAutoPauseIfPausedAt deletes an active pause only if it still matches
// the exact paused_at_ms timestamp read before releasing the credential.
func (r *Repository) DeleteQuotaAutoPauseIfPausedAt(ctx context.Context, authIndex string, pausedAtMS int64) error {
	if r == nil || r.SQL() == nil {
		return errors.New("repository is not initialized")
	}
	authIndex = strings.TrimSpace(authIndex)
	if authIndex == "" {
		return nil
	}
	if _, err := r.SQL().ExecContext(ctx, `
		DELETE FROM quota_auto_pauses
		WHERE auth_index = ?
		  AND paused_at_ms = ?
		  AND suppressed_until_ms IS NULL`, authIndex, pausedAtMS); err != nil {
		return fmt.Errorf("delete quota auto pause if paused_at_ms matches: %w", err)
	}
	return nil
}

// PruneExpiredQuotaAutoPauseSuppressions removes old manual-resume suppression
// records once their reset cycle has passed.
func (r *Repository) PruneExpiredQuotaAutoPauseSuppressions(ctx context.Context, olderThanMS int64) error {
	if r == nil || r.SQL() == nil {
		return errors.New("repository is not initialized")
	}
	if _, err := r.SQL().ExecContext(ctx, `
		DELETE FROM quota_auto_pauses
		WHERE paused_at_ms IS NULL
		  AND suppressed_until_ms IS NOT NULL
		  AND suppressed_until_ms <= ?`, olderThanMS); err != nil {
		return fmt.Errorf("prune expired quota auto pause suppressions: %w", err)
	}
	return nil
}
