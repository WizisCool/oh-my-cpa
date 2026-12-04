ALTER TABLE quota_auto_pauses ADD COLUMN pending_verify INTEGER NOT NULL DEFAULT 0;
ALTER TABLE quota_auto_pauses ADD COLUMN manual_disable_pending_at_ms INTEGER;
