package markdown

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"fmt"
	"net/http"
	"strings"

	"nextbuf/internal/themes"
)

var (
	//go:embed static/editor.js
	script []byte
	//go:embed static/editor.css
	stylesheet []byte
	//go:embed static/rich-editor.js
	richScript []byte
)

var (
	ScriptURL     = fmt.Sprintf("/assets/plugins/markdown-%x.js", sha256.Sum256(script))
	StylesheetURL = fmt.Sprintf("/assets/plugins/markdown-%x.css", sha256.Sum256(stylesheet))
	RichScriptURL = fmt.Sprintf("/assets/plugins/markdown-rich-%x.js", sha256.Sum256(richScript))
)

func RegisterAssets(mux *http.ServeMux) {
	mux.HandleFunc("GET /assets/plugins/markdown-color/{rgb}", func(w http.ResponseWriter, r *http.Request) {
		color := "#" + r.PathValue("rgb")
		if !editorColor.MatchString(color) {
			http.NotFound(w, r)
			return
		}
		themes.ServeImmutableAsset(w, r, "markdown-color.css", "text/css; charset=utf-8", strings.NewReader(":root{--markdown-accent:"+color+"}"))
	})
	mux.HandleFunc("GET "+ScriptURL, func(w http.ResponseWriter, r *http.Request) {
		themes.ServeImmutableAsset(w, r, "editor.js", "text/javascript; charset=utf-8", bytes.NewReader(script))
	})
	mux.HandleFunc("GET "+StylesheetURL, func(w http.ResponseWriter, r *http.Request) {
		themes.ServeImmutableAsset(w, r, "editor.css", "text/css; charset=utf-8", bytes.NewReader(stylesheet))
	})
	mux.HandleFunc("GET "+RichScriptURL, func(w http.ResponseWriter, r *http.Request) {
		themes.ServeImmutableAsset(w, r, "rich-editor.js", "text/javascript; charset=utf-8", bytes.NewReader(richScript))
	})
}

func (s Settings) ColorStylesheet() string {
	if editorColor.MatchString(s.ThemeColor) {
		return "/assets/plugins/markdown-color/" + s.ThemeColor[1:]
	}
	return ""
}
