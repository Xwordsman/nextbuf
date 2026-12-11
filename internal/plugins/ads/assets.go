package ads

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"nextbuf/internal/themes"
)

//go:embed static/ads.css
var stylesheet []byte

//go:embed static/promotion.js
var portalScript []byte

//go:embed static/ads.js
var placementScript []byte

// The promotion interface must still render when ad-placement resources are filtered.
var StylesheetURL = fmt.Sprintf("/assets/plugins/promotion-ui-%x.css", sha256.Sum256(stylesheet))
var PortalScriptURL = fmt.Sprintf("/assets/plugins/promotion-ui-%x.js", sha256.Sum256(portalScript))

const PlacementScriptURL = "/assets/plugins/ads/ads.js"
const textColorAssetPrefix = "/assets/plugins/promotion-colors/v1/"

var textAdRGB = regexp.MustCompile(`^[0-9a-f]{6}$`)

func validTextAdColor(color string) bool {
	return color == "" || strings.HasPrefix(color, "#") && textAdRGB.MatchString(color[1:])
}

func (c Creative) TextColorKey() string {
	text := strings.ToLower(strings.TrimSpace(c.TextColor))
	background := strings.ToLower(strings.TrimSpace(c.BackgroundColor))
	if text == "" && background == "" || !validTextAdColor(text) || !validTextAdColor(background) {
		return ""
	}
	return strings.TrimPrefix(text, "#") + "-" + strings.TrimPrefix(background, "#")
}

func (c Creative) TextColorStylesheet() string {
	if key := c.TextColorKey(); key != "" {
		return textColorAssetPrefix + key
	}
	return ""
}

func serveTextColors(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("colors")
	text, background, separated := strings.Cut(key, "-")
	if !separated || key == "-" || text != "" && !textAdRGB.MatchString(text) || background != "" && !textAdRGB.MatchString(background) {
		http.NotFound(w, r)
		return
	}
	var css strings.Builder
	fmt.Fprintf(&css, `[data-ad-colors="%s"]{`, key)
	if text != "" {
		fmt.Fprintf(&css, `--ad-text-color:#%s;`, text)
	}
	if background != "" {
		fmt.Fprintf(&css, `--ad-background-color:#%s;`, background)
	}
	css.WriteByte('}')
	themes.ServeImmutableAsset(w, r, "promotion-colors.css", "text/css; charset=utf-8", strings.NewReader(css.String()))
}

func RegisterAssets(mux *http.ServeMux) {
	mux.HandleFunc("GET "+textColorAssetPrefix+"{colors}", serveTextColors)
	mux.HandleFunc("GET "+StylesheetURL, func(w http.ResponseWriter, r *http.Request) {
		themes.ServeImmutableAsset(w, r, "ads.css", "text/css; charset=utf-8", bytes.NewReader(stylesheet))
	})
	mux.HandleFunc("GET "+PortalScriptURL, func(w http.ResponseWriter, r *http.Request) {
		themes.ServeImmutableAsset(w, r, "promotion.js", "text/javascript; charset=utf-8", bytes.NewReader(portalScript))
	})
	mux.HandleFunc("GET "+PlacementScriptURL, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		http.ServeContent(w, r, "ads.js", time.Time{}, bytes.NewReader(placementScript))
	})
}
