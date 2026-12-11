package web

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"nextbuf/internal/forum/follows"
	"nextbuf/internal/forum/messages"
	"nextbuf/internal/plugins/onlineusers"
	"nextbuf/internal/plugins/shop"
	"nextbuf/internal/plugins/usercard"
	"nextbuf/internal/plugins/verify"
)

const adminUserCardPath = adminPluginsPath + "/" + usercard.ID

type userCardView struct {
	Profile                                      profileIdentity
	Username, ProfileURL, RelationshipURL        string
	RepliesURL, FollowingURL, FollowersURL       string
	FollowLogin, MessageURL, GiftURL, BlockLogin string
	JoinedDate, LastActiveDate, LastActiveTitle  string
	PointsName                                   string
	BlackhouseURL                                string
	Details                                      usercard.Details
	Settings                                     usercard.Settings
	Follows                                      follows.Summary
	Appearance                                   shop.Appearance
	Online, ShowActions, CanFollow               bool
	VerificationAvatar                           verify.Badge
	Time                                         timeSettings
}

func (app *web) adminUserCard(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	if r.Method != http.MethodPost {
		app.render(w, r, http.StatusOK, view{Kind: "admin-user-card", Title: "用户卡片", AdminPage: true,
			User: actor, PluginSettingsSaved: r.URL.Query().Get("saved") == "1"})
		return
	}
	if !parseForm(w, r) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	settings, err := usercard.ReadSettings(r.PostForm)
	if err != nil {
		app.render(w, r, http.StatusUnprocessableEntity, view{Kind: "admin-user-card", Title: "用户卡片", AdminPage: true, User: actor,
			UserCardSettingError: err.Error()})
		return
	}
	if err := usercard.Save(r.Context(), app.store.pool, r.PostForm.Has("enabled"), settings); err != nil {
		app.databaseError(w, r, err)
		return
	}
	seeOther(w, r, adminUserCardPath+"?saved=1")
}

func (app *web) userCard(w http.ResponseWriter, r *http.Request) {
	username := r.PathValue("username")
	site := currentSite(r)
	if !site.UserCardEnabled || !usernamePattern.MatchString(username) {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	ctx := r.Context()
	profile, err := app.store.profileIdentity(ctx, site, username, site.Verification.Enabled && (!site.Verification.HideCard || site.Verification.ShowAvatar()))
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	details, err := usercard.LoadDetails(ctx, app.store.pool, profile.ID)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	actor, err := app.store.session(ctx, r)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	summary, err := follows.ProfileSummary(ctx, app.store.pool, profile.ID, actor.ID)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	details.Signature = strings.TrimSpace(details.Signature)
	if site.UserCard.HideSignature || actor.ID != profile.ID && (actor.Preferences.HideSignatures || summary.ViewerBlocks) {
		details.Signature = ""
	}
	profile.Verification = site.Verification.Badge(profile.Verification)
	data := userCardView{Profile: profile, Username: username, Details: details, Follows: summary, Settings: site.UserCard,
		ProfileURL: site.Links.UserPath(username), PointsName: site.Points.Name, Time: site.Time,
		RepliesURL:   site.Links.userActivityPath(username, "replies", 1),
		FollowingURL: site.Links.userActivityPath(username, "following", 1),
		FollowersURL: site.Links.userActivityPath(username, "followers", 1)}
	if site.Verification.ShowAvatar() {
		data.VerificationAvatar = profile.Verification
	}
	if site.Verification.HideCard {
		data.Profile.Verification = verify.Badge{}
	}
	if site.Open && site.OnlineUsers.ShowDot() {
		online, err := onlineusers.OnlineUsernames(ctx, app.store.pool, site.OnlineUsers, []string{username})
		data.Online = err == nil && len(online) > 0
	}
	dateLayout := timeLayout(dateFormats, site.Time.DateFormat)
	if dateLayout == "" {
		dateLayout = time.DateOnly
	}
	if profile.RegisteredAt != nil {
		data.JoinedDate = site.Time.local(*profile.RegisteredAt).Format(dateLayout)
	}
	if details.LastActive != nil {
		data.LastActiveDate = site.Time.local(*details.LastActive).Format(dateLayout)
		data.LastActiveTitle = site.Time.Absolute(*details.LastActive)
	}
	if shopEnabled(site) {
		looks, err := shop.Appearances(ctx, app.store.pool, []string{username})
		if err != nil {
			app.databaseError(w, r, err)
			return
		}
		data.Appearance = looks[username]
	}
	data.ShowActions = actor.ID != profile.ID && !profile.Bot && (details.Available || summary.ViewerBlocks)
	if actor.canManageBlackhouse(site) && profile.BlackhouseEligible(actor.ID) {
		data.BlackhouseURL = blackhouseManagePath(username)
	}
	data.CanFollow = summary.ViewerFollows || (details.Available && profile.AllowFollowers && !summary.Blocked && !actor.Silenced)
	if data.ShowActions {
		data.RelationshipURL = usercard.Path + "/" + username + "/relationship"
		if site.Points.Enabled && details.Available && !summary.Blocked && !actor.Silenced {
			data.GiftURL = userCardGiftPath(username)
		}
	}
	if data.ShowActions && actor.ID == 0 {
		if data.CanFollow {
			data.FollowLogin = authURL("/login", data.ProfileURL)
		}
		data.BlockLogin = authURL("/login", data.ProfileURL)
		data.MessageURL = (messages.Peer{Username: username}).ComposePath()
	} else if data.ShowActions && details.Available && !site.UserCard.HideMessage {
		peer, err := messages.FindPeer(ctx, app.store.pool, actor.ID, 0, username)
		if err != nil {
			app.contentError(w, r, err)
			return
		}
		if privateSendHint(site, actor, peer) == "" {
			data.MessageURL = peer.ComposePath()
			if peer.ConversationID != 0 {
				data.MessageURL = peer.Path()
			}
		}
	}
	w.Header().Set("X-Robots-Tag", "noindex")
	w.Header().Set("Cache-Control", "private, no-store")
	renderPage(w, r, http.StatusOK, "user-card-content", data)
}

func (app *web) userCardRelationship(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	username := r.PathValue("username")
	if !currentSite(r).UserCardEnabled || !usernamePattern.MatchString(username) {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	if !parseForm(w, r) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	state := r.PostForm.Get("enabled")
	if state != "true" && state != "false" {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	enabled := state == "true"
	ctx := r.Context()
	var err error
	switch r.PostForm.Get("action") {
	case "follow":
		if currentSite(r).UserCard.HideFollow {
			app.problem(w, r, http.StatusNotFound)
			return
		}
		err = app.store.changeMemberFollow(ctx, actor.ID, username, enabled)
	case "block":
		err = pgx.BeginFunc(ctx, app.store.pool, func(tx pgx.Tx) error {
			var targetID int64
			if err := tx.QueryRow(ctx, `SELECT id FROM users WHERE username = $1 AND NOT is_bot`, username).Scan(&targetID); err != nil {
				return err
			}
			if actor.ID == targetID {
				return errTrustPermission
			}
			return setMemberBlock(ctx, tx, actor.ID, targetID, enabled)
		})
	default:
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	if errors.Is(err, follows.ErrBlocked) {
		app.problem(w, r, http.StatusForbidden)
		return
	}
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
