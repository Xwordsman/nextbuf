package web

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"nextbuf/internal/plugins/aiagents"
)

var errAgentPermission = errors.New("操作会员已失去虚拟会员回复权限。")

func beginAgentReply(ctx context.Context, tx pgx.Tx, topic lockedTopic, operator int64, form replyForm, result *replyResult) (aiagents.Job, error) {
	settings, err := activeAISettings(ctx, tx)
	if err != nil {
		return aiagents.Job{}, err
	}
	if !settings.CanReplyAs(operator) {
		return aiagents.Job{}, errAgentPermission
	}
	job, err := aiagents.StartReply(ctx, tx, aiagents.Job{
		TopicID: topic.id, Target: form.Target, OperatorID: operator, Body: form.Body,
	}, topic.nodeID, form.Agent, form.Submission)
	if err != nil {
		return job, err
	}
	result.agent = aiagents.ReplyChoice{ID: job.AgentID, Name: job.AgentName, Username: job.AgentUsername}
	switch job.Status {
	case "draft":
		return job, nil
	case "review":
		return job, errContentQueued
	case "failed":
		return job, errReviewRejected
	case "published":
		err = tx.QueryRow(ctx, `SELECT p.id,p.position,t.reply_count FROM posts p JOIN topics t ON t.id=p.topic_id
			WHERE p.id=$1 AND t.id=$2 AND p.author_id=$3`, job.PublishedPostID, topic.id, job.AgentID).
			Scan(&result.postID, &result.position, &result.replyCount)
		return job, err
	default:
		return job, aiagents.ErrJob
	}
}

// Both the operator and the chosen account must be allowed to reply to the original authors.
func checkAgentOperator(ctx context.Context, tx pgx.Tx, operator, agent int64, topic lockedTopic, target int64) error {
	policy, err := lockTrustPolicy(ctx, tx, operator)
	if err != nil {
		return err
	}
	if err := policy.checkPublish(ctx, tx, operator, true); err != nil {
		return err
	}
	var allowed bool
	err = tx.QueryRow(ctx, `SELECT NOT op.is_bot AND bot.is_bot
		AND EXISTS (SELECT FROM posts WHERE topic_id=$3 AND position=1 AND NOT is_hidden AND deleted_at IS NULL AND destroyed_at IS NULL)
		AND NOT EXISTS (SELECT FROM user_blocks WHERE (user_id IN ($1,$2) AND blocked_id IN ($4,$5))
			OR (blocked_id IN ($1,$2) AND user_id IN ($4,$5)))
		FROM users op, users bot WHERE op.id=$1 AND bot.id=$2`, operator, agent, topic.id, topic.authorID, target).Scan(&allowed)
	if err != nil {
		return err
	}
	if !allowed {
		return errTrustPermission
	}
	restricted, err := restrictedPostAuthor(ctx, tx, topic.authorID)
	if restricted {
		return errTrustPermission
	}
	return err
}
