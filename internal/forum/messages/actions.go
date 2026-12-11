package messages

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const ImageLimit = 5 << 20

var ErrQuote = errors.New("原消息已无法引用，请移除引用后重试。")

type Image struct {
	Data          []byte
	Type          string
	Width, Height int
}

type Draft struct {
	Body, Submission string
	QuoteID          int64
	Image            Image
}

const NotificationVisible = messageVisible + ` AND NOT m.notification_suppressed`

type quoteReader interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func FindQuote(ctx context.Context, db quoteReader, actorID, conversationID, messageID int64) (Quote, error) {
	var quote Quote
	err := db.QueryRow(ctx, `SELECT m.id, u.display_name, CASE WHEN m.body = '' THEN '[图片]' ELSE left(m.body, 120) END
		FROM private_messages m JOIN users u ON u.id = m.sender_id
		WHERE m.conversation_id = $2 AND m.id = $3 AND $1 IN (m.sender_id, m.recipient_id) AND `+messageVisible,
		actorID, conversationID, messageID).Scan(&quote.ID, &quote.Name, &quote.Preview)
	return quote, err
}

func GetImage(ctx context.Context, pool *pgxpool.Pool, actorID, conversationID, messageID int64) (Image, error) {
	var image Image
	err := pool.QueryRow(ctx, `SELECT m.image_type, m.image_data FROM private_messages m
		WHERE m.conversation_id = $2 AND m.id = $3 AND $1 IN (m.sender_id, m.recipient_id)
		AND m.image_type IS NOT NULL AND `+messageVisible, actorID, conversationID, messageID).Scan(&image.Type, &image.Data)
	return image, err
}

func SetMuted(ctx context.Context, pool *pgxpool.Pool, actorID, conversationID int64, muted bool) error {
	// Sends lock both users in ID order. Serializing with the recipient gives each message a definite notification setting.
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT id FROM users WHERE id = $1 FOR NO KEY UPDATE`, actorID); err != nil {
			return err
		}
		result, err := tx.Exec(ctx, `UPDATE private_conversation_members SET muted = $3 WHERE user_id = $1 AND conversation_id = $2`, actorID, conversationID, muted)
		if err == nil && result.RowsAffected() == 0 {
			return pgx.ErrNoRows
		}
		return err
	})
}

func MarkAllRead(ctx context.Context, pool *pgxpool.Pool, actorID int64) error {
	_, err := pool.Exec(ctx, `WITH positions AS MATERIALIZED (
		SELECT c.id, c.last_message_id FROM private_conversation_members mem
		JOIN private_conversations c ON c.id = mem.conversation_id WHERE mem.user_id = $1
	), read_members AS (
		UPDATE private_conversation_members mem SET last_read_id = p.last_message_id FROM positions p
		WHERE mem.user_id = $1 AND mem.conversation_id = p.id AND mem.last_read_id < p.last_message_id
	)
	UPDATE private_messages m SET notification_read_at = now() FROM positions p
	WHERE m.recipient_id = $1 AND m.conversation_id = p.id AND m.id <= p.last_message_id AND m.notification_read_at IS NULL`, actorID)
	return err
}

func advanceVisibility(ctx context.Context, tx pgx.Tx, conversationID int64) (int64, error) {
	var revision int64
	err := tx.QueryRow(ctx, `UPDATE private_conversations SET message_revision = message_revision + 1 WHERE id = $1 RETURNING message_revision`, conversationID).Scan(&revision)
	return revision, err
}

func Delete(ctx context.Context, pool *pgxpool.Pool, actorID, conversationID, messageID int64) error {
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		var deleted bool
		if err := tx.QueryRow(ctx, `SELECT deleted_at IS NOT NULL FROM private_messages
			WHERE id = $3 AND conversation_id = $2 AND sender_id = $1 FOR NO KEY UPDATE`, actorID, conversationID, messageID).Scan(&deleted); err != nil || deleted {
			return err
		}
		revision, err := advanceVisibility(ctx, tx, conversationID)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE private_messages SET deleted_at = now(), visibility_revision = $2 WHERE id = $1`, messageID, revision)
		return err
	})
}

// SetHidden runs in the moderation transaction after it locks the message.
func SetHidden(ctx context.Context, tx pgx.Tx, conversationID, messageID int64, hidden bool) error {
	revision, err := advanceVisibility(ctx, tx, conversationID)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE private_messages SET hidden_at = CASE WHEN $2 THEN now() END, visibility_revision = $3 WHERE id = $1`, messageID, hidden, revision)
	return err
}

func Changes(ctx context.Context, pool *pgxpool.Pool, actorID, conversationID, since, first, last int64) ([]Message, error) {
	return collectMessages(pool.Query(ctx, messageQuery+` AND m.id BETWEEN $4 AND $5
		AND (m.visibility_revision > $3 OR q.visibility_revision > $3) ORDER BY m.id LIMIT $6`,
		actorID, conversationID, since, first, last, PageSize*4+1))
}
