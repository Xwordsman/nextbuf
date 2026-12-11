ALTER TABLE site_settings ALTER COLUMN post_enhance_settings SET DEFAULT
    '{"poll":false,"max_options":15,"bounty":false,"bounty_min":5,"bounty_max":500,"lottery":false,"lottery_cost":10,"lottery_ticket_price":1,"redpacket":false,"packet_min":5,"packet_max":5000,"packet_count_max":100}';

UPDATE site_settings SET post_enhance_settings = (post_enhance_settings - 'lottery_join_max') || jsonb_build_object(
    'lottery_cost', COALESCE(NULLIF((post_enhance_settings->>'lottery_cost')::integer, 0), 10),
    'lottery_ticket_price', 1
);
