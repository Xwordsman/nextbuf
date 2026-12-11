package web

import "net/http"

const memberSettingsPath = "/preferences"

type memberSettingsTab struct {
	Path, Label string
}

type memberSettingsView struct {
	Active        memberSettingsTab
	Tabs          []memberSettingsTab
	Account       memberAccountView
	Profile       memberProfileSettingsView
	Privacy       memberPrivacyView
	Preferences   memberPreferencesView
	Notifications memberNotificationsView
}

var memberProfileSettingsTab = memberSettingsTab{Path: memberProfileSettingsPath, Label: "个人资料"}

var memberSettingsTabs = []memberSettingsTab{
	{Path: memberSettingsPath, Label: "账号"},
	memberProfileSettingsTab,
	memberPrivacyTab,
	memberPreferencesTab,
	{Path: memberNotificationsPath, Label: "通知"},
	{Path: memberSettingsPath + "/groups", Label: "用户组"},
}

func (app *web) registerMemberSettingsRoutes(mux *http.ServeMux) {
	for _, tab := range memberSettingsTabs {
		mux.HandleFunc("GET "+tab.Path, app.memberOnly(privateRoute(func(w http.ResponseWriter, r *http.Request, actor sessionUser) {
			if tab.Path == memberSettingsPath {
				app.memberAccount(w, r, actor)
				return
			}
			if tab.Path == memberProfileSettingsPath {
				app.memberProfilePreferences(w, r, actor)
				return
			}
			if tab.Path == memberPrivacyPath {
				app.memberPrivacy(w, r, actor)
				return
			}
			if tab.Path == memberPreferencesPath {
				app.memberPreferences(w, r, actor)
				return
			}
			if tab.Path == memberNotificationsPath {
				app.memberNotifications(w, r, actor)
				return
			}
			data := view{Kind: "member-settings", Title: tab.Label + " · 我的设置", User: actor}
			app.renderMemberSettings(w, r, http.StatusOK, data, tab)
		})))
	}
	mux.HandleFunc("GET "+avatarSettingsPath, app.memberOnly(privateRoute(app.avatarSettings)))
	mux.HandleFunc("POST "+avatarSettingsPath, app.memberOnly(privateRoute(app.avatarSettings)))
	mux.HandleFunc("POST "+memberSettingsPath, app.memberOnly(privateRoute(app.updateMemberAccount)))
	mux.HandleFunc("POST "+memberProfileSettingsPath, app.memberOnly(privateRoute(app.memberProfilePreferences)))
	mux.HandleFunc("POST "+memberProfileCoverPath, app.memberOnly(privateRoute(app.updateMemberProfileCover)))
	mux.HandleFunc("POST "+memberPrivacyPath, app.memberOnly(privateRoute(app.updateMemberPrivacy)))
	mux.HandleFunc("POST "+memberPreferencesPath, app.memberOnly(privateRoute(app.updateMemberPreferences)))
	mux.HandleFunc("POST "+memberNotificationsPath, app.memberOnly(privateRoute(app.updateMemberNotifications)))
}

func isMemberSettingsDestination(path string) bool {
	for _, tab := range memberSettingsTabs {
		if path == tab.Path {
			return true
		}
	}
	return path == avatarSettingsPath
}

func (app *web) renderMemberSettings(w http.ResponseWriter, r *http.Request, status int, data view, tab memberSettingsTab) {
	if err := app.loadPublicSidebars(r.Context(), &data); err != nil {
		app.databaseError(w, r, err)
		return
	}
	data.MemberSettings.Active = tab
	data.MemberSettings.Tabs = memberSettingsTabs
	app.render(w, r, status, data)
}
