package mail

import (
	"bytes"
	"errors"
	htmltemplate "html/template"
	"regexp"
	"slices"
	"strings"
	texttemplate "text/template"
	"unicode"
	"unicode/utf8"
)

const RegistrationKind = "registration"

func Kinds() []Kind { return slices.Clone(mailTemplateTypes) }

type Template struct {
	Subject, HTML string
}

type Kind struct {
	Key, Label, Hint string
	Link, Button     string
	Intro, Closing   string
}

var mailTemplateTypes = []Kind{
	{RegistrationKind, "注册验证", "开启邮箱验证激活后，用户提交注册信息时发送。",
		"verification_url", "验证邮箱并完成注册", "您正在注册 {{site_name}}。请验证邮箱并设置密码。", "如果您没有申请注册，可以忽略此邮件。"},
	{"reset", "找回密码", "会员申请找回密码时向可用于恢复的绑定邮箱发送重置链接。",
		"reset_url", "重置密码", "我们收到了您在 {{site_name}} 的密码重置请求。", "如果您没有发起请求，可以忽略此邮件。"},
	{"reset-complete", "密码已重置通知", "通过邮件重置密码成功后发送给已验证的绑定邮箱。",
		"", "", "您在 {{site_name}} 的密码已于 {{date}} 重置。", "如果您没有进行此操作，请尽快联系社区管理员。"},
	{"change", "验证新邮箱", "申请更换绑定邮箱时发送给新地址。",
		"verification_url", "验证新邮箱", "您申请更换在 {{site_name}} 绑定的邮箱。请验证此新地址。", "如果您没有发起请求，可以忽略此邮件。"},
	{"change-complete", "邮箱换绑通知", "换绑完成后发送给原已验证地址。",
		"", "", "您在 {{site_name}} 绑定的邮箱已于 {{date}} 更换。", "如果您没有进行此操作，请尽快联系社区管理员。"},
}

func FindKind(key string) (Kind, bool) {
	if key == "" {
		key = RegistrationKind
	}
	for _, kind := range mailTemplateTypes {
		if kind.Key == key {
			return kind, true
		}
	}
	return Kind{}, false
}

func (kind Kind) Variables() []string {
	variables := []string{"site_name", "recipient_name", "date", "site_url"}
	if kind.Link != "" {
		variables = append(variables, kind.Link, "expires_in_minutes")
	}
	return variables
}

func (kind Kind) plainBody() string {
	body := "{{recipient_name}}，您好：\n\n" + kind.Intro + "\n\n"
	if kind.Link != "" {
		body += "打开此链接继续操作（{{expires_in_minutes}} 分钟内有效）：\n{{" + kind.Link + "}}\n\n"
	}
	return body + kind.Closing + "\n\n此邮件由 {{site_name}} 自动发送，请勿直接回复。"
}

func (kind Kind) DefaultTemplate() Template {
	action := ""
	if kind.Link != "" {
		link := "{{" + kind.Link + "}}"
		action = `<p style="margin:24px 0"><a href="` + link + `" style="display:inline-block;padding:11px 18px;border-radius:8px;background:#4f46e5;color:#ffffff;text-decoration:none;font-weight:600">` + kind.Button + `</a></p>
<p>链接将在 <strong>{{expires_in_minutes}}</strong> 分钟后失效。</p>
<p style="color:#52525b;font-size:13px;overflow-wrap:anywhere">如果按钮无法打开，请复制以下链接到浏览器：<br><a href="` + link + `" style="color:#4338ca">` + link + `</a></p>`
	}
	return Template{
		Subject: "【{{site_name}}】" + kind.Label,
		HTML: `<!doctype html>
<html lang="zh-CN">
<head><meta charset="UTF-8"><meta name="viewport" content="width=device-width, initial-scale=1.0"></head>
<body style="margin:0;padding:20px;background:#f4f4f5;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',sans-serif;color:#18181b">
<table role="presentation" width="100%" cellspacing="0" cellpadding="0" style="max-width:640px;margin:0 auto;background:#ffffff;border-radius:12px;overflow:hidden">
<tr><td style="background:#4f46e5;color:#ffffff;padding:24px 28px"><h1 style="margin:0;font-size:24px;line-height:1.25">` + kind.Label + `</h1></td></tr>
<tr><td style="padding:24px 28px;font-size:15px;line-height:1.7">
<p style="margin-top:0">{{recipient_name}}，您好：</p>
<p>` + kind.Intro + `</p>
` + action + `
<p style="color:#52525b;font-size:13px">` + kind.Closing + `</p>
</td></tr>
<tr><td style="padding:16px 28px;background:#fafafa;color:#52525b;font-size:12px">此邮件由 {{site_name}} 自动发送，请勿直接回复。</td></tr>
</table>
</body>
</html>`,
	}
}

var mailPlaceholder = regexp.MustCompile(`\{\{[a-z_]+\}\}|\{\{`)

func expandMailPlaceholders(source string, variables []string) (string, error) {
	var unknown bool
	converted := mailPlaceholder.ReplaceAllStringFunc(source, func(match string) string {
		key := strings.TrimSuffix(strings.TrimPrefix(match, "{{"), "}}")
		if !slices.Contains(variables, key) {
			unknown = true
		}
		return "{{." + key + "}}"
	})
	if unknown {
		return "", errors.New("请使用列表中的模板变量，格式为 {{变量名}}。")
	}
	return converted, nil
}

func (kind Kind) Render(value Template, vars map[string]string) (Message, error) {
	var message Message
	variables := kind.Variables()
	for _, entry := range []struct {
		source string
		dest   *string
	}{{value.Subject, &message.Subject}, {kind.plainBody(), &message.Text}} {
		source, err := expandMailPlaceholders(entry.source, variables)
		if err != nil {
			return Message{}, err
		}
		tmpl, err := texttemplate.New("mail").Option("missingkey=error").Parse(source)
		if err != nil {
			return Message{}, err
		}
		var out bytes.Buffer
		if err := tmpl.Execute(&out, vars); err != nil {
			return Message{}, err
		}
		*entry.dest = out.String()
	}
	source, err := expandMailPlaceholders(value.HTML, variables)
	if err != nil {
		return Message{}, err
	}
	tmpl, err := htmltemplate.New("mail").Option("missingkey=error").Parse(source)
	if err != nil {
		return Message{}, err
	}
	var out bytes.Buffer
	if err := tmpl.Execute(&out, vars); err != nil {
		return Message{}, err
	}
	message.HTML = out.String()
	return message, nil
}

func (kind Kind) Validate(value Template, sample map[string]string) (Message, string) {
	if value.Subject == "" || len(value.Subject) > 200 || !utf8.ValidString(value.Subject) || strings.ContainsFunc(value.Subject, unicode.IsControl) {
		return Message{}, "请输入最多 200 字节的单行主题。"
	}
	if value.HTML == "" || len(value.HTML) > 32<<10 || !utf8.ValidString(value.HTML) || strings.ContainsRune(value.HTML, 0) {
		return Message{}, "请输入最多 32 KiB 的 HTML 正文。"
	}
	if kind.Link != "" {
		href := regexp.MustCompile(`(?i)\shref\s*=\s*(?:"\{\{` + kind.Link + `\}\}"|'\{\{` + kind.Link + `\}\}')`)
		if !href.MatchString(value.HTML) {
			return Message{}, "请在正文中保留可点击的操作链接，例如 <a href=\"{{" + kind.Link + "}}\">继续操作</a>。"
		}
	}
	message, err := kind.Render(value, sample)
	if err != nil {
		if err.Error() == "请使用列表中的模板变量，格式为 {{变量名}}。" {
			return Message{}, err.Error()
		}
		return Message{}, "无法渲染 HTML。请检查变量的位置和标签是否完整。"
	}
	return message, ""
}
