-- Endpoint provenance is part of the price evidence locked by each request.
-- A source-only change needs a new version even when token rates are unchanged.
DROP TRIGGER IF EXISTS price_version_on_update;

CREATE TRIGGER price_version_on_update AFTER UPDATE ON model_prices
WHEN OLD.prompt_price_per_1m IS NOT NEW.prompt_price_per_1m OR OLD.completion_price_per_1m IS NOT NEW.completion_price_per_1m
 OR OLD.cache_read_price_per_1m IS NOT NEW.cache_read_price_per_1m OR OLD.cache_write_price_per_1m IS NOT NEW.cache_write_price_per_1m
 OR OLD.price_multiplier IS NOT NEW.price_multiplier OR OLD.source IS NOT NEW.source
 OR OLD.tiers_json IS NOT NEW.tiers_json OR OLD.upstream_id IS NOT NEW.upstream_id
 OR OLD.endpoint_provider IS NOT NEW.endpoint_provider OR OLD.endpoint_tag IS NOT NEW.endpoint_tag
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
