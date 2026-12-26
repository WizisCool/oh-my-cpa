-- Retain CPA's optional observed upstream target per attempt as bounded request-detail
-- evidence. Absence stays empty (unknown); historical rows are never backfilled.
ALTER TABLE usage_events ADD COLUMN upstream_endpoint TEXT NOT NULL DEFAULT '';
ALTER TABLE usage_events ADD COLUMN upstream_origin TEXT NOT NULL DEFAULT '';
ALTER TABLE usage_events ADD COLUMN upstream_transport TEXT NOT NULL DEFAULT ''
    CHECK (upstream_transport IN ('', 'http', 'websocket', 'websocket_relay'));
