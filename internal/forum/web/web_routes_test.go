package web

import (
	"context"
	"encoding/xml"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"nextbuf/internal/plugins/ads"
)

func TestForumRoutesCanBeRegisteredTogether(t *testing.T) {
	// ServeMux checks for conflicting patterns when constructing the handler.
	NewHandler(nil)
}

func TestDefaultMemberAvatarIsShared(t *testing.T) {
	member := sessionUser{ID: 1, Username: "alice", Name: "Alice"}
	avatar := member.Avatar(28)
	if panel := panelMember(linkSettings{}, member.Username, "New nickname", ""); avatar.URL != panel.Avatar {
		t.Fatalf("page avatar %q differs from private panel avatar %q", avatar.URL, panel.Avatar)
	}
	if avatar.URL == "" || avatar.URL == avatarURL("bob", "") {
		t.Fatalf("expected a default image address derived from the username, got %q", avatar.URL)
	}
	member.AvatarKey = "custom.webp"
	if got := member.Avatar(28).URL; got == avatar.URL || !strings.HasSuffix(got, "/custom.webp") {
		t.Errorf("custom avatar did not take precedence: %q", got)
	}

	response := httptest.NewRecorder()
	NewHandler(nil).ServeHTTP(response, httptest.NewRequest(http.MethodGet, avatar.URL, nil))
	if got := response.Header().Get("Content-Type"); response.Code != http.StatusOK || got != "image/svg+xml" {
		t.Fatalf("default image response = %d %q", response.Code, got)
	}
	var image struct{ XMLName xml.Name }
	if err := xml.Unmarshal(response.Body.Bytes(), &image); err != nil || image.XMLName.Local != "svg" {
		t.Fatalf("default image did not return an SVG: %v", err)
	}
	if strings.Contains(response.Body.String(), "{{color[") {
		t.Error("default image contains unresolved color placeholders")
	}
}

func TestAdsLandingRequiresLoginAndPreservesDestination(t *testing.T) {
	app := &web{}
	mux := http.NewServeMux()
	app.registerAdsRoutes(mux)
	settings := siteSettings{Ads: ads.Settings{Enabled: true}}

	for _, path := range []string{"/ads", "/ads?source=sidebar"} {
		t.Run(path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			req = req.WithContext(context.WithValue(req.Context(), siteSettingsContextKey{}, settings))
			response := httptest.NewRecorder()
			mux.ServeHTTP(response, req)
			if response.Code != http.StatusSeeOther {
				t.Fatalf("status = %d, want %d", response.Code, http.StatusSeeOther)
			}
			location, err := url.Parse(response.Header().Get("Location"))
			if err != nil || location.Path != "/login" || location.Query().Get("next") != path {
				t.Fatalf("unexpected login redirect %q", response.Header().Get("Location"))
			}
			if next := loginDestination(location.Query().Get("next"), settings.Links); next != path {
				t.Errorf("login destination = %q, want %q", next, path)
			}
		})
	}
}

func TestCommunityPageWithHistoricalNodeDirectoryPrefix(t *testing.T) {
	links := linkSettings{
		Style: "directory", TopicPrefix: "t", NodePrefix: "go", UserPrefix: "u", TagPrefix: "tag",
		NodeIndex: "about", Prefixes: map[string]string{"about": "node_index"},
	}
	issues := make(map[string]string)
	links.validate(issues)
	if len(issues) != 0 {
		t.Fatalf("historical link settings rejected: %v", issues)
	}
	if path := links.NodeIndexPath(); path != "/nodes" {
		t.Errorf("node directory path = %q, want /nodes", path)
	}

	app := &web{}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /about", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	req := httptest.NewRequest(http.MethodGet, "/about", nil)
	req = req.WithContext(context.WithValue(req.Context(), siteSettingsContextKey{}, siteSettings{Links: links}))
	response := httptest.NewRecorder()
	app.publicLinks(mux).ServeHTTP(response, req)
	if response.Code != http.StatusNoContent {
		t.Errorf("community page status = %d, want %d", response.Code, http.StatusNoContent)
	}

	links.Suffix = ".html"
	if path := links.NodeIndexPath(); path != "/about.html" {
		t.Errorf("node directory path = %q, want /about.html", path)
	}
	links.Prefixes = nil
	links.validate(issues)
	if issues["node_index_prefix"] == "" {
		t.Error("a new link setting accepted a reserved community page prefix")
	}
}
