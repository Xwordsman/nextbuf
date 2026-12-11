package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	examplethemes "nextbuf/examples/themes"
	"nextbuf/internal/themes"
)

const (
	adminPluginsPath      = adminPath + "/extensions/plugins"
	adminPluginTogglePath = adminPluginsPath + "/toggle"
	adminThemesPath       = adminPath + "/extensions/themes"
	themeAssetPrefix      = "/assets/themes/"
)

type forumTheme struct {
	ID, Name, Version, Description, Hash, BundleHash string
}

func (theme forumTheme) bundleRef() themes.BundleRef {
	return themes.BundleRef{ID: theme.ID, Version: theme.Version, BundleHash: theme.BundleHash}
}

func (theme forumTheme) AssetURL() string {
	if theme.Hash == "" {
		return ""
	}
	return themeAssetPrefix + theme.ID + "/" + theme.Hash + ".css"
}

func (actor sessionUser) previewTheme(site siteSettings) forumTheme {
	if actor.mayPreviewTheme(site) {
		return actor.ThemePreview
	}
	return forumTheme{}
}

func (actor sessionUser) mayPreviewTheme(site siteSettings) bool {
	return actor.IsAdmin && (site.AdminEntryVersion == 0 || actor.AdminEntryVersion == site.AdminEntryVersion)
}

type adminThemesView struct {
	Items                    []forumTheme
	Active, Preview          forumTheme
	DevAvailable, DevPreview bool
	Notice, Error            string
}

func isAdminExtensionPath(path string) bool {
	uri, err := url.ParseRequestURI(path)
	if err != nil || uri.EscapedPath() != uri.Path {
		return false
	}
	if isInviteDestination(uri.Path, adminInvitePath) || pluginPagePath(uri.Path, adminOAuthPath) || payManagementDestination(uri.Path, adminPayPath) {
		return true
	}
	if isVerificationDestination(uri.Path, adminVerifyPath) || isVerificationDestination(uri.Path, adminTipPath) || isVerificationDestination(uri.Path, adminBlackhousePath) || shopDestination(uri.Path, adminShopPath) || adsDestination(uri.Path, adminAdsPath) {
		return true
	}
	if id, ok := strings.CutPrefix(uri.Path, adminVerifyPath+"/review/"); ok {
		return parseAdminNodeID(id) > 0
	}
	switch uri.Path {
	case adminPluginsPath, adminPluginTogglePath, adminCheckInPath, adminMarkdownPath, adminBlackhousePath, adminOnlineUsersPath, adminUserCardPath, adminPostEnhancePath, adminAIAgentsPath, adminThemesPath, adminThemesPath + "/sample", adminThemesPath + "/sample-zip":
		return true
	}
	if ref, ok := strings.CutPrefix(uri.Path, adminThemesPath+"/export/"); ok {
		id, version, hasVersion := strings.Cut(ref, "/")
		return themes.ValidID(id) && id != themes.DefaultID && (!hasVersion || themes.ValidVersion(version))
	}
	return false
}

func (app *web) registerAdminExtensionRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET "+adminPluginsPath, app.adminOnly(app.adminPlugins))
	mux.HandleFunc("POST "+adminPluginsPath, app.adminOnly(app.importPlugin))
	mux.HandleFunc("POST "+adminPluginTogglePath, app.adminOnly(app.toggleBuiltinPlugin))
	mux.HandleFunc("GET "+adminCheckInPath, app.adminOnly(app.adminCheckIn))
	mux.HandleFunc("POST "+adminCheckInPath, app.adminOnly(app.adminCheckIn))
	mux.HandleFunc("GET "+adminMarkdownPath, app.adminOnly(app.adminMarkdown))
	mux.HandleFunc("POST "+adminMarkdownPath, app.adminOnly(app.adminMarkdown))
	mux.HandleFunc("GET "+adminBlackhousePath, app.adminOnly(app.adminBlackhouse))
	mux.HandleFunc("GET "+adminBlackhousePath+"/page/{page}", app.adminOnly(app.adminBlackhouse))
	mux.HandleFunc("POST "+adminBlackhousePath, app.adminOnly(app.adminBlackhouse))
	mux.HandleFunc("GET "+adminOnlineUsersPath, app.adminOnly(app.adminOnlineUsers))
	mux.HandleFunc("POST "+adminOnlineUsersPath, app.adminOnly(app.adminOnlineUsers))
	mux.HandleFunc("GET "+adminInvitePath, app.adminOnly(app.adminInvites))
	mux.HandleFunc("GET "+adminInvitePath+"/page/{page}", app.adminOnly(app.adminInvites))
	mux.HandleFunc("POST "+adminInvitePath, app.adminOnly(app.adminInvites))
	mux.HandleFunc("POST "+adminInvitePath+"/page/{page}", app.adminOnly(app.adminInvites))
	mux.HandleFunc("GET "+adminAIAgentsPath, app.adminOnly(privateRoute(app.adminAIAgents)))
	mux.HandleFunc("POST "+adminAIAgentsPath, app.adminOnly(privateRoute(app.adminAIAgents)))
	mux.HandleFunc("GET "+adminUserCardPath, app.adminOnly(app.adminUserCard))
	mux.HandleFunc("POST "+adminUserCardPath, app.adminOnly(app.adminUserCard))
	mux.HandleFunc("GET "+adminVerifyPath, app.adminOnly(app.adminVerification))
	mux.HandleFunc("GET "+adminVerifyPath+"/page/{page}", app.adminOnly(app.adminVerification))
	mux.HandleFunc("POST "+adminVerifyPath, app.adminOnly(app.adminVerification))
	mux.HandleFunc("GET "+adminVerifyPath+"/review/{id}", app.adminOnly(privateRoute(app.reviewVerification)))
	mux.HandleFunc("POST "+adminVerifyPath+"/review/{id}", app.adminOnly(privateRoute(app.reviewVerification)))
	mux.HandleFunc("GET "+adminVerifyPath+"/review/{id}/document/{kind}", app.adminOnly(privateRoute(app.reviewVerificationDocument)))
	mux.HandleFunc("GET "+adminTipPath, app.adminOnly(app.adminTip))
	mux.HandleFunc("GET "+adminTipPath+"/page/{page}", app.adminOnly(app.adminTip))
	mux.HandleFunc("POST "+adminTipPath, app.adminOnly(app.adminTip))
	mux.HandleFunc("GET "+adminPostEnhancePath, app.adminOnly(app.adminPostEnhance))
	mux.HandleFunc("POST "+adminPostEnhancePath, app.adminOnly(app.adminPostEnhance))
	mux.HandleFunc("GET "+adminThemesPath, app.adminOnly(app.adminThemes))
	mux.HandleFunc("POST "+adminThemesPath, app.adminOnly(app.changeTheme))
	mux.HandleFunc("POST "+adminThemesPath+"/install", app.adminOnly(app.installTheme))
	mux.HandleFunc("GET "+adminThemesPath+"/sample", app.adminOnly(func(w http.ResponseWriter, _ *http.Request, _ sessionUser) {
		downloadTheme(w, "nextbuf-compact.json", "application/json; charset=utf-8", examplethemes.CompactJSON())
	}))
	mux.HandleFunc("GET "+adminThemesPath+"/sample-zip", app.adminOnly(app.downloadThemeExample))
	mux.HandleFunc("GET "+adminThemesPath+"/export/{id}", app.adminOnly(app.exportTheme))
	mux.HandleFunc("GET "+adminThemesPath+"/export/{id}/{version}", app.adminOnly(app.exportTheme))
	mux.HandleFunc("GET "+themeAssetPrefix+"{id}/{asset}", app.serveThemeCSS)
	mux.HandleFunc("GET "+themeAssetPrefix+"{id}/{version}/{hash}/{asset}", app.serveInstalledThemeAsset)
	mux.HandleFunc("GET "+themeDevAssetPrefix+"{hash}/{asset}", app.adminOnly(app.serveDevelopmentThemeAsset))
}

func (app *web) downloadThemeExample(w http.ResponseWriter, r *http.Request, _ sessionUser) {
	archive, err := examplethemes.PaperZIP()
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	downloadTheme(w, "paper-1.0.0.zip", "application/zip", archive)
}

func (app *web) adminThemes(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	app.renderThemeAdmin(w, r, actor, http.StatusOK, "")
}

func (app *web) renderThemeAdmin(w http.ResponseWriter, r *http.Request, actor sessionUser, status int, issue string) {
	notices := map[string]string{
		"installed": "主题已安装，可以预览或启用。",
		"activated": "全站主题已更新。",
		"removed":   "主题已卸载。",
		"stopped":   "已退出主题预览。",
	}
	data := adminThemesView{Active: currentSite(r).Appearance, Preview: actor.ThemePreview,
		DevAvailable: app.allowDevelopmentTheme(r), DevPreview: actor.ThemePreviewLocal,
		Notice: notices[r.URL.Query().Get("notice")], Error: issue}
	rows, err := app.store.pool.Query(r.Context(), `SELECT id, name, version, description, '', COALESCE(bundle_hash, '') FROM forum_themes
		ORDER BY (id = $1 AND version = $2) DESC, (id = 'default') DESC, lower(name), id, version`, data.Active.ID, data.Active.Version)
	if err == nil {
		data.Items, err = pgx.CollectRows(rows, pgx.RowToStructByPos[forumTheme])
	}
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	app.render(w, r, status, view{Kind: "admin-themes", Title: "主题管理", AdminPage: true, User: actor, AdminThemes: data})
}

func (app *web) installTheme(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	raw, isZIP, err := uploadedTheme(w, r)
	if err != nil {
		app.renderThemeAdmin(w, r, actor, http.StatusUnprocessableEntity, err.Error())
		return
	}
	var theme forumTheme
	var manifest []byte
	var css string
	var bundle *themes.Bundle
	if isZIP {
		bundle, err = themes.ReadZIP(raw)
		if err == nil {
			m := bundle.Manifest()
			theme = forumTheme{ID: m.ID, Name: m.Name, Version: m.Version, Description: m.Description, BundleHash: bundle.Hash()}
			manifest = bundle.ManifestJSON()
		}
	} else {
		var pack themes.Appearance
		pack, err = themes.ReadAppearance(raw)
		if err == nil {
			theme = forumTheme{ID: pack.ID, Name: pack.Name, Version: pack.Version, Description: pack.Description}
			manifest, err = json.Marshal(pack)
			css = pack.Stylesheet()
		}
	}
	if err != nil {
		app.renderThemeAdmin(w, r, actor, http.StatusUnprocessableEntity, err.Error())
		return
	}
	ctx := r.Context()
	if bundle == nil {
		hash := sha256.Sum256([]byte(css))
		theme.Hash = hex.EncodeToString(hash[:])
	}
	var installed bool
	err = pgx.BeginFunc(ctx, app.store.pool, func(tx pgx.Tx) error {
		if _, err := lockThemeSettings(ctx, tx); err != nil {
			return err
		}
		result, err := tx.Exec(ctx, `INSERT INTO forum_themes (id, name, version, description, manifest, stylesheet, stylesheet_hash, bundle_hash)
			VALUES ($1, $2, $3, $4, $5, $6, NULLIF($7, ''), NULLIF($8, '')) ON CONFLICT (id, version) DO NOTHING`,
			theme.ID, theme.Name, theme.Version, theme.Description, manifest, css, theme.Hash, theme.BundleHash)
		if err != nil || result.RowsAffected() == 0 {
			return err
		}
		if bundle != nil {
			if err := app.themeFiles.Install(theme.bundleRef(), bundle); err != nil {
				return err
			}
		}
		installed = true
		return recordThemeEvent(ctx, tx, "forum_theme_installed", theme, actor.ID)
	})
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	if !installed {
		app.renderThemeAdmin(w, r, actor, http.StatusConflict, "该主题的这个版本已经安装。请更新主题包的版本号后再上传。")
		return
	}
	seeOther(w, r, adminThemesPath+"?notice=installed")
}

func uploadedTheme(w http.ResponseWriter, r *http.Request) ([]byte, bool, error) {
	r.Body = http.MaxBytesReader(w, r.Body, themes.MaxZIPSize+(8<<10))
	if err := r.ParseMultipartForm(themes.MaxZIPSize); err != nil {
		return nil, false, errors.New("请选择一个 16 KB 以内的 JSON 或 4 MiB 以内的 ZIP 主题包。")
	}
	defer r.MultipartForm.RemoveAll()
	files := r.MultipartForm.File["package"]
	if len(files) != 1 {
		return nil, false, errors.New("请选择一个主题包。")
	}
	ext := strings.ToLower(filepath.Ext(files[0].Filename))
	if ext != ".zip" && ext != ".json" || ext == ".json" && files[0].Size > themes.MaxJSONSize || files[0].Size > themes.MaxZIPSize {
		return nil, false, errors.New("请选择一个 16 KB 以内的 JSON 或 4 MiB 以内的 ZIP 主题包。")
	}
	file, err := files[0].Open()
	if err != nil {
		return nil, false, errors.New("无法打开主题文件。")
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, themes.MaxZIPSize+1))
	if err != nil {
		return nil, false, errors.New("无法读取主题文件。")
	}
	return raw, ext == ".zip", nil
}

func (app *web) changeTheme(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	if !parseForm(w, r) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	action, id, version := r.PostForm.Get("action"), r.PostForm.Get("id"), r.PostForm.Get("version")
	if action == "stop-preview" {
		if _, err := app.store.pool.Exec(r.Context(), clearThemePreview, sessionDigest(r)); err != nil {
			app.databaseError(w, r, err)
			return
		}
		seeOther(w, r, adminThemesPath+"?notice=stopped")
		return
	}
	if action == "preview-local" {
		app.previewDevelopmentTheme(w, r, actor)
		return
	}
	if !themes.ValidID(id) || version != "" && !themes.ValidVersion(version) || (action != "activate" && action != "preview" && action != "remove") {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	if action == "preview" && !currentSite(r).Open {
		app.renderThemeAdmin(w, r, actor, http.StatusConflict, "站点正在维护中，请开启站点后再预览前台。")
		return
	}
	var issue string
	var removed forumTheme
	ctx := r.Context()
	err := pgx.BeginFunc(ctx, app.store.pool, func(tx pgx.Tx) error {
		active, err := lockThemeSettings(ctx, tx)
		if err != nil {
			return err
		}
		items, err := themeVersions(ctx, tx, id, version)
		if err != nil {
			return err
		}
		if len(items) == 0 {
			issue = "该主题已卸载，请刷新列表。"
			return nil
		}
		if len(items) != 1 {
			issue = "这个主题有多个版本，请刷新后选择具体版本。"
			return nil
		}
		theme := items[0]
		if action != "remove" && theme.BundleHash != "" {
			if _, err := app.themeFiles.Load(theme.bundleRef()); err != nil {
				slog.Warn("open theme for preview or activation", "id", id, "version", theme.Version, "error", err)
				issue = "该版本的主题文件无法读取。请恢复主题目录，或卸载该版本后重新安装。"
				return nil
			}
		}
		switch action {
		case "preview":
			_, err := tx.Exec(ctx, `UPDATE auth_sessions SET theme_preview_id = $1, theme_preview_version = $2,
				theme_preview_local = false, theme_preview_until = now() + interval '30 minutes'
				WHERE token_hash = $3`, id, theme.Version, sessionDigest(r))
			return err
		case "activate":
			if _, err := tx.Exec(ctx, clearThemePreview, sessionDigest(r)); err != nil || theme.sameVersion(active) {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE site_settings SET forum_theme_id = $1, forum_theme_version = $2 WHERE singleton`, id, theme.Version); err != nil {
				return err
			}
			return recordThemeEvent(ctx, tx, "forum_theme_activated", theme, actor.ID)
		case "remove":
			if id == themes.DefaultID || theme.sameVersion(active) {
				issue = "当前启用的主题和内置默认主题受保护。请切换到其他主题后再卸载。"
				return nil
			}
			if _, err := tx.Exec(ctx, `DELETE FROM forum_themes WHERE id = $1 AND version = $2`, id, theme.Version); err != nil {
				return err
			}
			removed = theme
			return recordThemeEvent(ctx, tx, "forum_theme_removed", theme, actor.ID)
		}
		return nil
	})
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	if issue != "" {
		app.renderThemeAdmin(w, r, actor, http.StatusConflict, issue)
		return
	}
	switch action {
	case "preview":
		seeOther(w, r, "/")
	case "activate":
		seeOther(w, r, adminThemesPath+"?notice=activated")
	case "remove":
		if removed.BundleHash != "" {
			app.cleanRemovedTheme(removed)
		}
		seeOther(w, r, adminThemesPath+"?notice=removed")
	}
}

const clearThemePreview = `UPDATE auth_sessions SET theme_preview_id = NULL, theme_preview_version = NULL,
	theme_preview_until = NULL, theme_preview_local = false WHERE token_hash = $1 AND theme_preview_until IS NOT NULL`

func (theme forumTheme) sameVersion(other forumTheme) bool {
	return theme.ID == other.ID && theme.Version == other.Version
}

func lockThemeSettings(ctx context.Context, tx pgx.Tx) (forumTheme, error) {
	var active forumTheme
	err := tx.QueryRow(ctx, `SELECT forum_theme_id, forum_theme_version FROM site_settings WHERE singleton FOR NO KEY UPDATE`).Scan(&active.ID, &active.Version)
	return active, err
}

func themeVersions(ctx context.Context, tx pgx.Tx, id, version string) ([]forumTheme, error) {
	rows, err := tx.Query(ctx, `SELECT id, name, version, description, COALESCE(stylesheet_hash, ''), COALESCE(bundle_hash, '')
		FROM forum_themes WHERE id = $1 AND ($2 = '' OR version = $2) LIMIT 2`, id, version)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[forumTheme])
}

func (app *web) previewDevelopmentTheme(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	if !app.allowDevelopmentTheme(r) || !currentSite(r).Open {
		app.problem(w, r, http.StatusForbidden)
		return
	}
	if _, err := app.themeFiles.Development(); err != nil {
		app.renderThemeAdmin(w, r, actor, http.StatusUnprocessableEntity, "无法加载本地主题。"+err.Error())
		return
	}
	if _, err := app.store.pool.Exec(r.Context(), `UPDATE auth_sessions SET theme_preview_id = NULL, theme_preview_version = NULL,
		theme_preview_until = now() + interval '30 minutes', theme_preview_local = true WHERE token_hash = $1`, sessionDigest(r)); err != nil {
		app.databaseError(w, r, err)
		return
	}
	seeOther(w, r, "/")
}

func (app *web) cleanRemovedTheme(theme forumTheme) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	err := pgx.BeginFunc(ctx, app.store.pool, func(tx pgx.Tx) error {
		if _, err := lockThemeSettings(ctx, tx); err != nil {
			return err
		}
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM forum_themes WHERE id = $1 AND version = $2 AND bundle_hash = $3)`,
			theme.ID, theme.Version, theme.BundleHash).Scan(&exists); err != nil || exists {
			return err
		}
		return app.themeFiles.Remove(theme.bundleRef())
	})
	if err != nil {
		slog.Warn("remove uninstalled theme files", "id", theme.ID, "version", theme.Version, "error", err)
	}
}

func recordThemeEvent(ctx context.Context, tx pgx.Tx, event string, theme forumTheme, actorID int64) error {
	_, err := tx.Exec(ctx, `INSERT INTO forum_events (event_type, node_id, topic_id, post_id, actor_id, forum_theme_id, forum_theme_version)
		VALUES ($1, 0, 0, 0, $2, $3, $4)`, event, actorID, theme.ID, theme.Version)
	return err
}

func (app *web) exportTheme(w http.ResponseWriter, r *http.Request, _ sessionUser) {
	theme := forumTheme{ID: r.PathValue("id"), Version: r.PathValue("version")}
	if theme.ID == themes.DefaultID || !themes.ValidID(theme.ID) || theme.Version != "" && !themes.ValidVersion(theme.Version) {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	var raw []byte
	err := app.store.pool.QueryRow(r.Context(), `SELECT version, manifest, COALESCE(bundle_hash, '') FROM forum_themes
		WHERE id = $1 AND (version = $2 OR ($2 = '' AND 1 = (SELECT count(*) FROM forum_themes WHERE id = $1)))`,
		theme.ID, theme.Version).Scan(&theme.Version, &raw, &theme.BundleHash)
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	if theme.BundleHash == "" {
		downloadTheme(w, theme.ID+".json", "application/json; charset=utf-8", raw)
		return
	}
	bundle, err := app.themeFiles.Load(theme.bundleRef())
	if err == nil {
		raw, err = bundle.ZIP()
	}
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	downloadTheme(w, theme.ID+"-"+theme.Version+".zip", "application/zip", raw)
}

func downloadTheme(w http.ResponseWriter, name, contentType string, pkg []byte) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	w.Write(pkg)
}

func (app *web) serveThemeCSS(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	hash, ok := strings.CutSuffix(r.PathValue("asset"), ".css")
	if !ok || !themes.ValidHash(hash) || !themes.ValidID(id) {
		http.NotFound(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	var css string
	err := app.store.pool.QueryRow(ctx, `SELECT stylesheet FROM forum_themes WHERE id = $1 AND stylesheet_hash = $2 LIMIT 1`, id, hash).Scan(&css)
	if errors.Is(err, pgx.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "样式表暂时无法加载", http.StatusServiceUnavailable)
		return
	}
	themes.ServeImmutableAsset(w, r, id+".css", "text/css; charset=utf-8", strings.NewReader(css))
}
