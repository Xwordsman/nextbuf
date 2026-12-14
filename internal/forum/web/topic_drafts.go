package web

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nextbuf/internal/forum/media"
	"nextbuf/internal/forum/points"
	"nextbuf/internal/plugins/aiagents"
	"nextbuf/internal/plugins/postenhance"
)

const topicScheduleLayout = "2006-01-02T15:04"

var errTopicDraftChanged = errors.New("草稿已在其他窗口更新，或已发布。请重新打开发帖窗口后再提交。")

type topicDraftState struct {
	Revision      int
	ScheduledAt   *time.Time
	ScheduleValue string
	Failure       string
	Files         []media.Attachment
}

type topicDraftPayload struct {
	Agent             string `json:",omitempty"`
	Node, Title, Body string
	Tags              []string
	Markdown          bool
	Enhance           postEnhanceInput
	Activity          postenhance.Config
}

func (s store) topicDraft(ctx context.Context, author int64, siteTime timeSettings) (topicForm, error) {
	var form topicForm
	var payload topicDraftPayload
	draft := &form.Draft
	err := s.pool.QueryRow(ctx, `SELECT d.submission, d.revision, d.scheduled_at, d.failure, d.payload,
		COALESCE((SELECT jsonb_agg(jsonb_build_object('key', u.key, 'name', u.original_name, 'media_type', u.media_type)
			ORDER BY u.created_at, u.key) FROM uploads u WHERE u.topic_draft = d.submission AND NOT u.inline_image), '[]')
		FROM topic_drafts d WHERE d.author_id = $1`, author).
		Scan(&form.Submission, &draft.Revision, &draft.ScheduledAt, &draft.Failure, &payload, &draft.Files)
	if errors.Is(err, pgx.ErrNoRows) {
		return form, nil
	}
	if err != nil {
		return form, err
	}
	if draft.ScheduledAt != nil {
		draft.ScheduleValue = siteTime.local(*draft.ScheduledAt).Format(topicScheduleLayout)
	}
	form.Node, form.Title, form.Body, form.Agent = payload.Node, payload.Title, payload.Body, payload.Agent
	form.Tags, form.TagText = payload.Tags, strings.Join(payload.Tags, ", ")
	form.Markdown, form.Enhance = payload.Markdown, payload.Enhance
	return form, nil
}

func readTopicSchedule(siteTime timeSettings, value string) (*time.Time, error) {
	now := time.Now()
	when, err := time.ParseInLocation(topicScheduleLayout, value, siteTime.local(now).Location())
	if err != nil || when.Format(topicScheduleLayout) != value || !when.After(now) {
		return nil, errors.New("请选择站点时区内有效且晚于现在的时间。")
	}
	return &when, nil
}

func lockTopicComposer(ctx context.Context, tx pgx.Tx, author int64) error {
	// Serialize the first save with a publish even before a draft row exists.
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('topic-draft:' || $1::bigint::text, 0))`, author)
	return err
}

func (s store) saveTopicDraft(ctx context.Context, author int64, form topicForm, scheduledAt *time.Time) error {
	return s.writeWithUploads(ctx, form.uploads, func(tx pgx.Tx) error {
		if err := lockTopicComposer(ctx, tx, author); err != nil {
			return err
		}
		if form.Agent != "" {
			nodeID, err := agentTopicNode(ctx, tx, author, form.Node)
			if err != nil {
				return err
			}
			if _, err := aiagents.ChooseReplyAccount(ctx, tx, nodeID, form.Agent); err != nil {
				return err
			}
		}
		payload := topicDraftPayload{Node: form.Node, Title: form.Title, Body: form.Body, Tags: form.Tags, Agent: form.Agent,
			Markdown: form.Markdown, Enhance: form.Enhance, Activity: form.Activity}
		if scheduledAt != nil {
			settings, err := loadContentWriteSettings(ctx, tx, 0)
			if err != nil {
				return err
			}
			title, body := form.Title, form.Body
			if _, err := settings.security.filterContent(&title, &body, settings.posting.TopicMinLength, settings.posting.TitleMinLength, form.Markdown); err != nil {
				return err
			}
		}
		var revision int
		var err error
		if form.Draft.Revision == 0 {
			err = tx.QueryRow(ctx, `INSERT INTO topic_drafts (author_id, submission, payload, scheduled_at)
				SELECT $1, $2, $3, $4 WHERE NOT EXISTS (SELECT 1 FROM topics WHERE slug = $2)
				AND NOT EXISTS (SELECT 1 FROM content_reviews WHERE author_id = $1 AND submission = $2 AND kind = 'topic')
				AND NOT EXISTS (SELECT 1 FROM ai_agent_jobs WHERE request_key = $5)
				ON CONFLICT DO NOTHING RETURNING revision`, author, form.Submission, payload, scheduledAt, aiagents.TopicRequestKey(author, form.Submission)).Scan(&revision)
		} else {
			err = tx.QueryRow(ctx, `UPDATE topic_drafts SET payload = $4, scheduled_at = $5, retry_at = NULL, failure = '', revision = revision + 1
				WHERE author_id = $1 AND submission = $2 AND revision = $3 RETURNING revision`,
				author, form.Submission, form.Draft.Revision, payload, scheduledAt).Scan(&revision)
		}
		if errors.Is(err, pgx.ErrNoRows) {
			return errTopicDraftChanged
		}
		if err != nil {
			return err
		}
		form.Draft.Revision = revision
		if err := checkTopicDraftUploads(ctx, tx, author, form); err != nil {
			return err
		}
		return saveUploads(ctx, tx, form.uploads, author, nil, nil, form.Submission)
	})
}

func checkTopicDraftUploads(ctx context.Context, tx pgx.Tx, author int64, form topicForm) error {
	if len(form.removeFiles) != 0 {
		if _, err := tx.Exec(ctx, `UPDATE uploads SET topic_draft = NULL, delete_after = statement_timestamp()
			WHERE topic_draft = $1 AND owner_id = $2 AND NOT inline_image AND key = ANY($3)`, form.Submission, author, form.removeFiles); err != nil {
			return err
		}
	}
	if form.Draft.Revision == 0 {
		return nil
	}
	if err := (uploadTarget{draft: form.Submission}).syncImages(ctx, tx, author, form.Body, form.Markdown, true); err != nil {
		return err
	}
	var limit, saved int
	err := tx.QueryRow(ctx, `SELECT COALESCE((upload_settings->>'post_limit')::int, $3),
		(SELECT count(*) FROM uploads WHERE topic_draft = $1 AND owner_id = $2) FROM site_settings WHERE singleton FOR SHARE`,
		form.Submission, author, maxPostFiles).Scan(&limit, &saved)
	if err == nil && saved+len(form.uploads) > limit {
		return errPostFileLimit
	}
	return err
}

func publishComposedTopic(ctx context.Context, tx pgx.Tx, author int64, form topicForm) (int64, error) {
	if err := checkTopicDraftUploads(ctx, tx, author, form); err != nil {
		return 0, err
	}
	if form.Draft.Revision > 0 {
		// Reclaim the draft images against the filtered body in this transaction.
		if _, err := tx.Exec(ctx, `UPDATE uploads SET topic_draft = NULL, delete_after = statement_timestamp() + interval '24 hours'
			WHERE inline_image AND topic_draft = $1 AND owner_id = $2`, form.Submission, author); err != nil {
			return 0, err
		}
	}
	var job aiagents.Job
	publisher, submission := author, form.Submission
	if form.Agent != "" {
		nodeID, err := agentTopicNode(ctx, tx, author, form.Node)
		if err != nil {
			return 0, err
		}
		job, err = aiagents.StartTopic(ctx, tx, aiagents.Job{
			NodeID: nodeID, OperatorID: author, Title: form.Title, Body: form.Body,
		}, form.Agent, submission)
		if err != nil {
			return 0, err
		}
		publisher, form.Submission = job.AgentID, aiagents.Submission(job.ID)
		form.aiJob, form.aiOperator = job.ID, author
	}
	id, err := publishTopicTx(ctx, tx, publisher, form, 0)
	if err != nil && !errors.Is(err, errContentQueued) {
		return 0, err
	}
	if job.ID != 0 {
		if saveErr := finishAgentTopic(ctx, tx, job, id); saveErr != nil {
			return 0, saveErr
		}
	}
	if form.Draft.Revision == 0 {
		return id, err
	}
	_, moveErr := tx.Exec(ctx, `UPDATE uploads SET topic_draft = NULL,
		post_id = (SELECT id FROM posts WHERE topic_id = $3 AND position = 1),
		content_review_id = (SELECT id FROM content_reviews WHERE $3 = 0 AND author_id = $4 AND kind = 'topic' AND submission = $5)
		WHERE topic_draft = $1 AND owner_id = $2`, submission, author, id, publisher, form.Submission)
	if moveErr != nil {
		return 0, moveErr
	}
	if _, deleteErr := tx.Exec(ctx, `DELETE FROM topic_drafts WHERE submission = $1 AND author_id = $2`, submission, author); deleteErr != nil {
		return 0, deleteErr
	}
	return id, err
}

// RunScheduledTopics processes due drafts using the normal publication transaction.
func RunScheduledTopics(ctx context.Context, pool *pgxpool.Pool) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		for range 10 {
			jobCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			found, err := publishDueTopic(jobCtx, pool)
			cancel()
			if err != nil && ctx.Err() == nil {
				slog.WarnContext(ctx, "publish scheduled topic", "error", err)
			}
			if !found || err != nil {
				break
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func publishDueTopic(ctx context.Context, pool *pgxpool.Pool) (bool, error) {
	var found bool
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		var author int64
		var form topicForm
		var payload topicDraftPayload
		err := tx.QueryRow(ctx, `SELECT author_id, submission, revision, payload FROM topic_drafts
			WHERE scheduled_at <= statement_timestamp() AND (retry_at IS NULL OR retry_at <= statement_timestamp())
			AND EXISTS (SELECT 1 FROM site_settings WHERE singleton AND site_open)
			ORDER BY scheduled_at LIMIT 1 FOR UPDATE SKIP LOCKED`).Scan(&author, &form.Submission, &form.Draft.Revision, &payload)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		var open bool
		if err := tx.QueryRow(ctx, `SELECT site_open FROM site_settings WHERE singleton FOR SHARE`).Scan(&open); err != nil || !open {
			return err
		}
		found = true
		form.Node, form.Title, form.Body, form.Agent = payload.Node, payload.Title, payload.Body, payload.Agent
		form.Tags, form.Markdown, form.Activity = payload.Tags, payload.Markdown, payload.Activity
		err = pgx.BeginFunc(ctx, tx, func(write pgx.Tx) error {
			_, err := publishComposedTopic(ctx, write, author, form)
			if errors.Is(err, errContentQueued) {
				return nil
			}
			return err
		})
		if err == nil {
			return nil
		}
		if message := scheduledTopicFailure(err); message != "" {
			_, err = tx.Exec(ctx, `UPDATE topic_drafts SET scheduled_at = NULL, retry_at = NULL, failure = $2 WHERE author_id = $1`, author, message)
			return err
		}
		_, updateErr := tx.Exec(ctx, `UPDATE topic_drafts SET retry_at = statement_timestamp() + interval '1 minute' WHERE author_id = $1`, author)
		if updateErr == nil {
			slog.WarnContext(ctx, "retry scheduled topic", "author", author, "error", err)
		}
		return updateErr
	})
	return found, err
}

func scheduledTopicFailure(err error) string {
	var rate *trustRateError
	var body *postBodyLengthError
	var title *postTitleLengthError
	switch {
	case errors.Is(err, aiagents.ErrDisabled), errors.Is(err, errAgentPermission):
		return "发帖授权已失效，请重新选择发帖身份。"
	case errors.Is(err, aiagents.ErrAccount), errors.Is(err, aiagents.ErrJob):
		return "所选账号不可用，请重新选择发帖身份。"
	case errors.Is(err, errNodeUnavailable):
		return "所选节点已不可用，请选择其他节点后重试。"
	case errors.Is(err, errTrustPermission):
		return "你的账号当前无法发布主题。"
	case errors.Is(err, errSubmissionTaken):
		return "发布标识已被占用。"
	case errors.As(err, &rate), errors.As(err, &body), errors.As(err, &title), errors.Is(err, errPostFileLimit), errors.Is(err, errInlineImage),
		errors.Is(err, errSensitiveContent), errors.Is(err, errInvalidFilteredContent), errors.Is(err, errReviewRejected),
		errors.Is(err, points.ErrInsufficient), errors.Is(err, postenhance.ErrDisabled),
		errors.Is(err, postenhance.ErrInvalid), errors.Is(err, postenhance.ErrLotteryTime), errors.Is(err, postenhance.ErrLotteryLimits):
		return err.Error()
	default:
		return ""
	}
}
