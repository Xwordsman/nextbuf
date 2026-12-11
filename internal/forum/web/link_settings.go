package web

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
)

const adminLinkSettingsPath = adminPath + "/settings/links"
const htmlLinkSuffix = ".html"
const topicRoutePrefix = "/t/"

type linkSettings struct {
	Style       string            `json:"style"`
	Suffix      string            `json:"suffix"`
	TopicPrefix string            `json:"topic"`
	NodePrefix  string            `json:"node"`
	UserPrefix  string            `json:"user"`
	TagPrefix   string            `json:"tag"`
	NodeIndex   string            `json:"node_index"`
	Prefixes    map[string]string `json:"prefixes"`
}

type linkSettingsForm struct {
	Values linkSettings
	Errors map[string]string
	Saved  bool
}

var linkPrefixPattern = regexp.MustCompile(`^[a-z][a-z0-9]{0,23}$`)

// The first path segment of every fixed route belongs to the application.
var reservedLinkPrefixes = map[string]bool{
	"admin": true, "assets": true, "badges": true, "blackhouse": true, "bookmarks": true, "featured": true, "hot": true,
	"latest": true, "login": true, "logout": true, "new": true, "notifications": true, "page": true,
	"preferences": true, "register": true, "robots": true, "setup": true, "site": true,
	"sitemap": true, "topics": true, "oauth": true, "pay": true, "epay": true, "plugins": true, "nodes": true,
	"wealth": true, "uploads": true,
}

func (links linkSettings) resourcePath(prefix, ref string) string {
	separator := "/"
	if links.Style == "flat" {
		separator = "-"
	}
	return "/" + prefix + separator + ref + links.Suffix
}

func (links linkSettings) TopicPath(id int64) string {
	return links.resourcePath(links.TopicPrefix, strconv.FormatInt(id, 10))
}

func (links linkSettings) NodePath(slug string) string {
	return links.resourcePath(links.NodePrefix, slug)
}

func (links linkSettings) NodeIndexPath() string {
	return links.nodeDirectoryPagePath("", 1)
}

func (links linkSettings) NodeIndexFallback() string {
	if links.NodeIndex == "blackhouse" || isPluginRoutePrefix(links.NodeIndex) || isCommunityPagePath("/"+links.NodeIndex) {
		return nodeDirectoryPath
	}
	return ""
}

func (links linkSettings) NodeCategoryPath(slug string) string {
	return links.nodeDirectoryPagePath(slug, 1)
}

func (links linkSettings) nodeDirectoryPagePath(slug string, page int64) string {
	path := nodeDirectoryPath
	if links.NodeIndex != "" {
		path = "/" + links.NodeIndex
		if fallback := links.NodeIndexFallback(); links.Suffix == "" && fallback != "" {
			path = fallback
		}
	}
	if slug != "" {
		path += "/category/" + slug
	}
	if page > 1 {
		path += "/page/" + strconv.FormatInt(page, 10)
	}
	return path + links.Suffix
}

func (links linkSettings) TagPath(tag string) string {
	ref := url.PathEscape(tag)
	// Browsers normalize even percent-encoded dot segments.
	switch ref {
	case ".", "..":
		ref = "~" + ref
	case "~.", "~..":
		ref = "%7E" + ref[1:]
	default:
		if base, ok := strings.CutSuffix(ref, htmlLinkSuffix); ok {
			ref = base + "%2Ehtml"
		}
	}
	prefix := links.TagPrefix
	if prefix == "" {
		prefix = "tag"
	}
	return links.resourcePath(prefix, ref)
}

func (links linkSettings) UserPath(username string) string {
	return links.resourcePath(links.UserPrefix, username)
}

func (links linkSettings) userActivityPath(username, section string, page int64) string {
	path := strings.TrimSuffix(links.UserPath(username), links.Suffix)
	if section != "" {
		path += "/" + section
	}
	if page > 1 {
		path += "/page/" + strconv.FormatInt(page, 10)
	}
	return path + links.Suffix
}

func (links linkSettings) BadgeCatalogPath() string {
	if links.Prefixes["badges"] != "" {
		return badgeFallbackPath
	}
	return badgesPath
}

func (links linkSettings) BadgePath(id int64) string {
	return links.BadgeCatalogPath() + "/" + strconv.FormatInt(id, 10)
}

func topicActionPath(id int64) string {
	return topicRoutePrefix + strconv.FormatInt(id, 10)
}

func (app *web) adminLinkSettings(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	data := view{Kind: "admin-link-settings", Title: "链接设置", User: actor, AdminPage: true}
	data.LinkForm.Values = currentSite(r).Links
	if r.Method != http.MethodPost {
		data.LinkForm.Saved = r.URL.Query().Get("saved") == "1"
		app.render(w, r, http.StatusOK, data)
		return
	}
	if !parseForm(w, r) {
		data.LinkForm.Errors = map[string]string{"form": "无法读取设置，请重新提交。"}
		app.render(w, r, http.StatusBadRequest, data)
		return
	}
	settings := linkSettings{
		Style: r.PostForm.Get("link_style"), Suffix: r.PostForm.Get("link_suffix"),
		TopicPrefix: strings.TrimSpace(r.PostForm.Get("topic_prefix")),
		NodePrefix:  strings.TrimSpace(r.PostForm.Get("node_prefix")),
		UserPrefix:  strings.TrimSpace(r.PostForm.Get("user_prefix")),
		TagPrefix:   strings.TrimSpace(r.PostForm.Get("tag_prefix")),
		NodeIndex:   strings.TrimSpace(r.PostForm.Get("node_index_prefix")),
	}
	issues, err := app.store.saveLinkSettings(r.Context(), settings)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	if len(issues) > 0 {
		data.LinkForm = linkSettingsForm{Values: settings, Errors: issues}
		app.render(w, r, http.StatusUnprocessableEntity, data)
		return
	}
	seeOther(w, r, adminLinkSettingsPath+"?saved=1")
}

func (s store) saveLinkSettings(ctx context.Context, settings linkSettings) (map[string]string, error) {
	issues := make(map[string]string)
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var previous linkSettings
		if err := tx.QueryRow(ctx, `SELECT link_settings FROM site_settings WHERE singleton FOR UPDATE`).Scan(&previous); err != nil {
			return err
		}
		settings.Prefixes = previous.Prefixes
		settings.validate(issues)
		if len(issues) != 0 {
			return nil
		}
		settings.Prefixes[settings.TopicPrefix] = "topic"
		settings.Prefixes[settings.NodePrefix] = "node"
		settings.Prefixes[settings.UserPrefix] = "user"
		settings.Prefixes[settings.TagPrefix] = "tag"
		if "/"+settings.NodeIndex != nodeDirectoryPath {
			settings.Prefixes[settings.NodeIndex] = "node_index"
		}
		_, err := tx.Exec(ctx, `UPDATE site_settings SET link_settings = $1 WHERE singleton`, settings)
		return err
	})
	return issues, err
}

func (links linkSettings) validate(issues map[string]string) {
	if links.Style != "directory" && links.Style != "flat" {
		issues["link_style"] = "请选择一种链接结构。"
	}
	if links.Suffix != "" && links.Suffix != htmlLinkSuffix {
		issues["link_suffix"] = "请选择一个有效的链接后缀。"
	}
	fields := []struct{ resource, prefix string }{
		{"topic", links.TopicPrefix}, {"node", links.NodePrefix}, {"user", links.UserPrefix},
		{"tag", links.TagPrefix}, {"node_index", links.NodeIndex},
	}
	for _, field := range fields {
		key := field.resource + "_prefix"
		if field.resource == "node_index" && "/"+field.prefix == nodeDirectoryPath {
			// The built-in directory can already share /nodes with a historical resource.
			continue
		}
		switch owner := links.Prefixes[field.prefix]; {
		case !linkPrefixPattern.MatchString(field.prefix):
			issues[key] = "请输入 1 至 24 位小写字母或数字，并以字母开头。"
		case reservedLinkPrefixes[field.prefix] && !((field.prefix == "badges" || field.prefix == "nodes" || field.prefix == "blackhouse") && owner == field.resource),
			isPluginRoutePrefix(field.prefix) && owner != field.resource,
			isCommunityPagePath("/"+field.prefix) && owner != field.resource,
			findFeedTab(field.prefix).Enhancement && owner != field.resource:
			issues[key] = "该前缀由系统保留，请换一个。"
		case owner != "" && owner != field.resource:
			issues[key] = "该前缀已用于其他类型的链接，请换一个。"
		default:
			for _, other := range fields {
				if field.resource != other.resource && field.prefix == other.prefix {
					if other.resource == "node_index" && "/"+other.prefix == nodeDirectoryPath && links.Prefixes[field.prefix] == field.resource {
						continue
					}
					issues[key] = "各类链接前缀必须互不相同。"
				}
			}
		}
	}
}

// Splitting only at the first hyphen keeps slugs such as open-source intact.
func (links linkSettings) match(path string) (kind, ref, tail string) {
	path, ok := strings.CutPrefix(path, "/")
	if !ok {
		return "", "", ""
	}
	head, rest, slash := strings.Cut(strings.TrimSuffix(path, htmlLinkSuffix), "/")
	prefix, ref, flat := strings.Cut(head, "-")
	if flat {
		return links.Prefixes[prefix], ref, rest
	}
	if !slash {
		if links.Prefixes[prefix] == "node" {
			return "nodes", "", ""
		}
		return "", "", ""
	}
	ref, tail, _ = strings.Cut(rest, "/")
	return links.Prefixes[prefix], ref, tail
}

func (app *web) publicLinks(next *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Keep the standard mux's path cleaning and fixed action routes.
		path := r.URL.EscapedPath()
		if path == livePath || path == wealthPath || isCommunityPagePath(r.URL.Path) || strings.HasSuffix(path, "/") || strings.Contains(path, "//") || strings.Contains(path, "/./") || strings.Contains(path, "/../") {
			next.ServeHTTP(w, r)
			return
		}
		links := currentSite(r).Links
		prefix, _, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/")
		if isPluginRoutePrefix(prefix) || links.Prefixes[prefix] != "" && (prefix == "nodes" || prefix == "oauth" || prefix == "plugins" || prefix == "blackhouse" || findFeedTab(prefix).Enhancement) {
			// Older settings could use these prefixes before the official routes were added.
			if _, pattern := next.Handler(r); pattern != "GET /" && pattern != "" {
				next.ServeHTTP(w, r)
				return
			}
		}
		read := r.Method == http.MethodGet || r.Method == http.MethodHead
		base, tail, _ := strings.Cut(strings.TrimPrefix(strings.TrimSuffix(path, htmlLinkSuffix), "/"), "/")
		if read && ("/"+base == nodeDirectoryPath || links.Prefixes[base] == "node_index") {
			if category, page, ok := nodeDirectoryRoute(tail); ok {
				r.SetPathValue("category", category)
				r.SetPathValue("page", page)
				app.nodeDirectory(w, r)
				return
			}
		}
		kind, ref, tail := links.match(path)
		switch kind {
		case "topic":
			if (read || r.Method == http.MethodPost) && tail == "" && slugPattern.MatchString(ref) {
				r.SetPathValue("topic", ref)
				app.thread(w, r)
				return
			}
		case "node":
			if (read || r.Method == http.MethodPost) && slugPattern.MatchString(ref) {
				r.SetPathValue("slug", ref)
				if tagKind, tag, tagTail := links.match("/" + tail); tagKind == "tag" && tag != "" {
					if app.serveTagFeed(w, r, tag, tagTail) {
						return
					}
				}
				if order, page, ok := nodeFeedRoute(tail); ok {
					r.SetPathValue("page", page)
					app.list(w, r, order)
					return
				}
			}
		case "nodes":
			if read {
				redirectLink(w, r, links.NodeIndexPath())
				return
			}
		case "tag":
			if (read || r.Method == http.MethodPost) && ref != "" && app.serveTagFeed(w, r, ref, tail) {
				return
			}
		case "user":
			if read && memberUsernamePattern.MatchString(ref) {
				app.memberProfile(w, r, ref, tail)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (app *web) serveTagFeed(w http.ResponseWriter, r *http.Request, ref, tail string) bool {
	if ref == "~." || ref == "~.." {
		ref = ref[1:]
	}
	tag, err := url.PathUnescape(ref)
	order, page, ok := nodeFeedRoute(tail)
	if err != nil || !ok {
		return false
	}
	r.SetPathValue("tag", tag)
	r.SetPathValue("page", page)
	app.list(w, r, order)
	return true
}

func nodeFeedRoute(tail string) (order, page string, valid bool) {
	first, rest, _ := strings.Cut(tail, "/")
	for _, tab := range feedTabs {
		if first == tab.segment() {
			order, tail = tab.Order, rest
			break
		}
	}
	if tail == "" {
		return order, "", true
	}
	page, ok := strings.CutPrefix(tail, "page/")
	return order, page, ok && page != "" && !strings.Contains(page, "/")
}

func redirectLink(w http.ResponseWriter, r *http.Request, path string) {
	destination := url.URL{Path: path, RawQuery: r.URL.RawQuery}
	redirectLinkAddress(w, r, destination.RequestURI())
}

func linkAddress(escapedPath, rawQuery string) string {
	if rawQuery == "" {
		return escapedPath
	}
	return escapedPath + "?" + rawQuery
}

func redirectLinkAddress(w http.ResponseWriter, r *http.Request, destination string) {
	// The administrator can switch back to a previous link layout.
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, destination, http.StatusTemporaryRedirect)
}
