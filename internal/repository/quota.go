package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
)

// QuotaSnapshotRecord represents a persisted normalized quota state for a credential.
type QuotaSnapshotRecord struct {
	WarmupJSON       string `json:"warmup_json,omitempty"`
	ID               string `json:"id"`
	AuthIndex        string `json:"auth_index"`
	Provider         string `json:"provider"`
	Status           string `json:"status"`
	PlanType         string `json:"plan_type"`
	PlanTier         string `json:"plan_tier"`
	PlanJSON         string `json:"plan_json,omitempty"`
	WindowsJSON      string `json:"windows_json"`
	ResetCreditsJSON string `json:"reset_credits_json,omitempty"`
	ResetGrantsJSON  string `json:"reset_grants_json,omitempty"`
	OwnerFingerprint string `json:"-"`
	ObservedAtMS     int64  `json:"observed_at_ms"`
	CreatedAtMS      int64  `json:"created_at_ms"`
}

// ActiveCooldownRecord captures correlated error/cooldown state for an auth index.
type ActiveCooldownRecord struct {
	AuthIndex         string `json:"auth_index"`
	IsActive          bool   `json:"is_active"`
	Reason            string `json:"reason,omitempty"`
	RecoverAtMS       *int64 `json:"recover_at_ms,omitempty"`
	RetryAfterSeconds *int64 `json:"retry_after_seconds,omitempty"`
	CorrelatedAtMS    *int64 `json:"correlated_at_ms,omitempty"`
	RetryAtMS         *int64 `json:"retry_at_ms,omitempty"`
	BackoffLevel      int    `json:"backoff_level,omitempty"`
	Model             string `json:"model,omitempty"`
	// EventID records the highest error_events primary key contributing to this active
	// cooldown so callers can reject stale CPA snapshots captured before it was stored.
	EventID int64 `json:"-"`
}

// SaveQuotaSnapshot inserts a snapshot, trims the credential's history to the
// recent readings, and folds the reading into the capacity evidence that
// outlives snapshot retention.
func (r *Repository) SaveQuotaSnapshot(ctx context.Context, snapshot QuotaSnapshotRecord) error {
	_, err := r.saveQuotaSnapshot(ctx, snapshot, false, "")
	return err
}

// SaveQuotaSnapshotIfLatest inserts snapshot only when the credential's current
// latest snapshot ID still matches expectedLatestID (empty when no snapshot
// exists). It returns saved=false without error if a concurrent writer committed
// another snapshot first, letting partial-header mergers reload and re-merge.
func (r *Repository) SaveQuotaSnapshotIfLatest(ctx context.Context, snapshot QuotaSnapshotRecord, expectedLatestID string) (bool, error) {
	return r.saveQuotaSnapshot(ctx, snapshot, true, strings.TrimSpace(expectedLatestID))
}

func (r *Repository) saveQuotaSnapshot(ctx context.Context, snapshot QuotaSnapshotRecord, checkLatest bool, expectedLatestID string) (bool, error) {
	if r == nil || r.SQL() == nil {
		return false, errors.New("repository is not initialized")
	}
	if strings.TrimSpace(snapshot.AuthIndex) == "" {
		return false, errors.New("auth_index is required")
	}
	if snapshot.ID == "" {
		snapshot.ID = uuid.New().String()
	}
	nowMS := time.Now().UnixMilli()
	if snapshot.CreatedAtMS <= 0 {
		snapshot.CreatedAtMS = nowMS
	}
	if snapshot.ObservedAtMS <= 0 {
		snapshot.ObservedAtMS = nowMS
	}
	if snapshot.WindowsJSON == "" {
		snapshot.WindowsJSON = "[]"
	}

	query := `
		INSERT INTO quota_snapshots (
			id, auth_index, provider, status, plan_type, plan_tier, plan_json,
			windows_json, reset_credits_json, reset_grants_json, warmup_json, owner_fingerprint, observed_at_ms, created_at_ms
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`
	tx, err := r.SQL().BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("begin quota snapshot transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if checkLatest {
		var currentID string
		err := tx.QueryRowContext(ctx, `
			SELECT id FROM quota_snapshots
			WHERE auth_index = ?
			ORDER BY observed_at_ms DESC, created_at_ms DESC, rowid DESC
			LIMIT 1`, snapshot.AuthIndex,
		).Scan(&currentID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return false, fmt.Errorf("check latest quota snapshot: %w", err)
		}
		if currentID != expectedLatestID {
			return false, nil
		}
	}
	if _, err := tx.ExecContext(ctx, query,
		snapshot.ID,
		snapshot.AuthIndex,
		snapshot.Provider,
		snapshot.Status,
		snapshot.PlanType,
		snapshot.PlanTier,
		snapshot.PlanJSON,
		snapshot.WindowsJSON,
		snapshot.ResetCreditsJSON,
		snapshot.ResetGrantsJSON,
		snapshot.WarmupJSON,
		snapshot.OwnerFingerprint,
		snapshot.ObservedAtMS,
		snapshot.CreatedAtMS,
	); err != nil {
		return false, fmt.Errorf("insert quota snapshot: %w", err)
	}
	// Record cycle evidence before trimming so legacy pre-owner rows and
	// owner-replacement boundaries can still see all retained snapshots.
	if err := recordCapacityCycles(ctx, tx, snapshot); err != nil {
		return false, err
	}
	// Trim synchronously so a stuck writer cannot accumulate snapshots without
	// bound.
	if err := trimQuotaSnapshots(ctx, tx, snapshot.AuthIndex, 50); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit quota snapshot: %w", err)
	}
	return true, nil
}

// trimQuotaSnapshots keeps a credential's newest readings for the console's
// history views; capacity evidence lives in its own table.
func trimQuotaSnapshots(ctx context.Context, tx *sql.Tx, authIndex string, keepCount int) error {
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM quota_snapshots WHERE auth_index = ? AND id NOT IN (
			SELECT id FROM quota_snapshots WHERE auth_index = ?
			ORDER BY observed_at_ms DESC, created_at_ms DESC, rowid DESC LIMIT ?
		)`, authIndex, authIndex, keepCount); err != nil {
		return fmt.Errorf("trim quota snapshots: %w", err)
	}
	return nil
}

// GetLatestQuotaSnapshots retrieves the most recent snapshot for each specified auth index in a single batch query.
func (r *Repository) GetLatestQuotaSnapshots(ctx context.Context, authIndexes []string) (map[string]QuotaSnapshotRecord, error) {
	result := make(map[string]QuotaSnapshotRecord)
	if r == nil || r.SQL() == nil || len(authIndexes) == 0 {
		return result, nil
	}

	validIndexes := make([]string, 0, len(authIndexes))
	for _, authIndex := range authIndexes {
		trimmed := strings.TrimSpace(authIndex)
		if trimmed != "" {
			validIndexes = append(validIndexes, trimmed)
		}
	}
	if len(validIndexes) == 0 {
		return result, nil
	}

	placeholders := strings.Repeat("?,", len(validIndexes))
	placeholders = placeholders[:len(placeholders)-1]

	args := make([]any, len(validIndexes))
	for i, authIndex := range validIndexes {
		args[i] = authIndex
	}

	query := fmt.Sprintf(`
		SELECT id, auth_index, provider, status, plan_type, plan_tier,
		       windows_json, reset_credits_json, reset_grants_json, plan_json, warmup_json, owner_fingerprint, observed_at_ms, created_at_ms
		FROM (
			SELECT *, ROW_NUMBER() OVER(PARTITION BY auth_index ORDER BY observed_at_ms DESC, created_at_ms DESC, rowid DESC) as rn
			FROM quota_snapshots
			WHERE auth_index IN (%s)
		)
		WHERE rn = 1
	`, placeholders)

	rows, err := r.ReadSQL().QueryContext(ctx, query, args...)
	if err != nil {
		return result, fmt.Errorf("query latest snapshots: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		record, scanErr := scanQuotaSnapshot(rows)
		if scanErr != nil {
			return result, scanErr
		}
		result[record.AuthIndex] = record
	}

	return result, rows.Err()
}

func scanQuotaSnapshot(rows *sql.Rows) (QuotaSnapshotRecord, error) {
	var record QuotaSnapshotRecord
	var resetCredits, resetGrants, planJSON, warmupJSON, ownerFingerprint sql.NullString
	if err := rows.Scan(
		&record.ID,
		&record.AuthIndex,
		&record.Provider,
		&record.Status,
		&record.PlanType,
		&record.PlanTier,
		&record.WindowsJSON,
		&resetCredits,
		&resetGrants,
		&planJSON,
		&warmupJSON,
		&ownerFingerprint,
		&record.ObservedAtMS,
		&record.CreatedAtMS,
	); err != nil {
		return record, fmt.Errorf("scan quota snapshot: %w", err)
	}
	if resetCredits.Valid {
		record.ResetCreditsJSON = resetCredits.String
	}
	if resetGrants.Valid {
		record.ResetGrantsJSON = resetGrants.String
	}
	if planJSON.Valid {
		record.PlanJSON = planJSON.String
	}
	record.WarmupJSON = warmupJSON.String
	record.OwnerFingerprint = ownerFingerprint.String
	return record, nil
}

// GetQuotaSnapshotHistory retrieves historical snapshots for a specific auth index.
func (r *Repository) GetQuotaSnapshotHistory(ctx context.Context, authIndex string, limit int) ([]QuotaSnapshotRecord, error) {
	var records []QuotaSnapshotRecord
	if r == nil || r.SQL() == nil {
		return records, errors.New("repository is not initialized")
	}
	if limit <= 0 || limit > 100 {
		limit = 30
	}

	query := `
		SELECT id, auth_index, provider, status, plan_type, plan_tier,
		       windows_json, reset_credits_json, reset_grants_json, plan_json, warmup_json, owner_fingerprint, observed_at_ms, created_at_ms
		FROM quota_snapshots
		WHERE auth_index = ?
		ORDER BY observed_at_ms DESC, created_at_ms DESC, rowid DESC
		LIMIT ?
	`
	rows, err := r.SQL().QueryContext(ctx, query, strings.TrimSpace(authIndex), limit)
	if err != nil {
		return records, fmt.Errorf("query snapshot history: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		record, scanErr := scanQuotaSnapshot(rows)
		if scanErr != nil {
			return records, scanErr
		}
		records = append(records, record)
	}

	return records, rows.Err()
}

// GetQuotaSnapshotHistoryBatch retrieves up to limit most recent snapshots per
// auth index in a single batch query, ordered newest-first within each index.
func (r *Repository) GetQuotaSnapshotHistoryBatch(ctx context.Context, authIndexes []string, limit int) (map[string][]QuotaSnapshotRecord, error) {
	result := make(map[string][]QuotaSnapshotRecord)
	if r == nil || r.SQL() == nil {
		return result, errors.New("repository is not initialized")
	}
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	seen := make(map[string]struct{}, len(authIndexes))
	validIndexes := make([]string, 0, len(authIndexes))
	for _, authIndex := range authIndexes {
		trimmed := strings.TrimSpace(authIndex)
		if trimmed == "" {
			continue
		}
		if _, exists := seen[trimmed]; exists {
			continue
		}
		seen[trimmed] = struct{}{}
		validIndexes = append(validIndexes, trimmed)
	}
	if len(validIndexes) == 0 {
		return result, nil
	}

	const chunkSize = 500
	for start := 0; start < len(validIndexes); start += chunkSize {
		chunk := validIndexes[start:min(start+chunkSize, len(validIndexes))]
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
		args := make([]any, 0, len(chunk)+1)
		for _, authIndex := range chunk {
			args = append(args, authIndex)
		}
		args = append(args, limit)
		query := fmt.Sprintf(`
			SELECT id, auth_index, provider, status, plan_type, plan_tier,
			       windows_json, reset_credits_json, reset_grants_json, plan_json, warmup_json, owner_fingerprint, observed_at_ms, created_at_ms
			FROM (
				SELECT *, ROW_NUMBER() OVER(PARTITION BY auth_index ORDER BY observed_at_ms DESC, created_at_ms DESC, rowid DESC) AS rn
				FROM quota_snapshots
				WHERE auth_index IN (%s)
			)
			WHERE rn <= ?
			ORDER BY auth_index, rn
		`, placeholders)
		rows, err := r.SQL().QueryContext(ctx, query, args...)
		if err != nil {
			return result, fmt.Errorf("query batch snapshot history: %w", err)
		}
		for rows.Next() {
			record, scanErr := scanQuotaSnapshot(rows)
			if scanErr != nil {
				_ = rows.Close()
				return result, scanErr
			}
			result[record.AuthIndex] = append(result[record.AuthIndex], record)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return result, err
		}
		_ = rows.Close()
	}
	return result, nil
}

// Quota refresh attempt outcomes. A stored outcome is what the console reads to decide
// whether a credential's last try produced a reading; only these two exist, because a try
// either answered the question or did not.
const (
	QuotaRefreshAttemptSucceeded = "succeeded"
	QuotaRefreshAttemptFailed    = "failed"
)

// QuotaRefreshAttemptRecord is the latest attempt to read one credential's quota.
//
// It is kept apart from QuotaSnapshotRecord because the two answer different questions: a
// snapshot records a reading, so a failed read must not become one; an attempt records that
// somebody tried, so a failure has a place to live after its toast is gone. The reason is
// stored here rather than on the snapshot because a snapshot has no error column and no
// business carrying a failure it does not describe.
type QuotaRefreshAttemptRecord struct {
	AuthIndex     string `json:"auth_index"`
	AttemptedAtMS int64  `json:"attempted_at_ms"`
	Outcome       string `json:"outcome"`
	Error         string `json:"error,omitempty"`
}

// SaveQuotaRefreshAttempt upserts one credential's latest attempt.
//
// An attempt older than the stored one is refused rather than applied: batch reads run
// concurrently, so a slow credential can finish after a newer manual read of the same one,
// and the console must report the read that happened last, not the one that landed last.
func (r *Repository) SaveQuotaRefreshAttempt(ctx context.Context, attempt QuotaRefreshAttemptRecord) error {
	if r == nil || r.SQL() == nil {
		return errors.New("repository is not initialized")
	}
	authIndex := strings.TrimSpace(attempt.AuthIndex)
	if authIndex == "" {
		return errors.New("auth_index is required")
	}
	if attempt.Outcome != QuotaRefreshAttemptSucceeded && attempt.Outcome != QuotaRefreshAttemptFailed {
		return fmt.Errorf("invalid quota refresh outcome %q", attempt.Outcome)
	}
	query := `
		INSERT INTO quota_refresh_attempts (auth_index, attempted_at_ms, outcome, error)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(auth_index) DO UPDATE SET
			attempted_at_ms = excluded.attempted_at_ms,
			outcome = excluded.outcome,
			error = excluded.error
		WHERE excluded.attempted_at_ms >= quota_refresh_attempts.attempted_at_ms
	`
	if _, err := r.SQL().ExecContext(ctx, query, authIndex, attempt.AttemptedAtMS, attempt.Outcome, attempt.Error); err != nil {
		return fmt.Errorf("save quota refresh attempt: %w", err)
	}
	return nil
}

// GetQuotaRefreshAttempts reads the latest attempt of each requested credential in one query.
func (r *Repository) GetQuotaRefreshAttempts(ctx context.Context, authIndexes []string) (map[string]QuotaRefreshAttemptRecord, error) {
	result := make(map[string]QuotaRefreshAttemptRecord)
	if r == nil || r.SQL() == nil {
		return result, nil
	}
	validIndexes := make([]string, 0, len(authIndexes))
	for _, authIndex := range authIndexes {
		trimmed := strings.TrimSpace(authIndex)
		if trimmed != "" {
			validIndexes = append(validIndexes, trimmed)
		}
	}
	if len(validIndexes) == 0 {
		return result, nil
	}
	placeholders := strings.Repeat("?,", len(validIndexes))
	placeholders = placeholders[:len(placeholders)-1]
	args := make([]any, len(validIndexes))
	for i, authIndex := range validIndexes {
		args[i] = authIndex
	}
	query := fmt.Sprintf(`
		SELECT auth_index, attempted_at_ms, outcome, error
		FROM quota_refresh_attempts
		WHERE auth_index IN (%s)
	`, placeholders)
	rows, err := r.SQL().QueryContext(ctx, query, args...)
	if err != nil {
		return result, fmt.Errorf("query quota refresh attempts: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var record QuotaRefreshAttemptRecord
		if err := rows.Scan(&record.AuthIndex, &record.AttemptedAtMS, &record.Outcome, &record.Error); err != nil {
			return result, fmt.Errorf("scan quota refresh attempt: %w", err)
		}
		result[record.AuthIndex] = record
	}
	return result, rows.Err()
}

// HasCooldownEvidence reports whether an auth index still has stored releasable
// quota_exceeded evidence. Operator/rule force cooldowns are excluded because a
// healthy quota reading must not lift a forced cooldown.
func (r *Repository) HasCooldownEvidence(ctx context.Context, authIndex string) (bool, error) {
	if r == nil || r.SQL() == nil {
		return false, errors.New("repository is not initialized")
	}
	var exists bool
	err := r.SQL().QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM error_events
			WHERE auth_index = ?
			  AND quota_exceeded = 1
			  AND auth_quota_aggregate = 0
			  AND LOWER(COALESCE(code, '')) <> 'force_cooldown'
			  AND LOWER(COALESCE(quota_reason, '')) <> 'force_cooldown'
		)
	`, strings.TrimSpace(authIndex)).Scan(&exists)
	return exists, err
}

// HasActiveForceCooldownEvidence reports whether an auth index currently has an
// active credential-scoped force_cooldown row, so a credential-wide CPA reset
// triggered by restored quota capacity does not lift an active force cooldown.
func (r *Repository) HasActiveForceCooldownEvidence(ctx context.Context, authIndex string, nowMS int64) (bool, error) {
	if r == nil || r.SQL() == nil {
		return false, errors.New("repository is not initialized")
	}
	var exists bool
	err := r.SQL().QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM error_events
			WHERE auth_index = ?
			  AND quota_exceeded = 1
			  AND auth_quota_aggregate = 0
			  AND (LOWER(COALESCE(code, '')) = 'force_cooldown' OR LOWER(COALESCE(quota_reason, '')) = 'force_cooldown')
			  AND (
				next_recover_at_ms > ?
				OR next_retry_after_ms > ?
				OR (COALESCE(next_recover_at_ms, 0) <= 0 AND COALESCE(next_retry_after_ms, 0) <= 0 AND timestamp_ms > ?)
			  )
		)
	`, strings.TrimSpace(authIndex), nowMS, nowMS, nowMS-5*60*1000).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("check active force cooldown evidence: %w", err)
	}
	return exists, nil
}

// ClearCooldownEvidence durably resets local quota_exceeded flags in error_events when cooldown is cleared.
func (r *Repository) ClearCooldownEvidence(ctx context.Context, authIndex string) error {
	if r == nil || r.SQL() == nil {
		return errors.New("repository is not initialized")
	}
	query := `
		UPDATE error_events
		SET quota_exceeded = 0, next_recover_at_ms = NULL, next_retry_after_ms = NULL,
		    model_quota_exceeded = 0, model_next_recover_at_ms = NULL, model_next_retry_after_ms = NULL
		WHERE auth_index = ? AND (quota_exceeded = 1 OR model_quota_exceeded = 1)
	`
	_, err := r.SQL().ExecContext(ctx, query, strings.TrimSpace(authIndex))
	return err
}

// LatestErrorEventID returns the highest error_events primary key currently stored,
// or 0 when the table is empty. Callers capture this watermark before fetching live
// CPA state so reconciliation never clears cooldown evidence inserted afterward.
func (r *Repository) LatestErrorEventID(ctx context.Context) (int64, error) {
	if r == nil || r.SQL() == nil {
		return 0, errors.New("repository is not initialized")
	}
	var maxID int64
	if err := r.SQL().QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM error_events`).Scan(&maxID); err != nil {
		return 0, fmt.Errorf("read latest error event id: %w", err)
	}
	return maxID, nil
}

// ClearCredentialCooldownEvidence clears credential-scoped quota cooldown evidence
// (auth_quota_aggregate = 0) and any propagated model mirror columns
// (model_quota_inherited = 1) when an operator verify succeeds, while preserving
// independent per-model cooldowns and force cooldowns to match CPA's release semantics.
func (r *Repository) ClearCredentialCooldownEvidence(ctx context.Context, authIndex string) error {
	_, err := r.clearCredentialCooldownEvidence(ctx, authIndex, false, 0)
	return err
}

// ClearCredentialCooldownEvidenceUpTo is ClearCredentialCooldownEvidence bounded to
// rows at or before maxEventID so an operator verify cannot erase a newer cooldown
// ingested after verification began.
func (r *Repository) ClearCredentialCooldownEvidenceUpTo(ctx context.Context, authIndex string, maxEventID int64) error {
	if maxEventID <= 0 {
		return nil
	}
	_, err := r.clearCredentialCooldownEvidence(ctx, authIndex, false, maxEventID)
	return err
}

// ClearAuthoritativeCredentialCooldownEvidence clears credential-scoped cooldown
// evidence (auth_quota_aggregate = 0) and inherited model mirrors when CPA's live
// auth-file projection reports that no credential-level cooldown is active, while
// preserving independent per-model cooldowns.
func (r *Repository) ClearAuthoritativeCredentialCooldownEvidence(ctx context.Context, authIndex string) error {
	_, err := r.clearCredentialCooldownEvidence(ctx, authIndex, true, 0)
	return err
}

// ClearAuthoritativeCredentialCooldownEvidenceUpTo is ClearAuthoritativeCredentialCooldownEvidence
// bounded to rows at or before maxEventID so an in-flight CPA read cannot erase a newer
// cooldown ingested after the snapshot started. It returns the number of cleared rows.
func (r *Repository) ClearAuthoritativeCredentialCooldownEvidenceUpTo(ctx context.Context, authIndex string, maxEventID int64) (int64, error) {
	if maxEventID <= 0 {
		return 0, nil
	}
	return r.clearCredentialCooldownEvidence(ctx, authIndex, true, maxEventID)
}

func (r *Repository) clearCredentialCooldownEvidence(ctx context.Context, authIndex string, includeForce bool, maxEventID int64) (int64, error) {
	if r == nil || r.SQL() == nil {
		return 0, errors.New("repository is not initialized")
	}
	trimmed := strings.TrimSpace(authIndex)
	if trimmed == "" {
		return 0, nil
	}
	query := `
		UPDATE error_events
		SET quota_exceeded = 0,
		    next_recover_at_ms = NULL,
		    next_retry_after_ms = NULL,
		    model_quota_exceeded = CASE WHEN model_quota_inherited = 1 THEN 0 ELSE model_quota_exceeded END,
		    model_next_recover_at_ms = CASE WHEN model_quota_inherited = 1 THEN NULL ELSE model_next_recover_at_ms END,
		    model_next_retry_after_ms = CASE WHEN model_quota_inherited = 1 THEN NULL ELSE model_next_retry_after_ms END
		WHERE auth_index = ?
		  AND quota_exceeded = 1
		  AND auth_quota_aggregate = 0
	`
	args := []any{trimmed}
	if !includeForce {
		query += `
		  AND LOWER(COALESCE(code, '')) <> 'force_cooldown'
		  AND LOWER(COALESCE(quota_reason, '')) <> 'force_cooldown'
		`
	}
	if maxEventID > 0 {
		query += `
		  AND id <= ?
		`
		args = append(args, maxEventID)
	}
	res, err := r.SQL().ExecContext(ctx, query, args...)
	if err != nil {
		return 0, fmt.Errorf("clear credential cooldown evidence: %w", err)
	}
	rows, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("count cleared credential cooldown rows: %w", err)
	}
	return rows, nil
}

// BatchCorrelatedCooldowns efficiently batches correlated error events for auth indexes and derives active cooldown status.
func (r *Repository) BatchCorrelatedCooldowns(ctx context.Context, authIndexes []string, nowMS int64) (map[string]ActiveCooldownRecord, error) {
	result := make(map[string]ActiveCooldownRecord)
	if r == nil || r.SQL() == nil || len(authIndexes) == 0 {
		return result, nil
	}

	validIndexes := make([]string, 0, len(authIndexes))
	for _, authIndex := range authIndexes {
		trimmed := strings.TrimSpace(authIndex)
		if trimmed != "" {
			validIndexes = append(validIndexes, trimmed)
		}
	}
	if len(validIndexes) == 0 {
		return result, nil
	}

	placeholders := strings.Repeat("?,", len(validIndexes))
	placeholders = placeholders[:len(placeholders)-1]

	// Look back 6 hours for recent errors, or any future recovery time
	recentThresholdMS := nowMS - 6*60*60*1000
	args := make([]any, 0, len(validIndexes)+3)
	args = append(args, nowMS, nowMS, recentThresholdMS)
	for _, authIndex := range validIndexes {
		args = append(args, authIndex)
	}

	query := fmt.Sprintf(`
		SELECT id, auth_index, quota_reason, next_retry_after_ms, next_recover_at_ms, timestamp_ms, backoff_level
		FROM error_events
		WHERE quota_exceeded = 1 AND auth_quota_aggregate = 0 AND (next_recover_at_ms > ? OR next_retry_after_ms > ? OR timestamp_ms >= ?) AND auth_index IN (%s)
		-- timestamp_ms is not unique, so tied rows would otherwise be returned in
		-- whatever order the storage engine chose and report a different reason or
		-- recovery time for identical data. rowid makes the newest inserted row win.
		ORDER BY timestamp_ms DESC, rowid DESC
	`, placeholders)

	rows, err := r.SQL().QueryContext(ctx, query, args...)
	if err != nil {
		return result, fmt.Errorf("query batch cooldowns: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var eventID int64
		var authIndex string
		var reason sql.NullString
		var retryAfterMS sql.NullInt64
		var recoverAtMS sql.NullInt64
		var timestampMS int64
		var backoffLevel int

		if err := rows.Scan(&eventID, &authIndex, &reason, &retryAfterMS, &recoverAtMS, &timestampMS, &backoffLevel); err != nil {
			return result, fmt.Errorf("scan batch cooldown: %w", err)
		}

		isActive := false
		var recoverAt *int64
		var retryAfterSeconds *int64

		if recoverAtMS.Valid && recoverAtMS.Int64 > 0 {
			recoverAt = &recoverAtMS.Int64
			if recoverAtMS.Int64 > nowMS {
				isActive = true
			}
		}

		if retryAfterMS.Valid && retryAfterMS.Int64 > 0 {
			if retryAfterMS.Int64 > nowMS {
				remainingMS := retryAfterMS.Int64 - nowMS
				sec := remainingMS / 1000
				if remainingMS%1000 != 0 {
					sec++
				}
				retryAfterSeconds = &sec
				isActive = true
			}
		}

		// If no explicit recover/retry time, grace window of 5 minutes from error event
		if recoverAt == nil && (!retryAfterMS.Valid || retryAfterMS.Int64 <= 0) {
			if (nowMS - timestampMS) < 5*60*1000 {
				isActive = true
			}
		}

		reasonText := ""
		if reason.Valid {
			reasonText = reason.String
		}

		candidate := ActiveCooldownRecord{
			AuthIndex:         authIndex,
			IsActive:          isActive,
			Reason:            reasonText,
			RecoverAtMS:       recoverAt,
			RetryAfterSeconds: retryAfterSeconds,
			CorrelatedAtMS:    &timestampMS,
			BackoffLevel:      backoffLevel,
			EventID:           eventID,
		}
		if retryAfterMS.Valid && retryAfterMS.Int64 > 0 {
			candidate.RetryAtMS = &retryAfterMS.Int64
		}
		// Prefer an active row over an inactive newer one. If two rows are both
		// active, the query order already gives the newest timestamp priority,
		// while EventID tracks the highest active row id so reconciliation never
		// clears an active cooldown ingested after an auth-files snapshot started.
		if existing, exists := result[authIndex]; !exists || (candidate.IsActive && !existing.IsActive) {
			result[authIndex] = candidate
		} else if candidate.IsActive && existing.IsActive && candidate.EventID > existing.EventID {
			existing.EventID = candidate.EventID
			result[authIndex] = existing
		}
	}

	return result, rows.Err()
}

// ModelCooldownKeyResolver maps a stored cooldown spelling onto the key CPA now resolves it
// under: the upstream model a call point names, or the spelling itself when nothing renames it.
// A nil resolver groups by spelling alone.
type ModelCooldownKeyResolver func(authIndex string, model string) string

// BatchModelCooldowns retains one cooldown for each upstream model on a credential. Rows that
// name one model under different spellings - a mixed-case id, or an alias recorded before CPA
// resolved it - collapse into the newest row's spelling, extended to the later instant so a live
// cooldown is never shortened.
func (r *Repository) BatchModelCooldowns(ctx context.Context, authIndexes []string, nowMS int64, resolve ModelCooldownKeyResolver) (map[string][]ActiveCooldownRecord, error) {
	return r.batchModelCooldowns(ctx, authIndexes, nowMS, false, resolve)
}

// HasActiveModelCooldownEvidence includes inherited states because a credential-wide reset
// could also erase an independent model state hidden beneath CPA's propagated cooldown. It asks
// whether any model is resting, which grouping cannot change, so it groups by spelling alone.
func (r *Repository) HasActiveModelCooldownEvidence(ctx context.Context, authIndex string, nowMS int64) (bool, error) {
	cooldowns, err := r.batchModelCooldowns(ctx, []string{authIndex}, nowMS, true, nil)
	return len(cooldowns[authIndex]) > 0, err
}

func (r *Repository) batchModelCooldowns(ctx context.Context, authIndexes []string, nowMS int64, includeInherited bool, resolve ModelCooldownKeyResolver) (map[string][]ActiveCooldownRecord, error) {
	result := make(map[string][]ActiveCooldownRecord)
	if r == nil || r.SQL() == nil || len(authIndexes) == 0 {
		return result, nil
	}
	args := make([]any, 0, len(authIndexes)+3)
	for _, index := range authIndexes {
		args = append(args, strings.TrimSpace(index))
	}
	args = append(args, nowMS, nowMS, nowMS-6*60*60*1000)
	inheritedFilter := "AND model_quota_inherited = 0"
	if includeInherited {
		inheritedFilter = ""
	}
	query := fmt.Sprintf(`SELECT auth_index, cooldown_model, model_quota_reason,
		model_next_retry_after_ms, model_next_recover_at_ms, model_backoff_level, timestamp_ms
		FROM error_events WHERE model_quota_exceeded = 1 AND cooldown_model <> '' %s
		AND auth_index IN (%s) AND (model_next_retry_after_ms > ? OR model_next_recover_at_ms > ? OR timestamp_ms >= ?)
		ORDER BY timestamp_ms DESC, rowid DESC`, inheritedFilter, strings.TrimSuffix(strings.Repeat("?,", len(authIndexes)), ","))
	rows, err := r.SQL().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query model cooldowns: %w", err)
	}
	defer rows.Close()
	// Each key holds the position of the row it first appeared as, so a later spelling of the
	// same model extends that row instead of adding a second countdown beside it.
	seen := make(map[string]map[string]int)
	for rows.Next() {
		var record ActiveCooldownRecord
		var retry, recoverAt sql.NullInt64
		var timestamp int64
		if err := rows.Scan(&record.AuthIndex, &record.Model, &record.Reason, &retry, &recoverAt, &record.BackoffLevel, &timestamp); err != nil {
			return nil, fmt.Errorf("scan model cooldown: %w", err)
		}
		record.CorrelatedAtMS = &timestamp
		if retry.Valid && retry.Int64 > 0 {
			record.RetryAtMS = &retry.Int64
			record.IsActive = retry.Int64 > nowMS
		}
		if recoverAt.Valid && recoverAt.Int64 > 0 {
			record.RecoverAtMS = &recoverAt.Int64
			record.IsActive = record.IsActive || recoverAt.Int64 > nowMS
		}
		if record.RetryAtMS == nil && record.RecoverAtMS == nil {
			record.IsActive = nowMS-timestamp < 5*60*1000
		}
		if seen[record.AuthIndex] == nil {
			seen[record.AuthIndex] = make(map[string]int)
		}
		key := modelCooldownKey(record.AuthIndex, record.Model, resolve)
		if position, exists := seen[record.AuthIndex][key]; exists {
			// The rows arrive newest first, so the kept row already holds the spelling and the
			// reason to display; an older row may still be resting longer.
			mergeModelCooldown(&result[record.AuthIndex][position], record)
			continue
		}
		seen[record.AuthIndex][key] = len(result[record.AuthIndex])
		result[record.AuthIndex] = append(result[record.AuthIndex], record)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Active is decided after merging: a spelling CPA no longer has can still be the row that
	// was resting longest, and the row kept for display may be one that already recovered.
	for authIndex, records := range result {
		result[authIndex] = slices.DeleteFunc(records, func(record ActiveCooldownRecord) bool { return !record.IsActive })
	}
	return result, nil
}

// modelCooldownKey is the identity CPA keys one model's cooldown under: the upstream model the
// spelling resolves to, compared without case.
func modelCooldownKey(authIndex, model string, resolve ModelCooldownKeyResolver) string {
	if resolve != nil {
		if resolved := resolve(authIndex, model); resolved != "" {
			model = resolved
		}
	}
	return strings.ToLower(strings.TrimSpace(model))
}

// mergeModelCooldown keeps the newer row's identity and takes the later instant of the two.
func mergeModelCooldown(existing *ActiveCooldownRecord, candidate ActiveCooldownRecord) {
	existing.IsActive = existing.IsActive || candidate.IsActive
	existing.RetryAtMS = laterInstantMS(existing.RetryAtMS, candidate.RetryAtMS)
	existing.RecoverAtMS = laterInstantMS(existing.RecoverAtMS, candidate.RecoverAtMS)
}

func laterInstantMS(left, right *int64) *int64 {
	switch {
	case right == nil:
		return left
	case left == nil || *right > *left:
		return right
	}
	return left
}

// BatchExpiredCooldowns returns, per auth index, the latest recovery time of its stored
// quota_exceeded evidence, but only when every such recovery time and retry time has already
// passed and no independent model cooldown is still active. It has no lookback window, so a
// cooldown that expired days ago and was never cleared is still reported. Rows already cleared
// (quota_exceeded = 0) are never returned.
func (r *Repository) BatchExpiredCooldowns(ctx context.Context, authIndexes []string, nowMS int64) (map[string]int64, error) {
	return r.batchExpiredCooldowns(ctx, authIndexes, nowMS, true)
}

// BatchExpiredCredentialCooldowns returns auth indexes whose stored credential-scoped
// cooldown evidence has expired, without vetoing credentials that still have an active
// independent model cooldown. Used for local CPA reconciliation, which preserves
// independent model cooldowns rather than issuing a credential-wide CPA reset.
func (r *Repository) BatchExpiredCredentialCooldowns(ctx context.Context, authIndexes []string, nowMS int64) (map[string]int64, error) {
	return r.batchExpiredCooldowns(ctx, authIndexes, nowMS, false)
}

func (r *Repository) batchExpiredCooldowns(ctx context.Context, authIndexes []string, nowMS int64, excludeActiveModels bool) (map[string]int64, error) {
	result := make(map[string]int64)
	if r == nil || r.SQL() == nil || len(authIndexes) == 0 {
		return result, nil
	}
	validIndexes := make([]string, 0, len(authIndexes))
	for _, authIndex := range authIndexes {
		if trimmed := strings.TrimSpace(authIndex); trimmed != "" {
			validIndexes = append(validIndexes, trimmed)
		}
	}
	if len(validIndexes) == 0 {
		return result, nil
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(validIndexes)), ",")
	args := make([]any, 0, len(validIndexes)+5)
	for _, authIndex := range validIndexes {
		args = append(args, authIndex)
	}
	args = append(args, nowMS, nowMS)
	modelVeto := ""
	if excludeActiveModels {
		args = append(args, nowMS, nowMS, nowMS-5*60*1000)
		modelVeto = `
		  AND NOT EXISTS (SELECT 1 FROM error_events model_event
		    WHERE model_event.auth_index = error_events.auth_index AND model_event.model_quota_exceeded = 1
		      AND (model_event.model_next_recover_at_ms > ? OR model_event.model_next_retry_after_ms > ?
		        OR (COALESCE(model_event.model_next_recover_at_ms, 0) = 0 AND COALESCE(model_event.model_next_retry_after_ms, 0) = 0 AND model_event.timestamp_ms > ?)))`
	}
	// A newer cooldown that has not recovered yet keeps the credential blocked, even when an
	// older one has already passed; so does a retry time still ahead.
	query := fmt.Sprintf(`
		SELECT auth_index, MAX(next_recover_at_ms)
		FROM error_events
		WHERE quota_exceeded = 1 AND auth_quota_aggregate = 0
		  AND auth_index IN (%s)
		GROUP BY auth_index
		HAVING MAX(COALESCE(next_recover_at_ms, 0)) > 0
		  AND MAX(COALESCE(next_recover_at_ms, 0)) <= ?
		  AND MAX(COALESCE(next_retry_after_ms, 0)) <= ?%s
	`, placeholders, modelVeto)
	rows, err := r.SQL().QueryContext(ctx, query, args...)
	if err != nil {
		return result, fmt.Errorf("query expired cooldowns: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var authIndex string
		var recoverAtMS int64
		if err := rows.Scan(&authIndex, &recoverAtMS); err != nil {
			return result, fmt.Errorf("scan expired cooldown: %w", err)
		}
		result[authIndex] = recoverAtMS
	}
	return result, rows.Err()
}

// ListQuotaSnapshotAuthIndexes returns the credentials that can be displayed
// when the live gateway credential list is unavailable.
func (r *Repository) ListQuotaSnapshotAuthIndexes(ctx context.Context) ([]string, error) {
	rows, err := r.SQL().QueryContext(ctx, `SELECT DISTINCT auth_index FROM quota_snapshots ORDER BY auth_index`)
	if err != nil {
		return nil, fmt.Errorf("list quota snapshot credentials: %w", err)
	}
	defer rows.Close()
	var indexes []string
	for rows.Next() {
		var index string
		if err := rows.Scan(&index); err != nil {
			return nil, err
		}
		indexes = append(indexes, index)
	}
	return indexes, rows.Err()
}
