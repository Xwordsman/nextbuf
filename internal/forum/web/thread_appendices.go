package web

import (
	"context"
	"html/template"
	"time"
)

type threadAppendix struct {
	CreatedAt time.Time
	Body      template.HTML
}

func (app *web) loadThreadAppendices(ctx context.Context, data *view) error {
	for _, post := range data.Posts {
		if post.Position != 1 || !data.canReadVisibility(post) {
			continue
		}
		rows, err := app.store.pool.Query(ctx, `SELECT a.created_at, a.body FROM posts p JOIN php_legacy.topic_appendices a ON a.post_id = p.id
			WHERE p.topic_id = $1 AND p.position = 1 ORDER BY a.created_at, a.id`, data.Topic.ID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var appendix threadAppendix
			var source string
			if err := rows.Scan(&appendix.CreatedAt, &source); err != nil {
				return err
			}
			appendix.Body = renderReadingBody(source, true, data.User.Preferences.ManualMedia, post.Uploads, data.PostMentions)
			data.ThreadAppendices = append(data.ThreadAppendices, appendix)
		}
		return rows.Err()
	}
	return nil
}
