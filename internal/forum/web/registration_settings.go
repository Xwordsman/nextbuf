package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"nextbuf/internal/forum/mail"
	"nextbuf/internal/forum/trust"
)

const (
	adminRegistrationPath = adminPath + "/settings/registration"
	maxRegistrationTrust  = 2
)

type registrationSettings struct {
	Open         bool   `json:"open"`
	Verify       bool   `json:"verify"`
	EmailMode    string `json:"email_mode"`
	Allowed      string `json:"allowed"`
	Blocked      string `json:"blocked"`
	GmailUnique  bool   `json:"gmail_unique"`
	InitialTrust int    `json:"initial_trust"`
	MinUsername  int    `json:"min_username"`
	MaxUsername  int    `json:"max_username"`
	IPLimit      int    `json:"ip_limit"`
	Reserved     string `json:"reserved"`
	Terms        string `json:"terms"`
}

func (settings registrationSettings) NeedsEmail() bool {
	return settings.Verify || settings.GmailUnique || settings.EmailMode != "any"
}

func (settings registrationSettings) TermsVersion() string {
	sum := sha256.Sum256([]byte(settings.Terms))
	return hex.EncodeToString(sum[:])
}

type registrationSettingsForm struct {
	Values    registrationSettings
	Errors    map[string]string
	Saved     bool
	MailReady bool
	Levels    []trust.Rules
}

func (s store) registrationSettings(ctx context.Context) (registrationSettings, error) {
	var settings registrationSettings
	err := s.pool.QueryRow(ctx, `SELECT registration_settings FROM site_settings WHERE singleton`).Scan(&settings)
	return settings, err
}

func (app *web) adminRegistrationSettings(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	data := view{Kind: "admin-registration-settings", Title: "注册设置", User: actor, AdminPage: true}
	form := &data.RegistrationForm
	mailer, err := app.activeMailer(r.Context())
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	form.MailReady = mailer != nil && currentSite(r).Origin != ""
	levels, err := trust.LoadRules(r.Context(), app.store.pool)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	form.Levels = levels[:maxRegistrationTrust+1]
	if r.Method != http.MethodPost {
		settings, err := app.store.registrationSettings(r.Context())
		if err != nil {
			app.databaseError(w, r, err)
			return
		}
		form.Values = settings
		form.Saved = r.URL.Query().Get("saved") == "1"
		app.render(w, r, http.StatusOK, data)
		return
	}
	if !parseFormWithLimit(w, r, 128<<10) {
		form.Errors = map[string]string{"form": "无法读取设置，请检查表单大小后重试。"}
		app.render(w, r, http.StatusBadRequest, data)
		return
	}
	form.Values, form.Errors = readRegistrationSettings(r.PostForm)
	if len(form.Errors) != 0 {
		app.render(w, r, http.StatusUnprocessableEntity, data)
		return
	}
	ctx := r.Context()
	err = pgx.BeginFunc(ctx, app.store.pool, func(tx pgx.Tx) error {
		if form.Values.Open && form.Values.Verify {
			var settings *mail.Settings
			var origin string
			if err := tx.QueryRow(ctx, `SELECT mail_settings, site_origin FROM site_settings WHERE singleton FOR NO KEY UPDATE`).Scan(&settings, &origin); err != nil {
				return err
			}
			form.MailReady = (settings != nil && settings.Enabled || settings == nil && app.registrationMail != nil) && origin != ""
			if !form.MailReady {
				form.Errors["verify"] = "请先开启 SMTP 发信服务，并在站点设置中填写网站域名。"
				return nil
			}
		}
		_, err := tx.Exec(ctx, `UPDATE site_settings SET registration_settings = $1 WHERE singleton`, form.Values)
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
	seeOther(w, r, adminRegistrationPath+"?saved=1")
}

func readRegistrationSettings(form url.Values) (registrationSettings, map[string]string) {
	issues := make(map[string]string)
	choice := func(field string, options ...string) string {
		value := form.Get(field)
		if !slices.Contains(options, value) {
			issues[field] = "请选择一个有效选项。"
		}
		return value
	}
	number := func(field string, low, high int) int {
		value, err := strconv.Atoi(form.Get(field))
		if err != nil || value < low || value > high {
			issues[field] = "请输入 " + strconv.Itoa(low) + " 至 " + strconv.Itoa(high) + " 之间的整数。"
		}
		return value
	}
	list := func(field string, valid func(string) bool, hint string) string {
		value := strings.TrimSpace(form.Get(field))
		if len(value) > 4000 || !utf8.ValidString(value) {
			issues[field] = "名单最多支持 4000 字节。"
			return value
		}
		items := registrationList(value)
		for _, item := range items {
			if !valid(item) {
				issues[field] = hint
				return value
			}
		}
		slices.Sort(items)
		return strings.Join(slices.Compact(items), "\n")
	}
	settings := registrationSettings{
		Open: choice("open", "yes", "no") == "yes", Verify: choice("verify", "yes", "no") == "yes",
		EmailMode:    choice("email_mode", "any", "allow", "block"),
		Allowed:      list("allowed", validEmailDomain, "请输入邮箱域名，例如 example.com。国际化域名请使用 Punycode。"),
		Blocked:      list("blocked", validEmailDomain, "请输入邮箱域名，例如 example.com。国际化域名请使用 Punycode。"),
		GmailUnique:  choice("gmail_unique", "yes", "no") == "yes",
		InitialTrust: number("initial_trust", 0, maxRegistrationTrust),
		MinUsername:  number("min_username", 3, 32), MaxUsername: number("max_username", 3, 32),
		IPLimit:  number("ip_limit", 0, 2147483647),
		Reserved: list("reserved", usernamePattern.MatchString, "保留用户名须包含 3 至 32 个英文字母、数字或下划线。"),
		Terms:    strings.ReplaceAll(strings.TrimSpace(form.Get("terms")), "\r\n", "\n"),
	}
	if settings.EmailMode == "allow" && settings.Allowed == "" {
		issues["allowed"] = "白名单模式至少需要一个邮箱域名。"
	}
	if settings.MaxUsername < settings.MinUsername && issues["min_username"] == "" && issues["max_username"] == "" {
		issues["max_username"] = "最长长度须大于或等于最短长度。"
	}
	if !utf8.ValidString(settings.Terms) || utf8.RuneCountInString(settings.Terms) > 5000 || strings.ContainsFunc(settings.Terms, func(c rune) bool {
		return unicode.IsControl(c) && c != '\n' && c != '\t'
	}) {
		issues["terms"] = "请输入最多 5000 个字符的纯文本。"
	}
	return settings, issues
}

func registrationList(value string) []string {
	return strings.FieldsFunc(strings.ToLower(value), func(c rune) bool {
		return c == ',' || c == '，' || unicode.IsSpace(c)
	})
}

func validEmailDomain(domain string) bool {
	return len(domain) <= 253 && strings.Contains(domain, ".") && siteHostPattern.MatchString(domain)
}
