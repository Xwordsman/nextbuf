package web

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/jackc/pgx/v5"

	"nextbuf/internal/forum/trust"
	"nextbuf/internal/plugins/verify"
)

type latestMember struct {
	Username, Name, AvatarKey string
}

func (s store) latestMembers(ctx context.Context) ([]latestMember, error) {
	rows, err := s.pool.Query(ctx, `SELECT username, display_name, COALESCE(avatar_key, '')
		FROM users
		WHERE NOT is_bot AND account_closed_at IS NULL AND (suspended_until > now()) IS NOT TRUE
		ORDER BY registered_at DESC NULLS LAST, id DESC
		LIMIT 8`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[latestMember])
}

type sidebarMemberView struct {
	Signature, Title, Style, TrustNumber, TrustName, RepliesURL string
	Level                                                       int
	ShowLevel                                                   bool
	Topics, Replies, Bookmarks                                  int64
	Verification                                                verify.Badge
}

func (data view) showsSidebarAccount() bool {
	return data.ShowSidebars() && !data.AdminPage && !data.HideRightSidebar() && data.CurrentNodeMembership.ID == 0 &&
		data.Kind != "profile" && data.Kind != "bookmarks" && data.Kind != "point-history"
}

func (app *web) populateSidebarMember(r *http.Request, data *view) {
	if data.User.ID == 0 || !data.showsSidebarAccount() {
		return
	}
	member, err := app.store.sidebarMember(r.Context(), data.User, data.Site)
	if err != nil {
		slog.WarnContext(r.Context(), "load sidebar member", "error", err)
		return
	}
	data.SidebarMember = &member
}

func (s store) sidebarMember(ctx context.Context, user sessionUser, site siteSettings) (sidebarMemberView, error) {
	member := sidebarMemberView{Level: user.Trust, TrustNumber: site.TrustLabel(user.Trust), RepliesURL: site.Links.userActivityPath(user.Username, "replies", 1)}
	var override *trust.Rules
	err := s.pool.QueryRow(ctx, `SELECT u.profile_signature, u.show_profile_level AND NOT u.is_bot, ts.settings,
		CASE WHEN u.show_profile_title THEN COALESCE(bt.name, u.profile_title) ELSE '' END,
		COALESCE(bt.title_style, ''), COALESCE(v.kind, ''), COALESCE(v.title, ''), COALESCE(v.organization, ''),
		`+profileTopicCount+`, `+profileReplyCount+`,
		CASE WHEN $2 THEN 0 ELSE (SELECT count(*) `+replyBookmarkSource+`) END
		FROM users u LEFT JOIN trust_settings ts ON ts.level = u.trust_level
		LEFT JOIN active_badge_titles bt ON bt.user_id = u.id AND u.show_profile_title
		LEFT JOIN public_user_verifications v ON v.user_id = u.id AND $3
		WHERE u.id = $1`, user.ID, site.Points.Enabled, site.Verification.Enabled).Scan(
		&member.Signature, &member.ShowLevel, &override, &member.Title, &member.Style,
		&member.Verification.Kind, &member.Verification.Title, &member.Verification.Organization,
		&member.Topics, &member.Replies, &member.Bookmarks)
	member.TrustName = trust.ForLevel(member.Level, override).Name
	member.Verification = site.Verification.Badge(member.Verification)
	return member, err
}
