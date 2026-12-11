package web

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"time"

	"nextbuf/internal/themes"
)

const themeDevAssetPrefix = "/theme-preview-assets/"

func configuredThemeFiles() *themes.Files {
	dir := os.Getenv("NEXTBUF_THEME_DIR")
	if dir == "" {
		dir = filepath.Join("data", "themes")
	}
	devDir := os.Getenv("NEXTBUF_THEME_DEV_DIR")
	addr := os.Getenv("NEXTBUF_ADDR")
	if addr == "" {
		addr = "127.0.0.1:8223"
	}
	if !loopbackThemeHost(addr) {
		devDir = ""
	}
	return themes.NewFiles(dir, devDir)
}

func loopbackThemeHost(host string) bool {
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	addr, err := netip.ParseAddr(host)
	return strings.EqualFold(host, "localhost") || err == nil && addr.Unmap().IsLoopback()
}

func (app *web) allowDevelopmentTheme(r *http.Request) bool {
	return app.themeFiles.HasDevelopment() && loopbackThemeHost(r.Host) && loopbackThemeHost(r.RemoteAddr)
}

func (app *web) themePresentation(r *http.Request, data *view, public bool) {
	theme := data.Site.Appearance
	if !data.AdminPage && !strings.HasPrefix(r.URL.Path, adminPath+"/") && data.Kind != "maintenance" {
		data.AppearanceCSS = theme.AssetURL()
	}
	if !public {
		return
	}
	if app.isDevelopmentThemePreview(r, data.User, data.Site) {
		data.PreviewThemeName = "本地开发主题"
		data.NoIndex = true
		bundle, err := app.themeFiles.Development()
		if err == nil {
			data.setThemeBundle(bundle, themeDevAssetPrefix+bundle.Hash()+"/")
			return
		}
		data.PreviewThemeError = "无法加载本地主题。请检查主题目录和文件格式后刷新。"
		slog.Warn("load development theme", "error", err)
		data.AppearanceCSS = ""
		return
	}
	preview := data.User.previewTheme(data.Site)
	if preview.ID != "" {
		theme = preview
		data.AppearanceCSS = theme.AssetURL()
		data.PreviewThemeName = preview.Name
		data.NoIndex = true
	}
	if theme.BundleHash == "" {
		return
	}
	bundle, err := app.themeFiles.ForPage(theme.bundleRef(), preview.ID != "")
	if err != nil {
		slog.Error("load installed theme", "id", theme.ID, "version", theme.Version, "error", err)
		if preview.ID != "" {
			data.PreviewThemeError = "该版本的文件无法读取，当前显示内置模板。"
		}
		return
	}
	data.setThemeBundle(bundle, fmt.Sprintf("%s%s/%s/%s/", themeAssetPrefix, theme.ID, theme.Version, bundle.Hash()))
}

func (app *web) isDevelopmentThemePreview(r *http.Request, actor sessionUser, site siteSettings) bool {
	return actor.ThemePreviewLocal && actor.mayPreviewTheme(site) && app.allowDevelopmentTheme(r)
}

func (app *web) isThemePreview(r *http.Request, actor sessionUser, site siteSettings) bool {
	return actor.previewTheme(site).ID != "" || app.isDevelopmentThemePreview(r, actor, site)
}

func (data *view) setThemeBundle(bundle *themes.Bundle, assets string) {
	data.ThemeBundle = bundle
	data.ThemeAssets = assets
	switch {
	case data.Kind == "thread":
		data.ThemeHideRightSidebar = bundle.HidesRightSidebar("topic")
	case data.ActiveNode != "":
		data.ThemeHideRightSidebar = bundle.HidesRightSidebar("node")
	case data.Kind == "list" && data.Search == "" && data.Tag == "":
		data.ThemeHideRightSidebar = bundle.HidesRightSidebar("home")
	}
	data.AppearanceCSS = ""
	if bundle.HasStylesheet() {
		data.AppearanceCSS = assets + "style.css"
	}
}

func (app *web) serveInstalledThemeAsset(w http.ResponseWriter, r *http.Request) {
	theme := themes.BundleRef{ID: r.PathValue("id"), Version: r.PathValue("version"), BundleHash: r.PathValue("hash")}
	if !theme.Valid() || themes.AssetType(r.PathValue("asset")) == "" {
		http.NotFound(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	var installed, active bool
	if err := app.store.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM forum_themes WHERE id = $1 AND version = $2 AND bundle_hash = $3),
		EXISTS (SELECT 1 FROM site_settings s JOIN forum_themes t ON (t.id, t.version) = (s.forum_theme_id, s.forum_theme_version)
			WHERE (t.id, t.version, t.bundle_hash) = ($1, $2, $3))`, theme.ID, theme.Version, theme.BundleHash).Scan(&installed, &active); err != nil {
		http.Error(w, "主题资源暂时无法加载", http.StatusServiceUnavailable)
		return
	}
	if !installed {
		http.NotFound(w, r)
		return
	}
	bundle, err := app.themeFiles.ForPage(theme, !active)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	serveBundleAsset(w, r, bundle, false)
}

func (app *web) serveDevelopmentThemeAsset(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	if !app.allowDevelopmentTheme(r) || !actor.ThemePreviewLocal || themes.AssetType(r.PathValue("asset")) == "" {
		http.NotFound(w, r)
		return
	}
	bundle, err := app.themeFiles.Development()
	if err != nil || bundle.Hash() != r.PathValue("hash") {
		http.NotFound(w, r)
		return
	}
	serveBundleAsset(w, r, bundle, true)
}

func serveBundleAsset(w http.ResponseWriter, r *http.Request, bundle *themes.Bundle, private bool) {
	name := r.PathValue("asset")
	content, ok := bundle.Asset(name)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if private {
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Set("Content-Type", themes.AssetType(name))
		w.Header().Set("X-Content-Type-Options", "nosniff")
		http.ServeContent(w, r, name, time.Time{}, content)
		return
	}
	themes.ServeImmutableAsset(w, r, name, themes.AssetType(name), content)
}
