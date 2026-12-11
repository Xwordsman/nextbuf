package messages

import (
	"context"
	"errors"
	"net/url"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	NotificationsPath       = "/notifications"
	Path                    = NotificationsPath + "/messages"
	BodyLimit               = 4000
	ReportLimit             = 500
	PageSize                = 25
	StartTrust              = 1
	privateHourlyMessages   = 60
	privateHourlyRecipients = 5
)

var (
	ErrUnavailable = errors.New("当前无法向这位会员发送私信。")
	ErrTrust       = errors.New("达到信任等级 TL1 后可以发起新会话。")
	ErrSilenced    = errors.New("你的账号当前无法发送私信。")
	ErrRateLimit   = errors.New("近 1 小时发送私信或联系的会员人数已达上限，请稍后再试。")
	ErrSubmission  = errors.New("表单已用于发送其他消息，请重新提交。")
)

type Peer struct {
	ID, ConversationID     int64
	Username, Name, Avatar string
	Blocked, CanSend       bool
	Archived, Muted        bool
	ReadThrough, LastID    int64
	Revision               int64
}

func (peer Peer) ComposePath() string {
	return Path + "/new?" + url.Values{"to": {peer.Username}}.Encode()
}

func (peer Peer) Path() string { return ConversationPath(peer.ConversationID) }

func ConversationPath(id int64) string { return Path + "/" + strconv.FormatInt(id, 10) }

func MessageLocation(conversationID, messageID int64) string {
	id := strconv.FormatInt(messageID, 10)
	return ConversationPath(conversationID) + "?at=" + id + "#message-" + id
}

type Conversation struct {
	ID, LastID                      int64
	Username, Name, Avatar, Preview string
	CreatedAt                       time.Time
	Unread, Muted                   bool
}

func (item Conversation) Path() string { return ConversationPath(item.ID) }

const UnreadCondition = `EXISTS (SELECT 1 FROM private_messages incoming
	WHERE incoming.recipient_id = mem.user_id AND incoming.conversation_id = mem.conversation_id
	AND incoming.id > mem.last_read_id AND incoming.hidden_at IS NULL AND incoming.deleted_at IS NULL)`

func Inbox(ctx context.Context, pool *pgxpool.Pool, actorID int64, archived bool, cursor int64, before bool) ([]Conversation, error) {
	query := `SELECT c.id, m.id, peer.username, peer.display_name, COALESCE(peer.avatar_key, ''),
		CASE WHEN m.deleted_at IS NOT NULL THEN '此消息已删除。' WHEN m.hidden_at IS NOT NULL THEN '此消息已被管理团队隐藏。'
		WHEN m.body = '' AND m.image_type IS NOT NULL THEN '[图片]' ELSE left(m.body, 120) END,
		m.created_at, ` + UnreadCondition + `, mem.muted FROM private_conversation_members mem
		JOIN private_conversations c ON c.id = mem.conversation_id
		JOIN users peer ON peer.id = CASE WHEN c.member_low = mem.user_id THEN c.member_high ELSE c.member_low END
		JOIN private_messages m ON m.id = c.last_message_id
		WHERE mem.user_id = $1 AND mem.archived = $2`
	if before {
		query += ` AND m.id > $3 ORDER BY m.id ASC`
	} else {
		query += ` AND ($3 = 0 OR m.id < $3) ORDER BY m.id DESC`
	}
	rows, err := pool.Query(ctx, query+` LIMIT $4`, actorID, archived, cursor, PageSize+1)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Conversation])
}

// Both the compose view and the send transaction use the same recipient check.
const recipientAllowsMessage = `peer.account_closed_at IS NULL AND (peer.suspended_until > now()) IS NOT TRUE
	AND (peer.private_message_audience = 'everyone' OR (peer.private_message_audience = 'following' AND EXISTS (
		SELECT 1 FROM user_follows WHERE follower_id = peer.id AND followed_id = $1)))
	AND NOT EXISTS (SELECT 1 FROM user_blocks WHERE (user_id, blocked_id) IN (($1, peer.id), (peer.id, $1)))`

const privatePeerColumns = `peer.id, COALESCE(c.id, 0), peer.username, peer.display_name, COALESCE(peer.avatar_key, ''),
	EXISTS(SELECT 1 FROM user_blocks WHERE user_id = $1 AND blocked_id = peer.id),
	(` + recipientAllowsMessage + `) AND (c.id IS NOT NULL OR peer.accept_new_private_conversations),
	COALESCE(mem.archived, false), COALESCE(mem.muted, false), COALESCE(mem.last_read_id, 0),
	COALESCE(c.last_message_id, 0), COALESCE(c.message_revision, 0)`

func FindPeer(ctx context.Context, pool *pgxpool.Pool, actorID, conversationID int64, username string) (Peer, error) {
	query := `SELECT ` + privatePeerColumns + ` FROM private_conversation_members mem
		JOIN private_conversations c ON c.id = mem.conversation_id
		JOIN users peer ON peer.id = CASE WHEN c.member_low = $1 THEN c.member_high ELSE c.member_low END
		WHERE mem.user_id = $1 AND c.id = $2 AND $1 IN (c.member_low, c.member_high)`
	var match any = conversationID
	if conversationID == 0 {
		query = `SELECT ` + privatePeerColumns + ` FROM users peer
			LEFT JOIN private_conversations c ON (c.member_low, c.member_high) = (least($1, peer.id), greatest($1, peer.id))
			LEFT JOIN private_conversation_members mem ON mem.conversation_id = c.id AND mem.user_id = $1
			WHERE peer.username = $2 AND peer.id <> $1 AND NOT peer.is_bot`
		match = username
	}
	var peer Peer
	err := pool.QueryRow(ctx, query, actorID, match).Scan(&peer.ID, &peer.ConversationID, &peer.Username, &peer.Name, &peer.Avatar,
		&peer.Blocked, &peer.CanSend, &peer.Archived, &peer.Muted, &peer.ReadThrough, &peer.LastID, &peer.Revision)
	return peer, err
}

func SearchPeers(ctx context.Context, pool *pgxpool.Pool, actorID int64, term string, canStart bool) ([]Peer, error) {
	rows, err := pool.Query(ctx, `SELECT peer.username, peer.display_name, COALESCE(peer.avatar_key, '')
		FROM users peer
		LEFT JOIN private_conversations c ON (c.member_low, c.member_high) = (least($1, peer.id), greatest($1, peer.id))
		WHERE peer.id <> $1 AND NOT peer.is_bot AND (`+recipientAllowsMessage+`)
		AND (c.id IS NOT NULL OR ($3 AND peer.accept_new_private_conversations))
		AND (strpos(lower(peer.display_name), lower($2)) > 0
			OR (ltrim($2, '@') <> '' AND strpos(peer.username, lower(ltrim($2, '@'))) > 0))
		ORDER BY (peer.username = lower(ltrim($2, '@'))) DESC, (lower(peer.display_name) = lower($2)) DESC,
			lower(peer.display_name), peer.id LIMIT 12`, actorID, term, canStart)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Peer, error) {
		var peer Peer
		err := row.Scan(&peer.Username, &peer.Name, &peer.Avatar)
		return peer, err
	})
}

type Message struct {
	ID                              int64
	Username, Name, Avatar, Body    string
	CreatedAt                       time.Time
	Hidden, Deleted, Mine, Reported bool
	ImageWidth, ImageHeight         int
	Quote                           Quote
}

func (item Message) ImagePath(conversationID int64) string {
	return ConversationPath(conversationID) + "/image/" + strconv.FormatInt(item.ID, 10)
}

type Quote struct {
	ID            int64
	Name, Preview string
}

const messageVisible = `m.hidden_at IS NULL AND m.deleted_at IS NULL`

const messageQuery = `SELECT m.id, u.username, u.display_name, COALESCE(u.avatar_key, ''),
		CASE WHEN ` + messageVisible + ` THEN m.body ELSE '' END, m.created_at,
		m.hidden_at IS NOT NULL, m.deleted_at IS NOT NULL, m.sender_id = $1,
		EXISTS(SELECT 1 FROM private_message_reports WHERE message_id = m.id AND reporter_id = $1),
		CASE WHEN ` + messageVisible + ` THEN COALESCE(m.image_width, 0) ELSE 0 END,
		CASE WHEN ` + messageVisible + ` THEN COALESCE(m.image_height, 0) ELSE 0 END,
		CASE WHEN ` + messageVisible + ` THEN COALESCE(q.id, 0) ELSE 0 END,
		CASE WHEN ` + messageVisible + ` AND q.hidden_at IS NULL AND q.deleted_at IS NULL THEN COALESCE(qu.display_name, '') ELSE '' END,
		CASE WHEN NOT (` + messageVisible + `) OR q.id IS NULL THEN ''
		WHEN q.hidden_at IS NOT NULL OR q.deleted_at IS NOT NULL THEN '原消息已无法查看。'
		WHEN q.body = '' THEN '[图片]' ELSE left(q.body, 120) END
		FROM private_messages m JOIN users u ON u.id = m.sender_id
		LEFT JOIN private_messages q ON q.conversation_id = m.conversation_id AND q.id = m.quoted_message_id
		LEFT JOIN users qu ON qu.id = q.sender_id
		WHERE m.conversation_id = $2 AND $1 IN (m.sender_id, m.recipient_id)`

func collectMessages(rows pgx.Rows, err error) ([]Message, error) {
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Message, error) {
		var item Message
		err := row.Scan(&item.ID, &item.Username, &item.Name, &item.Avatar, &item.Body, &item.CreatedAt,
			&item.Hidden, &item.Deleted, &item.Mine, &item.Reported, &item.ImageWidth, &item.ImageHeight,
			&item.Quote.ID, &item.Quote.Name, &item.Quote.Preview)
		return item, err
	})
}

func Page(ctx context.Context, pool *pgxpool.Pool, actorID, conversationID, cursor, at int64, before bool) ([]Message, error) {
	query := messageQuery
	switch {
	case at != 0:
		query += ` AND m.id <= $3 ORDER BY m.id DESC`
		cursor = at
	case before:
		query += ` AND m.id > $3 ORDER BY m.id ASC`
	default:
		query += ` AND ($3 = 0 OR m.id < $3) ORDER BY m.id DESC`
	}
	return collectMessages(pool.Query(ctx, query+` LIMIT $4`, actorID, conversationID, cursor, PageSize+1))
}

func MarkRead(ctx context.Context, pool *pgxpool.Pool, actorID, conversationID, through int64) error {
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE private_conversation_members SET last_read_id = $3
			WHERE user_id = $1 AND conversation_id = $2 AND last_read_id < $3`, actorID, conversationID, through); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE private_messages SET notification_read_at = now() WHERE recipient_id = $1
			AND conversation_id = $2 AND id <= $3 AND notification_read_at IS NULL`, actorID, conversationID, through)
		return err
	})
}

func Send(ctx context.Context, pool *pgxpool.Pool, senderID, recipientID, conversationID int64, input Draft) (int64, int64, error) {
	var messageID int64
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		low, high := min(senderID, recipientID), max(senderID, recipientID)
		// Order both user locks to serialize sends with either member's block and account settings.
		locked, err := tx.Exec(ctx, `SELECT id FROM users WHERE id IN ($1, $2) AND NOT is_bot ORDER BY id FOR NO KEY UPDATE`, low, high)
		if err != nil {
			return err
		}
		if locked.RowsAffected() != 2 {
			return pgx.ErrNoRows
		}
		var priorRecipient, priorConversation int64
		var sameContent bool
		err = tx.QueryRow(ctx, `SELECT id, conversation_id, recipient_id,
			body = $3 AND COALESCE(quoted_message_id, 0) = $4 AND image_data IS NOT DISTINCT FROM $5::bytea
			FROM private_messages WHERE sender_id = $1 AND submission_key = $2`,
			senderID, input.Submission, input.Body, input.QuoteID, input.Image.Data).Scan(&messageID, &priorConversation, &priorRecipient, &sameContent)
		if err == nil {
			if priorRecipient != recipientID || !sameContent || (conversationID != 0 && conversationID != priorConversation) {
				return ErrSubmission
			}
			conversationID = priorConversation
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		var existing int64
		err = tx.QueryRow(ctx, `SELECT id FROM private_conversations WHERE member_low = $1 AND member_high = $2`, low, high).Scan(&existing)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if conversationID != 0 && existing != conversationID {
			return pgx.ErrNoRows
		}
		if err := checkPrivateDelivery(ctx, tx, senderID, recipientID, existing == 0); err != nil {
			return err
		}
		if input.QuoteID != 0 {
			if _, err := FindQuote(ctx, tx, senderID, existing, input.QuoteID); err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return ErrQuote
				}
				return err
			}
		}
		conversationID = existing
		if existing == 0 {
			if err := tx.QueryRow(ctx, `INSERT INTO private_conversations (member_low, member_high) VALUES ($1, $2) RETURNING id`, low, high).Scan(&conversationID); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO private_conversation_members (user_id, conversation_id) VALUES ($1, $3), ($2, $3)`, low, high, conversationID); err != nil {
				return err
			}
		}
		if err := tx.QueryRow(ctx, `INSERT INTO private_messages (conversation_id, sender_id, recipient_id, body, submission_key,
			quoted_message_id, image_data, image_type, image_width, image_height, notification_suppressed)
			VALUES ($1, $2, $3, $4, $5, NULLIF($6, 0), $7, NULLIF($8, ''), NULLIF($9, 0), NULLIF($10, 0),
			(SELECT muted FROM private_conversation_members WHERE user_id = $3 AND conversation_id = $1)) RETURNING id`,
			conversationID, senderID, recipientID, input.Body, input.Submission, input.QuoteID,
			input.Image.Data, input.Image.Type, input.Image.Width, input.Image.Height).Scan(&messageID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE private_conversation_members SET archived = false WHERE conversation_id = $1 AND user_id IN ($2, $3) AND archived`, conversationID, low, high); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE private_conversations SET last_message_id = $2 WHERE id = $1`, conversationID, messageID)
		return err
	})
	return conversationID, messageID, err
}

func checkPrivateDelivery(ctx context.Context, tx pgx.Tx, senderID, recipientID int64, starting bool) error {
	var muted, unavailable, isAdmin, alreadyContacted bool
	var level, sent, contacted int
	err := tx.QueryRow(ctx, `SELECT sender.trust_level, sender.is_admin,
		COALESCE(sender.silenced_until > now() OR sender.suspended_until > now(), false),
		NOT ((`+recipientAllowsMessage+`) AND (NOT $3 OR peer.accept_new_private_conversations)),
		rate.sent, rate.contacted, rate.already_contacted
		FROM users sender CROSS JOIN users peer CROSS JOIN LATERAL (
			SELECT count(*) AS sent, count(DISTINCT recipient_id) AS contacted,
				COALESCE(bool_or(recipient_id = $2), false) AS already_contacted
			FROM private_messages WHERE sender_id = $1 AND created_at > now() - interval '1 hour'
		) rate WHERE sender.id = $1 AND peer.id = $2`, senderID, recipientID, starting).
		Scan(&level, &isAdmin, &muted, &unavailable, &sent, &contacted, &alreadyContacted)
	switch {
	case err != nil:
		return err
	case muted:
		return ErrSilenced
	case unavailable:
		return ErrUnavailable
	case starting && !isAdmin && level < StartTrust:
		return ErrTrust
	case sent >= privateHourlyMessages || contacted >= privateHourlyRecipients && !alreadyContacted:
		return ErrRateLimit
	default:
		return nil
	}
}
