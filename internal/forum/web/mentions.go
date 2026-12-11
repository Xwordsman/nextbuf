package web

import (
	"context"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/text"

	"nextbuf/internal/forum/topics"
	md "nextbuf/internal/plugins/markdown"
)

var mentionPattern = regexp.MustCompile(`@[a-zA-Z0-9_]{3,}`)
var mentionMarkdown = goldmark.New(goldmark.WithExtensions(extension.Table, extension.Strikethrough, extension.TaskList))

const mentionRecipientFilter = `recipient.id <> $2 AND recipient.account_closed_at IS NULL
	AND (recipient.mention_audience = 'everyone' OR (recipient.mention_audience = 'following' AND EXISTS (
		SELECT 1 FROM user_follows WHERE follower_id = recipient.id AND followed_id = $2)))
	AND NOT EXISTS (SELECT 1 FROM user_blocks WHERE (user_id, blocked_id) IN ((recipient.id, $2), ($2, recipient.id)))`

func mentionedUsernames(body string, markdown bool) map[string]bool {
	names := make(map[string]bool)
	if !strings.Contains(body, "@") {
		return names
	}
	collect := func(start, end int) {
		scanMentions(body, start, end, func(name string, _, _ int) { names[name] = true })
	}
	if !markdown {
		collect(0, len(body))
		return names
	}
	if parts := md.VisibilityParts(body); parts != nil {
		body = md.ProjectVisibility(parts, nil)
	}
	doc := mentionMarkdown.Parser().Parse(text.NewReader([]byte(body)))
	for _, run := range mentionTextRuns(doc, true) {
		collect(run.first.Segment.Start, run.last.Segment.Stop)
	}
	return names
}

type mentionTextRun struct {
	first, last *ast.Text
}

func mentionTextRuns(doc ast.Node, includeLinkText bool) []mentionTextRun {
	var runs []mentionTextRun
	_ = ast.Walk(doc, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering {
			switch item := node.(type) {
			case *ast.CodeSpan, *ast.CodeBlock, *ast.FencedCodeBlock, *ast.Blockquote, *ast.Image, *ast.AutoLink:
				return ast.WalkSkipChildren, nil
			case *ast.Link:
				if !includeLinkText {
					return ast.WalkSkipChildren, nil
				}
			case *ast.Text:
				if item.IsRaw() {
					break
				}
				if len(runs) > 0 {
					run := &runs[len(runs)-1]
					prev := run.last
					// Goldmark may split a username at underscores into adjacent text nodes.
					if prev.NextSibling() == item && prev.Segment.Stop == item.Segment.Start && item.Segment.Padding == 0 &&
						!prev.SoftLineBreak() && !prev.HardLineBreak() {
						run.last = item
						break
					}
				}
				runs = append(runs, mentionTextRun{first: item, last: item})
			}
		}
		return ast.WalkContinue, nil
	})
	return runs
}

func scanMentions(body string, start, end int, visit func(name string, start, end int)) {
	for _, match := range mentionPattern.FindAllStringIndex(body[start:end], -1) {
		at, after := start+match[0], start+match[1]
		if after-at > 33 {
			continue
		}
		// Exclude addresses, URL paths and escaped @ signs.
		if at > 0 && strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_@/\\", rune(body[at-1])) {
			continue
		}
		visit(strings.ToLower(body[at+1:after]), at, after)
	}
}

func notifyMentions(ctx context.Context, tx pgx.Tx, postID, authorID int64, body string, markdown bool, previous map[string]bool) error {
	names := mentionedUsernames(body, markdown)
	for name := range previous {
		delete(names, name)
	}
	if len(names) == 0 {
		return nil
	}
	_, err := tx.Exec(ctx, `INSERT INTO reply_notifications (post_id, recipient_id, mentioned_at)
		SELECT p.id, recipient.id, clock_timestamp()
		FROM posts p JOIN topics t ON t.id = p.topic_id JOIN nodes n ON n.id = t.node_id
		JOIN users recipient ON recipient.username = ANY($3::text[])
		WHERE p.id = $1 AND p.author_id = $2 AND NOT p.is_hidden AND p.deleted_at IS NULL AND `+topics.PublicFilter+`
		AND NOT recipient.is_bot AND `+mentionRecipientFilter+`
		AND NOT EXISTS (SELECT 1 FROM topic_notification_preferences WHERE user_id = recipient.id AND topic_id = t.id AND level = 'muted')
		ON CONFLICT DO NOTHING`, postID, authorID, slices.Collect(maps.Keys(names)))
	return err
}
