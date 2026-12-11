package web

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"nextbuf/internal/forum/trust"
)

var errTrustPermission = errors.New("trust level does not permit this action")

type trustPolicy struct {
	level        int
	isAdmin      bool
	backend      bool
	groupID      int64
	patrol       string
	silenced     bool
	suspended    bool
	registered   *time.Time
	override     *trust.Rules
	postInterval int
	editMinutes  int
}

func lockTrustPolicy(ctx context.Context, tx pgx.Tx, id int64) (trustPolicy, error) {
	var policy trustPolicy
	err := tx.QueryRow(ctx, `SELECT u.trust_level, u.is_admin, g.backend, g.id, g.patrol, u.registered_at, ts.settings,
		COALESCE(u.silenced_until > now(), false), u.account_closed_at IS NOT NULL OR COALESCE(u.suspended_until > now(), false),
		COALESCE((ss.time_settings->>'post_interval')::int, $2), COALESCE((ss.time_settings->>'edit_minutes')::int, $3)
		FROM users u JOIN admin_groups g ON g.id = u.admin_group_id LEFT JOIN trust_settings ts ON ts.level = u.trust_level
		LEFT JOIN site_settings ss ON ss.singleton
		WHERE u.id = $1 FOR NO KEY UPDATE OF u FOR SHARE OF g`, id, defaultPostInterval, defaultEditMinutes).
		Scan(&policy.level, &policy.isAdmin, &policy.backend, &policy.groupID, &policy.patrol, &policy.registered, &policy.override, &policy.silenced, &policy.suspended,
			&policy.postInterval, &policy.editMinutes)
	return policy, err
}

func (p trustPolicy) canManageForum() bool {
	return !p.suspended && (p.isAdmin || p.backend && !p.silenced)
}

func (p trustPolicy) canPatrol(ctx context.Context, tx pgx.Tx, nodeID int64) (bool, error) {
	if p.suspended || !p.isAdmin && p.silenced {
		return false, nil
	}
	if p.isAdmin || p.patrol == "all" {
		return true, nil
	}
	if p.patrol != "nodes" {
		return false, nil
	}
	var allowed bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM admin_group_nodes WHERE group_id = $1 AND node_id = $2)`, p.groupID, nodeID).Scan(&allowed)
	return allowed, err
}

type trustRateError struct {
	message string
}

func (e *trustRateError) Error() string { return e.message }

// The caller writes the action in the same transaction before checking the count.
func checkActionLimit(ctx context.Context, tx pgx.Tx, id int64, limit int, kind string) error {
	if limit == 0 {
		return nil
	}
	query, label := `SELECT 1 FROM forum_events WHERE actor_id = $1 AND event_type = 'post_liked'
		AND created_at > now() - interval '24 hours' LIMIT $2`, "点赞"
	period := "最近 24 小时"
	switch kind {
	case "report":
		query, label = `SELECT 1 FROM post_reports WHERE reporter_id = $1 AND created_at > now() - interval '24 hours'
			UNION ALL SELECT 1 FROM node_reports WHERE reporter_id = $1 AND created_at > now() - interval '24 hours' LIMIT $2`, "举报"
	case "edit":
		query, label = `SELECT 1 FROM forum_events WHERE actor_id = $1 AND event_type IN ('topic_edited', 'post_edited')
			AND created_at >= date_trunc('day', now(), 'UTC') LIMIT $2`, "编辑"
		period = "今天"
	}
	var count int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM (`+query+`) AS recent`, id, limit+1).Scan(&count); err != nil {
		return err
	}
	if count > limit {
		return &trustRateError{fmt.Sprintf("已达到%s的%s上限（%d 次）。", period, label, limit)}
	}
	return nil
}

func (p trustPolicy) checkPublish(ctx context.Context, tx pgx.Tx, id int64, reply bool) error {
	if p.suspended || p.silenced {
		return errTrustPermission
	}
	if p.isAdmin {
		return nil
	}
	rules := trust.ForLevel(p.level, p.override)
	cooldown, daily, firstDay := rules.TopicCooldown, rules.DailyTopics, rules.FirstDayTopics
	query := `SELECT created_at FROM topics WHERE author_id = $1 AND deleted_at IS NULL AND created_at > $2 ORDER BY created_at DESC LIMIT $3`
	label := "发布主题"
	if reply {
		cooldown, daily, firstDay = rules.ReplyCooldown, rules.DailyReplies, rules.FirstDayReplies
		query = `SELECT p.created_at FROM posts p JOIN topics t ON t.id = p.topic_id
			WHERE p.author_id = $1 AND p.position > 1 AND t.deleted_at IS NULL AND p.created_at > $2
			ORDER BY p.created_at DESC LIMIT $3`
		label = "回复"
	}
	cooldown = timeRule(cooldown, p.postInterval)
	now := time.Now()
	if p.registered != nil && now.Sub(*p.registered) < 24*time.Hour {
		daily = firstDayLimit(daily, firstDay)
	}
	if cooldown == 0 && daily == 0 {
		return nil
	}
	since := now.Add(-24 * time.Hour)
	if daily == 0 {
		since = now.Add(-time.Duration(cooldown) * time.Second)
	}
	var latest *time.Time
	var count int
	if err := tx.QueryRow(ctx, `SELECT max(created_at), count(*) FROM (`+query+`) AS recent`, id, since, max(1, daily)).Scan(&latest, &count); err != nil {
		return err
	}
	if daily > 0 && count >= daily {
		return &trustRateError{fmt.Sprintf("已达到最近 24 小时的%s上限（%d 次）。", label, daily)}
	}
	if latest != nil {
		remaining := time.Duration(cooldown)*time.Second - now.Sub(*latest)
		if remaining > 0 {
			return &trustRateError{fmt.Sprintf("请等待 %d 秒后再%s。", (remaining+time.Second-1)/time.Second, label)}
		}
	}
	return nil
}

func firstDayLimit(daily, firstDay int) int {
	if firstDay > 0 && (daily == 0 || firstDay < daily) {
		return firstDay
	}
	return daily
}
