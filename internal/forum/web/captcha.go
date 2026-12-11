package web

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const turnstileOrigin = "https://challenges.cloudflare.com"

var errCaptchaChanged = errors.New("captcha settings changed")

type turnstile struct {
	siteKey, secret string
	client          *http.Client
}

func configuredTurnstile() turnstile {
	return turnstile{
		siteKey: strings.TrimSpace(os.Getenv("NEXTBUF_TURNSTILE_SITE_KEY")),
		secret:  strings.TrimSpace(os.Getenv("NEXTBUF_TURNSTILE_SECRET_KEY")),
		client: &http.Client{Timeout: 4 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}},
	}
}

func (t turnstile) available(site siteSettings) bool {
	return t.siteKey != "" && t.secret != "" && site.Origin != ""
}

func (app *web) verifyCaptcha(r *http.Request, form *formView, action string) bool {
	token := r.PostForm.Get("cf-turnstile-response")
	site := currentSite(r)
	if !app.captcha.available(site) {
		form.Errors["form"] = "人机验证暂时不可用，请联系管理员。"
		return false
	}
	if token == "" || len(token) > 2048 {
		form.Errors["form"] = "请完成人机验证后重新提交。"
		return false
	}
	values := url.Values{"secret": {app.captcha.secret}, "response": {token}}
	if ip := app.clientIP(r); ip.IsValid() {
		values.Set("remoteip", ip.String())
	}
	request, err := http.NewRequestWithContext(r.Context(), http.MethodPost, turnstileOrigin+"/turnstile/v0/siteverify", strings.NewReader(values.Encode()))
	if err != nil {
		form.Errors["form"] = "人机验证暂时不可用，请稍后重试。"
		return false
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := app.captcha.client.Do(request)
	if err != nil {
		form.Errors["form"] = "人机验证暂时不可用，请稍后重试。"
		return false
	}
	defer response.Body.Close()
	var result struct {
		Success          bool
		Action, Hostname string
	}
	if response.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(response.Body, 8192)).Decode(&result) != nil {
		form.Errors["form"] = "人机验证暂时不可用，请稍后重试。"
		return false
	}
	origin, _ := url.Parse(site.Origin)
	if !result.Success || result.Action != action || origin == nil || !strings.EqualFold(origin.Hostname(), result.Hostname) {
		form.Errors["form"] = "人机验证失败或已过期，请重新验证。"
		return false
	}
	return true
}
