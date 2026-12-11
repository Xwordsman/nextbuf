package web

import (
	"context"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"nextbuf/internal/forum/follows"
	"nextbuf/internal/forum/messages"
	"nextbuf/internal/forum/topics"
	"nextbuf/internal/forum/trust"
	"nextbuf/internal/plugins/blackhouse"
	"nextbuf/internal/plugins/postenhance"
	"nextbuf/internal/plugins/verify"
)

type profileIdentity struct {
	ID                                                 int64
	Name, Avatar, Title, Style, TrustNumber, TrustName string
	Website, Company, Position, Location, Bio          string
	Level                                              int
	Bot, Admin, Closed, ShowLevel, HasCover            bool
	AIAgent                                            bool
	AllowFollowers, IndexProfile, PublicLikes          bool
	RegisteredAt                                       *time.Time
	Verification                                       verify.Badge
	Restriction                                        blackhouse.Restriction
	RestrictionEnds                                    *time.Time
}

func (s store) profileIdentity(ctx context.Context, site siteSettings, username string, showVerification bool) (profileIdentity, error) {
	var profile profileIdentity
	var override *trust.Rules
	err := s.pool.QueryRow(ctx, `SELECT u.id, u.display_name, u.trust_level, ts.settings, COALESCE(u.avatar_key, ''),
		CASE WHEN u.show_profile_title THEN COALESCE(bt.name, u.profile_title) ELSE '' END,
		COALESCE(bt.title_style, ''), u.is_bot, u.is_admin, u.account_closed_at IS NOT NULL, u.registered_at,
		u.profile_website, u.profile_company, u.profile_position, u.profile_location, u.profile_bio, u.show_profile_level,
		u.profile_cover IS NOT NULL AND u.account_closed_at IS NULL,
		u.allow_followers AND u.account_closed_at IS NULL, u.index_profile AND u.account_closed_at IS NULL AND NOT u.is_bot, u.public_likes AND u.account_closed_at IS NULL,
		COALESCE(v.kind, ''), COALESCE(v.title, ''), COALESCE(v.organization, ''),
		`+blackhouse.ContentRestriction+`, `+blackhouse.ContentRestrictionEnd+`, a.user_id IS NOT NULL FROM users u
		LEFT JOIN trust_settings ts ON ts.level = u.trust_level
		LEFT JOIN active_badge_titles bt ON bt.user_id = u.id AND u.show_profile_title
		LEFT JOIN public_user_verifications v ON v.user_id = u.id AND $2
		LEFT JOIN ai_agent_accounts a ON a.user_id = u.id
		WHERE u.username = $1`, username, showVerification).Scan(&profile.ID, &profile.Name, &profile.Level, &override, &profile.Avatar,
		&profile.Title, &profile.Style, &profile.Bot, &profile.Admin, &profile.Closed, &profile.RegisteredAt,
		&profile.Website, &profile.Company, &profile.Position, &profile.Location, &profile.Bio, &profile.ShowLevel, &profile.HasCover,
		&profile.AllowFollowers, &profile.IndexProfile, &profile.PublicLikes,
		&profile.Verification.Kind, &profile.Verification.Title, &profile.Verification.Organization, &profile.Restriction, &profile.RestrictionEnds, &profile.AIAgent)
	if err == nil {
		profile.TrustNumber = site.TrustLabel(profile.Level)
		profile.TrustName = trust.ForLevel(profile.Level, override).Name
	}
	return profile, err
}

func (p profileIdentity) BlackhouseEligible(viewerID int64) bool {
	return p.ID != 0 && p.ID != viewerID && !p.Admin && !p.Bot && !p.Closed
}

func (p profileIdentity) RestrictionNotice(clock timeSettings) profileRestrictionNotice {
	notice := profileRestrictionNotice{Kind: p.Restriction, Ends: p.RestrictionEnds}
	if p.RestrictionEnds != nil && !p.RestrictionEnds.Equal(blackhouse.PermanentDeadline()) {
		notice.Deadline = clock.Absolute(*p.RestrictionEnds)
	}
	return notice
}

type profileRestrictionNotice struct {
	Kind     blackhouse.Restriction
	Ends     *time.Time
	Deadline string
}

type profileTab struct {
	Section, Label, URL string
	Active              bool
}

var profileTabs = []profileTab{
	{Label: "主题"},
	{Section: "replies", Label: "回复"},
	{Section: "following", Label: "关注"},
	{Section: "followers", Label: "粉丝"},
	{Section: "likes", Label: "赞过"},
}

type memberProfileView struct {
	profileIdentity
	Username, MessageURL, JoinedDate, Section string
	FollowURL, FollowLogin, CoverURL          string
	Follows                                   follows.Summary
	Connections                               []follows.Member
	Activity                                  profileActivity
	Tabs                                      []profileTab
	Replies                                   []topics.MemberReply
	Badges                                    []profileBadge
}

type profileActivity struct {
	Topics, Replies, TopicsRead, RepliesRead int64
	ReadingSeconds, VisitDays, LikesReceived int64
	LikesGiven                               int64
	ShowLikesGiven                           bool
}

func (a profileActivity) ReadingMinutes() int64 { return a.ReadingSeconds / 60 }

const publicProfilePost = topics.PublicFilter + ` AND NOT p.is_hidden AND p.deleted_at IS NULL AND p.destroyed_at IS NULL`

const profileTopicCount = `(SELECT count(*) FROM topics t JOIN nodes n ON n.id = t.node_id
	WHERE t.author_id = $1 AND ` + topics.PublicFilter + `)`

const profileReplyCount = `(SELECT count(*) FROM posts p JOIN topics t ON t.id = p.topic_id JOIN nodes n ON n.id = t.node_id
	WHERE p.author_id = $1 AND p.position > 1 AND ` + publicProfilePost + `)`

func (s store) profileActivity(ctx context.Context, userID int64, showLikesGiven bool) (profileActivity, error) {
	activity := profileActivity{ShowLikesGiven: showLikesGiven}
	err := s.pool.QueryRow(ctx, `SELECT `+profileTopicCount+`, `+profileReplyCount+`,
		(SELECT count(*) FROM trust_topic_visits v JOIN topics t ON t.id = v.topic_id JOIN nodes n ON n.id = t.node_id
		 WHERE v.user_id = $1 AND `+topics.PublicFilter+`),
		(SELECT count(*) FROM trust_post_reads v JOIN posts p ON p.id = v.post_id
		 JOIN topics t ON t.id = p.topic_id JOIN nodes n ON n.id = t.node_id
		 WHERE v.user_id = $1 AND p.position > 1 AND `+publicProfilePost+`),
		COALESCE(sum(reading_seconds), 0), count(*),
		(SELECT count(*) FROM posts p JOIN reply_reactions r ON r.post_id = p.id AND r.kind = 'like'
		 JOIN topics t ON t.id = p.topic_id JOIN nodes n ON n.id = t.node_id
		 WHERE p.author_id = $1 AND `+publicProfilePost+`),
		CASE WHEN $2::boolean THEN (SELECT count(*) FROM reply_reactions r JOIN posts p ON p.id = r.post_id
		 JOIN topics t ON t.id = p.topic_id JOIN nodes n ON n.id = t.node_id
		 WHERE r.user_id = $1 AND r.kind = 'like' AND `+publicProfilePost+`) ELSE 0 END
		FROM trust_visit_days WHERE user_id = $1`, userID, showLikesGiven).
		Scan(&activity.Topics, &activity.Replies, &activity.TopicsRead, &activity.RepliesRead,
			&activity.ReadingSeconds, &activity.VisitDays, &activity.LikesReceived, &activity.LikesGiven)
	return activity, err
}

func profileRoute(tail string) (section string, page int64, valid bool) {
	for _, tab := range profileTabs[1:] {
		if tail == tab.Section {
			return tab.Section, 1, true
		}
		if rest, ok := strings.CutPrefix(tail, tab.Section+"/"); ok {
			section, tail = tab.Section, rest
			break
		}
	}
	if tail == "" && section == "" {
		return "", 1, true
	}
	value, ok := strings.CutPrefix(tail, "page/")
	if !ok {
		return "", 0, false
	}
	number, err := strconv.ParseUint(value, 10, 63)
	return section, int64(number), err == nil && number > 0 && number <= uint64(math.MaxInt64/topics.PageSize)+1
}

func isProfileDestination(path string, links linkSettings) bool {
	kind, username, tail := links.match(path)
	if kind != "user" || !usernamePattern.MatchString(username) {
		return false
	}
	section, page, valid := profileRoute(tail)
	return valid && path == links.userActivityPath(username, section, page)
}

func (app *web) memberProfile(w http.ResponseWriter, r *http.Request, username, tail string) {
	section, page, valid := profileRoute(tail)
	if !valid {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	site := currentSite(r)
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	profile, err := app.store.profileIdentity(ctx, site, username, site.Verification.Enabled)
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	profile.Verification = site.Verification.Badge(profile.Verification)
	if path := site.Links.userActivityPath(username, section, page); path != r.URL.EscapedPath() {
		redirectLink(w, r, path)
		return
	}
	actor, err := app.store.session(ctx, r)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	if section == "likes" {
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Set("X-Robots-Tag", "noindex")
		if actor.ID != profile.ID && !profile.PublicLikes {
			app.problem(w, r, http.StatusNotFound)
			return
		}
	}
	data := view{Kind: "profile", Title: profile.Name, User: actor, Profile: memberProfileView{
		profileIdentity: profile, Username: username, Section: section,
		CoverURL: site.ProfileCoverURL(),
	}}
	if profile.HasCover {
		data.Profile.CoverURL = memberProfileCoverURL(profile.ID)
	}
	data.Profile.Follows, err = follows.ProfileSummary(ctx, app.store.pool, profile.ID, actor.ID)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	for _, tab := range profileTabs {
		if tab.Section == "likes" && actor.ID != profile.ID && !profile.PublicLikes {
			continue
		}
		tab.URL = site.Links.userActivityPath(username, tab.Section, 1)
		tab.Active = tab.Section == section
		data.Profile.Tabs = append(data.Profile.Tabs, tab)
	}
	if profile.RegisteredAt != nil {
		data.Profile.JoinedDate = site.Time.local(*profile.RegisteredAt).Format(time.DateOnly)
	}
	if actor.ID != profile.ID && !profile.Bot && site.Open {
		if actor.ID == 0 {
			data.Profile.MessageURL = authURL("/login", (messages.Peer{Username: username}).ComposePath())
			if profile.AllowFollowers {
				data.Profile.FollowLogin = authURL("/login", site.Links.userActivityPath(username, section, page))
			}
		} else if !data.Profile.Follows.Blocked {
			if data.Profile.Follows.ViewerFollows || profile.AllowFollowers && !actor.Silenced {
				data.Profile.FollowURL = followPath + username
			}
			peer, err := messages.FindPeer(ctx, app.store.pool, actor.ID, 0, username)
			if err != nil && err != pgx.ErrNoRows {
				app.databaseError(w, r, err)
				return
			}
			if err == nil && (peer.ConversationID != 0 || peer.CanSend) {
				data.Profile.MessageURL = peer.ComposePath()
			}
		}
	}
	if !app.loadProfileActivity(w, r.WithContext(ctx), site, page, &data) {
		return
	}
	data.Profile.Activity, err = app.store.profileActivity(ctx, profile.ID, actor.ID == profile.ID || profile.PublicLikes)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	data.Profile.Badges, err = app.store.profileBadges(ctx, profile.ID, nil)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	data.Nodes, err = topics.Nodes(ctx, app.store.pool)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	app.render(w, r, http.StatusOK, data)
}

func (app *web) loadPublicSidebars(ctx context.Context, data *view) error {
	var err error
	data.Nodes, err = topics.Nodes(ctx, app.store.pool)
	if err != nil {
		return err
	}
	data.Popular, err = topics.Popular(ctx, app.store.pool, false, data.User.ID)
	return err
}

func (app *web) loadProfileActivity(w http.ResponseWriter, r *http.Request, site siteSettings, page int64, data *view) bool {
	ctx := r.Context()
	profile := &data.Profile
	const size = topics.PageSize
	offset := (page - 1) * size
	var count int
	var err error
	switch profile.Section {
	case "":
		filter := topics.FeedFilter{AuthorID: profile.ID, Order: "newest"}
		data.Topics, err = topics.List(ctx, app.store.pool, filter, size, offset)
		count = len(data.Topics)
		data.Topics = data.Topics[:min(count, size)]
		if err == nil && count > 0 && site.PostEnhanceEnabled {
			ids := make([]int64, 0, len(data.Topics))
			for _, topic := range data.Topics {
				ids = append(ids, topic.ID)
			}
			data.EnhancementCards, err = postenhance.FeedCards(ctx, app.store.pool, ids, site.Points.Name)
		}
	case "replies":
		profile.Replies, err = topics.MemberReplies(ctx, app.store.pool, profile.ID, data.User.ID, size, offset)
		count = len(profile.Replies)
		profile.Replies = profile.Replies[:min(count, size)]
	case "likes":
		profile.Replies, err = topics.MemberLikes(ctx, app.store.pool, profile.ID, data.User.ID, size, offset)
		count = len(profile.Replies)
		profile.Replies = profile.Replies[:min(count, size)]
	case "following", "followers":
		profile.Connections, err = follows.List(ctx, app.store.pool, profile.ID, profile.Section == "followers", size, offset)
		count = len(profile.Connections)
		profile.Connections = profile.Connections[:min(count, size)]
	}
	if err != nil {
		app.databaseError(w, r, err)
		return false
	}
	if page > 1 {
		if count == 0 {
			app.problem(w, r, http.StatusNotFound)
			return false
		}
		data.Links.Previous = site.Links.userActivityPath(profile.Username, profile.Section, page-1)
	}
	if count > size {
		data.Links.Next = site.Links.userActivityPath(profile.Username, profile.Section, page+1)
	}
	return true
}
