package web

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"time"

	"github.com/HugoSmits86/nativewebp"
	"golang.org/x/image/draw"

	"nextbuf/internal/forum/topics"
)

// The largest logo in the default theme is 72 CSS pixels wide.
const nodeLogoThumbnailSize = 144

type nodeLogoThumbnail struct {
	sourceHash [sha256.Size]byte
	webp       []byte
}

type nodeLogoForm struct {
	Preview string
	HasLogo bool
	Remove  bool
	Error   string
}

func (form *nodeLogoForm) read(r *http.Request) []byte {
	form.Remove = r.PostForm.Get("remove_logo") == "on"
	logo, err := settingsPNG(r, "logo_file")
	if err != nil {
		form.Error = err.Error()
	}
	if logo != nil && form.Remove {
		form.Error = "请取消勾选移除 Logo 后再上传新图片。"
	}
	return logo
}

func (app *web) serveNodeLogo(w http.ResponseWriter, r *http.Request) {
	app.writeNodeLogo(w, r, false)
}

func (app *web) previewNodeLogo(w http.ResponseWriter, r *http.Request, _ sessionUser) {
	app.writeNodeLogo(w, r, true)
}

func (app *web) writeNodeLogo(w http.ResponseWriter, r *http.Request, admin bool) {
	id := parseAdminNodeID(r.PathValue("id"))
	var logo []byte
	err := app.store.pool.QueryRow(r.Context(), `SELECT logo_png FROM nodes WHERE id = $1 AND (is_public OR $2)`, id, admin).Scan(&logo)
	if err != nil || len(logo) == 0 {
		http.NotFound(w, r)
		return
	}
	name, contentType := "logo.png", "image/png"
	sourceHash := sha256.Sum256(logo)
	etag := fmt.Sprintf(`"%x"`, sourceHash)
	if !admin && r.URL.Query().Get("thumbnail") == "1" {
		if thumbnail := app.nodeLogoThumbnail(id, sourceHash, logo); len(thumbnail) != 0 {
			name, contentType = "logo.webp", "image/webp"
			etag = fmt.Sprintf(`"%x"`, sha256.Sum256(thumbnail))
			logo = thumbnail
		}
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-cache")
	w.Header().Set("ETag", etag)
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(logo))
}

func (app *web) nodeLogoThumbnail(id int64, sourceHash [sha256.Size]byte, logo []byte) []byte {
	if cached, ok := app.nodeLogoThumbnails.Load(id); ok {
		thumbnail := cached.(nodeLogoThumbnail)
		if thumbnail.sourceHash == sourceHash {
			return thumbnail.webp
		}
	}
	thumbnail := nodeLogoThumbnail{sourceHash: sourceHash, webp: resizeNodeLogo(logo)}
	app.nodeLogoThumbnails.Store(id, thumbnail)
	return thumbnail.webp
}

func resizeNodeLogo(logo []byte) []byte {
	config, err := png.DecodeConfig(bytes.NewReader(logo))
	if err != nil || max(config.Width, config.Height) <= nodeLogoThumbnailSize {
		return nil
	}
	decoded, err := png.Decode(bytes.NewReader(logo))
	if err != nil {
		return nil
	}
	scale := float64(nodeLogoThumbnailSize) / float64(max(config.Width, config.Height))
	width := max(1, int(float64(config.Width)*scale))
	height := max(1, int(float64(config.Height)*scale))
	resized := image.NewNRGBA(image.Rect(0, 0, width, height))
	draw.ApproxBiLinear.Scale(resized, resized.Bounds(), decoded, decoded.Bounds(), draw.Src, nil)
	var output bytes.Buffer
	if err := nativewebp.Encode(&output, resized, &nativewebp.Options{CompressionLevel: nativewebp.BestSpeed}); err != nil || output.Len() >= len(logo) {
		return nil
	}
	return output.Bytes()
}

func nodeLogoPreview(id int64, public, admin bool) string {
	if admin {
		return fmt.Sprintf("%s/%d/logo", adminNodesPath, id)
	}
	if public {
		return topics.NodeLogoURL(id)
	}
	return ""
}
