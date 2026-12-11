package web

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"
)

type memberAccountView struct {
	Email, Dialog, Error, Notice, SetupKey string
	VerifyEmail, VerifyToken               string
	HasPassword, Verified, Bound           bool
	MandatoryTOTP, Staff                   bool
	SilencedUntil, SuspendedUntil          *time.Time
	LoginLimitedUntil                      *time.Time
	Devices                                []memberDevice
	RecoveryCodes                          []string
}

type memberDevice struct {
	ID        int64
	Agent, IP string
	SignedIn  *time.Time
	Expires   time.Time
	Current   bool
}

var memberAccountNotices = map[string]string{
	"avatar": "头像已更新。", "email": "邮箱已验证并更新。", "email-sent": "验证邮件已发送，请打开新邮箱中的链接确认。",
	"password": "密码已更新，其他设备已下线。", "device": "设备已下线。", "totp": "两步验证已关闭。",
}

func (app *web) memberAccount(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	form := memberAccountView{Notice: memberAccountNotices[r.URL.Query().Get("saved")]}
	if dialog := r.URL.Query().Get("dialog"); dialog == "email" || dialog == "avatar" || dialog == "totp" {
		form.Dialog = dialog
	}
	if token := r.URL.Query().Get("verify-email"); token != "" {
		if err := app.memberEmailPreview(r.Context(), actor.ID, token, &form); err != nil {
			app.databaseError(w, r, err)
			return
		}
	}
	app.renderMemberAccount(w, r, actor, http.StatusOK, form)
}

func (app *web) renderMemberAccount(w http.ResponseWriter, r *http.Request, actor sessionUser, status int, form memberAccountView) {
	ctx := r.Context()
	ipSubject := "ip:unknown"
	if ip := app.clientIP(r); ip.IsValid() {
		ipSubject = "ip:" + ip.String()
	}
	err := app.store.pool.QueryRow(ctx, `SELECT COALESCE(u.email, ''), u.email_verified_at IS NOT NULL,
		u.password_hash IS NOT NULL, u.admin_group_id <> 1,
		t.user_id IS NOT NULL AND (t.member_enabled OR (g.backend AND $2)), g.backend AND $2,
		CASE WHEN u.silenced_until > now() THEN u.silenced_until END,
		CASE WHEN u.suspended_until > now() THEN u.suspended_until END,
		(SELECT max(expires_at) FROM auth_attempts WHERE scope = 'login' AND expires_at > now()
		 AND failures >= $3 AND subject IN ('account:' || u.username, $4))
		FROM users u JOIN admin_groups g ON g.id = u.admin_group_id
		LEFT JOIN admin_totp t ON t.user_id = u.id WHERE u.id = $1`, actor.ID, currentSite(r).Security.RequireTOTP,
		currentSite(r).Security.LoginLimit, ipSubject).Scan(&form.Email, &form.Verified, &form.HasPassword, &form.Staff,
		&form.Bound, &form.MandatoryTOTP, &form.SilencedUntil, &form.SuspendedUntil, &form.LoginLimitedUntil)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	rows, err := app.store.pool.Query(ctx, `SELECT device_id, user_agent, COALESCE(host(signed_in_ip), ''), signed_in_at,
		expires_at, token_hash = $2 FROM auth_sessions WHERE user_id = $1 AND expires_at > now()
		ORDER BY (token_hash = $2) DESC, signed_in_at DESC NULLS LAST, device_id DESC`, actor.ID, sessionDigest(r))
	if err == nil {
		form.Devices, err = pgx.CollectRows(rows, pgx.RowToStructByPos[memberDevice])
	}
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	if !form.Bound && form.SetupKey == "" {
		form.SetupKey = newTOTPKey()
	}
	data := view{Kind: "member-settings", Title: "账号 · 我的设置", User: actor}
	data.MemberSettings.Account = form
	app.renderMemberSettings(w, r, status, data, memberSettingsTabs[0])
}

var (
	errMemberSession = errors.New("登录已失效，请重新登录。")
	errMemberDevice  = errors.New("此设备已下线或无法管理。")
	errMemberStaff   = errors.New("请先由超级管理员将此账号调整为普通会员。")
	errMemberTOTP    = errors.New("站点要求后台账号使用两步验证。")
)

func (app *web) updateMemberAccount(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	if r.URL.Query().Get("avatar") == "1" {
		app.avatarSettings(w, r, actor)
		return
	}
	if !parseForm(w, r) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	if action := r.PostForm.Get("action"); action == "email" || action == "email-verify" {
		app.updateMemberEmail(w, r, actor, action)
		return
	}
	ctx := r.Context()
	action := r.PostForm.Get("action")
	form := memberAccountView{Dialog: action}
	var saved, passwordHash string
	var currentDevice bool
	switch action {
	case "device":
		var id int64
		id, err := strconv.ParseInt(r.PostForm.Get("device"), 10, 64)
		if err != nil || id < 1 {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
		err = app.store.pool.QueryRow(ctx, `DELETE FROM auth_sessions WHERE user_id = $1 AND device_id = $2
			AND expires_at > now() RETURNING token_hash = $3`, actor.ID, id, sessionDigest(r)).Scan(&currentDevice)
		if errors.Is(err, pgx.ErrNoRows) {
			form.Dialog, form.Error = "devices", errMemberDevice.Error()
			app.renderMemberAccount(w, r, actor, http.StatusNotFound, form)
			return
		}
		if err != nil {
			app.databaseError(w, r, err)
			return
		}
		if currentDevice {
			app.writeSessionCookie(w, r, "", -1)
			seeOther(w, r, "/login")
			return
		}
		seeOther(w, r, memberSettingsPath+"?saved=device")
		return
	case "password":
		newPassword := r.PostForm.Get("new_credential")
		issues := make(map[string]string)
		validatePassword(issues, newPassword, r.PostForm.Get("confirm_credential"))
		if len(issues) > 0 {
			for _, issue := range issues {
				form.Error = issue
				break
			}
			app.renderMemberAccount(w, r, actor, http.StatusUnprocessableEntity, form)
			return
		}
		hash, err := bcrypt.GenerateFromPassword([]byte(newPassword), bcrypt.DefaultCost)
		if err != nil {
			app.databaseError(w, r, err)
			return
		}
		passwordHash, saved = string(hash), "password"
	case "totp-enable", "totp-disable":
		form.Dialog = "totp"
		if key, err := otpEncoding.DecodeString(r.PostForm.Get("setup_key")); err == nil && len(key) == 20 {
			form.SetupKey = otpEncoding.EncodeToString(key)
		}
		saved = "totp"
	case "close":
		if r.PostForm.Get("confirm_close") != "yes" {
			form.Error = "请先确认注销账号。"
			app.renderMemberAccount(w, r, actor, http.StatusUnprocessableEntity, form)
			return
		}
	default:
		app.problem(w, r, http.StatusBadRequest)
		return
	}

	err := app.verifyMemberAccount(r, actor, func(tx pgx.Tx, bound, mandatory, staff bool) error {
		switch action {
		case "password":
			if _, err := tx.Exec(ctx, `UPDATE users SET password_hash = $2 WHERE id = $1`, actor.ID, passwordHash); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `DELETE FROM pending_member_emails WHERE user_id = $1`, actor.ID); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `DELETE FROM auth_sessions WHERE user_id = $1 AND token_hash <> $2`, actor.ID, sessionDigest(r)); err != nil {
				return err
			}
			return recordMemberSecurityNotification(ctx, tx, actor.ID, "登录密码已修改")
		case "totp-enable":
			if bound {
				return errMemberTOTPState
			}
			secret, _ := otpEncoding.DecodeString(form.SetupKey)
			step, valid := matchTOTPStep(secret, r.PostForm.Get("new_code"), time.Now())
			if len(secret) != 20 || !valid {
				return errAuthInvalid
			}
			codes, digests := newRecoveryCodes()
			var version int64
			err := tx.QueryRow(ctx, `INSERT INTO admin_totp (user_id, secret, last_step, recovery_codes, member_enabled)
				VALUES ($1, $2, $3, $4, true) ON CONFLICT (user_id) DO UPDATE SET secret = EXCLUDED.secret,
				last_step = EXCLUDED.last_step, recovery_codes = EXCLUDED.recovery_codes, member_enabled = true,
				version = admin_totp.version + 1 RETURNING version`, actor.ID, secret, step, digests).Scan(&version)
			if err != nil {
				return err
			}
			if _, err = tx.Exec(ctx, `UPDATE auth_sessions SET admin_totp_version = $2 WHERE token_hash = $1`, sessionDigest(r), version); err != nil {
				return err
			}
			form.RecoveryCodes = codes
			if err := recordMemberSecurityNotification(ctx, tx, actor.ID, "两步验证已开启"); err != nil {
				return err
			}
		case "totp-disable":
			if mandatory {
				return errMemberTOTP
			}
			if _, err := tx.Exec(ctx, `DELETE FROM admin_totp WHERE user_id = $1`, actor.ID); err != nil {
				return err
			}
			if err := recordMemberSecurityNotification(ctx, tx, actor.ID, "两步验证已关闭"); err != nil {
				return err
			}
		case "close":
			if staff {
				return errMemberStaff
			}
			return closeMemberAccount(ctx, tx, actor.ID)
		}
		if _, err := tx.Exec(ctx, `DELETE FROM pending_member_emails WHERE user_id = $1`, actor.ID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM auth_sessions WHERE user_id = $1 AND token_hash <> $2`, actor.ID, sessionDigest(r))
		return err
	})
	if err != nil {
		app.memberAccountError(w, r, actor, form, err)
		return
	}
	if action == "close" {
		app.writeSessionCookie(w, r, "", -1)
		seeOther(w, r, "/login?closed=1")
		return
	}
	if len(form.RecoveryCodes) > 0 {
		form.Notice = "两步验证已开启，其他设备已下线。"
		app.renderMemberAccount(w, r, actor, http.StatusOK, form)
		return
	}
	seeOther(w, r, memberSettingsPath+"?saved="+saved)
}

var errMemberTOTPState = errors.New("两步验证状态已更新，请重新打开设置。")

func (app *web) verifyMemberAccount(r *http.Request, actor sessionUser, update func(pgx.Tx, bool, bool, bool) error) error {
	ctx := r.Context()
	return app.store.authenticate(ctx, "member-account", actor.Username, app.clientIP(r), func(tx pgx.Tx, settings securitySettings) error {
		var hash string
		var staff, bound, mandatory bool
		err := tx.QueryRow(ctx, `SELECT COALESCE(u.password_hash, ''), u.admin_group_id <> 1,
			t.user_id IS NOT NULL AND (t.member_enabled OR (g.backend AND $2)), g.backend AND $2
			FROM users u JOIN admin_groups g ON g.id = u.admin_group_id LEFT JOIN admin_totp t ON t.user_id = u.id
			WHERE u.id = $1 AND u.account_closed_at IS NULL AND (u.suspended_until > now()) IS NOT TRUE
			FOR NO KEY UPDATE OF u FOR SHARE OF g`, actor.ID, settings.RequireTOTP).Scan(&hash, &staff, &bound, &mandatory)
		if errors.Is(err, pgx.ErrNoRows) {
			return errMemberSession
		}
		if err != nil {
			return err
		}
		var deviceID int64
		err = tx.QueryRow(ctx, `SELECT device_id FROM auth_sessions WHERE user_id = $1 AND token_hash = $2 AND expires_at > now() FOR UPDATE`,
			actor.ID, sessionDigest(r)).Scan(&deviceID)
		if errors.Is(err, pgx.ErrNoRows) {
			return errMemberSession
		}
		if err != nil {
			return err
		}
		if !checkCredential(hash, r.PostForm.Get("current_credential")) {
			return errAuthInvalid
		}
		if bound {
			if _, err = verifyAdminTOTP(ctx, tx, actor.ID, r.PostForm.Get("current_code"), true); err != nil {
				return err
			}
		}
		return update(tx, bound, mandatory, staff)
	})
}

func (app *web) memberAccountError(w http.ResponseWriter, r *http.Request, actor sessionUser, form memberAccountView, err error) {
	status := http.StatusUnprocessableEntity
	switch {
	case errors.Is(err, errAuthInvalid), isAuthLocked(err):
		status, form.Error = authErrorStatus(w, err), authIssue(err)
	case errors.Is(err, errMemberSession):
		app.writeSessionCookie(w, r, "", -1)
		seeOther(w, r, authURL("/login", memberSettingsPath))
		return
	case errors.Is(err, errMemberStaff), errors.Is(err, errMemberTOTP), errors.Is(err, errMemberTOTPState):
		form.Error = err.Error()
	default:
		var issue registrationIssue
		if !errors.As(err, &issue) {
			app.databaseError(w, r, err)
			return
		}
		status, form.Error = issue.status, issue.message
	}
	app.renderMemberAccount(w, r, actor, status, form)
}

func closeMemberAccount(ctx context.Context, tx pgx.Tx, id int64) error {
	if _, err := tx.Exec(ctx, `UPDATE users SET account_closed_at = statement_timestamp(), display_name = '已注销用户',
		password_hash = NULL, email = NULL, gmail_key = NULL, email_verified_at = NULL, legacy_recovery_email_hash = NULL, avatar_key = NULL,
		profile_title = '', profile_website = '', profile_company = '', profile_position = '', profile_location = '',
		profile_bio = '', profile_signature = '', show_profile_title = false, show_joined_nodes = false,
		show_online_status = false, show_profile_level = false,
		registration_ip = NULL, last_login_ip = NULL, last_login_at = NULL WHERE id = $1`, id); err != nil {
		return err
	}
	for _, query := range []string{
		`DELETE FROM auth_sessions WHERE user_id = $1`,
		`DELETE FROM admin_totp WHERE user_id = $1`,
		`DELETE FROM pending_member_emails WHERE user_id = $1`,
		`DELETE FROM pending_password_resets WHERE user_id = $1`,
		`DELETE FROM online_members WHERE user_id = $1`,
		`DELETE FROM badge_titles WHERE user_id = $1`,
		`DELETE FROM oauth_clients WHERE owner_id = $1`,
		`DELETE FROM oauth_subjects WHERE user_id = $1`,
		`DELETE FROM topic_drafts WHERE author_id = $1`,
		`DELETE FROM user_follows WHERE follower_id = $1 OR followed_id = $1`,
		`WITH left_nodes AS (DELETE FROM node_memberships WHERE user_id = $1 RETURNING node_id)
		 INSERT INTO forum_events (event_type, node_id, topic_id, post_id, actor_id, node_member_id)
		 SELECT 'node_member_left', node_id, 0, 0, $1, $1 FROM left_nodes`,
		`WITH withdrawn AS (UPDATE node_applications SET status = 'withdrawn', resolved_at = now()
		 WHERE applicant_id = $1 AND status = 'pending' RETURNING id)
		 INSERT INTO forum_events (event_type, node_id, topic_id, post_id, actor_id, node_application_id)
		 SELECT 'node_application_withdrawn', 0, 0, 0, $1, id FROM withdrawn`,
		`UPDATE epay_merchants SET status = 'withdrawn' WHERE owner_id = $1 AND status <> 'withdrawn'`,
	} {
		if _, err := tx.Exec(ctx, query, id); err != nil {
			return err
		}
	}
	return recordForumEvent(ctx, tx, "member_account_closed", 0, 0, 0, id)
}

func (d memberDevice) Label() string {
	agent := d.Agent
	if agent == "" {
		return "未知设备"
	}
	browser := "浏览器"
	for _, item := range []struct{ match, name string }{
		{"Edg", "Edge"}, {"OPR/", "Opera"}, {"Firefox/", "Firefox"}, {"FxiOS/", "Firefox"},
		{"Chrome/", "Chrome"}, {"CriOS/", "Chrome"}, {"Safari/", "Safari"},
	} {
		if strings.Contains(agent, item.match) {
			browser = item.name
			break
		}
	}
	for _, platform := range []string{"Android", "iPhone", "iPad", "Windows", "Mac", "Linux"} {
		if strings.Contains(agent, platform) {
			return browser + " · " + platform
		}
	}
	return browser
}
