package web

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nextbuf/internal/forum/mail"
	"nextbuf/internal/forum/topics"
)

const notificationMailBatch = 24

func RunMemberNotificationMail(ctx context.Context, pool *pgxpool.Pool) {
	app := &web{store: store{pool: pool}, registrationMail: mail.FromEnvironment()}
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		if err := app.deliverMemberNotificationMail(ctx); err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "process member notification mail", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (app *web) deliverMemberNotificationMail(ctx context.Context) error {
	mailer, err := app.activeMailer(ctx)
	if err != nil || mailer == nil {
		return err
	}
	site, err := app.store.siteSettings(ctx, false, false)
	if err != nil || site.Origin == "" {
		return err
	}
	rows, err := app.store.pool.Query(ctx, `SELECT s.user_id FROM member_notification_mail_state s JOIN users u ON u.id = s.user_id
		WHERE s.next_attempt_at <= now() AND u.email_verified_at IS NOT NULL AND u.account_closed_at IS NULL
		AND (u.suspended_until > now()) IS NOT TRUE AND NOT u.is_bot
		AND (s.enabled_at IS NOT NULL OR EXISTS (
			SELECT 1 FROM member_security_notifications n WHERE n.user_id = u.id AND n.created_at > now() - interval '7 days'
			AND NOT EXISTS (SELECT 1 FROM member_notification_mail_deliveries d WHERE (d.user_id, d.kind, d.notification_id) = (u.id, 'security', n.id))
		)) ORDER BY s.next_attempt_at, s.user_id LIMIT 100`)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := app.sendMemberNotificationBatch(ctx, mailer, site, id); err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "deliver member notification mail", "user", id, "error", err)
		}
	}
	return ctx.Err()
}

func (app *web) sendMemberNotificationBatch(ctx context.Context, mailer *mail.Mailer, site siteSettings, id int64) error {
	return pgx.BeginFunc(ctx, app.store.pool, func(tx pgx.Tx) error {
		var email string
		var prefs memberPreferences
		var enabledAt, lastBatch, lastDigest *time.Time
		var now time.Time
		err := tx.QueryRow(ctx, `SELECT COALESCE(u.email, ''), u.member_preferences, s.enabled_at, s.last_batch_at, s.last_digest_at, now()
			FROM member_notification_mail_state s JOIN users u ON u.id = s.user_id
			WHERE s.user_id = $1 AND s.next_attempt_at <= now() AND u.email_verified_at IS NOT NULL AND u.account_closed_at IS NULL
			AND (u.suspended_until > now()) IS NOT TRUE AND NOT u.is_bot FOR UPDATE OF s SKIP LOCKED`, id).
			Scan(&email, &prefs, &enabledAt, &lastBatch, &lastDigest, &now)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if !mail.ValidMailbox(email) {
			return nil
		}
		nextAttempt := now.Add(30 * time.Second)
		quiet := memberNotificationsQuiet(prefs, site.Time.local(now))
		ordinaryDue := enabledAt != nil && !quiet && memberMailBatchDue(now, *enabledAt, lastBatch, prefs.NotificationEmailFrequency)
		notifications, err := queuedMemberNotificationMail(ctx, tx, id, prefs, enabledAt, ordinaryDue)
		if err != nil {
			return err
		}
		digest := enabledAt != nil && !quiet && memberDigestDue(now, *enabledAt, lastDigest, prefs.NotificationEmailDigest)
		var popular []string
		if digest {
			popular, err = notificationDigestTopics(ctx, tx, id)
			if err != nil {
				return err
			}
		}
		if len(notifications)+len(popular) > 0 {
			message := formatMemberNotificationMail(site, notifications, popular)
			if err := mailer.Send(ctx, email, message); err != nil {
				slog.WarnContext(ctx, "member notification SMTP failure", "user", id, "error", err)
				_, err = tx.Exec(ctx, `UPDATE member_notification_mail_state SET next_attempt_at = $2 WHERE user_id = $1`, id, now.Add(5*time.Minute))
				return err
			}
			for _, item := range notifications {
				if _, err := tx.Exec(ctx, `INSERT INTO member_notification_mail_deliveries (user_id, kind, notification_id)
					VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`, id, item.Kind, item.ID); err != nil {
					return err
				}
			}
		}
		ordinarySent := false
		for _, item := range notifications {
			if item.Kind != "security" {
				ordinarySent = true
				break
			}
		}
		batchFinished := ordinarySent && len(notifications) < notificationMailBatch
		_, err = tx.Exec(ctx, `UPDATE member_notification_mail_state SET next_attempt_at = $2,
			last_digest_at = CASE WHEN $3 THEN now() ELSE last_digest_at END,
			last_batch_at = CASE WHEN $4 THEN now() ELSE last_batch_at END WHERE user_id = $1`, id, nextAttempt, digest, batchFinished)
		return err
	})
}

func memberNotificationsQuiet(prefs memberPreferences, local time.Time) bool {
	if !boolPreference(prefs.NotificationQuietHours, false) {
		return false
	}
	start := notificationQuietTime(prefs.NotificationQuietStart, "22:00")
	end := notificationQuietTime(prefs.NotificationQuietEnd, "08:00")
	value := local.Format("15:04")
	if start <= end {
		return value >= start && value < end
	}
	return value >= start || value < end
}

func memberDigestDue(now, enabledAt time.Time, lastDigest *time.Time, frequency string) bool {
	if lastDigest != nil && lastDigest.After(enabledAt) {
		enabledAt = *lastDigest
	}
	switch frequency {
	case "daily":
		return now.Sub(enabledAt) >= 24*time.Hour
	case "weekly":
		return now.Sub(enabledAt) >= 7*24*time.Hour
	}
	return false
}

func memberMailBatchDue(now, enabledAt time.Time, lastBatch *time.Time, frequency string) bool {
	if lastBatch != nil && lastBatch.After(enabledAt) {
		enabledAt = *lastBatch
	}
	switch frequency {
	case "hourly":
		return now.Sub(enabledAt) >= time.Hour
	case "daily":
		return now.Sub(enabledAt) >= 24*time.Hour
	}
	return true
}

func queuedMemberNotificationMail(ctx context.Context, tx pgx.Tx, id int64, prefs memberPreferences, enabledAt *time.Time, ordinaryDue bool) ([]memberNotification, error) {
	rows, err := tx.Query(ctx, `SELECT items.id, items.kind, items.title, items.author, items.created_at, items.unread, items.username, items.avatar_key, items.preference
		FROM users u CROSS JOIN LATERAL (`+notificationItems+`) items
		WHERE u.id = $1 AND items.kind <> 'legacy' AND items.created_at > now() - interval '7 days' AND NOT EXISTS (
			SELECT 1 FROM member_notification_mail_deliveries d WHERE (d.user_id, d.kind, d.notification_id) = (u.id, items.kind, items.id)
		) AND (items.preference = 'security' OR (
			$3::boolean AND items.created_at >= $2::timestamptz
			AND u.member_preferences->'notification_email' = 'true'::jsonb
			AND u.member_preferences #> ARRAY['notification_channels', items.preference, 'email'] = 'true'::jsonb
			AND (NOT $4::boolean OR items.unread OR NOT `+siteNotificationAllowed+`)
		)) ORDER BY (items.preference = 'security') DESC, items.created_at, items.kind, items.id LIMIT $5`,
		id, enabledAt, ordinaryDue, boolPreference(prefs.NotificationBrowseSuppress, true), notificationMailBatch)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[memberNotification])
}

func notificationDigestTopics(ctx context.Context, tx pgx.Tx, id int64) ([]string, error) {
	rows, err := tx.Query(ctx, `SELECT t.title FROM topics t JOIN nodes n ON n.id = t.node_id WHERE `+topics.PublicFilter+`
		AND t.last_activity_at > now() - interval '7 days'
		AND NOT EXISTS (SELECT 1 FROM user_blocks WHERE (user_id, blocked_id) IN (($1, t.author_id), (t.author_id, $1)))
		AND NOT EXISTS (SELECT 1 FROM user_node_blocks WHERE user_id = $1 AND node_id = n.id)
		AND NOT EXISTS (SELECT 1 FROM topic_notification_preferences WHERE user_id = $1 AND topic_id = t.id AND level = 'muted')
		ORDER BY t.reply_count DESC, t.last_activity_at DESC, t.id DESC LIMIT 5`, id)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func formatMemberNotificationMail(site siteSettings, items []memberNotification, popular []string) mail.Message {
	var text strings.Builder
	subject := "论坛通知"
	if len(popular) > 0 {
		subject = "论坛精选摘要"
		text.WriteString("近期热门主题\n")
		for _, title := range popular {
			text.WriteString("• " + title + "\n")
		}
		text.WriteString(site.Origin + "/hot\n\n")
	}
	for _, item := range items {
		if item.Kind == "security" {
			text.WriteString("• 安全提醒：" + item.Title + "\n")
		} else {
			// Mail only links to the authenticated inbox. Private message bodies stay there.
			text.WriteString("• " + item.Title + "\n")
		}
	}
	text.WriteString("\n查看通知 " + site.Origin + notificationsPath + "\n")
	text.WriteString("通知设置 " + site.Origin + memberNotificationsPath)
	return mail.Message{Subject: subject, Text: text.String()}
}
