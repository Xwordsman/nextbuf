package web

import (
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"
)

const avatarSettingsPath = "/preferences/avatar"

func (app *web) avatarSettings(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	account := r.URL.Path == memberSettingsPath
	if actor.Silenced {
		app.problem(w, r, http.StatusForbidden)
		return
	}
	data := view{Kind: "avatar-settings", Title: "更换头像", User: actor}
	if r.Method == http.MethodGet {
		app.renderMemberSettings(w, r, http.StatusOK, data, memberProfileSettingsTab)
		return
	}
	uploads, issue, status := app.readUploadForm(w, r, true)
	if status != 0 {
		if account {
			app.renderMemberAccount(w, r, actor, status, memberAccountView{Dialog: "avatar", Error: issue})
			return
		}
		data.Form.Errors = map[string]string{"form": issue}
		app.renderMemberSettings(w, r, status, data, memberProfileSettingsTab)
		return
	}
	ctx := r.Context()
	err := app.store.writeWithUploads(ctx, uploads, func(tx pgx.Tx) error {
		policy, err := lockTrustPolicy(ctx, tx, actor.ID)
		if err != nil {
			return err
		}
		if policy.silenced || policy.suspended {
			return errTrustPermission
		}
		if err := saveUploads(ctx, tx, uploads, actor.ID, nil, nil, ""); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE users SET avatar_key = $1 WHERE id = $2`, uploads[0].Key, actor.ID)
		return err
	})
	switch {
	case err == nil:
		if account {
			seeOther(w, r, memberSettingsPath+"?saved=avatar")
			return
		}
		seeOther(w, r, currentSite(r).Links.UserPath(actor.Username))
	case errors.Is(err, errUploadQuota):
		if account {
			app.renderMemberAccount(w, r, actor, http.StatusTooManyRequests, memberAccountView{Dialog: "avatar", Error: err.Error()})
			return
		}
		data.Form.Errors = map[string]string{"form": err.Error()}
		app.renderMemberSettings(w, r, http.StatusTooManyRequests, data, memberProfileSettingsTab)
	case errors.Is(err, errTrustPermission):
		app.problem(w, r, http.StatusForbidden)
	default:
		app.databaseError(w, r, err)
	}
}
