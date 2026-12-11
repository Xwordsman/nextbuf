package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"nextbuf/internal/forum/pagination"
	"nextbuf/internal/forum/points"
	"nextbuf/internal/forum/topics"
	"nextbuf/internal/forum/trust"
)

var errRestrictedReplyAction = errors.New("楼层内容因作者受到处罚而暂时隐藏，当前无法互动。")

func (app *web) replyAction(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	position, err := strconv.ParseInt(r.PathValue("position"), 10, 32)
	if err != nil || position < 1 {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	if !parseForm(w, r) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	kind, state := r.PostForm.Get("kind"), r.PostForm.Get("enabled")
	isVote := kind == "like" || kind == "dislike"
	if (!isVote && kind != "bookmark" && kind != "block") || (state != "true" && state != "false") {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	topicID, ok := app.routeTopic(w, r, actor)
	if !ok {
		return
	}
	enabled := state == "true"
	result, err := app.store.setReplyAction(r.Context(), topicID, int(position), actor.ID, kind, enabled)
	if err != nil {
		var rate *trustRateError
		status := 0
		if errors.As(err, &rate) {
			status = http.StatusTooManyRequests
		} else if errors.Is(err, points.ErrInsufficient) {
			status = http.StatusUnprocessableEntity
		} else if errors.Is(err, errRestrictedReplyAction) {
			status = http.StatusForbidden
		}
		if status != 0 {
			if r.Header.Get("Accept") == "application/json" {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Cache-Control", "no-store")
				w.WriteHeader(status)
				_ = json.NewEncoder(w).Encode(map[string]string{"message": err.Error()})
			} else {
				http.Error(w, err.Error(), status)
			}
			return
		}
		app.contentError(w, r, err)
		return
	}
	if isVote && r.Header.Get("Accept") == "application/json" {
		if currentSite(r).Points.Enabled {
			result.PointBalance = strconv.FormatInt(result.balance, 10)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(result)
		return
	}
	presentation := replyPresentation(r)
	links := currentSite(r).Links
	if position == 1 && kind == "block" {
		query, _ := pagination.ReadRequest(r.URL.Query())
		seeOther(w, r, presentation.ViewURL(links.TopicPath(topicID), "", threadCursorQuery(query)))
		return
	}
	if presentation.ReplyView != (topics.ReplyView{}) {
		seeOther(w, r, presentation.ReplyURL(links, topicID, int(position), false))
		return
	}
	if isVote || position == 1 {
		seeOther(w, r, presentation.Link(links.replyPageURL(topicID, int(position), false)))
		return
	}
	seeOther(w, r, presentation.Link(links.ReplyLocation(topicID, int(position))))
}

type replyActionResult struct {
	Liked        bool   `json:"liked"`
	Likes        int64  `json:"likes"`
	Disliked     bool   `json:"disliked"`
	Dislikes     int64  `json:"dislikes"`
	PointBalance string `json:"pointBalance,omitempty"`
	balance      int64
}

func (s store) setReplyAction(ctx context.Context, topicID int64, position int, actorID int64, kind string, enabled bool) (replyActionResult, error) {
	var response replyActionResult
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		topic, err := lockTopic(ctx, tx, topicID)
		if err != nil {
			return err
		}
		if topic.hidden {
			return pgx.ErrNoRows
		}
		var postID, authorID int64
		err = tx.QueryRow(ctx, `SELECT id, author_id FROM posts WHERE topic_id = $1 AND position = $2 AND NOT is_hidden AND deleted_at IS NULL`,
			topicID, position).Scan(&postID, &authorID)
		if err != nil {
			return err
		}
		if actorID == authorID && kind != "bookmark" {
			return errPostOwner
		}
		if kind == "block" {
			return setMemberBlock(ctx, tx, actorID, authorID, enabled)
		}
		isVote := kind == "like" || kind == "dislike"
		likeEnabled := kind == "like" && enabled
		if isVote || kind == "bookmark" && enabled {
			if err := points.LockUsers(ctx, tx, actorID, authorID); err != nil {
				return err
			}
			restricted, err := restrictedPostAuthor(ctx, tx, authorID)
			if err != nil {
				return err
			}
			if restricted {
				return errRestrictedReplyAction
			}
		}
		var pointSettings points.Settings
		if likeEnabled {
			pointSettings, err = points.LoadSettings(ctx, tx)
			if err != nil {
				return err
			}
		}
		policy, err := lockTrustPolicy(ctx, tx, actorID)
		if err != nil {
			return err
		}
		if policy.suspended || isVote && policy.silenced {
			return errTrustPermission
		}
		var removedLike bool
		if isVote && enabled {
			opposite := "dislike"
			if kind == "dislike" {
				opposite = "like"
			}
			removed, err := tx.Exec(ctx, `DELETE FROM reply_reactions WHERE post_id = $1 AND user_id = $2 AND kind = $3`, postID, actorID, opposite)
			if err != nil {
				return err
			}
			removedLike = opposite == "like" && removed.RowsAffected() != 0
		}
		var result pgconn.CommandTag
		if enabled {
			result, err = tx.Exec(ctx, `INSERT INTO reply_reactions (post_id, user_id, kind) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`, postID, actorID, kind)
		} else {
			result, err = tx.Exec(ctx, `DELETE FROM reply_reactions WHERE post_id = $1 AND user_id = $2 AND kind = $3`, postID, actorID, kind)
		}
		if err != nil || !isVote {
			return err
		}
		if removedLike || kind == "like" && result.RowsAffected() != 0 {
			if likeEnabled {
				if err := points.ApplyLike(ctx, tx, pointSettings, topicID, postID, actorID, authorID); err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, `INSERT INTO member_like_notifications (recipient_id, post_id, user_id)
					SELECT $1, $2, $3 WHERE NOT EXISTS (SELECT 1 FROM topic_notification_preferences
					WHERE user_id = $1 AND topic_id = $4 AND level = 'muted')`, authorID, postID, actorID, topicID); err != nil {
					return err
				}
			}
			if err := recordForumEvent(ctx, tx, visibilityEvent(likeEnabled, "post_liked", "post_unliked"), topic.nodeID, topicID, postID, actorID); err != nil {
				return err
			}
			if likeEnabled && !policy.isAdmin {
				if err := checkActionLimit(ctx, tx, actorID, trust.ForLevel(policy.level, policy.override).DailyLikes, "like"); err != nil {
					return err
				}
			}
		}
		return tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE kind = 'like'),
			count(*) FILTER (WHERE kind = 'dislike'),
			COALESCE(bool_or(kind = 'like') FILTER (WHERE user_id = $2), false),
			COALESCE(bool_or(kind = 'dislike') FILTER (WHERE user_id = $2), false),
			(SELECT copper_balance FROM users WHERE id = $2)
			FROM reply_reactions WHERE post_id = $1 AND kind IN ('like', 'dislike')`, postID, actorID).
			Scan(&response.Likes, &response.Dislikes, &response.Liked, &response.Disliked, &response.balance)
	})
	return response, err
}

const bookmarksPath = "/bookmarks"
const bookmarkPageSize = 20

type replyBookmark struct {
	ID       int64
	TopicID  int64
	Position int
	Title    string
	Author   string
	Username string
}

func (app *web) bookmarks(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	request, err := pagination.ReadRequest(r.URL.Query())
	if err != nil {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	var cursor int64
	if request.Cursor != "" {
		cursor, err = strconv.ParseInt(request.Cursor, 10, 64)
		if err != nil || cursor < 1 {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
	}
	if r.URL.Query().Get("tab") == "nodes" {
		items, err := app.store.nodeBookmarks(r.Context(), actor.ID, cursor, request.Before)
		if err != nil {
			app.databaseError(w, r, err)
			return
		}
		items, links := pagination.Slice(items, bookmarkPageSize, request, bookmarksPath+"?tab=nodes", func(item nodeBookmark) string {
			return strconv.FormatInt(item.ID, 10)
		})
		app.render(w, r, http.StatusOK, view{Kind: "bookmarks", Title: "我的收藏", User: actor,
			NodeBookmarks: items, NodeBookmarksActive: true, Links: links})
		return
	}
	items, err := app.store.replyBookmarks(r.Context(), actor.ID, cursor, request.Before)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	items, links := pagination.Slice(items, bookmarkPageSize, request, bookmarksPath, func(item replyBookmark) string {
		return strconv.FormatInt(item.ID, 10)
	})
	app.render(w, r, http.StatusOK, view{Kind: "bookmarks", Title: "我的收藏", User: actor, Bookmarks: items, Links: links})
}

const replyBookmarkSource = `FROM reply_reactions b JOIN posts p ON p.id = b.post_id
		JOIN topics t ON t.id = p.topic_id JOIN nodes n ON n.id = t.node_id
		JOIN users u ON u.id = p.author_id
		WHERE b.kind = 'bookmark' AND b.user_id = $1 AND NOT p.is_hidden AND ` + topics.PublicFilter

func (s store) replyBookmarks(ctx context.Context, actorID, cursor int64, before bool) ([]replyBookmark, error) {
	query := `SELECT p.id, t.id, p.position, t.title, u.display_name,
		CASE WHEN p.deleted_at IS NULL AND p.destroyed_at IS NULL AND u.account_closed_at IS NULL THEN u.username ELSE '' END
		` + replyBookmarkSource
	if before {
		query += ` AND p.id > $2 ORDER BY p.id ASC LIMIT $3`
	} else {
		query += ` AND ($2 = 0 OR p.id < $2) ORDER BY p.id DESC LIMIT $3`
	}
	rows, err := s.pool.Query(ctx, query, actorID, cursor, bookmarkPageSize+1)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[replyBookmark])
}
