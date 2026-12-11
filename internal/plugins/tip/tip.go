package tip

import (
	"context"
	"embed"
	"errors"
	"regexp"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nextbuf/internal/forum/points"
	"nextbuf/internal/forum/topics"
	"nextbuf/internal/plugins/blackhouse"
)

const ID = "tip"
const ReceiptPath = "/tips"
const PageSize = 20

//go:embed templates/*.html
var Templates embed.FS

var (
	ErrChanged = errors.New("打赏配置已变更，请确认金额和抽成后重新提交。")
	ErrKey     = errors.New("此打赏凭据已使用，请重新打开打赏表单。")
	requestKey = regexp.MustCompile(`^[A-Z2-7]{26}$`)
)

type Settings struct {
	Enabled          bool     `json:"enabled"`
	Minimum          int64    `json:"minimum"`
	Maximum          int64    `json:"maximum"`
	Presets          []int64  `json:"presets"`
	FeePercent       int64    `json:"fee_percent"`
	DisableTopic     bool     `json:"disable_topic,omitempty"`
	DisableReply     bool     `json:"disable_reply,omitempty"`
	DisableAnonymous bool     `json:"disable_anonymous,omitempty"`
	QuickMessages    []string `json:"quick_messages,omitempty"`
}

func (s Settings) Allows(position int) bool {
	return s.Enabled && (position == 1 && !s.DisableTopic || position > 1 && !s.DisableReply)
}

func (s Settings) Valid() bool {
	if s.Minimum < 1 || s.Maximum < s.Minimum || s.Maximum > 1000000 || s.FeePercent < 0 || s.FeePercent > 99 || len(s.Presets) > 12 {
		return false
	}
	for i, amount := range s.Presets {
		if amount < s.Minimum || amount > s.Maximum || slices.Contains(s.Presets[:i], amount) {
			return false
		}
	}
	if len(s.QuickMessages) > 20 {
		return false
	}
	for _, message := range s.QuickMessages {
		if utf8.RuneCountInString(message) > 300 {
			return false
		}
	}
	return true
}

func (s Settings) Fee(amount int64) int64 { return amount * s.FeePercent / 100 }

func Save(ctx context.Context, pool *pgxpool.Pool, settings Settings) error {
	_, err := pool.Exec(ctx, `UPDATE site_settings SET tip_settings = $1 WHERE singleton`, settings)
	return err
}

func LoadForWrite(ctx context.Context, tx pgx.Tx) (Settings, bool, error) {
	var settings Settings
	var enabled bool
	err := tx.QueryRow(ctx, `SELECT tip_settings, COALESCE((point_settings->>'enabled')::boolean, false) AND site_open
		FROM site_settings WHERE singleton FOR SHARE`).Scan(&settings, &enabled)
	return settings, enabled, err
}

type Target struct {
	NodeID, TopicID, PostID, RecipientID int64
	Position                             int
	Title, Recipient                     string
}

const publicTarget = ` FROM posts p JOIN topics t ON t.id = p.topic_id JOIN nodes n ON n.id = t.node_id
	JOIN users u ON u.id = p.author_id WHERE ` + topics.PublicFilter + ` AND NOT p.is_hidden AND p.deleted_at IS NULL AND p.destroyed_at IS NULL`

func FindTarget(ctx context.Context, pool *pgxpool.Pool, topicID int64, position int) (Target, error) {
	var target Target
	err := pool.QueryRow(ctx, `SELECT n.id, t.id, p.id, u.id, p.position, t.title, u.display_name`+publicTarget+`
		AND t.id = $1 AND p.position = $2 AND NOT u.is_bot AND NOT `+blackhouse.RestrictedContent, topicID, position).
		Scan(&target.NodeID, &target.TopicID, &target.PostID, &target.RecipientID, &target.Position, &target.Title, &target.Recipient)
	return target, err
}

type Request struct {
	Key, Note  string
	Amount     int64
	FeePercent int64
	Anonymous  bool
}

func (r Request) ValidKey() bool { return requestKey.MatchString(r.Key) }

// The caller holds the topic lock and both user rows through commit.
func Send(ctx context.Context, tx pgx.Tx, target Target, senderID int64, input Request, settings Settings, enabled bool) error {
	var previous Request
	var previousPost, previousFee int64
	err := tx.QueryRow(ctx, `SELECT post_id, gross, fee, anonymous, note FROM post_tips WHERE sender_id = $1 AND request_key = $2`, senderID, input.Key).
		Scan(&previousPost, &previous.Amount, &previousFee, &previous.Anonymous, &previous.Note)
	if err == nil {
		if previousPost != target.PostID || previous.Amount != input.Amount || previous.Anonymous != input.Anonymous || previous.Note != input.Note ||
			previousFee != (Settings{FeePercent: input.FeePercent}).Fee(input.Amount) {
			return ErrKey
		}
		return nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if !enabled || !settings.Allows(target.Position) || settings.DisableAnonymous && input.Anonymous || input.FeePercent != settings.FeePercent || input.Amount < settings.Minimum || input.Amount > settings.Maximum {
		return ErrChanged
	}
	fee := settings.Fee(input.Amount)
	var id int64
	err = tx.QueryRow(ctx, `INSERT INTO post_tips (sender_id, recipient_id, topic_id, post_id, position, request_key, gross, fee, anonymous, note)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) RETURNING id`, senderID, target.RecipientID, target.TopicID, target.PostID, target.Position,
		input.Key, input.Amount, fee, input.Anonymous, input.Note).Scan(&id)
	if err != nil {
		return err
	}
	if err := points.TransferTip(ctx, tx, id, senderID, target.RecipientID, input.Amount, input.Amount-fee); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO forum_events (event_type, node_id, topic_id, post_id, actor_id, tip_id)
		VALUES ('post_tipped', $1, $2, $3, $4, $5)`, target.NodeID, target.TopicID, target.PostID, senderID, id)
	return err
}

type Record struct {
	ID, TopicID       int64
	Position          int
	Sender, Recipient string
	Gross, Fee        int64
	Anonymous, Public bool
	Note              string
	CreatedAt         time.Time
	Total             int64
}

func (r Record) Net() int64 { return r.Gross - r.Fee }

func ReceivedTotals(ctx context.Context, db interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, topicID int64, positions []int) (map[int]int64, error) {
	rows, err := db.Query(ctx, `SELECT p.position, sum(tip.gross - tip.fee)
		FROM posts p JOIN post_tips tip ON tip.post_id = p.id JOIN users u ON u.id = p.author_id
		WHERE p.topic_id = $1 AND p.position = ANY($2::integer[])
		AND NOT p.is_hidden AND p.deleted_at IS NULL AND p.destroyed_at IS NULL AND NOT `+blackhouse.RestrictedContent+`
		GROUP BY p.position`, topicID, positions)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	totals := make(map[int]int64)
	for rows.Next() {
		var position int
		var amount int64
		if err := rows.Scan(&position, &amount); err != nil {
			return nil, err
		}
		totals[position] = amount
	}
	return totals, rows.Err()
}

const recordSelect = `SELECT tip.id, tip.topic_id, tip.position,
	CASE WHEN NOT $1::boolean AND tip.anonymous THEN '' ELSE COALESCE(sender.username, '') END,
	COALESCE(recipient.username, ''), tip.gross, tip.fee, tip.anonymous,
	COALESCE(n.is_public AND NOT t.is_hidden AND t.deleted_at IS NULL AND NOT p.is_hidden AND p.deleted_at IS NULL AND p.destroyed_at IS NULL, false),
	tip.note, tip.created_at, count(*) OVER () FROM post_tips tip
	LEFT JOIN users sender ON sender.id = tip.sender_id LEFT JOIN users recipient ON recipient.id = tip.recipient_id
	LEFT JOIN posts p ON p.id = tip.post_id LEFT JOIN topics t ON t.id = p.topic_id LEFT JOIN nodes n ON n.id = t.node_id`

func Receipt(ctx context.Context, pool *pgxpool.Pool, id, userID int64) (Record, error) {
	rows, err := pool.Query(ctx, recordSelect+` WHERE tip.id = $2 AND tip.recipient_id = $3`, false, id, userID)
	if err != nil {
		return Record{}, err
	}
	return pgx.CollectOneRow(rows, pgx.RowToStructByPos[Record])
}

func History(ctx context.Context, pool *pgxpool.Pool, page int64) ([]Record, error) {
	rows, err := pool.Query(ctx, recordSelect+` ORDER BY tip.id DESC LIMIT $2 OFFSET $3`, true, PageSize, (page-1)*PageSize)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Record])
}
