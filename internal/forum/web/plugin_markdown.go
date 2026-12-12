package web

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"nextbuf/internal/forum/topics"
	"nextbuf/internal/plugins/aiagents"
	"nextbuf/internal/plugins/blackhouse"
	"nextbuf/internal/plugins/markdown"
)

const adminMarkdownPath = adminPluginsPath + "/" + markdown.ID
const markdownPreviewPath = "/markdown/preview"
const markdownEditablePath = "/markdown/editable"
const markdownMentionsPath = "/markdown/mentions"
const markdownTagsPath = "/markdown/tags"

func (app *web) adminMarkdown(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	data := view{Kind: "admin-markdown", Title: "Markdown 编辑器", User: actor, AdminPage: true}
	if r.Method == http.MethodPost {
		if !parseFormWithLimit(w, r, 512<<10) {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
		data.MarkdownForm = markdown.ReadSettings(r.PostForm)
		if data.MarkdownForm.Error != "" {
			app.render(w, r, http.StatusUnprocessableEntity, data)
			return
		}
		if err := markdown.Save(r.Context(), app.store.pool, data.MarkdownForm.Values); err != nil {
			app.databaseError(w, r, err)
			return
		}
		seeOther(w, r, adminMarkdownPath+"?saved=1")
		return
	}
	data.MarkdownForm = markdown.SettingsForm(currentSite(r).Markdown, r.URL.Query().Get("saved") == "1")
	app.render(w, r, http.StatusOK, data)
}

func (app *web) previewMarkdown(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	settings := currentSite(r).Markdown
	if !settings.Enabled || !currentSite(r).Open || (!settings.Preview && r.URL.Path == markdownPreviewPath) {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if actor.Silenced {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if !parseFormWithLimit(w, r, postFormLimit) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	body := markdown.Normalize(r.PostForm.Get("body"))
	if !validPublishText(body, postBodyLimit, true) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		return
	}
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
	writePage(w, http.StatusOK, []byte(markdown.RenderEditable(body, r.URL.Path == markdownEditablePath)))
}

type markdownMention struct {
	Username string `json:"username"`
	Name     string `json:"name"`
	Avatar   string `json:"avatar"`
	Author   bool   `json:"author"`
	AIAgent  bool   `json:"ai_agent,omitempty"`
}

func (app *web) markdownMentionSuggestions(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	site := currentSite(r)
	if !site.Open || !site.Markdown.Enabled {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if actor.Silenced {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	query := r.URL.Query()
	term := strings.TrimSpace(query.Get("q"))
	topicID := parseAdminNodeID(query.Get("topic"))
	if (query.Has("topic") && topicID == 0) || !utf8.ValidString(term) || utf8.RuneCountInString(term) > 64 || strings.ContainsRune(term, 0) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	items := make([]markdownMention, 0, 10)
	if topicID != 0 || term != "" {
		allowAgents := site.AIAgents.Enabled && site.AIAgents.Direct && aiagents.ModelReady(site.AIAgents)
		rows, err := app.store.pool.Query(r.Context(), `WITH topic AS (
			SELECT t.id, t.author_id, n.id AS node_id FROM topics t JOIN nodes n ON n.id = t.node_id
			JOIN users u ON u.id = t.author_id WHERE t.id = $1 AND `+topics.PublicFilter+` AND NOT `+blackhouse.RestrictedContent+`
		), participants AS (
			SELECT p.author_id, min(p.position) AS position FROM topic t JOIN posts p ON p.topic_id = t.id
			JOIN users u ON u.id = p.author_id
			WHERE NOT p.is_hidden AND p.deleted_at IS NULL AND p.destroyed_at IS NULL AND NOT `+blackhouse.RestrictedContent+`
			GROUP BY p.author_id
		)
		SELECT recipient.username, recipient.display_name, COALESCE(recipient.avatar_key, ''),
			COALESCE(recipient.id = (SELECT author_id FROM topic), false) AS author, recipient.is_bot
		FROM users recipient LEFT JOIN participants p ON p.author_id = recipient.id
		LEFT JOIN ai_agent_accounts a ON $4 AND a.user_id = recipient.id AND a.enabled
		WHERE ($1 = 0 OR EXISTS (SELECT 1 FROM topic)) AND `+mentionRecipientFilter+`
		AND (NOT recipient.is_bot OR (a.user_id IS NOT NULL AND (recipient.suspended_until > now()) IS NOT TRUE
			AND (recipient.silenced_until > now()) IS NOT TRUE
			AND ($1 = 0 OR cardinality(a.node_ids) = 0 OR (SELECT node_id FROM topic) = ANY(a.node_ids))))
		AND NOT EXISTS (SELECT 1 FROM topic_notification_preferences WHERE user_id = recipient.id AND topic_id = $1 AND level = 'muted')
		AND CASE WHEN $3 = '' THEN p.position IS NOT NULL ELSE
			strpos(recipient.username, lower($3)) > 0 OR strpos(lower(recipient.display_name), lower($3)) > 0 END
		ORDER BY (recipient.username = lower($3)) DESC, (lower(recipient.display_name) = lower($3)) DESC,
			author DESC, p.position ASC NULLS LAST, starts_with(recipient.username, lower($3)) DESC,
			starts_with(lower(recipient.display_name), lower($3)) DESC, recipient.username LIMIT 10`, topicID, actor.ID, term, allowAgents)
		if err != nil {
			app.databaseError(w, r, err)
			return
		}
		defer rows.Close()
		for rows.Next() {
			var item markdownMention
			var key string
			if err := rows.Scan(&item.Username, &item.Name, &key, &item.Author, &item.AIAgent); err != nil {
				app.databaseError(w, r, err)
				return
			}
			item.Avatar = avatarURL(item.Username, key)
			items = append(items, item)
		}
		if err := rows.Err(); err != nil {
			app.databaseError(w, r, err)
			return
		}
	}
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(items)
}

type markdownTag struct {
	Label string `json:"label"`
	Path  string `json:"path"`
}

func (app *web) markdownTagSuggestions(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	site := currentSite(r)
	if !site.Open || !site.Markdown.Enabled {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if actor.Silenced {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	term := strings.TrimSpace(r.URL.Query().Get("q"))
	if !validPublishText(term, 24, false) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	labels, err := topics.MatchTags(r.Context(), app.store.pool, actor.ID, term)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	items := make([]markdownTag, 0, len(labels))
	for _, label := range labels {
		items = append(items, markdownTag{Label: label, Path: site.Links.TagPath(label)})
	}
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(items)
}

func submittedPostBody(r *http.Request, existingMarkdown bool) (string, bool) {
	useMarkdown := existingMarkdown
	if currentSite(r).Markdown.Enabled && r.PostForm.Has("body_format") {
		useMarkdown = r.PostForm.Get("body_format") == "markdown"
	}
	body := r.PostForm.Get("body")
	if useMarkdown {
		return markdown.Normalize(body), true
	}
	return normalizePostBody(body), false
}

func (data view) ShowMarkdownEditor() bool {
	if !data.Site.Markdown.Enabled {
		return false
	}
	switch data.Kind {
	case "new-topic":
		return len(data.Nodes) != 0 || data.TopicForm.Title != "" || data.TopicForm.Body != ""
	case "edit-post":
		return !data.EditForm.MetadataOnly
	case "thread":
		return data.User.ID != 0 && !data.User.Silenced && !data.Topic.Hidden && data.User.CanReplyTo(data.Topic)
	}
	return false
}

func (data view) ShowMarkdownStyles() bool {
	return data.Kind == "thread" || data.ShowMarkdownEditor() ||
		data.AIAgents.Preview != "" ||
		slices.ContainsFunc(data.Posts, func(p topics.Post) bool { return p.Markdown }) ||
		slices.ContainsFunc(data.Review.Items, func(item contentReviewItem) bool { return item.Content.Markdown })
}
