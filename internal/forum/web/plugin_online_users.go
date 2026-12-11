package web

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"nextbuf/internal/plugins/onlineusers"
)

const adminOnlineUsersPath = adminPluginsPath + "/" + onlineusers.ID

func (app *web) adminOnlineUsers(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	data := view{Kind: "admin-online-users", Title: "在线用户", User: actor, AdminPage: true}
	if r.Method != http.MethodPost {
		data.OnlineUsersForm = onlineusers.SettingsForm(currentSite(r).OnlineUsers, r.URL.Query().Get("saved") == "1")
		app.render(w, r, http.StatusOK, data)
		return
	}
	if !parseForm(w, r) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	settings, form := onlineusers.ReadSettings(r.PostForm)
	if form.Error != "" {
		data.OnlineUsersForm = form
		app.render(w, r, http.StatusUnprocessableEntity, data)
		return
	}
	if err := onlineusers.Save(r.Context(), app.store.pool, settings); err != nil {
		app.databaseError(w, r, err)
		return
	}
	seeOther(w, r, adminOnlineUsersPath+"?saved=1")
}

func (app *web) onlineUserActivity(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	site := currentSite(r)
	if !site.Open || !site.OnlineUsers.Track() || app.isThemePreview(r, actor, site) {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	if _, err := onlineusers.Record(r.Context(), app.store.pool, actor.ID); err != nil {
		app.databaseError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}

func (app *web) populateOnlineUsers(r *http.Request, data *view) {
	if !data.Site.Open || !data.Site.OnlineUsers.Track() || data.PreviewThemeName != "" {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 300*time.Millisecond)
	defer cancel()
	if data.User.ID != 0 && r.Method == http.MethodGet {
		visible, err := onlineusers.Record(ctx, app.store.pool, data.User.ID)
		if err != nil {
			slog.WarnContext(ctx, "record online activity", "error", err)
		}
		data.OnlineHeartbeat = visible
	}
	if data.Site.OnlineUsers.ShowDot() && len(data.PublicUsernames) > 0 {
		usernames, err := onlineusers.OnlineUsernames(ctx, app.store.pool, data.Site.OnlineUsers, data.PublicUsernames)
		if err != nil {
			slog.WarnContext(ctx, "load avatar online status", "error", err)
		} else {
			data.OnlineUsernames = make(map[string]bool, len(usernames))
			for _, username := range usernames {
				data.OnlineUsernames[username] = true
			}
		}
	}
	if data.Site.OnlineUsers.HideSidebar || data.Kind != "list" || data.ThemeHideRightSidebar || r.Header.Get("Accept") == feedFragmentType {
		return
	}
	members, err := onlineusers.Members(ctx, app.store.pool, data.Site.OnlineUsers)
	if err != nil {
		slog.WarnContext(ctx, "load online members", "error", err)
		return
	}
	data.ShowOnlineUsers = true
	data.OnlineMembers = members
	if len(members) != 0 {
		data.OnlineTotal = members[0].Total
	}
}
