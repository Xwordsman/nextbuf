package web

import (
	"context"
	"fmt"
	"html"
	"html/template"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"

	"nextbuf/internal/forum/media"
	"nextbuf/internal/forum/topics"
	"nextbuf/internal/plugins/blackhouse"
	"nextbuf/internal/plugins/markdown"
)

const threadVisibilityFragment = "text/vnd.nextbuf.thread-visibility+html"

type visibilityAccess struct {
	loggedIn, bypass, replied, liked, canLike bool
}

func (access visibilityAccess) allows(kind markdown.Visibility) bool {
	return access.bypass || kind == markdown.LoginVisible && access.loggedIn ||
		kind == markdown.ReplyVisible && access.replied || kind == markdown.LikeVisible && access.liked
}

func (s store) threadVisibilityAccess(ctx context.Context, topicID int64, actor sessionUser) (visibilityAccess, error) {
	access := visibilityAccess{loggedIn: actor.ID != 0}
	if !access.loggedIn {
		return access, nil
	}
	err := s.pool.QueryRow(ctx, `SELECT
		EXISTS (SELECT 1 FROM posts WHERE topic_id = $1 AND author_id = $2 AND position > 1
			AND NOT is_hidden AND deleted_at IS NULL AND destroyed_at IS NULL),
		EXISTS (SELECT 1 FROM posts p JOIN reply_reactions r ON r.post_id = p.id
			WHERE p.topic_id = $1 AND p.position = 1 AND r.user_id = $2 AND r.kind = 'like'),
		EXISTS (SELECT 1 FROM posts p JOIN users u ON u.id = p.author_id
			WHERE p.topic_id = $1 AND p.position = 1 AND p.author_id <> $2
			AND NOT p.is_hidden AND p.deleted_at IS NULL AND p.destroyed_at IS NULL AND NOT `+blackhouse.RestrictedContent+`)
	`, topicID, actor.ID).Scan(&access.replied, &access.liked, &access.canLike)
	return access, err
}

type readingVisibility struct {
	parts  []markdown.VisiblePart
	access visibilityAccess
}

func (app *web) loadThreadVisibility(r *http.Request, data *view) error {
	protected := make(map[int]readingVisibility)
	actor, topic := data.User, data.Topic
	staff := actor.CanPatrol(topic.NodeID)
	for _, post := range data.Posts {
		if !post.Markdown || !data.canReadVisibility(post) {
			continue
		}
		if parts := markdown.VisibilityParts(post.Body); parts != nil {
			protected[post.Position] = readingVisibility{parts: parts}
		}
	}
	if len(protected) == 0 {
		return nil
	}
	access := visibilityAccess{loggedIn: actor.ID != 0, bypass: staff || actor.ID != 0 && actor.Username == topic.Username}
	if !access.bypass {
		var err error
		access, err = app.store.threadVisibilityAccess(r.Context(), topic.ID, actor)
		if err != nil {
			return err
		}
	}
	data.PostVisibility = protected
	for i := range data.Posts {
		post := &data.Posts[i]
		item, ok := protected[post.Position]
		if !ok {
			continue
		}
		item.access = access
		item.access.bypass = access.bypass || actor.ID != 0 && actor.ID == post.AuthorID
		if !item.access.bypass && len(post.Uploads) != 0 {
			source := uploadReferences(post.Body)
			visible := uploadReferences(markdown.ProjectVisibility(item.parts, item.access.allows))
			post.Uploads = slices.DeleteFunc(post.Uploads, func(upload media.Attachment) bool {
				return (upload.Inline || upload.Legacy || source[upload.Key]) && !visible[upload.Key]
			})
		}
		protected[post.Position] = item
	}
	return nil
}

var escapedUploadReference = regexp.MustCompile(`%[0-9A-Fa-f]{2}|\\[[:punct:]]`)
var uploadReference = regexp.MustCompile(media.UploadURLPrefix + `([\pL\pM\pN_.-]+)`)

func uploadReferences(source string) map[string]bool {
	source = escapedUploadReference.ReplaceAllStringFunc(html.UnescapeString(source), func(escape string) string {
		if escape[0] == '\\' {
			return escape[1:]
		}
		decoded, _ := url.PathUnescape(escape)
		return decoded
	})
	references := make(map[string]bool)
	for _, match := range uploadReference.FindAllStringSubmatch(source, -1) {
		references[match[1]] = true
	}
	return references
}

func (data view) canReadVisibility(post topics.Post) bool {
	staff := data.User.CanPatrol(data.Topic.NodeID)
	return !post.ContextOnly && !post.Destroyed && post.AuthorRestriction == "" &&
		(!post.Deleted || data.User.IsAdmin) && (!post.Hidden || staff) &&
		(!post.Blocked || staff || post.Hidden || data.Topic.Hidden)
}

func (data view) VisibilityEntry(post topics.Post) *threadPostEntry {
	if !data.canReadVisibility(post) {
		return nil
	}
	return &threadPostEntry{Page: &data, Post: post}
}

func (entry threadPostEntry) Attachments() []media.Attachment {
	var files []media.Attachment
	for _, file := range entry.Uploads {
		if !file.Inline {
			files = append(files, file)
		}
	}
	return files
}

func (entry threadPostEntry) HasVisibility() bool {
	_, ok := entry.Page.PostVisibility[entry.Position]
	return ok
}

func (entry threadPostEntry) MayEditVisibility() bool {
	protected, ok := entry.Page.PostVisibility[entry.Position]
	return !ok || protected.access.bypass
}

func (entry threadPostEntry) ReadingBody() template.HTML {
	page := entry.Page
	render := func(source string) template.HTML {
		return renderReadingBody(source, entry.Markdown, page.User.Preferences.ManualMedia, entry.Uploads, page.PostMentions)
	}
	protected, ok := page.PostVisibility[entry.Position]
	if !ok {
		return render(entry.Body)
	}
	topic := page.Topic
	return markdown.RenderVisibility(protected.parts, render, func(kind markdown.Visibility) markdown.VisibilityCard {
		card := markdown.VisibilityLabel(kind)
		card.Unlocked = protected.access.allows(kind)
		if card.Unlocked {
			return card
		}
		switch {
		case !protected.access.loggedIn && page.Site.Open:
			card.Action = "登录"
			card.Link = authURL("/login", page.Thread.ReplyURL(page.Site.Links, topic.ID, entry.Position, false))
		case kind == markdown.ReplyVisible && page.User.CanReplyTo(topic) && page.Site.Open:
			card.Action, card.Link = "发表回复", "#reply"
		case kind == markdown.LikeVisible && protected.access.canLike && !topic.Hidden && !topic.Deleted && !page.User.Silenced && page.Site.Open:
			card.Action = "点赞主题"
			card.Vote = page.Thread.ViewPath(fmt.Sprintf("%s/replies/1/actions", topicActionPath(topic.ID)))
		}
		return card
	}, false)
}

func (app *web) renderThreadVisibility(w http.ResponseWriter, r *http.Request, topic topics.Topic, loc threadLocation, actor sessionUser) {
	values := r.URL.Query()["visibility-post"]
	if len(values) == 0 || len(values) > 100 {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	positions := make([]int, 0, len(values))
	for _, value := range values {
		position, err := strconv.ParseInt(value, 10, 32)
		if err != nil || position < 1 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		positions = append(positions, int(position))
	}
	posts, err := topics.ReadThreadPostsAtPositions(r.Context(), app.store.pool, topic.ID, actor.topicReader(), positions)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	data := view{Site: currentSite(r), Topic: topic, User: actor, Posts: posts, Thread: loc.view(r, actor)}
	if err := app.loadThreadVisibility(r, &data); err != nil {
		app.databaseError(w, r, err)
		return
	}
	app.loadThreadMentions(r, &data)
	w.Header().Set("Content-Type", threadVisibilityFragment+"; charset=utf-8")
	renderPage(w, r, http.StatusOK, "thread-visibility-fragment", data)
}
