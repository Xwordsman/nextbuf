package web

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type store struct {
	pool *pgxpool.Pool
}

func recordForumEvent(ctx context.Context, tx pgx.Tx, event string, nodeID, topicID, postID, actorID int64) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO forum_events (event_type, node_id, topic_id, post_id, actor_id)
		VALUES ($1, $2, $3, $4, $5)
	`, event, nodeID, topicID, postID, actorID)
	return err
}
