-- Release ranks held by the old cooldown only where automatic bumps are enabled.
UPDATE topics
SET feed_rank_at = NULL, lottery_rank_held = false
WHERE lottery_rank_held AND isfinite(feed_rank_at)
  AND EXISTS (
      SELECT 1 FROM site_settings
      WHERE post_enhance_settings @> '{"lottery_reply_bump":true}'
  );
