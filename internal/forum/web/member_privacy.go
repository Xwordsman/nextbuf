package web

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
)

const memberPrivacyPath = memberSettingsPath + "/privacy"
const privacyBlockPageSize = 12

var memberPrivacyTab = memberSettingsTab{Path: memberPrivacyPath, Label: "隐私"}

var privacyAudiences = [...]profileTitleChoice{{"everyone", "所有人"}, {"following", "我关注的人"}, {"nobody", "不允许"}}

type privacyChoice struct {
	Key, Label, Current, Value string
	Options                    []profileTitleChoice
}

type privacyBlockEntry struct {
	ID                int64
	Name, Key, Avatar string
	Blocked           bool
}

type memberPrivacyView struct {
	Follow                      profileSwitch
	Visibility                  []profileSwitch
	Audiences                   []privacyChoice
	Blocks                      []privacyBlockEntry
	Tab, Search, Previous, Next string
	Notice, Dialog              string
}

func privacyBlockURL(tab, search string, page int, saved bool) string {
	params := url.Values{"blocks": {tab}}
	if search != "" {
		params.Set("q", search)
	}
	if page > 1 {
		params.Set("page", strconv.Itoa(page))
	}
	if saved {
		params.Set("saved", "1")
	}
	return memberPrivacyPath + "?" + params.Encode()
}

func (app *web) memberPrivacy(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	query := r.URL.Query()
	form := memberPrivacyView{Tab: query.Get("blocks"), Search: strings.TrimSpace(query.Get("q"))}
	if !validFeedFilter(form.Search) || (form.Tab != "" && form.Tab != "users" && form.Tab != "nodes") {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	page := 1
	if raw := query.Get("page"); raw != "" {
		var err error
		page, err = strconv.Atoi(raw)
		if err != nil || page < 1 || page > 100000 {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
	}
	ctx := r.Context()
	var allowFollow, indexProfile, publicLikes, acceptNew bool
	var message, mention string
	err := app.store.pool.QueryRow(ctx, `SELECT allow_followers, index_profile, public_likes,
		private_message_audience, mention_audience, accept_new_private_conversations FROM users WHERE id = $1`, actor.ID).
		Scan(&allowFollow, &indexProfile, &publicLikes, &message, &mention, &acceptNew)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	form.Follow = profileSwitch{"follow", "允许他人关注我", "关闭后，已有关注的人仍可取消关注。", allowFollow}
	form.Visibility = []profileSwitch{
		{"index", "允许搜索引擎收录我的主页", "开启后，搜索引擎可以收录你的个人主页。", indexProfile},
		{"likes", "公开我赞过的内容", "开启后，其他人可在你的主页「赞过」和帖子点赞名单中看到你的点赞。", publicLikes},
	}
	form.Audiences = []privacyChoice{
		{Key: "message", Label: "谁可以私信我", Value: message, Options: privacyAudiences[:]},
		{Key: "mention", Label: "谁可以@我", Value: mention, Options: privacyAudiences[:]},
	}
	for i := range form.Audiences {
		choice := &form.Audiences[i]
		for _, option := range choice.Options {
			if option.Value == choice.Value {
				choice.Current = option.Label
			}
		}
	}
	if !acceptNew && message == "everyone" {
		form.Audiences[0].Current, form.Audiences[0].Value = "仅已有会话", ""
	}
	if form.Tab != "" {
		form.Dialog = "privacy-blocks"
		form.Blocks, err = app.store.privacyBlockEntries(ctx, actor.ID, form.Tab, form.Search, page)
		if err != nil {
			app.databaseError(w, r, err)
			return
		}
		if page > 1 {
			form.Previous = privacyBlockURL(form.Tab, form.Search, page-1, false)
		}
		if len(form.Blocks) > privacyBlockPageSize {
			form.Blocks = form.Blocks[:privacyBlockPageSize]
			form.Next = privacyBlockURL(form.Tab, form.Search, page+1, false)
		}
	}
	if query.Get("saved") == "1" {
		form.Notice = "隐私设置已保存。"
	}
	data := view{Kind: "member-settings", Title: "隐私 · 我的设置", User: actor}
	data.MemberSettings.Privacy = form
	app.renderMemberSettings(w, r, http.StatusOK, data, memberPrivacyTab)
}

func (s store) privacyBlockEntries(ctx context.Context, actorID int64, tab, search string, page int) ([]privacyBlockEntry, error) {
	query := `SELECT u.id, u.display_name, u.username, COALESCE(u.avatar_key, ''), b.user_id IS NOT NULL
		FROM users u LEFT JOIN user_blocks b ON b.blocked_id = u.id AND b.user_id = $1
		WHERE ($2 = '' AND b.user_id IS NOT NULL) OR ($2 <> '' AND u.id <> $1 AND NOT u.is_bot
		AND (u.account_closed_at IS NULL OR b.user_id IS NOT NULL)
		AND (strpos(lower(u.display_name), lower($2)) > 0 OR strpos(u.username, lower(ltrim($2, '@'))) > 0 AND ltrim($2, '@') <> ''))
		ORDER BY b.user_id IS NULL, lower(u.display_name), u.id LIMIT $3 OFFSET $4`
	if tab == "nodes" {
		query = `SELECT n.id, n.name, n.slug, '', b.user_id IS NOT NULL
			FROM nodes n LEFT JOIN user_node_blocks b ON b.node_id = n.id AND b.user_id = $1
			WHERE ($2 = '' AND b.user_id IS NOT NULL) OR ($2 <> '' AND (n.is_public OR b.user_id IS NOT NULL)
			AND (strpos(lower(n.name), lower($2)) > 0 OR strpos(n.slug, lower($2)) > 0))
			ORDER BY b.user_id IS NULL, lower(n.name), n.id LIMIT $3 OFFSET $4`
	}
	rows, err := s.pool.Query(ctx, query, actorID, search, privacyBlockPageSize+1, (page-1)*privacyBlockPageSize)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[privacyBlockEntry])
}

func (app *web) updateMemberPrivacy(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	if !parseForm(w, r) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	field, value := r.PostForm.Get("field"), r.PostForm.Get("value")
	destination := memberPrivacyPath + "?saved=1"
	var err error
	switch field {
	case "users", "nodes":
		target := parseAdminNodeID(r.PostForm.Get("target"))
		search := strings.TrimSpace(r.PostForm.Get("q"))
		if target == 0 || field == "users" && target == actor.ID || !validFeedFilter(search) || value != "true" && value != "false" {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
		err = app.store.updatePrivacyBlock(ctx, actor.ID, target, field, value == "true")
		destination = privacyBlockURL(field, search, 1, true)
	case "follow", "index", "likes", "message", "mention":
		column := map[string]string{"follow": "allow_followers", "index": "index_profile", "likes": "public_likes",
			"message": "private_message_audience", "mention": "mention_audience"}[field]
		var input any = value
		if field == "message" || field == "mention" {
			if value != "everyone" && value != "following" && value != "nobody" {
				app.problem(w, r, http.StatusBadRequest)
				return
			}
		} else {
			if value != "true" && value != "false" {
				app.problem(w, r, http.StatusBadRequest)
				return
			}
			input = value == "true"
		}
		query := `UPDATE users SET ` + column + ` = $2`
		if field == "message" {
			query += `, accept_new_private_conversations = true`
		}
		err = pgx.BeginFunc(ctx, app.store.pool, func(tx pgx.Tx) error {
			result, err := tx.Exec(ctx, query+` WHERE id = $1 AND account_closed_at IS NULL AND (suspended_until > now()) IS NOT TRUE`, actor.ID, input)
			if err != nil {
				return err
			}
			if result.RowsAffected() == 0 {
				return errTrustPermission
			}
			return recordForumEvent(ctx, tx, "member_privacy_updated", 0, 0, 0, actor.ID)
		})
	default:
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	seeOther(w, r, destination)
}

func (s store) updatePrivacyBlock(ctx context.Context, actorID, targetID int64, tab string, enabled bool) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if tab == "users" {
			return setMemberBlock(ctx, tx, actorID, targetID, enabled)
		}
		policy, err := lockTrustPolicy(ctx, tx, actorID)
		if err != nil {
			return err
		}
		if policy.suspended {
			return errTrustPermission
		}
		return setNodeBlock(ctx, tx, actorID, targetID, enabled)
	})
}

func setNodeBlock(ctx context.Context, tx pgx.Tx, actorID, nodeID int64, enabled bool) error {
	query := `DELETE FROM user_node_blocks WHERE user_id = $1 AND node_id = $2`
	if enabled {
		query = `INSERT INTO user_node_blocks (user_id, node_id) SELECT $1, id FROM nodes WHERE id = $2 AND is_public ON CONFLICT DO NOTHING`
	}
	result, err := tx.Exec(ctx, query, actorID, nodeID)
	if err != nil || result.RowsAffected() == 0 {
		return err
	}
	event := "node_unblocked"
	if enabled {
		event = "node_blocked"
	}
	return recordForumEvent(ctx, tx, event, nodeID, 0, 0, actorID)
}
