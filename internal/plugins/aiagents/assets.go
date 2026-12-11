package aiagents

import (
	"bytes"
	_ "embed"
	"net/http"

	"nextbuf/internal/themes"
)

//go:embed static/admin.css
var adminStylesheet []byte

var AdminStylesheetURL = "/assets/plugins/ai-agents-admin-" + themes.AssetVersion(adminStylesheet) + ".css"

func RegisterAssets(mux *http.ServeMux) {
	mux.HandleFunc("GET "+AdminStylesheetURL, func(w http.ResponseWriter, r *http.Request) {
		themes.ServeImmutableAsset(w, r, "admin.css", "text/css; charset=utf-8", bytes.NewReader(adminStylesheet))
	})
}
