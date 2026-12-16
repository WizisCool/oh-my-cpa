CREATE TABLE IF NOT EXISTS quota_priority_boosts (
    auth_index          TEXT PRIMARY KEY,
    file_name           TEXT NOT NULL DEFAULT '',
    provider            TEXT NOT NULL DEFAULT '',
    account_id          TEXT NOT NULL DEFAULT '',
    original_priority   INTEGER NOT NULL DEFAULT 0,
    boosted_priority    INTEGER NOT NULL DEFAULT 0,
    pending_priority    INTEGER,
    reset_at_ms         INTEGER NOT NULL,
    boosted_at_ms       INTEGER,
    suppressed_until_ms INTEGER,
    updated_at_ms       INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_quota_priority_boosts_active
    ON quota_priority_boosts (reset_at_ms)
    WHERE boosted_at_ms IS NOT NULL AND suppressed_until_ms IS NULL;
