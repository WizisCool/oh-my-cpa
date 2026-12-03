-- Record which OpenRouter provider endpoint and tag supplied each automatic or
-- linked price so request cost breakdowns and the price book distinguish
-- first-party standard rates from fallback or reseller endpoints without minting
-- spurious price versions when rates themselves are unchanged.

ALTER TABLE pricing_upstream_catalog
    ADD COLUMN endpoint_provider TEXT NOT NULL DEFAULT '' CHECK (length(endpoint_provider) <= 128);
ALTER TABLE pricing_upstream_catalog
    ADD COLUMN endpoint_tag TEXT NOT NULL DEFAULT '' CHECK (length(endpoint_tag) <= 128);

ALTER TABLE model_prices
    ADD COLUMN endpoint_provider TEXT NOT NULL DEFAULT '' CHECK (length(endpoint_provider) <= 128);
ALTER TABLE model_prices
    ADD COLUMN endpoint_tag TEXT NOT NULL DEFAULT '' CHECK (length(endpoint_tag) <= 128);

ALTER TABLE model_price_versions
    ADD COLUMN endpoint_provider TEXT NOT NULL DEFAULT '' CHECK (length(endpoint_provider) <= 128);
ALTER TABLE model_price_versions
    ADD COLUMN endpoint_tag TEXT NOT NULL DEFAULT '' CHECK (length(endpoint_tag) <= 128);

DROP TRIGGER IF EXISTS price_version_on_insert;
DROP TRIGGER IF EXISTS price_version_on_update;
DROP TRIGGER IF EXISTS price_version_on_delete;

CREATE TRIGGER price_version_on_insert AFTER INSERT ON model_prices
BEGIN
    INSERT INTO model_price_versions(
        model, effective_from_ms, available, prompt_price_per_1m, completion_price_per_1m,
        cache_read_price_per_1m, cache_write_price_per_1m, price_multiplier, source,
        tiers_json, upstream_id, endpoint_provider, endpoint_tag
    )
    VALUES (
        NEW.model, CAST(unixepoch('subsec') * 1000 AS INTEGER), 1, NEW.prompt_price_per_1m, NEW.completion_price_per_1m,
        NEW.cache_read_price_per_1m, NEW.cache_write_price_per_1m, NEW.price_multiplier, NEW.source,
        NEW.tiers_json, NEW.upstream_id, NEW.endpoint_provider, NEW.endpoint_tag
    );
END;

CREATE TRIGGER price_version_on_update AFTER UPDATE ON model_prices
WHEN OLD.prompt_price_per_1m IS NOT NEW.prompt_price_per_1m OR OLD.completion_price_per_1m IS NOT NEW.completion_price_per_1m
 OR OLD.cache_read_price_per_1m IS NOT NEW.cache_read_price_per_1m OR OLD.cache_write_price_per_1m IS NOT NEW.cache_write_price_per_1m
 OR OLD.price_multiplier IS NOT NEW.price_multiplier OR OLD.source IS NOT NEW.source
 OR OLD.tiers_json IS NOT NEW.tiers_json OR OLD.upstream_id IS NOT NEW.upstream_id
BEGIN
    INSERT INTO model_price_versions(
        model, effective_from_ms, available, prompt_price_per_1m, completion_price_per_1m,
        cache_read_price_per_1m, cache_write_price_per_1m, price_multiplier, source,
        tiers_json, upstream_id, endpoint_provider, endpoint_tag
    )
    VALUES (
        NEW.model, CAST(unixepoch('subsec') * 1000 AS INTEGER), 1, NEW.prompt_price_per_1m, NEW.completion_price_per_1m,
        NEW.cache_read_price_per_1m, NEW.cache_write_price_per_1m, NEW.price_multiplier, NEW.source,
        NEW.tiers_json, NEW.upstream_id, NEW.endpoint_provider, NEW.endpoint_tag
    );
END;

CREATE TRIGGER price_version_on_delete AFTER DELETE ON model_prices
BEGIN
    INSERT INTO model_price_versions(
        model, effective_from_ms, available, prompt_price_per_1m, completion_price_per_1m,
        cache_read_price_per_1m, cache_write_price_per_1m, price_multiplier, source,
        tiers_json, upstream_id, endpoint_provider, endpoint_tag
    )
    VALUES (
        OLD.model, CAST(unixepoch('subsec') * 1000 AS INTEGER), 0, OLD.prompt_price_per_1m, OLD.completion_price_per_1m,
        OLD.cache_read_price_per_1m, OLD.cache_write_price_per_1m, OLD.price_multiplier, OLD.source,
        OLD.tiers_json, OLD.upstream_id, OLD.endpoint_provider, OLD.endpoint_tag
    );
END;
