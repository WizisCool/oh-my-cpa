package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	appcrypto "github.com/oh-my-cpa/oh-my-cpa/internal/crypto"
)

const (
	DefaultRankingServiceURL = "https://ranking.router-for.ai"

	RankingStateNotJoined        = "not_joined"
	RankingStatePendingOAuth     = "pending_oauth"
	RankingStateActive           = "active"
	RankingStatePaused           = "paused"
	RankingStateWithdrawn        = "withdrawn"
	RankingStateDisabled         = "disabled"
	RankingStateAuthInvalid      = "auth_invalid"
	RankingStateServerIDMismatch = "server_id_mismatch"

	RankingDayIdle           = "idle"
	RankingDayPending        = "pending"
	RankingDaySynced         = "synced"
	RankingDayRetrying       = "retrying"
	RankingDayConflict       = "conflict"
	RankingDayRegressionHold = "regression_hold"
	RankingDayExpired        = "expired"
	RankingDayError          = "error"

	rankingDayStateRetentionDays = 14
	rankingDayLayout             = "2006-01-02"
)

var ErrRankingConfigConflict = errors.New("ranking_config_conflict")

// RankingConfig stores the console's participation state and encrypted writer
// credential for the configured CPA Usage Ranking service.
type RankingConfig struct {
	// ServiceURL is the endpoint this credential and seat are bound to.
	ServiceURL           string
	ReportingEnabled     bool
	ParticipationState   string
	CredentialCiphertext []byte
	CredentialNonce      []byte
	HasCredential        bool
	BoundServerID        string
	ClientID             string
	DisplayName          string
	AvatarID             string
	AvatarURL            string
	PendingRequestID     string
	PendingAuthorizeURL  string
	PendingStartedAtMS   *int64
	PendingExpiresAtMS   *int64
	LastSyncAtMS         *int64
	LastErrorCode        string
	LastErrorMessage     string
	LastErrorAtMS        *int64
	ConfigRevision       int64
	UpdatedAtMS          int64
}

// DefaultRankingConfig returns the opt-out default before an operator joins.
func DefaultRankingConfig() RankingConfig {
	return RankingConfig{
		ServiceURL:         DefaultRankingServiceURL,
		ReportingEnabled:   false,
		ParticipationState: RankingStateNotJoined,
		ConfigRevision:     0,
	}
}

// RankingDayState persists per-UTC-day revision cursors and any unconfirmed
// pending snapshot so crashes, timeouts, and retries remain idempotent.
type RankingDayState struct {
	UTCDay                 string
	ServiceURL             string
	ServerID               string
	PendingRevision        *int64
	PendingDigest          string
	PendingPayloadJSON     string
	PendingRequests        int64
	PendingTokens          int64
	PendingModels          int64
	CommittedRevision      int64
	CommittedDigest        string
	CommittedRequests      int64
	CommittedTokens        int64
	CommittedModels        int64
	CommittedAtMS          *int64
	RemoteConflictRevision *int64
	LastAttemptAtMS        *int64
	LastStatus             string
	LastErrorCode          string
	LastErrorMessage       string
	NextRetryAtMS          *int64
	ConsecutiveFailures    int
	UpdatedAtMS            int64
}

// RankingModelAggregate is one raw upstream model's canonical totals for a UTC day.
type RankingModelAggregate struct {
	Model            string
	TotalTokens      int64
	InputTokens      int64
	OutputTokens     int64
	CacheReadTokens  int64
	CacheWriteTokens int64
	ReasoningTokens  int64
	RequestCount     int64
	SuccessCount     int64
	TTFTSumMS        int64
	TTFTSamples      int64
	LatencySumMS     int64
	LatencySamples   int64
}

// RankingDailySnapshot is the consistent read-only snapshot of one UTC day's
// local usage together with ingestion completeness indicators.
type RankingDailySnapshot struct {
	UTCDay            string
	Source            string
	IsDetailRetained  bool
	PendingInboxCount int64
	HasIngestGap      bool
	Models            []RankingModelAggregate
}

// EncryptRankingSecret encrypts a writer Bearer secret for persistence.
func EncryptRankingSecret(cipher *appcrypto.Cipher, secret string) ([]byte, []byte, error) {
	if cipher == nil {
		return nil, nil, errors.New("secret cipher is not configured")
	}
	trimmed := strings.TrimSpace(secret)
	if trimmed == "" {
		return nil, nil, errors.New("ranking secret is empty")
	}
	return cipher.Encrypt([]byte(trimmed))
}

// DecryptRankingSecret decrypts the stored writer Bearer secret.
func DecryptRankingSecret(cipher *appcrypto.Cipher, cfg RankingConfig) (string, error) {
	if cipher == nil {
		return "", errors.New("secret cipher is not configured")
	}
	if len(cfg.CredentialCiphertext) == 0 || len(cfg.CredentialNonce) == 0 {
		return "", ErrNotFound
	}
	plain, err := cipher.Decrypt(cfg.CredentialCiphertext, cfg.CredentialNonce)
	if err != nil {
		return "", err
	}
	secret := string(plain)
	for i := range plain {
		plain[i] = 0
	}
	return secret, nil
}

// RankingBinding holds the non-secret seat identity needed to annotate public
// leaderboards without decoding encrypted writer credentials on every read.
type RankingBinding struct {
	ServiceURL    string
	ClientID      string
	HasCredential bool
	HasPending    bool
}

func (r *Repository) invalidateRankingBinding() {
	if r == nil {
		return
	}
	r.rankingBindingMu.Lock()
	r.rankingBindingGen++
	r.rankingBinding.Store(nil)
	r.rankingBindingMu.Unlock()
}

// GetRankingBinding returns the non-secret seat identity for public leaderboard
// requests using a write-invalidated process cache to avoid repeating SQLite
// reads across bursty leaderboard queries.
func (r *Repository) GetRankingBinding(ctx context.Context) (RankingBinding, error) {
	if r == nil || r.SQL() == nil {
		return RankingBinding{}, errors.New("repository is not initialized")
	}
	if cached := r.rankingBinding.Load(); cached != nil {
		return *cached, nil
	}
	r.rankingBindingMu.Lock()
	if cached := r.rankingBinding.Load(); cached != nil {
		r.rankingBindingMu.Unlock()
		return *cached, nil
	}
	gen := r.rankingBindingGen
	r.rankingBindingMu.Unlock()
	var (
		binding    RankingBinding
		hasCredInt int
		hasPendInt int
	)
	err := r.SQL().QueryRowContext(ctx, `
		SELECT service_url, client_id,
		       CASE WHEN credential_ciphertext IS NOT NULL AND length(credential_ciphertext) > 0
		                 AND credential_nonce IS NOT NULL AND length(credential_nonce) > 0
		            THEN 1 ELSE 0 END,
		       CASE WHEN pending_request_id <> '' THEN 1 ELSE 0 END
		FROM usage_ranking_config
		WHERE id = 1`).Scan(
		&binding.ServiceURL, &binding.ClientID, &hasCredInt, &hasPendInt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		binding = RankingBinding{ServiceURL: DefaultRankingServiceURL}
	} else if err != nil {
		return RankingBinding{}, fmt.Errorf("read usage ranking binding: %w", err)
	} else {
		if strings.TrimSpace(binding.ServiceURL) == "" {
			binding.ServiceURL = DefaultRankingServiceURL
		}
		binding.HasCredential = hasCredInt == 1
		binding.HasPending = hasPendInt == 1
	}
	r.rankingBindingMu.Lock()
	if r.rankingBindingGen == gen {
		copyBinding := binding
		r.rankingBinding.Store(&copyBinding)
	}
	r.rankingBindingMu.Unlock()
	return binding, nil
}

// GetRankingConfig reads the stored participation configuration, returning
// DefaultRankingConfig when the deployment has never configured ranking.
func (r *Repository) GetRankingConfig(ctx context.Context) (RankingConfig, error) {
	if r == nil || r.SQL() == nil {
		return RankingConfig{}, errors.New("repository is not initialized")
	}
	var (
		cfg            RankingConfig
		reportingInt   int
		pendingStarted sql.NullInt64
		pendingExpires sql.NullInt64
		lastSync       sql.NullInt64
		lastErrAt      sql.NullInt64
		ciphertext     []byte
		nonce          []byte
	)
	err := r.SQL().QueryRowContext(ctx, `
		SELECT service_url, reporting_enabled, participation_state,
		       credential_ciphertext, credential_nonce, bound_server_id,
		       client_id, display_name, avatar_id, avatar_url,
		       pending_request_id, pending_authorize_url,
		       pending_started_at_ms, pending_expires_at_ms,
		       last_sync_at_ms, last_error_code, last_error_message, last_error_at_ms,
		       config_revision, updated_at_ms
		FROM usage_ranking_config
		WHERE id = 1`).Scan(
		&cfg.ServiceURL, &reportingInt, &cfg.ParticipationState,
		&ciphertext, &nonce, &cfg.BoundServerID,
		&cfg.ClientID, &cfg.DisplayName, &cfg.AvatarID, &cfg.AvatarURL,
		&cfg.PendingRequestID, &cfg.PendingAuthorizeURL,
		&pendingStarted, &pendingExpires,
		&lastSync, &cfg.LastErrorCode, &cfg.LastErrorMessage, &lastErrAt,
		&cfg.ConfigRevision, &cfg.UpdatedAtMS,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return DefaultRankingConfig(), nil
	}
	if err != nil {
		return RankingConfig{}, fmt.Errorf("read usage ranking config: %w", err)
	}
	if strings.TrimSpace(cfg.ServiceURL) == "" {
		cfg.ServiceURL = DefaultRankingServiceURL
	}
	if strings.TrimSpace(cfg.ParticipationState) == "" {
		cfg.ParticipationState = RankingStateNotJoined
	}
	cfg.ReportingEnabled = reportingInt == 1
	if len(ciphertext) > 0 && len(nonce) > 0 {
		cfg.CredentialCiphertext = append([]byte(nil), ciphertext...)
		cfg.CredentialNonce = append([]byte(nil), nonce...)
		cfg.HasCredential = true
	}
	if pendingStarted.Valid {
		v := pendingStarted.Int64
		cfg.PendingStartedAtMS = &v
	}
	if pendingExpires.Valid {
		v := pendingExpires.Int64
		cfg.PendingExpiresAtMS = &v
	}
	if lastSync.Valid {
		v := lastSync.Int64
		cfg.LastSyncAtMS = &v
	}
	if lastErrAt.Valid {
		v := lastErrAt.Int64
		cfg.LastErrorAtMS = &v
	}
	return cfg, nil
}

// SaveRankingConfig writes the ranking configuration with optimistic revision checking.
// When expectedRevision is 0, it inserts row 1 only if no row exists yet.
func (r *Repository) SaveRankingConfig(ctx context.Context, cfg RankingConfig, expectedRevision int64) (int64, error) {
	if r == nil || r.SQL() == nil {
		return 0, errors.New("repository is not initialized")
	}
	cfg = normalizeRankingConfigForWrite(cfg)
	reportingInt := 0
	if cfg.ReportingEnabled {
		reportingInt = 1
	}
	var (
		res sql.Result
		err error
	)
	if expectedRevision == 0 {
		res, err = r.SQL().ExecContext(ctx, `
			INSERT INTO usage_ranking_config (
				id, service_url, reporting_enabled, participation_state,
				credential_ciphertext, credential_nonce, bound_server_id,
				client_id, display_name, avatar_id, avatar_url,
				pending_request_id, pending_authorize_url,
				pending_started_at_ms, pending_expires_at_ms,
				last_sync_at_ms, last_error_code, last_error_message, last_error_at_ms,
				config_revision, updated_at_ms
			) VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?)
			ON CONFLICT(id) DO NOTHING`,
			cfg.ServiceURL, reportingInt, cfg.ParticipationState,
			nullableBytes(cfg.CredentialCiphertext), nullableBytes(cfg.CredentialNonce), cfg.BoundServerID,
			cfg.ClientID, cfg.DisplayName, cfg.AvatarID, cfg.AvatarURL,
			cfg.PendingRequestID, cfg.PendingAuthorizeURL,
			cfg.PendingStartedAtMS, cfg.PendingExpiresAtMS,
			cfg.LastSyncAtMS, cfg.LastErrorCode, cfg.LastErrorMessage, cfg.LastErrorAtMS,
			cfg.UpdatedAtMS,
		)
	} else {
		res, err = r.SQL().ExecContext(ctx, `
			UPDATE usage_ranking_config
			SET service_url = ?, reporting_enabled = ?, participation_state = ?,
			    credential_ciphertext = ?, credential_nonce = ?, bound_server_id = ?,
			    client_id = ?, display_name = ?, avatar_id = ?, avatar_url = ?,
			    pending_request_id = ?, pending_authorize_url = ?,
			    pending_started_at_ms = ?, pending_expires_at_ms = ?,
			    last_sync_at_ms = ?, last_error_code = ?, last_error_message = ?, last_error_at_ms = ?,
			    config_revision = config_revision + 1, updated_at_ms = ?
			WHERE id = 1 AND config_revision = ?`,
			cfg.ServiceURL, reportingInt, cfg.ParticipationState,
			nullableBytes(cfg.CredentialCiphertext), nullableBytes(cfg.CredentialNonce), cfg.BoundServerID,
			cfg.ClientID, cfg.DisplayName, cfg.AvatarID, cfg.AvatarURL,
			cfg.PendingRequestID, cfg.PendingAuthorizeURL,
			cfg.PendingStartedAtMS, cfg.PendingExpiresAtMS,
			cfg.LastSyncAtMS, cfg.LastErrorCode, cfg.LastErrorMessage, cfg.LastErrorAtMS,
			cfg.UpdatedAtMS, expectedRevision,
		)
	}
	if err != nil {
		return 0, fmt.Errorf("save usage ranking config: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("check usage ranking config rows affected: %w", err)
	}
	if affected != 1 {
		return 0, ErrRankingConfigConflict
	}
	r.invalidateRankingBinding()
	return expectedRevision + 1, nil
}

// UpsertRankingConfig persists an authoritative ranking config transition
// serialized by the caller, incrementing config_revision atomically.
func (r *Repository) UpsertRankingConfig(ctx context.Context, cfg RankingConfig) (int64, error) {
	if r == nil || r.SQL() == nil {
		return 0, errors.New("repository is not initialized")
	}
	cfg = normalizeRankingConfigForWrite(cfg)
	reportingInt := 0
	if cfg.ReportingEnabled {
		reportingInt = 1
	}
	var newRevision int64
	err := r.SQL().QueryRowContext(ctx, `
		INSERT INTO usage_ranking_config (
			id, service_url, reporting_enabled, participation_state,
			credential_ciphertext, credential_nonce, bound_server_id,
			client_id, display_name, avatar_id, avatar_url,
			pending_request_id, pending_authorize_url,
			pending_started_at_ms, pending_expires_at_ms,
			last_sync_at_ms, last_error_code, last_error_message, last_error_at_ms,
			config_revision, updated_at_ms
		) VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?)
		ON CONFLICT(id) DO UPDATE SET
			service_url = excluded.service_url,
			reporting_enabled = excluded.reporting_enabled,
			participation_state = excluded.participation_state,
			credential_ciphertext = excluded.credential_ciphertext,
			credential_nonce = excluded.credential_nonce,
			bound_server_id = excluded.bound_server_id,
			client_id = excluded.client_id,
			display_name = excluded.display_name,
			avatar_id = excluded.avatar_id,
			avatar_url = excluded.avatar_url,
			pending_request_id = excluded.pending_request_id,
			pending_authorize_url = excluded.pending_authorize_url,
			pending_started_at_ms = excluded.pending_started_at_ms,
			pending_expires_at_ms = excluded.pending_expires_at_ms,
			last_sync_at_ms = excluded.last_sync_at_ms,
			last_error_code = excluded.last_error_code,
			last_error_message = excluded.last_error_message,
			last_error_at_ms = excluded.last_error_at_ms,
			config_revision = usage_ranking_config.config_revision + 1,
			updated_at_ms = excluded.updated_at_ms
		RETURNING config_revision`,
		cfg.ServiceURL, reportingInt, cfg.ParticipationState,
		nullableBytes(cfg.CredentialCiphertext), nullableBytes(cfg.CredentialNonce), cfg.BoundServerID,
		cfg.ClientID, cfg.DisplayName, cfg.AvatarID, cfg.AvatarURL,
		cfg.PendingRequestID, cfg.PendingAuthorizeURL,
		cfg.PendingStartedAtMS, cfg.PendingExpiresAtMS,
		cfg.LastSyncAtMS, cfg.LastErrorCode, cfg.LastErrorMessage, cfg.LastErrorAtMS,
		cfg.UpdatedAtMS,
	).Scan(&newRevision)
	if err != nil {
		return 0, fmt.Errorf("upsert usage ranking config: %w", err)
	}
	r.invalidateRankingBinding()
	return newRevision, nil
}

// ResetRankingState clears the stored writer credential, seat binding, pending
// registration, and all per-day sync states atomically while keeping or updating serviceURL.
func (r *Repository) ResetRankingState(ctx context.Context, serviceURL string) (RankingConfig, error) {
	if r == nil || r.SQL() == nil {
		return RankingConfig{}, errors.New("repository is not initialized")
	}
	serviceURL = strings.TrimSpace(serviceURL)
	if serviceURL == "" {
		serviceURL = DefaultRankingServiceURL
	}
	nowMS := time.Now().UnixMilli()
	tx, err := r.SQL().BeginTx(ctx, nil)
	if err != nil {
		return RankingConfig{}, fmt.Errorf("begin reset ranking state: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `DELETE FROM usage_ranking_day_state`); err != nil {
		return RankingConfig{}, fmt.Errorf("clear usage ranking day state: %w", err)
	}
	var newRev int64
	if err := tx.QueryRowContext(ctx, `
		INSERT INTO usage_ranking_config (
			id, service_url, reporting_enabled, participation_state,
			credential_ciphertext, credential_nonce, bound_server_id,
			client_id, display_name, avatar_id, avatar_url,
			pending_request_id, pending_authorize_url,
			pending_started_at_ms, pending_expires_at_ms,
			last_sync_at_ms, last_error_code, last_error_message, last_error_at_ms,
			config_revision, updated_at_ms
		) VALUES (1, ?, 0, ?, NULL, NULL, '', '', '', '', '', '', '', NULL, NULL, NULL, '', '', NULL, 1, ?)
		ON CONFLICT(id) DO UPDATE SET
			service_url = excluded.service_url,
			reporting_enabled = 0,
			participation_state = excluded.participation_state,
			credential_ciphertext = NULL,
			credential_nonce = NULL,
			bound_server_id = '',
			client_id = '',
			display_name = '',
			avatar_id = '',
			avatar_url = '',
			pending_request_id = '',
			pending_authorize_url = '',
			pending_started_at_ms = NULL,
			pending_expires_at_ms = NULL,
			last_sync_at_ms = NULL,
			last_error_code = '',
			last_error_message = '',
			last_error_at_ms = NULL,
			config_revision = usage_ranking_config.config_revision + 1,
			updated_at_ms = excluded.updated_at_ms
		RETURNING config_revision`,
		serviceURL, RankingStateNotJoined, nowMS,
	).Scan(&newRev); err != nil {
		return RankingConfig{}, fmt.Errorf("reset usage ranking config: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return RankingConfig{}, fmt.Errorf("commit reset ranking state: %w", err)
	}
	r.invalidateRankingBinding()
	return RankingConfig{
		ServiceURL:         serviceURL,
		ReportingEnabled:   false,
		ParticipationState: RankingStateNotJoined,
		ConfigRevision:     newRev,
		UpdatedAtMS:        nowMS,
	}, nil
}

// GetRankingDayState reads the persisted sync cursor for one UTC day.
func (r *Repository) GetRankingDayState(ctx context.Context, utcDay string) (RankingDayState, bool, error) {
	if r == nil || r.SQL() == nil {
		return RankingDayState{}, false, errors.New("repository is not initialized")
	}
	row := r.SQL().QueryRowContext(ctx, `
		SELECT utc_day, service_url, server_id,
		       pending_revision, pending_digest, pending_payload_json,
		       pending_requests, pending_tokens, pending_models,
		       committed_revision, committed_digest,
		       committed_requests, committed_tokens, committed_models, committed_at_ms,
		       remote_conflict_revision, last_attempt_at_ms, last_status,
		       last_error_code, last_error_message, next_retry_at_ms,
		       consecutive_failures, updated_at_ms
		FROM usage_ranking_day_state
		WHERE utc_day = ?`, utcDay)
	state, err := scanRankingDayState(row)
	if errors.Is(err, sql.ErrNoRows) {
		return RankingDayState{}, false, nil
	}
	if err != nil {
		return RankingDayState{}, false, fmt.Errorf("read usage ranking day state: %w", err)
	}
	return state, true, nil
}

// ListRankingDayStates returns stored sync states for the given UTC days.
func (r *Repository) ListRankingDayStates(ctx context.Context, utcDays []string) (map[string]RankingDayState, error) {
	result := make(map[string]RankingDayState, len(utcDays))
	if r == nil || r.SQL() == nil {
		return result, errors.New("repository is not initialized")
	}
	if len(utcDays) == 0 {
		return result, nil
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?, ", len(utcDays)), ", ")
	args := make([]any, 0, len(utcDays))
	for _, day := range utcDays {
		args = append(args, day)
	}
	rows, err := r.SQL().QueryContext(ctx, `
		SELECT utc_day, service_url, server_id,
		       pending_revision, pending_digest, pending_payload_json,
		       pending_requests, pending_tokens, pending_models,
		       committed_revision, committed_digest,
		       committed_requests, committed_tokens, committed_models, committed_at_ms,
		       remote_conflict_revision, last_attempt_at_ms, last_status,
		       last_error_code, last_error_message, next_retry_at_ms,
		       consecutive_failures, updated_at_ms
		FROM usage_ranking_day_state
		WHERE utc_day IN (`+placeholders+`)`, args...)
	if err != nil {
		return result, fmt.Errorf("list usage ranking day states: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		state, err := scanRankingDayState(rows)
		if err != nil {
			return result, fmt.Errorf("scan usage ranking day state: %w", err)
		}
		result[state.UTCDay] = state
	}
	return result, rows.Err()
}

// UpsertRankingDayState persists one UTC day's sync cursor and prunes older
// entries beyond the 14-day owner bound inside the same transaction.
func (r *Repository) UpsertRankingDayState(ctx context.Context, state RankingDayState, nowUTC time.Time) error {
	if r == nil || r.SQL() == nil {
		return errors.New("repository is not initialized")
	}
	if _, err := parseRankingUTCDay(state.UTCDay); err != nil {
		return err
	}
	if nowUTC.IsZero() {
		nowUTC = time.Now().UTC()
	}
	if state.UpdatedAtMS <= 0 {
		state.UpdatedAtMS = nowUTC.UnixMilli()
	}
	if strings.TrimSpace(state.LastStatus) == "" {
		state.LastStatus = RankingDayIdle
	}
	cutoffDay := nowUTC.UTC().AddDate(0, 0, -rankingDayStateRetentionDays).Format(rankingDayLayout)

	tx, err := r.SQL().BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin upsert usage ranking day state: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO usage_ranking_day_state (
			utc_day, service_url, server_id,
			pending_revision, pending_digest, pending_payload_json,
			pending_requests, pending_tokens, pending_models,
			committed_revision, committed_digest,
			committed_requests, committed_tokens, committed_models, committed_at_ms,
			remote_conflict_revision, last_attempt_at_ms, last_status,
			last_error_code, last_error_message, next_retry_at_ms,
			consecutive_failures, updated_at_ms
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(utc_day) DO UPDATE SET
			service_url = excluded.service_url,
			server_id = excluded.server_id,
			pending_revision = excluded.pending_revision,
			pending_digest = excluded.pending_digest,
			pending_payload_json = excluded.pending_payload_json,
			pending_requests = excluded.pending_requests,
			pending_tokens = excluded.pending_tokens,
			pending_models = excluded.pending_models,
			committed_revision = excluded.committed_revision,
			committed_digest = excluded.committed_digest,
			committed_requests = excluded.committed_requests,
			committed_tokens = excluded.committed_tokens,
			committed_models = excluded.committed_models,
			committed_at_ms = excluded.committed_at_ms,
			remote_conflict_revision = excluded.remote_conflict_revision,
			last_attempt_at_ms = excluded.last_attempt_at_ms,
			last_status = excluded.last_status,
			last_error_code = excluded.last_error_code,
			last_error_message = excluded.last_error_message,
			next_retry_at_ms = excluded.next_retry_at_ms,
			consecutive_failures = excluded.consecutive_failures,
			updated_at_ms = excluded.updated_at_ms`,
		state.UTCDay, state.ServiceURL, state.ServerID,
		state.PendingRevision, state.PendingDigest, state.PendingPayloadJSON,
		state.PendingRequests, state.PendingTokens, state.PendingModels,
		state.CommittedRevision, state.CommittedDigest,
		state.CommittedRequests, state.CommittedTokens, state.CommittedModels, state.CommittedAtMS,
		state.RemoteConflictRevision, state.LastAttemptAtMS, state.LastStatus,
		state.LastErrorCode, state.LastErrorMessage, state.NextRetryAtMS,
		state.ConsecutiveFailures, state.UpdatedAtMS,
	); err != nil {
		return fmt.Errorf("upsert usage ranking day state: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM usage_ranking_day_state WHERE utc_day < ?`, cutoffDay); err != nil {
		return fmt.Errorf("prune usage ranking day state: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit usage ranking day state: %w", err)
	}
	return nil
}

// ClearRankingDayStates deletes all persisted per-day cursors.
func (r *Repository) ClearRankingDayStates(ctx context.Context) error {
	if r == nil || r.SQL() == nil {
		return errors.New("repository is not initialized")
	}
	_, err := r.SQL().ExecContext(ctx, `DELETE FROM usage_ranking_day_state`)
	return err
}

// ReadRankingDailySnapshot aggregates one UTC calendar day's local usage using
// OMC's canonical token accounting rules inside one read-only SQLite snapshot.
//
// When usage_events still covers the full UTC day (the common case because
// request retention defaults to 90 days), it reads usage_events directly so it
// excludes zero-token non-generation warmups and counts measured latency_ms > 0
// samples without fabricating zeros. If retention has already pruned the day,
// it falls back to permanent usage_facts_daily while leaving unmeasured latency
// samples as 0 (null average).
func (r *Repository) ReadRankingDailySnapshot(ctx context.Context, instanceID, utcDay string) (RankingDailySnapshot, error) {
	snapshot := RankingDailySnapshot{UTCDay: utcDay, Models: []RankingModelAggregate{}}
	if r == nil || r.SQL() == nil {
		return snapshot, errors.New("repository is not initialized")
	}
	dayStart, err := parseRankingUTCDay(utcDay)
	if err != nil {
		return snapshot, err
	}
	if strings.TrimSpace(instanceID) == "" {
		instanceID = "default"
	}
	dayStartMS := dayStart.UnixMilli()
	dayEndMS := dayStartMS + DayBucketMS - 1

	tx, err := r.SQL().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return snapshot, fmt.Errorf("begin ranking daily snapshot: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	horizonMS, err := lifecycleHorizonMS(ctx, tx, LifecycleUsageDetail)
	if err != nil {
		return snapshot, err
	}
	if err := tx.QueryRowContext(ctx, `
		SELECT COUNT(1) FROM usage_inboxes WHERE instance_id = ? AND status = ?`,
		instanceID, InboxPending,
	).Scan(&snapshot.PendingInboxCount); err != nil {
		return snapshot, fmt.Errorf("read pending usage inbox count: %w", err)
	}
	if err := tx.QueryRowContext(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM ingest_gaps
			WHERE instance_id = ? AND started_at_ms <= ? AND ended_at_ms >= ?
		)`, instanceID, dayEndMS, dayStartMS,
	).Scan(&snapshot.HasIngestGap); err != nil {
		return snapshot, fmt.Errorf("read ranking ingest gap flag: %w", err)
	}

	if horizonMS <= dayStartMS {
		snapshot.Source = "usage_events"
		snapshot.IsDetailRetained = true
		rows, err := tx.QueryContext(ctx, `
			WITH s1 AS MATERIALIZED (
				SELECT model, failed, generate, latency_ms, ttft_ms,
				       `+eventStage1Cols+`
				FROM usage_events INDEXED BY idx_usage_events_instance_time
				WHERE instance_id = ? AND timestamp_ms >= ? AND timestamp_ms <= ?
				  AND (generate = 1 OR total_tokens > 0 OR input_tokens > 0 OR output_tokens > 0
				       OR cached_tokens > 0 OR cache_read_tokens > 0 OR cache_creation_tokens > 0
			       OR reasoning_tokens > 0)
			)
			SELECT model,
			       COALESCE(SUM(`+stageTotalExpr+`), 0) AS total_tokens,
			       COALESCE(SUM(_pr), 0) AS input_tokens,
			       COALESCE(SUM(_comp), 0) AS output_tokens,
			       COALESCE(SUM(_cr), 0) AS cache_read_tokens,
			       COALESCE(SUM(_cw), 0) AS cache_write_tokens,
			       COALESCE(SUM(_rr), 0) AS reasoning_tokens,
			       COUNT(1) AS request_count,
			       COALESCE(SUM(CASE WHEN failed = 0 THEN 1 ELSE 0 END), 0) AS success_count,
			       -- Timing samples come only from successful generations within the upstream
			       -- protocol bounds: positive integer ms (TTFT >= 1 ms) and <= 3,600,000 ms (1h).
			       COALESCE(SUM(CASE WHEN failed = 0 AND generate = 1 AND ttft_ms IS NOT NULL AND ttft_ms > 0 AND ttft_ms <= 3600000 THEN ttft_ms ELSE 0 END), 0) AS ttft_sum_ms,
			       COALESCE(SUM(CASE WHEN failed = 0 AND generate = 1 AND ttft_ms IS NOT NULL AND ttft_ms > 0 AND ttft_ms <= 3600000 THEN 1 ELSE 0 END), 0) AS ttft_samples,
			       COALESCE(SUM(CASE WHEN failed = 0 AND generate = 1 AND latency_ms > 0 AND latency_ms <= 3600000 THEN latency_ms ELSE 0 END), 0) AS latency_sum_ms,
			       COALESCE(SUM(CASE WHEN failed = 0 AND generate = 1 AND latency_ms > 0 AND latency_ms <= 3600000 THEN 1 ELSE 0 END), 0) AS latency_samples
			FROM (
				SELECT *, `+stagePromptFromPBCompExpr+` AS _pr
				FROM (
					SELECT *, `+stageCompFromPBExpr+` AS _comp
					FROM (
						SELECT *, `+stagePromptBaseExpr+` AS _pb FROM s1
					)
				)
			)
			GROUP BY model
			ORDER BY total_tokens DESC, request_count DESC, model ASC`,
			instanceID, dayStartMS, dayEndMS,
		)
		if err != nil {
			return snapshot, fmt.Errorf("query ranking daily usage events: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var agg RankingModelAggregate
			if err := rows.Scan(
				&agg.Model,
				&agg.TotalTokens,
				&agg.InputTokens,
				&agg.OutputTokens,
				&agg.CacheReadTokens,
				&agg.CacheWriteTokens,
				&agg.ReasoningTokens,
				&agg.RequestCount,
				&agg.SuccessCount,
				&agg.TTFTSumMS,
				&agg.TTFTSamples,
				&agg.LatencySumMS,
				&agg.LatencySamples,
			); err != nil {
				return snapshot, fmt.Errorf("scan ranking daily model row: %w", err)
			}
			snapshot.Models = append(snapshot.Models, agg)
		}
		if err := rows.Err(); err != nil {
			return snapshot, fmt.Errorf("iterate ranking daily model rows: %w", err)
		}
		return snapshot, nil
	}

	// Detail records for this UTC day were already pruned. Permanent usage_facts
	// merge generation and non-generation warmup counts into a single request counter,
	// so they cannot guarantee Ranking's warmup-excluded request eligibility. Leave
	// snapshot.Models empty and mark IsDetailRetained=false so automated reporting
	// never inflates or fabricates pruned-day request totals.
	snapshot.Source = "usage_detail_pruned"
	snapshot.IsDetailRetained = false
	return snapshot, nil
}

func parseRankingUTCDay(raw string) (time.Time, error) {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) != len(rankingDayLayout) {
		return time.Time{}, fmt.Errorf("invalid UTC day %q", raw)
	}
	parsed, err := time.ParseInLocation(rankingDayLayout, trimmed, time.UTC)
	if err != nil || parsed.Format(rankingDayLayout) != trimmed {
		return time.Time{}, fmt.Errorf("invalid UTC day %q", raw)
	}
	return parsed.UTC(), nil
}

// RecordRankingSyncOutcome stores when reporting last succeeded and its last error without
// advancing config_revision: an outcome is not a settings change, so it must not invalidate a
// settings edit the operator already has open.
func (r *Repository) RecordRankingSyncOutcome(ctx context.Context, cfg RankingConfig) error {
	if r == nil || r.SQL() == nil {
		return errors.New("repository is not initialized")
	}
	cfg = normalizeRankingConfigForWrite(cfg)
	if _, err := r.SQL().ExecContext(ctx, `
		UPDATE usage_ranking_config
		SET last_sync_at_ms = ?, last_error_code = ?, last_error_message = ?, last_error_at_ms = ?, updated_at_ms = ?
		WHERE id = 1`,
		cfg.LastSyncAtMS, cfg.LastErrorCode, cfg.LastErrorMessage, cfg.LastErrorAtMS, cfg.UpdatedAtMS,
	); err != nil {
		return fmt.Errorf("record usage ranking sync outcome: %w", err)
	}
	return nil
}

func normalizeRankingConfigForWrite(cfg RankingConfig) RankingConfig {
	cfg.ServiceURL = strings.TrimSpace(cfg.ServiceURL)
	if cfg.ServiceURL == "" {
		cfg.ServiceURL = DefaultRankingServiceURL
	}
	cfg.ParticipationState = strings.TrimSpace(cfg.ParticipationState)
	if cfg.ParticipationState == "" {
		cfg.ParticipationState = RankingStateNotJoined
	}
	if cfg.UpdatedAtMS <= 0 {
		cfg.UpdatedAtMS = time.Now().UnixMilli()
	}
	return cfg
}

func nullableBytes(value []byte) any {
	if len(value) == 0 {
		return nil
	}
	return value
}

type rankingDayScanner interface {
	Scan(dest ...any) error
}

func scanRankingDayState(scanner rankingDayScanner) (RankingDayState, error) {
	var (
		state          RankingDayState
		pendingRev     sql.NullInt64
		committedAt    sql.NullInt64
		remoteConflict sql.NullInt64
		lastAttempt    sql.NullInt64
		nextRetry      sql.NullInt64
	)
	if err := scanner.Scan(
		&state.UTCDay, &state.ServiceURL, &state.ServerID,
		&pendingRev, &state.PendingDigest, &state.PendingPayloadJSON,
		&state.PendingRequests, &state.PendingTokens, &state.PendingModels,
		&state.CommittedRevision, &state.CommittedDigest,
		&state.CommittedRequests, &state.CommittedTokens, &state.CommittedModels, &committedAt,
		&remoteConflict, &lastAttempt, &state.LastStatus,
		&state.LastErrorCode, &state.LastErrorMessage, &nextRetry,
		&state.ConsecutiveFailures, &state.UpdatedAtMS,
	); err != nil {
		return RankingDayState{}, err
	}
	if pendingRev.Valid {
		v := pendingRev.Int64
		state.PendingRevision = &v
	}
	if committedAt.Valid {
		v := committedAt.Int64
		state.CommittedAtMS = &v
	}
	if remoteConflict.Valid {
		v := remoteConflict.Int64
		state.RemoteConflictRevision = &v
	}
	if lastAttempt.Valid {
		v := lastAttempt.Int64
		state.LastAttemptAtMS = &v
	}
	if nextRetry.Valid {
		v := nextRetry.Int64
		state.NextRetryAtMS = &v
	}
	return state, nil
}
