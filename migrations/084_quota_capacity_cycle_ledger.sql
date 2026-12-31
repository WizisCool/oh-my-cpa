-- Preserve owner isolation, owner cutoff, terminal flat-observation counters,
-- and latest flat-observation instant across the expanded 24-cycle quota ledger
-- history without bloating points_json.
ALTER TABLE quota_capacity_cycles ADD COLUMN owner_fingerprint TEXT NOT NULL DEFAULT '';
ALTER TABLE quota_capacity_cycles ADD COLUMN owner_cutoff_ms INTEGER NOT NULL DEFAULT 0;
ALTER TABLE quota_capacity_cycles ADD COLUMN last_observed_at_ms INTEGER NOT NULL DEFAULT 0;
ALTER TABLE quota_capacity_cycles ADD COLUMN terminal_point_json TEXT NOT NULL DEFAULT '';
