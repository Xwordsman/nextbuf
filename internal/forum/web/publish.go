package web

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"nextbuf/internal/forum/points"
	"nextbuf/internal/forum/topics"
	"nextbuf/internal/plugins/aiagents"
	"nextbuf/internal/plugins/markdown"
	"nextbuf/internal/plugins/postenhance"
)

var (
	slugPattern            = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	topicSubmissionPattern = regexp.MustCompile(`^topic-[a-z2-7]{26,64}$`)
	errNodeUnavailable     = errors.New("public node is unavailable")
	errSubmissionTaken     = errors.New("topic submission key is already in use")
)

type topicForm struct {
	Agent          string
	Agents         []aiagents.ReplyChoice
	Node           string
	Title          string
	Body           string
	TagText        string
	Tags           []string
	TagSuggestions []string
	Markdown       bool
	Submission     string
	Errors         map[string]string
	Enhance        postEnhanceInput
	Activity       postenhance.Config
	Draft          topicDraftState
	removeFiles    []string
	uploads        []pendingUpload
	aiJob          int64
	aiOperator     int64
}

type attachmentFieldView struct {
	uploadSettings
	ID    string
	Label string
}

func postAttachmentField(settings uploadSettings, id, label string) attachmentFieldView {
	return attachmentFieldView{uploadSettings: settings, ID: id, Label: label}
}

const topicComposerMediaType = "text/vnd.nextbuf.topic-form+html"

type topicPublication struct {
	Location   string            `json:"location,omitempty"`
	Queued     string            `json:"queued,omitempty"`
	Errors     map[string]string `json:"errors,omitempty"`
	Submission string            `json:"submission,omitempty"`
	Notice     string            `json:"notice,omitempty"`
	Stale      bool              `json:"stale,omitempty"`
}

func writeTopicPublication(w http.ResponseWriter, status int, result topicPublication) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(result)
}

func (app *web) createTopic(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	w.Header().Add("Vary", "Accept")
	w.Header().Set("Cache-Control", "no-store")
	if actor.Silenced && r.Method == http.MethodGet {
		app.problem(w, r, http.StatusForbidden)
		return
	}
	nodes, err := topics.Nodes(r.Context(), app.store.pool)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	issues := make(map[string]string)
	data := view{
		Kind: "new-topic", Title: "发布主题", User: actor, Nodes: nodes,
		TopicForm: topicForm{Errors: issues},
	}
	site := currentSite(r)
	saved, err := app.store.topicDraft(r.Context(), actor.ID, site.Time)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	suggestions, err := topics.PopularTags(r.Context(), app.store.pool, false, actor.ID)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	data.TopicForm.TagSuggestions = suggestions
	loadAgents := func() bool {
		if site.AIAgents.CanReplyAs(actor.ID) {
			choices, err := aiagents.ReplyChoices(r.Context(), app.store.pool, 0)
			if err != nil {
				app.databaseError(w, r, err)
				return false
			}
			data.TopicForm.Agents = choices
		}
		return true
	}
	if r.Method != http.MethodPost {
		data.TopicForm.Markdown = site.Markdown.Enabled
		data.TopicForm.Submission = newTopicSubmission()
		data.TopicForm.Node = r.URL.Query().Get("node")
		if data.TopicForm.Node == "" && len(nodes) == 1 {
			data.TopicForm.Node = nodes[0].Slug
		}
		if saved.Submission != "" {
			data.TopicForm = saved
			data.TopicForm.Errors = issues
			data.TopicForm.TagSuggestions = suggestions
			if !topicModeAvailable(site, saved.Enhance.Kind) {
				data.TopicForm.Enhance.Kind = ""
			}
		}
		if !loadAgents() {
			return
		}
		if r.Header.Get("Accept") == topicComposerMediaType {
			data.Site = site
			renderPage(w, r, http.StatusOK, "new-topic-form", data)
			return
		}
		app.render(w, r, http.StatusOK, data)
		return
	}
	respondJSON := r.Header.Get("Accept") == "application/json"
	renderErrors := func(status int) {
		if respondJSON {
			writeTopicPublication(w, status, topicPublication{Errors: issues, Submission: data.TopicForm.Submission})
			return
		}
		if loadAgents() {
			app.render(w, r, status, data)
		}
	}
	uploads, uploadIssue, uploadStatus := app.readUploadForm(w, r, false)
	data.TopicForm.Agent = r.PostForm.Get("topic_agent")
	if len(r.PostForm["topic_agent"]) > 1 {
		issues["form"] = "请只选择一个发帖身份。"
	}
	data.TopicForm.Node = r.PostForm.Get("node")
	data.TopicForm.Title = strings.TrimSpace(r.PostForm.Get("title"))
	data.TopicForm.Body, data.TopicForm.Markdown = submittedPostBody(r, false)
	data.TopicForm.Submission = r.PostForm.Get("submission")
	data.TopicForm.TagText = r.PostForm.Get("tags")
	data.TopicForm.Tags, err = parseTopicTags(data.TopicForm.TagText)
	if err != nil {
		issues["tags"] = err.Error()
	}
	if data.TopicForm.Submission == saved.Submission {
		data.TopicForm.Draft = saved.Draft
		if saved.Agent != "" && !r.PostForm.Has("topic_agent") {
			data.TopicForm.Agent = saved.Agent
			issues["form"] = "请确认草稿的发帖身份。"
		}
	}
	data.TopicForm.Draft.Revision, _ = strconv.Atoi(r.PostForm.Get("draft_revision"))
	data.TopicForm.Draft.ScheduleValue = r.PostForm.Get("schedule_at")
	input, config, enhanceErr := readPostEnhanceInput(r.PostForm, site.Time)
	data.TopicForm.Enhance, data.TopicForm.Activity = input, config
	if uploadStatus != 0 {
		issues["form"] = uploadIssue
		if !topicSubmissionPattern.MatchString(data.TopicForm.Submission) {
			data.TopicForm.Submission = newTopicSubmission()
		}
		renderErrors(uploadStatus)
		return
	}
	form := data.TopicForm
	form.uploads = uploads
	form.removeFiles = r.PostForm["remove_draft_file"]
	action := r.PostForm.Get("intent")
	if action != "" && action != "publish" && action != "draft" && action != "schedule" {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	if !topicSubmissionPattern.MatchString(form.Submission) {
		issues["form"] = "表单标识无效，请重新提交。"
		data.TopicForm.Submission = newTopicSubmission()
	}
	if action != "draft" && (form.Node == "" || !hasNode(nodes, form.Node)) {
		issues["node"] = "请选择一个公开节点。"
	}
	if (action != "draft" && form.Title == "") || !validPublishText(form.Title, postTitleLimit, false) {
		issues["title"] = "请输入 1 至 160 个字符的标题。"
	}
	if !validPublishText(form.Body, postBodyLimit, true) {
		issues["body"] = "正文最多 20,000 个字符，且不能包含无效字符。"
	}
	if action != "draft" && enhanceErr == nil {
		if config.Kind != "" && !site.PostEnhanceEnabled {
			enhanceErr = postenhance.ErrDisabled
		} else {
			enhanceErr = config.Validate(site.PostEnhance, site.Points.Enabled)
		}
	}
	if action != "draft" && enhanceErr != nil {
		issues["enhancement"] = enhanceErr.Error()
		if errors.Is(enhanceErr, postenhance.ErrInvalid) && config.Kind == postenhance.Poll && site.PostEnhance.Poll && config.Choices == 1 && config.Hours == 0 && config.Results == "public" {
			issues["enhancement"] = fmt.Sprintf("请填写 2 至 %d 个不重复的投票选项，每个最多 120 个字符。", site.PostEnhance.MaxOptions)
		}
	}
	var scheduledAt *time.Time
	if action == "schedule" {
		scheduledAt, err = readTopicSchedule(site.Time, form.Draft.ScheduleValue)
		if err != nil {
			issues["schedule_at"] = err.Error()
		}
	}
	if action != "draft" && enhanceErr == nil {
		if err := config.ValidateLotteryTime(time.Now(), scheduledAt); err != nil {
			issues["enhancement"] = err.Error()
		}
	}
	if len(issues) > 0 {
		renderErrors(http.StatusUnprocessableEntity)
		return
	}
	var topicID int64
	if action == "draft" || action == "schedule" {
		err = app.store.saveTopicDraft(r.Context(), actor.ID, form, scheduledAt)
	} else {
		topicID, err = app.store.publishTopic(r.Context(), actor.ID, form)
	}
	if err != nil {
		var rate *trustRateError
		var bodyLength *postBodyLengthError
		var titleLength *postTitleLengthError
		switch {
		case errors.Is(err, errContentQueued):
			if respondJSON {
				writeTopicPublication(w, http.StatusAccepted, topicPublication{Queued: errContentQueued.Error()})
			} else {
				app.contentQueued(w, r, actor)
			}
		case errors.As(err, &bodyLength):
			issues["body"] = bodyLength.Error()
			renderErrors(http.StatusUnprocessableEntity)
		case errors.As(err, &titleLength):
			issues["title"] = titleLength.Error()
			renderErrors(http.StatusUnprocessableEntity)
		case errors.Is(err, errSensitiveContent), errors.Is(err, errInvalidFilteredContent), errors.Is(err, errReviewRejected):
			issues["form"] = err.Error()
			if errors.Is(err, errReviewRejected) {
				data.TopicForm.Submission = newTopicSubmission()
				data.TopicForm.Draft = topicDraftState{}
			}
			renderErrors(http.StatusUnprocessableEntity)
		case errors.Is(err, errUploadQuota):
			issues["form"] = err.Error()
			renderErrors(http.StatusTooManyRequests)
		case errors.Is(err, errPostFileLimit), errors.Is(err, errInlineImage):
			issues["form"] = err.Error()
			renderErrors(http.StatusUnprocessableEntity)
		case errors.Is(err, errTopicDraftChanged):
			issues["form"] = err.Error()
			renderErrors(http.StatusConflict)
		case errors.As(err, &rate):
			issues["form"] = rate.message
			renderErrors(http.StatusTooManyRequests)
		case errors.Is(err, aiagents.ErrDisabled), errors.Is(err, errAgentPermission):
			issues["form"] = "当前账号没有切换发帖身份的权限。"
			renderErrors(http.StatusForbidden)
		case errors.Is(err, aiagents.ErrAccount), errors.Is(err, aiagents.ErrJob):
			issues["form"] = "所选账号不可用，请重新选择发帖身份。"
			renderErrors(http.StatusUnprocessableEntity)
		case errors.Is(err, errTrustPermission):
			issues["form"] = "你的账号当前无法发布主题。"
			renderErrors(http.StatusForbidden)
		case errors.Is(err, errNodeUnavailable):
			issues["node"] = "所选节点已不可用，请选择其他公开节点。"
			renderErrors(http.StatusUnprocessableEntity)
		case errors.Is(err, points.ErrInsufficient):
			issues["form"] = err.Error()
			renderErrors(http.StatusUnprocessableEntity)
		case errors.Is(err, postenhance.ErrDisabled), errors.Is(err, postenhance.ErrInvalid), errors.Is(err, postenhance.ErrLotteryTime), errors.Is(err, postenhance.ErrLotteryLimits):
			issues["enhancement"] = err.Error()
			renderErrors(http.StatusUnprocessableEntity)
		case errors.Is(err, errSubmissionTaken):
			issues["form"] = "表单标识已更换，请重新提交。"
			data.TopicForm.Submission = newTopicSubmission()
			renderErrors(http.StatusUnprocessableEntity)
		default:
			recordPublishError(r, issues, err)
			renderErrors(http.StatusServiceUnavailable)
		}
		return
	}
	if topicID == 0 {
		notice := "草稿已保存。"
		if scheduledAt != nil {
			notice = "已设定发布时间。"
		}
		if respondJSON {
			writeTopicPublication(w, http.StatusOK, topicPublication{Notice: notice})
		} else {
			seeOther(w, r, "/topics/new")
		}
		return
	}
	location := site.Links.TopicPath(topicID)
	if respondJSON {
		writeTopicPublication(w, http.StatusCreated, topicPublication{Location: location})
		return
	}
	seeOther(w, r, location)
}

func topicModeAvailable(site siteSettings, kind string) bool {
	if !site.PostEnhanceEnabled {
		return kind == ""
	}
	settings, pointsEnabled := site.PostEnhance, site.Points.Enabled
	switch kind {
	case "":
		return true
	case postenhance.Bounty:
		return settings.Bounty && pointsEnabled
	case postenhance.Poll:
		return settings.Poll
	case postenhance.Lottery:
		return settings.Lottery && pointsEnabled
	case postenhance.Redpacket:
		return settings.Redpacket && pointsEnabled
	default:
		return false
	}
}

func parseTopicTags(raw string) ([]string, error) {
	tags := []string{}
	for _, part := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == '，' }) {
		tag := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(part), "#"))
		if tag == "" || slices.Contains(tags, tag) {
			continue
		}
		if len(tags) == 5 || !validPublishText(tag, 24, false) {
			return nil, errors.New("最多添加 5 个标签，每个标签最多 24 个字符。")
		}
		tags = append(tags, tag)
	}
	return tags, nil
}

const (
	postFormLimit = 256 << 10
	postBodyLimit = 20_000
)

func normalizePostBody(body string) string {
	return strings.TrimSpace(strings.ReplaceAll(body, "\r\n", "\n"))
}

func (app *web) publishError(w http.ResponseWriter, r *http.Request, data view, issues map[string]string, err error) {
	recordPublishError(r, issues, err)
	app.render(w, r, http.StatusServiceUnavailable, data)
}

func recordPublishError(r *http.Request, issues map[string]string, err error) {
	slog.ErrorContext(r.Context(), "forum write", "route", r.Pattern, "error", err)
	issues["form"] = "暂时无法保存，请稍后重新提交。"
}

func validPublishText(value string, limit int, multiline bool) bool {
	return utf8.ValidString(value) && utf8.RuneCountInString(value) <= limit && !strings.ContainsFunc(value, func(r rune) bool {
		return unicode.IsControl(r) && !(multiline && (r == '\n' || r == '\t'))
	})
}

func hasNode(nodes []topics.Node, slug string) bool {
	for _, node := range nodes {
		if node.Slug == slug {
			return true
		}
	}
	return false
}

func newTopicSubmission() string {
	return "topic-" + strings.ToLower(rand.Text())
}

func (s store) publishTopic(ctx context.Context, actorID int64, form topicForm) (int64, error) {
	var topicID int64
	err := s.writeContent(ctx, form.uploads, func(tx pgx.Tx) error {
		if err := lockTopicComposer(ctx, tx, actorID); err != nil {
			return err
		}
		var revision int
		err := tx.QueryRow(ctx, `SELECT revision FROM topic_drafts WHERE author_id = $1 AND submission = $2 FOR UPDATE`, actorID, form.Submission).Scan(&revision)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if errors.Is(err, pgx.ErrNoRows) {
			// A retry may follow a committed publish, including a random author or a removed draft.
			topicID, err = completedTopicSubmission(ctx, tx, actorID, form.Submission)
			if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}
		if revision != form.Draft.Revision {
			return errTopicDraftChanged
		}
		topicID, err = publishComposedTopic(ctx, tx, actorID, form)
		return err
	})
	return topicID, err
}

func completedTopicSubmission(ctx context.Context, tx pgx.Tx, actorID int64, submission string) (int64, error) {
	var topicID int64
	var resolution string
	err := tx.QueryRow(ctx, `SELECT t.id, '' FROM topics t JOIN nodes n ON n.id = t.node_id
		WHERE t.slug = $1 AND t.author_id = $2 AND n.is_public
		UNION ALL
		SELECT 0, COALESCE(resolution, '') FROM content_reviews WHERE submission = $1 AND author_id = $2 AND kind = 'topic'
		UNION ALL
		SELECT j.published_topic_id, j.status FROM ai_agent_jobs j
		WHERE j.request_key=$3 AND j.operator_id=$2
		ORDER BY 1 DESC LIMIT 1`, submission, actorID, aiagents.TopicRequestKey(actorID, submission)).Scan(&topicID, &resolution)
	if err == nil && topicID == 0 {
		if resolution == "rejected" || resolution == "failed" {
			return 0, errReviewRejected
		}
		return 0, errContentQueued
	}
	return topicID, err
}

func publishTopicTx(ctx context.Context, tx pgx.Tx, actorID int64, form topicForm, reviewID int64) (topicID int64, err error) {
	err = func() error {
		settings, err := loadContentWriteSettings(ctx, tx, reviewID)
		if err != nil {
			return err
		}
		uploadOwner := actorID
		if form.aiOperator != 0 {
			uploadOwner = form.aiOperator
			if err := checkAgentTopicOperator(ctx, tx, form.aiOperator, actorID); err != nil {
				return err
			}
		}
		policy, err := lockTrustPolicy(ctx, tx, actorID)
		if err != nil {
			return err
		}
		err = tx.QueryRow(ctx, `SELECT t.id FROM topics t JOIN nodes n ON n.id = t.node_id
			WHERE t.slug = $1 AND t.author_id = $2 AND n.is_public`, form.Submission, actorID).Scan(&topicID)
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if err := policy.checkPublish(ctx, tx, actorID, false); err != nil {
			return err
		}
		var nodeID, postID int64
		nodeID, err = writableNodeID(ctx, tx, form.Node, reviewID)
		if errors.Is(err, pgx.ErrNoRows) {
			return errNodeUnavailable
		}
		if err != nil {
			return err
		}
		var enhanceSettings postenhance.Settings
		if form.Activity.Kind != "" {
			var enabled bool
			enhanceSettings, enabled, err = postenhance.LoadForWrite(ctx, tx)
			if err != nil {
				return err
			}
			if err := form.Activity.Validate(enhanceSettings, enabled); err != nil {
				return err
			}
			if err := form.Activity.ValidateLotteryTime(time.Now(), nil); err != nil {
				return err
			}
		}
		if reviewID == 0 {
			item := reviewPayload{Title: form.Title, Body: form.Body, Markdown: form.Markdown, Node: form.Node, Tags: form.Tags, Activity: form.Activity, AIJob: form.aiJob}
			if err := filterSubmission(ctx, tx, settings, "topic", form.Submission, actorID, 0, &item, form.uploads, uploadOwner); err != nil {
				return err
			}
			form.Title, form.Body = item.Title, item.Body
		}
		err = tx.QueryRow(ctx, `
			INSERT INTO topics (node_id, author_id, slug, title, tags, created_at, last_activity_at)
			VALUES ($1, $2, $3, $4, COALESCE($5::text[], '{}'), statement_timestamp(), statement_timestamp())
			ON CONFLICT (slug) DO NOTHING RETURNING id
		`, nodeID, actorID, form.Submission, form.Title, form.Tags).Scan(&topicID)
		if errors.Is(err, pgx.ErrNoRows) {
			// A concurrent request or retry can reuse the same form's published topic.
			err = tx.QueryRow(ctx, `
				SELECT t.id FROM topics t JOIN nodes n ON n.id = t.node_id
				WHERE t.slug = $1 AND t.author_id = $2 AND n.is_public
			`, form.Submission, actorID).Scan(&topicID)
			if errors.Is(err, pgx.ErrNoRows) {
				return errSubmissionTaken
			}
			return err
		}
		if err != nil {
			return err
		}
		err = tx.QueryRow(ctx, `
			INSERT INTO posts (topic_id, author_id, position, body, body_markdown, public_body, created_at)
			VALUES ($1, $2, 1, $3, $4, $5, (SELECT created_at FROM topics WHERE id = $1)) RETURNING id
		`, topicID, actorID, form.Body, form.Markdown, markdown.PublicProjection(form.Body, form.Markdown)).Scan(&postID)
		if err != nil {
			return err
		}
		if form.aiJob == 0 {
			pointSettings, err := points.LoadSettings(ctx, tx)
			if err != nil {
				return err
			}
			if err := points.ApplyPost(ctx, tx, pointSettings, topicID, postID, actorID, actorID, false); err != nil {
				return err
			}
		}
		if err := saveContentUploads(ctx, tx, form.uploads, uploadOwner, postID, reviewID, form.Body, form.Markdown, false); err != nil {
			return err
		}
		if err := notifyMentions(ctx, tx, postID, actorID, form.Body, form.Markdown, nil); err != nil {
			return err
		}
		if form.Activity.Kind != "" {
			if err := postenhance.Create(ctx, tx, topicID, actorID, form.Activity, enhanceSettings); err != nil {
				return err
			}
			if err := recordForumEvent(ctx, tx, "post_enhancement_created", nodeID, topicID, postID, actorID); err != nil {
				return err
			}
		}
		if err := recordPublishedContent(ctx, tx, "topic_created", nodeID, topicID, postID, actorID, form.aiJob, form.Body, form.Markdown); err != nil {
			return err
		}
		return recordNodeTopicNotice(ctx, tx, "node_new_topic", nodeID, topicID)
	}()
	return topicID, err
}
