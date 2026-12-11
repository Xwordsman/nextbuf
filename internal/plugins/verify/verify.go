package verify

import (
	"context"
	"embed"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nextbuf/internal/forum/points"
)

const ID = "verify"
const Path = "/verify"
const ApplyPath = Path + "/apply"
const RecordsPath = Path + "/records"
const DirectoryPath = Path + "/directory"
const PageSize = 20

//go:embed templates/*.html
var Templates embed.FS

var (
	ErrCurrent = errors.New("已有待审核的申请或有效认证。")
	ErrChanged = errors.New("申请状态已更新，请刷新后重试。")
	ErrFee     = errors.New("申请费用已变更，请确认当前费用后重新提交。")
)

type Settings struct {
	Enabled          bool   `json:"enabled"`
	ApplicationsOpen bool   `json:"applications_open"`
	MinTrust         int    `json:"min_trust"`
	Fee              int64  `json:"fee"`
	PersonalName     string `json:"personal_name"`
	OrganizationName string `json:"organization_name"`
	OfficialName     string `json:"official_name"`
	ShowList         bool   `json:"show_list"`
	HideTopic        bool   `json:"hide_topic"`
	HideReply        bool   `json:"hide_reply"`
	HideCard         bool   `json:"hide_card"`
	HideAvatar       bool   `json:"hide_avatar"`
}

func (s Settings) ShowAvatar() bool { return s.Enabled && !s.HideAvatar }

func (s Settings) Badge(b Badge) Badge {
	switch b.Kind {
	case "personal":
		b.DisplayName = s.PersonalName
	case "organization":
		b.DisplayName = s.OrganizationName
	case "official":
		b.DisplayName = s.OfficialName
	}
	return b
}

func Save(ctx context.Context, pool *pgxpool.Pool, settings Settings) error {
	_, err := pool.Exec(ctx, `UPDATE site_settings SET verification_settings = $1 WHERE singleton`, settings)
	return err
}

func LoadForWrite(ctx context.Context, tx pgx.Tx) (Settings, bool, error) {
	var settings Settings
	var pointsEnabled bool
	err := tx.QueryRow(ctx, `SELECT verification_settings, (point_settings->>'enabled')::boolean
		FROM site_settings WHERE singleton AND site_open FOR SHARE`).Scan(&settings, &pointsEnabled)
	return settings, pointsEnabled, err
}

type Badge struct {
	Kind         string `json:"kind"`
	Title        string `json:"title"`
	Organization string `json:"organization"`
	DisplayName  string `json:"-"`
}

func (badge Badge) Label() string {
	if badge.DisplayName != "" {
		return badge.DisplayName
	}
	switch badge.Kind {
	case "personal":
		return "个人认证"
	case "organization":
		return "机构认证"
	case "official":
		return "官方认证"
	}
	return ""
}

type Application struct {
	Badge
	Materials string
	Evidence  Evidence
}

func (a Application) Valid(member bool) bool {
	limit := 60
	if member {
		limit = 30
	}
	return a.Badge.Valid(limit) && TextValid(a.Materials, 3000, true) && (!member || a.Materials != "" && a.Evidence.Valid(a.Kind))
}

func (b Badge) Valid(titleLimit int) bool {
	return (b.Kind == "personal" || b.Kind == "organization" || b.Kind == "official") &&
		TextValid(b.Title, titleLimit, false) && b.Title != "" && TextValid(b.Organization, 120, false) &&
		(b.Kind != "organization" || b.Organization != "")
}

func TextValid(value string, length int, multiline bool) bool {
	return utf8.ValidString(value) && utf8.RuneCountInString(value) <= length && !strings.ContainsFunc(value, func(c rune) bool {
		return unicode.IsControl(c) && !(multiline && (c == '\n' || c == '\r' || c == '\t'))
	})
}

type Record struct {
	ID                 int64
	Kind, Title        string
	Organization       string
	Status, ReviewNote string
	Fee                int64
	CreatedAt          time.Time
	Username           string
	Materials          string
	Total              int64
}

func (r Record) StatusLabel() string {
	switch r.Status {
	case "pending":
		return "待审核"
	case "approved":
		return "已通过"
	case "rejected":
		return "已驳回"
	case "withdrawn":
		return "已撤回"
	case "revoked":
		return "已撤销"
	}
	return ""
}

func (r Record) Badge() Badge {
	return Badge{Kind: r.Kind, Title: r.Title, Organization: r.Organization}
}

type PublicMember struct {
	Username, Name, AvatarKey string
	Badge                     Badge
	Total                     int64
}

func Directory(ctx context.Context, pool *pgxpool.Pool, page, size int64) ([]PublicMember, error) {
	rows, err := pool.Query(ctx, `SELECT u.username, u.display_name, COALESCE(u.avatar_key, ''), v.kind, v.title, v.organization, count(*) OVER ()
		FROM user_verifications v JOIN users u ON u.id = v.user_id
		WHERE v.status = 'approved' AND u.account_closed_at IS NULL AND NOT u.is_bot
		ORDER BY COALESCE(v.reviewed_at, v.created_at) DESC, v.id DESC LIMIT $1 OFFSET $2`, size, (page-1)*size)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var members []PublicMember
	for rows.Next() {
		var m PublicMember
		if err := rows.Scan(&m.Username, &m.Name, &m.AvatarKey, &m.Badge.Kind, &m.Badge.Title, &m.Badge.Organization, &m.Total); err != nil {
			return nil, err
		}
		members = append(members, m)
	}
	return members, rows.Err()
}

func List(ctx context.Context, pool *pgxpool.Pool, userID int64, status string, page int64) ([]Record, error) {
	rows, err := pool.Query(ctx, `SELECT v.id, v.kind, v.title, v.organization, v.status, v.review_note, v.fee,
		v.created_at, u.username, '', count(*) OVER () FROM user_verifications v JOIN users u ON u.id = v.user_id
		WHERE ($1::bigint = 0 OR v.user_id = $1) AND ($2 = '' OR v.status = $2)
		ORDER BY v.id DESC LIMIT $3 OFFSET $4`, userID, status, PageSize, (page-1)*PageSize)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Record])
}

func MemberStatus(ctx context.Context, pool *pgxpool.Pool, userID int64) (Record, error) {
	var record Record
	err := pool.QueryRow(ctx, `SELECT kind, title, organization, status, review_note FROM user_verifications
		WHERE user_id = $1 ORDER BY (status IN ('pending', 'approved')) DESC, id DESC LIMIT 1`, userID).
		Scan(&record.Kind, &record.Title, &record.Organization, &record.Status, &record.ReviewNote)
	if errors.Is(err, pgx.ErrNoRows) {
		err = nil
	}
	return record, err
}

func ReviewRecord(ctx context.Context, pool *pgxpool.Pool, id int64) (Record, error) {
	row, err := pool.Query(ctx, `SELECT v.id, v.kind, v.title, v.organization, v.status, v.review_note, v.fee,
		v.created_at, u.username, v.materials, 1::bigint FROM user_verifications v JOIN users u ON u.id = v.user_id WHERE v.id = $1`, id)
	if err != nil {
		return Record{}, err
	}
	return pgx.CollectOneRow(row, pgx.RowToStructByPos[Record])
}

// The caller holds the applicant's user row through commit.
func Create(ctx context.Context, tx pgx.Tx, userID, reviewerID, fee int64, input Application) error {
	var id int64
	err := tx.QueryRow(ctx, `INSERT INTO user_verifications (user_id, kind, title, organization, materials, fee, status, reviewed_by, reviewed_at)
		VALUES ($1, $2, $3, $4, $5, $6, CASE WHEN $7::bigint = 0 THEN 'pending' ELSE 'approved' END, NULLIF($7, 0),
		CASE WHEN $7 = 0 THEN NULL ELSE now() END)
		ON CONFLICT (user_id) WHERE status IN ('pending', 'approved') DO NOTHING RETURNING id`,
		userID, input.Kind, input.Title, input.Organization, input.Materials, fee, reviewerID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrCurrent
	}
	if err != nil {
		return err
	}
	if reviewerID != 0 {
		if err := notify(ctx, tx, id, userID, "granted"); err != nil {
			return err
		}
		return recordEvent(ctx, tx, "verification_granted", reviewerID, id)
	}
	if err := saveEvidence(ctx, tx, id, input.Evidence); err != nil {
		return err
	}
	if err := points.ChargeVerification(ctx, tx, userID, id, fee); err != nil {
		return err
	}
	return recordEvent(ctx, tx, "verification_applied", userID, id)
}

func Change(ctx context.Context, tx pgx.Tx, id, actorID int64, action, note string, badge Badge) error {
	var userID int64
	err := tx.QueryRow(ctx, `UPDATE user_verifications SET status = CASE $3 WHEN 'approve' THEN 'approved'
		WHEN 'reject' THEN 'rejected' WHEN 'withdraw' THEN 'withdrawn' WHEN 'revoke' THEN 'revoked' ELSE status END,
		reviewed_by = CASE WHEN $3 IN ('approve','reject') THEN $2 ELSE reviewed_by END,
		reviewed_at = CASE WHEN $3 IN ('approve','reject') THEN now() ELSE reviewed_at END,
		review_note = CASE WHEN $3 IN ('approve','reject','revoke') THEN $4 ELSE review_note END,
		revoked_by = CASE WHEN $3 = 'revoke' THEN $2 ELSE revoked_by END,
		revoked_at = CASE WHEN $3 = 'revoke' THEN now() ELSE revoked_at END,
		kind = CASE WHEN $3 = 'approve' THEN COALESCE(NULLIF($5, ''), kind) ELSE kind END,
		title = CASE WHEN $3 = 'approve' THEN COALESCE(NULLIF($6, ''), title) ELSE title END,
		organization = CASE WHEN $3 = 'approve' AND $5 <> '' THEN $7 ELSE organization END
		WHERE id = $1 AND (($3 IN ('approve','reject') AND status = 'pending')
		OR ($3 = 'withdraw' AND user_id = $2 AND status = 'pending') OR ($3 = 'revoke' AND status = 'approved')) RETURNING user_id`,
		id, actorID, action, note, badge.Kind, badge.Title, badge.Organization).Scan(&userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrChanged
	}
	if err != nil {
		return err
	}
	statuses := map[string]string{"approve": "approved", "reject": "rejected", "withdraw": "withdrawn", "revoke": "revoked"}
	status := statuses[action]
	if action != "withdraw" {
		if err := notify(ctx, tx, id, userID, status); err != nil {
			return err
		}
	}
	return recordEvent(ctx, tx, "verification_"+status, actorID, id)
}

func notify(ctx context.Context, tx pgx.Tx, id, userID int64, status string) error {
	_, err := tx.Exec(ctx, `INSERT INTO verification_notifications (verification_id, user_id, status) VALUES ($1, $2, $3)`, id, userID, status)
	return err
}

func recordEvent(ctx context.Context, tx pgx.Tx, event string, actorID, id int64) error {
	_, err := tx.Exec(ctx, `INSERT INTO forum_events (event_type, node_id, topic_id, post_id, actor_id, verification_id)
		VALUES ($1, 0, 0, 0, $2, $3)`, event, actorID, id)
	return err
}
