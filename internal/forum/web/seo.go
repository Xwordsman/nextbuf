package web

import (
	"context"
	"encoding/xml"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"nextbuf/internal/forum/topics"
)

const (
	adminSEOSettingsPath = adminPath + "/settings/seo"
	sitemapPath          = "/sitemap.xml"
	robotsPath           = "/robots.txt"
	defaultRobots        = "User-agent: *\nDisallow: /admin\nDisallow: /setup\nDisallow: /login\nDisallow: /register"
	sitemapNamespace     = "http://www.sitemaps.org/schemas/sitemap/0.9"
	sitemapPartSize      = 5_000
)

type seoSettings struct {
	Title, Keywords, Description, Separator string
	SitemapEnabled                          bool
	RobotsRules                             string
}

type seoSettingsForm struct {
	Values        seoSettings
	Errors        map[string]string
	Saved         bool
	DefaultRobots string
}

func (s store) saveSEOSettings(ctx context.Context, settings seoSettings) error {
	_, err := s.pool.Exec(ctx, `UPDATE site_settings SET seo_title = $1, seo_keywords = $2,
		seo_description = $3, seo_separator = $4, sitemap_enabled = $5, robots_rules = $6 WHERE singleton`,
		settings.Title, settings.Keywords, settings.Description, settings.Separator, settings.SitemapEnabled, settings.RobotsRules)
	return err
}

func (app *web) adminSEOSettings(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	data := view{Kind: "admin-seo-settings", Title: "SEO 设置", User: actor, AdminPage: true}
	data.SEOForm = seoSettingsForm{Values: currentSite(r).SEO, DefaultRobots: defaultRobots}
	if r.Method != http.MethodPost {
		data.SEOForm.Saved = r.URL.Query().Get("saved") == "1"
		app.render(w, r, http.StatusOK, data)
		return
	}
	if !parseFormWithLimit(w, r, 256<<10) {
		data.SEOForm.Errors = map[string]string{"form": "无法读取设置，请检查表单大小后重试。"}
		app.render(w, r, http.StatusBadRequest, data)
		return
	}
	settings, issues := readSEOSettings(r.PostForm)
	data.SEOForm.Values, data.SEOForm.Errors = settings, issues
	if len(issues) != 0 {
		app.render(w, r, http.StatusUnprocessableEntity, data)
		return
	}
	if err := app.store.saveSEOSettings(r.Context(), settings); err != nil {
		app.databaseError(w, r, err)
		return
	}
	seeOther(w, r, adminSEOSettingsPath+"?saved=1")
}

func readSEOSettings(form url.Values) (seoSettings, map[string]string) {
	issues := make(map[string]string)
	text := func(field string, limit int, multiline bool) string {
		value := normalizePostBody(form.Get(field))
		if !validPublishText(value, limit, multiline) {
			issues[field] = "请输入最多 " + strconv.Itoa(limit) + " 个字符的有效内容。"
		}
		return value
	}
	sitemap := form.Get("sitemap_enabled")
	settings := seoSettings{
		Title: text("seo_title", 120, false), Keywords: text("seo_keywords", 300, false),
		Description: text("seo_description", 320, true), Separator: text("seo_separator", 12, false),
		SitemapEnabled: sitemap == "on", RobotsRules: text("robots_rules", 10000, true),
	}
	if settings.Separator == "" {
		issues["seo_separator"] = "请输入标题连接符。"
	}
	if sitemap != "on" && sitemap != "off" {
		issues["sitemap_enabled"] = "请选择是否开启网站地图。"
	}
	return settings, issues
}

func (data *view) applySEO(path string) {
	seo := data.Site.SEO
	if path == "/" && data.Search == "" && data.Tag == "" {
		data.PageTitle = seo.Title
		if data.PageTitle == "" {
			data.PageTitle = data.SiteName
		}
		data.MetaKeywords = seo.Keywords
		data.MetaDescription = strings.Join(strings.Fields(seo.Description), " ")
		return
	}
	data.PageTitle = data.Title + " " + seo.Separator + " " + data.SiteName
	if data.Kind == "thread" {
		data.MetaDescription = topicSnippet(strings.Join(strings.Fields(data.Topic.Preview), " "))
	} else if data.Kind == "nodes" || data.IsCommunityPage() || data.ActiveNode != "" && data.Search == "" {
		data.MetaDescription = topicSnippet(strings.Join(strings.Fields(data.Description), " "))
	}
}

func (app *web) robots(w http.ResponseWriter, r *http.Request) {
	site := currentSite(r)
	rules := site.SEO.RobotsRules
	if rules == "" {
		rules = defaultRobots
	}
	if origin := site.publicOrigin(r); site.SEO.SitemapEnabled && origin != "" {
		rules = appendSitemapRule(rules, origin+sitemapPath)
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.WriteString(w, rules+"\n")
}

func appendSitemapRule(rules, location string) string {
	for line := range strings.Lines(rules) {
		line, _, _ = strings.Cut(line, "#")
		key, value, _ := strings.Cut(line, ":")
		if strings.EqualFold(strings.TrimSpace(key), "Sitemap") && strings.TrimSpace(value) == location {
			return rules
		}
	}
	return rules + "\n\nSitemap: " + location
}

type sitemapLocation struct {
	URL string `xml:"loc"`
}

type sitemapIndex struct {
	XMLName   xml.Name          `xml:"sitemapindex"`
	Namespace string            `xml:"xmlns,attr"`
	Maps      []sitemapLocation `xml:"sitemap"`
}

type sitemapURLs struct {
	XMLName   xml.Name          `xml:"urlset"`
	Namespace string            `xml:"xmlns,attr"`
	URLs      []sitemapLocation `xml:"url"`
}

func (app *web) sitemap(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	site := currentSite(r)
	if !site.SEO.SitemapEnabled {
		http.NotFound(w, r)
		return
	}
	origin := site.publicOrigin(r)
	if origin == "" {
		http.Error(w, "无法确定网站域名", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	var document any
	if page := r.URL.Query().Get("page"); page == "" {
		parts, err := app.store.sitemapParts(ctx)
		if err != nil {
			app.databaseError(w, r, err)
			return
		}
		index := sitemapIndex{Namespace: sitemapNamespace}
		for _, part := range parts {
			index.Maps = append(index.Maps, sitemapLocation{URL: origin + sitemapPath + "?page=" + strconv.FormatInt(part, 10)})
		}
		document = index
	} else {
		part, err := strconv.ParseInt(page, 10, 64)
		if err != nil || part < 1 || part > math.MaxInt64/sitemapPartSize+1 {
			http.NotFound(w, r)
			return
		}
		paths, err := app.store.sitemapPaths(ctx, part, site.Links)
		if err != nil {
			app.databaseError(w, r, err)
			return
		}
		if len(paths) == 0 {
			http.NotFound(w, r)
			return
		}
		urls := sitemapURLs{Namespace: sitemapNamespace}
		for _, path := range paths {
			urls.URLs = append(urls.URLs, sitemapLocation{URL: origin + path})
		}
		document = urls
	}
	body, err := xml.MarshalIndent(document, "", "  ")
	if err != nil {
		http.Error(w, "无法生成网站地图", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = io.WriteString(w, xml.Header)
	_, _ = w.Write(body)
	_, _ = io.WriteString(w, "\n")
}

func (s store) sitemapParts(ctx context.Context) ([]int64, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT 1::bigint AS part
		UNION SELECT (n.id - 1) / $1 + 1 FROM nodes n WHERE n.is_public
		UNION SELECT (t.id - 1) / $1 + 1 FROM topics t JOIN nodes n ON n.id = t.node_id WHERE `+topics.PublicFilter+`
		ORDER BY part`, int64(sitemapPartSize))
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}

func (s store) sitemapPaths(ctx context.Context, part int64, links linkSettings) ([]string, error) {
	start := (part - 1) * sitemapPartSize
	end := start + min(int64(sitemapPartSize), math.MaxInt64-start)
	rows, err := s.pool.Query(ctx, `
		SELECT n.id, n.slug FROM nodes n WHERE n.is_public AND n.id > $1 AND n.id <= $2
		UNION ALL
		SELECT t.id, '' FROM topics t JOIN nodes n ON n.id = t.node_id WHERE `+topics.PublicFilter+` AND t.id > $1 AND t.id <= $2
		ORDER BY 2 DESC, 1`, start, end)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var paths []string
	if part == 1 {
		paths = append(paths, "/", links.NodeIndexPath())
	}
	for rows.Next() {
		var id int64
		var slug string
		if err := rows.Scan(&id, &slug); err != nil {
			return nil, err
		}
		if slug != "" {
			paths = append(paths, links.NodePath(slug))
		} else {
			paths = append(paths, links.TopicPath(id))
		}
	}
	return paths, rows.Err()
}
