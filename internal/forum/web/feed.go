package web

import (
	"context"
	"errors"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"nextbuf/internal/forum/pagination"
	"nextbuf/internal/forum/topics"
	"nextbuf/internal/plugins/postenhance"
)

const (
	feedLiveCountType = "application/vnd.nextbuf.feed-live+json"
	feedLiveHTMLType  = "text/vnd.nextbuf.feed-results+html"
)

type feedTab struct {
	Order, Label string
	Enhancement  bool
}

var feedTabs = []feedTab{
	{Label: "最新回复"},
	{Order: "newest", Label: "最新帖子"},
	{Order: "hot", Label: "热门"},
	{Order: "featured", Label: "精华"},
	{Order: postenhance.Bounty, Label: "悬赏", Enhancement: true},
	{Order: postenhance.Poll, Label: "投票", Enhancement: true},
	{Order: postenhance.Lottery, Label: "抽奖", Enhancement: true},
	{Order: postenhance.Redpacket, Label: "红包", Enhancement: true},
}

func (tab feedTab) segment() string {
	if tab.Order == "newest" {
		return "new"
	}
	return tab.Order
}

func findFeedTab(order string) feedTab {
	for _, tab := range feedTabs {
		if tab.Order == order {
			return tab
		}
	}
	return feedTab{}
}

func (app *web) registerFeedRoutes(mux *http.ServeMux) {
	for _, path := range []string{"/latest", "/latest/page/{page}"} {
		for _, method := range []string{"GET ", "POST "} {
			mux.HandleFunc(method+path, func(w http.ResponseWriter, r *http.Request) { app.list(w, r, "") })
		}
	}
	for _, tab := range feedTabs {
		list := func(w http.ResponseWriter, r *http.Request) {
			app.list(w, r, tab.Order)
		}
		path := feedPath("/", tab.Order)
		pagePattern := strings.TrimSuffix(path, "/") + "/page/{page}"
		if path == "/" {
			path = "/{$}"
		}
		patterns := []string{path, pagePattern}
		if tab.Enhancement {
			// The list handler redirects these addresses to the root-level routes.
			patterns = append(patterns, "/topics"+path, "/topics"+pagePattern)
		}
		for _, pattern := range patterns {
			mux.HandleFunc("GET "+pattern, list)
			mux.HandleFunc("POST "+pattern, list)
		}
	}
}

func (app *web) resolveFeedNode(ctx context.Context, slug string) (string, error) {
	var canonical string
	err := app.store.pool.QueryRow(ctx, `SELECT n.slug FROM node_slugs a JOIN nodes n ON n.id = a.node_id
		WHERE a.slug = $1 AND n.is_public`, slug).Scan(&canonical)
	return canonical, err
}

func (app *web) list(w http.ResponseWriter, r *http.Request, order string) {
	if r.Method == http.MethodGet && r.URL.Path == "/" {
		if id, ok := phpTopicID(r.URL.RawQuery); ok {
			redirectLinkAddress(w, r, currentSite(r).Links.TopicPath(id))
			return
		}
	}
	params := r.URL.Query()
	search := strings.TrimSpace(params.Get("q"))
	tag := r.PathValue("tag")
	if tag == "" {
		tag = strings.TrimSpace(params.Get("tag"))
	}
	if !validFeedFilter(search) || !validFeedFilter(tag) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	site := currentSite(r)
	pageSize := int64(topics.PageSize)
	if search != "" {
		if !app.validateSearch(w, r, search, site.Search) {
			return
		}
		pageSize = site.Search.PageSize
	}
	page := int64(1)
	if value := r.PathValue("page"); value != "" {
		number, err := strconv.ParseUint(value, 10, 63)
		if err != nil || number == 0 || number > uint64(math.MaxInt64/pageSize)+1 {
			app.problem(w, r, http.StatusNotFound)
			return
		}
		page = int64(number)
	}
	query, err := pagination.ReadRequest(params)
	if err != nil {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	path := "/"
	slug := r.PathValue("slug")
	if slug != "" {
		if !slugPattern.MatchString(slug) {
			app.problem(w, r, http.StatusNotFound)
			return
		}
		path = site.Links.NodePath(slug)
	}
	tab := findFeedTab(order)
	if order == "" && params.Has("sort") {
		if legacy := findFeedTab(params.Get("sort")); legacy.Order != "" && !legacy.Enhancement {
			tab, order = legacy, legacy.Order
		}
	}
	if tab.Enhancement && !site.PostEnhanceEnabled {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	cursor, err := decodeTopicCursor(query.Cursor, order)
	if err != nil {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	accept := r.Header.Get("Accept")
	checkLive := r.Method == http.MethodGet && accept == feedLiveCountType
	refreshLive := r.Method == http.MethodGet && accept == feedLiveHTMLType
	fragment := accept == feedFragmentType
	actor, err := app.store.sessionWithCounts(ctx, r, !checkLive && !refreshLive && !fragment)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	if order == "" && tag == "" && r.PathValue("page") == "" && (r.URL.Path == "/" || slug != "" && r.URL.EscapedPath() == path) {
		var hit bool
		r, hit = app.cachedPublicPage(w, r.WithContext(ctx), actor, 0)
		if hit {
			return
		}
		ctx = r.Context()
	}
	homeOrder := actor.Preferences.Home
	if r.Method != http.MethodPost && r.URL.Path == "/" && r.URL.RawQuery == "" {
		switch homeOrder {
		case "newest", "hot", "featured":
			seeOther(w, r, feedPath("/", homeOrder))
			return
		}
	}
	searchChecked := search != "" && (r.Method != http.MethodPost || cursor != nil)
	if searchChecked {
		if !app.allowSearch(w, r, search, actor, site.Search.CooldownSeconds) {
			return
		}
	}
	feed := topics.FeedFilter{Node: slug, Search: search, Tag: tag, Order: order, ReaderID: actor.ID}
	if tab.Enhancement {
		feed.Order = ""
		feed.EnhancementKind = order
	}
	feed.Home = slug == "" && search == "" && tag == ""
	if search != "" {
		feed.Scope = site.Search.Scope
	}
	var liveScope string
	if page == 1 && cursor == nil && search == "" && (order == "" || order == "newest") && r.Method == http.MethodGet {
		switch {
		case feed.Home:
			liveScope = "home"
		case slug != "":
			liveScope = "node:" + slug
		default:
			liveScope = "tag:" + tag
		}
	}
	if checkLive {
		if liveScope == "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if slug != "" {
			canonicalSlug, err := app.resolveFeedNode(ctx, slug)
			if err != nil {
				app.contentError(w, r, err)
				return
			}
			feed.Node = canonicalSlug
		}
		snapshot := r.Header.Get("X-NextBuf-Snapshot")
		if snapshot == "" || len(snapshot) > 65536 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		count, err := topics.NewFeedCount(ctx, app.store.pool, feed, snapshot)
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "22P02" {
			w.WriteHeader(http.StatusBadRequest)
		} else if err != nil {
			app.databaseError(w, r, err)
		} else {
			writeLiveJSON(w, map[string]int{"count": count})
		}
		return
	}
	var nodes []topics.Node
	var activeNode *topics.Node
	if !fragment && !refreshLive {
		nodes, err = topics.Nodes(ctx, app.store.pool)
		if err != nil {
			app.databaseError(w, r, err)
			return
		}
		if slug != "" {
			for i := range nodes {
				if nodes[i].Slug == slug {
					activeNode = &nodes[i]
					break
				}
			}
			if activeNode == nil {
				slug, err = app.resolveFeedNode(ctx, slug)
				if err != nil {
					if errors.Is(err, pgx.ErrNoRows) {
						app.problem(w, r, http.StatusNotFound)
					} else {
						app.databaseError(w, r, err)
					}
					return
				}
				path = site.Links.NodePath(slug)
				feed.Node = slug
				if liveScope != "" {
					liveScope = "node:" + slug
				}
			}
		}
	} else if refreshLive && slug != "" {
		slug, err = app.resolveFeedNode(ctx, slug)
		if err != nil {
			app.contentError(w, r, err)
			return
		}
		path, feed.Node = site.Links.NodePath(slug), slug
	}
	if cursor != nil {
		page, err = topics.PageFromCursor(ctx, app.store.pool, feed, cursor, query.Before, pageSize)
		if err != nil {
			app.databaseError(w, r, err)
			return
		}
	}
	latestPath := path
	if path == "/" && (strings.HasPrefix(r.URL.Path, "/latest") || search == "" && tag == "" && findFeedTab(homeOrder).Order != "") {
		latestPath = "/latest"
	}
	if path == "/" && tag == "" && order == "" && strings.HasPrefix(r.URL.Path, "/latest") {
		path = "/latest"
	}
	destination := site.Links.feedPagePath(path, tag, order, page)
	addressChanged := destination != r.URL.EscapedPath() || params.Has("tag")
	if (slug != "" || params.Has("tag") || tag != "") && r.Method != http.MethodPost && cursor == nil && !params.Has("view") && !params.Has("sort") && addressChanged {
		rawQuery := r.URL.RawQuery
		if params.Has("tag") {
			params.Del("tag")
			rawQuery = params.Encode()
		}
		redirectLinkAddress(w, r, linkAddress(destination, rawQuery))
		return
	}
	if r.Method == http.MethodPost || cursor != nil || params.Has("view") || params.Has("sort") || addressChanged {
		selected := params.Get("view")
		if r.Method == http.MethodPost {
			if !parseForm(w, r) {
				app.problem(w, r, http.StatusBadRequest)
				return
			}
			selected = r.PostForm.Get("layout")
			if selected != "list" && selected != "cards" {
				app.problem(w, r, http.StatusBadRequest)
				return
			}
		}
		if selected == "list" || selected == "cards" {
			if actor.ID == 0 || r.Method != http.MethodPost {
				writePreference(w, r, layoutCookie, selected, false)
			} else if err := app.store.saveMemberPreference(ctx, actor.ID, "layout", selected); err != nil {
				app.contentError(w, r, err)
				return
			}
			if r.Method == http.MethodPost && r.Header.Get("Accept") == "application/json" {
				w.Header().Set("Cache-Control", "no-store")
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		params.Del("view")
		params.Del("sort")
		params.Del("before")
		params.Del("after")
		params.Del("tag")
		seeOther(w, r, linkAddress(destination, params.Encode()))
		return
	}
	data := view{
		Kind:           "list",
		Title:          "最新主题",
		User:           actor,
		Nodes:          nodes,
		ActiveNode:     slug,
		CurrentNode:    activeNode,
		Search:         search,
		Tag:            tag,
		Order:          order,
		FeedTabs:       feedTabs,
		Cards:          actor.feedLayout(r) == "cards",
		LatestFeedPath: latestPath,
		LiveFeedScope:  liveScope,
	}
	if tab.Enhancement {
		data.EnhancementLabel = tab.Label
	}
	if activeNode != nil {
		data.Title, data.Description = activeNode.Name, activeNode.Description
	} else if tag != "" {
		data.Title = "#" + tag
	}
	if search != "" {
		data.Title = "搜索结果"
		data.Description = "关键词「" + search + "」"
	}
	data.FeedPath = path
	if path == "/latest" {
		data.FeedPath = "/"
	}
	var items []topics.Topic
	if liveScope != "" && !fragment {
		items, data.LiveFeedSnapshot, err = topics.LiveFeed(ctx, app.store.pool, feed, pageSize)
	} else {
		items, err = topics.List(ctx, app.store.pool, feed, pageSize, (page-1)*pageSize)
	}
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	if len(items) == 0 && page > 1 {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	if page > 1 {
		data.Links.Previous = site.Links.feedPageURL(path, search, tag, order, page-1)
	}
	if int64(len(items)) > pageSize {
		data.Links.Next = site.Links.feedPageURL(path, search, tag, order, page+1)
		items = items[:pageSize]
	}
	data.Topics = items
	data.Site = site
	if search == "" && tag == "" && !tab.Enhancement {
		if activeNode != nil {
			app.adsFeed(r, &data, "node-feed", (page-1)*pageSize)
		} else if feed.Home {
			app.adsFeed(r, &data, "home-feed", (page-1)*pageSize)
		}
	}
	data.ScrollFeed = actor.feedMode(site) == "scroll"
	if feed.Home && page == 1 && !tab.Enhancement && !fragment && !refreshLive {
		data.Announcements, err = topics.HomeAnnouncements(ctx, app.store.pool, actor.ID)
		if err != nil {
			app.databaseError(w, r, err)
			return
		}
	}
	if activeNode != nil && search == "" && !fragment && !refreshLive {
		data.CurrentNodeMembership, err = app.store.nodeMembership(ctx, activeNode.Slug, actor.ID, site.Time.Zone)
		if err != nil {
			app.contentError(w, r, err)
			return
		}
		data.CurrentNodeMembership.Login = authURL("/login", site.Links.NodePath(activeNode.Slug))
		data.Report.Node = true
	}
	topicIDs := make([]int64, 0, len(items)+len(data.Announcements))
	for _, topic := range items {
		topicIDs = append(topicIDs, topic.ID)
	}
	for _, topic := range data.Announcements {
		topicIDs = append(topicIDs, topic.ID)
	}
	data.FeedReading, err = topics.FeedReading(ctx, app.store.pool, actor.ID, topicIDs)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	if site.PostEnhanceEnabled {
		data.EnhancementCards, err = postenhance.FeedCards(ctx, app.store.pool, topicIDs, site.Points.Name)
		if err != nil {
			app.databaseError(w, r, err)
			return
		}
	}
	if shopEnabled(site) && page == 1 && order == "" && search == "" && tag == "" && !fragment && !refreshLive {
		app.loadShopPromotions(r, &data)
	}
	w.Header().Add("Vary", "Accept")
	if fragment || refreshLive {
		w.Header().Set("Cache-Control", "private, no-cache")
		app.themePresentation(r, &data, true)
		if shopEnabled(site) {
			if err := app.shopPresentation(r, &data); err != nil {
				app.databaseError(w, r, err)
				return
			}
		}
		app.populateMemberDisplay(r, &data)
		app.populateOnlineUsers(r, &data)
		app.adsPartners(r, &data)

		if fragment {
			renderPage(w, r, http.StatusOK, "feed-chunk", data)
			return
		}
	}
	if !data.ScrollFeed && (data.Links.Previous != "" || data.Links.Next != "") {
		count, err := topics.Count(ctx, app.store.pool, feed)
		if err != nil {
			app.databaseError(w, r, err)
			return
		}
		last := max(page, (count+pageSize-1)/pageSize)
		if data.Links.Next != "" {
			last = max(last, page+1)
		}
		data.FeedPages = pagination.Numbered(page, last, func(number int64) string {
			return site.Links.feedPageURL(path, search, tag, order, number)
		})
	}
	if refreshLive {
		w.Header().Set("Content-Type", feedLiveHTMLType+"; charset=utf-8")
		renderPage(w, r, http.StatusOK, "feed-results", data)
		return
	}
	data.Stats, err = app.feedStats(ctx, site.Time.Zone)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	data.Popular, err = topics.Popular(ctx, app.store.pool, feed.Home, actor.ID)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	if r.Method == http.MethodGet && !app.isThemePreview(r, data.User, site) {
		app.recordTrustVisit(ctx, data.User.ID, 0)
	}
	app.render(w, r, http.StatusOK, data)
}

func validFeedFilter(value string) bool {
	return len(value) <= utf8.UTFMax*maxSearchLength && utf8.ValidString(value) && utf8.RuneCountInString(value) <= maxSearchLength && !strings.ContainsRune(value, 0)
}

func feedPath(path, order string) string {
	tab := findFeedTab(order)
	if tab.Order == "" {
		return path
	}
	base, suffixed := strings.CutSuffix(path, htmlLinkSuffix)
	suffix := ""
	if suffixed {
		suffix = htmlLinkSuffix
	}
	return strings.TrimSuffix(base, "/") + "/" + tab.segment() + suffix
}

func (links linkSettings) FeedURL(path, search, tag, order string) string {
	return links.feedPageURL(path, search, tag, order, 1)
}

func (links linkSettings) feedPagePath(path, tag, order string, page int64) string {
	if tag != "" {
		tagPath := links.TagPath(tag)
		if path == "/" || path == "/latest" {
			path = tagPath
		} else {
			path = strings.TrimSuffix(path, links.Suffix) + tagPath
		}
	}
	path = feedPath(path, order)
	if page > 1 {
		base, suffixed := strings.CutSuffix(path, htmlLinkSuffix)
		path = strings.TrimSuffix(base, "/") + "/page/" + strconv.FormatInt(page, 10)
		if suffixed {
			path += htmlLinkSuffix
		}
	}
	return path
}

func (links linkSettings) feedPageURL(path, search, tag, order string, page int64) string {
	path = links.feedPagePath(path, tag, order, page)
	if search == "" {
		return path
	}
	return linkAddress(path, "q="+url.QueryEscape(search))
}
