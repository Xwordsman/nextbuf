package web

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"nextbuf/internal/forum/messages"
	"nextbuf/internal/forum/pagination"
	"nextbuf/internal/forum/topics"
	"nextbuf/internal/plugins/tip"
)

const notificationsPath = messages.NotificationsPath
const notificationPageSize = 20
const notificationPreviewSize = 8
const notificationFragmentType = "text/html; fragment=notification-preview"

type memberNotification struct {
	ID         int64
	Kind       string
	Title      string
	Author     string
	CreatedAt  time.Time
	Unread     bool
	Username   string
	AvatarKey  string
	Preference string
}

func (n memberNotification) OpenURL() string {
	path := notificationsPath
	if n.Kind != "reply" && n.Kind != "mention" {
		path += "/" + n.Kind
	}
	return path + "/" + strconv.FormatInt(n.ID, 10) + "/open"
}

func (n memberNotification) LegacyLabel() string {
	switch n.Preference {
	case "reply_topic":
		return "回复了你的内容"
	case "mention":
		return "提及了你"
	case "reaction":
		return "赞了你的内容"
	case "follower":
		return "关注了你"
	case "level_up":
		return "信任等级与徽章"
	case "point_arrival":
		return "每日签到"
	default:
		return "社区通知"
	}
}

func validNotificationKind(kind string) bool {
	switch kind {
	case "reply", "mention", "badge", "message", "tip", "lottery", "follower", "security", "like", "redpacket", "trust", "node", "checkin", "verification", "legacy":
		return true
	}
	return false
}

func (n memberNotification) cursor() string {
	return n.CreatedAt.UTC().Format(time.RFC3339Nano) + "/" + n.Kind + "/" + strconv.FormatInt(n.ID, 10)
}

const replyNotificationSource = `
	FROM reply_notifications rn
	JOIN posts p ON p.id = rn.post_id
	JOIN topics t ON t.id = p.topic_id
	JOIN nodes n ON n.id = t.node_id`

const visibleReplyNotifications = ` WHERE ` + topics.PublicFilter + ` AND NOT p.is_hidden AND p.deleted_at IS NULL
	AND NOT EXISTS (SELECT 1 FROM user_blocks WHERE (user_id, blocked_id) IN ((rn.recipient_id, p.author_id), (p.author_id, rn.recipient_id)))
	AND NOT EXISTS (SELECT 1 FROM user_node_blocks WHERE user_id = rn.recipient_id AND node_id = n.id)
	AND NOT EXISTS (SELECT 1 FROM topic_notification_preferences WHERE user_id = rn.recipient_id AND topic_id = t.id AND level = 'muted')`
const visibleBadgeNotifications = ` FROM badge_grants bg JOIN badges b ON b.id = bg.badge_id WHERE b.enabled AND bg.revoked_at IS NULL AND NOT bg.imported`
const likeNotificationSource = ` FROM member_like_notifications l JOIN posts p ON p.id = l.post_id
	JOIN topics t ON t.id = p.topic_id JOIN nodes n ON n.id = t.node_id JOIN users author ON author.id = l.user_id`
const visibleLikeNotifications = ` WHERE ` + topics.PublicFilter + ` AND NOT p.is_hidden AND p.deleted_at IS NULL AND author.account_closed_at IS NULL
	AND NOT EXISTS (SELECT 1 FROM user_blocks WHERE (user_id, blocked_id) IN ((l.recipient_id, l.user_id), (l.user_id, l.recipient_id)))
	AND NOT EXISTS (SELECT 1 FROM user_node_blocks WHERE user_id = l.recipient_id AND node_id = n.id)
	AND NOT EXISTS (SELECT 1 FROM topic_notification_preferences WHERE user_id = l.recipient_id AND topic_id = t.id AND level = 'muted')`

const legacyNotificationSource = ` FROM legacy_member_notifications old
	LEFT JOIN users sender ON sender.id = old.sender_id AND sender.account_closed_at IS NULL
	LEFT JOIN topics t ON t.id = old.topic_id AND NOT t.is_hidden AND t.deleted_at IS NULL
	LEFT JOIN nodes n ON n.id = t.node_id AND n.is_public
	LEFT JOIN posts p ON p.id = old.post_id AND p.topic_id = t.id AND NOT p.is_hidden AND p.deleted_at IS NULL AND p.destroyed_at IS NULL`

const visibleLegacyNotifications = ` WHERE NOT EXISTS (
	SELECT 1 FROM user_blocks WHERE (user_id, blocked_id) IN ((old.recipient_id, old.sender_id), (old.sender_id, old.recipient_id))
) AND NOT EXISTS (SELECT 1 FROM user_node_blocks WHERE user_id = old.recipient_id AND node_id = n.id)
AND NOT EXISTS (SELECT 1 FROM topic_notification_preferences WHERE user_id = old.recipient_id AND topic_id = old.topic_id AND level = 'muted')`

// Keep the inbox, unread counter and mail delivery on the same visibility rules.
// The enclosing query supplies the recipient as users u.
const notificationItems = `
	SELECT ordinary.*, false AS node_site_override FROM (
	SELECT rn.post_id AS id,
		CASE WHEN rn.mentioned_at IS NOT NULL THEN 'mention' ELSE 'reply' END AS kind,
		CASE WHEN rn.mentioned_at IS NOT NULL THEN 'mention'
		WHEN t.author_id = u.id THEN 'reply_topic'
		WHEN EXISTS (SELECT 1 FROM posts parent WHERE parent.topic_id = p.topic_id
			AND parent.position = p.reply_to_position AND parent.author_id = u.id) THEN 'reply_post' ELSE 'followed_topic' END AS preference,
		t.title, author.display_name AS author, COALESCE(rn.mentioned_at, p.created_at) AS created_at, rn.read_at IS NULL AS unread,
		author.username, COALESCE(author.avatar_key, '') AS avatar_key` + replyNotificationSource + `
	JOIN users author ON author.id = p.author_id` + visibleReplyNotifications + ` AND rn.recipient_id = u.id
	UNION ALL
	SELECT bg.id, 'badge', 'level_up', b.name, '', bg.granted_at, bg.read_at IS NULL, '', ''` + visibleBadgeNotifications + ` AND bg.user_id = u.id
	UNION ALL
	SELECT id, 'message', 'message', '收到一条新私信', '', created_at, notification_read_at IS NULL, '', ''
	FROM private_messages m WHERE m.recipient_id = u.id AND ` + messages.NotificationVisible + `
	UNION ALL
	SELECT tip.id, 'tip', 'reaction', '收到帖子打赏', '', tip.created_at, tip.read_at IS NULL, '', ''
	FROM post_tips tip WHERE tip.recipient_id = u.id AND NOT tip.imported
	AND NOT EXISTS (SELECT 1 FROM topic_notification_preferences WHERE user_id = u.id AND topic_id = tip.topic_id AND level = 'muted')
	UNION ALL
	SELECT l.id, 'like', 'reaction', t.title, author.display_name, l.created_at, l.read_at IS NULL, author.username, COALESCE(author.avatar_key, '')` +
	likeNotificationSource + visibleLikeNotifications + ` AND l.recipient_id = u.id
	UNION ALL
	SELECT m.id, 'lottery', 'point_arrival', '你在帖子抽奖中获奖', '', a.closed_at, m.read_at IS NULL, '', ''
	FROM post_enhancement_members m JOIN post_enhancements a USING (topic_id) WHERE m.user_id = u.id AND m.prize IS NOT NULL
	AND NOT EXISTS (SELECT 1 FROM topic_notification_preferences WHERE user_id = u.id AND topic_id = m.topic_id AND level = 'muted')
	UNION ALL
	SELECT m.id, 'redpacket', 'point_arrival', '已收到红包', '', m.packet_notification_at, m.read_at IS NULL, '', ''
	FROM post_enhancement_members m WHERE m.user_id = u.id AND m.packet_notification_at IS NOT NULL
	AND NOT EXISTS (SELECT 1 FROM topic_notification_preferences WHERE user_id = u.id AND topic_id = m.topic_id AND level = 'muted')
	UNION ALL
	SELECT id, 'trust', 'level_up', format('信任等级由 %1$s%2$s 变更为 %1$s%3$s',
		(SELECT trust_level_prefix FROM site_settings WHERE singleton), previous_level, level), '', changed_at, read_at IS NULL, '', ''
	FROM trust_level_changes WHERE user_id = u.id AND notify AND level <> previous_level
	UNION ALL
	SELECT f.id, 'follower', 'follower', '有新的关注者', author.display_name, f.created_at, f.read_at IS NULL, author.username, COALESCE(author.avatar_key, '')
	FROM user_follow_notifications f JOIN users author ON author.id = f.follower_id
	WHERE f.followed_id = u.id AND author.account_closed_at IS NULL
	UNION ALL
	SELECT id, 'security', 'security', title, '', created_at, read_at IS NULL, '', ''
	FROM member_security_notifications WHERE user_id = u.id
	UNION ALL
	SELECT id, 'verification', 'verification', CASE status WHEN 'granted' THEN '已授予身份认证'
		WHEN 'approved' THEN '身份认证申请已通过' WHEN 'rejected' THEN '身份认证申请已驳回' ELSE '身份认证已撤销' END,
		'', created_at, read_at IS NULL, '', '' FROM verification_notifications WHERE user_id = u.id
	UNION ALL
	SELECT (checkin_day - DATE '0001-01-01')::bigint + 1, 'checkin', 'point_arrival', '已获得签到奖励', '', notification_at, notification_read_at IS NULL, '', ''
	FROM daily_checkins WHERE user_id = u.id AND notification_at IS NOT NULL
	UNION ALL
	SELECT old.id, 'legacy', CASE old.kind WHEN 1 THEN 'reply_topic' WHEN 2 THEN 'mention' WHEN 3 THEN 'reaction'
		WHEN 4 THEN 'follower' WHEN 5 THEN 'level_up' WHEN 6 THEN 'level_up' WHEN 7 THEN 'point_arrival' ELSE 'legacy' END,
		COALESCE(CASE WHEN old.kind IN (0, 5, 6, 7, 8) THEN NULLIF(old.note, '') END,
			CASE WHEN n.id IS NOT NULL AND (old.post_id IS NULL OR p.id IS NOT NULL) THEN t.title END,
			CASE old.kind WHEN 1 THEN '回复了你的内容' WHEN 2 THEN '在讨论中提到了你' WHEN 3 THEN '赞了你的内容'
			WHEN 4 THEN '关注了你' WHEN 5 THEN '信任等级变更' WHEN 6 THEN '获得社区徽章' WHEN 7 THEN '签到奖励' ELSE '社区通知' END),
		COALESCE(sender.display_name, ''), old.created_at, old.read_at IS NULL,
		COALESCE(sender.username, ''), COALESCE(sender.avatar_key, '')` + legacyNotificationSource + visibleLegacyNotifications + ` AND old.recipient_id = u.id
	) ordinary
	UNION ALL
	SELECT notice.id, 'node', notice.preference, notice.title, '', notice.created_at, seen.notice_id IS NULL, '', '', notice.node_site_override
	FROM LATERAL (` + nodeNoticeItems + `) notice
	LEFT JOIN node_notice_reads seen ON seen.notice_id = notice.id AND seen.user_id = u.id`

const siteNotificationAllowed = `(items.preference = 'security' OR
	(u.member_preferences->'notification_site' IS DISTINCT FROM 'false'::jsonb AND
	CASE WHEN items.node_site_override THEN true
	WHEN items.preference IN ('node_new_topic', 'node_hot_topic')
	THEN (u.member_preferences #> ARRAY['notification_channels', items.preference, 'site'] = 'true'::jsonb) IS TRUE
	ELSE u.member_preferences #> ARRAY['notification_channels', items.preference, 'site'] IS DISTINCT FROM 'false'::jsonb END))`

func (app *web) notifications(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	w.Header().Add("Vary", "Accept")
	preview := r.Header.Get("Accept") == notificationFragmentType
	var request pagination.Request
	limit := notificationPreviewSize
	if !preview {
		var err error
		request, err = pagination.ReadRequest(r.URL.Query())
		if err != nil {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
		limit = notificationPageSize + 1
	}
	items, err := app.store.memberNotifications(r.Context(), actor.ID, request, limit)
	if err == pagination.ErrCursor {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	if preview {
		w.Header().Set("Content-Type", notificationFragmentType+"; charset=utf-8")
		renderPage(w, r, http.StatusOK, "notification-preview", view{
			Site: currentSite(r), User: actor, Notifications: items,
		})
		return
	}
	items, links := pagination.Slice(items, notificationPageSize, request, notificationsPath, memberNotification.cursor)
	app.render(w, r, http.StatusOK, view{
		Kind: "notifications", Title: "通知", User: actor, Notifications: items, Links: links,
	})
}

func (s store) memberNotifications(ctx context.Context, recipientID int64, request pagination.Request, limit int) ([]memberNotification, error) {
	args := []any{recipientID, limit}
	query := `SELECT items.id, items.kind, items.title, items.author, items.created_at, items.unread, items.username, items.avatar_key, items.preference
		FROM users u CROSS JOIN LATERAL (` + notificationItems + `) items WHERE u.id = $1 AND ` + siteNotificationAllowed
	if request.Cursor != "" {
		stamp, rest, hasStamp := strings.Cut(request.Cursor, "/")
		kind, rawID, hasKind := strings.Cut(rest, "/")
		if !hasStamp {
			kind, rawID = "reply", stamp
		}
		id, err := strconv.ParseInt(rawID, 10, 64)
		if err != nil || id < 1 || !validNotificationKind(kind) || (hasStamp && !hasKind) {
			return nil, pagination.ErrCursor
		}
		var createdAt time.Time
		if hasStamp {
			createdAt, err = time.Parse(time.RFC3339Nano, stamp)
			if err != nil {
				return nil, pagination.ErrCursor
			}
		} else {
			err = s.pool.QueryRow(ctx, `SELECT p.created_at`+replyNotificationSource+` WHERE rn.recipient_id=$1 AND rn.post_id=$2`, recipientID, id).Scan(&createdAt)
			if err == pgx.ErrNoRows {
				return nil, nil
			}
			if err != nil {
				return nil, err
			}
		}
		args = append(args, createdAt, kind, id)
		if request.Before {
			query += ` AND (items.created_at, items.kind, items.id) > ($3, $4, $5)`
		} else {
			query += ` AND (items.created_at, items.kind, items.id) < ($3, $4, $5)`
		}
	}
	if request.Before {
		query += ` ORDER BY created_at ASC, kind ASC, id ASC LIMIT $2`
	} else {
		query += ` ORDER BY created_at DESC, kind DESC, id DESC LIMIT $2`
	}
	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[memberNotification])
}

func (app *web) openBadgeNotification(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	id := parseAdminNodeID(r.PathValue("id"))
	var badgeID int64
	err := app.store.pool.QueryRow(r.Context(), `UPDATE badge_grants g SET read_at = COALESCE(g.read_at, now())
		FROM badges b WHERE g.badge_id=b.id AND b.enabled AND g.id=$1 AND g.user_id=$2 AND g.revoked_at IS NULL
		RETURNING b.id`, id, actor.ID).Scan(&badgeID)
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	seeOther(w, r, currentSite(r).Links.BadgePath(badgeID))
}

func (app *web) openNotification(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	var topicID int64
	var position int
	err = app.store.pool.QueryRow(r.Context(), `
		WITH target AS (
			SELECT rn.post_id, p.topic_id, p.position`+replyNotificationSource+visibleReplyNotifications+`
			AND rn.recipient_id = $1 AND rn.post_id = $2
		), marked AS (
			UPDATE reply_notifications rn SET read_at = now()
			FROM target WHERE rn.post_id = target.post_id AND rn.recipient_id = $1 AND rn.read_at IS NULL
		)
		SELECT topic_id, position FROM target
	`, actor.ID, id).Scan(&topicID, &position)
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	seeOther(w, r, currentSite(r).Links.ReplyLocation(topicID, position))
}

func (app *web) readAllNotifications(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	if _, err := app.store.pool.Exec(r.Context(), `
		WITH visible AS MATERIALIZED (
			SELECT items.id, items.kind FROM users u CROSS JOIN LATERAL (`+notificationItems+`) items
			WHERE u.id = $1 AND items.unread AND `+siteNotificationAllowed+`
		), marked_replies AS (
			UPDATE reply_notifications SET read_at = now() WHERE recipient_id = $1 AND read_at IS NULL
			AND post_id IN (SELECT id FROM visible WHERE kind IN ('reply','mention'))
		), marked_messages AS (
			UPDATE private_messages SET notification_read_at = now() WHERE recipient_id = $1
			AND notification_read_at IS NULL AND id IN (SELECT id FROM visible WHERE kind = 'message')
		), marked_tips AS (
			UPDATE post_tips SET read_at = now() WHERE recipient_id = $1 AND read_at IS NULL
			AND id IN (SELECT id FROM visible WHERE kind = 'tip')
		), marked_enhancements AS (
			UPDATE post_enhancement_members SET read_at = now() WHERE user_id = $1 AND read_at IS NULL
			AND id IN (SELECT id FROM visible WHERE kind IN ('lottery', 'redpacket'))
		), marked_likes AS (
			UPDATE member_like_notifications SET read_at = now() WHERE recipient_id = $1 AND read_at IS NULL
			AND id IN (SELECT id FROM visible WHERE kind = 'like')
		), marked_trust AS (
			UPDATE trust_level_changes SET read_at = now() WHERE user_id = $1 AND read_at IS NULL
			AND id IN (SELECT id FROM visible WHERE kind = 'trust')
		), marked_security AS (
			UPDATE member_security_notifications SET read_at = now() WHERE user_id = $1 AND read_at IS NULL
			AND id IN (SELECT id FROM visible WHERE kind = 'security')
		), marked_verifications AS (
			UPDATE verification_notifications SET read_at = now() WHERE user_id = $1 AND read_at IS NULL
			AND id IN (SELECT id FROM visible WHERE kind = 'verification')
		), marked_checkins AS (
			UPDATE daily_checkins SET notification_read_at = now() WHERE user_id = $1 AND notification_at IS NOT NULL AND notification_read_at IS NULL
			AND checkin_day - DATE '0001-01-01' + 1 IN (SELECT id FROM visible WHERE kind = 'checkin')
		), marked_follows AS (
			UPDATE user_follow_notifications SET read_at = now() WHERE followed_id = $1 AND read_at IS NULL
			AND id IN (SELECT id FROM visible WHERE kind = 'follower')
		), marked_legacy AS (
			UPDATE legacy_member_notifications SET read_at = now() WHERE recipient_id = $1 AND read_at IS NULL
			AND id IN (SELECT id FROM visible WHERE kind = 'legacy')
		), marked_nodes AS (
			INSERT INTO node_notice_reads (notice_id, user_id) SELECT id, $1 FROM visible WHERE kind = 'node'
			ON CONFLICT DO NOTHING
		)
		UPDATE badge_grants SET read_at = now() WHERE user_id = $1 AND read_at IS NULL
		AND id IN (SELECT id FROM visible WHERE kind = 'badge')
	`, actor.ID); err != nil {
		app.databaseError(w, r, err)
		return
	}
	if r.Header.Get("Accept") == "application/json" {
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	seeOther(w, r, notificationsPath)
}

func (app *web) openLegacyNotification(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	id := parseAdminNodeID(r.PathValue("id"))
	var topicID int64
	var position, kind int
	var sender string
	err := app.store.pool.QueryRow(r.Context(), `WITH target AS (
		SELECT old.id, old.kind, CASE WHEN n.id IS NOT NULL AND (old.post_id IS NULL OR p.id IS NOT NULL) THEN t.id END AS topic_id,
			CASE WHEN n.id IS NOT NULL THEN p.position END AS position, sender.username`+legacyNotificationSource+visibleLegacyNotifications+`
		AND old.recipient_id = $1 AND old.id = $2
	), marked AS (
		UPDATE legacy_member_notifications old SET read_at = now()
		FROM target WHERE old.id = target.id AND old.read_at IS NULL
	)
	SELECT COALESCE(topic_id, 0), COALESCE(position, 1), kind, COALESCE(username, '') FROM target`, actor.ID, id).Scan(&topicID, &position, &kind, &sender)
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	links := currentSite(r).Links
	switch {
	case topicID != 0:
		seeOther(w, r, links.ReplyLocation(topicID, position))
	case kind == 4 && sender != "":
		seeOther(w, r, links.UserPath(sender))
	case kind == 5 || kind == 6:
		seeOther(w, r, links.UserPath(actor.Username))
	case kind == 7:
		seeOther(w, r, pointHistoryPath)
	default:
		seeOther(w, r, notificationsPath)
	}
}

func (app *web) openLikeNotification(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	id := parseAdminNodeID(r.PathValue("id"))
	var topicID int64
	var position int
	err := app.store.pool.QueryRow(r.Context(), `WITH target AS (
		SELECT l.id, p.topic_id, p.position`+likeNotificationSource+visibleLikeNotifications+`
		AND l.recipient_id = $1 AND l.id = $2
	), marked AS (
		UPDATE member_like_notifications l SET read_at = now()
		FROM target WHERE l.id = target.id AND l.read_at IS NULL
	)
	SELECT topic_id, position FROM target`, actor.ID, id).Scan(&topicID, &position)
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	seeOther(w, r, currentSite(r).Links.ReplyLocation(topicID, position))
}

func (app *web) openRedpacketNotification(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	id := parseAdminNodeID(r.PathValue("id"))
	err := app.store.pool.QueryRow(r.Context(), `UPDATE post_enhancement_members SET read_at = COALESCE(read_at, now())
		WHERE id = $1 AND user_id = $2 AND packet_notification_at IS NOT NULL RETURNING id`, id, actor.ID).Scan(&id)
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	seeOther(w, r, pointHistoryPath)
}

func (app *web) openCheckInNotification(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	id := parseAdminNodeID(r.PathValue("id"))
	err := app.store.pool.QueryRow(r.Context(), `UPDATE daily_checkins SET notification_read_at = COALESCE(notification_read_at, now())
		WHERE user_id = $1 AND notification_at IS NOT NULL AND (checkin_day - DATE '0001-01-01')::bigint + 1 = $2 RETURNING $2::bigint`, actor.ID, id).Scan(&id)
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	seeOther(w, r, pointHistoryPath)
}

func (app *web) openTrustNotification(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	id := parseAdminNodeID(r.PathValue("id"))
	err := app.store.pool.QueryRow(r.Context(), `UPDATE trust_level_changes SET read_at = COALESCE(read_at, now())
		WHERE id = $1 AND user_id = $2 AND notify AND level <> previous_level RETURNING id`, id, actor.ID).Scan(&id)
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	seeOther(w, r, currentSite(r).Links.UserPath(actor.Username))
}

func (app *web) openFollowNotification(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	id := parseAdminNodeID(r.PathValue("id"))
	var username string
	err := app.store.pool.QueryRow(r.Context(), `UPDATE user_follow_notifications f SET read_at = COALESCE(f.read_at, now())
		FROM users author WHERE f.id = $1 AND f.followed_id = $2 AND author.id = f.follower_id
		AND author.account_closed_at IS NULL RETURNING author.username`, id, actor.ID).Scan(&username)
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	seeOther(w, r, currentSite(r).Links.UserPath(username))
}

func (app *web) openSecurityNotification(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	id := parseAdminNodeID(r.PathValue("id"))
	err := app.store.pool.QueryRow(r.Context(), `UPDATE member_security_notifications SET read_at = COALESCE(read_at, now())
		WHERE id = $1 AND user_id = $2 RETURNING id`, id, actor.ID).Scan(&id)
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	seeOther(w, r, memberSettingsPath)
}

func recordMemberSecurityNotification(ctx context.Context, tx pgx.Tx, userID int64, title string) error {
	_, err := tx.Exec(ctx, `WITH recorded AS (
		INSERT INTO member_security_notifications (user_id, title) VALUES ($1, $2) RETURNING user_id
	)
	INSERT INTO member_notification_mail_state (user_id) SELECT user_id FROM recorded
	ON CONFLICT (user_id) DO NOTHING`, userID, title)
	return err
}

func (app *web) openTipNotification(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	id := parseAdminNodeID(r.PathValue("id"))
	err := app.store.pool.QueryRow(r.Context(), `UPDATE post_tips SET read_at = COALESCE(read_at, now())
		WHERE id = $1 AND recipient_id = $2 RETURNING id`, id, actor.ID).Scan(&id)
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	seeOther(w, r, tip.ReceiptPath+"/"+strconv.FormatInt(id, 10))
}

func (app *web) openPrivateNotification(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	id := parseAdminNodeID(r.PathValue("id"))
	var conversationID int64
	var latest bool
	err := app.store.pool.QueryRow(r.Context(), `UPDATE private_messages m SET notification_read_at = COALESCE(m.notification_read_at, now())
		FROM private_conversations c WHERE m.id = $1 AND m.recipient_id = $2 AND c.id = m.conversation_id AND `+messages.NotificationVisible+`
		RETURNING c.id, c.last_message_id = m.id`, id, actor.ID).Scan(&conversationID, &latest)
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	if r.Header.Get("Accept") == "application/json" {
		writePrivatePanel(w, map[string]string{"conversation": panelID(conversationID), "message": panelID(id)})
		return
	}
	if latest {
		seeOther(w, r, messages.ConversationPath(conversationID)+"#message-"+strconv.FormatInt(id, 10))
		return
	}
	seeOther(w, r, messages.MessageLocation(conversationID, id))
}
