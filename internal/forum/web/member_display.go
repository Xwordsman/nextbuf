package web

import (
	"log/slog"
	"net/http"

	"github.com/jackc/pgx/v5"

	"nextbuf/internal/forum/trust"
	"nextbuf/internal/plugins/verify"
)

type publicAuthor struct {
	ID                        int64
	Username, Signature, Role string
	Level                     int
	ShowLevel                 bool
	BlackhouseEligible        bool
	AIAgent                   bool
	TrustNumber, TrustName    string
	Verification              verify.Badge
}

func (app *web) populateMemberDisplay(r *http.Request, data *view) {
	isThread := data.Kind == "thread"
	authors, members := map[string]bool{}, map[string]bool{}
	addAuthor := func(username string) {
		authors[username] = true
		members[username] = true
	}
	for _, topic := range data.Topics {
		addAuthor(topic.Username)
		for _, member := range topic.Participants {
			members[member.Username] = true
		}
	}
	for _, post := range data.Posts {
		addAuthor(post.Username)
	}
	if isThread {
		addAuthor(data.Topic.Username)
	}
	for _, member := range data.Profile.Connections {
		members[member.Username] = true
	}
	members[data.Profile.Username], members[data.User.Username] = true, true
	delete(authors, "")
	delete(members, "")
	data.PublicUsernames = make([]string, 0, len(members))
	for username := range members {
		data.PublicUsernames = append(data.PublicUsernames, username)
	}
	settings := data.Site.Verification
	if settings.ShowAvatar() {
		authors = members
	}
	if len(authors) == 0 {
		return
	}
	usernames := make([]string, 0, len(authors))
	for username := range authors {
		usernames = append(usernames, username)
	}
	ctx := r.Context()
	var signatureAuthor string
	if isThread && len(data.Posts) > 0 && data.Posts[0].Position == 1 {
		signatureAuthor = data.Posts[0].Username
	}
	rows, err := app.store.pool.Query(ctx, `
		SELECT u.id, u.username, CASE WHEN u.username = $2 THEN u.profile_signature ELSE '' END,
		       CASE WHEN NOT $3::boolean THEN '' WHEN u.is_admin THEN '管理员'
		            WHEN g.patrol = 'all' THEN '超级版主' WHEN g.patrol = 'nodes' THEN '版主' ELSE '' END,
		       u.trust_level, u.show_profile_level AND NOT u.is_bot,
		       NOT u.is_admin AND NOT u.is_bot AND u.account_closed_at IS NULL,
		       COALESCE(ts.settings->>'Name', ''),
		       COALESCE(v.kind, ''), COALESCE(v.title, ''), COALESCE(v.organization, ''), a.user_id IS NOT NULL
		FROM users u LEFT JOIN admin_groups g ON g.id = u.admin_group_id AND $3
		LEFT JOIN trust_settings ts ON ts.level = u.trust_level AND u.show_profile_level AND NOT u.is_bot
		LEFT JOIN user_verifications v ON $4 AND v.user_id = u.id AND v.status = 'approved'
		LEFT JOIN ai_agent_accounts a ON a.user_id = u.id
		WHERE u.username = ANY($1)
	`, usernames, signatureAuthor, isThread, settings.Enabled)
	if err != nil {
		slog.WarnContext(ctx, "load public author details", "error", err)
		return
	}
	profiles, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (publicAuthor, error) {
		var author publicAuthor
		err := row.Scan(&author.ID, &author.Username, &author.Signature, &author.Role, &author.Level, &author.ShowLevel, &author.BlackhouseEligible, &author.TrustName,
			&author.Verification.Kind, &author.Verification.Title, &author.Verification.Organization, &author.AIAgent)
		return author, err
	})
	if err != nil {
		slog.WarnContext(ctx, "read public author details", "error", err)
		return
	}
	data.PublicAuthors = make(map[string]publicAuthor, len(profiles))
	defaults := trust.DefaultRules()
	for _, profile := range profiles {
		profile.Verification = settings.Badge(profile.Verification)
		if profile.ShowLevel {
			profile.TrustNumber = data.Site.TrustLabel(profile.Level)
			if profile.TrustName == "" {
				profile.TrustName = defaults[profile.Level].Name
			}
		}
		data.PublicAuthors[profile.Username] = profile
	}
}
