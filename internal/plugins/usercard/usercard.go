package usercard

import (
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"nextbuf/internal/forum/topics"
	"nextbuf/internal/themes"
)

const ID = "user-card"
const Path = "/user-card"

type Settings struct {
	HoverMS       int  `json:"hover_delay"`
	LeaveMS       int  `json:"leave_delay"`
	HideSignature bool `json:"hide_signature"`
	HideStats     bool `json:"hide_stats"`
	HideLevel     bool `json:"hide_level"`
	HideFollow    bool `json:"hide_follow"`
	HideMessage   bool `json:"hide_message"`
}

func (s *Settings) SetDefaults() {
	if s.HoverMS == 0 {
		s.HoverMS = 180
	}
	if s.LeaveMS == 0 {
		s.LeaveMS = 220
	}
}

func ReadSettings(form url.Values) (Settings, error) {
	hover, hoverErr := strconv.Atoi(form.Get("hover_delay"))
	leave, leaveErr := strconv.Atoi(form.Get("leave_delay"))
	settings := Settings{HoverMS: hover, LeaveMS: leave, HideSignature: !form.Has("show_bio"), HideStats: !form.Has("show_stats"),
		HideLevel: !form.Has("show_trust_level"), HideFollow: !form.Has("show_follow_btn"), HideMessage: !form.Has("show_message_btn")}
	if hoverErr != nil || leaveErr != nil || hover < 50 || hover > 2000 || leave < 50 || leave > 2000 {
		return settings, errors.New("悬停和离开延时须为 50 至 2000 毫秒。")
	}
	return settings, nil
}

func Save(ctx context.Context, pool *pgxpool.Pool, enabled bool, settings Settings) error {
	_, err := pool.Exec(ctx, `UPDATE site_settings SET user_card_enabled = $1, user_card_settings = $2 WHERE singleton`, enabled, settings)
	return err
}

type Details struct {
	Topics, Replies int64
	Signature       string
	LastActive      *time.Time
	Available       bool
}

func LoadDetails(ctx context.Context, pool *pgxpool.Pool, userID int64) (Details, error) {
	var details Details
	err := pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM topics t JOIN nodes n ON n.id = t.node_id WHERE t.author_id = $1 AND `+topics.PublicFilter+`),
		(SELECT count(*) FROM posts p JOIN topics t ON t.id = p.topic_id JOIN nodes n ON n.id = t.node_id
		 WHERE p.author_id = $1 AND p.position > 1 AND NOT p.is_hidden AND p.deleted_at IS NULL AND `+topics.PublicFilter+`),
		u.profile_signature,
		CASE WHEN u.show_online_status AND u.account_closed_at IS NULL AND NOT u.is_bot
			AND (u.suspended_until > now()) IS NOT TRUE THEN m.seen_at END,
		u.account_closed_at IS NULL AND NOT u.is_bot AND (u.suspended_until > now()) IS NOT TRUE
		FROM users u LEFT JOIN online_members m ON m.user_id = u.id WHERE u.id = $1`, userID).
		Scan(&details.Topics, &details.Replies, &details.Signature, &details.LastActive, &details.Available)
	return details, err
}

//go:embed templates/*.html
var Templates embed.FS

//go:embed static/card.css
var stylesheet []byte

//go:embed static/card.js
var script []byte

var (
	StylesheetURL = fmt.Sprintf("/assets/plugins/user-card-%x.css", sha256.Sum256(stylesheet))
	ScriptURL     = fmt.Sprintf("/assets/plugins/user-card-%x.js", sha256.Sum256(script))
)

func RegisterAssets(mux *http.ServeMux) {
	mux.HandleFunc("GET "+StylesheetURL, func(w http.ResponseWriter, r *http.Request) {
		themes.ServeImmutableAsset(w, r, "user-card.css", "text/css; charset=utf-8", bytes.NewReader(stylesheet))
	})
	mux.HandleFunc("GET "+ScriptURL, func(w http.ResponseWriter, r *http.Request) {
		themes.ServeImmutableAsset(w, r, "user-card.js", "text/javascript; charset=utf-8", bytes.NewReader(script))
	})
}
