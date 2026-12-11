CREATE TEMP TABLE php_shop_rows ON COMMIT DROP AS
SELECT table_name, payload::jsonb AS data FROM php_legacy.source_rows WHERE table_name LIKE 'bbs\_shop\_%';

-- The target contains only the starter catalog before the PHP catalog is loaded.
DO $$
BEGIN
    IF EXISTS (SELECT FROM shop_inventory) OR EXISTS (SELECT FROM shop_products WHERE code NOT IN (
        'color-blue', 'color-purple', 'frame-gold', 'uid-mark', 'checkin-double', 'highlight-1h', 'node-promotion-24h', 'global-promotion-1h'
    )) THEN
        RAISE EXCEPTION 'Target shop already has non-starter data';
    END IF;
END $$;

DELETE FROM shop_products;

INSERT INTO shop_products (code, name, description, kind, appearance, duration_hours, price, stock, sold, hold_limit, listed)
SELECT i.code, i.name, i.brief,
    CASE i.cate WHEN 'badge' THEN 'uid-mark' WHEN 'tool' THEN 'checkin'
        WHEN 'promote' THEN CASE WHEN i.code LIKE 'item_promote_board_%' THEN 'node' ELSE 'global' END ELSE i.cate END,
    CASE i.cate WHEN 'color' THEN substr(i.code, 7) WHEN 'frame' THEN substr(i.code, 7) WHEN 'highlight' THEN 'gold' ELSE '' END,
    CASE i.duration_type WHEN 'days' THEN i.duration_val * 24 WHEN 'hours' THEN i.duration_val ELSE 0 END,
    i.price, NULLIF(i.max_stock, -1), i.sold_count, CASE WHEN i.max_hold = 0 THEN 100 ELSE least(i.max_hold, 100) END, i.status = 1
FROM php_shop_rows src
CROSS JOIN LATERAL jsonb_to_record(src.data) AS i (
    id bigint, code text, name text, brief text, cate text, duration_type text,
    duration_val integer, price bigint, max_stock integer, sold_count integer, max_hold integer, status integer, sort_order integer
)
WHERE src.table_name = 'bbs_shop_item' ORDER BY i.sort_order, i.id;

INSERT INTO shop_products (code, name, description, kind, number_category, vanity_number, duration_hours, price, stock, sold, hold_limit, listed)
SELECT 'number-' || n.number, n.number::text, '', 'number',
    CASE n.tag WHEN '三位豹子' THEN 'triple' WHEN '四位豹子' THEN 'quadruple' WHEN '爱情靓号' THEN 'love'
        WHEN '顺子靓号' THEN 'sequence' WHEN '对称靓号' THEN 'symmetric' WHEN '名牌名校' THEN 'brands'
        WHEN '极客精神' THEN 'geek' WHEN '精选专区' THEN 'featured' WHEN '登峰造极' THEN 'prestige'
        WHEN '纪元年份' THEN 'year' WHEN '顺意发财' THEN 'fortune' END,
    n.number, 0, n.price, 1, CASE WHEN n.owner_uid > 0 THEN 1 ELSE 0 END, 1, n.status = 1
FROM php_shop_rows src
CROSS JOIN LATERAL jsonb_to_record(src.data) AS n (id bigint, number bigint, tag text, price bigint, owner_uid bigint, status integer)
WHERE src.table_name = 'bbs_shop_vanity_uid' ORDER BY n.id;

CREATE TEMP TABLE php_shop_checkin_stock ON COMMIT DROP AS
SELECT s.uid, s.item_code, s.count, s.updated_at
FROM php_shop_rows src
CROSS JOIN LATERAL jsonb_to_record(src.data) AS s (uid bigint, item_code text, count integer, updated_at bigint)
WHERE src.table_name = 'bbs_shop_user_item' AND s.item_code = 'item_checkin_crit';

-- The old logs in this snapshot record one check-in card per purchase. The inventory
-- row only retains a quantity and the most recent use time. Keep the newest cards live.
CREATE TEMP TABLE php_shop_purchases ON COMMIT DROP AS
SELECT l.*, p.id AS product_id, p.name, p.kind, p.appearance, p.duration_hours, s.updated_at,
    row_number() OVER (PARTITION BY l.uid, p.id ORDER BY l.created_at DESC, l.id DESC) > s.count AS consumed,
    nextval(pg_get_serial_sequence('shop_inventory', 'id')) AS inventory_id
FROM php_shop_rows src
CROSS JOIN LATERAL jsonb_to_record(src.data) AS l (
    id bigint, uid bigint, username text, trade_type text, cate text, title text, amount bigint, created_at bigint
)
JOIN shop_products p ON p.name = l.title AND p.kind = 'checkin'
JOIN php_shop_checkin_stock s ON s.uid = l.uid AND s.item_code = p.code
WHERE src.table_name = 'bbs_shop_log' AND l.trade_type = 'buy' AND l.cate = 'tool';

INSERT INTO shop_inventory (id, user_id, product_id, name, kind, appearance, duration_hours, purchased_at, consumed_at)
OVERRIDING SYSTEM VALUE
SELECT inventory_id, uid, product_id, name, kind, appearance, duration_hours, to_timestamp(created_at),
    CASE WHEN consumed THEN to_timestamp(updated_at) END
FROM php_shop_purchases;

INSERT INTO shop_operations (user_id, username, action, inventory_id, price, created_at)
SELECT uid, username, 'purchase', inventory_id, amount, to_timestamp(created_at) FROM php_shop_purchases ORDER BY id;

UPDATE site_settings SET shop_settings = jsonb_set(shop_settings, '{checkin_multiplier}', settings->'crit_multiplier')
FROM php_legacy.plugin_settings_archive WHERE filename = 'plugin_shop.inc.php' AND settings ? 'crit_multiplier' AND singleton;

DO $$
BEGIN
    IF (SELECT count(*) FROM shop_products) <> (SELECT count(*) FROM php_shop_rows WHERE table_name IN ('bbs_shop_item', 'bbs_shop_vanity_uid'))
       OR (SELECT count(*) FROM shop_operations) <> (SELECT count(*) FROM php_shop_rows WHERE table_name = 'bbs_shop_log')
       OR (SELECT count(*) FROM php_shop_checkin_stock) <> (SELECT count(*) FROM php_shop_rows WHERE table_name = 'bbs_shop_user_item')
       OR EXISTS (SELECT FROM php_shop_rows WHERE (table_name = 'bbs_shop_vanity_uid' AND (data->>'owner_uid')::bigint > 0)
           OR table_name = 'bbs_shop_promotion')
       OR EXISTS (SELECT FROM php_shop_rows s WHERE table_name = 'bbs_shop_user_profile' AND (
            data->>'frame_code' <> '' OR data->>'color_code' <> '' OR data->>'has_gold_uid' <> '0' OR data->>'vanity_uid' <> '0'
            OR (data->>'checkin_crit_count')::integer <> (SELECT count(*) FROM shop_inventory i
                WHERE i.user_id = (s.data->>'uid')::bigint AND i.kind = 'checkin' AND i.consumed_at IS NULL)))
       OR EXISTS (SELECT FROM php_shop_checkin_stock s WHERE s.count <> (SELECT count(*) FROM shop_inventory i
           JOIN shop_products p ON p.id = i.product_id WHERE i.user_id = s.uid AND p.code = s.item_code AND i.consumed_at IS NULL)) THEN
        RAISE EXCEPTION 'Legacy shop records failed reconciliation';
    END IF;
END $$;
