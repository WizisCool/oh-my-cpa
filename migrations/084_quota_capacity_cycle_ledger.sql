-- Preserve owner isolation and the latest flat-observation instant across the
-- expanded 24-cycle quota ledger history without bloating points_json.
ALTER TABLE quota_capacity_cycles ADD COLUMN owner_fingerprint TEXT NOT NULL DEFAULT '';
ALTER TABLE quota_capacity_cycles ADD COLUMN last_observed_at_ms INTEGER NOT NULL DEFAULT 0;
