package web

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"
)

var (
	usernamePattern  = regexp.MustCompile(`^[a-z0-9_]{3,32}$`)
	errInstalled     = errors.New("forum is already installed")
	errUsernameTaken = errors.New("username is already in use")
)

type formView struct {
	SiteName          string
	Username          string
	Next              string
	Registered        bool
	PasswordReset     bool
	AccountClosed     bool
	Maintenance       bool
	RegisterAvailable bool
	AdminOTP          bool
	CaptchaKey        string
	Errors            map[string]string
}

func (app *web) setup(w http.ResponseWriter, r *http.Request) {
	form := formView{SiteName: "NextBuf"}
	if r.Method != http.MethodPost {
		renderPage(w, r, http.StatusOK, "setup.html", form)
		return
	}
	if !parseForm(w, r) {
		form.Errors = map[string]string{"form": "无法读取表单，请重新填写后提交。"}
		renderPage(w, r, http.StatusBadRequest, "setup.html", form)
		return
	}

	name := strings.TrimSpace(r.PostForm.Get("site_name"))
	username := strings.ToLower(strings.TrimSpace(r.PostForm.Get("username")))
	password := r.PostForm.Get("password")
	issues := make(map[string]string)
	if name == "" || !utf8.ValidString(name) || utf8.RuneCountInString(name) > 60 || strings.ContainsFunc(name, unicode.IsControl) {
		issues["site_name"] = "请输入 1 至 60 个字符的站点名称。"
	}
	validateCredentials(issues, username, password, r.PostForm.Get("confirm_password"))
	form = formView{SiteName: name, Username: username, Errors: issues}
	if len(issues) != 0 {
		renderPage(w, r, http.StatusUnprocessableEntity, "setup.html", form)
		return
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		app.problem(w, r, http.StatusInternalServerError)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	err = app.store.install(ctx, name, username, string(hash))
	switch {
	case errors.Is(err, errInstalled):
		seeOther(w, r, "/")
	case errors.Is(err, errUsernameTaken):
		issues["username"] = "这个用户名已存在，请使用其他用户名。"
		renderPage(w, r, http.StatusUnprocessableEntity, "setup.html", form)
	case err != nil:
		app.databaseError(w, r, err)
	default:
		seeOther(w, r, "/")
	}
}

func validateCredentials(issues map[string]string, username, password, confirmation string) {
	if !usernamePattern.MatchString(username) {
		issues["username"] = "用户名须包含 3 至 32 个英文字母、数字或下划线。"
	}
	validatePassword(issues, password, confirmation)
}

func validatePassword(issues map[string]string, password, confirmation string) {
	if !utf8.ValidString(password) || utf8.RuneCountInString(password) < 6 || len(password) > 72 {
		issues["password"] = "密码至少需要 6 个字符，且最多 72 字节。"
	}
	if password != confirmation {
		issues["confirm_password"] = "两次输入的密码不一致。"
	}
}

func (s store) install(ctx context.Context, name, username, passwordHash string) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		result, err := tx.Exec(ctx, `INSERT INTO site_settings (name) VALUES ($1) ON CONFLICT DO NOTHING`, name)
		if err != nil {
			return err
		}
		if result.RowsAffected() == 0 {
			return errInstalled
		}
		result, err = tx.Exec(ctx, `
			INSERT INTO users (username, display_name, password_hash, is_admin, admin_group_id)
			VALUES ($1, $1, $2, true, 99) ON CONFLICT (username) DO NOTHING
		`, username, passwordHash)
		if err != nil {
			return err
		}
		if result.RowsAffected() == 0 {
			return errUsernameTaken
		}
		_, err = tx.Exec(ctx, `INSERT INTO nodes (slug, name, description)
			SELECT 'general', '综合讨论', '分享观点、交流经验和提出问题。'
			WHERE NOT EXISTS (SELECT FROM nodes)`)
		return err
	})
}

func parseForm(w http.ResponseWriter, r *http.Request) bool {
	return parseFormWithLimit(w, r, 8<<10)
}

func parseFormWithLimit(w http.ResponseWriter, r *http.Request, limit int64) bool {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	return r.ParseForm() == nil
}

func seeOther(w http.ResponseWriter, r *http.Request, path string) {
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, path, http.StatusSeeOther)
}
