package themes

import (
	"io"
	"net/http"
	"time"
)

// ServeImmutableAsset serves a static asset whose URL includes its content hash.
func ServeImmutableAsset(w http.ResponseWriter, r *http.Request, name, contentType string, content io.ReadSeeker) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	http.ServeContent(w, r, name, time.Time{}, content)
}
