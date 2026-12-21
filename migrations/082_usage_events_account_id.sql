-- Store the optional operator-configured API-key account-id propagated by CPA v8.1.34+.
ALTER TABLE usage_events ADD COLUMN account_id TEXT NOT NULL DEFAULT '';
