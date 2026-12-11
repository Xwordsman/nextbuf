package aiagents

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"fmt"
	"net/http"

	"nextbuf/internal/themes"
)

//go:embed static/admin.css
var adminStylesheet []byte

var AdminStylesheetURL = fmt.Sprintf("/assets/plugins/ai-agents-admin-%x.css", sha256.Sum256(adminStylesheet))

func RegisterAssets(mux *http.ServeMux) {
	mux.HandleFunc("GET "+AdminStylesheetURL, func(w http.ResponseWriter, r *http.Request) {
		themes.ServeImmutableAsset(w, r, "admin.css", "text/css; charset=utf-8", bytes.NewReader(adminStylesheet))
	})
}
