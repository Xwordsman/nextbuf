CREATE TEMP TABLE php_oauth_clients ON COMMIT DROP AS
SELECT p.* FROM php_legacy.source_rows src
CROSS JOIN LATERAL jsonb_to_record(src.payload::jsonb) AS p (
    client_id text, uid bigint, app_name text, app_desc text, redirect_uri text, client_secret text,
    scopes text, status integer, create_time bigint, update_time bigint, min_trust_level integer, reject_reason text
) WHERE src.table_name = 'bbs_oauth_client';

INSERT INTO oauth_clients (id, owner_id, name, redirect_uris, scopes, secret_hash, status, created_at, description,
    min_trust, reject_reason, updated_at, legacy_optional_pkce)
SELECT client_id, uid, app_name, ARRAY[redirect_uri], string_to_array(scopes, ' '), sha256(convert_to(client_secret, 'UTF8')),
    CASE status WHEN 0 THEN 'pending' WHEN 1 THEN 'active' WHEN 2 THEN 'rejected' WHEN 3 THEN 'disabled' END,
    to_timestamp(create_time), COALESCE(app_desc, ''), min_trust_level, COALESCE(reject_reason, ''), to_timestamp(NULLIF(update_time,0)), true
FROM php_oauth_clients;

CREATE TEMP TABLE php_oauth_grants ON COMMIT DROP AS
SELECT p.* FROM php_legacy.source_rows src
CROSS JOIN LATERAL jsonb_to_record(src.payload::jsonb) AS p (
    client_id text, uid bigint, scope text, status integer, create_time bigint, last_used_time bigint
) WHERE src.table_name = 'bbs_oauth_grant';

CREATE TEMP TABLE php_oauth_tokens ON COMMIT DROP AS
SELECT p.* FROM php_legacy.source_rows src
CROSS JOIN LATERAL jsonb_to_record(src.payload::jsonb) AS p (
    client_id text, uid bigint, scope text, status integer, expire_time bigint, access_token text
) WHERE src.table_name = 'bbs_oauth_token';

CREATE TEMP TABLE php_oauth_codes ON COMMIT DROP AS
SELECT p.* FROM php_legacy.source_rows src
CROSS JOIN LATERAL jsonb_to_record(src.payload::jsonb) AS p (
    client_id text, uid bigint, scope text, code text, is_used integer, expire_time bigint,
    nonce text, redirect_uri text, code_challenge text, code_challenge_method text
) WHERE src.table_name = 'bbs_oauth_code';

INSERT INTO oauth_subjects (client_id, user_id, subject, legacy_uid)
SELECT client_id, uid, 'nb_' || left(md5(client_id || '_' || uid || '_oauth'), 24), uid
FROM (SELECT client_id, uid FROM php_oauth_grants
      UNION SELECT client_id, uid FROM php_oauth_tokens
      UNION SELECT client_id, uid FROM php_oauth_codes) p
JOIN oauth_clients c ON c.id = p.client_id JOIN users u ON u.id = p.uid;

INSERT INTO oauth_grants (client_id, user_id, scope, created_at, last_used_at, revoked)
SELECT p.client_id, p.uid, p.scope, to_timestamp(p.create_time), to_timestamp(NULLIF(p.last_used_time,0)), p.status <> 1
FROM php_oauth_grants p;

INSERT INTO oauth_tokens (hash, client_id, user_id, issuer, scope, expires_at)
SELECT sha256(convert_to(p.access_token, 'UTF8')), p.client_id, p.uid, s.site_origin, p.scope, to_timestamp(p.expire_time)
FROM php_oauth_tokens p JOIN oauth_grants g ON g.client_id = p.client_id AND g.user_id = p.uid AND NOT g.revoked
CROSS JOIN site_settings s WHERE p.status = 1 AND p.expire_time > extract(epoch FROM statement_timestamp());

INSERT INTO oauth_codes (hash, client_id, user_id, issuer, redirect_uri, scope, nonce, challenge, expires_at)
SELECT sha256(convert_to(p.code, 'UTF8')), p.client_id, p.uid, s.site_origin, p.redirect_uri, p.scope,
    COALESCE(p.nonce,''), COALESCE(p.code_challenge,''), to_timestamp(p.expire_time)
FROM php_oauth_codes p CROSS JOIN site_settings s
WHERE p.is_used = 0 AND p.expire_time > extract(epoch FROM statement_timestamp())
    AND (COALESCE(p.code_challenge, '') = '' OR p.code_challenge_method = 'S256');

CREATE TEMP TABLE php_epay_merchants ON COMMIT DROP AS
SELECT p.* FROM php_legacy.source_rows src
CROSS JOIN LATERAL jsonb_to_record(src.payload::jsonb) AS p (
    merchant_id bigint, uid bigint, name text, url text, callback_url text, merchant_key text, rsa_public_key text,
    exchange_rate numeric, fee_rate numeric, status integer, create_time bigint, update_time bigint,
    description text, reject_reason text, currency text
) WHERE src.table_name = 'bbs_epay_merchant';

INSERT INTO epay_merchants (id, owner_id, name, website, notify_url, return_url, signing_key, rsa_public_key, rate,
    fee, status, created_at, description, reject_reason, currency, updated_at)
SELECT merchant_id, NULLIF(uid,0), name, url, COALESCE(callback_url,''), '', merchant_key, COALESCE(rsa_public_key,''),
    NULLIF(exchange_rate,-1) * 100, NULLIF(fee_rate,-1) * 100,
    CASE status WHEN 0 THEN 'pending' WHEN 1 THEN 'active' WHEN 2 THEN 'rejected' WHEN 3 THEN 'disabled' END,
    to_timestamp(create_time), COALESCE(description,''), COALESCE(reject_reason,''), currency, to_timestamp(NULLIF(update_time,0))
FROM php_epay_merchants;

CREATE TEMP TABLE php_epay_orders ON COMMIT DROP AS
SELECT p.* FROM php_legacy.source_rows src
CROSS JOIN LATERAL jsonb_to_record(src.payload::jsonb) AS p (
    trade_no text, merchant_id bigint, out_trade_no text, buyer_uid bigint, type text, name text, money numeric,
    coin_amount bigint, fee_amount bigint, net_amount bigint, notify_url text, return_url text, param text,
    create_time bigint, pay_time bigint, status integer, notify_status integer, notify_count integer, notify_response text
) WHERE src.table_name = 'bbs_epay_order';

DO $$ BEGIN
    IF EXISTS (SELECT FROM php_epay_orders WHERE status NOT IN (0,1,2) OR money * 100 <> trunc(money * 100)
        OR coin_amount - fee_amount <> net_amount OR (status = 1) <> (pay_time > 0)) THEN
        RAISE EXCEPTION 'A legacy merchant order has incompatible totals or payment state';
    END IF;
END $$;

INSERT INTO epay_orders (trade_no, merchant_id, out_trade_no, buyer_id, payment_type, name, cents, coins, fee,
    notify_url, return_url, param, created_at, paid_at, closed, callback_origin)
SELECT trade_no, merchant_id, out_trade_no, NULLIF(buyer_uid,0), type, name, money * 100, coin_amount, fee_amount,
    COALESCE(notify_url,''), COALESCE(return_url,''), COALESCE(param,''), to_timestamp(create_time),
    to_timestamp(NULLIF(pay_time,0)), status = 2, ''
FROM php_epay_orders ORDER BY create_time, trade_no;

-- Preserve attempts without sending a historical callback at import or startup.
INSERT INTO epay_notifications (order_id, attempts, next_attempt, delivered_at, error, legacy_response)
SELECT o.id, p.notify_count, 'infinity', CASE WHEN p.notify_status = 1 THEN o.paid_at END,
    CASE WHEN p.notify_status = 2 THEN '旧站回调失败' ELSE '' END, COALESCE(p.notify_response,'')
FROM php_epay_orders p JOIN epay_orders o USING (trade_no) WHERE p.notify_count > 0 OR p.notify_status <> 0;

SELECT setval(pg_get_serial_sequence('epay_merchants','id'), COALESCE((SELECT max(id) FROM epay_merchants), 0) + 1, false);

DO $$ BEGIN
    IF EXISTS (SELECT FROM php_legacy.source_rows WHERE table_name = 'bbs_ai_agent'
        AND COALESCE(payload::jsonb->>'preferred_nodes', '') NOT IN ('','[]')) THEN
        RAISE EXCEPTION 'Legacy virtual member node preferences must be mapped explicitly';
    END IF;
END $$;

INSERT INTO ai_agent_accounts (user_id, legacy_uid, persona, enabled)
SELECT p.uid, p.uid, COALESCE(p.persona_prompt,''), p.status = 1
FROM php_legacy.source_rows src CROSS JOIN LATERAL jsonb_to_record(src.payload::jsonb) p (uid bigint, persona_prompt text, status integer)
JOIN users u ON u.id = p.uid AND u.is_bot WHERE src.table_name = 'bbs_ai_agent';
