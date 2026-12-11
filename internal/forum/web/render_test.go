package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"nextbuf/internal/plugins/checkin"
	"nextbuf/internal/plugins/usercard"
)

func TestBadgeRecipientUserCard(t *testing.T) {
	for _, tt := range []struct {
		name    string
		enabled bool
	}{
		{name: "enabled", enabled: true},
		{name: "disabled"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			data := view{
				Kind:        "badge-detail",
				Site:        siteSettings{Open: true, UserCardEnabled: tt.enabled, Links: linkSettings{UserPrefix: "members"}},
				BadgeGrants: []badgeGrant{{Username: "alice", Name: "Badge recipient"}},
			}
			response := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodGet, "/badges/1", nil)
			renderPage(response, request, http.StatusOK, "forum.html", data)
			if response.Code != http.StatusOK {
				t.Fatalf("got status %d, want %d", response.Code, http.StatusOK)
			}
			body := response.Body.String()
			if !strings.Contains(body, `class="badge-profile-link" href="/members/alice"`) {
				t.Fatal("badge recipient is missing its profile link")
			}
			for _, marker := range []string{`data-user-card="alice"`, `data-endpoint="` + usercard.Path + `"`} {
				if found := strings.Contains(body, marker); found != tt.enabled {
					t.Errorf("%s present = %t, want %t", marker, found, tt.enabled)
				}
			}
			if !strings.Contains(body, forumAssets.style.path) || !strings.Contains(body, forumAssets.site.path) ||
				strings.Contains(body, usercard.StylesheetURL) || strings.Contains(body, usercard.ScriptURL) {
				t.Fatal("forum page must load the shared bundles")
			}
		})
	}
}

func TestCheckInEntryRendering(t *testing.T) {
	for _, tt := range []struct {
		name, path, kind string
		enabled          bool
		dialog           bool
	}{
		{name: "enabled on home", path: "/", kind: "list", enabled: true, dialog: true},
		{name: "disabled on home", path: "/", kind: "list"},
		{name: "standalone page", path: "/checkin", kind: "checkin", enabled: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			data := view{Kind: tt.kind, Site: siteSettings{Open: true, CheckIn: checkin.Settings{Enabled: tt.enabled}}}
			response := httptest.NewRecorder()
			renderPage(response, httptest.NewRequest(http.MethodGet, tt.path, nil), http.StatusOK, "forum.html", data)
			if response.Code != http.StatusOK {
				t.Fatalf("got status %d, want %d", response.Code, http.StatusOK)
			}
			body := response.Body.String()
			for _, marker := range []string{`data-checkin-open`, `id="checkin-dialog"`} {
				if found := strings.Contains(body, marker); found != tt.dialog {
					t.Errorf("%s present = %t, want %t", marker, found, tt.dialog)
				}
			}
			if tt.kind == "checkin" && !strings.Contains(body, `id="checkin-page-title"`) {
				t.Error("standalone page is missing the check-in content")
			}
		})
	}
}

func TestSignedInProfileMenu(t *testing.T) {
	tests := []struct {
		path     string
		kind     string
		username string
		current  bool
	}{
		{path: "/", kind: "list"},
		{path: "/u/alice", kind: "profile", username: "alice", current: true},
		{path: "/u/bob", kind: "profile", username: "bob"},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			data := view{
				Kind:    tt.kind,
				Site:    siteSettings{Open: true, Links: linkSettings{UserPrefix: "u"}},
				User:    sessionUser{ID: 1, Username: "alice"},
				Profile: memberProfileView{Username: tt.username},
			}
			response := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodGet, tt.path, nil)
			renderPage(response, request, http.StatusOK, "forum.html", data)
			if response.Code != http.StatusOK {
				t.Fatalf("got status %d, want %d", response.Code, http.StatusOK)
			}
			const link = `<a class="menu-item" href="/u/alice"`
			_, attributes, found := strings.Cut(response.Body.String(), link)
			if !found {
				t.Fatal("account menu is missing the profile link")
			}
			attributes, _, _ = strings.Cut(attributes, ">")
			if current := strings.Contains(attributes, `aria-current="page"`); current != tt.current {
				t.Errorf("profile menu link is current = %t, want %t", current, tt.current)
			}
		})
	}
}
