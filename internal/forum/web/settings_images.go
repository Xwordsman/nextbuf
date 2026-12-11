package web

import (
	"bytes"
	"context"
	"errors"
	"image/png"
	"io"
	"net/http"

	"nextbuf/internal/forum/media"
)

const (
	settingsImageMax = 2 << 20
	siteLogoPath     = "/assets/branding/logo.png"
	siteFaviconPath  = "/assets/branding/favicon.png"
	watermarkAsset   = "@uploaded"
	watermarkPreview = adminWatermarkPath + "/preview.png"
)

func parseSettingsImageForm(w http.ResponseWriter, r *http.Request, formLimit int64, imageCount int) bool {
	if !multipartUpload(r) {
		return parseFormWithLimit(w, r, formLimit)
	}
	r.Body = http.MaxBytesReader(w, r.Body, formLimit+int64(settingsImageMax*imageCount))
	return r.ParseMultipartForm(512<<10) == nil
}

func settingsPNG(r *http.Request, field string) ([]byte, error) {
	if r.MultipartForm == nil || len(r.MultipartForm.File[field]) == 0 {
		return nil, nil
	}
	files := r.MultipartForm.File[field]
	if len(files) != 1 || files[0].Size <= 0 || files[0].Size > settingsImageMax {
		return nil, errors.New("请选择一个 2 MB 以内的 PNG 文件。")
	}
	file, err := files[0].Open()
	if err != nil {
		return nil, errors.New("无法读取上传的图片。")
	}
	defer file.Close()
	config, err := png.DecodeConfig(file)
	if err != nil || config.Width < 1 || config.Height < 1 || config.Width > 2048 || config.Height > 2048 || media.AnimatedPNG(file) {
		return nil, errors.New("请上传宽高均不超过 2048 像素的静态 PNG 图片。")
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nil, errors.New("无法读取上传的图片。")
	}
	if _, err := png.Decode(file); err != nil {
		return nil, errors.New("无法解码上传的 PNG 图片。")
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nil, errors.New("无法读取上传的图片。")
	}
	return io.ReadAll(io.LimitReader(file, settingsImageMax))
}

func (app *web) serveBranding(w http.ResponseWriter, r *http.Request) {
	var data []byte
	err := app.store.pool.QueryRow(r.Context(), `SELECT CASE
		WHEN $1 = $2 AND logo_url = $2 THEN logo_png
		WHEN $1 = $3 AND favicon_url = $3 THEN favicon_png END
		FROM site_settings WHERE singleton`, r.URL.Path, siteLogoPath, siteFaviconPath).Scan(&data)
	if err != nil || len(data) == 0 {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-cache")
	w.Write(data)
}

func (app *web) watermarkPreview(w http.ResponseWriter, r *http.Request, _ sessionUser) {
	settings := currentSite(r).Watermark
	settings.Type = "image"
	mark, err := app.store.watermarkOverlay(r.Context(), settings)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-store")
	_ = png.Encode(w, mark.Image)
}

func (s store) watermarkOverlay(ctx context.Context, settings media.WatermarkSettings) (*media.Watermark, error) {
	if settings.Type != "image" || settings.ImagePath != watermarkAsset {
		return settings.Overlay()
	}
	var data []byte
	if err := s.pool.QueryRow(ctx, `SELECT watermark_png FROM site_settings WHERE singleton`).Scan(&data); err != nil {
		return nil, err
	}
	mark, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, errors.New("无法读取已上传的 PNG 水印。")
	}
	return settings.OverlayForImage(mark), nil
}
