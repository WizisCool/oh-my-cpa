-- Early development builds of migration 084 recorded version 84 after adding
-- only owner_fingerprint and last_observed_at_ms to quota_capacity_cycles,
-- before owner_cutoff_ms and terminal_point_json were added to the shipped
-- 084 script. The Go hook inspects the live schema and adds any missing
-- columns idempotently; SQLite has no ADD COLUMN IF NOT EXISTS.
SELECT 1 FROM quota_capacity_cycles LIMIT 0;
