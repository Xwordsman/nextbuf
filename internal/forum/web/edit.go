package web

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"nextbuf/internal/forum/topics"
	"nextbuf/internal/forum/trust"
	"nextbuf/internal/plugins/blackhouse"
	"nextbuf/internal/plugins/markdown"
)

var (
	errPostOwner    = errors.New("only the author may edit this post")
	errEditConflict = errors.New("post revision changed")
)

type editForm struct {
	TopicID      int64
	Title        string
	TagText      string
	Tags         []string
	Body         string
	Markdown     bool
	Node         string
	Submission   string
	MetadataOnly bool
	InComposer   bool
	Admin        bool
	FrontStaff   bool
	ClosedNode   topics.Node
	CanMove      bool
	Revision     int
	Action       string
	Back         string
	Position     int
	Stale        bool
	Errors       map[string]string
	uploads      []pendingUpload
}

func (app *web) editPost(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	position, err := strconv.ParseInt(r.PathValue("position"), 10, 32)
	if err != nil || position < 1 {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	topicID, ok := app.routeTopic(w, r, actor)
	if !ok {
		return
	}
	app.editPostForm(w, r, actor, topicID, int(position), false, false)
}

func (app *web) adminEditTopic(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	id := parseAdminNodeID(r.PathValue("id"))
	if id == 0 {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	app.editPostForm(w, r, actor, id, 1, true, false)
}

func (app *web) editPostForm(w http.ResponseWriter, r *http.Request, actor sessionUser, topicID int64, position int, admin, frontStaff bool) {
	canUseComposer := position == 1 && !admin
	if canUseComposer {
		w.Header().Add("Vary", "Accept")
	}
	respondJSON := canUseComposer && r.Header.Get("Accept") == "application/json"
	form := editForm{
		TopicID:  topicID,
		Position: position, Errors: make(map[string]string), Submission: newReplySubmission(), Admin: admin, FrontStaff: frontStaff,
		Action: topicActionPath(topicID) + "/edit/" + strconv.Itoa(position),
		Back:   currentSite(r).Links.ReplyLocation(topicID, position),
	}
	if admin {
		query := r.URL.Query()
		back := adminTopicsURL(query, parseAdminNodeID(query.Get("page")))
		form.Back = strings.Replace(back, adminTopicsPath, (adminTopic{ID: topicID}).Path(), 1)
		form.Action = strings.Replace(form.Back, (adminTopic{ID: topicID}).Path(), r.URL.Path, 1)
	} else if frontStaff {
		form.Action = topicActionPath(topicID) + "/manage/edit"
		form.Back = currentSite(r).Links.TopicPath(topicID)
	}
	if err := app.store.loadEdit(r.Context(), topicID, actor, &form); err != nil {
		app.contentError(w, r, err)
		return
	}
	title := "编辑回复"
	if position == 1 {
		title = "编辑主题"
	}
	if form.MetadataOnly {
		title = "整理主题"
	}
	data := view{Kind: "edit-post", Title: title, User: actor, EditForm: form}
	if admin {
		data.AdminPage, data.AdminForumPath = true, adminTopicsPath
	}
	var err error
	if form.CanMove {
		data.Nodes, err = topics.Nodes(r.Context(), app.store.pool)
		if err != nil {
			app.databaseError(w, r, err)
			return
		}
	}
	if r.Method != http.MethodPost {
		if canUseComposer && r.Header.Get("Accept") == topicComposerMediaType {
			data.Site = currentSite(r)
			data.EditForm.InComposer = true
			renderPage(w, r, http.StatusOK, "edit-post-form", data)
			return
		}
		app.render(w, r, http.StatusOK, data)
		return
	}
	renderErrors := func(status int) {
		if respondJSON {
			writeTopicPublication(w, status, topicPublication{Errors: form.Errors, Submission: form.Submission, Stale: form.Stale})
			return
		}
		data.EditForm = form
		app.render(w, r, status, data)
	}
	uploads, uploadIssue, uploadStatus := app.readUploadForm(w, r, false)
	if uploadStatus != 0 && r.PostForm == nil {
		form.Errors["form"] = uploadIssue
		renderErrors(uploadStatus)
		return
	}
	if position == 1 {
		form.Title = strings.TrimSpace(r.PostForm.Get("title"))
		if form.Title == "" || !validPublishText(form.Title, postTitleLimit, false) {
			form.Errors["title"] = "请输入 1 至 160 个字符的标题。"
		}
		if !form.MetadataOnly && r.PostForm.Has("tags") {
			form.TagText = r.PostForm.Get("tags")
			form.Tags, err = parseTopicTags(form.TagText)
			if err != nil {
				form.Errors["tags"] = err.Error()
			}
		}
	}
	if form.CanMove && r.PostForm.Has("node") {
		form.Node = r.PostForm.Get("node")
		if !hasNode(data.Nodes, form.Node) && (form.ClosedNode.Slug == "" || form.Node != form.ClosedNode.Slug) {
			form.Errors["node"] = "请选择一个公开节点。"
		}
	}
	if !form.MetadataOnly {
		form.uploads = uploads
		form.Body, form.Markdown = submittedPostBody(r, form.Markdown)
		if !validPublishText(form.Body, postBodyLimit, true) {
			form.Errors["body"] = "正文最多 20,000 个字符，且不能包含无效字符。"
		}
	}
	revision, err := strconv.ParseInt(r.PostForm.Get("revision"), 10, 32)
	if err != nil || revision < 0 {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	form.Revision = int(revision)
	if submission := r.PostForm.Get("submission"); replySubmissionPattern.MatchString(submission) {
		form.Submission = submission
	}
	if uploadStatus != 0 {
		form.Errors["form"] = uploadIssue
		renderErrors(uploadStatus)
		return
	}
	if len(form.Errors) > 0 {
		renderErrors(http.StatusUnprocessableEntity)
		return
	}
	err = app.store.saveEdit(r.Context(), topicID, actor.ID, form)
	var rate *trustRateError
	var bodyLength *postBodyLengthError
	var titleLength *postTitleLengthError
	switch {
	case err == nil:
		if respondJSON {
			destination := currentSite(r).Links.TopicPath(topicID)
			setActivitySuccess(w, r, destination, actor.ID, "topic-management:edit")
			writeTopicPublication(w, http.StatusOK, topicPublication{Location: destination})
		} else if frontStaff {
			redirectAfterThreadManagement(w, r, form.Back, actor.ID, "edit")
		} else {
			seeOther(w, r, form.Back)
		}
	case errors.Is(err, errContentQueued):
		if respondJSON {
			writeTopicPublication(w, http.StatusAccepted, topicPublication{Queued: errContentQueued.Error()})
		} else {
			app.contentQueued(w, r, actor)
		}
	case errors.As(err, &bodyLength):
		form.Errors["body"] = bodyLength.Error()
		renderErrors(http.StatusUnprocessableEntity)
	case errors.As(err, &titleLength):
		form.Errors["title"] = titleLength.Error()
		renderErrors(http.StatusUnprocessableEntity)
	case errors.Is(err, errSensitiveContent), errors.Is(err, errInvalidFilteredContent), errors.Is(err, errReviewRejected):
		form.Errors["form"] = err.Error()
		if errors.Is(err, errReviewRejected) {
			form.Submission = newReplySubmission()
		}
		renderErrors(http.StatusUnprocessableEntity)
	case errors.Is(err, errUploadQuota):
		form.Errors["form"] = err.Error()
		renderErrors(http.StatusTooManyRequests)
	case errors.Is(err, errPostFileLimit), errors.Is(err, errInlineImage), errors.Is(err, errImageReplyText):
		form.Errors["form"] = err.Error()
		renderErrors(http.StatusUnprocessableEntity)
	case errors.As(err, &rate):
		form.Errors["form"] = rate.Error()
		renderErrors(http.StatusTooManyRequests)
	case errors.Is(err, errEditConflict):
		form.Stale = true
		form.Errors["form"] = "这篇帖子已在别处更新。你可以复制本页的草稿，再打开最新版本。"
		renderErrors(http.StatusConflict)
	case errors.Is(err, errNodeUnavailable):
		form.Errors["node"] = "所选节点已不可用，请选择其他公开节点。"
		renderErrors(http.StatusUnprocessableEntity)
	case errors.Is(err, pgx.ErrNoRows), errors.Is(err, errPostOwner), errors.Is(err, errTrustPermission):
		app.contentError(w, r, err)
	default:
		recordPublishError(r, form.Errors, err)
		renderErrors(http.StatusServiceUnavailable)
	}
}

func (s store) loadEdit(ctx context.Context, topicID int64, actor sessionUser, form *editForm) error {
	if actor.Silenced {
		return errTrustPermission
	}
	var post topics.Post
	var nodeName string
	var topicAuthorID, nodeID int64
	var nodeOpen bool
	staff := form.Admin || form.FrontStaff
	reader := actor.topicReader()
	err := s.pool.QueryRow(ctx, `
		SELECT CASE WHEN p.position = 1 THEN t.author_id ELSE p.author_id END,
		       t.title, p.body, p.body_markdown, p.revision, n.slug, p.created_at, n.name, n.is_public, t.author_id, n.id,
		       COALESCE(array_to_string(t.tags, ', '), '')
		FROM topics t JOIN nodes n ON n.id = t.node_id JOIN posts p ON p.topic_id = t.id
		JOIN users u ON u.id = p.author_id
		WHERE t.id = $1 AND p.position = $2 AND p.deleted_at IS NULL AND p.destroyed_at IS NULL
		AND ($3 OR NOT `+blackhouse.RestrictedContent+`)
		AND ($3 OR n.is_public AND NOT t.is_hidden AND t.deleted_at IS NULL AND NOT p.is_hidden)
		AND (NOT $4 OR n.is_public AND t.deleted_at IS NULL AND (NOT t.is_hidden OR $5 OR COALESCE(t.node_id = ANY($6::bigint[]), false)))
	`, topicID, form.Position, staff && actor.Backend, form.FrontStaff, reader.PatrolAll, reader.PatrolNodes).
		Scan(&post.AuthorID, &form.Title, &form.Body, &form.Markdown, &form.Revision, &form.Node, &post.CreatedAt, &nodeName, &nodeOpen, &topicAuthorID, &nodeID, &form.TagText)
	if err != nil {
		return err
	}
	if !nodeOpen {
		form.ClosedNode = topics.Node{Slug: form.Node, Name: nodeName}
	}
	form.CanMove = form.Position == 1 && !form.FrontStaff && (form.Admin || actor.CanEditTopic)
	form.MetadataOnly = !staff && !actor.CanEditBody(post)
	if !staff && actor.ID != post.AuthorID && actor.ID != topicAuthorID && !actor.CanPatrol(nodeID) &&
		form.Markdown && markdown.VisibilityParts(form.Body) != nil {
		form.MetadataOnly = true
	}
	if form.MetadataOnly && !form.CanMove {
		return errPostOwner
	}
	if form.MetadataOnly {
		form.Body = ""
	}
	return nil
}

func editWithinLimit(created time.Time, minutes int) bool {
	return minutes == 0 || time.Since(created) <= time.Duration(minutes)*time.Minute
}

func (s store) saveEdit(ctx context.Context, topicID, actorID int64, form editForm) error {
	return s.writeContent(ctx, form.uploads, func(tx pgx.Tx) error {
		return saveEditTx(ctx, tx, topicID, actorID, form, 0)
	})
}

func saveEditTx(ctx context.Context, tx pgx.Tx, topicID, actorID int64, form editForm, reviewID int64) error {
	settings, err := loadContentWriteSettings(ctx, tx, reviewID)
	if err != nil {
		return err
	}
	topic, err := lockTopicForWrite(ctx, tx, topicID, form.Admin)
	if err != nil {
		return err
	}
	staff := form.Admin || form.FrontStaff
	if (topic.hidden || topic.deleted) && !staff {
		return pgx.ErrNoRows
	}
	policy, err := lockTrustPolicy(ctx, tx, actorID)
	if err != nil {
		return err
	}
	if policy.silenced || policy.suspended || staff && !policy.canManageForum() {
		return errTrustPermission
	}
	if form.FrontStaff {
		if err := checkFrontTopicAccess(ctx, tx, topic, policy, false); err != nil {
			return err
		}
	}
	var postID, authorID int64
	var body string
	var useMarkdown bool
	var revision int
	var created time.Time
	var tags []string
	err = tx.QueryRow(ctx, `
		SELECT p.id, p.author_id, p.body, p.body_markdown, p.revision, p.created_at, t.tags
		FROM posts p JOIN topics t ON t.id = p.topic_id
		WHERE p.topic_id = $1 AND p.position = $2 AND p.deleted_at IS NULL AND p.destroyed_at IS NULL AND ($3 OR NOT p.is_hidden)
	`, topic.id, form.Position, staff).Scan(&postID, &authorID, &body, &useMarkdown, &revision, &created, &tags)
	if err != nil {
		return err
	}
	firstPost := form.Position == 1
	if firstPost {
		authorID = topic.authorID
	}
	rules := trust.ForLevel(policy.level, policy.override)
	staffEdit := policy.isAdmin || staff
	canMove := firstPost && form.CanMove && (staffEdit || rules.EditTopic)
	canEditBody := staffEdit || policy.level == 4 ||
		actorID == authorID && editWithinLimit(created, timeRule(rules.EditMinutes, policy.editMinutes))
	if canEditBody && !form.MetadataOnly && !staffEdit && actorID != authorID && actorID != topic.authorID &&
		useMarkdown && markdown.VisibilityParts(body) != nil {
		canEditBody, err = policy.canPatrol(ctx, tx, topic.nodeID)
		if err != nil {
			return err
		}
	}
	if form.CanMove && !canMove || !canMove && !canEditBody || !form.MetadataOnly && !canEditBody {
		return errPostOwner
	}
	if form.MetadataOnly {
		form.Body, form.Markdown = body, useMarkdown
		form.uploads = nil
	}
	nodeID := topic.nodeID
	if canMove && !(form.Admin && form.Node == topic.nodeSlug) {
		nodeID, err = writableNodeID(ctx, tx, form.Node, reviewID)
		if errors.Is(err, pgx.ErrNoRows) {
			return errNodeUnavailable
		}
		if err != nil {
			return err
		}
	}
	bodyChanged := form.Body != body || form.Markdown != useMarkdown
	if !firstPost || form.MetadataOnly || slices.Equal(form.Tags, tags) {
		form.Tags = nil
	}
	if !bodyChanged && len(form.uploads) == 0 && reviewID == 0 && nodeID == topic.nodeID && form.Tags == nil && (!firstPost || form.Title == topic.title) {
		return nil
	}
	if form.Revision != revision {
		return errEditConflict
	}
	if reviewID == 0 {
		item := reviewPayload{Title: form.Title, Tags: form.Tags, Body: form.Body, Markdown: form.Markdown, Node: form.Node, Position: form.Position,
			Revision: form.Revision, MetadataOnly: form.MetadataOnly, CanMove: form.CanMove,
			AdminEdit: form.Admin, FrontStaffEdit: form.FrontStaff, TitleChanged: firstPost && form.Title != topic.title, BodyChanged: bodyChanged}
		if err := filterSubmission(ctx, tx, settings, "edit", form.Submission, actorID, topicID, &item, form.uploads, actorID); err != nil {
			return err
		}
		form.Title, form.Body = item.Title, item.Body
	}
	event := "post_edited"
	if firstPost {
		if err := updateTopicMetadata(ctx, tx, topic.id, form.Title, nodeID, form.Tags); err != nil {
			return err
		}
		event = "topic_edited"
	}
	if _, err := tx.Exec(ctx, `UPDATE posts SET body = $2, body_markdown = $3, public_body = $4, revision = revision + 1 WHERE id = $1`,
		postID, form.Body, form.Markdown, markdown.PublicProjection(form.Body, form.Markdown)); err != nil {
		return err
	}
	if err := recordForumEvent(ctx, tx, event, nodeID, topic.id, postID, actorID); err != nil {
		return err
	}
	if !staffEdit {
		if err := checkActionLimit(ctx, tx, actorID, rules.DailyEdits, "edit"); err != nil {
			return err
		}
	}
	if err := saveContentUploads(ctx, tx, form.uploads, actorID, postID, reviewID, form.Body, form.Markdown, bodyChanged); err != nil {
		return err
	}
	if len(form.uploads) != 0 || reviewID != 0 {
		if err := (uploadTarget{post: postID}).checkLimit(ctx, tx); err != nil {
			return err
		}
	}
	if actorID == authorID && (form.Body != body || form.Markdown != useMarkdown) {
		if err := notifyMentions(ctx, tx, postID, actorID, form.Body, form.Markdown, mentionedUsernames(body, useMarkdown)); err != nil {
			return err
		}
	}
	if nodeID != topic.nodeID {
		return recordForumEvent(ctx, tx, "topic_moved", nodeID, topic.id, postID, actorID)
	}
	return nil
}

func updateTopicMetadata(ctx context.Context, tx pgx.Tx, topicID int64, title string, nodeID int64, tags []string) error {
	_, err := tx.Exec(ctx, `UPDATE topics SET title = $2, is_node_pinned = is_node_pinned AND node_id = $3,
		node_id = $3, tags = COALESCE($4, tags) WHERE id = $1`, topicID, title, nodeID, tags)
	return err
}
