package web

import (
	"context"
	"net"
	"net/http"
	"strconv"
	"strings"
	"unicode"

	"github.com/jackc/pgx/v5"

	"nextbuf/internal/forum/mail"
)

const adminMailPath = adminPath + "/settings/mail"

type mailSettingsForm struct {
	Values    mail.Settings
	HasSecret bool
	FromEnv   bool
	Saved     bool
	TestSent  bool
	Recipient string
	Errors    map[string]string
	Templates bool
	Editor    mailTemplateForm
}

func mailSettingsIssues(settings mail.Settings, secret string) map[string]string {
	issues := make(map[string]string)
	required := settings.Enabled
	if (required || settings.Host != "") && (len(settings.Host) > 253 || !siteHostPattern.MatchString(settings.Host) && net.ParseIP(settings.Host) == nil) {
		issues["host"] = "请输入 SMTP 主机名或 IP 地址。"
	}
	if required || settings.Port != "" {
		port, err := strconv.ParseUint(settings.Port, 10, 16)
		if err != nil || port == 0 {
			issues["port"] = "请输入 1 至 65535 之间的端口。"
		}
	}
	if (required || settings.Security != "") && settings.Security != "starttls" && settings.Security != "tls" {
		issues["security"] = "请选择 STARTTLS 或隐式 TLS。"
	}
	if (required || settings.From != "") && !mail.ValidMailbox(settings.From) {
		issues["from"] = "请输入完整的发件邮箱地址。"
	}
	if len(settings.FromName) > 160 || strings.ContainsFunc(settings.FromName, unicode.IsControl) {
		issues["from_name"] = "显示名称最多 160 字节，请使用单行文本。"
	}
	if len(settings.Username) > 254 || strings.ContainsFunc(settings.Username, unicode.IsControl) {
		issues["username"] = "请输入有效的 SMTP 认证账号。"
	}
	if len(secret) > 1024 || strings.ContainsFunc(secret, unicode.IsControl) {
		issues["secret"] = "请输入有效的 SMTP 密码或授权码。"
	}
	if required && (settings.Username == "") != (secret == "") {
		issues["secret"] = "使用 SMTP 认证时，请同时填写账号与密码。"
	}
	return issues
}

func (app *web) mailer(settings *mail.Settings, secret string) *mail.Mailer {
	if settings == nil {
		return app.registrationMail
	}
	return settings.Mailer(secret)
}

func (app *web) activeMailer(ctx context.Context) (*mail.Mailer, error) {
	var settings *mail.Settings
	var secret string
	err := app.store.pool.QueryRow(ctx, `SELECT mail_settings, smtp_secret FROM site_settings WHERE singleton`).Scan(&settings, &secret)
	return app.mailer(settings, secret), err
}

func (app *web) adminMailSettings(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	data := view{Kind: "admin-mail", Title: "邮件设置", User: actor, AdminPage: true}
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.Query().Get("tab") == "templates" {
		data.MailForm.Templates = true
		app.adminMailTemplates(w, r, data)
		return
	}
	form := &data.MailForm
	if r.Method != http.MethodPost {
		var settings *mail.Settings
		if err := app.store.pool.QueryRow(r.Context(), `SELECT mail_settings, smtp_secret <> '' FROM site_settings WHERE singleton`).Scan(&settings, &form.HasSecret); err != nil {
			app.databaseError(w, r, err)
			return
		}
		if settings != nil {
			form.Values = *settings
		}
		form.FromEnv = settings == nil && app.registrationMail != nil
		form.Saved = r.URL.Query().Get("saved") == "1"
		form.TestSent = r.URL.Query().Get("tested") == "1"
		app.render(w, r, http.StatusOK, data)
		return
	}
	if !parseFormWithLimit(w, r, 16<<10) || r.PostForm.Get("enabled") != "on" && r.PostForm.Get("enabled") != "off" {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	values := r.PostForm
	form.Values = mail.Settings{Enabled: values.Get("enabled") == "on", Host: strings.TrimSpace(values.Get("host")),
		Port: strings.TrimSpace(values.Get("port")), Security: values.Get("security"), Username: strings.TrimSpace(values.Get("username")),
		From: strings.TrimSpace(values.Get("from")), FromName: strings.TrimSpace(values.Get("from_name"))}
	ctx := r.Context()
	err := pgx.BeginFunc(ctx, app.store.pool, func(tx pgx.Tx) error {
		var secret string
		var verificationActive, fromEnv bool
		if err := tx.QueryRow(ctx, `SELECT smtp_secret, mail_settings IS NULL,
			registration_settings @> '{"open": true, "verify": true}'::jsonb
			FROM site_settings WHERE singleton FOR NO KEY UPDATE`).Scan(&secret, &fromEnv, &verificationActive); err != nil {
			return err
		}
		form.HasSecret = secret != ""
		form.FromEnv = fromEnv && app.registrationMail != nil
		switch {
		case values.Get("clear_secret") == "yes":
			secret = ""
		case values.Get("secret") != "":
			secret = values.Get("secret")
		}
		form.Errors = mailSettingsIssues(form.Values, secret)
		if verificationActive && !form.Values.Enabled {
			form.Errors["enabled"] = "请先在注册设置中关闭邮箱验证或公开注册。"
		}
		if len(form.Errors) != 0 {
			return nil
		}
		_, err := tx.Exec(ctx, `UPDATE site_settings SET mail_settings = $1, smtp_secret = $2 WHERE singleton`, form.Values, secret)
		return err
	})
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	if len(form.Errors) != 0 {
		app.render(w, r, http.StatusUnprocessableEntity, data)
		return
	}
	seeOther(w, r, adminMailPath+"?saved=1")
}

func (app *web) adminTestMail(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	if !parseForm(w, r) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	data := view{Kind: "admin-mail", Title: "邮件设置", User: actor, AdminPage: true}
	form := &data.MailForm
	form.Recipient = strings.TrimSpace(r.PostForm.Get("recipient"))
	form.Errors = make(map[string]string)
	var settings *mail.Settings
	var secret string
	if err := app.store.pool.QueryRow(r.Context(), `SELECT mail_settings, smtp_secret FROM site_settings WHERE singleton`).Scan(&settings, &secret); err != nil {
		app.databaseError(w, r, err)
		return
	}
	if settings != nil {
		form.Values = *settings
	}
	form.HasSecret = secret != ""
	form.FromEnv = settings == nil && app.registrationMail != nil
	mailer := app.mailer(settings, secret)
	status := http.StatusUnprocessableEntity
	switch {
	case !mail.ValidMailbox(form.Recipient):
		form.Errors["recipient"] = "请输入有效的收件邮箱地址。"
	case mailer == nil:
		form.Errors["recipient"] = "请先保存并开启 SMTP 发信服务。"
	default:
		message := mail.Message{Subject: "SMTP 发信测试", Text: "这封测试邮件由 " + currentSite(r).Name + " 发出。"}
		if err := mailer.Send(r.Context(), form.Recipient, message); err == nil {
			seeOther(w, r, adminMailPath+"?tested=1")
			return
		} else {
			status = http.StatusBadGateway
			form.Errors["recipient"] = "SMTP 发信失败（" + err.Error() + "）。请检查设置后重试。"
		}
	}
	app.render(w, r, status, data)
}
