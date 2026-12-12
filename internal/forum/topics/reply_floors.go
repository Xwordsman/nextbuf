package topics

import (
	"context"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nextbuf/internal/forum/pagination"
)

const (
	InitialFloorReplies = 4
	MoreFloorReplies    = 10
)

type FloorPage struct {
	Posts []Post
	More  map[int]int
	Links pagination.Links
}

const authorFloorFilter = `( (` + authorReplyFilter + `) OR EXISTS (
	SELECT 1 FROM posts child WHERE child.topic_id = p.topic_id AND child.floor_root_position = p.position
	AND child.author_id = t.author_id AND NOT child.is_hidden AND child.deleted_at IS NULL AND child.destroyed_at IS NULL))`

// Keep a minimal parent for manual follow-ups under a filtered lottery reply.
const hideLotteryFloorFilter = `(NOT p.lottery_reply OR EXISTS (
	SELECT 1 FROM posts child WHERE child.topic_id=p.topic_id AND child.floor_root_position=p.position))`

func ThreadReplyRoot(ctx context.Context, pool *pgxpool.Pool, topicID int64, position int) (int, error) {
	var root int
	err := pool.QueryRow(ctx, `SELECT COALESCE(floor_root_position, position) FROM posts WHERE topic_id = $1 AND position = $2`, topicID, position).Scan(&root)
	return root, err
}

func ReadFloorPage(ctx context.Context, pool *pgxpool.Pool, topic Topic, reader Reader, view ReplyView, query pagination.Request, path string, cursor, focus, childRoot, childAfter int) (FloorPage, error) {
	statement := `SELECT p.position FROM posts p JOIN topics t ON t.id = p.topic_id
		WHERE p.topic_id = $1 AND (p.position = 1 OR p.floor_number IS NOT NULL)`
	if view.AuthorOnly {
		statement += ` AND (p.position = 1 OR ` + authorFloorFilter + `)`
	}
	if view.HideLottery {
		statement += ` AND ` + hideLotteryFloorFilter
	}
	if view.Descending {
		statement += ` AND p.position > 1`
	}
	if query.Before != view.Descending {
		statement += ` AND ($2::bigint = 0 OR p.position < $2) ORDER BY p.position DESC`
	} else {
		statement += ` AND p.position > $2::bigint ORDER BY p.position`
	}
	rows, err := pool.Query(ctx, statement+` LIMIT $3`, topic.ID, cursor, PostPageSize+1)
	if err != nil {
		return FloorPage{}, err
	}
	roots, err := pgx.CollectRows(rows, pgx.RowTo[int])
	if err != nil {
		return FloorPage{}, err
	}
	roots, links := pagination.Slice(roots, PostPageSize, query, path, strconv.Itoa)
	result := FloorPage{Links: links}
	if len(roots) == 0 {
		return result, nil
	}
	children, more, err := floorChildren(ctx, pool, topic.ID, roots, 0, InitialFloorReplies, view)
	if err != nil {
		return FloorPage{}, err
	}
	positions := append(append([]int(nil), roots...), children...)
	if childRoot != 0 {
		additional, next, err := floorChildren(ctx, pool, topic.ID, []int{childRoot}, childAfter, MoreFloorReplies, view)
		if err != nil {
			return FloorPage{}, err
		}
		positions = append(positions, additional...)
		more[childRoot] = next[childRoot]
	}
	if focus > 1 {
		positions = append(positions, focus)
	}
	items, err := readPosts(ctx, pool, topic.ID, 0, false, reader, false, false, ReplyView{}, positions)
	if err != nil {
		return FloorPage{}, err
	}
	byRoot := make(map[int][]Post, len(roots))
	for _, post := range items {
		root := post.Position
		if post.FloorRoot != 0 {
			root = post.FloorRoot
			if view.AuthorOnly && (post.Username != topic.Username || post.Hidden || post.Deleted || post.Destroyed) {
				continue
			}
		} else if view.HideLottery && post.LotteryReply {
			post = Post{Position: post.Position, RootFloorNumber: post.RootFloorNumber, ContextOnly: true, LotteryReply: true}
		} else if view.AuthorOnly && post.Position > 1 && (post.Username != topic.Username || post.Hidden || post.Deleted || post.Destroyed) {
			post = Post{Position: post.Position, RootFloorNumber: post.RootFloorNumber, ContextOnly: true}
		}
		byRoot[root] = append(byRoot[root], post)
	}
	for _, root := range roots {
		posts := byRoot[root]
		if view.Descending {
			for left, right := 1, len(posts)-1; left < right; left, right = left+1, right-1 {
				posts[left], posts[right] = posts[right], posts[left]
			}
		}
		result.Posts = append(result.Posts, posts...)
	}
	result.More = more
	return result, nil
}

func ReadFloorReplies(ctx context.Context, pool *pgxpool.Pool, topicID int64, reader Reader, view ReplyView, root, after int) ([]Post, int, error) {
	positions, more, err := floorChildren(ctx, pool, topicID, []int{root}, after, MoreFloorReplies, view)
	if err != nil || len(positions) == 0 {
		return nil, 0, err
	}
	posts, err := readPosts(ctx, pool, topicID, 0, false, reader, false, false, ReplyView{}, positions)
	if view.Descending {
		for left, right := 0, len(posts)-1; left < right; left, right = left+1, right-1 {
			posts[left], posts[right] = posts[right], posts[left]
		}
	}
	return posts, more[root], err
}

func floorChildren(ctx context.Context, pool *pgxpool.Pool, topicID int64, roots []int, after, limit int, view ReplyView) ([]int, map[int]int, error) {
	filter, direction := `p.position > $3`, ` ASC`
	if view.Descending {
		filter, direction = `($3 = 0 OR p.position < $3)`, ` DESC`
	}
	if view.AuthorOnly {
		filter += ` AND ` + authorReplyFilter
	}
	rows, err := pool.Query(ctx, `SELECT root.position, child.position FROM unnest($2::integer[]) AS root(position)
		CROSS JOIN LATERAL (SELECT p.position FROM posts p JOIN topics t ON t.id = p.topic_id
		WHERE p.topic_id = $1 AND p.floor_root_position = root.position AND `+filter+`
		ORDER BY p.position`+direction+` LIMIT $4) child
		ORDER BY root.position, child.position`+direction, topicID, roots, after, limit+1)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	positions := make([]int, 0, len(roots)*limit)
	more, counts := make(map[int]int), make(map[int]int)
	for rows.Next() {
		var root, position int
		if err := rows.Scan(&root, &position); err != nil {
			return nil, nil, err
		}
		if counts[root] == limit {
			more[root] = positions[len(positions)-1]
		} else {
			positions = append(positions, position)
		}
		counts[root]++
	}
	return positions, more, rows.Err()
}

// ThreadTimeline uses zero-based slider indexes. The floor shown to readers is the post position.
func ThreadTimeline(ctx context.Context, pool *pgxpool.Pool, topicID int64, reader Reader, view ReplyView, nested bool, marker *int) (Timeline, error) {
	var entry Timeline
	number := `p.position - 1`
	if nested {
		number = `COALESCE(p.floor_number, 0)`
	}
	query := `SELECT p.position, CASE WHEN (NOT p.is_hidden OR ` + PatrolFilter + `)
		AND (p.deleted_at IS NULL OR $4) AND p.destroyed_at IS NULL THEN p.created_at END, ` + number + `
		FROM posts p JOIN topics t ON t.id = p.topic_id JOIN nodes n ON n.id = t.node_id
		WHERE p.topic_id = $1 AND ` + readableTopicFilter
	if nested {
		query += ` AND (p.position = 1 OR p.floor_number IS NOT NULL)`
	}
	if view.HideLottery {
		if nested {
			query += ` AND ` + hideLotteryFloorFilter
		} else {
			query += ` AND NOT p.lottery_reply`
		}
	}
	if view.AuthorOnly {
		filter := authorReplyFilter
		if nested {
			filter = authorFloorFilter
		}
		query += ` AND (p.position = 1 OR (` + filter + `))`
	}
	args := []any{topicID, reader.PatrolAll, reader.PatrolNodes, reader.Admin}
	if marker != nil {
		if nested {
			query += ` AND (p.position = 1 OR p.floor_number <= $5)`
			args = append(args, *marker)
		} else {
			query += ` AND p.position <= $5::bigint`
			args = append(args, int64(*marker)+1)
		}
	}
	err := pool.QueryRow(ctx, query+` ORDER BY p.position DESC LIMIT 1`, args...).Scan(&entry.Position, &entry.CreatedAt, &entry.Count)
	return entry, err
}
