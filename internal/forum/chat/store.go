package chat

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nextbuf/internal/forum/messages"
)

const hourlyMessages = 60

var (
	ErrSilenced  = errors.New("你的账号当前无法在频道发言。")
	ErrRateLimit = errors.New("近 1 小时发送的频道消息已达上限，请稍后再试。")
)

type Message struct {
	ID                              int64
	Username, Name, AvatarKey, Body string
	CreatedAt                       time.Time
	Mine, Deleted                   bool
	ImageWidth, ImageHeight         int
	Quote                           messages.Quote
}

type Summary struct {
	ReadThrough, FirstUnread, LastID, Revision int64
	Unread                                     int
	Muted                                      bool
	LastName, Preview                          string
	LastAt                                     *time.Time
}

type HistoryRequest struct {
	Older, Newer, At, Since, First, Through int64
	Checking                                bool
}

type History struct {
	Summary
	Messages, Changes []Message
	Older             int64
	Latest, Reload    bool
}

type queryer interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func Status(ctx context.Context, db queryer, actorID int64) (Summary, error) {
	var result Summary
	err := db.QueryRow(ctx, `SELECT COALESCE(member.last_read_id, 0), COALESCE(member.muted, false),
		state.revision, COALESCE(tip.id, 0), unread.total, unread.first_id,
		COALESCE(author.display_name, ''), COALESCE(preview.body, ''), preview.created_at
		FROM community_chat state LEFT JOIN community_chat_members member ON member.user_id = $1
		LEFT JOIN LATERAL (SELECT id FROM community_chat_messages ORDER BY id DESC LIMIT 1) tip ON true
		LEFT JOIN LATERAL (SELECT sender_id, created_at, CASE WHEN body = '' THEN '[图片]' ELSE left(body, 120) END AS body
			FROM community_chat_messages WHERE deleted_at IS NULL ORDER BY id DESC LIMIT 1) preview ON true
		LEFT JOIN users author ON author.id = preview.sender_id
		CROSS JOIN LATERAL (SELECT count(*) AS total, COALESCE(min(id), 0) AS first_id FROM (
			SELECT id FROM community_chat_messages WHERE id > COALESCE(member.last_read_id, 0)
			AND sender_id IS DISTINCT FROM $1 AND deleted_at IS NULL ORDER BY id LIMIT 100
		) pending) unread`, actorID).
		Scan(&result.ReadThrough, &result.Muted, &result.Revision, &result.LastID, &result.Unread, &result.FirstUnread,
			&result.LastName, &result.Preview, &result.LastAt)
	return result, err
}

const messageQuery = `SELECT m.id, COALESCE(author.username, ''), COALESCE(author.display_name, '已注销会员'),
	COALESCE(author.avatar_key, ''), CASE WHEN m.deleted_at IS NULL THEN m.body ELSE '' END,
	m.created_at, (m.sender_id = $1) IS TRUE, m.deleted_at IS NOT NULL,
	CASE WHEN m.deleted_at IS NULL THEN COALESCE(m.image_width, 0) ELSE 0 END,
	CASE WHEN m.deleted_at IS NULL THEN COALESCE(m.image_height, 0) ELSE 0 END,
	CASE WHEN m.deleted_at IS NULL THEN COALESCE(q.id, 0) ELSE 0 END,
	CASE WHEN m.deleted_at IS NOT NULL OR q.id IS NULL OR q.deleted_at IS NOT NULL THEN '' ELSE COALESCE(quoted_author.display_name, '已注销会员') END,
	CASE WHEN m.deleted_at IS NOT NULL OR q.id IS NULL THEN '' WHEN q.deleted_at IS NOT NULL THEN '原消息已无法查看。'
		WHEN q.body = '' THEN '[图片]' ELSE left(q.body, 120) END
	FROM community_chat_messages m LEFT JOIN users author ON author.id = m.sender_id
	LEFT JOIN community_chat_messages q ON q.id = m.quoted_message_id LEFT JOIN users quoted_author ON quoted_author.id = q.sender_id`

func collectMessages(rows pgx.Rows, err error) ([]Message, error) {
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Message, error) {
		var item Message
		err := row.Scan(&item.ID, &item.Username, &item.Name, &item.AvatarKey, &item.Body, &item.CreatedAt,
			&item.Mine, &item.Deleted, &item.ImageWidth, &item.ImageHeight, &item.Quote.ID, &item.Quote.Name, &item.Quote.Preview)
		return item, err
	})
}

func ReadHistory(ctx context.Context, pool *pgxpool.Pool, actorID int64, page HistoryRequest) (History, error) {
	var result History
	err := pgx.BeginTxFunc(ctx, pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		var err error
		result.Summary, err = Status(ctx, tx, actorID)
		if err != nil {
			return err
		}
		if page.Checking && page.Since < result.Revision {
			const maxChanges = messages.PageSize * 4
			result.Changes, err = collectMessages(tx.Query(ctx, messageQuery+` WHERE m.id BETWEEN $2 AND $3
				AND (m.visibility_revision > $4 OR q.visibility_revision > $4) ORDER BY m.id LIMIT $5`,
				actorID, page.First, page.Through, page.Since, maxChanges+1))
			if err != nil {
				return err
			}
			if len(result.Changes) > maxChanges {
				result.Changes, result.Reload = nil, true
			}
		}
		if result.Reload || page.Checking && page.Newer == 0 {
			return nil
		}
		var clause string
		var args []any
		switch {
		case page.Newer != 0:
			clause, args = ` WHERE m.id > $3 ORDER BY m.id LIMIT $2`, []any{page.Newer}
		case page.Older != 0:
			clause, args = ` WHERE m.id < $3 ORDER BY m.id DESC LIMIT $2`, []any{page.Older}
		case page.At != 0:
			clause, args = ` WHERE m.id <= $3 ORDER BY m.id DESC LIMIT $2`, []any{page.At}
		default:
			clause = ` ORDER BY m.id DESC LIMIT $2`
		}
		items, err := collectMessages(tx.Query(ctx, messageQuery+clause, append([]any{actorID, messages.PageSize + 1}, args...)...))
		if err != nil {
			return err
		}
		if page.At != 0 && (len(items) == 0 || items[0].ID != page.At || items[0].Deleted) {
			return pgx.ErrNoRows
		}
		hasMore := len(items) > messages.PageSize
		if hasMore {
			items = items[:messages.PageSize]
		}
		if page.Newer == 0 {
			slices.Reverse(items)
			if hasMore {
				result.Older = items[0].ID
			}
		}
		result.Latest = page.Newer != 0 && !hasMore || page.Older == 0 && page.Newer == 0 && (page.At == 0 || page.At == result.LastID)
		result.Messages = items
		return nil
	})
	return result, err
}

func Send(ctx context.Context, pool *pgxpool.Pool, actorID int64, input messages.Draft) (int64, error) {
	var id int64
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		var allowed bool
		err := tx.QueryRow(ctx, `SELECT NOT is_bot AND account_closed_at IS NULL
			AND (silenced_until > now()) IS NOT TRUE AND (suspended_until > now()) IS NOT TRUE
			FROM users WHERE id = $1 FOR NO KEY UPDATE`, actorID).Scan(&allowed)
		if err != nil {
			return err
		}
		if !allowed {
			return ErrSilenced
		}
		var sameContent bool
		err = tx.QueryRow(ctx, `SELECT id, body = $3 AND COALESCE(quoted_message_id, 0) = $4 AND image_data IS NOT DISTINCT FROM $5::bytea
			FROM community_chat_messages WHERE sender_id = $1 AND submission_key = $2`,
			actorID, input.Submission, input.Body, input.QuoteID, input.Image.Data).Scan(&id, &sameContent)
		if err == nil {
			if !sameContent {
				return messages.ErrSubmission
			}
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		var sent int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM community_chat_messages
			WHERE sender_id = $1 AND created_at > now() - interval '1 hour'`, actorID).Scan(&sent); err != nil {
			return err
		}
		if sent >= hourlyMessages {
			return ErrRateLimit
		}
		// Allocate message IDs under the channel lock so readers can advance a cursor in commit order.
		if _, err := tx.Exec(ctx, `SELECT singleton FROM community_chat FOR NO KEY UPDATE`); err != nil {
			return err
		}
		if input.QuoteID != 0 {
			var visible bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM community_chat_messages WHERE id = $1 AND deleted_at IS NULL)`, input.QuoteID).Scan(&visible); err != nil {
				return err
			}
			if !visible {
				return messages.ErrQuote
			}
		}
		return tx.QueryRow(ctx, `INSERT INTO community_chat_messages (sender_id, body, submission_key, quoted_message_id,
			image_data, image_type, image_width, image_height)
			VALUES ($1, $2, $3, NULLIF($4, 0), $5, NULLIF($6, ''), NULLIF($7, 0), NULLIF($8, 0)) RETURNING id`,
			actorID, input.Body, input.Submission, input.QuoteID, input.Image.Data, input.Image.Type, input.Image.Width, input.Image.Height).Scan(&id)
	})
	return id, err
}

func Delete(ctx context.Context, pool *pgxpool.Pool, actorID, id int64, admin bool) error {
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT singleton FROM community_chat FOR NO KEY UPDATE`); err != nil {
			return err
		}
		var deleted bool
		if err := tx.QueryRow(ctx, `SELECT deleted_at IS NOT NULL FROM community_chat_messages
			WHERE id = $1 AND (sender_id = $2 OR $3)`, id, actorID, admin).Scan(&deleted); err != nil || deleted {
			return err
		}
		_, err := tx.Exec(ctx, `WITH state AS (UPDATE community_chat SET revision = revision + 1 RETURNING revision)
			UPDATE community_chat_messages SET deleted_at = now(), visibility_revision = state.revision FROM state WHERE id = $1`, id)
		return err
	})
}

func GetImage(ctx context.Context, pool *pgxpool.Pool, id int64) (messages.Image, error) {
	var image messages.Image
	err := pool.QueryRow(ctx, `SELECT image_type, image_data FROM community_chat_messages
		WHERE id = $1 AND deleted_at IS NULL AND image_type IS NOT NULL`, id).Scan(&image.Type, &image.Data)
	return image, err
}

func MarkRead(ctx context.Context, pool *pgxpool.Pool, actorID, through int64) error {
	_, err := pool.Exec(ctx, `INSERT INTO community_chat_members (user_id, last_read_id)
		SELECT $1, id FROM community_chat_messages WHERE id = $2 ON CONFLICT (user_id) DO UPDATE
		SET last_read_id = EXCLUDED.last_read_id WHERE community_chat_members.last_read_id < EXCLUDED.last_read_id`, actorID, through)
	return err
}

func SetMuted(ctx context.Context, pool *pgxpool.Pool, actorID int64, muted bool) error {
	_, err := pool.Exec(ctx, `INSERT INTO community_chat_members (user_id, muted) VALUES ($1, $2)
		ON CONFLICT (user_id) DO UPDATE SET muted = EXCLUDED.muted WHERE community_chat_members.muted <> EXCLUDED.muted`, actorID, muted)
	return err
}
