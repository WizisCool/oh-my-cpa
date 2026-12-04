CREATE TABLE IF NOT EXISTS quota_auto_pauses (
    auth_index          TEXT PRIMARY KEY,
    file_name           TEXT NOT NULL DEFAULT '',
    provider            TEXT NOT NULL DEFAULT '',
    account_id          TEXT NOT NULL DEFAULT '',
    reason_window       TEXT NOT NULL DEFAULT '',
    used_percent        REAL NOT NULL DEFAULT 0,
    threshold_percent   INTEGER NOT NULL DEFAULT 0,
    paused_at_ms        INTEGER,
    reset_at_ms         INTEGER NOT NULL,
    recover_at_ms       INTEGER NOT NULL,
    suppressed_until_ms INTEGER,
    updated_at_ms       INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_quota_auto_pauses_active_recover
    ON quota_auto_pauses (recover_at_ms)
    WHERE paused_at_ms IS NOT NULL AND suppressed_until_ms IS NULL;
