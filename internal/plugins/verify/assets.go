package verify

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"fmt"
	"net/http"

	"nextbuf/internal/themes"
)

//go:embed static/verify.css
var stylesheet []byte

//go:embed static/badges.css
var badgeStylesheet []byte

//go:embed static/admin.css
var adminStylesheet []byte

//go:embed static/*.png
var badgeImages embed.FS

var StylesheetURL = fmt.Sprintf("/assets/plugins/verify-%x.css", sha256.Sum256(stylesheet))
var BadgeStylesheetURL = fmt.Sprintf("/assets/plugins/verify-badges-%x.css", sha256.Sum256(badgeStylesheet))
var AdminStylesheetURL = fmt.Sprintf("/assets/plugins/verify-admin-%x.css", sha256.Sum256(adminStylesheet))

type badgeImage struct {
	url  string
	data []byte
}

var imagesByKind = loadBadgeImages()

func loadBadgeImages() map[string]badgeImage {
	images := make(map[string]badgeImage)
	for _, kind := range []string{"personal", "organization", "official"} {
		data, err := badgeImages.ReadFile("static/" + kind + ".png")
		if err != nil {
			panic(err)
		}
		images[kind] = badgeImage{
			url:  fmt.Sprintf("/assets/plugins/verify-%s-%x.png", kind, sha256.Sum256(data)),
			data: data,
		}
	}
	return images
}

func (b Badge) ImageURL() string {
	return imagesByKind[b.Kind].url
}

func RegisterAssets(mux *http.ServeMux) {
	mux.HandleFunc("GET "+StylesheetURL, func(w http.ResponseWriter, r *http.Request) {
		themes.ServeImmutableAsset(w, r, "verify.css", "text/css; charset=utf-8", bytes.NewReader(stylesheet))
	})
	mux.HandleFunc("GET "+BadgeStylesheetURL, func(w http.ResponseWriter, r *http.Request) {
		themes.ServeImmutableAsset(w, r, "badges.css", "text/css; charset=utf-8", bytes.NewReader(badgeStylesheet))
	})
	mux.HandleFunc("GET "+AdminStylesheetURL, func(w http.ResponseWriter, r *http.Request) {
		themes.ServeImmutableAsset(w, r, "admin.css", "text/css; charset=utf-8", bytes.NewReader(adminStylesheet))
	})
	for kind, image := range imagesByKind {
		mux.HandleFunc("GET "+image.url, func(w http.ResponseWriter, r *http.Request) {
			themes.ServeImmutableAsset(w, r, kind+".png", "image/png", bytes.NewReader(image.data))
		})
	}
}
