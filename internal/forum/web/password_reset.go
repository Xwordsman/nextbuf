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
	"golang.org/x/crypto/bcrypt"

	"nextbuf/internal/forum/mail"
)

const (
	forgotPasswordPath  = "/forgot-password"
	resetPasswordPath   = "/reset-password"
	passwordResetMinute = 30
)

type passwordResetForm struct {
	Email, Token string
	MailSent     bool
}

func (app *web) forgotPassword(w http.ResponseWriter, r *http.Request) {
	data := view{Kind: "forgot-password", Title: "找回密码"}
	site := currentSite(r)
	data.Form.Errors = make(map[string]string)
	data.Form.Next = loginDestination(r.URL.Query().Get("next"), site.Links)
	if site.Security.Captcha == "all" {
		data.Form.CaptchaKey = app.captcha.siteKey
	}
	if r.Method != http.MethodPost {
		app.render(w, r, http.StatusOK, data)
		return
	}
	if !parseForm(w, r) {
		data.Form.Errors["form"] = "无法读取表单，请重新填写后提交。"
		app.render(w, r, http.StatusBadRequest, data)
		return
	}
	data.Form.Next = loginDestination(r.PostForm.Get("next"), site.Links)
	email := strings.ToLower(strings.TrimSpace(r.PostForm.Get("email")))
	if !mail.ValidMailbox(email) {
		data.Form.Errors["form"] = "请输入有效的邮箱地址。"
		app.render(w, r, http.StatusUnprocessableEntity, data)
		return
	}
	data.PasswordReset.Email = email
	if site.Security.Captcha == "all" && !app.verifyCaptcha(r, &data.Form, "forgot_password") {
		app.render(w, r, http.StatusUnprocessableEntity, data)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	mailer, err := app.activeMailer(ctx)
	if err != nil || mailer == nil || site.Origin == "" {
		data.Form.Errors["form"] = "邮件找回暂时不可用，请稍后重试或联系社区管理员。"
		app.render(w, r, http.StatusServiceUnavailable, data)
		return
	}
	ip := app.clientIP(r)
	if !ip.IsValid() {
		data.Form.Errors["form"] = "无法识别请求来源，请稍后重试。"
		app.render(w, r, http.StatusBadRequest, data)
		return
	}
	if err := app.store.countPasswordResetRequest(ctx, "ip:"+ip.String()); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			data.Form.Errors["form"] = "请求过于频繁，请稍后再试。"
			app.render(w, r, http.StatusTooManyRequests, data)
		} else {
			app.databaseError(w, r, err)
		}
		return
	}
	select {
	case app.passwordResetMail <- struct{}{}:
		// Do the account lookup and SMTP delivery independently of the response.
		go app.sendPasswordReset(context.WithoutCancel(ctx), mailer, site, email)
	default:
		data.Form.Errors["form"] = "邮件服务繁忙，请稍后重试。"
		app.render(w, r, http.StatusServiceUnavailable, data)
		return
	}
	data.PasswordReset = passwordResetForm{MailSent: true}
	data.Form.CaptchaKey = ""
	app.render(w, r, http.StatusOK, data)
}

func (s store) countPasswordResetRequest(ctx context.Context, subject string) error {
	var count int
	return s.pool.QueryRow(ctx, `WITH expired AS (
		DELETE FROM auth_attempts WHERE (scope, subject) IN (
			SELECT scope, subject FROM auth_attempts WHERE scope = 'password-reset' AND subject <> $1
			AND expires_at <= statement_timestamp() ORDER BY expires_at LIMIT 16 FOR UPDATE SKIP LOCKED
		)
	)
	INSERT INTO auth_attempts (scope, subject, failures, expires_at)
	VALUES ('password-reset', $1, 1, statement_timestamp() + interval '15 minutes')
	ON CONFLICT (scope, subject) DO UPDATE SET
		failures = CASE WHEN auth_attempts.expires_at <= statement_timestamp() THEN 1 ELSE auth_attempts.failures + 1 END,
		expires_at = CASE WHEN auth_attempts.expires_at <= statement_timestamp() THEN EXCLUDED.expires_at ELSE auth_attempts.expires_at END
	WHERE auth_attempts.expires_at <= statement_timestamp() OR auth_attempts.failures < 10
	RETURNING failures`, subject).Scan(&count)
}

const passwordResetAccount = trustedAccountEmail + `
	AND u.password_hash IS NOT NULL
	AND u.account_closed_at IS NULL AND NOT u.is_bot AND (u.suspended_until > statement_timestamp()) IS NOT TRUE
	AND ($2 OR g.backend)`

func (app *web) sendPasswordReset(parent context.Context, mailer *mail.Mailer, site siteSettings, email string) {
	defer func() { <-app.passwordResetMail }()
	ctx, cancel := context.WithTimeout(parent, 12*time.Second)
	defer cancel()
	token := rand.Text()
	digest := sha256.Sum256([]byte(token))
	var name string
	err := pgx.BeginFunc(ctx, app.store.pool, func(tx pgx.Tx) error {
		var id int64
		err := tx.QueryRow(ctx, `SELECT u.id, u.display_name FROM users u JOIN admin_groups g ON g.id = u.admin_group_id
			WHERE u.email = $1 AND `+passwordResetAccount+` FOR NO KEY UPDATE OF u`, email, site.Open).Scan(&id, &name)
		if err != nil {
			return err
		}
		result, err := tx.Exec(ctx, `INSERT INTO pending_password_resets
			(token_hash, user_id, email, email_verified_at, credential_hash, expires_at)
			SELECT $1, u.id, u.email, u.email_verified_at, sha256(convert_to(u.password_hash, 'UTF8')),
				statement_timestamp() + make_interval(mins => $3)
			FROM users u WHERE u.id = $2 AND NOT EXISTS (SELECT FROM pending_password_resets
				WHERE user_id = u.id AND requested_at > statement_timestamp() - interval '60 seconds')`, digest[:], id, passwordResetMinute)
		if err != nil {
			return err
		}
		if result.RowsAffected() == 0 {
			return pgx.ErrNoRows
		}
		_, err = tx.Exec(ctx, `DELETE FROM pending_password_resets WHERE token_hash IN (
			SELECT token_hash FROM pending_password_resets WHERE expires_at <= statement_timestamp()
			ORDER BY expires_at LIMIT 16 FOR UPDATE SKIP LOCKED)`)
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return
	}
	if err != nil {
		slog.ErrorContext(ctx, "store password reset request", "error", err)
		return
	}
	vars := mailVariables(site, name)
	vars["reset_url"] = site.Origin + resetPasswordPath + "?" + url.Values{"token": {token}}.Encode()
	vars["expires_in_minutes"] = strconv.Itoa(passwordResetMinute)
	app.sendPasswordResetMail(ctx, mailer, "reset", email, vars)
}

func (app *web) sendPasswordResetMail(ctx context.Context, mailer *mail.Mailer, key, email string, vars map[string]string) {
	kind, _ := mail.FindKind(key)
	template, err := app.store.loadMailTemplate(ctx, kind)
	if err == nil {
		var message mail.Message
		message, err = kind.Render(template, vars)
		if err == nil {
			err = mailer.Send(ctx, email, message)
		}
	}
	if err != nil {
		slog.WarnContext(ctx, "password reset mail failed", "kind", key)
	}
}

const passwordResetLookup = `SELECT u.id, u.email, u.display_name
	FROM pending_password_resets p JOIN users u ON u.id = p.user_id JOIN admin_groups g ON g.id = u.admin_group_id
	WHERE p.token_hash = $1 AND p.expires_at > statement_timestamp() AND p.email = u.email
	AND p.email_verified_at IS NOT DISTINCT FROM u.email_verified_at
	AND p.credential_hash = sha256(convert_to(u.password_hash, 'UTF8'))
	AND ` + passwordResetAccount

func (app *web) resetPassword(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Referrer-Policy", "no-referrer")
	data := view{Kind: "reset-password", Title: "重置密码"}
	data.Form.Errors = make(map[string]string)
	token := r.URL.Query().Get("token")
	if r.Method == http.MethodPost {
		if !parseForm(w, r) {
			data.Form.Errors["form"] = "无法读取表单，请重新打开邮件中的链接。"
			app.render(w, r, http.StatusBadRequest, data)
			return
		}
		token = r.PostForm.Get("token")
	}
	invalidLink := func() {
		data.PasswordReset.Token = ""
		data.Form.Errors["form"] = "重置链接无效、已过期或已使用。如果刚刚提交过新密码，请先用新密码登录。"
		app.render(w, r, http.StatusGone, data)
	}
	if !activationToken.MatchString(token) {
		invalidLink()
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	site := currentSite(r)
	digest := sha256.Sum256([]byte(token))
	var id int64
	var email, name string
	err := app.store.pool.QueryRow(ctx, passwordResetLookup, digest[:], site.Open).Scan(&id, &email, &name)
	if errors.Is(err, pgx.ErrNoRows) {
		invalidLink()
		return
	}
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	data.PasswordReset.Token = token
	if r.Method != http.MethodPost {
		app.render(w, r, http.StatusOK, data)
		return
	}
	credential := r.PostForm.Get("password")
	validatePassword(data.Form.Errors, credential, r.PostForm.Get("confirm_password"))
	if len(data.Form.Errors) != 0 {
		app.render(w, r, http.StatusUnprocessableEntity, data)
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(credential), bcrypt.DefaultCost)
	if err != nil {
		app.problem(w, r, http.StatusInternalServerError)
		return
	}
	err = pgx.BeginFunc(ctx, app.store.pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, passwordResetLookup+` FOR NO KEY UPDATE OF u`, digest[:], site.Open).Scan(&id, &email, &name); err != nil {
			return err
		}
		result, err := tx.Exec(ctx, `DELETE FROM pending_password_resets WHERE token_hash = $1 AND expires_at > statement_timestamp()`, digest[:])
		if err != nil {
			return err
		}
		if result.RowsAffected() != 1 {
			return pgx.ErrNoRows
		}
		for _, query := range []string{
			`DELETE FROM pending_password_resets WHERE user_id = $1`,
			`DELETE FROM pending_member_emails WHERE user_id = $1`,
			`DELETE FROM auth_sessions WHERE user_id = $1`,
			`DELETE FROM auth_attempts USING users u WHERE u.id = $1 AND scope = 'login' AND subject = 'account:' || u.username`,
		} {
			if _, err := tx.Exec(ctx, query, id); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, `UPDATE users SET password_hash = $2,
			email_verified_at = COALESCE(email_verified_at, statement_timestamp()), legacy_recovery_email_hash = NULL
			WHERE id = $1`, id, string(hash))
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		invalidLink()
		return
	}
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	go app.notifyPasswordReset(context.WithoutCancel(r.Context()), site, email, name)
	seeOther(w, r, "/login?reset=1")
}

func (app *web) notifyPasswordReset(parent context.Context, site siteSettings, email, name string) {
	ctx, cancel := context.WithTimeout(parent, 12*time.Second)
	defer cancel()
	mailer, err := app.activeMailer(ctx)
	if err == nil && mailer != nil {
		app.sendPasswordResetMail(ctx, mailer, "reset-complete", email, mailVariables(site, name))
	}
}
