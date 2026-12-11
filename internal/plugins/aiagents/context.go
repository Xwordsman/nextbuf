package aiagents

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"

	"nextbuf/internal/forum/topics"
	"nextbuf/internal/plugins/blackhouse"
)

var ErrSkip = errors.New("讨论已不符合自动回复条件。")

func PublicDiscussion(ctx context.Context, tx pgx.Tx, job Job, account Account, settings Settings) (Discussion, error) {
	var discussion Discussion
	if job.TopicID == 0 {
		err := tx.QueryRow(ctx, `SELECT name FROM nodes WHERE id=$1 AND is_public`, job.NodeID).Scan(&discussion.Node)
		return discussion, targetError(err)
	}
	var nodeID int64
	err := tx.QueryRow(ctx, `SELECT n.id,n.name,t.title FROM topics t JOIN nodes n ON n.id=t.node_id
		JOIN posts opening ON opening.topic_id=t.id AND opening.position=1 AND NOT opening.is_hidden
		AND opening.deleted_at IS NULL AND opening.destroyed_at IS NULL
		JOIN users u ON u.id=t.author_id WHERE t.id=$1 AND `+topics.PublicFilter+` AND NOT t.is_locked AND NOT `+blackhouse.RestrictedContent,
		job.TopicID).Scan(&nodeID, &discussion.Node, &discussion.Title)
	if err != nil {
		return discussion, targetError(err)
	}
	if job.Kind == "manual" && job.Target == 0 {
		// A general reply still needs a visible first post for context.
		job.Target = 1
	}
	var targetAuthor int64
	if job.Target > 0 {
		err = tx.QueryRow(ctx, `SELECT p.author_id,`+topics.PublicPostBody+`,p.body_markdown,
			EXISTS (SELECT 1 FROM posts parent WHERE parent.topic_id=p.topic_id AND parent.position=p.reply_to_position
			AND parent.author_id=$4 AND NOT parent.is_hidden AND parent.deleted_at IS NULL AND parent.destroyed_at IS NULL)
			FROM posts p JOIN users u ON u.id=p.author_id
			WHERE p.topic_id=$1 AND p.position=$2 AND ($3::bigint=0 OR p.id=$3) AND NOT p.is_hidden AND p.deleted_at IS NULL
			AND p.destroyed_at IS NULL AND NOT `+blackhouse.RestrictedContent, job.TopicID, job.Target, job.TriggerPostID, account.ID).
			Scan(&targetAuthor, &discussion.TriggerBody, &discussion.TriggerMarkdown, &discussion.RepliesToAgent)
		if err != nil {
			return discussion, targetError(err)
		}
	}
	if job.Kind != "manual" {
		if err := mayAutomaticallyReply(ctx, tx, job, account, settings, nodeID, targetAuthor); err != nil {
			return discussion, err
		}
	}
	type sourcePost struct {
		Position     int
		Body, Digest string
	}
	rows, err := tx.Query(ctx, `SELECT p.position,left(body.public,1400),md5(body.public) FROM posts p
		JOIN users u ON u.id=p.author_id CROSS JOIN LATERAL (SELECT `+topics.PublicPostBody+` AS public) body
		WHERE p.topic_id=$1 AND NOT p.is_hidden AND p.deleted_at IS NULL AND p.destroyed_at IS NULL
		AND length(btrim(body.public))>0 AND NOT `+blackhouse.RestrictedContent+`
		ORDER BY (p.position=1) DESC,(p.position=$2) DESC,p.position DESC LIMIT 8`,
		job.TopicID, job.Target)
	if err != nil {
		return discussion, err
	}
	posts, err := pgx.CollectRows(rows, pgx.RowToStructByPos[sourcePost])
	for _, post := range posts {
		discussion.Posts = append(discussion.Posts, Post{Position: post.Position, Body: post.Body})
		discussion.digests = append(discussion.digests, post.Digest)
	}
	if err == nil && job.Kind != "manual" {
		opening, target := false, job.Kind == "warm"
		for _, post := range discussion.Posts {
			opening = opening || post.Position == 1
			target = target || post.Position == job.Target
		}
		if !opening || !target {
			err = ErrSkip
		}
	}
	return discussion, err
}

func targetError(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrTarget
	}
	return err
}

func mayAutomaticallyReply(ctx context.Context, tx pgx.Tx, job Job, account Account, settings Settings, nodeID, targetAuthor int64) error {
	warm := job.Kind == "warm"
	if warm && !settings.Warm || !warm && !settings.Direct || settings.Daily < 1 {
		return ErrSkip
	}
	allowedNode := len(account.NodeIDs) == 0 && !warm
	for _, id := range account.NodeIDs {
		allowedNode = allowedNode || id == nodeID
	}
	if !allowedNode {
		return ErrSkip
	}
	var blocked, answered, quota, validTrigger bool
	err := tx.QueryRow(ctx, `SELECT
		EXISTS (SELECT 1 FROM user_blocks WHERE (user_id,blocked_id) IN (($4,$5),($5,$4))),
		EXISTS (SELECT 1 FROM posts p JOIN users u ON u.id=p.author_id WHERE p.topic_id=$1 AND p.position>1
			AND NOT u.is_bot AND NOT p.is_hidden AND p.deleted_at IS NULL AND p.destroyed_at IS NULL AND NOT `+blackhouse.RestrictedContent+`
			AND ($3 OR p.reply_to_position=$2 AND p.position>$2)),
		(SELECT count(*) FROM ai_agent_jobs WHERE kind<>'manual' AND topic_id=$1 AND id<>$8 AND status IN ('review','published')) >= CASE WHEN $3 THEN 1 ELSE 2 END
		OR (SELECT count(*) FROM ai_agent_jobs WHERE kind<>'manual' AND id<>$8 AND
			(status='published' AND published_at>now()-interval '24 hours' OR status='review' AND updated_at>now()-interval '24 hours')) >= $6,
		EXISTS (SELECT 1 FROM posts p JOIN users u ON u.id=p.author_id WHERE p.id=$7 AND p.topic_id=$1
			AND NOT u.is_bot AND NOT p.is_hidden AND p.deleted_at IS NULL AND p.destroyed_at IS NULL AND NOT `+blackhouse.RestrictedContent+`
			AND p.created_at>now()-interval '48 hours' AND length(btrim(`+topics.PublicPostBody+`))>0)`,
		job.TopicID, job.Target, warm, targetAuthor, account.ID, settings.Daily, job.TriggerPostID, job.ID).
		Scan(&blocked, &answered, &quota, &validTrigger)
	if err == nil && (blocked || answered || quota || !validTrigger) {
		err = ErrSkip
	}
	return err
}

func (d Discussion) Fingerprint() [32]byte {
	data, _ := json.Marshal(struct {
		Discussion
		Digests []string
	}{d, d.digests})
	return sha256.Sum256(data)
}

func Duplicate(d Discussion, body string) bool {
	normalize := func(value string) string { return strings.ToLower(strings.Join(strings.Fields(value), "")) }
	value := normalize(body)
	for _, post := range d.Posts {
		if normalize(post.Body) == value {
			return true
		}
	}
	return false
}
