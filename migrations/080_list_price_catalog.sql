-- Store the model makers' own published list prices, downloaded at runtime from
-- models.dev exactly as the OpenRouter catalog is downloaded and stored. Keeping
-- it in SQLite means a restart, an offline period or a network failure still has
-- a verified maker price to corroborate a reseller floor with, and nothing about
-- the vendor's file has to be committed to the repository or refreshed by hand.
--
-- The rows are reduced to what pricing needs: the walk that produced them is
-- reproducible from the network at any time, so nothing here is authoritative
-- history and the whole table is replaced on each successful download.

CREATE TABLE pricing_list_price_catalog (
    provider TEXT NOT NULL CHECK (length(provider) BETWEEN 1 AND 64),
    model_key TEXT NOT NULL CHECK (length(model_key) BETWEEN 1 AND 256),
    -- Where this listing applies: a maker that sells through separate regional
    -- platforms publishes one price list per region, and they are not the same offer.
    -- The region is a property of the provider key the listing came from (StepFun
    -- sells as `stepfun` in China and `stepfun-ai` globally), so it is not part of the
    -- identity below: one provider key can only ever yield one region.
    region TEXT NOT NULL DEFAULT 'global' CHECK (region IN ('global', 'cn')),
    model_id TEXT NOT NULL CHECK (length(model_id) BETWEEN 1 AND 256),
    canonical_model_id TEXT NOT NULL DEFAULT '' CHECK (length(canonical_model_id) <= 256),
    version TEXT NOT NULL DEFAULT '' CHECK (length(version) <= 32),
    prompt_price_per_1m REAL NOT NULL CHECK (prompt_price_per_1m > 0),
    completion_price_per_1m REAL NOT NULL CHECK (completion_price_per_1m > 0),
    cache_read_price_per_1m REAL NOT NULL CHECK (cache_read_price_per_1m >= 0),
    cache_write_price_per_1m REAL NOT NULL CHECK (cache_write_price_per_1m >= 0),
    -- One row per provider and normalized model key, which is also the identity the
    -- download collapses onto before storing: an aggregator's several reseller copies
    -- of one model arrive here as a single row, or as none when they disagree.
    PRIMARY KEY (provider, model_key)
) WITHOUT ROWID;

CREATE INDEX pricing_list_price_canonical ON pricing_list_price_catalog (canonical_model_id)
    WHERE canonical_model_id <> '';

-- No seed row: the row appears with the first successful download, so a fresh
-- database needs no bootstrap-only insert kept in step with this migration.
-- No diagnostic column here on purpose: this row is readable through the read-only
-- query surface, and a free-text error field is where an upstream URL with a proxy
-- credential would end up. A failed download is logged, not stored.
CREATE TABLE pricing_list_price_state (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    fetched_at_ms INTEGER NOT NULL
);
