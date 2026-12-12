package web

import (
	"context"
	"html/template"
	"net/http"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"nextbuf/internal/forum/mail"
	"nextbuf/internal/forum/topics"
	"nextbuf/internal/plugins/markdown"
)

const (
	adminCommunityPagesPath  = adminPath + "/settings/community-pages"
	legacyCommunityPrefix    = "/site"
	communitySummaryMaxChars = 200
	communityBodyMaxChars    = 20000
)

const (
	aboutDocument = iota
	guidelinesDocument
	faqDocument
	termsDocument
	privacyDocument
	communityDocumentCount
)

type communityDocument struct {
	Key, Path, Title, Description, Icon string
}

var communityDocuments = [communityDocumentCount]communityDocument{
	aboutDocument:      {"about", "/about", "关于", "", "ti-info-circle"},
	guidelinesDocument: {"guidelines", "/guidelines", "社区准则", "发帖、回帖和交流时共同遵守的约定。", "ti-book"},
	faqDocument:        {"faq", "/faq", "常见问题", "从查找讨论到发布内容，了解怎样使用社区。", "ti-message-circle"},
	termsDocument:      {"terms", "/terms", "服务条款", "使用社区服务、管理账号和发布内容的条款。", "ti-file-text"},
	privacyDocument:    {"privacy", "/privacy", "隐私政策", "了解站点使用哪些资料，以及可以调整哪些隐私设置。", "ti-eye-off"},
}

func isCommunityPagePath(path string) bool {
	if path == communityAccessPath || path == legacyCommunityAccessPath {
		return true
	}
	for _, page := range communityDocuments {
		if page.Path == path {
			return true
		}
	}
	return false
}

func (settings siteSettings) AboutPath() string {
	return communityDocuments[aboutDocument].Path
}

func (settings siteSettings) CommunityLinks() []communityDocument {
	links := make([]communityDocument, 0, len(communityDocuments))
	for index, page := range communityDocuments {
		if index == aboutDocument || settings.CommunityPublished[index] {
			links = append(links, page)
		}
	}
	return links
}

type communityPagesForm struct {
	Summary, ContactEmail string
	Bodies                [communityDocumentCount]string
	Errors                map[string]string
	Saved                 bool
}

type communityDocumentField struct {
	communityDocument
	Body, Error string
}

func (form communityPagesForm) Documents() []communityDocumentField {
	fields := make([]communityDocumentField, 0, len(communityDocuments))
	for index, page := range communityDocuments {
		fields = append(fields, communityDocumentField{page, form.Bodies[index], form.Errors[page.Key]})
	}
	return fields
}

type communityStaffMember struct {
	Username, Name, AvatarKey string
}

type communityAboutView struct {
	ContactEmail       string
	Admins, Moderators []communityStaffMember
	WeeklyTopics       int64
	Activity           topics.CommunityActivity
}

type communityStaffGroup struct {
	Title   string
	Members []communityStaffMember
}

func (about communityAboutView) StaffGroups() [2]communityStaffGroup {
	return [2]communityStaffGroup{{"管理员", about.Admins}, {"版主", about.Moderators}}
}

type communityHeading struct {
	ID, Title string
	Sublevel  bool
}

func communityDocumentBody(source string) (template.HTML, []communityHeading) {
	body := markdown.Render(source, true)
	fragment, err := html.ParseFragment(strings.NewReader(string(body)), &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div})
	if err != nil {
		return body, nil
	}
	var headings []communityHeading
	for _, node := range fragment {
		if node.DataAtom != atom.H1 && node.DataAtom != atom.H2 && node.DataAtom != atom.H3 {
			continue
		}
		var label strings.Builder
		for text := range node.Descendants() {
			if text.Type == html.TextNode {
				label.WriteString(text.Data)
			}
		}
		if node.DataAtom == atom.H1 {
			node.Data, node.DataAtom = "h2", atom.H2
		}
		if title := strings.Join(strings.Fields(label.String()), " "); title != "" {
			id := "section-" + strconv.Itoa(len(headings)+1)
			node.Attr = append(node.Attr, html.Attribute{Key: "id", Val: id})
			headings = append(headings, communityHeading{id, title, node.DataAtom == atom.H3})
		}
	}
	if len(headings) == 0 {
		return body, nil
	}
	var output strings.Builder
	for _, node := range fragment {
		if err := html.Render(&output, node); err != nil {
			return body, nil
		}
	}
	return template.HTML(output.String()), headings
}

func (app *web) registerCommunityPages(mux *http.ServeMux) {
	mux.HandleFunc("GET "+communityAccessPath, app.communityAccess)
	mux.HandleFunc("GET "+communityAccessPath+"/progress", app.memberRoute(app.trustProgress, false))
	mux.HandleFunc("GET "+legacyCommunityAccessPath, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, linkAddress(communityAccessPath, r.URL.RawQuery), http.StatusMovedPermanently)
	})
	for index, page := range communityDocuments {
		mux.HandleFunc("GET "+page.Path, func(w http.ResponseWriter, r *http.Request) {
			app.communityPage(w, r, index, page)
		})
		mux.HandleFunc("GET "+legacyCommunityPrefix+page.Path, func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, linkAddress(page.Path, r.URL.RawQuery), http.StatusMovedPermanently)
		})
	}
}

func (app *web) communityPage(w http.ResponseWriter, r *http.Request, index int, page communityDocument) {
	ctx := r.Context()
	site := currentSite(r)
	data := view{Kind: "community-" + page.Key, Title: page.Title, Description: page.Description, CommunityPage: page}
	var source string
	err := app.store.pool.QueryRow(ctx, `SELECT (ARRAY[community_about, community_guidelines, community_faq, community_terms, community_privacy])[$1::int],
		CASE WHEN $1 = 1 THEN community_contact_email ELSE '' END FROM site_settings WHERE singleton`, index+1).
		Scan(&source, &data.CommunityAbout.ContactEmail)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	if index == aboutDocument {
		data.Title, data.Description = "关于社区", site.CommunitySummary
		data.Stats, err = topics.Stats(ctx, app.store.pool, site.Time.Zone)
		if err == nil {
			data.CommunityAbout.Activity, err = topics.AboutActivity(ctx, app.store.pool, site.Time.Zone)
		}
		if err == nil {
			err = app.store.loadCommunityStaff(ctx, &data.CommunityAbout)
		}
		if err != nil {
			app.databaseError(w, r, err)
			return
		}
		for _, count := range data.Stats.DailyTopics {
			data.CommunityAbout.WeeklyTopics += count
		}
	} else if source == "" {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	data.CommunityBody, data.CommunityHeadings = communityDocumentBody(source)
	data.User, err = app.store.session(ctx, r)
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

func (s store) loadCommunityStaff(ctx context.Context, about *communityAboutView) error {
	rows, err := s.pool.Query(ctx, `SELECT u.username, u.display_name, COALESCE(u.avatar_key, ''), u.is_admin
		FROM users u JOIN admin_groups g ON g.id = u.admin_group_id
		WHERE u.admin_group_id <> 1 AND NOT u.is_bot AND u.account_closed_at IS NULL
		AND (u.is_admin OR g.patrol = 'all' OR (g.patrol = 'nodes' AND EXISTS (
			SELECT 1 FROM admin_group_nodes gn JOIN nodes n ON n.id = gn.node_id WHERE gn.group_id = g.id AND n.is_public
		))) ORDER BY lower(u.display_name), u.id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var member communityStaffMember
		var admin bool
		if err := rows.Scan(&member.Username, &member.Name, &member.AvatarKey, &admin); err != nil {
			return err
		}
		if admin {
			about.Admins = append(about.Admins, member)
		} else {
			about.Moderators = append(about.Moderators, member)
		}
	}
	return rows.Err()
}

func (app *web) adminCommunityPages(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	ctx := r.Context()
	data := view{Kind: "admin-community-pages", Title: "社区页面", User: actor, AdminPage: true}
	form := &data.CommunityPagesForm
	if r.Method != http.MethodPost {
		if err := app.store.pool.QueryRow(ctx, `SELECT community_summary, community_contact_email, community_about,
			community_guidelines, community_faq, community_terms, community_privacy FROM site_settings WHERE singleton`).
			Scan(&form.Summary, &form.ContactEmail, &form.Bodies[aboutDocument], &form.Bodies[guidelinesDocument],
				&form.Bodies[faqDocument], &form.Bodies[termsDocument], &form.Bodies[privacyDocument]); err != nil {
			app.databaseError(w, r, err)
			return
		}
		form.Saved = r.URL.Query().Get("saved") == "1"
		app.render(w, r, http.StatusOK, data)
		return
	}
	if !parseFormWithLimit(w, r, 2<<20) {
		form.Errors = map[string]string{"form": "无法读取表单，请检查内容长度后重试。"}
		app.render(w, r, http.StatusBadRequest, data)
		return
	}
	form.Errors = make(map[string]string)
	read := func(field string, limit int, multiline bool) string {
		if !r.PostForm.Has(field) {
			form.Errors[field] = "表单缺少此字段，请刷新后重试。"
			return ""
		}
		value := strings.TrimSpace(strings.ReplaceAll(r.PostForm.Get(field), "\r\n", "\n"))
		if !utf8.ValidString(value) || utf8.RuneCountInString(value) > limit || strings.ContainsFunc(value, func(c rune) bool {
			return unicode.IsControl(c) && !(multiline && (c == '\n' || c == '\t'))
		}) {
			form.Errors[field] = "请输入最多 " + strconv.Itoa(limit) + " 个字符的有效内容。"
		}
		return value
	}
	form.Summary = read("summary", communitySummaryMaxChars, false)
	form.ContactEmail = read("contact_email", 254, false)
	if form.ContactEmail != "" && form.Errors["contact_email"] == "" && !mail.ValidMailbox(form.ContactEmail) {
		form.Errors["contact_email"] = "请输入有效的邮箱地址。"
	}
	for index, page := range communityDocuments {
		form.Bodies[index] = read(page.Key, communityBodyMaxChars, true)
	}
	if len(form.Errors) > 0 {
		app.render(w, r, http.StatusUnprocessableEntity, data)
		return
	}
	if err := pgx.BeginFunc(ctx, app.store.pool, func(tx pgx.Tx) error {
		result, err := tx.Exec(ctx, `UPDATE site_settings SET community_summary = $1, community_contact_email = $2,
			community_about = $3, community_guidelines = $4, community_faq = $5, community_terms = $6, community_privacy = $7
			WHERE singleton AND (community_summary, community_contact_email, community_about, community_guidelines,
				community_faq, community_terms, community_privacy) IS DISTINCT FROM ($1, $2, $3, $4, $5, $6, $7)`,
			form.Summary, form.ContactEmail, form.Bodies[aboutDocument], form.Bodies[guidelinesDocument], form.Bodies[faqDocument],
			form.Bodies[termsDocument], form.Bodies[privacyDocument])
		if err != nil || result.RowsAffected() == 0 {
			return err
		}
		return recordForumEvent(ctx, tx, "community_pages_updated", 0, 0, 0, actor.ID)
	}); err != nil {
		app.databaseError(w, r, err)
		return
	}
	seeOther(w, r, adminCommunityPagesPath+"?saved=1")
}
