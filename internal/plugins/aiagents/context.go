package aiagents

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"nextbuf/internal/forum/topics"
	"nextbuf/internal/plugins/blackhouse"
	"nextbuf/internal/plugins/markdown"
)

var ErrSkip = errors.New("讨论已不符合自动回复条件。")

type Post struct {
	Position, ReplyTo int
	Speaker, Body     string
}

type Reference struct{ Name, Excerpt string }

type Discussion struct {
	Node, Title     string
	Tags            []string
	Posts           []Post
	References      []Reference
	Target          int
	TriggerBody     string   `json:"-"`
	TriggerMarkdown bool     `json:"-"`
	RepliesToAgent  bool     `json:"-"`
	Activity        string   `json:"-"`
	Recent          []string `json:"-"`
	digests         []string
}

func excerpt(text string, limit int) string {
	chars := []rune(strings.TrimSpace(text))
	if len(chars) <= limit {
		return string(chars)
	}
	return string(chars[:limit*2/3]) + "\n[…]\n" + string(chars[len(chars)-limit/3:])
}

func PublicDiscussion(ctx context.Context, tx pgx.Tx, job Job, account Account, settings Settings) (Discussion, error) {
	var discussion Discussion
	if job.TopicID == 0 {
		err := tx.QueryRow(ctx, `SELECT name FROM nodes WHERE id=$1 AND is_public`, job.NodeID).Scan(&discussion.Node)
		return discussion, targetError(err)
	}
	var nodeID, ownerID int64
	err := tx.QueryRow(ctx, `SELECT n.id,n.name,t.title,t.tags,t.author_id,COALESCE(e.kind,'') FROM topics t JOIN nodes n ON n.id=t.node_id
		LEFT JOIN post_enhancements e ON e.topic_id=t.id
		JOIN posts opening ON opening.topic_id=t.id AND opening.position=1 AND NOT opening.is_hidden
		AND opening.deleted_at IS NULL AND opening.destroyed_at IS NULL
		JOIN users u ON u.id=t.author_id WHERE t.id=$1 AND `+topics.PublicFilter+` AND NOT t.is_locked AND NOT `+blackhouse.RestrictedContent,
		job.TopicID).Scan(&nodeID, &discussion.Node, &discussion.Title, &discussion.Tags, &ownerID, &discussion.Activity)
	if err != nil {
		return discussion, targetError(err)
	}
	discussion.Target = max(1, job.Target)
	var targetAuthor int64
	err = tx.QueryRow(ctx, `SELECT p.author_id,`+topics.PublicPostBody+`,p.body_markdown,
			EXISTS (SELECT 1 FROM posts parent WHERE parent.topic_id=p.topic_id AND parent.position=p.reply_to_position
			AND parent.author_id=$4 AND NOT parent.is_hidden AND parent.deleted_at IS NULL AND parent.destroyed_at IS NULL)
			FROM posts p JOIN users u ON u.id=p.author_id
			WHERE p.topic_id=$1 AND p.position=$2 AND ($3::bigint=0 OR p.id=$3) AND NOT p.is_hidden AND p.deleted_at IS NULL
			AND p.destroyed_at IS NULL AND NOT `+blackhouse.RestrictedContent, job.TopicID, discussion.Target, job.TriggerPostID, account.ID).
		Scan(&targetAuthor, &discussion.TriggerBody, &discussion.TriggerMarkdown, &discussion.RepliesToAgent)
	if err != nil {
		return discussion, targetError(err)
	}
	if job.Kind == "direct" || job.Kind == "warm" {
		if err := mayAutomaticallyReply(ctx, tx, job, account, settings, nodeID, targetAuthor); err != nil {
			return discussion, err
		}
	}
	type sourcePost struct {
		Position, ReplyTo int
		Author            int64
		Body, Digest      string
	}
	// Bounded index scans even for topics with many thousands of replies.
	rows, err := tx.Query(ctx, `WITH RECURSIVE visible AS NOT MATERIALIZED (
		SELECT p.position,COALESCE(p.reply_to_position,0) AS parent,p.author_id,`+topics.PublicPostBody+` AS body
		FROM posts p JOIN users u ON u.id=p.author_id WHERE p.topic_id=$1 AND NOT p.is_hidden
		AND p.deleted_at IS NULL AND p.destroyed_at IS NULL AND NOT `+blackhouse.RestrictedContent+`
	), chain AS (
		SELECT position,parent,1 AS depth FROM visible WHERE position=$2 AND btrim(body)<>''
		UNION ALL SELECT v.position,v.parent,c.depth+1 FROM chain c JOIN visible v ON v.position=c.parent
		WHERE c.depth<5 AND v.position<c.position AND btrim(v.body)<>''
	), chosen AS (
		SELECT 1 UNION SELECT position FROM chain
		UNION (SELECT position FROM visible WHERE author_id=$3 AND btrim(body)<>'' ORDER BY position DESC LIMIT 2)
		UNION (SELECT position FROM visible WHERE btrim(body)<>'' ORDER BY position DESC LIMIT 6)
	) SELECT position,parent,author_id,body,md5(body) FROM visible WHERE position IN (SELECT * FROM chosen)
		AND btrim(body)<>'' ORDER BY position`, job.TopicID, discussion.Target, account.ID)
	if err != nil {
		return discussion, err
	}
	posts, err := pgx.CollectRows(rows, pgx.RowToStructByPos[sourcePost])
	if err != nil {
		return discussion, err
	}
	speakers := map[int64]string{ownerID: "楼主"}
	speakers[account.ID] = "自己"
	if targetAuthor != ownerID && targetAuthor != account.ID {
		speakers[targetAuthor] = "提问者"
	}
	var targetSeen bool
	for _, post := range posts {
		if _, ok := speakers[post.Author]; !ok {
			speakers[post.Author] = fmt.Sprintf("参与者%d", len(speakers))
		}
		limit := 480
		if post.Position == 1 || post.Position == discussion.Target {
			limit = 1600
		}
		targetSeen = targetSeen || post.Position == discussion.Target
		discussion.Posts = append(discussion.Posts, Post{post.Position, post.ReplyTo, speakers[post.Author], excerpt(post.Body, limit)})
		discussion.digests = append(discussion.digests, post.Digest)
	}
	if job.Kind != "manual" && (!targetSeen || posts[0].Position != 1) {
		return discussion, ErrTarget
	}
	if job.Kind == "warm" && len(discussion.matchingKeywords(account)) == 0 {
		return discussion, fmt.Errorf("%w 当前主题与账号领域不匹配。", ErrSkip)
	}
	if containsAny(discussion.Title+discussion.TriggerBody, "社区", "论坛", "本站", "新手", "等级", "注册", "签到", "徽章", "禁言", "发帖", "站规", "权限") {
		var faq, rules string
		if err := tx.QueryRow(ctx, `SELECT community_faq,community_guidelines FROM site_settings WHERE singleton`).Scan(&faq, &rules); err != nil {
			return discussion, err
		}
		for _, doc := range []Reference{{"常见问题 /faq", faq}, {"社区准则 /guidelines", rules}} {
			if public := markdown.PublicProjection(doc.Excerpt, true); public != nil {
				doc.Excerpt = *public
			}
			if strings.TrimSpace(doc.Excerpt) != "" {
				doc.Excerpt = excerpt(doc.Excerpt, 1600)
				discussion.References = append(discussion.References, doc)
			}
		}
	}
	rows, err = tx.Query(ctx, `SELECT left(body,600) FROM ai_agent_jobs WHERE kind<>'manual' AND status='published'
		AND published_at>now()-interval '7 days' ORDER BY published_at DESC LIMIT 30`)
	if err != nil {
		return discussion, err
	}
	discussion.Recent, err = pgx.CollectRows(rows, pgx.RowTo[string])
	return discussion, err
}

func (d Discussion) matchingKeywords(a Account) []string {
	text := strings.ToLower(d.Title + " " + strings.Join(d.Tags, " ") + " " + d.TriggerBody)
	var matches []string
	for _, word := range a.Specialties {
		if strings.Contains(text, strings.ToLower(word)) {
			matches = append(matches, word)
		}
	}
	return matches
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
	if (warm || len(account.NodeIDs) > 0) && !account.UsesNode(nodeID) {
		return fmt.Errorf("%w 主题在账号负责节点之外。", ErrSkip)
	}
	var blocked, answered, quota, validTrigger bool
	err := tx.QueryRow(ctx, `SELECT
		EXISTS (SELECT 1 FROM user_blocks WHERE (user_id,blocked_id) IN (($4,$5),($5,$4))),
		EXISTS (SELECT 1 FROM posts p JOIN users u ON u.id=p.author_id WHERE p.topic_id=$1 AND p.position>1
			AND NOT u.is_bot AND NOT p.is_hidden AND p.deleted_at IS NULL AND p.destroyed_at IS NULL AND NOT `+blackhouse.RestrictedContent+`
			AND ($3 OR p.reply_to_position=$2 AND p.position>$2)),
		(SELECT count(*) FROM ai_agent_jobs WHERE kind<>'manual' AND topic_id=$1 AND id<>$8 AND status IN ('review','published','draft')) >= CASE WHEN $3 THEN 1 ELSE 2 END
		OR (SELECT count(*) FROM ai_agent_jobs WHERE kind<>'manual' AND id<>$8 AND
			(status='published' AND published_at>now()-interval '24 hours' OR status IN ('review','draft') AND updated_at>now()-interval '24 hours')) >= $6,
		EXISTS (SELECT 1 FROM posts p JOIN users u ON u.id=p.author_id WHERE p.id=$7 AND p.topic_id=$1
			AND NOT u.is_bot AND NOT p.is_hidden AND p.deleted_at IS NULL AND p.destroyed_at IS NULL AND NOT `+blackhouse.RestrictedContent+`
			AND p.created_at>now()-interval '48 hours' AND length(btrim(`+topics.PublicPostBody+`))>0)`,
		job.TopicID, job.Target, warm, targetAuthor, account.ID, settings.Daily, job.TriggerPostID, job.ID).
		Scan(&blocked, &answered, &quota, &validTrigger)
	if err != nil {
		return err
	}
	switch {
	case blocked:
		return fmt.Errorf("%w 双方存在屏蔽关系。", ErrSkip)
	case answered:
		return fmt.Errorf("%w 已有会员回复。", ErrSkip)
	case quota:
		return fmt.Errorf("%w 已达到回复额度。", ErrSkip)
	case !validTrigger:
		return fmt.Errorf("%w 触发内容已失效或超过 48 小时。", ErrSkip)
	}
	return nil
}

func (d Discussion) Fingerprint() [32]byte {
	data, _ := json.Marshal(struct {
		Discussion
		Digests []string
	}{d, d.digests})
	return sha256.Sum256(data)
}
