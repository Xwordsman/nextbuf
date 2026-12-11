package web

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"net/http"
	"time"

	"nextbuf/internal/forum/topics"
)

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
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-cache")
	w.Header().Set("ETag", fmt.Sprintf(`"%x"`, sha256.Sum256(logo)))
	http.ServeContent(w, r, "logo.png", time.Time{}, bytes.NewReader(logo))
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
