package web

import (
	"context"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"

	"nextbuf/internal/forum/pagination"
	"nextbuf/internal/forum/topics"
)

const nodeDirectoryPath = "/nodes"
const nodeDirectoryPageSize = 24

type nodeDirectoryView struct {
	Category   topics.NodeCategory
	Categories []topics.NodeCategory
	Items      []topics.DirectoryNode
	Query      string
	Newest     bool
	Official   bool
	Total      int64
	links      linkSettings
}

func (data nodeDirectoryView) CategoryURL(slug string) string {
	return data.pageURL(slug, 1)
}

func (data nodeDirectoryView) OrderURL(newest bool) string {
	data.Newest = newest
	return data.CategoryURL(data.Category.Slug)
}

func (data nodeDirectoryView) OfficialURL() string {
	data.Official = !data.Official
	return data.CategoryURL(data.Category.Slug)
}

func (data nodeDirectoryView) ClearSearchURL() string {
	data.Query = ""
	return data.CategoryURL(data.Category.Slug)
}

func (data nodeDirectoryView) pageURL(slug string, page int64) string {
	params := url.Values{}
	if data.Query != "" {
		params.Set("q", data.Query)
	}
	if data.Newest {
		params.Set("order", "new")
	}
	if data.Official {
		params.Set("official", "1")
	}
	return linkAddress(data.links.nodeDirectoryPagePath(slug, page), params.Encode())
}

func nodeDirectoryRoute(tail string) (category, page string, valid bool) {
	if rest, ok := strings.CutPrefix(tail, "category/"); ok {
		category, tail, _ = strings.Cut(rest, "/")
		if !slugPattern.MatchString(category) {
			return "", "", false
		}
	}
	if tail == "" {
		return category, "", true
	}
	page, ok := strings.CutPrefix(tail, "page/")
	return category, page, ok && page != "" && !strings.Contains(page, "/")
}

func (app *web) registerNodeDirectoryRoutes(mux *http.ServeMux) {
	for _, path := range []string{nodeDirectoryPath, nodeDirectoryPath + "/page/{page}",
		nodeDirectoryPath + "/category/{category}", nodeDirectoryPath + "/category/{category}/page/{page}"} {
		mux.HandleFunc("GET "+path, app.nodeDirectory)
	}
}

func (app *web) nodeDirectory(w http.ResponseWriter, r *http.Request) {
	params := r.URL.Query()
	data := nodeDirectoryView{Query: strings.TrimSpace(params.Get("q")), Newest: params.Get("order") == "new", Official: params.Get("official") == "1", links: currentSite(r).Links}
	if !validFeedFilter(data.Query) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	page := int64(1)
	if value := r.PathValue("page"); value != "" {
		page = parseAdminNodeID(value)
		if page < 1 || page > math.MaxInt64/nodeDirectoryPageSize+1 {
			app.problem(w, r, http.StatusNotFound)
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	categories, err := topics.NodeCategories(ctx, app.store.pool)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	data.Categories = categories
	slug := r.PathValue("category")
	if slug != "" {
		for _, category := range categories {
			if category.Slug == slug {
				data.Category = category
				break
			}
		}
		if data.Category.ID == 0 {
			app.problem(w, r, http.StatusNotFound)
			return
		}
	}
	canonical := data.links.nodeDirectoryPagePath(slug, page)
	if canonical != r.URL.EscapedPath() {
		redirectLink(w, r, canonical)
		return
	}
	actor, err := app.store.session(ctx, r)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	data.Items, err = topics.DirectoryNodes(ctx, app.store.pool, data.Category.ID, actor.ID, data.Query, data.Official, data.Newest,
		nodeDirectoryPageSize, (page-1)*nodeDirectoryPageSize)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	if len(data.Items) > 0 {
		data.Total = data.Items[0].Total
	} else if page > 1 {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	nodes, err := topics.Nodes(ctx, app.store.pool)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	popular, err := topics.Popular(ctx, app.store.pool, false, actor.ID)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	title := "节点广场"
	if data.Category.ID != 0 {
		title = data.Category.Name + " · " + title
	}
	pageURL := func(number int64) string { return data.pageURL(slug, number) }
	last := (data.Total-1)/nodeDirectoryPageSize + 1
	result := view{Kind: "nodes", Title: title, Description: data.Category.Description, User: actor, NodeDirectory: data, Nodes: nodes, Popular: popular,
		FeedPages: pagination.Numbered(page, last, pageURL)}
	if page > 1 {
		result.Links.Previous = pageURL(page - 1)
	}
	if page < last {
		result.Links.Next = pageURL(page + 1)
	}
	app.render(w, r, http.StatusOK, result)
}
