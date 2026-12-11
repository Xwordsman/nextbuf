package usercard

import (
	"context"
	"errors"
	"regexp"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nextbuf/internal/forum/points"
)

const MaxGift = 1_000_000
const MaxGiftNote = 300

var (
	ErrGiftConflict   = errors.New("这份赠送已提交，请重新打开页面发起赠送。")
	ErrGiftFeeChanged = errors.New("手续费率已更新，请核对费用后重新确认。")
	giftKeyPattern    = regexp.MustCompile(`^[A-Z2-7]{26}$`)
)

type GiftRecipient struct {
	ID   int64
	Name string
}

type GiftRequest struct {
	Key, Note          string
	Amount, FeePercent int64
}

type giftReader interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func ValidGiftKey(key string) bool { return giftKeyPattern.MatchString(key) }

func FindGiftRecipient(ctx context.Context, db giftReader, username string, senderID int64) (GiftRecipient, error) {
	var recipient GiftRecipient
	err := db.QueryRow(ctx, `SELECT u.id, u.display_name FROM users u
		WHERE u.username = $1 AND u.id <> $2 AND NOT u.is_bot AND u.account_closed_at IS NULL
		AND (u.suspended_until > now()) IS NOT TRUE
		AND NOT EXISTS (SELECT 1 FROM user_blocks WHERE (user_id, blocked_id) IN ((u.id, $2), ($2, u.id)))`,
		username, senderID).Scan(&recipient.ID, &recipient.Name)
	return recipient, err
}

func LoadGiftSettings(ctx context.Context, tx pgx.Tx) (int64, bool, error) {
	var settings points.Settings
	var enabled bool
	err := tx.QueryRow(ctx, `SELECT site_open AND user_card_enabled, point_settings
		FROM site_settings WHERE singleton FOR SHARE`).Scan(&enabled, &settings)
	return settings.GiftFeePercent, enabled && settings.Enabled, err
}

// SendGift records the transfer for a pair already locked by the caller.
func SendGift(ctx context.Context, tx pgx.Tx, senderID, recipientID int64, input GiftRequest, feePercent int64) (int64, error) {
	var previousRecipient, previousAmount, previousFee int64
	var previousNote string
	err := tx.QueryRow(ctx, `SELECT COALESCE(recipient_id, 0), amount, fee, note FROM point_gifts WHERE sender_id = $1 AND request_key = $2`,
		senderID, input.Key).Scan(&previousRecipient, &previousAmount, &previousFee, &previousNote)
	if err == nil {
		if previousRecipient != recipientID || previousAmount != input.Amount || previousNote != input.Note {
			return 0, ErrGiftConflict
		}
		return previousFee, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return 0, err
	}
	if input.FeePercent != feePercent {
		return 0, ErrGiftFeeChanged
	}
	fee := input.Amount * feePercent / 100
	var id int64
	if err := tx.QueryRow(ctx, `INSERT INTO point_gifts (sender_id, recipient_id, amount, request_key, fee, note)
		VALUES ($1, $2, $3, $4, $5, $6) RETURNING id`, senderID, recipientID, input.Amount, input.Key, fee, input.Note).Scan(&id); err != nil {
		return 0, err
	}
	if err := points.TransferGift(ctx, tx, id, senderID, recipientID, input.Amount, fee); err != nil {
		return 0, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO forum_events (event_type, node_id, topic_id, post_id, actor_id, target_user_id)
		VALUES ('member_points_gifted', 0, 0, 0, $1, $2)`, senderID, recipientID)
	return fee, err
}

func GiftReceipt(ctx context.Context, pool *pgxpool.Pool, senderID int64, username, key string) (GiftRecipient, int64, int64, error) {
	var recipient GiftRecipient
	var amount, fee int64
	err := pool.QueryRow(ctx, `SELECT u.id, u.display_name, g.amount, g.fee FROM point_gifts g
		JOIN users u ON u.id = g.recipient_id WHERE g.sender_id = $1 AND u.username = $2 AND g.request_key = $3`,
		senderID, username, key).Scan(&recipient.ID, &recipient.Name, &amount, &fee)
	return recipient, amount, fee, err
}
