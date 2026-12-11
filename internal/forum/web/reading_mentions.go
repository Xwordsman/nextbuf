package web

import (
	"html/template"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"

	"nextbuf/internal/plugins/markdown"
)

type postMentions struct {
	paths    map[string]string
	showCard bool
}

func (app *web) loadThreadMentions(r *http.Request, data *view) {
	names := make(map[string]bool)
	for _, post := range data.Posts {
		// Collect candidates cheaply before rendering. Markdown syntax is checked at render time.
		body := post.Body
		if strings.Contains(body, "@") {
			if protected, ok := data.PostVisibility[post.Position]; ok {
				body = markdown.ProjectVisibility(protected.parts, protected.access.allows)
			}
			scanMentions(body, 0, len(body), func(name string, _, _ int) { names[name] = true })
		}
	}
	if len(names) == 0 {
		return
	}
	ctx := r.Context()
	rows, err := app.store.pool.Query(ctx, `SELECT username FROM users WHERE username = ANY($1::text[]) AND account_closed_at IS NULL`, slices.Collect(maps.Keys(names)))
	if err != nil {
		slog.WarnContext(ctx, "load post mentions", "topic", data.Topic.ID, "error", err)
		return
	}
	usernames, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		slog.WarnContext(ctx, "read post mentions", "topic", data.Topic.ID, "error", err)
		return
	}
	data.PostMentions.showCard = data.Site.UserCardEnabled && !data.Topic.Hidden && !data.Topic.Deleted
	data.PostMentions.paths = make(map[string]string, len(usernames))
	for _, username := range usernames {
		data.PostMentions.paths[username] = data.Site.Links.UserPath(username)
	}
}

func (mentions postMentions) render(source string, enabled bool) template.HTML {
	if len(mentions.paths) == 0 || !strings.Contains(source, "@") {
		return markdown.Render(source, enabled)
	}
	if enabled {
		return markdown.RenderWithTransform(source, func(doc ast.Node) { mentions.linkMarkdown(doc, source) })
	}
	var output strings.Builder
	last := 0
	scanMentions(source, 0, len(source), func(name string, start, end int) {
		path := mentions.paths[name]
		if path == "" {
			return
		}
		output.WriteString(template.HTMLEscapeString(source[last:start]))
		output.WriteString(`<a class="user-mention" href="` + template.HTMLEscapeString(path) + `"`)
		if mentions.showCard {
			output.WriteString(` data-user-card="` + template.HTMLEscapeString(name) + `"`)
		}
		output.WriteString(`>` + source[start:end] + `</a>`)
		last = end
	})
	output.WriteString(template.HTMLEscapeString(source[last:]))
	return template.HTML(output.String())
}

func (mentions postMentions) linkMarkdown(doc ast.Node, source string) {
	for _, run := range mentionTextRuns(doc, false) {
		parent := run.first.Parent()
		remaining := run.first.Segment.WithStop(run.last.Segment.Stop)
		scanMentions(source, remaining.Start, remaining.Stop, func(name string, start, end int) {
			path := mentions.paths[name]
			if path == "" {
				return
			}
			if before := remaining.WithStop(start); !before.IsEmpty() {
				parent.InsertBefore(parent, run.first, ast.NewTextSegment(before))
			}
			link := ast.NewLink()
			link.Destination = []byte(path)
			link.SetAttributeString("class", "user-mention")
			if mentions.showCard {
				link.SetAttributeString("data-user-card", name)
			}
			link.AppendChild(link, ast.NewTextSegment(text.NewSegment(start, end)))
			parent.InsertBefore(parent, run.first, link)
			remaining = text.NewSegment(end, remaining.Stop)
		})
		if remaining.Start == run.first.Segment.Start {
			continue
		}
		for node := ast.Node(run.first); node != run.last; {
			next := node.NextSibling()
			parent.RemoveChild(parent, node)
			node = next
		}
		if remaining.IsEmpty() && !run.last.SoftLineBreak() && !run.last.HardLineBreak() {
			parent.RemoveChild(parent, run.last)
		} else {
			run.last.Segment = remaining
		}
	}
}
