package web

import (
	"context"
	"crypto/rand"
	"errors"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"nextbuf/internal/forum/pagination"
	"nextbuf/internal/forum/topics"
	"nextbuf/internal/plugins/blackhouse"
)

const adminBlackhousePath = adminPluginsPath + "/" + blackhouse.ID

var blackhouseUsername = regexp.MustCompile(`^[a-z0-9_]{0,32}$`)
var blackhouseRequestKey = regexp.MustCompile(`^[A-Z2-7]{26}$`)

func blackhouseManagePath(username string) string { return blackhouse.ManagePath + username }

type restrictionBadgeView struct {
	Kind        blackhouse.Restriction
	Tooltip, ID string
}

func restrictionBadge(kind blackhouse.Restriction, ends *time.Time, clock timeSettings, id string) restrictionBadgeView {
	return restrictionBadgeView{Kind: kind, Tooltip: kind.Tooltip(ends, clock.local(time.Now())), ID: id}
}

type blackhouseView struct {
	Username, Kind string
	RequestKey     string
	Records        []blackhouse.Record
	Error          string
}

type blackhouseManagementView struct {
	Username, Name, ProfileURL, Action, RequestKey          string
	Kind, Duration, Days, Deadline, Note, RevokeNote, Error string
	Active                                                  []blackhouse.Record
	Dialog                                                  bool
}

func (u sessionUser) canManageBlackhouse(site siteSettings) bool {
	return site.Open && site.Blackhouse.Enabled && u.IsAdmin && u.hasForumManagementEntry(site)
}

func (data view) CanManageBlackhouse() bool {
	return !data.AdminPage && data.User.canManageBlackhouse(data.Site)
}

// The caller holds the target user's row lock through commit.
func restrictedPostAuthor(ctx context.Context, tx pgx.Tx, id int64) (bool, error) {
	var restricted bool
	err := tx.QueryRow(ctx, `SELECT `+blackhouse.RestrictedContent+` FROM users u WHERE u.id = $1`, id).Scan(&restricted)
	return restricted, err
}

func (app *web) registerBlackhouseRoutes(mux *http.ServeMux) {
	for _, suffix := range []string{"", "/page/{page}"} {
		mux.HandleFunc("GET "+blackhouse.Path+suffix, app.blackhousePage)
		mux.HandleFunc("GET /site"+blackhouse.Path+suffix, func(w http.ResponseWriter, r *http.Request) {
			path := strings.TrimPrefix(r.URL.EscapedPath(), "/site")
			http.Redirect(w, r, linkAddress(path, r.URL.RawQuery), http.StatusMovedPermanently)
		})
	}
	manage := app.memberOnly(privateRoute(app.manageBlackhouse))
	mux.HandleFunc("GET "+blackhouse.ManagePath+"{username}", manage)
	mux.HandleFunc("POST "+blackhouse.ManagePath+"{username}", manage)
}

func (app *web) manageBlackhouse(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	site := currentSite(r)
	if !site.Blackhouse.Enabled {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	if !actor.canManageBlackhouse(site) {
		app.problem(w, r, http.StatusForbidden)
		return
	}
	username := r.PathValue("username")
	if !usernamePattern.MatchString(username) {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	form := blackhouseManagementView{
		Username: username, ProfileURL: site.Links.UserPath(username), Action: blackhouseManagePath(username),
		Kind: "silence", Duration: "days", Days: "1", RequestKey: rand.Text(), Dialog: r.URL.Query().Get("dialog") == "1",
	}
	status := http.StatusOK
	if r.Method == http.MethodPost {
		if !parseForm(w, r) {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
		action := r.PostForm.Get("action")
		if action != "apply" && action != "revoke" {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
		err := app.updateBlackhouse(r, actor, username, action == "revoke")
		if err == nil {
			if form.Dialog {
				w.Header().Set("Nextbuf-Penalty-Member", username)
				w.WriteHeader(http.StatusNoContent)
			} else {
				setActivitySuccess(w, r, form.ProfileURL, actor.ID, "blackhouse:"+action)
				seeOther(w, r, form.ProfileURL)
			}
			return
		}
		var invalid *blackhouseInputError
		if !errors.As(err, &invalid) {
			app.contentError(w, r, err)
			return
		}
		if action == "revoke" {
			form.RevokeNote = r.PostForm.Get("note")
		} else {
			form.Kind, form.Duration = r.PostForm.Get("kind"), r.PostForm.Get("duration")
			form.Days, form.Deadline, form.Note = r.PostForm.Get("days"), r.PostForm.Get("deadline"), r.PostForm.Get("note")
		}
		form.Error = invalid.Error()
		status = http.StatusUnprocessableEntity
	}
	var id int64
	err := app.store.pool.QueryRow(r.Context(), `SELECT id, display_name FROM users
		WHERE username = $1 AND id <> $2 AND NOT is_admin AND NOT is_bot AND account_closed_at IS NULL`, username, actor.ID).Scan(&id, &form.Name)
	if err == nil {
		form.Active, err = blackhouse.ActiveRecords(r.Context(), app.store.pool, id)
	}
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	data := view{Kind: "blackhouse-manage", Title: "小黑屋处罚", User: actor, Site: site, BlackhouseManagement: form}
	if form.Dialog {
		renderPage(w, r, status, "blackhouse-management-form", data)
		return
	}
	app.render(w, r, status, data)
}

func (app *web) adminBlackhouse(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	status := http.StatusOK
	data := view{Kind: "admin-blackhouse", Title: "小黑屋", User: actor, AdminPage: true,
		PluginSettingsSaved: r.URL.Query().Get("saved") == "1"}
	data.Blackhouse.RequestKey = rand.Text()
	if r.Method == http.MethodPost {
		if !parseForm(w, r) {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
		switch action := r.PostForm.Get("action"); action {
		case "apply", "revoke":
			err := app.updateBlackhouse(r, actor, "", action == "revoke")
			var invalid *blackhouseInputError
			switch {
			case errors.As(err, &invalid):
				data.Blackhouse.Error = invalid.Error()
			case errors.Is(err, pgx.ErrNoRows):
				data.Blackhouse.Error = "没有找到可操作的普通会员。"
			case err != nil:
				app.databaseError(w, r, err)
				return
			}
		case "", "settings":
			settings := blackhouse.Settings{Enabled: r.PostForm.Has("enabled"), Public: r.PostForm.Has("public"), HideNav: !r.PostForm.Has("nav"), DefaultNote: strings.TrimSpace(r.PostForm.Get("default_note"))}
			if !validPublishText(settings.DefaultNote, maxPenaltyPublicNote, false) {
				data.Blackhouse.Error = "默认说明限 200 字，请填写单行文本。"
			} else if err := blackhouse.Save(r.Context(), app.store.pool, settings); err != nil {
				app.databaseError(w, r, err)
				return
			}
		default:
			app.problem(w, r, http.StatusBadRequest)
			return
		}
		if data.Blackhouse.Error == "" {
			seeOther(w, r, adminBlackhousePath+"?saved=1")
			return
		}
		status = http.StatusUnprocessableEntity
	}
	app.renderBlackhouse(w, r, data, adminBlackhousePath, status)
}

type blackhouseInputError struct{ message string }

func (err *blackhouseInputError) Error() string { return err.message }

func (app *web) updateBlackhouse(r *http.Request, actor sessionUser, targetUsername string, revoke bool) error {
	form := r.PostForm
	identifier := targetUsername
	var uid int64
	if targetUsername == "" {
		identifier = strings.ToLower(strings.TrimSpace(form.Get("member")))
		uid, _ = strconv.ParseInt(identifier, 10, 64)
	}
	kind, note := form.Get("kind"), strings.TrimSpace(form.Get("note"))
	requestKey := form.Get("request_key")
	if uid <= 0 && !usernamePattern.MatchString(identifier) || !revoke && (!validBlackhouseKind(kind) || !blackhouseRequestKey.MatchString(requestKey)) {
		return &blackhouseInputError{"请输入有效的 UID、用户名和处罚范围。"}
	}
	if revoke {
		kind = ""
	} else if note == "" {
		note = currentSite(r).Blackhouse.DefaultNote
	}
	if !validPublishText(note, maxPenaltyPublicNote, false) {
		return &blackhouseInputError{"说明限 200 字，请填写单行文本。"}
	}
	ctx := r.Context()
	return pgx.BeginFunc(ctx, app.store.pool, func(tx pgx.Tx) error {
		if err := lockGroupAdministration(ctx, tx, actor.ID); err != nil {
			return err
		}
		if targetUsername != "" {
			var authorized bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (
				SELECT 1 `+sessionFrom+` CROSS JOIN site_settings site
				WHERE `+sessionValid+` AND u.id = $3 AND g.backend AND site.singleton
				AND (site.admin_entry_version = 0 OR s.admin_entry_version = site.admin_entry_version)
				AND COALESCE((site.blackhouse_settings->>'enabled')::boolean, false)
			)`, sessionDigest(r), currentSite(r).Security.RequireTOTP, actor.ID).Scan(&authorized); err != nil {
				return err
			}
			if !authorized {
				return errTrustPermission
			}
		}
		var id int64
		var now time.Time
		if err := tx.QueryRow(ctx, `SELECT id, now() FROM users WHERE NOT is_admin AND NOT is_bot AND account_closed_at IS NULL
			AND id <> $3 AND (($1::bigint > 0 AND id = $1) OR ($1 <= 0 AND username = $2)) FOR NO KEY UPDATE`, uid, identifier, actor.ID).Scan(&id, &now); err != nil {
			return err
		}
		var deadline time.Time
		if !revoke {
			var recorded bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM member_penalties WHERE request_key = $1)`, requestKey).Scan(&recorded); err != nil || recorded {
				return err
			}
			switch form.Get("duration") {
			case "forever":
				deadline = blackhouse.PermanentDeadline()
			case "days":
				days, err := strconv.Atoi(form.Get("days"))
				if err != nil || days < 1 || days > 3650 {
					return &blackhouseInputError{"请输入 1 至 3650 天。"}
				}
				deadline = now.Add(time.Duration(days) * 24 * time.Hour)
			case "deadline":
				parsed, err := time.ParseInLocation("2006-01-02T15:04", form.Get("deadline"), currentSite(r).Time.local(now).Location())
				if err != nil || !parsed.After(now) || !parsed.Before(blackhouse.PermanentDeadline()) {
					return &blackhouseInputError{"请输入有效且晚于当前时间的截止时刻。"}
				}
				deadline = parsed
			default:
				return &blackhouseInputError{"请选择处罚期限。"}
			}
		}
		return changeMemberPenalty(ctx, tx, id, actor.ID, kind, 0, &deadline, revoke, true, note, requestKey)
	})
}

func validBlackhouseKind(kind string) bool {
	return kind == "silence" || kind == "suspend" || kind == "login"
}

func (app *web) blackhousePage(w http.ResponseWriter, r *http.Request) {
	settings := currentSite(r).Blackhouse
	if !settings.Enabled {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	actor, err := app.store.session(ctx, r)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	if !settings.Visible(actor.ID != 0) {
		app.problem(w, r, http.StatusForbidden)
		return
	}
	app.renderBlackhouse(w, r, view{Kind: "blackhouse", Title: "小黑屋", User: actor}, blackhouse.Path, http.StatusOK)
}

func (app *web) renderBlackhouse(w http.ResponseWriter, r *http.Request, data view, root string, status int) {
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	page := int64(1)
	var err error
	if raw := r.PathValue("page"); raw != "" {
		page, err = strconv.ParseInt(raw, 10, 64)
		if err != nil || page < 1 || page > math.MaxInt64/blackhouse.PageSize+1 {
			app.problem(w, r, http.StatusNotFound)
			return
		}
	}
	params := r.URL.Query()
	username := strings.ToLower(strings.TrimSpace(params.Get("username")))
	kind := params.Get("kind")
	if !blackhouseUsername.MatchString(username) || kind != "" && !validBlackhouseKind(kind) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	records, err := blackhouse.Records(ctx, app.store.pool, username, kind, page, data.AdminPage)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	if page > 1 && len(records) == 0 {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	data.Blackhouse.Username, data.Blackhouse.Kind, data.Blackhouse.Records = username, kind, records
	if !data.AdminPage {
		data.Nodes, err = topics.Nodes(ctx, app.store.pool)
		if err != nil {
			app.databaseError(w, r, err)
			return
		}
	}
	if len(records) > 0 {
		filters := url.Values{}
		if username != "" {
			filters.Set("username", username)
		}
		if kind != "" {
			filters.Set("kind", kind)
		}
		total := records[0].Total
		data.FeedPages = pagination.Numbered(page, (total-1)/blackhouse.PageSize+1, func(number int64) string {
			path := root
			if number > 1 {
				path += "/page/" + strconv.FormatInt(number, 10)
			}
			if encoded := filters.Encode(); encoded != "" {
				path += "?" + encoded
			}
			return path
		})
	}
	app.render(w, r, status, data)
}
