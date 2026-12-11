package web

import (
	"context"
	"net/http"
	"strconv"

	"github.com/jackc/pgx/v5"

	"nextbuf/internal/forum/topics"
	"nextbuf/internal/plugins/blackhouse"
)

type replyLiker struct {
	ID                        int64
	Name, Username, AvatarKey string
}

type replyLikesMenuData struct {
	Count int64
	URL   string
}

type replyLikesView struct {
	Members  []replyLiker
	Next     string
	Thread   string
	Position int
	Site     siteSettings
}

const replyLikesFragment = "text/vnd.nextbuf.reply-likes+html"
const replyLikerLimit = 24

func (app *web) replyLikes(w http.ResponseWriter, r *http.Request) {
	position, err := strconv.ParseInt(r.PathValue("position"), 10, 32)
	if err != nil || position < 1 {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	var after int64
	if raw := r.URL.Query().Get("after"); raw != "" {
		after, err = strconv.ParseInt(raw, 10, 64)
		if err != nil || after < 1 {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), requestTimeout(r))
	defer cancel()
	r = r.WithContext(ctx)
	actor, err := app.store.session(ctx, r)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	topicID, ok := app.routeTopic(w, r, actor)
	if !ok {
		return
	}
	rows, err := app.store.pool.Query(ctx, `
		SELECT COALESCE(liker.id, 0), COALESCE(liker.display_name, ''), COALESCE(liker.username, ''), COALESCE(liker.avatar_key, '')
		FROM posts p JOIN topics t ON t.id = p.topic_id JOIN nodes n ON n.id = t.node_id
		JOIN users u ON u.id = p.author_id
		LEFT JOIN LATERAL (
			SELECT u.id, u.display_name, u.username, u.avatar_key
			FROM reply_reactions reaction JOIN users u ON u.id = reaction.user_id
			WHERE reaction.post_id = p.id AND reaction.kind = 'like' AND reaction.user_id > $4
			AND u.account_closed_at IS NULL AND (u.public_likes OR u.id = $3)
			AND NOT EXISTS (SELECT 1 FROM user_blocks WHERE (user_id, blocked_id) IN (($3, u.id), (u.id, $3)))
			ORDER BY reaction.user_id LIMIT $5
		) liker ON true
		WHERE p.topic_id = $1 AND p.position = $2 AND NOT p.is_hidden AND p.deleted_at IS NULL AND NOT `+blackhouse.RestrictedContent+` AND `+topics.PublicFilter+`
		AND (p.position = 1 OR NOT EXISTS (SELECT 1 FROM user_blocks WHERE user_id = $3 AND blocked_id = p.author_id))
		ORDER BY liker.id`, topicID, position, actor.ID, after, replyLikerLimit+1)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	members, err := pgx.CollectRows(rows, pgx.RowToStructByPos[replyLiker])
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	if len(members) == 0 {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	site := currentSite(r)
	presentation := threadPresentation{Reading: r.URL.Query().Get("reading") == "1"}
	data := replyLikesView{Site: site, Position: int(position), Thread: presentation.Link(site.Links.ReplyLocation(topicID, int(position)))}
	if members[0].ID != 0 {
		data.Members = members[:min(len(members), replyLikerLimit)]
	}
	if len(members) > replyLikerLimit {
		data.Next = presentation.Link(r.URL.Path + "?after=" + strconv.FormatInt(data.Members[len(data.Members)-1].ID, 10))
	}
	w.Header().Add("Vary", "Accept")
	if r.Header.Get("Accept") == replyLikesFragment {
		w.Header().Set("Content-Type", replyLikesFragment+"; charset=utf-8")
		renderPage(w, r, http.StatusOK, "reply-likes-list", data)
		return
	}
	app.render(w, r, http.StatusOK, view{Kind: "reply-likes", Title: "点赞的人", User: actor, ReplyLikes: data})
}
