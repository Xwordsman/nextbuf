package topics

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nextbuf/internal/forum/media"
	"nextbuf/internal/plugins/blackhouse"
)

type RelatedTopic struct {
	Group              string
	ID                 int64
	Title              string
	NodeSlug, NodeName string
	Author, Username   string
	CreatedAt          time.Time
	Replies, Likes     int64
	Thumbnail          string
}

func (t RelatedTopic) ReplyCountLabel() string { return compactCount(t.Replies) }
func (t RelatedTopic) LikeCountLabel() string  { return compactCount(t.Likes) }

// Related returns a bounded list for each filter. Community-wide results honor
// the node's home visibility while the current node can recommend its own topics.
func Related(ctx context.Context, pool *pgxpool.Pool, topic Topic, readerID int64, limit int) ([]RelatedTopic, error) {
	rows, err := pool.Query(ctx, `
		WITH candidates AS NOT MATERIALIZED (
			SELECT t.id, t.node_id = $2 AS same_node, COALESCE(t.tags && $3::text[], false) AS shared_tag,
			       t.last_activity_at, n.show_on_home
			FROM topics t JOIN nodes n ON n.id = t.node_id
			WHERE `+PublicFilter+` AND t.id <> $1
			  AND NOT EXISTS (SELECT 1 FROM user_blocks WHERE user_id = $4 AND blocked_id = t.author_id)
			  AND NOT EXISTS (SELECT 1 FROM user_node_blocks WHERE user_id = $4 AND node_id = t.node_id)
			  AND NOT EXISTS (SELECT 1 FROM topic_notification_preferences WHERE user_id = $4 AND topic_id = t.id AND level = 'muted')
		), selected AS (
			(SELECT 'recommended' AS group_name, c.id, c.same_node, c.shared_tag, c.last_activity_at, 0::bigint AS weekly_replies
			 FROM candidates c WHERE c.same_node OR c.show_on_home
			 ORDER BY c.shared_tag DESC, c.same_node DESC, c.last_activity_at DESC, c.id DESC LIMIT $5)
			UNION ALL
			(SELECT 'node', c.id, c.same_node, false, c.last_activity_at, 0::bigint
			 FROM candidates c WHERE c.same_node ORDER BY c.last_activity_at DESC, c.id DESC LIMIT $5)
			UNION ALL
			(SELECT 'weekly', c.id, false, false, c.last_activity_at, count(*) AS weekly_replies
			 FROM candidates c JOIN posts p ON p.topic_id = c.id
			 WHERE c.show_on_home AND c.last_activity_at >= now() - interval '168 hours'
			   AND p.created_at >= now() - interval '168 hours' AND p.position > 1
			   AND NOT p.is_hidden AND p.deleted_at IS NULL AND p.destroyed_at IS NULL
			   AND NOT EXISTS (SELECT 1 FROM user_blocks WHERE user_id = $4 AND blocked_id = p.author_id)
			 GROUP BY c.id, c.last_activity_at
			 ORDER BY weekly_replies DESC, c.last_activity_at DESC, c.id DESC LIMIT $5)
		)
		SELECT s.group_name, t.id, t.title, n.slug, n.name, u.display_name, u.username, t.created_at, t.reply_count,
		       (SELECT count(*) FROM reply_reactions WHERE post_id = p.id AND kind = 'like'),
		       CASE WHEN `+blackhouse.RestrictedContent+` THEN '' ELSE COALESCE(
		           (SELECT NULLIF(i.url, '') FROM topic_images i WHERE i.topic_id = t.id
		            AND (`+PublicPostReference("i.url")+`) ORDER BY i.position LIMIT 1),
		           (SELECT $6::text || f.key FROM uploads f WHERE f.post_id = p.id AND NOT p.is_hidden
		            AND NOT f.is_avatar AND f.delete_after IS NULL AND f.media_type LIKE 'image/%'
		            AND (`+PublicPostReference("$6::text || f.key")+`)
		            ORDER BY f.created_at, f.key LIMIT 1), '') END
		`+Source+firstPostJoin+`
		JOIN selected s ON s.id = t.id
		ORDER BY s.group_name, s.weekly_replies DESC, s.shared_tag DESC, s.same_node DESC, s.last_activity_at DESC, s.id DESC
	`, topic.ID, topic.NodeID, topic.Tags, readerID, limit, media.UploadURLPrefix)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[RelatedTopic])
}
