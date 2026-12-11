package web

import (
	"context"
	"net/http"
	"strconv"

	"github.com/jackc/pgx/v5"

	"nextbuf/internal/forum/topics"
)

const nodeHotReplyThreshold = 10

const nodeNoticeItems = `
	SELECT nn.id, nn.kind AS preference, concat(n.name, ' · ', t.title) AS title,
		nn.created_at, nn.topic_id, nn.application_id,
		audience.level <> '' AS node_site_override
	FROM (
		SELECT m.node_id, m.joined_at AS since, '' AS level, p.user_id IS NULL AS inherited
		FROM node_memberships m LEFT JOIN node_notification_preferences p USING (user_id, node_id)
		WHERE m.user_id = u.id
		UNION ALL
		SELECT node_id, changed_at, level, false FROM node_notification_preferences WHERE user_id = u.id AND level <> 'off'
	) audience JOIN node_notices nn ON nn.node_id = audience.node_id AND nn.created_at >= audience.since AND (
		(audience.inherited AND nn.kind IN ('node_new_topic', 'node_hot_topic'))
		OR (audience.level = 'all' AND nn.kind = 'node_new_topic')
		OR (audience.level = 'hot' AND nn.kind = 'node_hot_topic')
	)
	JOIN nodes n ON n.id = nn.node_id AND n.is_public
	JOIN topics t ON t.id = nn.topic_id AND t.node_id = n.id AND ` + topics.PublicFilter + `
	WHERE t.author_id <> u.id
	AND NOT EXISTS (SELECT 1 FROM user_blocks WHERE (user_id, blocked_id) IN
		((u.id, t.author_id), (t.author_id, u.id)))
	AND NOT EXISTS (SELECT 1 FROM user_node_blocks WHERE user_id = u.id AND node_id = n.id)
	AND NOT EXISTS (SELECT 1 FROM topic_notification_preferences WHERE user_id = u.id AND topic_id = t.id AND level = 'muted')
	UNION ALL
	SELECT nn.id, nn.kind, concat(a.name, ' · ', CASE a.status WHEN 'approved' THEN '申请已通过' ELSE '申请已驳回' END),
		nn.created_at, nn.topic_id, nn.application_id, false
	FROM node_applications a JOIN node_notices nn ON nn.application_id = a.id AND nn.kind = 'node_application'
	WHERE a.applicant_id = u.id AND a.status IN ('approved', 'rejected')
	UNION ALL
	SELECT nn.id, nn.kind, a.name, nn.created_at, nn.topic_id, nn.application_id, false
	FROM node_notices nn JOIN node_applications a ON a.id = nn.application_id AND a.status = 'pending'
	WHERE u.is_admin AND nn.kind = 'node_moderation' AND a.applicant_id <> u.id`

type nodeNotificationLevel struct {
	Value, Label, Description, Icon string
}

var nodeNotificationLevels = []nodeNotificationLevel{
	{"all", "所有新帖", "节点里每发一条新帖都通知你", "ti-bell-ringing"},
	{"hot", "热门帖", "讨论热起来的帖子才通知你", "ti-bell"},
	{"off", "关闭", "不推送新帖提醒，帖子仍会出现在首页（默认）", "ti-bell-off"},
}

func (m nodeMembership) NotificationLevels() []nodeNotificationLevel {
	return nodeNotificationLevels
}

func (m nodeMembership) Notification() nodeNotificationLevel {
	for _, level := range nodeNotificationLevels {
		if level.Value == m.NotificationLevel {
			return level
		}
	}
	return nodeNotificationLevels[len(nodeNotificationLevels)-1]
}

func (app *web) changeNodeNotification(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	if !parseForm(w, r) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	action := r.PostForm.Get("action")
	switch action {
	case "all", "hot", "off", "block", "unblock":
	default:
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	id := parseAdminNodeID(r.PathValue("id"))
	ctx := r.Context()
	var slug string
	err := pgx.BeginFunc(ctx, app.store.pool, func(tx pgx.Tx) error {
		if err := lockNodeUser(ctx, tx, actor.ID, true); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT slug FROM nodes WHERE id = $1 AND is_public FOR SHARE`, id).Scan(&slug); err != nil {
			return err
		}
		if action == "block" || action == "unblock" {
			return setNodeBlock(ctx, tx, actor.ID, id, action == "block")
		}
		result, err := tx.Exec(ctx, `INSERT INTO node_notification_preferences (user_id, node_id, level) VALUES ($1, $2, $3)
			ON CONFLICT (user_id, node_id) DO UPDATE SET level = EXCLUDED.level, changed_at = EXCLUDED.changed_at
			WHERE node_notification_preferences.level <> EXCLUDED.level`, actor.ID, id, action)
		if err != nil || result.RowsAffected() == 0 {
			return err
		}
		return recordForumEvent(ctx, tx, "node_notification_updated", id, 0, 0, actor.ID)
	})
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	if r.Header.Get("Accept") == "application/json" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	seeOther(w, r, currentSite(r).Links.NodePath(slug))
}

func recordNodeTopicNotice(ctx context.Context, tx pgx.Tx, kind string, nodeID, topicID int64) error {
	_, err := tx.Exec(ctx, `INSERT INTO node_notices (kind, node_id, topic_id) VALUES ($1, $2, $3)
		ON CONFLICT (topic_id, kind) DO NOTHING`, kind, nodeID, topicID)
	return err
}

func (app *web) openNodeNotification(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	id := parseAdminNodeID(r.PathValue("id"))
	var kind string
	var topicID, applicationID int64
	err := app.store.pool.QueryRow(r.Context(), `WITH target AS (
		SELECT items.* FROM users u CROSS JOIN LATERAL (`+nodeNoticeItems+`) items
		WHERE u.id = $1 AND items.id = $2 AND `+siteNotificationAllowed+`
	), marked AS (
		INSERT INTO node_notice_reads (notice_id, user_id) SELECT id, $1 FROM target ON CONFLICT DO NOTHING
	)
	SELECT preference, COALESCE(topic_id, 0), COALESCE(application_id, 0)
	FROM target`, actor.ID, id).Scan(&kind, &topicID, &applicationID)
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	var destination string
	switch kind {
	case "node_application":
		destination = nodeMinePath + "?tab=applications&application=" + strconv.FormatInt(applicationID, 10)
	case "node_moderation":
		destination = adminNodeReviewPath + "/" + strconv.FormatInt(applicationID, 10) + "/review"
	default:
		destination = currentSite(r).Links.TopicPath(topicID)
	}
	seeOther(w, r, destination)
}
