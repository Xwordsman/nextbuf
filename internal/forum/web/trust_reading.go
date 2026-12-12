package web

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"nextbuf/internal/forum/topics"
)

const trustReadingPath = "/site/reading/{topic}"

func (app *web) recordTrustVisit(ctx context.Context, userID, topicID int64) {
	if userID == 0 {
		return
	}
	if _, err := app.store.pool.Exec(ctx, `
		WITH opened AS (
			INSERT INTO trust_topic_visits (user_id, topic_id)
			SELECT $1, t.id FROM topics t JOIN nodes n ON n.id = t.node_id
			WHERE t.id = $2 AND `+topics.PublicFilter+` ON CONFLICT DO NOTHING
		)
		INSERT INTO trust_visit_days (user_id, day) VALUES ($1, (now() AT TIME ZONE 'UTC')::date)
		ON CONFLICT DO NOTHING`, userID, topicID); err != nil {
		slog.WarnContext(ctx, "record trust visit", "error", err)
	}
}

func (app *web) recordReading(w http.ResponseWriter, r *http.Request, user sessionUser) {
	topicID, err := strconv.ParseInt(r.PathValue("topic"), 10, 64)
	if err != nil || topicID < 1 || !parseFormWithLimit(w, r, 2048) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	values := r.PostForm["post"]
	seconds, err := strconv.Atoi(r.PostForm.Get("seconds"))
	if err != nil || seconds < 0 || seconds > 10 || len(values) > 20 {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	positions := make([]int32, len(values))
	for i, value := range values {
		position, err := strconv.ParseInt(value, 10, 32)
		if err != nil || position < 1 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		positions[i] = int32(position)
	}
	var visiblePost int32
	if value := r.PostForm.Get("visible_post"); value != "" {
		position, err := strconv.ParseInt(value, 10, 32)
		if err != nil || position < 1 || seconds == 0 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		visiblePost = int32(position)
	}
	if len(positions) == 0 && visiblePost == 0 {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	confirmed, err := app.store.recordReading(r.Context(), user.ID, topicID, positions, visiblePost, seconds)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		w.WriteHeader(http.StatusNotFound)
	case err != nil:
		slog.WarnContext(r.Context(), "record reading", "error", err)
		w.WriteHeader(http.StatusServiceUnavailable)
	default:
		if r.Header.Get("Accept") == "application/json" {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(struct {
				Read []int32 `json:"read"`
			}{Read: confirmed})
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s store) recordReading(ctx context.Context, userID, topicID int64, positions []int32, visiblePost int32, seconds int) ([]int32, error) {
	var confirmed []int32
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// Serialize read receipts with writes that can hide or destroy a reply.
		if err := tx.QueryRow(ctx, `SELECT id FROM topics WHERE id = $1 FOR SHARE`, topicID).Scan(&topicID); err != nil {
			return err
		}
		now := time.Now().UTC()
		var inserted int
		var validTimePosition, countsForTrust bool
		if err := tx.QueryRow(ctx, `WITH visible AS (
			SELECT p.id, p.position, p.counts_for_trust FROM posts p JOIN topics t ON t.id = p.topic_id JOIN nodes n ON n.id = t.node_id
			WHERE p.topic_id = $2 AND (p.position = ANY($3) OR p.position = $5) AND `+topics.PublicFilter+` AND NOT p.is_hidden
			AND (p.position = 1 OR NOT EXISTS (SELECT 1 FROM user_blocks WHERE user_id = $1 AND blocked_id = p.author_id))
		), read_posts AS (
			INSERT INTO trust_post_reads (user_id, post_id, first_read_at)
			SELECT $1, id, $4 FROM visible WHERE position = ANY($3) ORDER BY id ON CONFLICT DO NOTHING RETURNING post_id
		) SELECT ARRAY(SELECT position FROM visible WHERE position = ANY($3) ORDER BY position),
			(SELECT count(*) FROM read_posts r JOIN visible v ON v.id=r.post_id WHERE v.counts_for_trust),
			EXISTS (SELECT 1 FROM visible WHERE position = $5),
			EXISTS (SELECT 1 FROM visible WHERE position = $5 AND counts_for_trust)`,
			userID, topicID, positions, now, visiblePost).Scan(&confirmed, &inserted, &validTimePosition, &countsForTrust); err != nil {
			return err
		}
		if len(confirmed) == 0 && !validTimePosition {
			return pgx.ErrNoRows
		}
		if visiblePost != 0 && !countsForTrust {
			seconds = 0
		}
		if seconds > 0 {
			var err error
			seconds, err = creditReadingTime(ctx, tx, userID, now, seconds)
			if err != nil {
				return err
			}
		}
		if seconds == 0 && inserted == 0 {
			return nil
		}
		_, err := tx.Exec(ctx, `INSERT INTO trust_visit_days (user_id, day, reading_seconds, posts_read)
			VALUES ($1, ($2::timestamptz AT TIME ZONE 'UTC')::date, $3, $4)
			ON CONFLICT (user_id, day) DO UPDATE SET reading_seconds = trust_visit_days.reading_seconds + EXCLUDED.reading_seconds,
			posts_read = trust_visit_days.posts_read + EXCLUDED.posts_read`, userID, now, seconds, inserted)
		return err
	})
	return confirmed, err
}

func creditReadingTime(ctx context.Context, tx pgx.Tx, userID int64, now time.Time, seconds int) (int, error) {
	if _, err := tx.Exec(ctx, `INSERT INTO trust_reading_clock (user_id, sampled_at) VALUES ($1, 'epoch')
		ON CONFLICT DO NOTHING`, userID); err != nil {
		return 0, err
	}
	var last time.Time
	if err := tx.QueryRow(ctx, `SELECT sampled_at FROM trust_reading_clock WHERE user_id = $1 FOR UPDATE`, userID).Scan(&last); err != nil {
		return 0, err
	}
	seconds = min(seconds, int(now.Sub(last)/time.Second))
	if seconds <= 0 {
		return 0, nil
	}
	_, err := tx.Exec(ctx, `UPDATE trust_reading_clock SET sampled_at = $2 WHERE user_id = $1`, userID, now)
	return seconds, err
}
