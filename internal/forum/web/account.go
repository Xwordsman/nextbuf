package web

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"nextbuf/internal/forum/mail"
	"nextbuf/internal/forum/messages"
	"nextbuf/internal/forum/topics"
	"nextbuf/internal/forum/trust"
	"nextbuf/internal/plugins/ads"
	"nextbuf/internal/plugins/invite"
	"nextbuf/internal/plugins/shop"
)

const (
	sessionCookie = "nextbuf_session"
	sessionAge    = 7 * 24 * time.Hour
)

type sessionUser struct {
	ID                  int64
	Username            string
	Name                string
	AvatarKey           string
	IsAdmin             bool
	Backend             bool
	NeedsTOTP           bool
	Patrol              string
	PatrolNodes         []int64
	UnreadNotifications int
	UnreadConversations int
	Trust               int
	Silenced            bool
	CanReport           bool
	CanEditTopic        bool
	EditMinutes         int
	PointBalance        int64
	AdminEntryVersion   int64
	ThemePreview        forumTheme
	ThemePreviewLocal   bool
	Preferences         memberPreferences
}

var errSuspended = errors.New("account is suspended")
var errLoginOTPRequired = errors.New("two-step verification code required")

const trustedAccountEmail = `(u.email_verified_at IS NOT NULL OR u.legacy_recovery_email_hash = sha256(convert_to(u.email, 'UTF8')))`

func authDialogRequest(r *http.Request) bool {
	return r.Header.Get("X-NextBuf-Auth-Dialog") == "1"
}

func (u sessionUser) topicReader() topics.Reader {
	return topics.Reader{ID: u.ID, Admin: u.IsAdmin, PatrolAll: u.patrolAll(), PatrolNodes: u.scopedPatrol()}
}

func (u sessionUser) CanReplyTo(topic topics.Topic) bool {
	return !u.Silenced && !topic.Hidden && !topic.Deleted && !topic.Locked
}

func (u sessionUser) CanCloseTopic(topic topics.Topic) bool {
	return !topic.Deleted && (u.CanPatrol(topic.NodeID) || u.Trust == 4 && !u.Silenced && !topic.Hidden)
}

func (u sessionUser) CanPatrol(nodeID int64) bool {
	return u.patrolAll() || !u.Silenced && u.Patrol == "nodes" && slices.Contains(u.PatrolNodes, nodeID)
}

func (u sessionUser) patrolAll() bool { return u.IsAdmin || !u.Silenced && u.Patrol == "all" }

func (u sessionUser) scopedPatrol() []int64 {
	if u.Silenced || u.Patrol != "nodes" {
		return nil
	}
	return u.PatrolNodes
}

func (u sessionUser) CanEditBody(post topics.Post) bool {
	return u.ID != 0 && !u.Silenced && (u.IsAdmin || u.Trust == 4 ||
		(u.ID == post.AuthorID && editWithinLimit(post.CreatedAt, u.EditMinutes)))
}

// Use the same login attempt counter for both identifiers. Recheck the email
// under the user row lock in case it changed after this lookup.
func (s store) loginUsername(ctx context.Context, identifier string) (string, error) {
	if !strings.Contains(identifier, "@") {
		return identifier, nil
	}
	var username string
	err := s.pool.QueryRow(ctx, `SELECT u.username FROM users u WHERE u.email = $1 AND `+trustedAccountEmail, identifier).Scan(&username)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return username, err
}

func (app *web) login(w http.ResponseWriter, r *http.Request) {
	data := view{Kind: "login", Title: "登录"}
	site := currentSite(r)
	data.Form.Maintenance = !site.Open
	data.Form.RegisterAvailable = site.Open && site.RegistrationOpen
	data.Form.AdminOTP = site.Security.RequireTOTP
	if site.Security.Captcha == "all" {
		data.Form.CaptchaKey = app.captcha.siteKey
	}
	if r.Method != http.MethodPost {
		data.Form.Next = loginDestination(r.URL.Query().Get("next"), site.Links)
		data.Form.Registered = r.URL.Query().Get("registered") == "1"
		data.Form.PasswordReset = r.URL.Query().Get("reset") == "1"
		data.Form.AccountClosed = r.URL.Query().Get("closed") == "1"
		app.render(w, r, http.StatusOK, data)
		return
	}
	data.Form.Errors = make(map[string]string)
	if !parseForm(w, r) {
		data.Form.Errors["form"] = "无法读取表单，请重新填写后提交。"
		app.render(w, r, http.StatusBadRequest, data)
		return
	}
	data.Form.Next = loginDestination(r.PostForm.Get("next"), site.Links)
	data.Form.Username = strings.ToLower(strings.TrimSpace(r.PostForm.Get("username")))
	password := r.PostForm.Get("password")
	siteOpen := !data.Form.Maintenance
	if site.Security.Captcha == "all" && !app.verifyCaptcha(r, &data.Form, "login") {
		app.render(w, r, http.StatusUnprocessableEntity, data)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	username, err := app.store.loginUsername(ctx, data.Form.Username)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	token := rand.Text()
	ip := app.clientIP(r)
	enrollTOTP := false
	err = app.store.authenticate(ctx, "login", username, ip, func(tx pgx.Tx, settings securitySettings) error {
		if settings.Captcha == "all" && site.Security.Captcha != "all" {
			return errCaptchaChanged
		}
		var userID int64
		var hash string
		var backend, suspended, bound bool
		err := tx.QueryRow(ctx, `SELECT u.id, u.password_hash, g.backend, COALESCE(u.suspended_until > now(), false)
			FROM users u JOIN admin_groups g ON g.id = u.admin_group_id
			WHERE u.username = $1 AND u.password_hash IS NOT NULL AND u.account_closed_at IS NULL AND ($2 OR g.backend)
			AND (u.username = $3 OR (u.email = $3 AND `+trustedAccountEmail+`))
			FOR NO KEY UPDATE OF u FOR SHARE OF g`, username, siteOpen, data.Form.Username).Scan(&userID, &hash, &backend, &suspended)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if !checkCredential(hash, password) {
			return errAuthInvalid
		}
		if suspended {
			return errSuspended
		}
		var version int64
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM admin_totp WHERE user_id = $1 AND (member_enabled OR $2))`,
			userID, backend && settings.RequireTOTP).Scan(&bound); err != nil {
			return err
		}
		if bound {
			data.Form.AdminOTP = true
			if strings.TrimSpace(r.PostForm.Get("otp")) == "" {
				return errLoginOTPRequired
			}
			version, err = verifyAdminTOTP(ctx, tx, userID, r.PostForm.Get("otp"), true)
			if err != nil {
				return err
			}
		}
		enrollTOTP = !bound && backend && settings.RequireTOTP
		if err := insertSession(ctx, tx, userID, token, sessionDigest(r), version, ip, r.UserAgent()); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE users SET last_login_at = statement_timestamp(), last_login_ip = $2 WHERE id = $1`, userID, ip)
		return err
	})
	if err != nil {
		switch {
		case errors.Is(err, errSuspended):
			data.Form.Errors["form"] = "此账号正在停权期间。"
			app.render(w, r, http.StatusForbidden, data)
		case errors.Is(err, errLoginOTPRequired):
			data.Form.Errors["form"] = "请输入两步验证动态码或恢复码。"
			app.render(w, r, http.StatusUnprocessableEntity, data)
		case errors.Is(err, errAuthInvalid), isAuthLocked(err):
			data.Form.Errors["form"] = authIssue(err)
			app.render(w, r, authErrorStatus(w, err), data)
		case errors.Is(err, errCaptchaChanged):
			data.Form.Errors["form"] = "验证设置已更新，请刷新登录页面后重试。"
			app.render(w, r, http.StatusConflict, data)
		default:
			app.databaseError(w, r, err)
		}
		return
	}
	app.writeSessionCookie(w, r, token, int(sessionAge.Seconds()))
	if authDialogRequest(r) {
		w.Header().Set("Cache-Control", "no-store")
		if enrollTOTP {
			w.Header().Set("Location", adminTOTPPath)
		} else if !siteOpen {
			w.Header().Set("Location", adminPath)
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if enrollTOTP {
		seeOther(w, r, adminTOTPPath)
		return
	}
	destination := data.Form.Next
	if !siteOpen && !maintenanceRoute(destination) {
		destination = adminPath
	}
	if destination == "" {
		destination = "/"
	}
	seeOther(w, r, destination)
}

func loginDestination(path string, links linkSettings) string {
	base, query, _ := strings.Cut(path, "?")
	switch base {
	case communityAccessPath, ads.Path:
		return path
	case legacyCommunityAccessPath:
		return linkAddress(communityAccessPath, query)
	}
	if isCommunityPagePath(strings.TrimPrefix(path, legacyCommunityPrefix)) || isProfileDestination(path, links) || isMemberSettingsDestination(path) || nodeLoginDestination(path, links) {
		return path
	}
	if oauthDestination(path) || payLoginDestination(path) || path == checkInPath || path == pointHistoryPath || isInviteDestination(path, invite.Path) || verificationLoginDestination(path) || tipDestination(path) || shopDestination(path, shop.Path) || adsDestination(base, ads.MinePath) || isUserCardGiftDestination(path) {
		return path
	}
	switch path {
	case adminPath, adminSiteSettingsPath, adminCommunityPagesPath, adminSEOSettingsPath, adminLinkSettingsPath, adminTrustPath, adminRegistrationPath, adminPointsPath, adminTimePath, adminUploadPath, adminWatermarkPath, adminSearchPath, adminMailPath, adminSecurityPath, adminTOTPPath, adminReviewPath, adminPostingPath, "/topics/new", notificationsPath, bookmarksPath:
		return path
	default:
		if token, ok := strings.CutPrefix(path, memberSettingsPath+"?verify-email="); ok && activationToken.MatchString(token) {
			return path
		}
		if isAdminForumPath(path) || isAdminUserPath(path) || isAdminExtensionPath(path) || isPrivateMessageDestination(path) {
			return path
		}
		if raw, ok := strings.CutPrefix(path, adminReviewPath+"?"); ok {
			if query, err := url.ParseQuery(raw); err == nil && parseAdminNodeID(query.Get("id")) > 0 {
				return path
			}
		}
		for level := 0; level <= 4; level++ {
			if path == adminTrustPath+"?level="+strconv.Itoa(level) {
				return path
			}
		}
		if u, err := url.Parse(path); err == nil && u.Path == adminMailPath && u.Query().Get("tab") == "templates" {
			if kind, ok := mail.FindKind(u.Query().Get("kind")); ok {
				return adminMailPath + "?" + url.Values{"tab": {"templates"}, "kind": {kind.Key}}.Encode()
			}
		}
		if u, err := url.ParseRequestURI(path); err == nil && u.Path == adminEntryPath {
			next := u.Query().Get("next")
			if strings.HasPrefix(next, adminPath+"/settings/") || isAdminForumPath(next) || isAdminUserPath(next) || isAdminExtensionPath(next) {
				return adminDestination(next)
			}
			return adminPath
		}
		return replyDestination(path, links)
	}
}

func adminDestination(path string) string {
	if path = loginDestination(path, linkSettings{}); path == adminPath || strings.HasPrefix(path, adminPath+"/") {
		return path
	}
	return adminPath
}

func replyDestination(path string, links linkSettings) string {
	u, err := url.Parse(path)
	if err != nil || u.IsAbs() || u.Host != "" || u.EscapedPath() != u.Path || strings.HasSuffix(u.Path, "/") {
		return ""
	}
	kind, slug, tail := links.match(u.Path)
	if kind != "topic" || tail != "" || !slugPattern.MatchString(slug) {
		return ""
	}
	if path == u.Path+"#reply" {
		return path
	}
	topicID, err := strconv.ParseInt(slug, 10, 64)
	if err != nil || topicID < 1 {
		return ""
	}
	canonicalPath := links.TopicPath(topicID) + strings.TrimPrefix(path, u.Path)
	if u.Fragment == "reply" {
		position, err := strconv.ParseInt(u.Query().Get("reply-to"), 10, 32)
		if err == nil && position > 1 {
			oldParams := url.Values{"reply-to": {strconv.FormatInt(position, 10)}}
			setReplyPageCursor(oldParams, int(position))
			if canonicalPath == links.ReplyComposerURL(topicID, int(position)) || canonicalPath == links.TopicPath(topicID)+"?"+oldParams.Encode()+"#reply" {
				return links.ReplyComposerURL(topicID, int(position))
			}
		}
	} else if floor, ok := strings.CutPrefix(u.Fragment, "post-"); ok {
		position, err := strconv.ParseInt(floor, 10, 32)
		if err == nil && position > 0 {
			oldParams := make(url.Values)
			setReplyPageCursor(oldParams, int(position))
			oldURL := links.TopicPath(topicID)
			if len(oldParams) > 0 {
				oldURL += "?" + oldParams.Encode()
			}
			if canonicalPath == links.ReplyLocation(topicID, int(position)) || canonicalPath == oldURL+"#post-"+floor {
				return links.ReplyLocation(topicID, int(position))
			}
		}
	}
	return ""
}

func authURL(path, next string) string {
	if next == "" {
		return path
	}
	return path + "?" + url.Values{"next": {next}}.Encode()
}

func (app *web) adminOnly(handler func(http.ResponseWriter, *http.Request, sessionUser)) http.HandlerFunc {
	return app.adminAccess(handler, func(u sessionUser) bool { return u.IsAdmin }, false)
}

func (app *web) backendOnly(handler func(http.ResponseWriter, *http.Request, sessionUser)) http.HandlerFunc {
	return app.adminAccess(handler, func(u sessionUser) bool { return u.Backend }, false)
}

func (app *web) adminAuthenticator(handler func(http.ResponseWriter, *http.Request, sessionUser)) http.HandlerFunc {
	return app.adminAccess(handler, func(u sessionUser) bool { return u.Backend }, true)
}

func (app *web) adminAccess(handler func(http.ResponseWriter, *http.Request, sessionUser), allowed func(sessionUser) bool, enrollment bool) http.HandlerFunc {
	return app.memberOnly(func(w http.ResponseWriter, r *http.Request, actor sessionUser) {
		if enrollment && actor.NeedsTOTP {
			handler(w, r, actor)
			return
		}
		if !allowed(actor) {
			app.problem(w, r, http.StatusForbidden)
			return
		}
		if version := currentSite(r).AdminEntryVersion; version != 0 && actor.AdminEntryVersion != version {
			if r.Method == http.MethodGet || r.Method == http.MethodHead {
				seeOther(w, r, authURL(adminEntryPath, adminDestination(r.URL.RequestURI())))
			} else {
				app.problem(w, r, http.StatusForbidden)
			}
			return
		}
		handler(w, r, actor)
	})
}

func (app *web) memberOnly(handler func(http.ResponseWriter, *http.Request, sessionUser)) http.HandlerFunc {
	return app.memberRoute(handler, true)
}

func (app *web) memberRoute(handler func(http.ResponseWriter, *http.Request, sessionUser), withCounts bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
		defer cancel()
		actor, err := app.store.sessionWithCounts(ctx, r, withCounts)
		if err != nil {
			app.databaseError(w, r, err)
			return
		}
		if actor.ID == 0 {
			if r.Method == http.MethodPost {
				app.problem(w, r, http.StatusForbidden)
			} else {
				seeOther(w, r, authURL("/login", r.URL.RequestURI()))
			}
			return
		}
		if timeout := requestTimeout(r); timeout > 4*time.Second {
			cancel()
			ctx, cancel := context.WithTimeout(r.Context(), timeout)
			defer cancel()
			handler(w, r.WithContext(ctx), actor)
			return
		}
		handler(w, r.WithContext(ctx), actor)
	}
}

func (app *web) logout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(sessionCookie); err == nil {
		ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
		defer cancel()
		hash := sha256.Sum256([]byte(cookie.Value))
		if _, err := app.store.pool.Exec(ctx, `DELETE FROM auth_sessions WHERE token_hash = $1`, hash[:]); err != nil {
			app.databaseError(w, r, err)
			return
		}
	}
	app.writeSessionCookie(w, r, "", -1)
	seeOther(w, r, "/")
}

func insertSession(ctx context.Context, tx pgx.Tx, userID int64, token string, previous []byte, totpVersion int64, ip netip.Addr, agent string) error {
	hash := sha256.Sum256([]byte(token))
	if _, err := tx.Exec(ctx, `DELETE FROM auth_sessions WHERE expires_at <= now() OR token_hash = $1`, previous); err != nil {
		return err
	}
	agent = strings.ToValidUTF8(strings.ReplaceAll(agent, "\x00", ""), "")
	if len(agent) > 512 {
		agent = agent[:512]
		for !utf8.ValidString(agent) {
			agent = agent[:len(agent)-1]
		}
	}
	_, err := tx.Exec(ctx, `INSERT INTO auth_sessions (token_hash, user_id, expires_at, admin_totp_version, signed_in_at, signed_in_ip, user_agent)
		VALUES ($1, $2, $3, $4, statement_timestamp(), $5, $6)`, hash[:], userID, time.Now().Add(sessionAge), totpVersion, ip, agent)
	return err
}

const sessionFrom = `FROM auth_sessions s JOIN users u ON u.id = s.user_id JOIN admin_groups g ON g.id = u.admin_group_id
	LEFT JOIN admin_totp t ON t.user_id = u.id AND (t.member_enabled OR (g.backend AND $2))`

const sessionValid = `s.token_hash = $1 AND s.expires_at > now() AND u.account_closed_at IS NULL
	AND (u.suspended_until IS NULL OR u.suspended_until <= now()) AND (t.user_id IS NULL OR t.version = s.admin_totp_version)`

func (s store) session(ctx context.Context, r *http.Request) (sessionUser, error) {
	return s.sessionWithCounts(ctx, r, true)
}

func (s store) sessionWithCounts(ctx context.Context, r *http.Request, withCounts bool) (sessionUser, error) {
	cookie, err := r.Cookie(sessionCookie)
	if err != nil || cookie.Value == "" {
		return sessionUser{}, nil
	}
	hash := sha256.Sum256([]byte(cookie.Value))
	var actor sessionUser
	var override *trust.Rules
	err = s.pool.QueryRow(ctx, `
		SELECT u.id, u.username, u.display_name, u.is_admin, g.backend, g.patrol,
		CASE WHEN g.patrol = 'nodes' THEN ARRAY(SELECT node_id FROM admin_group_nodes WHERE group_id = g.id) END,
		$2 AND g.backend AND t.user_id IS NULL, CASE WHEN $3 THEN (
			SELECT count(*) FROM (
				SELECT 1 FROM (`+notificationItems+`) items WHERE items.unread AND `+siteNotificationAllowed+` LIMIT 100
			) unread
		) ELSE 0 END, CASE WHEN $3 THEN (SELECT count(*) FROM (SELECT 1 FROM private_conversation_members mem WHERE mem.user_id = u.id AND NOT mem.archived AND NOT mem.muted AND `+messages.UnreadCondition+` LIMIT 100) unread) ELSE 0 END,
		u.trust_level, ts.settings, COALESCE(u.silenced_until > now(), false), u.copper_balance, COALESCE(u.avatar_key, ''), s.admin_entry_version,
		COALESCE(ft.id, ''), COALESCE(ft.name, ''), COALESCE(ft.version, ''), COALESCE(ft.stylesheet_hash, ''),
		COALESCE(ft.bundle_hash, ''), COALESCE(s.theme_preview_local AND s.theme_preview_until > now() AND u.is_admin, false), u.member_preferences
		`+sessionFrom+`
		LEFT JOIN trust_settings ts ON ts.level = u.trust_level
		LEFT JOIN forum_themes ft ON (ft.id, ft.version) = (s.theme_preview_id, s.theme_preview_version)
		AND s.theme_preview_until > now() AND u.is_admin
		WHERE `+sessionValid+`
	`, hash[:], currentSite(r).Security.RequireTOTP, withCounts).Scan(&actor.ID, &actor.Username, &actor.Name, &actor.IsAdmin, &actor.Backend,
		&actor.Patrol, &actor.PatrolNodes, &actor.NeedsTOTP, &actor.UnreadNotifications, &actor.UnreadConversations, &actor.Trust, &override,
		&actor.Silenced, &actor.PointBalance, &actor.AvatarKey, &actor.AdminEntryVersion,
		&actor.ThemePreview.ID, &actor.ThemePreview.Name, &actor.ThemePreview.Version, &actor.ThemePreview.Hash,
		&actor.ThemePreview.BundleHash, &actor.ThemePreviewLocal, &actor.Preferences)
	if errors.Is(err, pgx.ErrNoRows) {
		return sessionUser{}, nil
	}
	if err != nil {
		return sessionUser{}, err
	}
	if actor.NeedsTOTP {
		if r.URL.Path != adminTOTPPath {
			return sessionUser{}, nil
		}
		return sessionUser{ID: actor.ID, Username: actor.Username, Name: actor.Name, AvatarKey: actor.AvatarKey, NeedsTOTP: true}, nil
	}
	if actor.Silenced && !actor.IsAdmin {
		actor.Backend = false
	}
	policy := trust.ForLevel(actor.Trust, override)
	actor.CanReport = !actor.Silenced && (actor.IsAdmin || policy.Report)
	actor.CanEditTopic = !actor.Silenced && (actor.IsAdmin || policy.EditTopic)
	actor.EditMinutes = timeRule(policy.EditMinutes, currentSite(r).Time.EditMinutes)
	return actor, nil
}

func (app *web) writeSessionCookie(w http.ResponseWriter, r *http.Request, token string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: token, Path: "/", MaxAge: maxAge,
		HttpOnly: true, Secure: app.secureSessionCookie(r), SameSite: http.SameSiteLaxMode,
	})
}

func (app *web) secureSessionCookie(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	host := r.Host
	if hostname, _, err := net.SplitHostPort(host); err == nil {
		host = hostname
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	if strings.EqualFold(host, "localhost") || ip.IsLoopback() {
		return false
	}
	addr, err := netip.ParseAddrPort(r.Host)
	return err != nil || addr != app.httpSessionAddr || app.isTrustedProxy(connectionIP(r))
}
