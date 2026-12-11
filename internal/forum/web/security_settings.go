package web

import (
	"context"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"
)

const adminSecurityPath = adminPath + "/settings/security"

type securitySettings struct {
	LoginLimit  int      `json:"login_limit"`
	RequireTOTP bool     `json:"admin_totp"`
	WordAction  string   `json:"word_action"`
	Words       []string `json:"words"`
	TextMode    string   `json:"text_mode"`
	Captcha     string   `json:"captcha"`
}

type securitySettingsForm struct {
	Values                                          securitySettings
	Words, IPs                                      string
	HasEntryKey, TOTPBound, CaptchaAvailable, Saved bool
	Errors                                          map[string]string
}

func defaultSecuritySettings() securitySettings {
	return securitySettings{LoginLimit: 5, WordAction: "mask", TextMode: "escaped", Captcha: "off"}
}

func (app *web) adminSecuritySettings(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	site := currentSite(r)
	form := securitySettingsForm{Values: site.Security, HasEntryKey: site.AdminEntryVersion > 0,
		Words: strings.Join(site.Security.Words, "\n"), CaptchaAvailable: app.captcha.available(site),
		Saved: r.Method == http.MethodGet && r.URL.Query().Get("saved") == "1"}
	var lines []string
	for _, prefix := range site.BlockedIPs {
		lines = append(lines, prefix.String())
	}
	form.IPs = strings.Join(lines, "\n")
	ctx := r.Context()
	if err := app.store.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM admin_totp WHERE user_id = $1)`, actor.ID).Scan(&form.TOTPBound); err != nil {
		app.databaseError(w, r, err)
		return
	}
	show := func(status int) {
		app.render(w, r, status, view{Kind: "admin-security", Title: "安全设置", User: actor, AdminPage: true, SecurityForm: form})
	}
	if r.Method == http.MethodGet {
		show(http.StatusOK)
		return
	}
	if !parseFormWithLimit(w, r, 96<<10) {
		form.Errors = map[string]string{"form": "无法读取设置，请重新提交。"}
		show(http.StatusBadRequest)
		return
	}
	input := r.PostForm
	form.Words, form.IPs = input.Get("words"), input.Get("blocked_ips")
	form.Values, form.Errors = readSecuritySettings(input)
	prefixes, valid := parseBlockedIPs(form.IPs)
	ip := app.clientIP(r)
	if !valid {
		form.Errors["blocked_ips"] = "请填写有效的 IP、CIDR 或 IPv4 尾部通配段，每行一项，最多 256 项。"
	} else if slices.ContainsFunc(prefixes, func(prefix netip.Prefix) bool { return prefix.Contains(ip) }) {
		form.Errors["blocked_ips"] = "列表包含你当前的 IP 地址，请调整后再保存。"
	}
	if form.Values.Captcha != "off" && !form.CaptchaAvailable {
		form.Errors["captcha"] = "请先配置站点域名及 Turnstile 的站点密钥和服务端密钥。"
	}
	entry := input.Get("entry_key")
	clearEntry := input.Get("clear_entry_key") == "yes"
	if entry != "" && (len(entry) < 12 || len(entry) > 72 || !validPublishText(entry, 72, false) || strings.TrimSpace(entry) != entry || clearEntry) {
		form.Errors["entry_key"] = "新密钥须为 12 至 72 字节，首尾无空格。设置和清除请选择一项。"
	}
	if len(form.Errors) != 0 {
		show(http.StatusUnprocessableEntity)
		return
	}
	var entryHash []byte
	if entry != "" {
		var err error
		entryHash, err = bcrypt.GenerateFromPassword([]byte(entry), bcrypt.DefaultCost)
		if err != nil {
			app.databaseError(w, r, err)
			return
		}
	}
	var missingTOTP bool
	err := pgx.BeginFunc(ctx, app.store.pool, func(tx pgx.Tx) error {
		var version int64
		var origin string
		if err := tx.QueryRow(ctx, `SELECT admin_entry_version, site_origin FROM site_settings WHERE singleton FOR UPDATE`).Scan(&version, &origin); err != nil {
			return err
		}
		if form.Values.Captcha != "off" && origin == "" {
			form.Errors["captcha"] = "请先在站点设置中填写网站域名。"
			return nil
		}
		if form.Values.RequireTOTP && !currentSite(r).Security.RequireTOTP {
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users u JOIN admin_groups g ON g.id = u.admin_group_id WHERE g.backend AND NOT EXISTS
				(SELECT 1 FROM admin_totp t WHERE t.user_id = u.id))`).Scan(&missingTOTP); err != nil || missingTOTP {
				return err
			}
		}
		_, err := tx.Exec(ctx, `UPDATE site_settings SET security_settings = $1, blocked_ips = $2,
			admin_entry_hash = CASE WHEN $3 <> '' THEN $3 WHEN $4 THEN '' ELSE admin_entry_hash END,
			admin_entry_version = CASE WHEN $3 <> '' THEN nextval('admin_entry_versions') WHEN $4 THEN 0 ELSE $5 END
			WHERE singleton`, form.Values, prefixes, string(entryHash), clearEntry, version)
		return err
	})
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	if missingTOTP {
		form.Errors["totp"] = "请先让所有管理员绑定各自的验证器，再开启强制双重认证。"
	}
	if len(form.Errors) != 0 {
		show(http.StatusUnprocessableEntity)
		return
	}
	seeOther(w, r, adminSecurityPath+"?saved=1")
}

func readSecuritySettings(input url.Values) (securitySettings, map[string]string) {
	issues := make(map[string]string)
	limit, err := strconv.Atoi(input.Get("login_limit"))
	if err != nil || limit < 1 || limit > 100 {
		issues["login_limit"] = "请输入 1 至 100 之间的整数。"
	}
	settings := securitySettings{LoginLimit: limit, RequireTOTP: input.Get("totp") == "on",
		WordAction: input.Get("word_action"), TextMode: input.Get("text_mode"), Captcha: input.Get("captcha")}
	if input.Get("totp") != "on" && input.Get("totp") != "off" {
		issues["totp"] = "请选择有效选项。"
	}
	if settings.WordAction != "mask" && settings.WordAction != "reject" && settings.WordAction != "review" {
		issues["word_action"] = "请选择有效的处置策略。"
	}
	if settings.TextMode != "escaped" && settings.TextMode != "strip" {
		issues["text_mode"] = "请选择有效的内容净化方式。"
	}
	if settings.Captcha != "off" && settings.Captcha != "register" && settings.Captcha != "all" {
		issues["captcha"] = "请选择有效的验证范围。"
	}
	settings.Words, err = parseSensitiveWords(input.Get("words"))
	if err != nil {
		issues["words"] = err.Error()
	}
	return settings, issues
}

func parseBlockedIPs(input string) ([]netip.Prefix, bool) {
	prefixes := []netip.Prefix{}
	seen := make(map[netip.Prefix]bool)
	for _, line := range strings.Split(input, "\n") {
		value := strings.TrimSpace(line)
		if value == "" {
			continue
		}
		if strings.HasSuffix(value, ".*") {
			parts := strings.Split(strings.TrimSuffix(value, ".*"), ".")
			if len(parts) > 3 {
				return nil, false
			}
			value = strings.Join(parts, ".") + strings.Repeat(".0", 4-len(parts)) + "/" + strconv.Itoa(8*len(parts))
		}
		prefix, err := netip.ParsePrefix(value)
		if err != nil {
			ip, err := netip.ParseAddr(value)
			if err != nil || ip.Zone() != "" {
				return nil, false
			}
			prefix = netip.PrefixFrom(ip, ip.BitLen())
		}
		if prefix.Addr().Is4In6() {
			if prefix.Bits() < 96 {
				return nil, false
			}
			prefix = netip.PrefixFrom(prefix.Addr().Unmap(), prefix.Bits()-96)
		}
		prefix = prefix.Masked()
		if !seen[prefix] {
			prefixes = append(prefixes, prefix)
			seen[prefix] = true
		}
		if len(prefixes) > 256 {
			return nil, false
		}
	}
	return prefixes, true
}

func loadSecuritySettings(ctx context.Context, tx pgx.Tx) (securitySettings, error) {
	var settings securitySettings
	err := tx.QueryRow(ctx, `SELECT security_settings FROM site_settings WHERE singleton FOR SHARE`).Scan(&settings)
	return settings, err
}
