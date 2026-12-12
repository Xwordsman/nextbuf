ALTER TABLE site_settings ALTER COLUMN post_enhance_settings SET DEFAULT
    '{"poll":false,"max_options":15,"bounty":false,"bounty_min":5,"bounty_max":500,"lottery":false,"lottery_cost":10,"lottery_ticket_price":1,
      "lottery_reply":true,"lottery_reply_text":"感谢楼主分享，已参与抽奖！","lottery_reply_bump":true,
      "lottery_reply_rewards":false,"lottery_reply_trust":false,"lottery_reply_notify":false,
      "redpacket":false,"packet_min":5,"packet_max":5000,"packet_count_max":100}';

UPDATE site_settings SET post_enhance_settings =
    '{"lottery_reply":true,"lottery_reply_text":"感谢楼主分享，已参与抽奖！","lottery_reply_bump":true,
      "lottery_reply_rewards":false,"lottery_reply_trust":false,"lottery_reply_notify":false}'::jsonb || post_enhance_settings;

ALTER TABLE posts ADD COLUMN lottery_reply boolean NOT NULL DEFAULT false,
    ADD COLUMN counts_for_trust boolean NOT NULL DEFAULT true;
CREATE UNIQUE INDEX posts_lottery_reply_idx ON posts (topic_id, author_id) WHERE lottery_reply;
ALTER TABLE post_enhancements ADD COLUMN last_reply_bump_at timestamptz;
-- A held feed timestamp is not a manual promotion.
ALTER TABLE topics ADD COLUMN lottery_rank_held boolean NOT NULL DEFAULT false;
