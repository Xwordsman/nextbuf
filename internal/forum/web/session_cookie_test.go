package web

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
)

func TestSessionCookieTransport(t *testing.T) {
	directAddr := netip.MustParseAddrPort("192.0.2.10:8223")
	tests := []struct {
		name      string
		origin    string
		allowHTTP bool
		viaProxy  bool
		secure    bool
	}{
		{name: "public HTTP by default", origin: "http://192.0.2.10:8223", secure: true},
		{name: "configured direct HTTP", origin: "http://192.0.2.10:8223", allowHTTP: true},
		{name: "different port", origin: "http://192.0.2.10:8080", allowHTTP: true, secure: true},
		{name: "different host", origin: "http://192.0.2.11:8223", allowHTTP: true, secure: true},
		{name: "direct HTTPS", origin: "https://192.0.2.10:8223", allowHTTP: true, secure: true},
		{name: "proxied request", origin: "http://192.0.2.10:8223", allowHTTP: true, viaProxy: true, secure: true},
		{name: "local preview", origin: "http://localhost:8223"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := &web{trustedProxies: []netip.Prefix{netip.MustParsePrefix("10.0.0.2/32")}}
			if tt.allowHTTP {
				app.httpSessionAddr = directAddr
			}
			r := httptest.NewRequest(http.MethodPost, tt.origin, nil)
			if tt.viaProxy {
				r.RemoteAddr = "10.0.0.2:45678"
				r.Header.Set("X-Forwarded-Proto", "https")
			} else {
				r.Header.Set("X-Forwarded-Proto", "http")
			}
			for _, maxAge := range []int{int(sessionAge.Seconds()), -1} {
				w := httptest.NewRecorder()
				app.writeSessionCookie(w, r, "", maxAge)
				response := w.Result()
				cookies := response.Cookies()
				response.Body.Close()
				if len(cookies) != 1 {
					t.Fatalf("got %d cookies, want 1", len(cookies))
				}
				cookie := cookies[0]
				if cookie.Name != sessionCookie || cookie.Secure != tt.secure || !cookie.HttpOnly ||
					cookie.Path != "/" || cookie.SameSite != http.SameSiteLaxMode || cookie.MaxAge != maxAge {
					t.Errorf("cookie = %v with MaxAge %d, want Secure=%t and the session attributes", cookie, maxAge, tt.secure)
				}
			}
		})
	}
}
