package oauth

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"fmt"
	"net/http"

	"nextbuf/internal/themes"
)

//go:embed static/portal.css
var stylesheet []byte

//go:embed static/portal.js
var portalScript []byte

var StylesheetURL = fmt.Sprintf("/assets/plugins/oauth-portal-%x.css", sha256.Sum256(stylesheet))
var PortalScriptURL = fmt.Sprintf("/assets/plugins/oauth-portal-%x.js", sha256.Sum256(portalScript))

func RegisterAssets(mux *http.ServeMux) {
	mux.HandleFunc("GET "+StylesheetURL, func(w http.ResponseWriter, r *http.Request) {
		themes.ServeImmutableAsset(w, r, "portal.css", "text/css; charset=utf-8", bytes.NewReader(stylesheet))
	})
	mux.HandleFunc("GET "+PortalScriptURL, func(w http.ResponseWriter, r *http.Request) {
		themes.ServeImmutableAsset(w, r, "portal.js", "text/javascript; charset=utf-8", bytes.NewReader(portalScript))
	})
}
