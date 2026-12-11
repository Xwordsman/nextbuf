package shop

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Appearance struct {
	Color, Frame string
	UID, Number  int64
	Marked       bool
}

type memberAppearance struct {
	Username, Color, Frame string
	UID, Number            int64
	Marked                 bool
}

func Appearances(ctx context.Context, pool *pgxpool.Pool, usernames []string) (map[string]Appearance, error) {
	if len(usernames) == 0 {
		return nil, nil
	}
	rows, err := pool.Query(ctx, `SELECT u.username, COALESCE(max(i.appearance) FILTER (WHERE i.kind='color'),''),
        COALESCE(max(i.appearance) FILTER (WHERE i.kind='frame'),''), u.id,
        COALESCE(max(i.vanity_number) FILTER (WHERE i.kind='number'),0), COALESCE(bool_or(i.kind='uid-mark'),false)
        FROM users u LEFT JOIN shop_inventory i ON i.user_id=u.id AND (i.equipped OR i.kind='number')
        AND i.consumed_at IS NULL AND (i.expires_at IS NULL OR i.expires_at > statement_timestamp())
        WHERE u.username=ANY($1) GROUP BY u.id`, usernames)
	if err != nil {
		return nil, err
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[memberAppearance])
	if err != nil {
		return nil, err
	}
	result := make(map[string]Appearance, len(items))
	for _, item := range items {
		result[item.Username] = Appearance{item.Color, item.Frame, item.UID, item.Number, item.Marked}
	}
	return result, nil
}

type Promotion struct {
	TopicID               int64
	Title, NodeName, Kind string
}

func Promotions(ctx context.Context, pool *pgxpool.Pool, node string) ([]Promotion, error) {
	rows, err := pool.Query(ctx, `SELECT t.id,t.title,n.name,p.kind FROM shop_promotions p
        JOIN topics t ON t.id=p.topic_id JOIN nodes n ON n.id=t.node_id
        WHERE p.expires_at > statement_timestamp() AND n.is_public AND NOT t.is_hidden AND t.deleted_at IS NULL
        AND ((p.kind='global' AND ($1<>'' OR n.show_on_home)) OR (p.kind='node' AND n.slug=$1))
        ORDER BY (p.kind='global') DESC,p.expires_at,p.inventory_id LIMIT 50`, node)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Promotion])
}

func Highlights(ctx context.Context, pool *pgxpool.Pool, topics []int64) (map[int64]string, error) {
	if len(topics) == 0 {
		return nil, nil
	}
	rows, err := pool.Query(ctx, `SELECT p.topic_id,p.appearance FROM shop_promotions p JOIN topics t ON t.id=p.topic_id
        JOIN nodes n ON n.id=t.node_id WHERE topic_id=ANY($1) AND p.kind='highlight' AND p.expires_at > statement_timestamp()
        AND n.is_public AND NOT t.is_hidden AND t.deleted_at IS NULL`, topics)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	colors := make(map[int64]string)
	for rows.Next() {
		var id int64
		var color string
		if err := rows.Scan(&id, &color); err != nil {
			return nil, err
		}
		colors[id] = color
	}
	return colors, rows.Err()
}
