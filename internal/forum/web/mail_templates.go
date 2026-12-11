package web

import (
	"context"
	"errors"
	"html"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"nextbuf/internal/forum/mail"
)

const (
	adminMailPreviewPath    = adminMailPath + "/preview"
	registrationMailMinutes = 30
)

func (s store) loadMailTemplate(ctx context.Context, kind mail.Kind) (mail.Template, error) {
	var value mail.Template
	err := s.pool.QueryRow(ctx, `SELECT subject, html_body FROM mail_templates WHERE kind = $1`, kind.Key).Scan(&value.Subject, &value.HTML)
	if errors.Is(err, pgx.ErrNoRows) {
		return kind.DefaultTemplate(), nil
	}
	return value, err
}

func mailVariables(site siteSettings, name string) map[string]string {
	return map[string]string{"site_name": site.Name, "recipient_name": name,
		"site_url": site.Origin, "date": site.Time.Absolute(time.Now())}
}

func mailPreviewVariables(kind mail.Kind, site siteSettings) map[string]string {
	vars := mailVariables(site, "示例用户")
	if vars["site_url"] == "" {
		vars["site_url"] = "https://forum.example.invalid"
	}
	if kind.Link != "" {
		vars[kind.Link] = "https://forum.example.invalid/" + kind.Key + "?token=preview"
		vars["expires_in_minutes"] = strconv.Itoa(registrationMailMinutes)
	}
	return vars
}

type mailTemplateForm struct {
	Selected  mail.Kind
	Types     []mail.Kind
	Variables []string
	Values    mail.Template
	Saved     bool
	Error     string
}

func (app *web) adminMailTemplates(w http.ResponseWriter, r *http.Request, data view) {
	if !app.loadMailTemplateEditor(w, r, &data) {
		return
	}
	editor := &data.MailForm.Editor
	if r.Method == http.MethodPost {
		if !parseFormWithLimit(w, r, 128<<10) {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
		editor.Values = mailTemplateInput(r)
		_, editor.Error = editor.Selected.Validate(editor.Values, mailPreviewVariables(editor.Selected, currentSite(r)))
		if editor.Error != "" {
			app.render(w, r, http.StatusUnprocessableEntity, data)
			return
		}
		if _, err := app.store.pool.Exec(r.Context(), `INSERT INTO mail_templates (kind, subject, html_body) VALUES ($1, $2, $3)
			ON CONFLICT (kind) DO UPDATE SET subject = EXCLUDED.subject, html_body = EXCLUDED.html_body`,
			editor.Selected.Key, editor.Values.Subject, editor.Values.HTML); err != nil {
			app.databaseError(w, r, err)
			return
		}
		seeOther(w, r, adminMailPath+"?"+url.Values{"tab": {"templates"}, "kind": {editor.Selected.Key}, "saved": {"1"}}.Encode())
		return
	}
	editor.Saved = r.URL.Query().Get("saved") == "1"
	app.render(w, r, http.StatusOK, data)
}

func (app *web) loadMailTemplateEditor(w http.ResponseWriter, r *http.Request, data *view) bool {
	kind, ok := mail.FindKind(r.URL.Query().Get("kind"))
	if !ok {
		app.problem(w, r, http.StatusNotFound)
		return false
	}
	value, err := app.store.loadMailTemplate(r.Context(), kind)
	if err != nil {
		app.databaseError(w, r, err)
		return false
	}
	data.MailForm.Editor = mailTemplateForm{Selected: kind, Types: mail.Kinds(), Variables: kind.Variables(), Values: value}
	return true
}

func mailTemplateInput(r *http.Request) mail.Template {
	return mail.Template{Subject: strings.TrimSpace(r.PostForm.Get("subject")), HTML: strings.TrimSpace(r.PostForm.Get("html_body"))}
}

func (app *web) adminMailPreview(w http.ResponseWriter, r *http.Request, _ sessionUser) {
	kind, ok := mail.FindKind(r.URL.Query().Get("kind"))
	if !ok {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	var value mail.Template
	if r.Method == http.MethodPost {
		if !parseFormWithLimit(w, r, 128<<10) {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
		value = mailTemplateInput(r)
	} else {
		var err error
		value, err = app.store.loadMailTemplate(r.Context(), kind)
		if err != nil {
			app.databaseError(w, r, err)
			return
		}
	}
	message, issue := kind.Validate(value, mailPreviewVariables(kind, currentSite(r)))
	header := w.Header()
	header.Set("Cache-Control", "no-store")
	header.Set("Referrer-Policy", "no-referrer")
	header.Set("Content-Security-Policy", "sandbox; default-src 'none'; style-src 'unsafe-inline'; img-src data:; base-uri 'none'; form-action 'none'; frame-ancestors 'self'")
	header.Set("Content-Type", "text/html; charset=utf-8")
	if issue != "" {
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = w.Write([]byte("<!doctype html><meta charset=utf-8><p>" + html.EscapeString(issue) + "</p>"))
		return
	}
	_, _ = w.Write([]byte(`<!doctype html><meta charset="utf-8"><p style="margin:0 auto 16px;max-width:640px;font:600 14px system-ui;color:#18181b">` +
		html.EscapeString(message.Subject) + "</p>" + message.HTML))
}
