package web

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"nextbuf/internal/forum/mail"
)

const memberEmailMinutes = 30

var (
	errMemberEmailToken = registrationIssue{"email", "验证链接无效、已过期或已使用，请重新发送验证邮件。", http.StatusGone}
	errMemberEmailUsed  = registrationIssue{"email", "此邮箱已被其他会员使用或正在等待注册验证。", http.StatusConflict}
	errMemberEmailMail  = registrationIssue{"email", "验证邮件暂时无法发送，请稍后重试。", http.StatusServiceUnavailable}
)

func (app *web) memberEmailPreview(ctx context.Context, id int64, token string, form *memberAccountView) error {
	form.Dialog = "email"
	if !activationToken.MatchString(token) {
		form.Error = errMemberEmailToken.message
		return nil
	}
	digest := sha256.Sum256([]byte(token))
	err := app.store.pool.QueryRow(ctx, `SELECT email FROM pending_member_emails
		WHERE user_id = $1 AND token_hash = $2 AND expires_at > now()`, id, digest[:]).Scan(&form.VerifyEmail)
	if errors.Is(err, pgx.ErrNoRows) {
		form.Error = errMemberEmailToken.message
		return nil
	}
	form.VerifyToken = token
	return err
}

func (app *web) updateMemberEmail(w http.ResponseWriter, r *http.Request, actor sessionUser, action string) {
	var err error
	saved := "email"
	if action == "email-verify" {
		err = app.confirmMemberEmail(r, actor)
	} else {
		err = app.sendMemberEmail(r, actor)
		saved = "email-sent"
	}
	if err != nil {
		var pgError *pgconn.PgError
		if errors.As(err, &pgError) && pgError.Code == "23505" && pgError.ConstraintName == "users_email_key" {
			err = errMemberEmailUsed
		}
		app.memberAccountError(w, r, actor, memberAccountView{Dialog: "email"}, err)
		return
	}
	seeOther(w, r, memberSettingsPath+"?saved="+saved)
}

func (app *web) sendMemberEmail(r *http.Request, actor sessionUser) error {
	ctx := r.Context()
	site := currentSite(r)
	email := strings.ToLower(strings.TrimSpace(r.PostForm.Get("email")))
	if email == "" || len(email) > 254 {
		return registrationIssue{"email", "请输入有效的邮箱地址。", http.StatusUnprocessableEntity}
	}
	mailer, err := app.activeMailer(ctx)
	if err != nil {
		return err
	}
	if mailer == nil || site.Origin == "" {
		return errMemberEmailMail
	}
	token := rand.Text()
	digest := sha256.Sum256([]byte(token))
	kind, _ := mail.FindKind("change")
	template, err := app.store.loadMailTemplate(ctx, kind)
	if err != nil {
		return err
	}
	vars := mailVariables(site, actor.Name)
	vars["verification_url"] = site.Origin + memberSettingsPath + "?" + url.Values{"verify-email": {token}}.Encode()
	vars["expires_in_minutes"] = strconv.Itoa(memberEmailMinutes)
	message, err := kind.Render(template, vars)
	if err != nil {
		return errMemberEmailMail
	}
	err = app.verifyMemberAccount(r, actor, func(tx pgx.Tx, _, _, _ bool) error {
		if err := checkMemberEmail(ctx, tx, actor.ID, email); err != nil {
			return err
		}
		result, err := tx.Exec(ctx, `INSERT INTO pending_member_emails (user_id, email, token_hash, expires_at)
			VALUES ($1, $2, $3, statement_timestamp() + make_interval(mins => $4))
			ON CONFLICT (user_id) DO UPDATE SET email = EXCLUDED.email, token_hash = EXCLUDED.token_hash,
			expires_at = EXCLUDED.expires_at, requested_at = EXCLUDED.requested_at
			WHERE pending_member_emails.requested_at <= statement_timestamp() - interval '60 seconds'`, actor.ID, email, digest[:], memberEmailMinutes)
		if err == nil && result.RowsAffected() == 0 {
			return registrationMailCooldown
		}
		return err
	})
	if err != nil {
		return err
	}
	if err := mailer.Send(ctx, email, message); err != nil {
		slog.WarnContext(ctx, "member email verification delivery failed")
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 4*time.Second)
		defer cancel()
		if _, err := app.store.pool.Exec(cleanup, `DELETE FROM pending_member_emails WHERE user_id = $1 AND token_hash = $2`, actor.ID, digest[:]); err != nil {
			slog.WarnContext(cleanup, "member email verification cleanup failed")
		}
		return errMemberEmailMail
	}
	return nil
}

func checkMemberEmail(ctx context.Context, tx pgx.Tx, id int64, email string) error {
	// Use the registration lock so claiming an address or Gmail alias serializes
	// with registration, even when the exact address differs.
	var settings registrationSettings
	if err := tx.QueryRow(ctx, `SELECT registration_settings FROM site_settings WHERE singleton FOR NO KEY UPDATE`).Scan(&settings); err != nil {
		return err
	}
	issues := make(map[string]string)
	settings.validateEmail(email, issues)
	if issue := issues["email"]; issue != "" {
		return registrationIssue{"email", issue, http.StatusUnprocessableEntity}
	}
	var alias *string
	if settings.GmailUnique {
		alias = gmailKey(email)
	}
	var unavailable bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE (email = $2 OR gmail_key = $3)
		AND (id <> $1 OR (email = $2 AND email_verified_at IS NOT NULL))) OR EXISTS
		(SELECT 1 FROM pending_registrations WHERE (email = $2 OR gmail_key = $3) AND expires_at > now())`, id, email, alias).Scan(&unavailable)
	if err == nil && unavailable {
		return errMemberEmailUsed
	}
	return err
}

func (app *web) confirmMemberEmail(r *http.Request, actor sessionUser) error {
	ctx := r.Context()
	token := r.PostForm.Get("token")
	if !activationToken.MatchString(token) {
		return errMemberEmailToken
	}
	digest := sha256.Sum256([]byte(token))
	var previous string
	err := pgx.BeginFunc(ctx, app.store.pool, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT COALESCE(CASE WHEN email_verified_at IS NOT NULL THEN email END, '') FROM users
			WHERE id = $1 AND account_closed_at IS NULL AND (suspended_until > now()) IS NOT TRUE FOR NO KEY UPDATE`, actor.ID).Scan(&previous)
		if errors.Is(err, pgx.ErrNoRows) {
			return errMemberSession
		}
		if err != nil {
			return err
		}
		var email string
		err = tx.QueryRow(ctx, `SELECT p.email FROM pending_member_emails p JOIN auth_sessions s ON s.user_id = p.user_id
			WHERE p.user_id = $1 AND p.token_hash = $2 AND s.token_hash = $3 AND p.expires_at > now() AND s.expires_at > now()
			FOR UPDATE OF s`, actor.ID, digest[:], sessionDigest(r)).Scan(&email)
		if errors.Is(err, pgx.ErrNoRows) {
			return errMemberEmailToken
		}
		if err != nil {
			return err
		}
		if err := checkMemberEmail(ctx, tx, actor.ID, email); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE users SET email = $2, gmail_key = $3, email_verified_at = statement_timestamp(), legacy_recovery_email_hash = NULL
			WHERE id = $1`, actor.ID, email, gmailKey(email)); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM pending_member_emails WHERE user_id = $1`, actor.ID); err != nil {
			return err
		}
		return recordMemberSecurityNotification(ctx, tx, actor.ID, "账号邮箱已更新")
	})
	if err == nil && previous != "" {
		app.notifyMemberEmailChange(ctx, currentSite(r), actor.Name, previous)
	}
	return err
}

func (app *web) notifyMemberEmailChange(ctx context.Context, site siteSettings, name, previous string) {
	mailer, err := app.activeMailer(ctx)
	if err != nil || mailer == nil {
		return
	}
	kind, _ := mail.FindKind("change-complete")
	template, err := app.store.loadMailTemplate(ctx, kind)
	if err != nil {
		return
	}
	message, err := kind.Render(template, mailVariables(site, name))
	if err == nil {
		err = mailer.Send(ctx, previous, message)
	}
	if err != nil {
		slog.WarnContext(ctx, "member email change notification failed")
	}
}
