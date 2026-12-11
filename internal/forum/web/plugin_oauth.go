package web

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"nextbuf/internal/plugins/oauth"
)

const adminOAuthPath = adminPluginsPath + "/oauth"

type oauthView struct {
	Clients                                  []oauth.Client
	Grants                                   []oauth.Grant
	Request                                  oauth.Request
	Client                                   oauth.Client
	Issue, Notice, Secret, ClientID, Consent string
	ApplyIssue, FormIssue                    string
	Scopes                                   []string
	Authorization, DocsTab, GrantsTab        bool
	ApplyOpen                                bool
}

type oauthFormView struct {
	Client                              oauth.Client
	TrustPrefix                         string
	Issue                               string
	Email, EmailConfigured, AutoApprove bool
}

func (oauthFormView) TrustLevels() [5]int { return [5]int{0, 1, 2, 3, 4} }

func (form oauthFormView) TrustLabel(level int) string {
	return trustLevelLabel(form.TrustPrefix, level)
}

type oauthAppView struct {
	Client oauth.Client
	Site   siteSettings
	Form   oauthFormView
}

func (data view) OAuthApplicationForm() oauthFormView {
	form := oauthFormView{TrustPrefix: data.Site.TrustLevelPrefix, Email: data.Site.OAuthEmail, AutoApprove: data.Site.OAuthApplications.AutoApprove}
	if data.OAuth.Client.ID == "" {
		form.Client, form.Issue = data.OAuth.Client, data.OAuth.FormIssue
	}
	return form
}

func (data view) OAuthApp(client oauth.Client) oauthAppView {
	form := oauthFormView{Client: client, TrustPrefix: data.Site.TrustLevelPrefix, Email: data.Site.OAuthEmail, EmailConfigured: client.Allows("email")}
	if data.OAuth.FormIssue != "" && data.OAuth.Client.ID == client.ID {
		form.Client, form.Issue = data.OAuth.Client, data.OAuth.FormIssue
	}
	return oauthAppView{Client: client, Site: data.Site, Form: form}
}

func (app *web) registerOAuthRoutes(mux *http.ServeMux) {
	for _, prefix := range []string{oauth.Path, oauth.Path + "/grants", adminOAuthPath} {
		handler := app.memberOnly(privateRoute(app.memberOAuth))
		if prefix == adminOAuthPath {
			handler = app.adminOnly(privateRoute(app.adminOAuth))
		}
		mux.HandleFunc("GET "+prefix, handler)
		mux.HandleFunc("GET "+prefix+"/page/{page}", handler)
		if prefix != oauth.Path+"/grants" {
			mux.HandleFunc("POST "+prefix, handler)
		}
	}
	mux.HandleFunc("GET "+oauth.DocsPath, app.memberOnly(privateRoute(app.memberOAuth)))
	mux.HandleFunc("GET "+oauth.AuthorizePath, app.memberOnly(privateRoute(app.oauthAuthorize)))
	mux.HandleFunc("POST "+oauth.AuthorizePath, app.memberOnly(privateRoute(app.oauthAuthorize)))
	mux.HandleFunc("GET "+oauth.DiscoveryPath, app.oauthDiscovery)
	mux.HandleFunc("GET /oauth/.well-known/openid-configuration", app.oauthDiscovery)
	mux.HandleFunc("GET /oauth/discovery", app.oauthDiscovery)
	mux.HandleFunc("GET /oauth/openid_configuration", app.oauthDiscovery)
	mux.HandleFunc("POST "+oauth.TokenPath, app.oauthToken)
	mux.HandleFunc("GET "+oauth.UserInfoPath, app.oauthUserInfo)
	mux.HandleFunc("POST "+oauth.UserInfoPath, app.oauthUserInfo)
	mux.HandleFunc("GET "+oauth.KeysPath, app.oauthKeys)
}

func oauthDestination(raw string) bool {
	if len(raw) > 4096 {
		return false
	}
	u, err := url.ParseRequestURI(raw)
	if err != nil || u.IsAbs() || u.Host != "" || u.EscapedPath() != u.Path {
		return false
	}
	if u.Path == oauth.AuthorizePath {
		return u.RawQuery != ""
	}
	if u.Path == oauth.Path && u.RawQuery == "apply=1" {
		return true
	}
	if u.Path == oauth.DocsPath {
		return u.RawQuery == ""
	}
	return u.RawQuery == "" && (pluginPagePath(u.Path, oauth.Path) || pluginPagePath(u.Path, oauth.Path+"/grants"))
}

func oauthReady(site siteSettings) bool {
	return site.OAuthEnabled && site.Open && oauth.ValidIssuer(site.Origin)
}

func (app *web) oauthAuthorize(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	site := currentSite(r)
	if !oauthReady(site) {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	if len(r.URL.RawQuery) > 3500 {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	input, issue := oauth.ParseAuthorization(values)
	if input.ClientID == "" {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	client, err := oauth.ClientForRequest(r.Context(), app.store.pool, input)
	if errors.Is(err, oauth.ErrUnavailable) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	if issue == "" && !client.AllowsChallenge(input.Challenge) {
		issue = "invalid_request"
	}
	if issue == "" && !client.AllowsRequest(input, site.OAuthEmail) {
		issue = "invalid_scope"
	}
	if issue == "" && !actor.IsAdmin && actor.Trust < max(client.MinTrust, site.OAuthApplications.MinAuthorize) {
		issue = "access_denied"
	}
	if issue != "" {
		seeOther(w, r, input.Return("error", issue))
		return
	}
	if r.Method == http.MethodPost {
		if !parseForm(w, r) || !validOAuthConsent(r, site.Origin, input, client.Revision) {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
		switch r.PostForm.Get("decision") {
		case "deny":
			continueToCallback(w, r, input.Return("error", "access_denied"))
		case "approve":
			code, err := oauth.IssueCode(r.Context(), app.store.pool, site.Origin, input, client.Revision, actor.ID)
			if errors.Is(err, oauth.ErrChanged) || errors.Is(err, oauth.ErrUnavailable) {
				continueToCallback(w, r, input.Return("error", "access_denied"))
				return
			}
			if err != nil {
				app.databaseError(w, r, err)
				return
			}
			continueToCallback(w, r, input.Return("code", code))
		default:
			app.problem(w, r, http.StatusBadRequest)
		}
		return
	}
	until := strconv.FormatInt(time.Now().Add(5*time.Minute).Unix(), 10)
	data := view{Kind: "oauth", Title: "应用授权", User: actor, OAuth: oauthView{Authorization: true, Request: input, Client: client,
		Scopes: strings.Fields(input.Scope), Consent: until + "." + oauthConsent(r, site.Origin, input, client.Revision, until)}}
	app.render(w, r, http.StatusOK, data)
}

func oauthConsent(r *http.Request, issuer string, input oauth.Request, revision int64, until string) string {
	mac := hmac.New(sha256.New, sessionDigest(r))
	// Require consent from the page that discloses the username in the account scope.
	mac.Write([]byte("oauth-consent-v2\n" + issuer + "\n" + input.URL() + "\n" + strconv.FormatInt(revision, 10) + "\n" + until))
	return hex.EncodeToString(mac.Sum(nil))
}

func validOAuthConsent(r *http.Request, issuer string, input oauth.Request, revision int64) bool {
	until, sig, _ := strings.Cut(r.PostForm.Get("consent"), ".")
	expires, err := strconv.ParseInt(until, 10, 64)
	return err == nil && expires >= time.Now().Unix() && hmac.Equal([]byte(sig), []byte(oauthConsent(r, issuer, input, revision, until)))
}

func protocolJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func oauthError(w http.ResponseWriter, status int, issue string) {
	protocolJSON(w, status, map[string]string{"error": issue})
}

func (app *web) oauthDiscovery(w http.ResponseWriter, r *http.Request) {
	site := currentSite(r)
	if !oauthReady(site) {
		oauthError(w, 404, "not_found")
		return
	}
	issuer := site.Origin
	scopes := []string{"openid", "profile"}
	if site.OAuthEmail {
		scopes = append(scopes, "email")
	}
	protocolJSON(w, 200, map[string]any{
		"issuer": issuer, "authorization_endpoint": issuer + oauth.AuthorizePath, "token_endpoint": issuer + oauth.TokenPath,
		"userinfo_endpoint": issuer + oauth.UserInfoPath, "jwks_uri": issuer + oauth.KeysPath,
		"response_types_supported": []string{"code"}, "response_modes_supported": []string{"query"},
		"grant_types_supported": []string{"authorization_code"}, "subject_types_supported": []string{"pairwise"},
		"id_token_signing_alg_values_supported": []string{"RS256"}, "code_challenge_methods_supported": []string{"S256"},
		"scopes_supported": scopes, "token_endpoint_auth_methods_supported": []string{"client_secret_basic", "client_secret_post"},
		"claims_supported":           []string{"iss", "sub", "aud", "iat", "exp", "nonce", "at_hash", "id", "uid", "username", "preferred_username", "name", "nickname", "avatar", "picture", "bio", "website", "trust_level", "registered_at", "email", "email_verified"},
		"claims_parameter_supported": false, "request_parameter_supported": false, "request_uri_parameter_supported": false,
	})
}

func (app *web) oauthKeys(w http.ResponseWriter, r *http.Request) {
	if !oauthReady(currentSite(r)) {
		oauthError(w, 404, "not_found")
		return
	}
	keys, err := oauth.Keys(r.Context(), app.store.pool)
	if err != nil {
		oauthServerError(w, r, err)
		return
	}
	protocolJSON(w, 200, map[string]any{"keys": keys})
}

func (app *web) oauthToken(w http.ResponseWriter, r *http.Request) {
	site := currentSite(r)
	if !oauthReady(site) {
		oauthError(w, 404, "not_found")
		return
	}
	if !parseFormWithLimit(w, r, 8192) || r.URL.RawQuery != "" {
		oauthError(w, 400, "invalid_request")
		return
	}
	for key, values := range r.PostForm {
		switch key {
		case "client_id", "client_secret", "code", "redirect_uri", "code_verifier", "grant_type":
			if len(values) == 1 {
				continue
			}
		}
		oauthError(w, 400, "invalid_request")
		return
	}
	if r.PostForm.Get("grant_type") != "authorization_code" {
		oauthError(w, 400, "unsupported_grant_type")
		return
	}
	client, secret := r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
	if r.Header.Get("Authorization") != "" {
		id, pass, ok := r.BasicAuth()
		if !ok || r.PostForm.Has("client_secret") {
			oauthError(w, 400, "invalid_request")
			return
		}
		basicID, idErr := url.QueryUnescape(id)
		basicSecret, passErr := url.QueryUnescape(pass)
		if idErr != nil || passErr != nil || client != "" && client != basicID {
			oauthError(w, 400, "invalid_request")
			return
		}
		client, secret = basicID, basicSecret
	}
	out, err := oauth.Exchange(r.Context(), app.store.pool, site.Origin, oauth.ExchangeRequest{ClientID: client, Secret: secret,
		Code: r.PostForm.Get("code"), Redirect: r.PostForm.Get("redirect_uri"), Verifier: r.PostForm.Get("code_verifier")}, avatarURL)
	switch {
	case err == nil:
		protocolJSON(w, 200, out)
	case errors.Is(err, oauth.ErrClient):
		w.Header().Set("WWW-Authenticate", `Basic realm="NextBuf OAuth"`)
		oauthError(w, 401, "invalid_client")
	case errors.Is(err, oauth.ErrGrant):
		oauthError(w, 400, "invalid_grant")
	case errors.Is(err, oauth.ErrUnavailable):
		oauthError(w, 503, "temporarily_unavailable")
	default:
		oauthServerError(w, r, err)
	}
}

func (app *web) oauthUserInfo(w http.ResponseWriter, r *http.Request) {
	site := currentSite(r)
	if !oauthReady(site) {
		oauthError(w, 404, "not_found")
		return
	}
	scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	if !strings.EqualFold(scheme, "Bearer") {
		token = ""
	}
	claims, err := oauth.UserInfo(r.Context(), app.store.pool, site.Origin, token, avatarURL)
	switch {
	case err == nil:
		protocolJSON(w, 200, claims)
	case errors.Is(err, oauth.ErrToken):
		w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
		oauthError(w, 401, "invalid_token")
	case errors.Is(err, oauth.ErrUnavailable):
		oauthError(w, 503, "temporarily_unavailable")
	default:
		oauthServerError(w, r, err)
	}
}

func oauthServerError(w http.ResponseWriter, r *http.Request, err error) {
	slog.ErrorContext(r.Context(), "oauth request", "route", r.Pattern, "error", err)
	oauthError(w, 500, "server_error")
}

func (app *web) memberOAuth(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	if !oauthReady(currentSite(r)) {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	if r.URL.Path == oauth.DocsPath {
		app.render(w, r, http.StatusOK, view{Kind: "oauth", Title: "开发者文档", User: actor, OAuth: oauthView{DocsTab: true}})
		return
	}
	app.manageOAuth(w, r, actor, false)
}

func (app *web) adminOAuth(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	app.manageOAuth(w, r, actor, true)
}

func (app *web) manageOAuth(w http.ResponseWriter, r *http.Request, actor sessionUser, admin bool) {
	ctx := r.Context()
	site := currentSite(r)
	data := view{Kind: "oauth", Title: "开放登录", User: actor, AdminPage: admin}
	root := oauth.Path
	if admin {
		data.Kind, root = "admin-oauth", adminOAuthPath
	} else {
		data.OAuth.GrantsTab = strings.HasPrefix(r.URL.Path, oauth.Path+"/grants")
		if data.OAuth.GrantsTab {
			data.Title = "授权记录"
		} else {
			switch minimum := site.OAuthApplications.MinTrust; {
			case actor.Silenced:
				data.OAuth.ApplyIssue = "当前账号处于禁言状态，暂时无法申请应用。"
			case actor.Trust < minimum:
				data.OAuth.ApplyIssue = "申请应用需要达到 " + site.TrustLabel(minimum) + "。"
			}
			data.OAuth.ApplyOpen = r.URL.Query().Get("apply") == "1" && data.OAuth.ApplyIssue == ""
		}
	}
	page := pluginPage(r)
	if page < 1 {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	status := http.StatusOK
	if r.Method == http.MethodPost {
		if !parseFormWithLimit(w, r, 12<<10) {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
		action, id := r.PostForm.Get("action"), r.PostForm.Get("id")
		if !admin && action == "revoke" {
			data.OAuth.GrantsTab = r.PostForm.Get("from") != "overview"
			if data.OAuth.GrantsTab {
				data.Title = "授权记录"
			}
		}
		if !admin && action == "save" {
			data.OAuth.Client = oauth.Client{ID: id, Name: strings.TrimSpace(r.PostForm.Get("name")),
				Description: strings.TrimSpace(r.PostForm.Get("description")), Redirects: strings.Fields(r.PostForm.Get("redirects")),
				Scopes: r.PostForm["scope"]}
		}
		var err error
		if admin && (action == "settings" || action == "rotate-signing") {
			enabled, email := r.PostForm.Has("enabled"), r.PostForm.Has("email")
			trust, trustErr := strconv.Atoi(r.PostForm.Get("min_trust"))
			authorize, authorizeErr := strconv.Atoi(r.PostForm.Get("min_authorize"))
			minutes, minutesErr := strconv.Atoi(r.PostForm.Get("access_minutes"))
			if action == "settings" && (trustErr != nil || r.PostForm.Has("min_authorize") && authorizeErr != nil || minutesErr != nil || minutes < 1) {
				err = oauth.ErrInvalid
			} else {
				settings := oauth.ApplicationSettings{MinTrust: trust, MinAuthorize: authorize, AutoApprove: r.PostForm.Has("auto_approve"), AccessMinutes: minutes}
				err = oauth.SaveSettings(ctx, app.store.pool, enabled, email, action == "rotate-signing", settings)
			}
		} else {
			err = pgx.BeginFunc(ctx, app.store.pool, func(tx pgx.Tx) error {
				if !admin {
					if err := oauth.LockEnabled(ctx, tx, currentSite(r).Origin); err != nil {
						return err
					}
				}
				if !admin && action != "revoke" {
					policy, err := lockTrustPolicy(ctx, tx, actor.ID)
					if err != nil {
						return err
					}
					if policy.suspended || policy.silenced {
						return errTrustPermission
					}
				}
				if action == "save" && !admin {
					minTrust, parseErr := strconv.Atoi(r.PostForm.Get("client_min_trust"))
					if parseErr != nil && r.PostForm.Has("client_min_trust") {
						return oauth.ErrInvalid
					}
					data.OAuth.Client.MinTrust = minTrust
					data.OAuth.ClientID, data.OAuth.Secret, err = oauth.SaveClient(ctx, tx, actor.ID, data.OAuth.Client)
				} else {
					data.OAuth.ClientID = id
					data.OAuth.Secret, err = oauth.ChangeClient(ctx, tx, actor.ID, id, action, strings.TrimSpace(r.PostForm.Get("reason")), admin)
				}
				if err != nil {
					return err
				}
				_, err = tx.Exec(ctx, `INSERT INTO forum_events (event_type,node_id,topic_id,post_id,actor_id) VALUES ($1,0,0,0,$2)`, "oauth_client_"+action, actor.ID)
				return err
			})
		}
		switch {
		case errors.Is(err, errTrustPermission):
			app.problem(w, r, http.StatusForbidden)
			return
		case errors.Is(err, oauth.ErrInvalid), errors.Is(err, oauth.ErrLimit), errors.Is(err, oauth.ErrUnavailable), errors.Is(err, oauth.ErrChanged), errors.Is(err, oauth.ErrIssuer), errors.Is(err, oauth.ErrApplicationTrust), errors.Is(err, oauth.ErrEmailScope):
			data.OAuth.Issue = err.Error()
		case err != nil:
			app.databaseError(w, r, err)
			return
		}
		if data.OAuth.Issue != "" {
			status = http.StatusUnprocessableEntity
			if !admin && action == "save" {
				data.OAuth.FormIssue, data.OAuth.Issue = data.OAuth.Issue, ""
				data.OAuth.ApplyOpen = id == ""
			}
		} else if data.OAuth.Secret == "" {
			if action == "revoke" && data.OAuth.GrantsTab {
				root += "/grants"
			}
			seeOther(w, r, root+"?saved=1")
			return
		} else if action == "save" {
			data.OAuth.Notice = "应用已创建。审核状态可在下方查看。"
			data.OAuth.Client = oauth.Client{}
		} else if action == "rotate" {
			data.OAuth.Notice = "客户端密钥已重置。"
		}
	}
	if r.URL.Query().Get("saved") == "1" {
		data.OAuth.Notice = "操作已保存。"
	}
	owner := actor.ID
	if admin {
		owner = 0
	}
	if !admin {
		grantPage := int64(1)
		if data.OAuth.GrantsTab {
			grantPage = page
		}
		grants, err := oauth.Grants(ctx, app.store.pool, owner, grantPage)
		if err != nil {
			app.databaseError(w, r, err)
			return
		}
		data.OAuth.Grants = grants
		if data.OAuth.GrantsTab && !pluginPagination(w, r, app, grants, page, func(g oauth.Grant) int64 { return g.Total }, oauth.PageSize, oauth.Path+"/grants", &data) {
			return
		}
	}
	if !data.OAuth.GrantsTab {
		clients, err := oauth.Lists(ctx, app.store.pool, owner, page)
		if err != nil {
			app.databaseError(w, r, err)
			return
		}
		data.OAuth.Clients = clients
		if data.OAuth.FormIssue != "" && data.OAuth.Client.ID != "" {
			for _, client := range clients {
				if client.ID == data.OAuth.Client.ID && client.Status != "disabled" {
					data.OAuth.Client.Status = client.Status
					break
				}
			}
			if data.OAuth.Client.Status == "" {
				data.OAuth.Issue, data.OAuth.FormIssue = data.OAuth.FormIssue, ""
			}
		}
		if !pluginPagination(w, r, app, clients, page, func(c oauth.Client) int64 { return c.Total }, oauth.PageSize, root, &data) {
			return
		}
	}
	app.render(w, r, status, data)
}

func pluginPagePath(path, root string) bool {
	if path == root {
		return true
	}
	page, ok := strings.CutPrefix(path, root+"/page/")
	return ok && parseAdminNodeID(page) > 0
}
