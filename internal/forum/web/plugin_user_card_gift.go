package web

import (
	"crypto/rand"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"nextbuf/internal/forum/follows"
	"nextbuf/internal/forum/points"
	"nextbuf/internal/plugins/usercard"
)

const userCardGiftPattern = usercard.Path + "/{username}/gift"
const userCardGiftFragment = "text/html; fragment=user-card-gift"

type userCardGiftView struct {
	Recipient, ProfileURL, ActionURL, Key, Amount, Note, Error string
	Max, MaxNote, Sent, Fee, FeePercent                        int64
	Dialog                                                     bool
}

func userCardGiftPath(username string) string { return usercard.Path + "/" + username + "/gift" }

func isUserCardGiftDestination(path string) bool {
	value, ok := strings.CutPrefix(path, usercard.Path+"/")
	username, gift := strings.CutSuffix(value, "/gift")
	return ok && gift && usernamePattern.MatchString(username)
}

func (app *web) userCardGift(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	username := r.PathValue("username")
	site := currentSite(r)
	if !site.Open || !site.UserCardEnabled || !site.Points.Enabled || !usernamePattern.MatchString(username) {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	ctx := r.Context()
	data := view{Kind: "user-card-gift", Title: "赠送" + site.Points.Name, Site: site, User: actor, NoIndex: true}
	form := &data.UserCardGift
	form.ActionURL, form.ProfileURL = userCardGiftPath(username), site.Links.UserPath(username)
	form.Dialog = r.Header.Get("Accept") == userCardGiftFragment
	w.Header().Add("Vary", "Accept")
	renderGift := func(status int) {
		if form.Dialog {
			renderPage(w, r, status, "user-card-gift-content", data)
			return
		}
		app.render(w, r, status, data)
	}
	if sent := r.URL.Query().Get("sent"); r.Method == http.MethodGet && usercard.ValidGiftKey(sent) {
		recipient, amount, fee, err := usercard.GiftReceipt(ctx, app.store.pool, actor.ID, username, sent)
		if err != nil {
			app.contentError(w, r, err)
			return
		}
		form.Recipient, form.Sent, form.Fee = recipient.Name, amount, fee
		renderGift(http.StatusOK)
		return
	}
	if actor.Silenced || username == actor.Username {
		app.problem(w, r, http.StatusForbidden)
		return
	}
	recipient, err := usercard.FindGiftRecipient(ctx, app.store.pool, username, actor.ID)
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	form.Recipient, form.Max, form.MaxNote = recipient.Name, usercard.MaxGift, usercard.MaxGiftNote
	form.Key, form.FeePercent = rand.Text(), site.Points.GiftFeePercent
	if r.Method != http.MethodPost {
		renderGift(http.StatusOK)
		return
	}
	if !parseForm(w, r) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	form.Amount = r.PostForm.Get("amount")
	form.Note = normalizePostBody(r.PostForm.Get("note"))
	amount, amountErr := strconv.ParseInt(form.Amount, 10, 64)
	var percent int64
	var feeErr error
	if r.PostForm.Has("fee_percent") {
		percent, feeErr = strconv.ParseInt(r.PostForm.Get("fee_percent"), 10, 64)
	}
	input := usercard.GiftRequest{Key: r.PostForm.Get("request_key"), Note: form.Note, Amount: amount, FeePercent: percent}
	if usercard.ValidGiftKey(input.Key) {
		form.Key = input.Key
	}
	if !usercard.ValidGiftKey(input.Key) || feeErr != nil || percent < 0 || percent > points.MaxGiftFeePercent {
		form.Error = "赠送表单无效，请重新确认。"
	} else if amountErr != nil || amount < 1 || amount > usercard.MaxGift {
		form.Error = "请输入 1 至 1,000,000 之间的整数。"
	} else if !validPublishText(form.Note, usercard.MaxGiftNote, true) {
		form.Error = "请输入不超过 300 个字符的有效附言。"
	}
	if form.Error != "" {
		renderGift(http.StatusUnprocessableEntity)
		return
	}
	err = pgx.BeginFunc(ctx, app.store.pool, func(tx pgx.Tx) error {
		if err := follows.LockPair(ctx, tx, actor.ID, recipient.ID); err != nil {
			return err
		}
		policy, err := lockTrustPolicy(ctx, tx, actor.ID)
		if err != nil {
			return err
		}
		if policy.suspended || policy.silenced {
			return errTrustPermission
		}
		current, err := usercard.FindGiftRecipient(ctx, tx, username, actor.ID)
		if err != nil {
			return err
		}
		if current.ID != recipient.ID {
			return pgx.ErrNoRows
		}
		feePercent, enabled, err := usercard.LoadGiftSettings(ctx, tx)
		if err != nil {
			return err
		}
		if !enabled {
			return pgx.ErrNoRows
		}
		form.FeePercent = feePercent
		fee, err := usercard.SendGift(ctx, tx, actor.ID, recipient.ID, input, feePercent)
		if err == nil || errors.Is(err, points.ErrInsufficient) || errors.Is(err, usercard.ErrGiftFeeChanged) {
			if balanceErr := tx.QueryRow(ctx, `SELECT copper_balance FROM users WHERE id = $1`, actor.ID).Scan(&data.User.PointBalance); balanceErr != nil {
				return balanceErr
			}
		}
		form.Fee = fee
		return err
	})
	if errors.Is(err, points.ErrInsufficient) || errors.Is(err, usercard.ErrGiftConflict) || errors.Is(err, usercard.ErrGiftFeeChanged) {
		form.Error = err.Error()
		renderGift(http.StatusConflict)
		return
	}
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	if form.Dialog {
		form.Sent = amount
		renderGift(http.StatusOK)
		return
	}
	seeOther(w, r, form.ActionURL+"?sent="+input.Key)
}
