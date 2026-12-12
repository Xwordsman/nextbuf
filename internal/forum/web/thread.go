package web

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"nextbuf/internal/forum/pagination"
	"nextbuf/internal/forum/topics"
	"nextbuf/internal/forum/trust"
	"nextbuf/internal/plugins/aiagents"
	"nextbuf/internal/plugins/blackhouse"
)

const threadPostsFragment = "text/vnd.nextbuf.thread-posts+html"
const threadLiveCountType = "application/vnd.nextbuf.thread-live+json"

func (app *web) thread(w http.ResponseWriter, r *http.Request) {
	query, err := pagination.ReadRequest(r.URL.Query())
	if err != nil {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	loc, err := readThreadLocation(r.URL.Query(), query)
	if err != nil {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), requestTimeout(r))
	defer cancel()
	accept := r.Header.Get("Accept")
	countLive := r.Method == http.MethodGet && accept == threadLiveCountType
	fragment := r.Method == http.MethodGet && accept == threadPostsFragment
	visibility := r.Method == http.MethodGet && accept == threadVisibilityFragment
	actor, err := app.store.sessionWithCounts(ctx, r, !countLive && !fragment && !visibility)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	topicID, ok := app.routeTopic(w, r.WithContext(ctx), actor)
	if !ok {
		return
	}
	if path := currentSite(r).Links.TopicPath(topicID); path != r.URL.EscapedPath() && countLive {
		redirectLink(w, r, path)
		return
	}
	if countLive {
		if query.Before || loc.Cursor < 1 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		presentation := replyPresentation(r)
		count, first, err := topics.NewReplies(ctx, app.store.pool, topicID, loc.Cursor, actor.topicReader(), presentation.ReplyView.AuthorOnly)
		if err != nil {
			app.databaseError(w, r, err)
			return
		}
		writeLiveJSON(w, struct {
			Count int    `json:"count"`
			First string `json:"first,omitempty"`
		}{count, firstReplyLocation(r, topicID, first, true)})
		return
	}
	if currentSite(r).Links.TopicPath(topicID) == r.URL.EscapedPath() {
		var hit bool
		r, hit = app.cachedPublicPage(w, r.WithContext(ctx), actor, topicID)
		if hit {
			return
		}
		ctx = r.Context()
	}
	topic, err := topics.Find(ctx, app.store.pool, topicID, actor.topicReader())
	if errors.Is(err, pgx.ErrNoRows) {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	if path := currentSite(r).Links.TopicPath(topicID); path != r.URL.EscapedPath() {
		redirectLink(w, r, path)
		return
	}
	if floor := r.URL.Query().Get("legacy-floor"); r.Method == http.MethodGet && floor != "" {
		app.redirectPHPFloor(w, r.WithContext(ctx), topicID, floor, actor, actor.CanPatrol(topic.NodeID))
		return
	}
	w.Header().Add("Vary", "Accept")
	if loc.Marker != nil {
		presentation := loc.view(r, actor)
		entry, err := topics.ThreadTimeline(ctx, app.store.pool, topicID, actor.topicReader(), presentation.ReplyView, presentation.ReplyLayout == "nested", loc.Marker)
		if err != nil {
			app.contentError(w, r, err)
			return
		}
		seeOther(w, r, presentation.ReplyURL(currentSite(r).Links, topicID, entry.Position, false))
		return
	}
	if fragment {
		app.renderThreadPosts(w, r.WithContext(ctx), topic, query, loc, actor)
		return
	}
	if visibility {
		app.renderThreadVisibility(w, r.WithContext(ctx), topic, loc, actor)
		return
	}
	status := http.StatusOK
	var form replyForm
	if value := r.URL.Query().Get("reply-to"); value != "" && actor.CanReplyTo(topic) {
		target, err := strconv.ParseInt(value, 10, 32)
		if err != nil || target < 2 {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
		form.Target = int(target)
		if loc.Post == 0 {
			loc.Post = form.Target
		}
	}
	if r.Method == http.MethodPost {
		async := accept == "application/json"
		form, status = app.submitReply(w, r.WithContext(ctx), topic, actor, form, async)
		if async {
			if status != http.StatusCreated && status != http.StatusAccepted {
				writeReplyOutcome(w, status, replyOutcome{Errors: form.Errors, Submission: form.Submission, Retarget: form.Retarget})
			}
			return
		}
		if status == http.StatusSeeOther || status == http.StatusNotFound || status == http.StatusAccepted {
			return
		}
		if status == http.StatusConflict {
			topic.Locked = true
		}
	} else if actor.ID != 0 && actor.CanReplyTo(topic) {
		form.Submission = newReplySubmission()
		form.Markdown = currentSite(r).Markdown.Enabled
	}
	app.renderThread(w, r.WithContext(ctx), status, topic, query, loc, actor, form)
}

func (app *web) renderThread(w http.ResponseWriter, r *http.Request, status int, topic topics.Topic, query pagination.Request, loc threadLocation, actor sessionUser, form replyForm) {
	ctx := r.Context()
	site := currentSite(r)
	nodes, err := topics.Nodes(ctx, app.store.pool)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	node := topics.Node{Slug: topic.NodeSlug, Name: topic.NodeName}
	for _, candidate := range nodes {
		if candidate.Slug == node.Slug {
			node = candidate
			break
		}
	}
	selection := loc.view(r, actor)
	page, err := app.readThreadPage(r, topic, query, loc, actor, selection, false, true)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	presentation, err := app.store.threadPresentation(ctx, r, topic.ID, actor.ID, !topic.Hidden && !topic.Deleted, query)
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	posts, links := page.Posts, page.Links
	presentation.ReplyLayout, presentation.LegacyFlat = selection.ReplyLayout, selection.LegacyFlat
	if loc.FloorPage {
		params := presentation.viewQuery(threadCursorQuery(query))
		params.Set("floor-page", "1")
		presentation.ActionQuery = "?" + params.Encode()
	} else if selection.LegacyFlat {
		presentation.ActionQuery = "?" + presentation.viewQuery(threadCursorQuery(query)).Encode()
	}
	layoutAnchor := loc.Post
	if layoutAnchor == 0 && loc.Cursor > 0 && len(posts) > 0 {
		layoutAnchor = posts[0].Position
	}
	if layoutAnchor > 1 {
		params := presentation.viewQuery(nil)
		params.Set("post", strconv.Itoa(layoutAnchor))
		presentation.ReplyLayoutQuery = "?" + params.Encode()
	} else {
		presentation.ReplyLayoutQuery = presentation.ActionQuery
	}
	quotes, err := app.readThreadQuotes(r, topic, posts, actor)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	enhancement, err := app.postEnhanceDetail(r, topic, actor)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	nested := presentation.ReplyLayout == "nested"
	if site.AIAgents.CanReplyAs(actor.ID) && actor.CanReplyTo(topic) {
		form.Agents, err = aiagents.ReplyChoices(ctx, app.store.pool, topic.NodeID)
		if err != nil {
			app.databaseError(w, r, err)
			return
		}
	}
	if form.Target > 0 && actor.CanReplyTo(topic) {
		err := app.store.pool.QueryRow(ctx, `SELECT u.display_name, CASE WHEN $4 AND p.floor_root_position IS NOT NULL THEN 0 ELSE p.position END
			FROM posts p JOIN users u ON u.id = p.author_id WHERE `+replyTargetFilter+` AND NOT `+blackhouse.RestrictedContent,
			topic.ID, form.Target, actor.ID, nested).Scan(&form.TargetName, &form.TargetFloor)
		if errors.Is(err, pgx.ErrNoRows) {
			form.Target = 0
			if form.Errors == nil {
				form.Errors = make(map[string]string)
			}
			form.Errors["form"] = "要回复的楼层已无法访问。"
		} else if err != nil {
			app.databaseError(w, r, err)
			return
		}
	}
	var end topics.Timeline
	liveBaseline := 0
	if len(posts) > 0 {
		end, err = topics.ThreadTimeline(ctx, app.store.pool, topic.ID, actor.topicReader(), presentation.ReplyView, false, nil)
		if status == http.StatusOK && !topic.Hidden && !topic.Deleted {
			liveBaseline = end.Position
		}
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			slog.WarnContext(ctx, "load thread timeline", "topic", topic.ID, "error", err)
		}
		if nested {
			end, err = topics.ThreadTimeline(ctx, app.store.pool, topic.ID, actor.topicReader(), presentation.ReplyView, true, nil)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				slog.WarnContext(ctx, "load nested thread timeline", "topic", topic.ID, "error", err)
			}
		}
	}
	if r.Method == http.MethodGet && status == http.StatusOK && !topic.Hidden && !topic.Deleted && len(posts) > 0 && !app.isThemePreview(r, actor, site) {
		if query.Cursor == "" && loc.Post == 0 {
			views, err := topics.RecordView(ctx, app.store.pool, topic.ID)
			if err == nil {
				topic.ViewCount = views
			} else if !errors.Is(err, pgx.ErrNoRows) {
				slog.WarnContext(ctx, "record topic view", "topic", topic.ID, "error", err)
			}
		}
		if actor.ID != 0 && actor.Trust < 2 {
			promoted, err := trust.ReviewBasic(ctx, app.store.pool, actor.ID)
			if err != nil {
				slog.WarnContext(ctx, "review basic trust level", "error", err)
			} else if promoted {
				if updated, err := app.store.session(ctx, r); err == nil {
					actor = updated
				}
			}
		}
		app.recordTrustVisit(ctx, actor.ID, topic.ID)
	}
	var related []relatedTopicGroup
	if !topic.Hidden && !topic.Deleted {
		related = app.relatedTopics(ctx, topic, actor, site)
	}
	var nodeSummary *topics.NodeSummary
	if !presentation.Reading {
		summary, err := topics.SummarizeNode(ctx, app.store.pool, topic.NodeID, site.Time.Zone)
		if err != nil {
			slog.WarnContext(ctx, "load thread node summary", "node", topic.NodeID, "error", err)
		} else {
			nodeSummary = &summary
		}
	}
	management, err := app.loadThreadManagement(r, topic, actor)
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	data := view{
		Kind: "thread", Site: site, Title: topic.Title, Nodes: nodes, ActiveNode: topic.NodeSlug, CurrentNode: &node,
		Topic: topic, Posts: posts, ReplyQuotes: quotes, Thread: presentation, TimelineEnd: end, Links: links, User: actor, ReplyForm: form, Enhancement: enhancement,
		ThreadNode: nodeSummary, RelatedTopics: related, ThreadManagement: management,
		ThreadFloorMore:    page.More,
		ScrollReplies:      actor.feedMode(site) == "scroll",
		LiveThreadBaseline: liveBaseline,
	}
	if err := app.loadThreadTipTotals(r, &data, true); err != nil {
		app.databaseError(w, r, err)
		return
	}
	if err := app.loadThreadVisibility(r, &data); err != nil {
		app.databaseError(w, r, err)
		return
	}
	if err := app.loadThreadAppendices(ctx, &data); err != nil {
		app.databaseError(w, r, err)
		return
	}
	app.loadThreadMentions(r, &data)
	app.render(w, r, status, data)
}

func firstReplyLocation(r *http.Request, topicID int64, first int, includeAuthor bool) string {
	if first == 0 {
		return ""
	}
	presentation := replyPresentation(r)
	presentation.ReplyView.AuthorOnly = presentation.ReplyView.AuthorOnly && includeAuthor
	return presentation.ReplyURL(currentSite(r).Links, topicID, first, false)
}

func (app *web) readThreadPage(r *http.Request, topic topics.Topic, query pagination.Request, loc threadLocation, actor sessionUser, presentation threadPresentation, live, fullPage bool) (topics.FloorPage, error) {
	position := loc.Cursor
	view := presentation.ReplyView
	if live {
		// Live requests always read new posts after the last known position.
		view.Descending = false
	}
	ctx := r.Context()
	path := presentation.ViewPath(currentSite(r).Links.TopicPath(topic.ID))
	nested := presentation.ReplyLayout == "nested" && !live
	if loc.Post > 1 && !live {
		anchor := loc.Post
		if nested {
			root, err := topics.ThreadReplyRoot(ctx, app.store.pool, topic.ID, loc.Post)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return topics.FloorPage{}, err
			}
			if root != 0 {
				anchor = root
			}
		}
		if view.Descending {
			position = anchor + 1
		} else {
			position = anchor - 1
		}
		query = pagination.Request{Cursor: strconv.Itoa(position)}
	}
	if nested {
		floorPath := presentation.ViewURL(currentSite(r).Links.TopicPath(topic.ID), "", url.Values{"floor-page": {"1"}})
		page, err := topics.ReadFloorPage(ctx, app.store.pool, topic, actor.topicReader(), view, query, floorPath, position, loc.Post, loc.Branch, loc.ChildAfter)
		if err != nil {
			return page, err
		}
		if fullPage && view.Descending && (position == 0 || query.Before && page.Links.Previous == "" && len(page.Posts) > 0) {
			opening, err := topics.ReadThreadOpeningPost(ctx, app.store.pool, topic.ID, actor.topicReader())
			page.Posts = append(opening, page.Posts...)
			return page, err
		}
		return page, nil
	}
	if !live {
		path = presentation.ViewURL(currentSite(r).Links.TopicPath(topic.ID), "", url.Values{"view": {"flat"}})
	}
	items, err := topics.ReadThreadPosts(ctx, app.store.pool, topic.ID, position, query.Before, actor.topicReader(), live, view)
	if err != nil {
		return topics.FloorPage{}, err
	}
	posts, links := pagination.Slice(items, topics.PostPageSize, query, path, func(p topics.Post) string {
		return strconv.Itoa(p.Position)
	})
	if fullPage && view.Descending && (position == 0 || query.Before && links.Previous == "" && len(posts) > 0) {
		opening, err := topics.ReadThreadOpeningPost(ctx, app.store.pool, topic.ID, actor.topicReader())
		if err != nil {
			return topics.FloorPage{}, err
		}
		posts = append(opening, posts...)
	}
	return topics.FloorPage{Posts: posts, Links: links}, nil
}

func (app *web) renderThreadPosts(w http.ResponseWriter, r *http.Request, topic topics.Topic, query pagination.Request, loc threadLocation, actor sessionUser) {
	live := loc.Cursor > 0 && !query.Before && r.URL.Query().Get("live") == "1"
	presentation := loc.view(r, actor)
	positions, refresh := r.URL.Query()["refresh-post"]
	var page topics.FloorPage
	var branchMore string
	var management threadManagementView
	var err error
	if refresh {
		if !actor.canManageBlackhouse(currentSite(r)) {
			app.problem(w, r, http.StatusForbidden)
			return
		}
		if len(positions) == 0 || len(positions) > 100 {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
		floors := make([]int, 0, len(positions))
		for _, value := range positions {
			position, parseErr := strconv.ParseInt(value, 10, 32)
			if parseErr != nil || position < 1 {
				app.problem(w, r, http.StatusBadRequest)
				return
			}
			floors = append(floors, int(position))
		}
		page.Posts, err = topics.ReadThreadPostsAtPositions(r.Context(), app.store.pool, topic.ID, actor.topicReader(), floors)
		if err == nil && len(page.Posts) > 0 && page.Posts[0].Position == 1 {
			management, err = app.loadThreadManagement(r, topic, actor)
		}
	} else if loc.Branch > 1 && presentation.ReplyLayout == "nested" && !live {
		var next int
		page.Posts, next, err = topics.ReadFloorReplies(r.Context(), app.store.pool, topic.ID, actor.topicReader(), presentation.ReplyView, loc.Branch, loc.ChildAfter)
		branchMore = presentation.moreRepliesURL(currentSite(r).Links.TopicPath(topic.ID), loc.Branch, next)
	} else {
		page, err = app.readThreadPage(r, topic, query, loc, actor, presentation, live, false)
	}
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	posts, links := page.Posts, page.Links
	quotes, err := app.readThreadQuotes(r, topic, posts, actor)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	enhancement, err := app.postEnhanceDetail(r, topic, actor)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	if presentation.ReplyView.AuthorOnly && live {
		presentation.AuthorReplies, err = topics.CountAuthorReplies(r.Context(), app.store.pool, topic.ID)
		if err != nil {
			app.databaseError(w, r, err)
			return
		}
	}
	data := view{
		Kind: "thread", Site: currentSite(r), Topic: topic, User: actor, Posts: posts, ReplyQuotes: quotes, Links: links, Enhancement: enhancement,
		Thread: presentation, ThreadFragment: true, ThreadPostsRefresh: refresh, ThreadManagement: management,
		ThreadFloorMore: page.More, ThreadBranchMore: branchMore,
		ThreadReplyCountIncluded: presentation.ReplyView.AuthorOnly && live,
	}
	if err := app.loadThreadTipTotals(r, &data, refresh); err != nil {
		app.databaseError(w, r, err)
		return
	}
	if err := app.loadThreadVisibility(r, &data); err != nil {
		app.databaseError(w, r, err)
		return
	}
	app.loadThreadMentions(r, &data)
	app.themePresentation(r, &data, !topic.Hidden && !topic.Deleted)
	if shopEnabled(data.Site) {
		if err := app.shopPresentation(r, &data); err != nil {
			slog.ErrorContext(r.Context(), "render shop appearance", "error", err)
		}
	}
	app.populateMemberDisplay(r, &data)
	app.populateOnlineUsers(r, &data)
	app.adsPartners(r, &data)
	if refresh {
		app.adsThreadPost(r, &data)
		w.Header().Set("Cache-Control", "no-store")
	}
	w.Header().Set("Content-Type", threadPostsFragment+"; charset=utf-8")
	renderPage(w, r, http.StatusOK, "thread-posts-chunk", data)
}

// routeTopic returns the numeric ID or redirects a saved slug URL, including old forms.
func (app *web) routeTopic(w http.ResponseWriter, r *http.Request, actor sessionUser) (int64, bool) {
	ref := r.PathValue("topic")
	if id, err := strconv.ParseUint(ref, 10, 63); err == nil && id > 0 {
		return int64(id), true
	}
	if !slugPattern.MatchString(ref) {
		app.problem(w, r, http.StatusNotFound)
		return 0, false
	}
	id, err := topics.LegacyID(r.Context(), app.store.pool, ref, actor.topicReader())
	if err != nil {
		app.contentError(w, r, err)
		return 0, false
	}
	path := currentSite(r).Links.TopicPath(id)
	if r.Pattern != "" {
		_, suffix, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, topicRoutePrefix), "/")
		path = topicActionPath(id) + "/" + suffix
	}
	redirectLink(w, r, path)
	return 0, false
}
