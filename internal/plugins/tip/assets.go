package tip

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"fmt"
	"net/http"

	"nextbuf/internal/themes"
)

//go:embed static/tip.css
var stylesheet []byte

//go:embed static/tip.js
var script []byte

var (
	StylesheetURL = fmt.Sprintf("/assets/plugins/tip-%x.css", sha256.Sum256(stylesheet))
	ScriptURL     = fmt.Sprintf("/assets/plugins/tip-%x.js", sha256.Sum256(script))
)

func RegisterAssets(mux *http.ServeMux) {
	mux.HandleFunc("GET "+StylesheetURL, func(w http.ResponseWriter, r *http.Request) {
		themes.ServeImmutableAsset(w, r, "tip.css", "text/css; charset=utf-8", bytes.NewReader(stylesheet))
	})
	mux.HandleFunc("GET "+ScriptURL, func(w http.ResponseWriter, r *http.Request) {
		themes.ServeImmutableAsset(w, r, "tip.js", "text/javascript; charset=utf-8", bytes.NewReader(script))
	})
}
