package points

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
)

var ErrInsufficient = errors.New("积分余额不足，无法完成此操作。")

func LoadSettings(ctx context.Context, tx pgx.Tx) (Settings, error) {
	var settings Settings
	err := tx.QueryRow(ctx, `SELECT point_settings FROM site_settings WHERE singleton`).Scan(&settings)
	return settings, err
}

func LockUsers(ctx context.Context, tx pgx.Tx, userIDs ...int64) error {
	// Acquire user rows before trust checks, in the same order as moderation.
	_, err := tx.Exec(ctx, `SELECT id FROM users WHERE id = ANY($1::bigint[]) ORDER BY id FOR NO KEY UPDATE`, userIDs)
	return err
}

type pointEntry struct {
	user, other, topic, post int64
	kind                     string
	at                       time.Time
}

func (entry pointEntry) record(ctx context.Context, tx pgx.Tx, amount int64) error {
	_, err := tx.Exec(ctx, `INSERT INTO point_entries (user_id, counterparty_id, topic_id, post_id, kind, amount, created_at)
		VALUES ($1, NULLIF($2::bigint, 0), $3, $4, $5, $6, $7)`, entry.user, entry.other, entry.topic, entry.post, entry.kind, amount, entry.at)
	return err
}

func (entry pointEntry) charge(ctx context.Context, tx pgx.Tx, amount int64) error {
	if amount == 0 {
		return nil
	}
	updated, err := tx.Exec(ctx, `UPDATE users SET copper_balance = copper_balance - $2 WHERE id = $1 AND copper_balance >= $2`, entry.user, amount)
	if err != nil {
		return err
	}
	if updated.RowsAffected() == 0 {
		return ErrInsufficient
	}
	return entry.record(ctx, tx, -amount)
}

func (entry pointEntry) award(ctx context.Context, tx pgx.Tx, settings Settings, amount, countLimit int64) error {
	if amount == 0 || settings.DailyTotal == 0 || entry.kind != "topic" && settings.TopicLimit == 0 || entry.other != 0 && settings.PairLimit == 0 {
		return nil
	}
	day := entry.at.UTC().Truncate(24 * time.Hour)
	nextDay := day.Add(24 * time.Hour)
	var total, topicTotal, count int64
	// Include revoked rewards in the budget so hiding content cannot refill it.
	err := tx.QueryRow(ctx, `SELECT COALESCE(sum(amount), 0)::bigint,
		COALESCE(sum(amount) FILTER (WHERE topic_id = $2 AND kind <> 'topic'), 0)::bigint,
		count(*) FILTER (WHERE kind = $3)
		FROM point_entries WHERE user_id = $1 AND amount > 0 AND created_at >= $4 AND created_at < $5
		AND kind IN ('topic', 'reply', 'topic_author', 'like')`,
		entry.user, entry.topic, entry.kind, day, nextDay).Scan(&total, &topicTotal, &count)
	if err != nil {
		return err
	}
	if countLimit >= 0 && count >= countLimit {
		return nil
	}
	amount = min(amount, settings.DailyTotal-total)
	if entry.kind != "topic" {
		amount = min(amount, settings.TopicLimit-topicTotal)
	}
	if entry.other != 0 && amount > 0 {
		var pairTotal int64
		err := tx.QueryRow(ctx, `SELECT COALESCE(sum(amount), 0)::bigint FROM point_entries
			WHERE amount > 0 AND counterparty_id IS NOT NULL AND created_at >= $3 AND created_at < $4
				AND LEAST(user_id, counterparty_id) = $1 AND GREATEST(user_id, counterparty_id) = $2`,
			min(entry.user, entry.other), max(entry.user, entry.other), day, nextDay).Scan(&pairTotal)
		if err != nil {
			return err
		}
		amount = min(amount, settings.PairLimit-pairTotal)
	}
	if amount <= 0 {
		return nil
	}
	if err := credit(ctx, tx, entry.user, amount); err != nil {
		return err
	}
	return entry.record(ctx, tx, amount)
}

func credit(ctx context.Context, tx pgx.Tx, userID, amount int64) error {
	_, err := tx.Exec(ctx, `UPDATE users SET copper_balance = copper_balance + GREATEST($2 - point_debt, 0),
		point_debt = GREATEST(point_debt - $2, 0) WHERE id = $1`, userID, amount)
	return err
}

func AwardCheckIn(ctx context.Context, tx pgx.Tx, userID, amount int64, day, at time.Time) error {
	if amount == 0 {
		return nil
	}
	if err := credit(ctx, tx, userID, amount); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO point_entries (user_id, kind, amount, checkin_day, created_at)
		VALUES ($1, 'checkin', $2, $3, $4)`, userID, amount, day, at)
	return err
}

func ChargeInvite(ctx context.Context, tx pgx.Tx, userID, inviteID, amount int64) error {
	if amount == 0 {
		return nil
	}
	if err := debit(ctx, tx, userID, amount); err != nil {
		return err
	}
	return recordInvite(ctx, tx, userID, inviteID, "invite_purchase", -amount)
}

func debit(ctx context.Context, tx pgx.Tx, userID, amount int64) error {
	updated, err := tx.Exec(ctx, `UPDATE users SET copper_balance = copper_balance - $2 WHERE id = $1 AND copper_balance >= $2`, userID, amount)
	if err != nil {
		return err
	}
	if updated.RowsAffected() == 0 {
		return ErrInsufficient
	}
	return nil
}

func ChargeShopPurchase(ctx context.Context, tx pgx.Tx, userID, operationID, amount int64) error {
	if amount == 0 {
		return nil
	}
	if err := debit(ctx, tx, userID, amount); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO point_entries (user_id, shop_operation_id, kind, amount, created_at)
		VALUES ($1, $2, 'shop_purchase', $3, statement_timestamp())`, userID, operationID, -amount)
	return err
}

func ChargeAdPurchase(ctx context.Context, tx pgx.Tx, userID, campaignID, amount int64) error {
	if amount == 0 {
		return nil
	}
	if err := debit(ctx, tx, userID, amount); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO point_entries (user_id, ad_campaign_id, kind, amount, created_at)
  VALUES ($1, $2, 'ad_purchase', $3, statement_timestamp())`, userID, campaignID, -amount)
	return err
}

func RefundAdPurchase(ctx context.Context, tx pgx.Tx, userID, campaignID int64) error {
	var amount int64
	err := tx.QueryRow(ctx, `INSERT INTO point_entries (user_id, ad_campaign_id, kind, amount, created_at)
		SELECT user_id, ad_campaign_id, 'ad_refund', -amount, statement_timestamp() FROM point_entries
		WHERE user_id=$1 AND ad_campaign_id=$2 AND kind='ad_purchase' RETURNING amount`, userID, campaignID).Scan(&amount)
	if err != nil {
		return err
	}
	return credit(ctx, tx, userID, amount)
}

func AwardInvite(ctx context.Context, tx pgx.Tx, userID, inviteID, amount int64, newcomer bool) error {
	if amount == 0 {
		return nil
	}
	if err := credit(ctx, tx, userID, amount); err != nil {
		return err
	}
	kind := "invite_reward"
	if newcomer {
		kind = "invite_registration"
	}
	return recordInvite(ctx, tx, userID, inviteID, kind, amount)
}

func recordInvite(ctx context.Context, tx pgx.Tx, userID, inviteID int64, kind string, amount int64) error {
	_, err := tx.Exec(ctx, `INSERT INTO point_entries (user_id, invite_id, kind, amount, created_at)
		VALUES ($1, $2, $3, $4, statement_timestamp())`, userID, inviteID, kind, amount)
	return err
}

func ChargeVerification(ctx context.Context, tx pgx.Tx, userID, verificationID, amount int64) error {
	if amount == 0 {
		return nil
	}
	updated, err := tx.Exec(ctx, `UPDATE users SET copper_balance = copper_balance - $2 WHERE id = $1 AND copper_balance >= $2`, userID, amount)
	if err != nil {
		return err
	}
	if updated.RowsAffected() == 0 {
		return ErrInsufficient
	}
	_, err = tx.Exec(ctx, `INSERT INTO point_entries (user_id, verification_id, kind, amount, created_at)
		VALUES ($1, $2, 'verification_fee', $3, statement_timestamp())`,
		userID, verificationID, -amount)
	return err
}

func TransferTip(ctx context.Context, tx pgx.Tx, tipID, sender, recipient, amount, net int64) error {
	if err := debit(ctx, tx, sender, amount); err != nil {
		return err
	}
	if err := credit(ctx, tx, recipient, net); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO point_entries (user_id, tip_id, kind, amount, created_at)
		VALUES ($1, $3, 'tip_sent', $4, statement_timestamp()), ($2, $3, 'tip_received', $5, statement_timestamp())`,
		sender, recipient, tipID, -amount, net)
	return err
}

func TransferGift(ctx context.Context, tx pgx.Tx, giftID, sender, recipient, amount, fee int64) error {
	total := amount + fee
	if err := debit(ctx, tx, sender, total); err != nil {
		return err
	}
	if err := credit(ctx, tx, recipient, amount); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO point_entries (user_id, gift_id, kind, amount, created_at)
		VALUES ($1, $3, 'gift_sent', $4, statement_timestamp()), ($2, $3, 'gift_received', $5, statement_timestamp())`,
		sender, recipient, giftID, -total, amount)
	return err
}

// SettleEnhancement records durable activity payments independently of post rewards.
func SettleEnhancement(ctx context.Context, tx pgx.Tx, topicID, userID int64, kind string, amount int64) error {
	if amount == 0 {
		return nil
	}
	if amount < 0 {
		updated, err := tx.Exec(ctx, `UPDATE users SET copper_balance = copper_balance + $2 WHERE id = $1 AND copper_balance >= -($2::bigint)`, userID, amount)
		if err != nil {
			return err
		}
		if updated.RowsAffected() == 0 {
			return ErrInsufficient
		}
	} else if err := credit(ctx, tx, userID, amount); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO point_entries (user_id, enhancement_topic_id, kind, amount, created_at)
		VALUES ($1, $2, $3, $4, statement_timestamp())`, userID, topicID, kind, amount)
	return err
}

func HasLotteryPurchase(ctx context.Context, tx pgx.Tx, topicID, userID int64, key string) (bool, error) {
	var exists bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM point_entries
		WHERE enhancement_topic_id=$1 AND user_id=$2 AND lottery_purchase_key=$3)`, topicID, userID, key).Scan(&exists)
	return exists, err
}

func ChargeLotteryPurchase(ctx context.Context, tx pgx.Tx, topicID, userID int64, key string, amount int64) error {
	if err := debit(ctx, tx, userID, amount); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO point_entries (user_id, enhancement_topic_id, lottery_purchase_key, kind, amount, created_at)
		VALUES ($1, $2, $3, 'enhance_lottery_join', $4, statement_timestamp())`, userID, topicID, key, -amount)
	return err
}

type Entry struct {
	Label     string
	Amount    int64
	CreatedAt time.Time
	RevokedAt *time.Time
	GiftFee   int64
	GiftNote  string
	Balance   *int64
	Note      string
}

func History(ctx context.Context, db interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, userID, limit, offset int64) ([]Entry, error) {
	rows, err := db.Query(ctx, `SELECT label, amount, created_at, revoked_at, gift_fee, gift_note, balance_after, note FROM (
		SELECT CASE kind WHEN 'topic' THEN '发布主题' WHEN 'reply' THEN '发表回复'
		WHEN 'topic_author' THEN '主题收到回复' WHEN 'like' THEN CASE WHEN e.amount < 0 THEN '点赞' ELSE '收到点赞' END
		WHEN 'checkin' THEN '每日签到' WHEN 'registration' THEN '注册赠送' WHEN 'admin_adjustment' THEN '管理员调整'
		WHEN 'invite_purchase' THEN '购买邀请码' WHEN 'invite_reward' THEN '邀请会员奖励' WHEN 'invite_registration' THEN '受邀注册奖励'
		WHEN 'verification_fee' THEN '身份认证申请' WHEN 'tip_sent' THEN '打赏支出' WHEN 'tip_received' THEN '收到打赏'
		WHEN 'gift_sent' THEN '赠送支出' WHEN 'gift_received' THEN '收到赠送'
		WHEN 'enhance_bounty_fund' THEN '悬赏预存' WHEN 'enhance_bounty_award' THEN '悬赏奖励'
		WHEN 'enhance_packet_fund' THEN '红包预存' WHEN 'enhance_packet_claim' THEN '领取红包'
		WHEN 'enhance_lottery_create' THEN '发起抽奖' WHEN 'enhance_lottery_join' THEN '抽奖报名'
		WHEN 'enhance_lottery_payout' THEN '抽奖票款结算'
		WHEN 'enhance_refund' THEN '活动退款' WHEN 'enhance_lottery_refund' THEN '抽奖报名退款'
		WHEN 'ad_purchase' THEN '广告投放' WHEN 'ad_refund' THEN '广告投放退款' WHEN 'shop_purchase' THEN '商城购买' WHEN 'epay_payment' THEN '开放支付支出' WHEN 'epay_income' THEN '开放支付入账' WHEN 'epay_fee' THEN '开放支付手续费入账' END AS label,
		e.amount, e.created_at, e.revoked_at, COALESCE(CASE WHEN kind = 'gift_sent' THEN g.fee END, 0) AS gift_fee,
		COALESCE(g.note, '') AS gift_note, NULL::bigint AS balance_after, ''::text AS note, e.id, false AS old
		FROM point_entries e LEFT JOIN point_gifts g ON g.id = e.gift_id WHERE e.user_id = $1
		UNION ALL
		SELECT CASE kind WHEN 'checkin_reward' THEN '每日签到' WHEN 'topic_reward' THEN '发布主题' WHEN 'reply_reward' THEN '发表回复'
		WHEN 'thank_reward' THEN '收到点赞' WHEN 'thank_cost' THEN '点赞' WHEN 'init' THEN '注册赠送'
		WHEN 'tip_send' THEN '打赏支出' WHEN 'tip_receive' THEN '收到打赏' WHEN 'admin_adjust' THEN '管理员调整'
		WHEN 'epay_pay' THEN '开放支付支出' WHEN 'epay_income' THEN '开放支付入账' ELSE '历史金币变动' END,
		amount, created_at, NULL, 0, '', balance_after, note, id, true
		FROM legacy_point_entries WHERE user_id = $1
	) entries ORDER BY created_at DESC, old, id DESC LIMIT $2 OFFSET $3`, userID, limit, offset)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Entry])
}

func ApplyPost(ctx context.Context, tx pgx.Tx, settings Settings, topicID, postID, actorID, ownerID int64, reply bool) error {
	if !settings.Enabled {
		return nil
	}
	entry := pointEntry{user: actorID, topic: topicID, post: postID, kind: "topic", at: time.Now()}
	rule := settings.Topic
	if reply {
		entry.kind = "reply"
		rule = settings.Reply
		if actorID != ownerID {
			entry.other = ownerID
		}
	}
	if err := entry.charge(ctx, tx, rule.Cost()); err != nil {
		return err
	}
	rewardAuthor := rule.Mode == "reward" && rule.Amount > 0 && rule.Daily > 0
	rewardOwner := entry.other != 0 && settings.OwnerAward > 0
	if settings.DailyTotal == 0 || !rewardAuthor && !rewardOwner {
		return nil
	}
	eligible, err := pointContentEligible(ctx, tx, postID, actorID, settings.MinLetters)
	if err != nil || !eligible {
		return err
	}
	if rewardAuthor {
		if err := entry.award(ctx, tx, settings, rule.Amount, rule.Daily); err != nil {
			return err
		}
	}
	if rewardOwner {
		entry.user, entry.other, entry.kind = ownerID, actorID, "topic_author"
		return entry.award(ctx, tx, settings, settings.OwnerAward, -1)
	}
	return nil
}

func ApplyLike(ctx context.Context, tx pgx.Tx, settings Settings, topicID, postID, actorID, authorID int64) error {
	result, err := tx.Exec(ctx, `INSERT INTO point_first_likes (post_id, user_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, postID, actorID)
	if err != nil || result.RowsAffected() == 0 || !settings.Enabled {
		return err
	}
	entry := pointEntry{user: actorID, other: authorID, topic: topicID, post: postID, kind: "like", at: time.Now()}
	if err := entry.charge(ctx, tx, settings.LikeCost); err != nil {
		return err
	}
	if settings.LikeAward == 0 || !settings.InteractionRewards() {
		return nil
	}
	eligible, err := pointContentEligible(ctx, tx, postID, authorID, settings.MinLetters)
	if err != nil || !eligible {
		return err
	}
	entry.user, entry.other = authorID, actorID
	return entry.award(ctx, tx, settings, settings.LikeAward, -1)
}

var nonRewardContent = regexp.MustCompile(`(?im)^\s*>[^\n]*|\[quote(?:=[^\]]*)?\][\s\S]*?\[/quote\]|\[[^\]\n]*\]\([^\n)]*\)|(?:https?://|www\.)[^\s<>]+|@[\pL\pN_]+`)

func rewardText(body string) (string, int64) {
	var text strings.Builder
	var letters int64
	for _, r := range nonRewardContent.ReplaceAllString(body, "") {
		if unicode.IsLetter(r) {
			text.WriteRune(unicode.ToLower(r))
			letters++
		}
	}
	return text.String(), letters
}

func pointContentEligible(ctx context.Context, tx pgx.Tx, postID, authorID, minLetters int64) (bool, error) {
	var body string
	var created time.Time
	if err := tx.QueryRow(ctx, `SELECT body, created_at FROM posts WHERE id = $1`, postID).Scan(&body, &created); err != nil {
		return false, err
	}
	text, letters := rewardText(body)
	if letters < minLetters {
		return false, nil
	}
	rows, err := tx.Query(ctx, `SELECT body FROM posts WHERE author_id = $1 AND created_at >= $2 AND created_at <= $3
		AND (created_at, id) < ($3, $4)`, authorID, created.Add(-24*time.Hour), created, postID)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		if err := rows.Scan(&body); err != nil {
			return false, err
		}
		if previous, _ := rewardText(body); previous == text {
			return false, nil
		}
	}
	return rows.Err() == nil, rows.Err()
}

// A zero post ID selects the whole topic when its first post is hidden.
func HideScope(postID int64, position int) int64 {
	if position == 1 {
		return 0
	}
	return postID
}

const pointRevokeScope = `topic_id = $1 AND ($2::bigint = 0 OR post_id = $2) AND amount > 0 AND revoked_at IS NULL`

func LockReversalUsers(ctx context.Context, tx pgx.Tx, topicID int64, position int, actorID int64) error {
	_, err := tx.Exec(ctx, `SELECT id FROM users WHERE id = $3 OR id IN (
		SELECT user_id FROM point_entries WHERE topic_id = $1 AND amount > 0 AND revoked_at IS NULL
		AND ($2 = 1 OR post_id = (SELECT id FROM posts WHERE topic_id = $1 AND position = $2))
	) ORDER BY id FOR NO KEY UPDATE`, topicID, position, actorID)
	return err
}

func RevokePost(ctx context.Context, tx pgx.Tx, topicID, postID int64) error {
	_, err := tx.Exec(ctx, `WITH revoked AS (
		UPDATE point_entries SET revoked_at = statement_timestamp() WHERE `+pointRevokeScope+`
		RETURNING user_id, amount
	), totals AS (SELECT user_id, sum(amount)::bigint AS amount FROM revoked GROUP BY user_id)
	UPDATE users u SET copper_balance = GREATEST(u.copper_balance - totals.amount, 0),
		point_debt = u.point_debt + GREATEST(totals.amount - u.copper_balance, 0)
	FROM totals WHERE u.id = totals.user_id`, topicID, postID)
	return err
}

// SettleEPay uses the locked buyer, merchant and treasury rows to record a single settlement.
func SettleEPay(ctx context.Context, tx pgx.Tx, order, buyer, merchant, gross, net, feeRecipient int64) error {
	if err := debit(ctx, tx, buyer, gross); err != nil {
		return err
	}
	if net > 0 {
		if err := credit(ctx, tx, merchant, net); err != nil {
			return err
		}
	}
	if feeRecipient != 0 && gross > net {
		if err := credit(ctx, tx, feeRecipient, gross-net); err != nil {
			return err
		}
	}
	_, err := tx.Exec(ctx, `INSERT INTO point_entries (user_id, counterparty_id, epay_order_id, kind, amount, created_at)
        SELECT $1::bigint,$2::bigint,$3::bigint,'epay_payment',-($4::bigint),statement_timestamp()
        UNION ALL SELECT $2,$1,$3,'epay_income',$5::bigint,statement_timestamp() WHERE $5::bigint > 0
        UNION ALL SELECT $6::bigint,$2,$3,'epay_fee',$4::bigint-$5::bigint,statement_timestamp() WHERE $6::bigint > 0 AND $4::bigint > $5::bigint`,
		buyer, merchant, order, gross, net, feeRecipient)
	return err
}
