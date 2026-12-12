package web

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nextbuf/internal/plugins/aiagents"
)

func recordPublishedContent(ctx context.Context, tx pgx.Tx, event string, node, topic, post, author, aiJob int64, body string, markdown bool) error {
	if aiJob != 0 {
		_, err := tx.Exec(ctx, `INSERT INTO forum_events (event_type,node_id,topic_id,post_id,actor_id,source,forum_plugin_id)
			VALUES ($1,$2,$3,$4,$5,'app','ai-agents')`, event, node, topic, post, author)
		return err
	}
	if err := recordForumEvent(ctx, tx, event, node, topic, post, author); err != nil {
		return err
	}
	return aiagents.Enqueue(ctx, tx, post, event == "topic_created", slices.Sorted(maps.Keys(mentionedUsernames(body, markdown))))
}

func RunAIAgents(ctx context.Context, pool *pgxpool.Pool) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		job, err := aiagents.Claim(ctx, pool)
		if err == nil {
			err = runAIAgent(ctx, pool, job)
		}
		if err != nil && !errors.Is(err, pgx.ErrNoRows) && ctx.Err() == nil {
			slog.WarnContext(ctx, "process AI member job", "job", job.ID, "error", err)
		}
		if err == nil {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func runAIAgent(ctx context.Context, pool *pgxpool.Pool, job aiagents.Job) error {
	fingerprint := job.Fingerprint
	if job.Kind != "manual" && len(fingerprint) == 0 {
		model, account, discussion, err := readAIGeneration(ctx, pool, job)
		if err != nil {
			return failAIAgent(ctx, pool, job, err)
		}
		draft, err := model.Generate(ctx, account, job, discussion)
		job.Generation = draft.Report
		if err != nil {
			return failAIAgent(ctx, pool, job, err)
		}
		if draft.Skip {
			return failAIAgent(ctx, pool, job, fmt.Errorf("%w %s", aiagents.ErrSkip, draft.Report.Reason))
		}
		job.Body = draft.Body
		snapshot := discussion.Fingerprint()
		fingerprint = snapshot[:]
	}
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		settings, err := activeAISettings(ctx, tx)
		if err != nil {
			return err
		}
		if err := lockAITarget(ctx, tx, job.TopicID, job.Kind != "manual"); err != nil {
			return err
		}
		if err := aiagents.LockClaim(ctx, tx, job); err != nil {
			return err
		}
		if _, _, err := checkAITarget(ctx, tx, job, settings, fingerprint); err != nil {
			return err
		}
		if job.Kind != "manual" && !settings.AutoPublish && job.Generation.ApprovedBy == 0 {
			return aiagents.SetResult(ctx, tx, job, "draft", "等待管理员确认", 0, 0, fingerprint)
		}
		topicID, postID, err := publishAIAgent(ctx, tx, job, 0, reviewPayload{Markdown: job.Kind == "manual"})
		if errors.Is(err, errContentQueued) {
			return aiagents.SetResult(ctx, tx, job, "review", "待内容审核", 0, 0, fingerprint)
		}
		if err != nil {
			return err
		}
		return aiagents.SetResult(ctx, tx, job, "published", "", postID, topicID, fingerprint)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return failAIAgent(ctx, pool, job, aiagents.ErrTarget)
	}
	if err != nil {
		return failAIAgent(ctx, pool, job, err)
	}
	return nil
}

func activeAISettings(ctx context.Context, tx pgx.Tx) (aiagents.Settings, error) {
	var settings aiagents.Settings
	var open bool
	err := tx.QueryRow(ctx, `SELECT ai_agents_settings,site_open FROM site_settings WHERE singleton FOR SHARE`).Scan(&settings, &open)
	if err == nil && (!settings.Enabled || !open) {
		err = aiagents.ErrDisabled
	}
	return settings, err
}

func readAIGeneration(ctx context.Context, pool *pgxpool.Pool, job aiagents.Job) (aiagents.ModelConnection, aiagents.Account, aiagents.Discussion, error) {
	var model aiagents.ModelConnection
	var account aiagents.Account
	var discussion aiagents.Discussion
	err := pgx.BeginTxFunc(ctx, pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		settings, err := activeAISettings(ctx, tx)
		if err != nil {
			return err
		}
		model, err = aiagents.LoadModel(ctx, tx, settings)
		if err != nil {
			return err
		}
		account, discussion, err = checkAITarget(ctx, tx, job, settings, nil)
		return err
	})
	return model, account, discussion, err
}

func lockAITarget(ctx context.Context, tx pgx.Tx, topicID int64, automatic bool) error {
	if automatic {
		// Serialize automatic quota checks across server instances.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(294618,1)`); err != nil {
			return err
		}
	}
	if topicID != 0 {
		_, err := lockTopicForWrite(ctx, tx, topicID, true)
		return err
	}
	return nil
}

func checkAITarget(ctx context.Context, tx pgx.Tx, job aiagents.Job, settings aiagents.Settings, fingerprint []byte) (aiagents.Account, aiagents.Discussion, error) {
	account, err := aiagents.GetAccount(ctx, tx, job.AgentID)
	if errors.Is(err, pgx.ErrNoRows) {
		err = aiagents.ErrAccount
	}
	if err != nil {
		return account, aiagents.Discussion{}, err
	}
	discussion, err := aiagents.PublicDiscussion(ctx, tx, job, account, settings)
	if err != nil {
		return account, discussion, err
	}
	if job.Kind == "direct" && !discussion.RepliesToAgent && !mentionedUsernames(discussion.TriggerBody, discussion.TriggerMarkdown)[account.Username] {
		return account, discussion, aiagents.ErrSkip
	}
	if fingerprint != nil {
		current := discussion.Fingerprint()
		if !bytes.Equal(fingerprint, current[:]) {
			return account, discussion, fmt.Errorf("%w 公开讨论或参考资料已变化。", aiagents.ErrSkip)
		}
		if job.Kind != "manual" {
			if err := aiagents.ValidateReply(job, account, discussion); err != nil {
				return account, discussion, err
			}
		}
	}
	return account, discussion, nil
}

func finishAgentTopic(ctx context.Context, tx pgx.Tx, job aiagents.Job, topicID int64) error {
	if topicID == 0 {
		return aiagents.SetResult(ctx, tx, job, "review", "待内容审核", 0, 0, nil)
	}
	var postID int64
	if err := tx.QueryRow(ctx, `SELECT id FROM posts WHERE topic_id=$1 AND position=1`, topicID).Scan(&postID); err != nil {
		return err
	}
	return aiagents.SetResult(ctx, tx, job, "published", "", postID, topicID, nil)
}

func publishAIAgent(ctx context.Context, tx pgx.Tx, job aiagents.Job, reviewID int64, content reviewPayload) (topicID, postID int64, err error) {
	submission := aiagents.Submission(job.ID)
	if job.TopicID == 0 {
		var slug string
		err := tx.QueryRow(ctx, `SELECT slug FROM nodes WHERE id=$1 AND is_public FOR SHARE`, job.NodeID).Scan(&slug)
		if err != nil {
			return 0, 0, err
		}
		form := topicForm{Node: slug, Title: job.Title, Body: job.Body, Markdown: content.Markdown,
			Tags: content.Tags, Activity: content.Activity, Submission: submission, aiJob: job.ID}
		if job.Frontend {
			if _, err := aiagents.ChooseReplyAccount(ctx, tx, job.NodeID, strconv.FormatInt(job.AgentID, 10)); err != nil {
				return 0, 0, err
			}
			form.aiOperator = job.OperatorID
		}
		topicID, err = publishTopicTx(ctx, tx, job.AgentID, form, reviewID)
		if err != nil {
			return 0, 0, err
		}
		err = tx.QueryRow(ctx, `SELECT id FROM posts WHERE topic_id=$1 AND position=1`, topicID).Scan(&postID)
		return topicID, postID, err
	}
	form := replyForm{Body: job.Body, Target: job.Target, Markdown: content.Markdown, Submission: submission, aiJob: job.ID}
	if job.Frontend {
		form.aiOperator = job.OperatorID
	}
	result, err := publishReplyTx(ctx, tx, job.TopicID, job.AgentID, form, reviewID)
	return job.TopicID, result.postID, err
}

func failAIAgent(ctx context.Context, pool *pgxpool.Pool, job aiagents.Job, cause error) error {
	status, note, retry := "failed", "发表时发生数据库错误。", true
	var model *aiagents.ModelError
	var rate *trustRateError
	switch {
	case errors.Is(cause, aiagents.ErrSkip):
		status, note, retry = "skipped", cause.Error(), false
	case errors.Is(cause, aiagents.ErrTarget), errors.Is(cause, aiagents.ErrAccount), errors.Is(cause, errTopicLocked), errors.Is(cause, errReplyTarget):
		status, note, retry = "skipped", "主题、楼层或虚拟会员已不可用。", false
	case errors.Is(cause, aiagents.ErrDisabled):
		status, note, retry = "cancelled", "发表前插件或站点已关闭。", false
	case errors.Is(cause, aiagents.ErrModel), errors.Is(cause, errTrustPermission), errors.Is(cause, errSensitiveContent),
		errors.Is(cause, errInvalidFilteredContent), errors.Is(cause, errReviewRejected), errors.As(cause, &rate):
		note, retry = cause.Error(), false
	case errors.As(cause, &model):
		note, retry = model.Error(), model.Retry
	default:
		slog.WarnContext(ctx, "publish as AI member", "job", job.ID, "error", cause)
	}
	return aiagents.FailAttempt(ctx, pool, job, status, note, retry)
}
