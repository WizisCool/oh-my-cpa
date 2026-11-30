-- The ranking service now shows the GitHub avatar of the authorizing account,
-- so the seat keeps that URL and registration no longer carries a chosen avatar.

ALTER TABLE usage_ranking_config ADD COLUMN avatar_url TEXT NOT NULL DEFAULT '';
ALTER TABLE usage_ranking_config DROP COLUMN pending_avatar_id;
