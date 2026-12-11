package blackhouse

import (
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"fmt"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nextbuf/internal/themes"
)

const (
	ID         = "blackhouse"
	Path       = "/blackhouse"
	ManagePath = Path + "/manage/"
	PageSize   = 20
)

type Settings struct {
	Enabled     bool   `json:"enabled"`
	Public      bool   `json:"public"`
	HideNav     bool   `json:"hide_nav"`
	DefaultNote string `json:"default_note"`
}

func (s Settings) Visible(signedIn bool) bool {
	return s.Enabled && (s.Public || signedIn)
}

func Save(ctx context.Context, pool *pgxpool.Pool, settings Settings) error {
	_, err := pool.Exec(ctx, `UPDATE site_settings SET blackhouse_settings = $1 WHERE singleton`, settings)
	return err
}

type Record struct {
	Username, Kind, Note string
	Started, Ends        time.Time
	Status, RevokedNote  string
	Total                int64
}

func PermanentDeadline() time.Time { return time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC) }
func (r Record) Permanent() bool   { return r.Ends.Equal(PermanentDeadline()) }

func (r Record) Label() string {
	switch r.Kind {
	case "silence":
		return "禁言"
	case "login":
		return "限制登录"
	}
	return "禁止访问"
}

func ActiveRecords(ctx context.Context, pool *pgxpool.Pool, userID int64) ([]Record, error) {
	rows, err := pool.Query(ctx, `SELECT kind, public_note, created_at, ends_at FROM member_penalties
		WHERE user_id = $1 AND revoked_at IS NULL AND created_at <= now() AND ends_at > now()
		ORDER BY created_at DESC, id DESC`, userID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Record, error) {
		var record Record
		err := row.Scan(&record.Kind, &record.Note, &record.Started, &record.Ends)
		return record, err
	})
}

func Records(ctx context.Context, pool *pgxpool.Pool, username, kind string, page int64, history bool) ([]Record, error) {
	rows, err := pool.Query(ctx, `SELECT u.username, p.kind, p.public_note, p.created_at, p.ends_at,
		CASE WHEN p.revoked_at IS NOT NULL THEN '已解除' WHEN p.ends_at <= now() THEN '已到期' ELSE '生效中' END,
		p.revoked_note, count(*) OVER ()
		FROM member_penalties p JOIN users u ON u.id = p.user_id
		WHERE ($5 OR (p.revoked_at IS NULL AND p.created_at <= now() AND p.ends_at > now())) AND NOT u.is_bot
		AND ($1 = '' OR starts_with(u.username, $1)) AND ($2 = '' OR p.kind = $2)
		ORDER BY p.created_at DESC, p.id DESC LIMIT $3 OFFSET $4`, username, kind, PageSize, (page-1)*PageSize, history)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Record])
}

//go:embed templates/*.html
var Templates embed.FS

//go:embed static/blackhouse.css
var stylesheet []byte

//go:embed static/blackhouse.js
var script []byte

var (
	StylesheetURL = fmt.Sprintf("/assets/plugins/blackhouse-%x.css", sha256.Sum256(stylesheet))
	ScriptURL     = fmt.Sprintf("/assets/plugins/blackhouse-%x.js", sha256.Sum256(script))
)

func RegisterAssets(mux *http.ServeMux) {
	mux.HandleFunc("GET "+StylesheetURL, func(w http.ResponseWriter, r *http.Request) {
		themes.ServeImmutableAsset(w, r, "blackhouse.css", "text/css; charset=utf-8", bytes.NewReader(stylesheet))
	})
	mux.HandleFunc("GET "+ScriptURL, func(w http.ResponseWriter, r *http.Request) {
		themes.ServeImmutableAsset(w, r, "blackhouse.js", "text/javascript; charset=utf-8", bytes.NewReader(script))
	})
}
