package web

import (
	"html"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"nextbuf/internal/forum/pagination"
	"nextbuf/internal/forum/topics"
	"nextbuf/internal/plugins/markdown"
)

const replyLayoutCookie = "nextbuf_reply_layout"

func validReplyLayout(layout string) bool { return layout == "flat" || layout == "nested" }

func (actor sessionUser) replyLayout(r *http.Request) string {
	if layout := actor.Preferences.ReplyLayout; validReplyLayout(layout) {
		return layout
	}
	if actor.ID == 0 {
		if layout := preference(r, replyLayoutCookie); validReplyLayout(layout) {
			return layout
		}
	}
	if currentSite(r).DefaultReplyLayout == "flat" {
		return "flat"
	}
	return "nested"
}

func (app *web) setThreadReplyLayout(w http.ResponseWriter, r *http.Request) {
	if !parseForm(w, r) || !validReplyLayout(r.PostForm.Get("layout")) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	if _, err := pagination.ReadRequest(r.URL.Query()); err != nil {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	actor, err := app.store.session(ctx, r)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	topicID, ok := app.routeTopic(w, r, actor)
	if !ok {
		return
	}
	if _, err := topics.Find(ctx, app.store.pool, topicID, actor.topicReader()); err != nil {
		app.contentError(w, r, err)
		return
	}
	layout := r.PostForm.Get("layout")
	if actor.ID == 0 {
		writePreference(w, r, replyLayoutCookie, layout, true)
	} else if err := app.store.saveMemberPreference(ctx, actor.ID, "reply_layout", layout); err != nil {
		app.contentError(w, r, err)
		return
	}
	if r.Header.Get("Accept") == "application/json" {
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	presentation := replyPresentation(r)
	presentation.LegacyFlat = false
	path := currentSite(r).Links.TopicPath(topicID)
	if position, _ := strconv.ParseInt(r.URL.Query().Get("post"), 10, 32); position > 1 {
		seeOther(w, r, presentation.ReplyURL(currentSite(r).Links, topicID, int(position), false))
		return
	}
	seeOther(w, r, presentation.ViewURL(path, "thread-replies", nil))
}

type threadLocation struct {
	Cursor, Post, Branch, ChildAfter int
	FloorPage                        bool
	Marker                           *int
}

func readThreadLocation(params url.Values, query pagination.Request) (threadLocation, error) {
	loc := threadLocation{FloorPage: params.Get("floor-page") == "1"}
	for _, parameter := range []struct {
		name string
		into *int
	}{
		{"cursor", &loc.Cursor}, {"post", &loc.Post}, {"branch", &loc.Branch}, {"child-after", &loc.ChildAfter},
	} {
		value := params.Get(parameter.name)
		if parameter.name == "cursor" {
			value = query.Cursor
		}
		if value == "" {
			continue
		}
		number, err := strconv.ParseInt(value, 10, 64)
		if err != nil || number < 1 || number > 1<<31 {
			return threadLocation{}, pagination.ErrCursor
		}
		*parameter.into = int(number)
	}
	if value := params.Get("timeline"); value != "" {
		marker, err := strconv.ParseInt(value, 10, 32)
		if err != nil || marker < 0 {
			return threadLocation{}, pagination.ErrCursor
		}
		number := int(marker)
		loc.Marker = &number
	}
	return loc, nil
}

func (loc threadLocation) view(r *http.Request, actor sessionUser) threadPresentation {
	presentation := replyPresentation(r)
	presentation.ReplyLayout = actor.replyLayout(r)
	if r.URL.Query().Get("view") == "flat" || (loc.Cursor > 0 && !loc.FloorPage && loc.Post == 0 && r.URL.Query().Get("live") != "1") {
		presentation.ReplyLayout = "flat"
		presentation.LegacyFlat = true
	}
	return presentation
}

type threadReplyQuote struct {
	Username, Author, Excerpt string
	HiddenLottery             bool
}

func (app *web) readThreadQuotes(r *http.Request, topic topics.Topic, posts []topics.Post, actor sessionUser) (map[int]threadReplyQuote, error) {
	positions := make([]int, 0, len(posts))
	for _, post := range posts {
		if post.Target > 0 && post.Target < post.Position && post.Username != "" && !post.Destroyed &&
			(!post.Blocked || actor.CanPatrol(topic.NodeID)) {
			positions = append(positions, post.Target)
		}
	}
	if len(positions) == 0 {
		return nil, nil
	}
	targets, err := topics.ReadReplyQuotes(r.Context(), app.store.pool, topic.ID, actor.topicReader(), positions)
	if err != nil {
		return nil, err
	}
	quotes := make(map[int]threadReplyQuote, len(targets))
	hideLottery := replyPresentation(r).ReplyView.HideLottery
	for _, target := range targets {
		if hideLottery && target.LotteryReply {
			quotes[target.Position] = threadReplyQuote{HiddenLottery: true}
			continue
		}
		text := target.Body
		if target.Markdown {
			text = html.UnescapeString(stripHTMLTags(string(markdown.Render(text, true))))
		}
		excerpt := topicSnippet(strings.Join(strings.Fields(text), " "))
		if target.AuthorRestriction != "" {
			excerpt = target.AuthorRestriction.HidesContent()
		}
		quotes[target.Position] = threadReplyQuote{Username: target.Username, Author: target.Author, Excerpt: excerpt}
	}
	return quotes, nil
}

type threadPostEntry struct {
	topics.Post
	Page     *view
	Children []*threadPostEntry
}

func (entry threadPostEntry) MoreRepliesURL() string {
	return entry.Page.Thread.moreRepliesURL(entry.Page.Site.Links.TopicPath(entry.Page.Topic.ID), entry.Position, entry.Page.ThreadFloorMore[entry.Position])
}

func (entry threadPostEntry) QuoteURL() string {
	presentation := entry.Page.Thread
	presentation.ReplyView.AuthorOnly = false
	presentation.ReplyView.HideLottery = false
	return presentation.ReplyURL(entry.Page.Site.Links, entry.Page.Topic.ID, entry.Target, false)
}

func (data view) ThreadEntries() []*threadPostEntry {
	roots := make([]*threadPostEntry, 0, len(data.Posts))
	byPosition := make(map[int]*threadPostEntry, len(data.Posts))
	for _, post := range data.Posts {
		byPosition[post.Position] = &threadPostEntry{Post: post, Page: &data}
	}
	for _, post := range data.Posts {
		entry := byPosition[post.Position]
		if parent := byPosition[post.FloorRoot]; data.Thread.ReplyLayout == "nested" && parent != nil {
			parent.Children = append(parent.Children, entry)
		} else {
			roots = append(roots, entry)
		}
	}
	return roots
}
