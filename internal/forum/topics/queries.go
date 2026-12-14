package topics

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nextbuf/internal/forum/media"
	"nextbuf/internal/plugins/blackhouse"
	"nextbuf/internal/plugins/markdown"
)

const PageSize = 10
const PostPageSize = 6
const NodeLogoURLPrefix = "/assets/node-logos/"

func NodeLogoURL(id int64) string {
	return NodeLogoURLPrefix + strconv.FormatInt(id, 10)
}

type Node struct {
	Slug         string
	Name         string
	Description  string
	TopicCount   int64
	Category     string
	CategorySlug string
	Official     bool
	LogoID       int64
}

type NodeSummary struct {
	Description                string
	Topics, Replies, NewTopics int64
	Official                   bool
}

type Topic struct {
	ID                int64
	NodeID            int64
	Title             string
	NodeSlug          string
	NodeName          string
	Author            string
	Username          string
	CreatedAt         time.Time
	LastActivityAt    time.Time
	ReplyCount        int
	ViewCount         int64
	Featured          bool
	Tags              []string
	Preview           string
	Participants      []topicParticipant
	OtherParticipants int64
	Images            []topicImage
	Locked            bool
	Hidden            bool
	Deleted           bool
	Pinned            bool
	NodePinned        bool
	Highlighted       bool
	HighlightColor    string
	HighlightBold     bool
	AuthorTitle       string
	AuthorTitleStyle  string
	LastReplyAt       *time.Time
	LastReplyAuthor   string
	LastReplyUsername string
	AvatarKey         string
	MatchedReply      int
	AuthorRestriction blackhouse.Restriction
	RestrictionEnds   *time.Time `json:"-"`
}

type topicParticipant struct {
	Name      string `json:"name"`
	Username  string `json:"username"`
	AvatarKey string `json:"avatar_key"`
}

type topicImage struct {
	URL     string `json:"url"`
	Caption string `json:"caption"`
}

type Post struct {
	Position          int
	Body              string
	Markdown          bool
	Author            string
	Username          string
	CreatedAt         time.Time
	AuthorID          int64
	Hidden            bool
	Deleted           bool
	Destroyed         bool
	Revision          int
	Target            int
	FloorRoot         int
	RootFloorNumber   int
	ContextOnly       bool
	LotteryReply      bool
	Blocked           bool
	Likes             int64
	Liked             bool
	Dislikes          int64
	Disliked          bool
	Saved             bool
	PendingReports    bool
	Read              bool
	AvatarKey         string
	AuthorTitle       string
	AuthorTitleStyle  string
	Uploads           []media.Attachment
	AuthorRestriction blackhouse.Restriction
	RestrictionEnds   *time.Time `json:"-"`
}

type Timeline struct {
	Position  int
	CreatedAt *time.Time
	Count     int
}

type ReplyQuote struct {
	Position               int
	Username, Author, Body string
	Markdown               bool
	AuthorRestriction      blackhouse.Restriction
	LotteryReply           bool
}

type Cursor struct {
	Time    time.Time
	ID      int64
	Replies *int
}

type Reader struct {
	ID               int64
	Admin, PatrolAll bool
	PatrolNodes      []int64
}

const (
	SearchTitleOnly = "title"
	SearchTitleBody = "title-body"
	SearchAllPosts  = "all-posts"
)

func Nodes(ctx context.Context, pool *pgxpool.Pool) ([]Node, error) {
	rows, err := pool.Query(ctx, `
		SELECT n.slug, n.name, n.description, count(t.id), c.name, c.slug, n.is_official,
			CASE WHEN n.logo_png IS NOT NULL THEN n.id ELSE 0 END
		FROM nodes n JOIN node_categories c ON c.id = n.category_id
		LEFT JOIN topics t ON t.node_id = n.id AND NOT t.is_hidden AND t.deleted_at IS NULL
		WHERE n.is_public GROUP BY n.id, c.id ORDER BY n.sort_order, n.id
	`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Node])
}

func SummarizeNode(ctx context.Context, pool *pgxpool.Pool, nodeID int64, zone string) (NodeSummary, error) {
	var summary NodeSummary
	err := pool.QueryRow(ctx, `
		SELECT n.description, count(t.id), COALESCE(sum(t.reply_count), 0),
		       count(t.id) FILTER (WHERE t.created_at >= date_trunc('day', now(), $2)), n.is_official
		FROM nodes n LEFT JOIN topics t ON t.node_id = n.id AND NOT t.is_hidden AND t.deleted_at IS NULL
		WHERE n.id = $1 AND n.is_public
		GROUP BY n.id
	`, nodeID, zone).Scan(&summary.Description, &summary.Topics, &summary.Replies, &summary.NewTopics, &summary.Official)
	return summary, err
}

const topicColumns = `
	SELECT t.id, t.node_id, t.title, n.slug, n.name, u.display_name, u.username, t.created_at,
	       t.last_activity_at, t.reply_count, t.view_count, t.is_featured, t.tags, `

const Source = `
	FROM topics t
	JOIN nodes n ON n.id = t.node_id
	JOIN users u ON u.id = t.author_id
`

const topicStateColumns = `, t.is_locked, t.is_hidden, t.deleted_at IS NOT NULL, t.is_pinned, t.is_node_pinned, t.is_highlighted,
	t.highlight_color, t.highlight_bold`
const topicListTitleColumns = `, CASE WHEN u.show_profile_title THEN u.profile_title ELSE '' END, ''`

const emptyLastReplyColumns = `, NULL::timestamptz, '', '', COALESCE(u.avatar_key, ''), 0`

const authorRestrictionColumns = `, ` + blackhouse.ContentRestriction + `, ` + blackhouse.ContentRestrictionEnd
const topicSummaryTail = `, '[]'::jsonb, 0, '[]'::jsonb` + topicStateColumns + topicListTitleColumns + emptyLastReplyColumns + authorRestrictionColumns + Source
const topicSummary = topicColumns + `''` + topicSummaryTail

const PublicFilter = `n.is_public AND NOT t.is_hidden AND t.deleted_at IS NULL`

const firstPostJoin = ` LEFT JOIN posts p ON p.topic_id = t.id AND p.position = 1 `

// A missing projection on a Markdown body with visibility syntax can occur on an external import.
// Keep its excerpt private until the projection is available.
const PublicPostBody = `CASE WHEN p.body_markdown THEN COALESCE(p.public_body, CASE WHEN p.body ~ '` + markdown.VisibilityOpenPattern + `' THEN '' ELSE p.body END) ELSE p.body END`
const publicReplyBody = `CASE WHEN r.body_markdown THEN COALESCE(r.public_body, CASE WHEN r.body ~ '` + markdown.VisibilityOpenPattern + `' THEN '' ELSE r.body END) ELSE r.body END`

func PublicPostReference(reference string) string {
	return `NOT p.body_markdown OR (` + PublicPostBody + `) = p.body OR strpos(` + PublicPostBody + `, ` + reference + `) > 0`
}

const firstPostPreview = `CASE WHEN ` + blackhouse.RestrictedContent + ` THEN '' ELSE COALESCE(left(` + PublicPostBody + `, 241), '') END`

func HomeAnnouncements(ctx context.Context, pool *pgxpool.Pool, readerID int64) ([]Topic, error) {
	rows, err := pool.Query(ctx, topicColumns+firstPostPreview+topicSummaryTail+firstPostJoin+` WHERE `+PublicFilter+`
		AND t.home_announced_at IS NOT NULL AND n.show_on_home
		AND NOT EXISTS (SELECT 1 FROM user_node_blocks WHERE user_id = $1 AND node_id = t.node_id)
		AND NOT EXISTS (SELECT 1 FROM topic_notification_preferences WHERE user_id = $1 AND topic_id = t.id AND level = 'muted')
		ORDER BY t.home_announced_at DESC, t.id DESC LIMIT 3`, readerID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Topic])
}

const searchTitleMatch = `strpos(lower(t.title), lower($2)) > 0`
const rankedActivity = `COALESCE(t.feed_rank_at, t.last_activity_at)`

const searchFirstPostMatch = `(NOT p.is_hidden AND NOT ` + blackhouse.RestrictedContent + ` AND strpos(lower(` + PublicPostBody + `), lower($2)) > 0)`
const searchReplyMatch = `r.topic_id = t.id AND r.position > 1 AND NOT r.is_hidden
	AND NOT ` + blackhouse.RestrictedContent + `
	AND NOT EXISTS (SELECT 1 FROM user_blocks WHERE user_id = $4 AND blocked_id = r.author_id)
	AND r.deleted_at IS NULL AND r.destroyed_at IS NULL
	AND strpos(lower(` + publicReplyBody + `), lower($2)) > 0`

type FeedFilter struct {
	Node, Search, Tag, Order, Scope string
	EnhancementKind                 string
	ReaderID                        int64
	AuthorID                        int64
	Home                            bool
}

func (f FeedFilter) pinSortExpression() string {
	if f.Search != "" || f.Tag != "" || f.EnhancementKind != "" || (f.Order != "" && f.Order != "newest") {
		return ""
	}
	if f.Node != "" {
		return "(t.is_pinned OR t.is_node_pinned)"
	}
	if f.Home {
		return "t.is_pinned"
	}
	return ""
}

func (f FeedFilter) topicQuery() (string, []string, []any) {
	args := []any{f.Node, f.Search, f.Tag}
	source := ` FROM topics t JOIN nodes n ON n.id = t.node_id `
	match := `($2 = '' OR ` + searchTitleMatch
	if f.Scope == SearchTitleBody || f.Scope == SearchAllPosts {
		source += ` JOIN users u ON u.id = t.author_id ` + firstPostJoin
		match += ` OR ` + searchFirstPostMatch
	}
	if f.Scope == SearchAllPosts {
		args = append(args, f.ReaderID)
		match += ` OR EXISTS (SELECT 1 FROM posts r JOIN users u ON u.id = r.author_id WHERE ` + searchReplyMatch + `)`
	}
	filter := source + ` WHERE ` + PublicFilter + ` AND ($1 = '' OR n.slug = $1)
		  AND ` + match + `) AND ($3 = '' OR $3 = ANY(t.tags))`
	if f.Home {
		filter += ` AND n.show_on_home`
	}
	if f.ReaderID != 0 && f.Node == "" {
		args = append(args, f.ReaderID)
		filter += fmt.Sprintf(` AND NOT EXISTS (SELECT 1 FROM user_node_blocks WHERE user_id = $%d AND node_id = t.node_id)`, len(args))
	}
	if f.ReaderID != 0 {
		args = append(args, f.ReaderID)
		filter += fmt.Sprintf(` AND NOT EXISTS (SELECT 1 FROM topic_notification_preferences WHERE user_id = $%d AND topic_id = t.id AND level = 'muted')`, len(args))
	}
	if f.AuthorID != 0 {
		args = append(args, f.AuthorID)
		filter += fmt.Sprintf(` AND t.author_id = $%d`, len(args))
	}
	if f.EnhancementKind != "" {
		args = append(args, f.EnhancementKind)
		filter += fmt.Sprintf(` AND EXISTS (SELECT 1 FROM post_enhancements e WHERE e.topic_id = t.id AND e.kind = $%d)`, len(args))
	}
	columns := []string{"t.last_activity_at", "t.id"}
	switch f.Order {
	case "newest":
		columns[0] = "t.created_at"
	case "hot":
		columns = append([]string{"t.reply_count"}, columns...)
		filter += ` AND t.reply_count > 0`
	case "featured":
		filter += ` AND t.is_featured`
	case "":
		if f.Search == "" && f.Tag == "" {
			columns[0] = rankedActivity
		}
	}
	if pin := f.pinSortExpression(); pin != "" {
		columns = append([]string{pin}, columns...)
	}
	return filter, columns, args
}

func List(ctx context.Context, db interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, feed FeedFilter, pageSize, offset int64) ([]Topic, error) {
	filter, columns, args := feed.topicQuery()
	ordering := " ORDER BY " + strings.Join(columns, " DESC, ") + " DESC"
	matchedReply := `0`
	if feed.Scope == SearchAllPosts {
		matchedReply = `CASE WHEN ` + searchTitleMatch + ` OR ` + searchFirstPostMatch + `
			THEN 0 ELSE COALESCE((SELECT r.position FROM posts r JOIN users u ON u.id = r.author_id WHERE ` + searchReplyMatch + ` ORDER BY r.position LIMIT 1), 0) END`
	}
	pageBounds := fmt.Sprintf(" LIMIT $%d OFFSET $%d) ", len(args)+1, len(args)+2)
	query := `WITH page_topics AS (SELECT t.id` + filter + ordering + pageBounds +
		topicColumns + firstPostPreview + `, participants.avatars, participants.other_count, CASE WHEN NOT ` + blackhouse.RestrictedContent + ` THEN COALESCE((
			SELECT jsonb_agg(jsonb_build_object('url', i.url, 'caption', i.caption) ORDER BY i.position)
			FROM topic_images i WHERE i.topic_id = t.id AND (` + PublicPostReference("i.url") + `)
		), '[]'::jsonb) ELSE '[]'::jsonb END` + topicStateColumns + topicListTitleColumns + `, last_reply.created_at, COALESCE(reply_author.display_name, ''),
		CASE WHEN last_reply.deleted_at IS NULL AND last_reply.destroyed_at IS NULL AND reply_author.account_closed_at IS NULL
			THEN COALESCE(reply_author.username, '') ELSE '' END, COALESCE(u.avatar_key, ''), ` + matchedReply + authorRestrictionColumns + Source +
		` JOIN page_topics ON page_topics.id = t.id ` + firstPostJoin + `
		CROSS JOIN LATERAL (
			SELECT COALESCE(jsonb_agg(jsonb_build_object('name', member.display_name, 'username', member.username,
				'avatar_key', COALESCE(member.avatar_key, '')) ORDER BY recent.last_position DESC), '[]'::jsonb) AS avatars,
				COALESCE(max(recent.total_count) - count(*), 0) AS other_count
			FROM (
				SELECT reply.author_id, max(reply.position) AS last_position, count(*) OVER () AS total_count
				FROM posts reply
				WHERE reply.topic_id = t.id AND reply.position > 1 AND reply.author_id <> t.author_id
				  AND NOT reply.is_hidden AND reply.deleted_at IS NULL AND reply.destroyed_at IS NULL
				GROUP BY reply.author_id ORDER BY last_position DESC LIMIT 4
			) recent JOIN users member ON member.id = recent.author_id
		) participants
		LEFT JOIN LATERAL (
			SELECT reply.created_at, reply.author_id, reply.deleted_at, reply.destroyed_at
			FROM posts reply
			WHERE reply.topic_id = t.id AND reply.position > 1 AND NOT reply.is_hidden
			ORDER BY reply.position DESC LIMIT 1
		) last_reply ON true
		LEFT JOIN users reply_author ON reply_author.id = last_reply.author_id` + ordering
	rows, err := db.Query(ctx, query, append(args, pageSize+1, offset)...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Topic])
}

func LiveFeed(ctx context.Context, pool *pgxpool.Pool, feed FeedFilter, pageSize int64) (items []Topic, snapshot string, err error) {
	err = pgx.BeginTxFunc(ctx, pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT pg_current_snapshot()::text`).Scan(&snapshot); err != nil {
			return err
		}
		items, err = List(ctx, tx, feed, pageSize, 0)
		return err
	})
	return items, snapshot, err
}

func NewFeedCount(ctx context.Context, pool *pgxpool.Pool, feed FeedFilter, snapshot string) (int, error) {
	filter, _, args := feed.topicQuery()
	param := fmt.Sprintf("$%d::text::pg_snapshot", len(args)+1)
	var count int
	err := pool.QueryRow(ctx, `SELECT count(*) FROM (SELECT 1`+filter+`
		AND t.creation_xid >= pg_snapshot_xmin(`+param+`)
		AND NOT pg_visible_in_snapshot(t.creation_xid, `+param+`) LIMIT 100) recent`, append(args, snapshot)...).Scan(&count)
	return count, err
}

func Count(ctx context.Context, pool *pgxpool.Pool, feed FeedFilter) (int64, error) {
	filter, _, args := feed.topicQuery()
	var count int64
	err := pool.QueryRow(ctx, "SELECT count(*)"+filter, args...).Scan(&count)
	return count, err
}

type FeedTopicReading struct {
	Visited       bool
	UnreadReplies int64
}

func FeedReading(ctx context.Context, pool *pgxpool.Pool, userID int64, topicIDs []int64) (map[int64]FeedTopicReading, error) {
	if userID == 0 || len(topicIDs) == 0 {
		return nil, nil
	}
	rows, err := pool.Query(ctx, `WITH visits AS (
		SELECT topic_id FROM trust_topic_visits WHERE user_id = $1 AND topic_id = ANY($2)
	), unread AS (
		SELECT p.topic_id, count(*) AS replies
		FROM topic_notification_preferences settings
		JOIN posts p ON p.topic_id = settings.topic_id AND p.created_at >= settings.tracking_since
		WHERE settings.user_id = $1 AND settings.topic_id = ANY($2) AND settings.level IN ('watching', 'tracking')
		AND p.position > 1 AND p.author_id <> $1 AND NOT p.is_hidden AND p.deleted_at IS NULL
		AND NOT EXISTS (SELECT 1 FROM trust_post_reads WHERE user_id = $1 AND post_id = p.id)
		AND NOT EXISTS (SELECT 1 FROM user_blocks WHERE user_id = $1 AND blocked_id = p.author_id)
		GROUP BY p.topic_id
	)
	SELECT topic_id, visits.topic_id IS NOT NULL, COALESCE(unread.replies, 0)
	FROM visits FULL JOIN unread USING (topic_id)`, userID, topicIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	reading := make(map[int64]FeedTopicReading)
	for rows.Next() {
		var topicID int64
		var state FeedTopicReading
		if err := rows.Scan(&topicID, &state.Visited, &state.UnreadReplies); err != nil {
			return nil, err
		}
		reading[topicID] = state
	}
	return reading, rows.Err()
}

type MemberReply struct {
	TopicID           int64
	Title             string
	NodeSlug          string
	NodeName          string
	Position          int
	Preview           string
	CreatedAt         time.Time
	AuthorRestriction blackhouse.Restriction
}

const memberPostPreview = `CASE WHEN ` + blackhouse.RestrictedContent + ` THEN '' ELSE left(` + PublicPostBody + `, 241) END`

func MemberReplies(ctx context.Context, pool *pgxpool.Pool, authorID, readerID, pageSize, offset int64) ([]MemberReply, error) {
	rows, err := pool.Query(ctx, `
		SELECT t.id, t.title, n.slug, n.name, p.position, `+memberPostPreview+`, p.created_at, `+blackhouse.ContentRestriction+`
		FROM posts p JOIN topics t ON t.id = p.topic_id JOIN nodes n ON n.id = t.node_id JOIN users u ON u.id = p.author_id
		WHERE `+PublicFilter+` AND p.author_id = $1 AND p.position > 1 AND NOT p.is_hidden
		  AND p.deleted_at IS NULL AND p.destroyed_at IS NULL
		  AND NOT EXISTS (SELECT 1 FROM user_blocks WHERE user_id = $2 AND blocked_id = p.author_id)
		ORDER BY p.created_at DESC, p.id DESC LIMIT $3 OFFSET $4
	`, authorID, readerID, pageSize+1, offset)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[MemberReply])
}

func MemberLikes(ctx context.Context, pool *pgxpool.Pool, memberID, readerID, pageSize, offset int64) ([]MemberReply, error) {
	rows, err := pool.Query(ctx, `SELECT t.id, t.title, n.slug, n.name, p.position, `+memberPostPreview+`, p.created_at, `+blackhouse.ContentRestriction+`
		FROM reply_reactions r JOIN posts p ON p.id = r.post_id
		JOIN topics t ON t.id = p.topic_id JOIN nodes n ON n.id = t.node_id JOIN users member ON member.id = r.user_id
		JOIN users u ON u.id = p.author_id
		WHERE r.user_id = $1 AND r.kind = 'like' AND ($1 = $2 OR member.public_likes AND member.account_closed_at IS NULL)
		AND `+PublicFilter+` AND NOT p.is_hidden AND p.deleted_at IS NULL AND p.destroyed_at IS NULL
		AND NOT EXISTS (SELECT 1 FROM user_blocks WHERE user_id = $2 AND blocked_id = p.author_id)
		ORDER BY r.post_id DESC LIMIT $3 OFFSET $4`, memberID, readerID, pageSize+1, offset)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[MemberReply])
}

func PageFromCursor(ctx context.Context, pool *pgxpool.Pool, feed FeedFilter, cursor *Cursor, before bool, pageSize int64) (int64, error) {
	filter, columns, args := feed.topicQuery()
	timeArg, idArg := len(args)+1, len(args)+2
	markers := fmt.Sprintf("$%d, $%d", timeArg, idArg)
	if columns[len(columns)-2] == rankedActivity {
		// Legacy cursors carry the real activity date. Recover the current rank
		// from the topic when it still exists.
		markers = fmt.Sprintf(`COALESCE((SELECT %s FROM topics t WHERE t.id = $%d), $%d::timestamptz), $%d`,
			rankedActivity, idArg, timeArg, idArg)
	}
	args = append(args, cursor.Time, cursor.ID)
	if cursor.Replies != nil {
		args = append(args, *cursor.Replies)
		markers = fmt.Sprintf("$%d, ", len(args)) + markers
	}
	if pin := feed.pinSortExpression(); pin != "" {
		markers = fmt.Sprintf(`COALESCE((SELECT %s FROM topics t WHERE t.id = $%d), false), `, pin, idArg) + markers
	}
	comparison := " >= "
	if before {
		comparison = " > "
	}
	var offset int64
	query := "SELECT count(*)" + filter + " AND (" + strings.Join(columns, ", ") + ")" + comparison + "(" + markers + ")"
	if err := pool.QueryRow(ctx, query, args...).Scan(&offset); err != nil {
		return 0, err
	}
	if before {
		offset = max(0, offset-pageSize)
	}
	return offset/pageSize + 1, nil
}

func PopularTags(ctx context.Context, pool *pgxpool.Pool, home bool, readerID int64) ([]string, error) {
	return findTags(ctx, pool, home, readerID, "", 9)
}

func MatchTags(ctx context.Context, pool *pgxpool.Pool, readerID int64, term string) ([]string, error) {
	return findTags(ctx, pool, false, readerID, term, 10)
}

func findTags(ctx context.Context, pool *pgxpool.Pool, home bool, readerID int64, term string, limit int) ([]string, error) {
	rows, err := pool.Query(ctx, `
		SELECT label FROM topics t JOIN nodes n ON n.id = t.node_id
		CROSS JOIN LATERAL unnest(t.tags) AS tags(label)
		WHERE `+PublicFilter+` AND (NOT $1 OR n.show_on_home) AND label <> ''
		AND NOT EXISTS (SELECT 1 FROM user_node_blocks WHERE user_id = $2 AND node_id = t.node_id)
		AND NOT EXISTS (SELECT 1 FROM topic_notification_preferences WHERE user_id = $2 AND topic_id = t.id AND level = 'muted')
		AND ($3 = '' OR strpos(lower(label), lower($3)) > 0)
		GROUP BY label ORDER BY (lower(label) = lower($3)) DESC, starts_with(lower(label), lower($3)) DESC,
			count(*) DESC, label LIMIT $4
	`, home, readerID, term, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

type CommunityStats struct {
	Topics, Replies, Members, Nodes int64
	NewTopics, NewReplies           int64
	InstalledAt                     time.Time
	ActivityDate                    time.Time
	DailyTopics                     []int64
}

func Stats(ctx context.Context, pool *pgxpool.Pool, zone string) (CommunityStats, error) {
	var counts CommunityStats
	err := pool.QueryRow(ctx, `
		WITH start AS (
			SELECT (now() AT TIME ZONE $1::text)::date AS today
		), recent AS (
			SELECT (t.created_at AT TIME ZONE $1)::date AS day, count(*) AS total
			FROM topics t JOIN nodes n ON n.id = t.node_id CROSS JOIN start
			WHERE `+PublicFilter+` AND t.created_at >= ((start.today - 6)::timestamp AT TIME ZONE $1)
			GROUP BY 1
		)
		SELECT count(t.id), COALESCE(sum(t.reply_count), 0),
		       (SELECT count(*) FROM users WHERE NOT is_bot), (SELECT count(*) FROM nodes WHERE is_public),
		       (SELECT COALESCE(max(total), 0) FROM recent JOIN start ON recent.day = start.today),
		       (SELECT count(*) FROM posts p JOIN topics t ON t.id = p.topic_id JOIN nodes n ON n.id = t.node_id
		        WHERE `+PublicFilter+` AND NOT p.is_hidden AND p.position > 1
		          AND p.created_at >= date_trunc('day', now(), $1)),
		       (SELECT installed_at FROM site_settings),
		       (SELECT today FROM start),
		       ARRAY(SELECT COALESCE(recent.total, 0) FROM start CROSS JOIN generate_series(6, 0, -1) AS days(ago)
		             LEFT JOIN recent ON recent.day = start.today - days.ago ORDER BY days.ago DESC)
		FROM topics t JOIN nodes n ON n.id = t.node_id WHERE `+PublicFilter+`
	`, zone).Scan(&counts.Topics, &counts.Replies, &counts.Members, &counts.Nodes,
		&counts.NewTopics, &counts.NewReplies, &counts.InstalledAt, &counts.ActivityDate, &counts.DailyTopics)
	return counts, err
}

type CommunityActivity struct {
	TodayPosts, WeeklyActiveMembers, WeeklyRegistrations, Likes int64
}

func AboutActivity(ctx context.Context, pool *pgxpool.Pool, zone string) (CommunityActivity, error) {
	var activity CommunityActivity
	const publicPost = PublicFilter + ` AND NOT p.is_hidden AND p.deleted_at IS NULL AND p.destroyed_at IS NULL`
	// Trust visits already store one record per member and UTC calendar day.
	err := pool.QueryRow(ctx, `
		WITH dates AS (
			SELECT (now() AT TIME ZONE $1::text)::date AS today, (now() AT TIME ZONE 'UTC')::date AS visit_day
		)
		SELECT (SELECT count(*) FROM posts p JOIN topics t ON t.id = p.topic_id JOIN nodes n ON n.id = t.node_id
		        WHERE `+publicPost+` AND p.created_at >= (dates.today::timestamp AT TIME ZONE $1)
		          AND p.created_at < ((dates.today + 1)::timestamp AT TIME ZONE $1)),
		       (SELECT count(*) FROM users u WHERE NOT u.is_bot AND u.account_closed_at IS NULL AND EXISTS (
		           SELECT 1 FROM trust_visit_days v WHERE v.user_id = u.id AND v.day BETWEEN dates.visit_day - 6 AND dates.visit_day)),
		       (SELECT count(*) FROM users u WHERE NOT u.is_bot AND u.account_closed_at IS NULL
		          AND u.registered_at >= ((dates.today - 6)::timestamp AT TIME ZONE $1)
		          AND u.registered_at < ((dates.today + 1)::timestamp AT TIME ZONE $1)),
		       (SELECT count(*) FROM reply_reactions r JOIN posts p ON p.id = r.post_id
		        JOIN topics t ON t.id = p.topic_id JOIN nodes n ON n.id = t.node_id
		        WHERE r.kind = 'like' AND `+publicPost+`)
		FROM dates
	`, zone).Scan(&activity.TodayPosts, &activity.WeeklyActiveMembers, &activity.WeeklyRegistrations, &activity.Likes)
	return activity, err
}

func Popular(ctx context.Context, pool *pgxpool.Pool, home bool, readerID int64) ([]Topic, error) {
	rows, err := pool.Query(ctx, topicSummary+` WHERE `+PublicFilter+`
		AND (NOT $1 OR n.show_on_home) AND t.reply_count > 0
		AND NOT EXISTS (SELECT 1 FROM user_node_blocks WHERE user_id = $2 AND node_id = t.node_id)
		AND NOT EXISTS (SELECT 1 FROM topic_notification_preferences WHERE user_id = $2 AND topic_id = t.id AND level = 'muted')
		ORDER BY t.reply_count DESC, t.last_activity_at DESC, t.id DESC LIMIT 5
	`, home, readerID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Topic])
}

const PatrolFilter = `($2 OR COALESCE(t.node_id = ANY($3::bigint[]), false))`
const readableTopicFilter = `n.is_public AND (t.deleted_at IS NULL OR $4) AND (NOT t.is_hidden OR ` + PatrolFilter + `)`

func LegacyID(ctx context.Context, pool *pgxpool.Pool, slug string, reader Reader) (int64, error) {
	var id int64
	err := pool.QueryRow(ctx, `SELECT t.id FROM topics t JOIN nodes n ON n.id = t.node_id
		WHERE t.slug = $1 AND `+readableTopicFilter, slug, reader.PatrolAll, reader.PatrolNodes, reader.Admin).Scan(&id)
	return id, err
}

func Find(ctx context.Context, pool *pgxpool.Pool, id int64, reader Reader) (Topic, error) {
	query := topicColumns + firstPostPreview + `, '[]'::jsonb, 0, '[]'::jsonb` + topicStateColumns +
		`, CASE WHEN u.show_profile_title THEN COALESCE(bt.name, u.profile_title) ELSE '' END, COALESCE(bt.title_style, '')` + emptyLastReplyColumns + authorRestrictionColumns +
		Source + firstPostJoin + ` LEFT JOIN active_badge_titles bt ON bt.user_id = u.id AND u.show_profile_title WHERE t.id = $1 AND ` + readableTopicFilter
	rows, err := pool.Query(ctx, query, id, reader.PatrolAll, reader.PatrolNodes, reader.Admin)
	if err != nil {
		return Topic{}, err
	}
	return pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[Topic])
}

func RecordView(ctx context.Context, pool *pgxpool.Pool, topicID int64) (int64, error) {
	var views int64
	err := pool.QueryRow(ctx, `
		UPDATE topics t SET view_count = t.view_count + 1
		FROM nodes n WHERE t.id = $1 AND n.id = t.node_id AND `+PublicFilter+`
		RETURNING t.view_count`, topicID).Scan(&views)
	return views, err
}

type ReplyView struct {
	Descending, AuthorOnly, HideLottery bool
}

func ReadPosts(ctx context.Context, pool *pgxpool.Pool, topicID int64, position int, before bool, reader Reader, adminPreview, live bool) ([]Post, error) {
	return readPosts(ctx, pool, topicID, position, before, reader, adminPreview, live, ReplyView{}, nil)
}

func ReadThreadPosts(ctx context.Context, pool *pgxpool.Pool, topicID int64, position int, before bool, reader Reader, live bool, view ReplyView) ([]Post, error) {
	return readPosts(ctx, pool, topicID, position, before, reader, false, live, view, nil)
}

func ReadThreadOpeningPost(ctx context.Context, pool *pgxpool.Pool, topicID int64, reader Reader) ([]Post, error) {
	return ReadThreadPostsAtPositions(ctx, pool, topicID, reader, []int{1})
}

func ReadThreadPostsAtPositions(ctx context.Context, pool *pgxpool.Pool, topicID int64, reader Reader, positions []int) ([]Post, error) {
	return readPosts(ctx, pool, topicID, 0, false, reader, false, false, ReplyView{}, positions)
}

const authorReplyFilter = `p.author_id = t.author_id AND NOT p.is_hidden AND p.deleted_at IS NULL AND p.destroyed_at IS NULL`

func CountAuthorReplies(ctx context.Context, pool *pgxpool.Pool, topicID int64) (int, error) {
	var count int
	err := pool.QueryRow(ctx, `SELECT count(*) FROM posts p JOIN topics t ON t.id = p.topic_id
		WHERE p.topic_id = $1 AND p.position > 1 AND `+authorReplyFilter, topicID).Scan(&count)
	return count, err
}

func readPosts(ctx context.Context, pool *pgxpool.Pool, topicID int64, position int, before bool, reader Reader, adminPreview, live bool, view ReplyView, positions []int) ([]Post, error) {
	query := `
		SELECT p.position, CASE WHEN reply.readable THEN p.body ELSE '' END, reply.readable AND p.body_markdown,
		       CASE WHEN reply.visible THEN u.display_name ELSE '' END,
		       CASE WHEN reply.visible THEN u.username ELSE '' END,
		       p.created_at, p.author_id, p.is_hidden, p.deleted_at IS NOT NULL, p.destroyed_at IS NOT NULL, p.revision,
		       COALESCE(p.reply_to_position, 0), COALESCE(p.floor_root_position, 0), COALESCE(p.floor_number, 0), false, p.lottery_reply,
		       b.blocked_id IS NOT NULL,
		       votes.likes, votes.liked, votes.dislikes, votes.disliked,
		       EXISTS (SELECT 1 FROM reply_reactions WHERE post_id = p.id AND kind = 'bookmark' AND user_id = $5),
		       access.patrol AND reply.visible AND EXISTS (SELECT 1 FROM post_reports WHERE post_id = p.id AND resolved_at IS NULL),
		       $5 <> 0 AND EXISTS (SELECT 1 FROM trust_post_reads WHERE user_id = $5 AND post_id = p.id),
		       CASE WHEN reply.visible THEN COALESCE(u.avatar_key, '') ELSE '' END,
		       CASE WHEN reply.visible AND u.show_profile_title THEN COALESCE(bt.name, u.profile_title) ELSE '' END,
		       CASE WHEN reply.visible THEN COALESCE(bt.title_style, '') ELSE '' END,
		       CASE WHEN reply.readable AND b.blocked_id IS NULL THEN COALESCE((
		           SELECT jsonb_agg(jsonb_build_object('key', f.key, 'name', f.original_name, 'media_type', f.media_type,
		             'inline', f.inline_image, 'legacy', EXISTS (SELECT 1 FROM php_legacy.upload_files old WHERE old.upload_key = f.key),
		             'directory', CASE WHEN f.media_type IN ('image/png', 'image/webp')
		               OR f.media_type = 'application/octet-stream' AND lower(right(f.key, 4)) IN ('.mp4', 'webm')
		               THEN f.directory ELSE '' END) ORDER BY f.created_at, f.key)
		           FROM uploads f WHERE f.post_id = p.id
		       ), '[]'::jsonb) ELSE '[]'::jsonb END,
		       CASE WHEN reply.visible AND NOT $6 THEN ` + blackhouse.ContentRestriction + ` ELSE '' END,
		       CASE WHEN reply.visible AND NOT $6 THEN ` + blackhouse.ContentRestrictionEnd + ` END
		FROM posts p
		JOIN users u ON u.id = p.author_id
		JOIN topics t ON t.id = p.topic_id
		JOIN nodes n ON n.id = t.node_id
		CROSS JOIN LATERAL (SELECT $4 OR $6 OR COALESCE(t.node_id = ANY($7::bigint[]), false) AS patrol) access
		CROSS JOIN LATERAL (SELECT (NOT p.is_hidden OR access.patrol) AND (p.deleted_at IS NULL OR $6 OR $8) AS visible) access_post
		CROSS JOIN LATERAL (SELECT access_post.visible, access_post.visible AND ($6 OR NOT ` + blackhouse.RestrictedContent + `) AS readable) reply
		CROSS JOIN LATERAL (
		    SELECT count(*) FILTER (WHERE kind = 'like') AS likes,
		           COALESCE(bool_or(kind = 'like') FILTER (WHERE user_id = $5), false) AS liked,
		           count(*) FILTER (WHERE kind = 'dislike') AS dislikes,
		           COALESCE(bool_or(kind = 'dislike') FILTER (WHERE user_id = $5), false) AS disliked
		    FROM reply_reactions WHERE post_id = p.id AND kind IN ('like', 'dislike')
		) votes
		LEFT JOIN user_blocks b ON b.user_id = $5 AND b.blocked_id = p.author_id AND p.position > 1
		LEFT JOIN active_badge_titles bt ON bt.user_id = u.id AND u.show_profile_title
		WHERE p.topic_id = $1 AND (n.is_public OR $6) AND (t.deleted_at IS NULL OR $6 OR $8) AND (NOT t.is_hidden OR access.patrol)
	`
	if live {
		query += ` AND reply.visible AND p.destroyed_at IS NULL AND b.blocked_id IS NULL`
	}
	if view.AuthorOnly && positions == nil {
		query += ` AND (p.position = 1 OR (` + authorReplyFilter + `))`
	}
	if view.HideLottery {
		query += ` AND NOT p.lottery_reply`
	}
	if view.Descending {
		query += ` AND p.position > 1`
	}
	var selection any = position
	if positions != nil {
		query += ` AND p.position = ANY($2::integer[]) AND $3::int > 0 ORDER BY p.position`
		selection = positions
	} else if view.Descending && position == 0 {
		query += ` AND $2::int = 0 ORDER BY p.position DESC LIMIT $3`
	} else if before != view.Descending {
		query += ` AND p.position < $2::bigint ORDER BY p.position DESC LIMIT $3`
	} else {
		query += ` AND p.position > $2::bigint ORDER BY p.position LIMIT $3`
	}
	rows, err := pool.Query(ctx, query, topicID, selection, PostPageSize+1, reader.PatrolAll, reader.ID, adminPreview, reader.PatrolNodes, reader.Admin)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Post])
}

func ReadReplyQuotes(ctx context.Context, pool *pgxpool.Pool, topicID int64, reader Reader, positions []int) ([]ReplyQuote, error) {
	rows, err := pool.Query(ctx, `
		SELECT p.position, u.username, u.display_name,
		       CASE WHEN NOT `+blackhouse.RestrictedContent+` THEN `+PublicPostBody+` ELSE '' END,
		       NOT `+blackhouse.RestrictedContent+` AND p.body_markdown, `+blackhouse.ContentRestriction+`, p.lottery_reply
		FROM posts p JOIN users u ON u.id = p.author_id JOIN topics t ON t.id = p.topic_id JOIN nodes n ON n.id = t.node_id
		WHERE p.topic_id = $1 AND `+readableTopicFilter+` AND p.position = ANY($6::integer[])
		  AND NOT p.is_hidden AND p.deleted_at IS NULL AND p.destroyed_at IS NULL
		  AND NOT EXISTS (SELECT 1 FROM user_blocks WHERE user_id = $5 AND blocked_id = p.author_id)
	`, topicID, reader.PatrolAll, reader.PatrolNodes, reader.Admin, reader.ID, positions)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[ReplyQuote])
}

func NewReplies(ctx context.Context, pool *pgxpool.Pool, topicID int64, after int, reader Reader, view ReplyView) (count, first int, err error) {
	query := `SELECT count(*), COALESCE(min(position), 0) FROM (
		SELECT p.position FROM posts p JOIN topics t ON t.id = p.topic_id JOIN nodes n ON n.id = t.node_id
		WHERE p.topic_id = $1 AND p.position > GREATEST(1, $6::bigint) AND ` + readableTopicFilter + `
		AND (NOT p.is_hidden OR ` + PatrolFilter + `) AND (p.deleted_at IS NULL OR $4) AND p.destroyed_at IS NULL
		AND NOT EXISTS (SELECT 1 FROM user_blocks WHERE user_id = $5 AND blocked_id = p.author_id)`
	if view.AuthorOnly {
		query += ` AND ` + authorReplyFilter
	}
	if view.HideLottery {
		query += ` AND NOT p.lottery_reply`
	}
	err = pool.QueryRow(ctx, query+` ORDER BY p.position LIMIT 100) recent`, topicID, reader.PatrolAll, reader.PatrolNodes, reader.Admin, reader.ID, after).Scan(&count, &first)
	return
}

func (t Topic) ReplyCountLabel() string {
	return compactCount(int64(t.ReplyCount))
}

func (t Topic) ViewCountLabel() string {
	return compactCount(t.ViewCount)
}

func compactCount(count int64) string {
	units := [...]struct {
		size   int64
		suffix string
	}{
		{1_000_000_000_000, "t"},
		{1_000_000_000, "b"},
		{1_000_000, "m"},
		{1_000, "k"},
	}
	for _, unit := range units {
		if count < unit.size {
			continue
		}
		tenths := count / (unit.size / 10)
		label := strconv.FormatInt(tenths/10, 10)
		if decimal := tenths % 10; decimal != 0 {
			label += "." + strconv.FormatInt(decimal, 10)
		}
		return label + unit.suffix
	}
	return strconv.FormatInt(count, 10)
}
