package web

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"image"
	"io"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"nextbuf/internal/forum/media"
	"nextbuf/internal/themes/default"
)

const (
	memberProfileCoverPath   = memberProfileSettingsPath + "/cover"
	adminProfileCoverPath    = adminSiteSettingsPath + "/profile-cover"
	siteProfileCoverAsset    = "/assets/branding/profile-cover"
	memberProfileCoverAssets = "/assets/profile-covers/"
)

func memberProfileCoverURL(id int64) string {
	return fmt.Sprintf("%s%d", memberProfileCoverAssets, id)
}

func (settings siteSettings) ProfileCoverURL() string {
	if settings.HasProfileCover {
		return siteProfileCoverAsset
	}
	return defaulttheme.ProfileCoverURL
}

func readProfileCover(w http.ResponseWriter, r *http.Request) ([]byte, string, int) {
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(80 * time.Second))
	if !parseSettingsImageForm(w, r, 8<<10, 1) {
		return nil, "无法读取上传表单，请选择 2 MB 以内的图片。", http.StatusBadRequest
	}
	switch r.PostForm.Get("action") {
	case "reset":
		return nil, "", 0
	case "upload":
	default:
		return nil, "请选择上传或恢复默认。", http.StatusBadRequest
	}
	if r.MultipartForm == nil {
		return nil, "请选择一张 2 MB 以内的图片。", http.StatusUnprocessableEntity
	}
	files := r.MultipartForm.File["cover_file"]
	if len(files) != 1 || files[0].Size <= 0 || files[0].Size > settingsImageMax {
		return nil, "请选择一张 2 MB 以内的图片。", http.StatusUnprocessableEntity
	}
	file, err := files[0].Open()
	if err != nil {
		return nil, "无法读取上传的图片。", http.StatusUnprocessableEntity
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, settingsImageMax))
	if err != nil || !validProfileCover(data) {
		return nil, "请选择有效的静态 JPG、PNG 或 WebP 图片，宽高不超过 4096 像素，总像素不超过 800 万。", http.StatusUnprocessableEntity
	}
	return data, "", 0
}

func validProfileCover(data []byte) bool {
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || config.Width < 1 || config.Height < 1 || config.Width > 4096 || config.Height > 4096 ||
		config.Width*config.Height > media.MaxImagePixels {
		return false
	}
	switch format {
	case "jpeg":
	case "png":
		if media.AnimatedPNG(bytes.NewReader(data)) {
			return false
		}
	case "webp":
		if media.AnimatedWebP(bytes.NewReader(data)) {
			return false
		}
	default:
		return false
	}
	_, _, err = image.Decode(bytes.NewReader(data))
	return err == nil
}

func (app *web) updateMemberProfileCover(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	if actor.Silenced {
		app.problem(w, r, http.StatusForbidden)
		return
	}
	cover, issue, status := readProfileCover(w, r)
	ctx := r.Context()
	if status != 0 {
		form, err := app.store.memberProfileSettings(ctx, actor.ID)
		if err != nil {
			app.databaseError(w, r, err)
			return
		}
		form.CoverError = issue
		data := view{Kind: "member-settings", Title: "个人资料 · 我的设置", User: actor}
		data.MemberSettings.Profile = form
		app.renderMemberSettings(w, r, status, data, memberProfileSettingsTab)
		return
	}
	err := app.store.saveProfilePreference(ctx, actor.ID, true, false, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE users SET profile_cover = $2 WHERE id = $1`, actor.ID, cover)
		return err
	})
	switch {
	case err == nil:
		seeOther(w, r, currentSite(r).Links.UserPath(actor.Username))
	case errors.Is(err, errTrustPermission):
		app.problem(w, r, http.StatusForbidden)
	default:
		app.databaseError(w, r, err)
	}
}

func (app *web) updateSiteProfileCover(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	cover, issue, status := readProfileCover(w, r)
	if status != 0 {
		data := view{Kind: "admin-site-settings", Title: "站点设置", User: actor, AdminPage: true}
		data.SettingsForm = siteSettingsForm{Values: currentSite(r), CoverError: issue}
		app.render(w, r, status, data)
		return
	}
	ctx := r.Context()
	err := pgx.BeginFunc(ctx, app.store.pool, func(tx pgx.Tx) error {
		result, err := tx.Exec(ctx, `UPDATE site_settings SET profile_cover = $1 WHERE singleton AND profile_cover IS DISTINCT FROM $1`, cover)
		if err != nil || result.RowsAffected() == 0 {
			return err
		}
		return recordForumEvent(ctx, tx, "site_profile_cover_updated", 0, 0, 0, actor.ID)
	})
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	seeOther(w, r, adminSiteSettingsPath+"?cover_saved=1#site-profile-cover")
}

func (app *web) serveProfileCover(w http.ResponseWriter, r *http.Request) {
	var cover []byte
	var err error
	if r.URL.Path == siteProfileCoverAsset {
		err = app.store.pool.QueryRow(r.Context(), `SELECT profile_cover FROM site_settings WHERE singleton`).Scan(&cover)
	} else {
		id := parseAdminNodeID(r.PathValue("id"))
		err = app.store.pool.QueryRow(r.Context(), `SELECT profile_cover FROM users WHERE id = $1 AND account_closed_at IS NULL`, id).Scan(&cover)
	}
	if err != nil || len(cover) == 0 {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", http.DetectContentType(cover))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-cache")
	w.Header().Set("ETag", fmt.Sprintf(`"%x"`, sha256.Sum256(cover)))
	http.ServeContent(w, r, "profile-cover", time.Time{}, bytes.NewReader(cover))
}
