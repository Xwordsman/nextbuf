package web

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"

	"nextbuf/internal/forum/mail"
	"nextbuf/internal/plugins/invite"
)

const registrationVerifyPath = "/register/verify"

var (
	emailLocalPart           = regexp.MustCompile("^[a-z0-9.!#$%&'*+/=?^_`{|}~-]+$")
	activationToken          = regexp.MustCompile(`^[A-Z2-7]{26,128}$`)
	registrationClosed       = registrationIssue{"form", "社区目前已关闭公开注册。", http.StatusForbidden}
	registrationChanged      = registrationIssue{"form", "注册设置已更新，请刷新后重新填写。", http.StatusConflict}
	invalidActivation        = registrationIssue{"form", "此验证链接无效、已过期或已使用。请打开最近收到的邮件，或返回注册重新获取链接。", http.StatusGone}
	registrationMailCooldown = registrationIssue{"form", "请等待 60 秒后再重发验证邮件。", http.StatusTooManyRequests}
)

type registrationForm struct {
	formView
	Policy                 registrationSettings
	Email                  string
	Token                  string
	Agreed                 bool
	MailSent               bool
	Closed                 bool
	InviteMode, InviteCode string
}

type signup struct {
	username, next, email string
	gmailKey              *string
	inviteID              *int64
	ip                    netip.Addr
}

type registrationIssue struct {
	field, message string
	status         int
}

func (issue registrationIssue) Error() string { return issue.message }

func (app *web) register(w http.ResponseWriter, r *http.Request) {
	data := view{Kind: "register", Title: "注册"}
	form := &data.Registration
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	policy, err := app.store.registrationSettings(ctx)
	cancel()
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	form.Policy = policy
	form.InviteMode = currentSite(r).Invite.RegistrationMode()
	form.Errors = make(map[string]string)
	if currentSite(r).Security.Captcha != "off" {
		form.CaptchaKey = app.captcha.siteKey
	}
	if !policy.Open {
		app.registrationError(w, r, data, registrationClosed)
		return
	}
	links := currentSite(r).Links
	if r.Method != http.MethodPost {
		form.Next = replyDestination(r.URL.Query().Get("next"), links)
		app.render(w, r, http.StatusOK, data)
		return
	}
	if !parseForm(w, r) {
		form.Errors["form"] = "无法读取表单，请重新填写后提交。"
		app.render(w, r, http.StatusBadRequest, data)
		return
	}
	if (r.PostForm.Get("stage") == "email") != policy.Verify {
		app.registrationError(w, r, data, registrationChanged)
		return
	}
	form.Next = replyDestination(r.PostForm.Get("next"), links)
	form.Username = strings.ToLower(strings.TrimSpace(r.PostForm.Get("username")))
	form.Email = strings.ToLower(strings.TrimSpace(r.PostForm.Get("email")))
	form.InviteCode = strings.TrimSpace(r.PostForm.Get("invite_code"))
	form.Agreed = r.PostForm.Get("agree") == policy.TermsVersion()
	if currentSite(r).Security.Captcha != "off" && !app.verifyCaptcha(r, &form.formView, "register") {
		app.render(w, r, http.StatusUnprocessableEntity, data)
		return
	}
	request := signup{username: form.Username, email: form.Email, next: form.Next, ip: app.clientIP(r)}
	request.gmailKey = gmailKey(request.email)
	policy.validateSignup(request, form.Errors)
	if policy.Verify {
		if len(form.Errors) > 0 {
			app.render(w, r, http.StatusUnprocessableEntity, data)
			return
		}
		app.requestRegistrationEmail(w, r, data, request)
		return
	}
	passwordHash, ok := registrationPassword(r, form)
	if !ok {
		app.render(w, r, http.StatusUnprocessableEntity, data)
		return
	}
	ctx, cancel = context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	err = app.store.withRegistrationPolicy(ctx, func(tx pgx.Tx, latest registrationSettings) error {
		if err := checkRegistrationCaptcha(ctx, tx, currentSite(r).Security); err != nil {
			return err
		}
		if latest.Verify {
			return registrationChanged
		}
		if err := latest.checkSignup(request); err != nil {
			return err
		}
		if latest.Terms != "" && r.PostForm.Get("agree") != latest.TermsVersion() {
			return registrationChanged
		}
		request.inviteID, err = registrationInvite(ctx, tx, form.InviteCode, nil)
		if err != nil {
			return err
		}
		if err := checkRegistrationAvailability(ctx, tx, latest, request); err != nil {
			return err
		}
		return insertRegistration(ctx, tx, latest, request, passwordHash, false)
	})
	if err != nil {
		app.registrationError(w, r, data, err)
		return
	}
	registered(w, r, request.next)
}

func (app *web) requestRegistrationEmail(w http.ResponseWriter, r *http.Request, data view, request signup) {
	site := currentSite(r)
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	mailer, err := app.activeMailer(ctx)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	if mailer == nil || site.Origin == "" {
		app.registrationError(w, r, data, registrationIssue{"form", "邮箱验证暂时不可用，请稍后重试。", http.StatusServiceUnavailable})
		return
	}
	if !request.ip.IsValid() {
		app.registrationError(w, r, data, registrationIssue{"form", "无法识别注册来源，请稍后重试。", http.StatusBadRequest})
		return
	}
	var previousDigest []byte
	var previousExpiry time.Time
	var previousInviteID *int64
	token := rand.Text()
	digest := sha256.Sum256([]byte(token))
	kind, _ := mail.FindKind(mail.RegistrationKind)
	template, err := app.store.loadMailTemplate(ctx, kind)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	vars := mailVariables(site, request.username)
	vars["verification_url"] = site.Origin + registrationVerifyPath + "?" + url.Values{"token": {token}}.Encode()
	vars["expires_in_minutes"] = strconv.Itoa(registrationMailMinutes)
	message, err := kind.Render(template, vars)
	if err != nil {
		app.registrationError(w, r, data, registrationIssue{"form", "暂时无法生成验证邮件，请稍后重试。", http.StatusServiceUnavailable})
		return
	}
	err = app.store.withRegistrationPolicy(ctx, func(tx pgx.Tx, latest registrationSettings) error {
		if err := checkRegistrationCaptcha(ctx, tx, site.Security); err != nil {
			return err
		}
		if !latest.Verify {
			return registrationChanged
		}
		if err := latest.checkSignup(request); err != nil {
			return err
		}
		var origin string
		if err := tx.QueryRow(ctx, `SELECT site_origin FROM site_settings WHERE singleton`).Scan(&origin); err != nil {
			return err
		}
		if origin != site.Origin {
			return registrationChanged
		}
		inviteID, err := registrationInvite(ctx, tx, data.Registration.InviteCode, nil)
		if err != nil {
			return err
		}
		var canResend bool
		err = tx.QueryRow(ctx, `SELECT token_hash, expires_at, invite_id, last_requested_at <= statement_timestamp() - interval '60 seconds'
			FROM pending_registrations WHERE username = $1 AND email = $2`, request.username, request.email).
			Scan(&previousDigest, &previousExpiry, &previousInviteID, &canResend)
		if err == nil {
			if !canResend {
				return registrationMailCooldown
			}
			_, err = tx.Exec(ctx, `UPDATE pending_registrations SET token_hash = $1, last_requested_at = statement_timestamp(),
				expires_at = statement_timestamp() + ($2::integer * interval '1 minute'), invite_id = $4 WHERE token_hash = $3`,
				digest[:], registrationMailMinutes, previousDigest, inviteID)
			return err
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if err := checkRegistrationAvailability(ctx, tx, latest, request); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO pending_registrations
			(token_hash, username, email, gmail_key, registration_ip, next_path, expires_at, last_requested_at, invite_id)
			VALUES ($1, $2, $3, $4, $5, $6, statement_timestamp() + ($7::integer * interval '1 minute'), statement_timestamp(), $8)`,
			digest[:], request.username, request.email, request.gmailKey, request.ip, request.next, registrationMailMinutes, inviteID)
		return err
	})
	cancel()
	if err != nil {
		app.registrationError(w, r, data, err)
		return
	}
	if err := mailer.Send(r.Context(), request.email, message); err != nil {
		slog.WarnContext(r.Context(), "registration mail delivery failed", "stage", err.Error())
		cleanup, finish := context.WithTimeout(context.WithoutCancel(r.Context()), 4*time.Second)
		defer finish()
		var cleanupErr error
		if previousDigest == nil {
			_, cleanupErr = app.store.pool.Exec(cleanup, `DELETE FROM pending_registrations WHERE token_hash = $1`, digest[:])
		} else {
			_, cleanupErr = app.store.pool.Exec(cleanup, `UPDATE pending_registrations SET token_hash = $2, expires_at = $3, invite_id = $4
				WHERE token_hash = $1`, digest[:], previousDigest, previousExpiry, previousInviteID)
		}
		if cleanupErr != nil {
			slog.WarnContext(cleanup, "registration mail cleanup failed")
		}
		app.registrationError(w, r, data, registrationIssue{"form", "暂时无法发送验证邮件，请稍后重试。", http.StatusServiceUnavailable})
		return
	}
	data.Registration.MailSent = true
	app.render(w, r, http.StatusOK, data)
}

func (app *web) verifyRegistration(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Referrer-Policy", "no-referrer")
	data := view{Kind: "register-verify", Title: "完成注册"}
	form := &data.Registration
	form.Errors = make(map[string]string)
	form.Token = r.URL.Query().Get("token")
	if r.Method == http.MethodPost {
		if !parseForm(w, r) {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
		form.Token = r.PostForm.Get("token")
	}
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	policy, err := app.store.registrationSettings(ctx)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	form.Policy = policy
	if !policy.Open {
		app.registrationError(w, r, data, registrationClosed)
		return
	}
	if !activationToken.MatchString(form.Token) {
		app.registrationError(w, r, data, invalidActivation)
		return
	}
	digest := sha256.Sum256([]byte(form.Token))
	lookup := `SELECT username, email, gmail_key, registration_ip, next_path, invite_id FROM pending_registrations
		WHERE token_hash = $1 AND expires_at > statement_timestamp()`
	var request signup
	err = app.store.pool.QueryRow(ctx, lookup, digest[:]).Scan(&request.username, &request.email, &request.gmailKey, &request.ip, &request.next, &request.inviteID)
	if errors.Is(err, pgx.ErrNoRows) {
		err = invalidActivation
	}
	if err != nil {
		app.registrationError(w, r, data, err)
		return
	}
	form.Username = request.username
	if r.Method != http.MethodPost {
		app.render(w, r, http.StatusOK, data)
		return
	}
	form.Agreed = r.PostForm.Get("agree") == policy.TermsVersion()
	passwordHash, ok := registrationPassword(r, form)
	if !ok {
		app.render(w, r, http.StatusUnprocessableEntity, data)
		return
	}
	err = app.store.withRegistrationPolicy(ctx, func(tx pgx.Tx, latest registrationSettings) error {
		result, err := tx.Exec(ctx, `DELETE FROM pending_registrations WHERE token_hash = $1 AND expires_at > statement_timestamp()`, digest[:])
		if err != nil {
			return err
		}
		if result.RowsAffected() == 0 {
			return invalidActivation
		}
		if err := latest.checkSignup(request); err != nil {
			return err
		}
		if latest.Terms != "" && r.PostForm.Get("agree") != latest.TermsVersion() {
			return registrationChanged
		}
		request.inviteID, err = registrationInvite(ctx, tx, "", request.inviteID)
		if err != nil {
			return err
		}
		if err := checkRegistrationAvailability(ctx, tx, latest, request); err != nil {
			return err
		}
		return insertRegistration(ctx, tx, latest, request, passwordHash, true)
	})
	if err != nil {
		app.registrationError(w, r, data, err)
		return
	}
	registered(w, r, replyDestination(request.next, currentSite(r).Links))
}

func registrationPassword(r *http.Request, form *registrationForm) (string, bool) {
	credential := r.PostForm.Get("password")
	validatePassword(form.Errors, credential, r.PostForm.Get("confirm_password"))
	if form.Policy.Terms != "" && !form.Agreed {
		form.Errors["agree"] = "请阅读并同意注册条款。"
	}
	if len(form.Errors) != 0 {
		return "", false
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(credential), bcrypt.DefaultCost)
	if err != nil {
		form.Errors["form"] = "暂时无法保存密码，请重新提交。"
		return "", false
	}
	return string(hash), true
}

func (app *web) registrationError(w http.ResponseWriter, r *http.Request, data view, err error) {
	var issue registrationIssue
	if !errors.As(err, &issue) {
		app.databaseError(w, r, err)
		return
	}
	if data.Kind == "register-verify" && issue.field != "agree" {
		if issue.field == "invite_code" {
			data.Registration.Closed = true
			issue.message += " 请返回注册，使用有效的邀请码重新发送邮件。"
		}
		issue.field = "form"
	}
	if issue == registrationMailCooldown {
		w.Header().Set("Retry-After", "60")
	}
	data.Registration.Closed = data.Registration.Closed || err == registrationClosed || err == invalidActivation
	data.Registration.Errors[issue.field] = issue.message
	app.render(w, r, issue.status, data)
}

func registered(w http.ResponseWriter, r *http.Request, next string) {
	destination := url.Values{"registered": {"1"}}
	if next != "" {
		destination.Set("next", next)
	}
	seeOther(w, r, "/login?"+destination.Encode())
}

func (settings registrationSettings) validateSignup(request signup, issues map[string]string) {
	switch {
	case !usernamePattern.MatchString(request.username), len(request.username) < settings.MinUsername, len(request.username) > settings.MaxUsername:
		issues["username"] = fmt.Sprintf("用户名须包含 %d 至 %d 个英文字母、数字或下划线。", settings.MinUsername, settings.MaxUsername)
	case slices.Contains(strings.Fields(settings.Reserved), request.username):
		issues["username"] = "此用户名为系统保留名称，请使用其他用户名。"
	}
	settings.validateEmail(request.email, issues)
}

func (settings registrationSettings) validateEmail(email string, issues map[string]string) {
	if email == "" && !settings.NeedsEmail() {
		return
	}
	local, domain, _ := strings.Cut(email, "@")
	switch {
	case len(email) > 254 || len(local) > 64 || !emailLocalPart.MatchString(local) ||
		strings.HasPrefix(local, ".") || strings.HasSuffix(local, ".") || strings.Contains(local, "..") || !validEmailDomain(domain):
		issues["email"] = "请输入有效的邮箱地址。"
	case settings.EmailMode == "allow" && !slices.Contains(strings.Fields(settings.Allowed), domain):
		issues["email"] = "社区仅接受白名单中的邮箱域名。"
	case settings.EmailMode == "block" && slices.Contains(strings.Fields(settings.Blocked), domain):
		issues["email"] = "社区暂不接受此邮箱域名。"
	}
}

func (settings registrationSettings) checkSignup(request signup) error {
	issues := make(map[string]string)
	settings.validateSignup(request, issues)
	for _, field := range []string{"username", "email"} {
		if issues[field] != "" {
			return registrationIssue{field, issues[field], http.StatusUnprocessableEntity}
		}
	}
	return nil
}

func gmailKey(email string) *string {
	local, domain, _ := strings.Cut(email, "@")
	if domain != "gmail.com" && domain != "googlemail.com" {
		return nil
	}
	name, _, _ := strings.Cut(local, "+")
	key := strings.ReplaceAll(name, ".", "") + "@gmail.com"
	return &key
}

func (s store) withRegistrationPolicy(ctx context.Context, write func(pgx.Tx, registrationSettings) error) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// Serialize quota and alias checks with other registrations and settings updates.
		var settings registrationSettings
		var siteOpen bool
		if err := tx.QueryRow(ctx, `SELECT registration_settings, site_open FROM site_settings
			WHERE singleton FOR NO KEY UPDATE`).Scan(&settings, &siteOpen); err != nil {
			return err
		}
		if !siteOpen || !settings.Open {
			return registrationClosed
		}
		if _, err := tx.Exec(ctx, `DELETE FROM pending_registrations WHERE expires_at <= statement_timestamp()`); err != nil {
			return err
		}
		return write(tx, settings)
	})
}

func checkRegistrationCaptcha(ctx context.Context, tx pgx.Tx, original securitySettings) error {
	if original.Captcha != "off" {
		return nil
	}
	settings, err := loadSecuritySettings(ctx, tx)
	if err == nil && settings.Captcha != "off" {
		return registrationChanged
	}
	return err
}

func checkRegistrationAvailability(ctx context.Context, tx pgx.Tx, settings registrationSettings, request signup) error {
	alias := request.gmailKey
	if !settings.GmailUnique {
		alias = nil
	}
	if settings.IPLimit > 0 && !request.ip.IsValid() {
		return registrationIssue{"form", "无法识别注册来源，请稍后重试。", http.StatusBadRequest}
	}
	var usernameUsed, emailUsed, overLimit bool
	err := tx.QueryRow(ctx, `SELECT
		EXISTS (SELECT FROM users WHERE username = $1) OR EXISTS (SELECT FROM pending_registrations WHERE username = $1),
		EXISTS (SELECT FROM users WHERE email = NULLIF($2, '') OR gmail_key = $3)
			OR EXISTS (SELECT FROM pending_registrations WHERE email = NULLIF($2, '') OR gmail_key = $3),
		CASE WHEN $5::integer > 0 THEN (
			SELECT count(*) FROM users WHERE registration_ip = $4 AND registered_at > statement_timestamp() - interval '24 hours'
		) + (SELECT count(*) FROM pending_registrations WHERE registration_ip = $4) >= $5 ELSE false END`,
		request.username, request.email, alias, request.ip, settings.IPLimit).Scan(&usernameUsed, &emailUsed, &overLimit)
	switch {
	case err != nil:
		return err
	case usernameUsed:
		return registrationIssue{"username", "此用户名已使用或正在等待邮箱验证。", http.StatusUnprocessableEntity}
	case emailUsed:
		return registrationIssue{"email", "此邮箱已使用或正在等待验证。", http.StatusUnprocessableEntity}
	case overLimit:
		return registrationIssue{"form", "此 IP 已达到近 24 小时的注册上限，请稍后重试。", http.StatusTooManyRequests}
	}
	return nil
}

func registrationInvite(ctx context.Context, tx pgx.Tx, code string, pendingID *int64) (*int64, error) {
	id, err := invite.ForRegistration(ctx, tx, code, pendingID)
	if errors.Is(err, invite.ErrRequired) || errors.Is(err, invite.ErrInvalid) {
		return nil, registrationIssue{"invite_code", err.Error(), http.StatusUnprocessableEntity}
	}
	return id, err
}

func insertRegistration(ctx context.Context, tx pgx.Tx, settings registrationSettings, request signup, passwordHash string, verified bool) error {
	var termsVersion *string
	if settings.Terms != "" {
		version := settings.TermsVersion()
		termsVersion = &version
	}
	var id int64
	err := tx.QueryRow(ctx, `WITH member AS (INSERT INTO users (username, display_name, password_hash, email, gmail_key, email_verified_at,
		registration_ip, trust_level, copper_balance, registration_terms_version, registration_terms_accepted_at)
		VALUES ($1, $1, $2, NULLIF($3, ''), $4, CASE WHEN $5 THEN statement_timestamp() END,
		$6, $7::smallint,
		(SELECT CASE WHEN (point_settings->>'enabled')::boolean THEN (point_settings->>'initial')::bigint ELSE 0 END
		 FROM site_settings WHERE singleton), $8::text, CASE WHEN $8::text IS NOT NULL THEN statement_timestamp() END)
		RETURNING id, copper_balance), initial_entry AS (
		INSERT INTO point_entries (user_id, kind, amount, created_at)
		SELECT id, 'registration', copper_balance, statement_timestamp() FROM member WHERE copper_balance > 0)
		SELECT id FROM member`,
		request.username, passwordHash, request.email, request.gmailKey, verified,
		request.ip, settings.InitialTrust, termsVersion).Scan(&id)
	if err != nil || request.inviteID == nil {
		return err
	}
	if err := invite.Redeem(ctx, tx, *request.inviteID, id); errors.Is(err, invite.ErrInvalid) {
		return registrationIssue{"invite_code", err.Error(), http.StatusUnprocessableEntity}
	} else {
		return err
	}
}
