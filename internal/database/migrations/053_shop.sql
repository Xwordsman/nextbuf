ALTER TABLE site_settings ADD COLUMN shop_settings jsonb NOT NULL DEFAULT '{"enabled":false,"promotion_limit":5}';

CREATE TABLE shop_products (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    code text NOT NULL UNIQUE,
    name text NOT NULL,
    description text NOT NULL,
    kind text NOT NULL CHECK (kind IN ('color','frame','uid-mark','number','checkin','highlight','node','global')),
    appearance text NOT NULL DEFAULT '',
    vanity_number bigint UNIQUE CHECK (vanity_number > 0),
    duration_hours integer NOT NULL CHECK (duration_hours BETWEEN 0 AND 8760),
    price bigint NOT NULL CHECK (price BETWEEN 0 AND 1000000000),
    stock integer CHECK (stock >= 0),
    sold integer NOT NULL DEFAULT 0 CHECK (sold >= 0),
    hold_limit integer NOT NULL CHECK (hold_limit BETWEEN 1 AND 100),
    listed boolean NOT NULL DEFAULT true,
    CHECK ((kind = 'number') = (vanity_number IS NOT NULL)),
    CHECK (stock IS NULL OR sold <= stock)
);

CREATE TABLE shop_inventory (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id bigint REFERENCES users ON DELETE SET NULL,
    product_id bigint NOT NULL REFERENCES shop_products,
    name text NOT NULL,
    kind text NOT NULL,
    appearance text NOT NULL,
    vanity_number bigint,
    duration_hours integer NOT NULL,
    equipped boolean NOT NULL DEFAULT false,
    expires_at timestamptz,
    consumed_at timestamptz,
    purchased_at timestamptz NOT NULL DEFAULT statement_timestamp()
);
CREATE INDEX shop_inventory_member_idx ON shop_inventory (user_id, id DESC);
CREATE UNIQUE INDEX shop_inventory_equipped_idx ON shop_inventory (user_id, kind) WHERE equipped;

CREATE TABLE shop_promotions (
    inventory_id bigint PRIMARY KEY REFERENCES shop_inventory,
    user_id bigint REFERENCES users ON DELETE SET NULL,
    topic_id bigint REFERENCES topics ON DELETE SET NULL,
    kind text NOT NULL CHECK (kind IN ('highlight','node','global')),
    appearance text NOT NULL,
    expires_at timestamptz NOT NULL
);
CREATE INDEX shop_promotions_active_idx ON shop_promotions (kind, expires_at);
CREATE INDEX shop_promotions_topic_idx ON shop_promotions (topic_id, expires_at);

CREATE TABLE shop_operations (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id bigint REFERENCES users ON DELETE SET NULL,
    username text NOT NULL,
    request_key text,
    action text NOT NULL CHECK (action IN ('purchase','equip','remove','use','checkin')),
    inventory_id bigint NOT NULL REFERENCES shop_inventory,
    topic_id bigint,
    price bigint NOT NULL DEFAULT 0 CHECK (price >= 0),
    created_at timestamptz NOT NULL DEFAULT statement_timestamp(),
    UNIQUE (user_id, request_key)
);
CREATE INDEX shop_operations_user_idx ON shop_operations (user_id, id DESC);

INSERT INTO shop_products (code, name, description, kind, appearance, duration_hours, price, hold_limit) VALUES
    ('color-blue', '蓝色昵称', '装备后在主题、回复和个人主页展示。', 'color', 'blue', 720, 300, 1),
    ('color-purple', '紫色昵称', '装备后在主题、回复和个人主页展示。', 'color', 'purple', 720, 300, 1),
    ('frame-gold', '金色头像框', '装备后为头像加上金色边框。', 'frame', 'gold', 720, 600, 1),
    ('uid-mark', 'UID 金标', '在个人主页上标记自己的原始 UID。永久有效。', 'uid-mark', '', 0, 1000, 1),
    ('checkin-double', '签到双倍卡', '手动签到时使用，领取双倍奖励。', 'checkin', '', 0, 20, 10),
    ('highlight-1h', '标题高亮 1 小时', '为自己的一篇公开主题设置标题颜色。', 'highlight', 'gold', 1, 50, 5),
    ('node-promotion-24h', '节点推广 24 小时', '在主题所在节点的最新回复页顶部展示。', 'node', '', 24, 200, 5),
    ('global-promotion-1h', '全站推广 1 小时', '在首页和各节点的最新回复页顶部展示。', 'global', '', 1, 500, 5);

ALTER TABLE point_entries ADD COLUMN shop_operation_id bigint REFERENCES shop_operations;
ALTER TABLE point_entries DROP CONSTRAINT point_entries_source_check;
ALTER TABLE point_entries ADD CONSTRAINT point_entries_source_check CHECK (
    (shop_operation_id IS NULL AND (
    (enhancement_topic_id IS NULL AND (
        (tip_id IS NULL AND (
            (verification_id IS NULL AND (
                (invite_id IS NULL AND (
                    (kind IN ('topic', 'reply', 'topic_author', 'like') AND checkin_day IS NULL)
                    OR (kind IN ('checkin', 'registration', 'admin_adjustment') AND topic_id IS NULL AND post_id IS NULL
                        AND counterparty_id IS NULL AND revoked_at IS NULL AND (checkin_day IS NOT NULL) = (kind = 'checkin')
                        AND (kind = 'admin_adjustment' OR amount > 0))
                )) OR (invite_id IS NOT NULL AND checkin_day IS NULL AND topic_id IS NULL AND post_id IS NULL
                    AND counterparty_id IS NULL AND revoked_at IS NULL
                    AND ((kind = 'invite_purchase' AND amount < 0)
                        OR (kind IN ('invite_reward', 'invite_registration') AND amount > 0)))
            )) OR (verification_id IS NOT NULL AND invite_id IS NULL AND checkin_day IS NULL
                AND topic_id IS NULL AND post_id IS NULL AND counterparty_id IS NULL AND revoked_at IS NULL
                AND kind = 'verification_fee' AND amount < 0)
        )) OR (tip_id IS NOT NULL AND verification_id IS NULL AND invite_id IS NULL AND checkin_day IS NULL
            AND topic_id IS NULL AND post_id IS NULL AND counterparty_id IS NULL AND revoked_at IS NULL
            AND ((kind = 'tip_sent' AND amount < 0) OR (kind = 'tip_received' AND amount > 0)))
    )) OR (enhancement_topic_id IS NOT NULL AND tip_id IS NULL AND verification_id IS NULL AND invite_id IS NULL
        AND checkin_day IS NULL AND topic_id IS NULL AND post_id IS NULL AND counterparty_id IS NULL AND revoked_at IS NULL
        AND ((kind IN ('enhance_bounty_fund','enhance_lottery_create','enhance_lottery_join','enhance_packet_fund') AND amount < 0)
            OR (kind IN ('enhance_bounty_award','enhance_packet_claim','enhance_refund','enhance_lottery_refund') AND amount > 0)))
    )
    ) OR (shop_operation_id IS NOT NULL AND amount < 0 AND kind = 'shop_purchase'
        AND enhancement_topic_id IS NULL AND tip_id IS NULL AND verification_id IS NULL AND invite_id IS NULL
        AND checkin_day IS NULL AND topic_id IS NULL AND post_id IS NULL AND counterparty_id IS NULL AND revoked_at IS NULL)
);
CREATE UNIQUE INDEX point_entries_shop_idx ON point_entries (shop_operation_id) WHERE shop_operation_id IS NOT NULL;
