package web

import (
	"crypto/rand"
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"

	"nextbuf/internal/forum/pagination"
	"nextbuf/internal/forum/points"
	"nextbuf/internal/plugins/invite"
)

const adminInvitePath = adminPluginsPath + "/invite"

type inviteView struct {
	Settings      invite.Settings
	Records       []invite.Record
	IssueKey      string
	Notice, Error string
}

func invitePageNumber(raw string) int64 {
	if raw == "" {
		return 1
	}
	page, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || page < 1 || page > math.MaxInt64/invite.PageSize {
		return 0
	}
	return page
}

func isInviteDestination(path, base string) bool {
	if path == base {
		return true
	}
	page, ok := strings.CutPrefix(path, base+"/page/")
	return ok && page != "" && invitePageNumber(page) > 0
}

func (app *web) adminInvites(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	app.handleInvites(w, r, actor, true)
}

func (app *web) memberInvites(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	app.handleInvites(w, r, actor, false)
}

func (app *web) handleInvites(w http.ResponseWriter, r *http.Request, actor sessionUser, admin bool) {
	site := currentSite(r)
	base := invite.Path
	data := view{Kind: "invites", Title: "邀请会员", User: actor}
	if admin {
		data.Kind, data.Title, data.AdminPage = "admin-invite", "用户邀请", true
		base = adminInvitePath
	} else if !site.Invite.Active() {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	page := invitePageNumber(r.PathValue("page"))
	if page == 0 {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	form := &data.Invites
	form.Settings = site.Invite
	form.IssueKey = rand.Text()
	status := http.StatusOK
	if r.Method == http.MethodPost {
		if !parseForm(w, r) {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
		notice, err := app.updateInvites(r, actor, admin, form)
		switch {
		case err == nil:
			destination := base
			if admin && notice == "saved" && page > 1 {
				destination += "/page/" + strconv.FormatInt(page, 10)
			}
			seeOther(w, r, destination+"?notice="+notice)
			return
		case errors.Is(err, invite.ErrDisabled) && !admin:
			app.problem(w, r, http.StatusNotFound)
			return
		case errors.Is(err, invite.ErrMember):
			app.problem(w, r, http.StatusForbidden)
			return
		case errors.Is(err, invite.ErrTrust), errors.Is(err, invite.ErrLimit), errors.Is(err, invite.ErrRequest),
			errors.Is(err, invite.ErrInvalid), errors.Is(err, invite.ErrDisabled), errors.Is(err, points.ErrInsufficient):
			form.Error = err.Error()
		case form.Error == "":
			app.databaseError(w, r, err)
			return
		}
		status = http.StatusUnprocessableEntity
	}
	notices := map[string]string{"saved": "邀请设置已保存。", "issued": "邀请码已生成。", "revoked": "邀请码已作废。"}
	form.Notice = notices[r.URL.Query().Get("notice")]
	var err error
	form.Records, err = invite.Records(r.Context(), app.store.pool, actor.ID, admin, page)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	if page > 1 && len(form.Records) == 0 {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	if len(form.Records) > 0 {
		data.FeedPages = pagination.Numbered(page, (form.Records[0].Total-1)/invite.PageSize+1, func(number int64) string {
			if number == 1 {
				return base
			}
			return base + "/page/" + strconv.FormatInt(number, 10)
		})
	}
	app.render(w, r, status, data)
}

func (app *web) updateInvites(r *http.Request, actor sessionUser, admin bool, form *inviteView) (string, error) {
	switch r.PostForm.Get("action") {
	case "save":
		if !admin {
			return "", invite.ErrMember
		}
		settings, err := invite.ParseSettings(r.PostForm)
		if err != nil {
			form.Error = err.Error()
			return "", err
		}
		return "saved", invite.Save(r.Context(), app.store.pool, settings)
	case "issue":
		return "issued", invite.Issue(r.Context(), app.store.pool, actor.ID, admin, r.PostForm.Get("request_key"))
	case "issue-batch":
		if !admin {
			return "", invite.ErrMember
		}
		batch, err := invite.ParseBatch(r.PostForm)
		if err != nil {
			form.Error = err.Error()
			return "", err
		}
		return "issued", invite.IssueBatch(r.Context(), app.store.pool, actor.ID, r.PostForm.Get("request_key"), batch)
	case "revoke":
		id, err := strconv.ParseInt(r.PostForm.Get("id"), 10, 64)
		if err != nil || id < 1 {
			return "", invite.ErrInvalid
		}
		return "revoked", invite.Revoke(r.Context(), app.store.pool, actor.ID, id, admin)
	default:
		return "", invite.ErrRequest
	}
}
