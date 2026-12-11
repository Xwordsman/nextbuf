package web

import (
	"net/http"
	"strconv"
	"strings"

	"nextbuf/internal/forum/media"
)

const adminWatermarkPath = adminPath + "/settings/watermark"
const maxWatermarkFontSize = 256

type watermarkSettingsForm struct {
	Values  media.WatermarkSettings
	Errors  map[string]string
	Saved   bool
	Preview bool
}

func (app *web) adminWatermarkSettings(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	data := view{Kind: "admin-watermark", Title: "水印设置", User: actor, AdminPage: true}
	form := &data.WatermarkForm
	form.Values = currentSite(r).Watermark
	if r.Method == http.MethodGet {
		form.Saved = r.URL.Query().Get("saved") == "1"
		form.Preview = form.Values.ImagePath == watermarkAsset || form.Values.Enabled && form.Values.Type == "image"
		app.render(w, r, http.StatusOK, data)
		return
	}
	if !parseSettingsImageForm(w, r, 8<<10, 1) {
		form.Errors = map[string]string{"form": "无法读取设置，请重新提交。"}
		app.render(w, r, http.StatusBadRequest, data)
		return
	}
	issues := make(map[string]string)
	form.Errors = issues
	input := r.PostForm
	number := func(key string, min, max int) int {
		value, err := strconv.Atoi(input.Get(key))
		if err != nil || value < min || value > max {
			issues[key] = "请输入 " + strconv.Itoa(min) + " 至 " + strconv.Itoa(max) + " 之间的整数。"
		}
		return value
	}
	settings := media.WatermarkSettings{
		Enabled: input.Get("enabled") == "on", Type: input.Get("type"), Text: strings.TrimSpace(input.Get("text")),
		FontSize: number("font_size", 1, maxWatermarkFontSize), Color: strings.ToLower(strings.TrimSpace(input.Get("color"))),
		ImagePath: strings.TrimSpace(input.Get("image_path")), Opacity: number("opacity", 1, 100),
		Position: number("position", 1, 9), MinWidth: number("min_width", 1, media.MaxImagePixels), MinHeight: number("min_height", 1, media.MaxImagePixels),
	}
	pngData, err := settingsPNG(r, "image_file")
	if err != nil {
		issues["image_path"] = err.Error()
	}
	if pngData != nil || settings.ImagePath == "" && form.Values.ImagePath == watermarkAsset && input.Get("clear_image") != "yes" {
		settings.ImagePath = watermarkAsset
	}
	if settings.ImagePath == watermarkAsset && pngData == nil && form.Values.ImagePath != watermarkAsset {
		issues["image_path"] = "请上传 PNG 水印图片。"
	}
	form.Values = settings
	if input.Get("enabled") != "on" && input.Get("enabled") != "off" {
		issues["enabled"] = "请选择开启或关闭。"
	}
	if settings.Type != "text" && settings.Type != "image" {
		issues["type"] = "请选择文字水印或 PNG 图片水印。"
	}
	if !validPublishText(settings.Text, 80, false) || settings.Enabled && settings.Type == "text" && settings.Text == "" {
		issues["text"] = "请输入最多 80 个字符的单行水印文字。"
	}
	if _, err := media.ParseWatermarkColor(settings.Color); err != nil {
		issues["color"] = "请输入六位十六进制颜色，例如 #ffffff。"
	}
	if issues["image_path"] == "" && settings.ImagePath != watermarkAsset &&
		(settings.ImagePath != "" || settings.Enabled && settings.Type == "image") && !media.ValidWatermarkPath(settings.ImagePath) {
		issues["image_path"] = "请输入服务工作目录内的 PNG 相对路径，例如 static/images/watermark.png。"
	}
	if len(issues) == 0 && settings.Enabled && (settings.Type != "image" || pngData == nil) {
		if _, err := app.store.watermarkOverlay(r.Context(), settings); err != nil {
			field := "text"
			if settings.Type == "image" {
				field = "image_path"
			}
			issues[field] = err.Error()
		}
	}
	if len(issues) != 0 {
		app.render(w, r, http.StatusUnprocessableEntity, data)
		return
	}
	updated, err := app.store.pool.Exec(r.Context(), `UPDATE site_settings SET watermark_settings = $1,
		watermark_png = CASE WHEN $2 THEN COALESCE($3, watermark_png) END
		WHERE singleton AND (NOT $2 OR $3::bytea IS NOT NULL OR watermark_png IS NOT NULL)`,
		settings, settings.ImagePath == watermarkAsset, pngData)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	if updated.RowsAffected() == 0 {
		issues["image_path"] = "水印图片已被移除，请重新上传 PNG 水印图片。"
		app.render(w, r, http.StatusConflict, data)
		return
	}
	seeOther(w, r, adminWatermarkPath+"?saved=1")
}
