package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"nextbuf/internal/forum/topics"
)

type threadManagementView struct {
	Staff, Edit, Pinned, Ranked, CanSilence, Silenced bool
	Announced, CanAnnounce                            bool
	Action, Path, Back, Error, Node, Note             string
	Days                                              string
	Highlight                                         topicHighlightForm
	confirmed                                         bool
}

func (data view) CanManageThread() bool {
	return data.ThreadManagement.Staff || data.User.CanCloseTopic(data.Topic) || data.CanPinThreadInNode()
}

func (data view) CanHighlightThread() bool {
	return data.ThreadManagement.Staff && !data.Topic.Deleted
}

func (data view) CanPinThreadInNode() bool {
	return !data.User.Silenced && data.Thread.NodeOwner && !data.Topic.Hidden && !data.Topic.Deleted
}

func (app *web) loadThreadManagement(r *http.Request, topic topics.Topic, actor sessionUser) (threadManagementView, error) {
	var data threadManagementView
	data.Staff = actor.hasForumManagementEntry(currentSite(r))
	data.Edit = data.Staff && !actor.Silenced && !topic.Deleted
	if !data.Staff {
		return data, nil
	}
	data.Highlight = topicHighlightSettings(topic.HighlightColor, topic.HighlightBold)
	var eligible, showOnHome bool
	err := app.store.pool.QueryRow(r.Context(), `SELECT t.is_pinned, t.feed_rank_at IS NOT NULL AND NOT t.lottery_rank_held,
		u.id <> $2 AND NOT u.is_admin AND NOT u.is_bot AND u.account_closed_at IS NULL,
		COALESCE(u.silenced_until > now(), false), t.home_announced_at IS NOT NULL, n.show_on_home
		FROM topics t JOIN users u ON u.id = t.author_id JOIN nodes n ON n.id = t.node_id WHERE t.id = $1`, topic.ID, actor.ID).
		Scan(&data.Pinned, &data.Ranked, &eligible, &data.Silenced, &data.Announced, &showOnHome)
	if errors.Is(err, pgx.ErrNoRows) {
		return threadManagementView{}, nil
	}
	data.CanSilence = actor.IsAdmin && eligible && !topic.Deleted
	data.CanAnnounce = actor.IsAdmin && !topic.Deleted && (data.Announced || !topic.Hidden && showOnHome)
	return data, err
}

func (u sessionUser) hasForumManagementEntry(site siteSettings) bool {
	return u.Backend && (site.AdminEntryVersion == 0 || u.AdminEntryVersion == site.AdminEntryVersion)
}

func threadManagementNotice(action string) string {
	switch action {
	case "edit":
		return "主题已编辑。"
	case "move":
		return "主题已移动。"
	case "silence":
		return "已禁言主题作者。"
	case "unsilence":
		return "已解除主题作者的禁言。"
	case "lock":
		return "已关闭主题。"
	case "unlock":
		return "已重新开放主题。"
	case "announce":
		return "主题已推送到首页公告。"
	case "unannounce":
		return "已撤下首页公告。"
	default:
		return adminTopicActions[action].Notice
	}
}

func redirectAfterThreadManagement(w http.ResponseWriter, r *http.Request, destination string, userID int64, action string) {
	setActivitySuccess(w, r, destination, userID, "topic-management:"+action)
	seeOther(w, r, destination)
}

func (app *web) manageThread(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	if !actor.hasForumManagementEntry(currentSite(r)) {
		app.problem(w, r, http.StatusForbidden)
		return
	}
	action := r.PathValue("action")
	penalty := action == "silence" || action == "unsilence"
	announcement := action == "announce" || action == "unannounce"
	if (penalty || announcement) && !actor.IsAdmin || action == "edit" && actor.Silenced {
		app.problem(w, r, http.StatusForbidden)
		return
	}
	topicID, ok := app.routeTopic(w, r, actor)
	if !ok {
		return
	}
	if action == "edit" {
		app.editPostForm(w, r, actor, topicID, 1, false, true)
		return
	}
	formAction := action == "move" || action == "trash" || action == "highlight" || penalty
	if !formAction {
		if _, ok := adminTopicActions[action]; (!ok && !announcement) || r.Method != http.MethodPost || action == "hide" || action == "restore" {
			app.problem(w, r, http.StatusNotFound)
			return
		}
	}
	site := currentSite(r)
	form := threadManagementView{Action: action, Path: topicActionPath(topicID) + "/manage/" + action,
		Back: site.Links.TopicPath(topicID), Days: "1"}
	if r.Method == http.MethodPost {
		if action == "move" {
			w.Header().Add("Vary", "Accept")
		}
		moveInDialog := action == "move" && r.Header.Get("Accept") == "application/json"
		if !parseForm(w, r) {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
		form.Node = r.PostForm.Get("node")
		form.confirmed = r.PostForm.Get("confirm") == "1"
		if action == "highlight" {
			form.Highlight = topicHighlightForm{Preset: r.PostForm.Get("highlight_color"),
				Hex: r.PostForm.Get("highlight_hex"), Bold: r.PostForm.Get("highlight_bold") == "1"}
		}
		if action == "silence" {
			form.Days = r.PostForm.Get("days")
			form.Note = strings.TrimSpace(r.PostForm.Get("penalty_public_note"))
		}
		nodeSlug, err := app.store.manageThread(r.Context(), topicID, actor.ID, form)
		if err == nil {
			if moveInDialog {
				setActivitySuccess(w, r, form.Back, actor.ID, "topic-management:move")
				w.Header().Set("Cache-Control", "no-store")
				w.WriteHeader(http.StatusNoContent)
				return
			}
			destination := site.Links.TopicPath(topicID)
			if action == "trash" && !actor.IsAdmin {
				destination = site.Links.NodePath(nodeSlug)
			}
			redirectAfterThreadManagement(w, r, destination, actor.ID, action)
			return
		}
		var invalid *threadManagementError
		if !errors.As(err, &invalid) {
			app.contentError(w, r, err)
			return
		}
		if moveInDialog {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusUnprocessableEntity)
			_ = json.NewEncoder(w).Encode(map[string]string{"message": invalid.message})
			return
		}
		form.Error = invalid.message
	}
	app.renderThreadManagementForm(w, r, actor, topicID, form)
}

func (app *web) renderThreadManagementForm(w http.ResponseWriter, r *http.Request, actor sessionUser, topicID int64, form threadManagementView) {
	ctx := r.Context()
	topic, err := topics.Find(ctx, app.store.pool, topicID, actor.topicReader())
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	if topic.Deleted {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	data := view{Kind: "thread-management", User: actor, Topic: topic, ThreadManagement: form}
	switch form.Action {
	case "highlight":
		data.Title = "高亮标题"
		if r.Method == http.MethodGet {
			data.ThreadManagement.Highlight = topicHighlightSettings(topic.HighlightColor, topic.HighlightBold)
		}
	case "move":
		data.Title = "移动主题"
		data.Nodes, err = topics.Nodes(ctx, app.store.pool)
	case "trash":
		data.Title = "删除主题"
	case "silence", "unsilence":
		data.Title = "禁言主题作者"
		if form.Action == "unsilence" {
			data.Title = "解除作者禁言"
		}
		var management threadManagementView
		management, err = app.loadThreadManagement(r, topic, actor)
		if err == nil && !management.CanSilence {
			err = errTrustPermission
		}
	}
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	status := http.StatusOK
	if form.Error != "" {
		status = http.StatusUnprocessableEntity
	}
	app.render(w, r, status, data)
}

type threadManagementError struct{ message string }

func (e *threadManagementError) Error() string { return e.message }

func checkFrontTopicAccess(ctx context.Context, tx pgx.Tx, topic lockedTopic, policy trustPolicy, allowTrash bool) error {
	if !topic.nodePublic || topic.deleted && (!allowTrash || !policy.isAdmin) {
		return pgx.ErrNoRows
	}
	if topic.hidden {
		allowed, err := policy.canPatrol(ctx, tx, topic.nodeID)
		if err != nil {
			return err
		}
		if !allowed {
			return pgx.ErrNoRows
		}
	}
	return nil
}

func (s store) manageThread(ctx context.Context, topicID, actorID int64, form threadManagementView) (string, error) {
	action := form.Action
	var nodeSlug string
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if action == "silence" || action == "unsilence" {
			if err := lockGroupAdministration(ctx, tx, actorID); err != nil {
				return err
			}
		}
		topic, err := lockTopicForWrite(ctx, tx, topicID, true)
		if err != nil {
			return err
		}
		nodeSlug = topic.nodeSlug
		if action == "silence" || action == "unsilence" {
			if _, err := tx.Exec(ctx, `SELECT id FROM users WHERE id IN ($1, $2) ORDER BY id FOR NO KEY UPDATE`, actorID, topic.authorID); err != nil {
				return err
			}
		}
		policy, err := lockTrustPolicy(ctx, tx, actorID)
		if err != nil {
			return err
		}
		if !policy.canManageForum() {
			return errTrustPermission
		}
		if err := checkFrontTopicAccess(ctx, tx, topic, policy, action == "restore-trash"); err != nil {
			return err
		}
		post := moderationPost{position: 1}
		if err := tx.QueryRow(ctx, `SELECT id FROM posts WHERE topic_id = $1 AND position = 1`, topicID).Scan(&post.id); err != nil {
			return err
		}
		switch action {
		case "announce", "unannounce":
			publish := action == "announce"
			if !policy.isAdmin || publish && (topic.hidden || !topic.nodeShowOnHome) {
				return errTrustPermission
			}
			return setHomeAnnouncement(ctx, tx, topic, post, actorID, publish)
		case "highlight":
			return applyTopicHighlight(ctx, tx, topic, post, actorID, action, &form.Highlight)
		case "move":
			nodeID, err := writableNodeID(ctx, tx, form.Node, 0)
			if errors.Is(err, pgx.ErrNoRows) {
				return &threadManagementError{"请选择一个公开节点。"}
			}
			if err != nil || nodeID == topic.nodeID {
				return err
			}
			if err := updateTopicMetadata(ctx, tx, topicID, topic.title, nodeID, nil); err != nil {
				return err
			}
			return recordForumEvent(ctx, tx, "topic_moved", nodeID, topicID, post.id, actorID)
		case "silence", "unsilence":
			return manageThreadAuthor(ctx, tx, topic, actorID, form)
		case "trash":
			if !form.confirmed {
				return &threadManagementError{"请确认移入回收站。"}
			}
		}
		return applyAdminTopicAction(ctx, tx, topic, post, actorID, action)
	})
	return nodeSlug, err
}

func setHomeAnnouncement(ctx context.Context, tx pgx.Tx, topic lockedTopic, post moderationPost, actorID int64, publish bool) error {
	updated, err := tx.Exec(ctx, `UPDATE topics SET home_announced_at = CASE WHEN $2::boolean THEN clock_timestamp() END
		WHERE id = $1 AND (home_announced_at IS NULL) = $2`, topic.id, publish)
	if err != nil || updated.RowsAffected() == 0 {
		return err
	}
	event := "topic_unannounced"
	if publish {
		event = "topic_announced"
	}
	return recordForumEvent(ctx, tx, event, topic.nodeID, topic.id, post.id, actorID)
}

func manageThreadAuthor(ctx context.Context, tx pgx.Tx, topic lockedTopic, actorID int64, form threadManagementView) error {
	var eligible, silenced bool
	err := tx.QueryRow(ctx, `SELECT id <> $2 AND NOT is_admin AND NOT is_bot AND account_closed_at IS NULL,
		COALESCE(silenced_until > now(), false) FROM users WHERE id = $1 FOR NO KEY UPDATE`, topic.authorID, actorID).Scan(&eligible, &silenced)
	if err != nil {
		return err
	}
	if !eligible {
		return errTrustPermission
	}
	revoke := form.Action == "unsilence"
	days := 0
	if !revoke {
		days, _ = strconv.Atoi(form.Days)
		if days < 1 || days > 3650 {
			return &threadManagementError{"请输入 1 至 3650 天。"}
		}
		if !validPublishText(form.Note, maxPenaltyPublicNote, false) {
			return &threadManagementError{"公示说明限 200 个字符，请填写单行文本。"}
		}
	}
	if silenced == !revoke {
		return nil
	}
	return writeMemberPenalty(ctx, tx, topic.authorID, actorID, "silence", days, revoke, form.Note)
}
