package onlineusers

import (
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nextbuf/internal/themes"
)

const (
	ID         = "online-users"
	PingPath   = "/online-users/activity"
	maxMinutes = 120
)

type Settings struct {
	Enabled     bool   `json:"enabled"`
	Minutes     int    `json:"minutes"`
	Limit       int    `json:"limit"`
	HideSidebar bool   `json:"hide_sidebar"`
	HideDot     bool   `json:"hide_dot"`
	DotColor    string `json:"dot_color"`
	DotPulse    bool   `json:"dot_pulse"`
}

var hexColor = regexp.MustCompile(`^#[0-9a-f]{6}$`)

func (s Settings) ShowDot() bool { return s.Enabled && !s.HideDot }
func (s Settings) Track() bool   { return s.Enabled && (!s.HideSidebar || !s.HideDot) }

type Form struct {
	Enabled                bool
	Sidebar, Dot, DotPulse bool
	DotColor               string
	Minutes, Limit         string
	Saved                  bool
	Error                  string
}

func SettingsForm(s Settings, saved bool) Form {
	return Form{Enabled: s.Enabled, Sidebar: !s.HideSidebar, Dot: !s.HideDot, DotColor: s.DotColor, DotPulse: s.DotPulse, Minutes: strconv.Itoa(s.Minutes), Limit: strconv.Itoa(s.Limit), Saved: saved}
}

func ReadSettings(values url.Values) (Settings, Form) {
	form := Form{Enabled: values.Has("enabled"), Sidebar: values.Has("sidebar"), Dot: values.Has("dot"), DotPulse: values.Has("dot_pulse"), DotColor: strings.ToLower(strings.TrimSpace(values.Get("dot_color"))), Minutes: values.Get("minutes"), Limit: values.Get("limit")}
	minutes, minuteErr := strconv.Atoi(form.Minutes)
	limit, limitErr := strconv.Atoi(form.Limit)
	switch {
	case minuteErr != nil || minutes < 3 || minutes > maxMinutes:
		form.Error = "在线时长须为 3 至 120 分钟。"
	case limitErr != nil || limit < 4 || limit > 36:
		form.Error = "名单人数上限须为 4 至 36 人。"
	case form.DotColor != "" && !hexColor.MatchString(form.DotColor):
		form.Error = "请输入六位颜色代码，例如 #32a866。"
	}
	return Settings{Enabled: form.Enabled, HideSidebar: !form.Sidebar, HideDot: !form.Dot, DotColor: form.DotColor, DotPulse: form.DotPulse, Minutes: minutes, Limit: limit}, form
}

func Save(ctx context.Context, pool *pgxpool.Pool, settings Settings) error {
	_, err := pool.Exec(ctx, `UPDATE site_settings SET online_users_settings = $1 WHERE singleton`, settings)
	return err
}

func Record(ctx context.Context, pool *pgxpool.Pool, userID int64) (bool, error) {
	var visible bool
	err := pool.QueryRow(ctx, `WITH eligible AS (
		SELECT u.id FROM users u JOIN site_settings s ON s.singleton
		WHERE u.id = $1 AND NOT u.is_bot AND u.show_online_status AND u.account_closed_at IS NULL
		AND (u.suspended_until > now()) IS NOT TRUE AND s.site_open
		FOR SHARE OF u), recorded AS (
		INSERT INTO online_members (user_id, seen_at) SELECT id, now() FROM eligible
		WHERE NOT EXISTS (SELECT 1 FROM online_members WHERE user_id = $1 AND seen_at > now() - interval '1 minute')
		ON CONFLICT (user_id) DO UPDATE SET seen_at = EXCLUDED.seen_at
		WHERE online_members.seen_at <= EXCLUDED.seen_at - interval '1 minute')
		SELECT EXISTS (SELECT 1 FROM eligible)`, userID).Scan(&visible)
	return visible, err
}

type Member struct {
	Username, Name, AvatarKey string
	Total                     int64
}

const onlineMemberFilter = `m.seen_at > now() - make_interval(mins => $1)
	AND u.show_online_status AND u.account_closed_at IS NULL AND NOT u.is_bot AND (u.suspended_until > now()) IS NOT TRUE
	AND EXISTS (SELECT 1 FROM auth_sessions a WHERE a.user_id = u.id AND a.expires_at > now())`

func Members(ctx context.Context, pool *pgxpool.Pool, settings Settings) ([]Member, error) {
	rows, err := pool.Query(ctx, `SELECT u.username, u.display_name, COALESCE(u.avatar_key, ''), count(*) OVER ()
		FROM online_members m JOIN users u ON u.id = m.user_id WHERE `+onlineMemberFilter+`
		ORDER BY m.seen_at DESC, m.user_id LIMIT $2`, settings.Minutes, settings.Limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Member])
}

func OnlineUsernames(ctx context.Context, pool *pgxpool.Pool, settings Settings, usernames []string) ([]string, error) {
	rows, err := pool.Query(ctx, `SELECT u.username FROM online_members m JOIN users u ON u.id = m.user_id
		WHERE `+onlineMemberFilter+` AND u.username = ANY($2)`, settings.Minutes, usernames)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

//go:embed templates/*.html
var Templates embed.FS

//go:embed static/online.css
var stylesheet []byte

//go:embed static/online.js
var script []byte

var (
	StylesheetURL = fmt.Sprintf("/assets/plugins/online-users-%x.css", sha256.Sum256(stylesheet))
	ScriptURL     = fmt.Sprintf("/assets/plugins/online-users-%x.js", sha256.Sum256(script))
)

func RegisterAssets(mux *http.ServeMux) {
	mux.HandleFunc("GET /assets/plugins/online-dot/{rgb}", func(w http.ResponseWriter, r *http.Request) {
		color := "#" + r.PathValue("rgb")
		if !hexColor.MatchString(color) {
			http.NotFound(w, r)
			return
		}
		themes.ServeImmutableAsset(w, r, "online-dot.css", "text/css; charset=utf-8", strings.NewReader(".member-avatar-online{--online-dot-color:"+color+"}"))
	})
	mux.HandleFunc("GET "+StylesheetURL, func(w http.ResponseWriter, r *http.Request) {
		themes.ServeImmutableAsset(w, r, "online-users.css", "text/css; charset=utf-8", bytes.NewReader(stylesheet))
	})
	mux.HandleFunc("GET "+ScriptURL, func(w http.ResponseWriter, r *http.Request) {
		themes.ServeImmutableAsset(w, r, "online-users.js", "text/javascript; charset=utf-8", bytes.NewReader(script))
	})
}

func (s Settings) DotStylesheet() string {
	if s.ShowDot() && hexColor.MatchString(s.DotColor) {
		return "/assets/plugins/online-dot/" + s.DotColor[1:]
	}
	return ""
}
