package web

import (
	"net/http"
	"strings"
)

// These fixed routes take precedence over historical custom link prefixes.
func isPluginRoutePrefix(prefix string) bool {
	switch prefix {
	case "verify", "checkin", "invites", "shop", "tips", "markdown", "online-users", "user-card", "lottery-wins", "pay", "epay", "ads", "partners":
		return true
	}
	return false
}

func registerPluginRoute(mux *http.ServeMux, method, path string, handler http.HandlerFunc) {
	mux.HandleFunc(method+" "+path, handler)
	mux.HandleFunc(method+" /site"+path, func(w http.ResponseWriter, r *http.Request) {
		redirectLegacyPlugin(w, r, strings.TrimPrefix(r.URL.EscapedPath(), "/site"))
	})
}

func redirectLegacyPlugin(w http.ResponseWriter, r *http.Request, path string) {
	http.Redirect(w, r, linkAddress(path, r.URL.RawQuery), http.StatusPermanentRedirect)
}
