-- Persist per-request peak output throughput (millitokens/sec, inclusive
-- completion tokens / total latency) across usage fact grains so Insights can
-- display per-model Peak TPS from the cube without scanning usage_events.
-- Newly recorded peaks survive detail retention going forward; the upgrade
-- backfill populates existing fact rows from surviving retained usage_events
-- and cannot recover peaks from records already pruned before the upgrade.
ALTER TABLE usage_facts_15m ADD COLUMN peak_tps_milli INTEGER NOT NULL DEFAULT 0;
ALTER TABLE usage_facts_daily ADD COLUMN peak_tps_milli INTEGER NOT NULL DEFAULT 0;
ALTER TABLE usage_facts_local_daily ADD COLUMN peak_tps_milli INTEGER NOT NULL DEFAULT 0;
ALTER TABLE usage_client_facts_15m ADD COLUMN peak_tps_milli INTEGER NOT NULL DEFAULT 0;
ALTER TABLE usage_client_facts_daily ADD COLUMN peak_tps_milli INTEGER NOT NULL DEFAULT 0;
