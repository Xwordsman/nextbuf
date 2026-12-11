package checkin

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"fmt"
	"net/http"

	"nextbuf/internal/themes"
)

//go:embed templates/*.html
var Templates embed.FS

var (
	//go:embed static/automatic-checkin.js
	automaticScript []byte
	//go:embed static/dialog.js
	dialogScript []byte
	//go:embed static/checkin.css
	stylesheet []byte
)

var (
	AutomaticScriptURL = fmt.Sprintf("/assets/plugins/automatic-checkin-%x.js", sha256.Sum256(automaticScript))
	DialogScriptURL    = fmt.Sprintf("/assets/plugins/checkin-dialog-%x.js", sha256.Sum256(dialogScript))
	StylesheetURL      = fmt.Sprintf("/assets/plugins/checkin-%x.css", sha256.Sum256(stylesheet))
)

func RegisterAssets(mux *http.ServeMux) {
	mux.HandleFunc("GET "+AutomaticScriptURL, func(w http.ResponseWriter, r *http.Request) {
		themes.ServeImmutableAsset(w, r, "automatic-checkin.js", "text/javascript; charset=utf-8", bytes.NewReader(automaticScript))
	})
	mux.HandleFunc("GET "+DialogScriptURL, func(w http.ResponseWriter, r *http.Request) {
		themes.ServeImmutableAsset(w, r, "checkin-dialog.js", "text/javascript; charset=utf-8", bytes.NewReader(dialogScript))
	})
	mux.HandleFunc("GET "+StylesheetURL, func(w http.ResponseWriter, r *http.Request) {
		themes.ServeImmutableAsset(w, r, "checkin.css", "text/css; charset=utf-8", bytes.NewReader(stylesheet))
	})
}
