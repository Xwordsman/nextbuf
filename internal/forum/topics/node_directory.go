package topics

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const DefaultNodeCategoryID int64 = 1

type NodeCategory struct {
	ID                      int64
	Slug, Name, Description string
	SortOrder               int32
	AllowsApplications      bool
}

func NodeCategories(ctx context.Context, pool *pgxpool.Pool) ([]NodeCategory, error) {
	rows, err := pool.Query(ctx, `SELECT id, slug, name, description, sort_order, allows_applications
		FROM node_categories ORDER BY sort_order, id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[NodeCategory])
}

type DirectoryNode struct {
	Slug, Name, Description, Category, CategorySlug string
	Official                                        bool
	TopicCount, ActiveMembers, MemberCount, Total   int64
	LogoID                                          int64
}

func DirectoryNodes(ctx context.Context, pool *pgxpool.Pool, categoryID, readerID int64, search string, officialOnly, newest bool, limit, offset int64) ([]DirectoryNode, error) {
	rows, err := pool.Query(ctx, `
		WITH matching AS (
			SELECT n.id, n.slug, n.name, n.description, n.is_official, n.created_at, n.sort_order, c.name AS category, c.slug AS category_slug,
				CASE WHEN n.logo_png IS NOT NULL THEN n.id ELSE 0 END AS logo_id
			FROM nodes n JOIN node_categories c ON c.id = n.category_id
			WHERE n.is_public AND ($1::bigint = 0 OR c.id = $1) AND (NOT $4 OR n.is_official)
			AND NOT EXISTS (SELECT 1 FROM user_node_blocks b WHERE b.user_id = $2 AND b.node_id = n.id)
			AND ($3 = '' OR strpos(lower(n.name), lower($3)) > 0 OR strpos(n.slug, lower($3)) > 0
				OR strpos(lower(n.description), lower($3)) > 0)
		), activity AS (
			SELECT t.node_id, count(DISTINCT p.author_id) AS members
			FROM matching n JOIN topics t ON t.node_id = n.id JOIN posts p ON p.topic_id = t.id
			WHERE NOT $5 AND NOT t.is_hidden AND t.deleted_at IS NULL
			AND p.created_at >= now() - interval '7 days' AND NOT p.is_hidden AND p.deleted_at IS NULL AND p.destroyed_at IS NULL
			GROUP BY t.node_id
		), results AS (
			SELECT n.*, COALESCE(a.members, 0) AS members, count(*) OVER () AS total
			FROM matching n LEFT JOIN activity a ON a.node_id = n.id
			ORDER BY CASE WHEN $5 THEN n.created_at END DESC NULLS LAST,
				CASE WHEN $5 THEN n.id END DESC, COALESCE(a.members, 0) DESC, n.sort_order, n.id
			LIMIT $6 OFFSET $7
		)
		SELECT n.slug, n.name, n.description, n.category, n.category_slug, n.is_official,
			(SELECT count(*) FROM topics t WHERE t.node_id = n.id AND NOT t.is_hidden AND t.deleted_at IS NULL), n.members,
			(SELECT count(*) FROM node_memberships m WHERE m.node_id = n.id), n.total, n.logo_id
		FROM results n
		ORDER BY CASE WHEN $5 THEN n.created_at END DESC NULLS LAST,
			CASE WHEN $5 THEN n.id END DESC, n.members DESC, n.sort_order, n.id
	`, categoryID, readerID, search, officialOnly, newest, limit, offset)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[DirectoryNode])
}
