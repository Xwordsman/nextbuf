package web

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	"github.com/jackc/pgx/v5"

	"nextbuf/internal/forum/media"
	"nextbuf/internal/forum/points"
	"nextbuf/internal/plugins/aiagents"
	"nextbuf/internal/plugins/postenhance"
)

const adminReviewPath = adminSecurityPath + "/review"

var errReviewRejected = errors.New("这次提交已被拒绝，请修改内容后重新提交。")

type reviewPayload struct {
	Title, Body, Node          string
	Tags                       []string `json:",omitzero"` // On edit, nil preserves existing tags and [] clears them.
	Position, Target, Revision int
	MetadataOnly, CanMove      bool
	AdminEdit                  bool
	FrontStaffEdit             bool                  `json:",omitempty"`
	LegacyLottery              bool                  `json:",omitempty"`
	Purchase                   *postenhance.Purchase `json:",omitempty"`
	Markdown                   bool
	TitleChanged, BodyChanged  bool
	Activity                   postenhance.Config `json:",omitzero"`
	AIJob                      int64              `json:",omitempty"`
}

type contentReviewItem struct {
	ID           int64
	Author, Kind string
	TopicID      int64
	Content      reviewPayload
	Attachments  []media.Attachment
}

type adminContentReviewView struct {
	ID                    int64
	AttachmentBack, Error string
	Items                 []contentReviewItem
}

type contentWriteSettings struct {
	security         securitySettings
	posting          postingSettings
	requireReplyText bool
}

func writableNodeID(ctx context.Context, tx pgx.Tx, slug string, reviewID int64) (int64, error) {
	var id int64
	// Pending reviews keep the slug selected at submission time.
	query := `SELECT id FROM nodes WHERE slug = $1 AND is_public FOR SHARE`
	if reviewID > 0 {
		query = `SELECT n.id FROM node_slugs a JOIN nodes n ON n.id = a.node_id WHERE a.slug = $1 AND n.is_public FOR SHARE OF n`
	}
	err := tx.QueryRow(ctx, query, slug).Scan(&id)
	return id, err
}

func loadContentWriteSettings(ctx context.Context, tx pgx.Tx, reviewID int64) (contentWriteSettings, error) {
	var settings contentWriteSettings
	if reviewID > 0 {
		return settings, nil
	}
	err := tx.QueryRow(ctx, `SELECT security_settings, topic_min_length, reply_min_length, title_min_length,
		COALESCE((markdown_settings->>'require_reply_text')::boolean, false) FROM site_settings WHERE singleton FOR SHARE`).
		Scan(&settings.security, &settings.posting.TopicMinLength, &settings.posting.ReplyMinLength, &settings.posting.TitleMinLength, &settings.requireReplyText)
	return settings, err
}

func (s store) writeContent(ctx context.Context, uploads []pendingUpload, write func(pgx.Tx) error) error {
	queued := false
	err := s.writeWithUploads(ctx, uploads, func(tx pgx.Tx) error {
		err := write(tx)
		queued = errors.Is(err, errContentQueued)
		if queued {
			return nil
		}
		return err
	})
	if err == nil && queued {
		return errContentQueued
	}
	return err
}

func filterSubmission(ctx context.Context, tx pgx.Tx, settings contentWriteSettings, kind, submission string, author, topic int64, item *reviewPayload, uploads []pendingUpload, uploadOwner int64) error {
	var resolution string
	err := tx.QueryRow(ctx, `SELECT COALESCE(resolution, '') FROM content_reviews WHERE author_id = $1 AND kind = $2 AND submission = $3`,
		author, kind, submission).Scan(&resolution)
	switch {
	case err == nil && resolution == "rejected":
		return errReviewRejected
	case err == nil:
		return errContentQueued
	case !errors.Is(err, pgx.ErrNoRows):
		return err
	}
	var title, body *string
	if kind == "topic" || item.TitleChanged {
		title = &item.Title
	}
	if kind != "edit" || item.BodyChanged {
		body = &item.Body
	}
	minLength := settings.posting.MinLength(item.Position)
	if kind == "reply" {
		minLength = settings.posting.ReplyMinLength
	}
	imageReply := body != nil && item.Markdown && (kind == "reply" || kind == "edit" && item.Position > 1) && strings.Contains(*body, "![")
	if imageReply {
		// Apply the minimum to the filtered text, excluding image markup.
		minLength = 0
	}
	queued, err := settings.security.filterContent(title, body, minLength, settings.posting.TitleMinLength, item.Markdown)
	if err == nil && imageReply {
		err = checkImageReply(*body, settings.posting.ReplyMinLength, settings.requireReplyText)
	}
	if err != nil || !queued {
		return err
	}
	var id int64
	err = tx.QueryRow(ctx, `INSERT INTO content_reviews (author_id, kind, submission, topic_id, payload)
		VALUES ($1, $2, $3, NULLIF($4, 0), $5) RETURNING id`, author, kind, submission, topic, item).Scan(&id)
	if err != nil {
		return err
	}
	if err := saveUploads(ctx, tx, uploads, uploadOwner, nil, &id, ""); err != nil {
		return err
	}
	if err := (uploadTarget{review: id}).syncImages(ctx, tx, uploadOwner, item.Body, item.Markdown, false); err != nil {
		return err
	}
	return errContentQueued
}

func saveContentUploads(ctx context.Context, tx pgx.Tx, uploads []pendingUpload, owner, post, reviewID int64, body string, markdown, replacing bool) error {
	if reviewID > 0 {
		if _, err := tx.Exec(ctx, `UPDATE uploads SET post_id = $1, content_review_id = NULL WHERE content_review_id = $2`, post, reviewID); err != nil {
			return err
		}
	} else if err := saveUploads(ctx, tx, uploads, owner, &post, nil, ""); err != nil {
		return err
	}
	return (uploadTarget{post: post}).syncImages(ctx, tx, owner, body, markdown, replacing)
}

func (app *web) contentQueued(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	app.render(w, r, http.StatusAccepted, view{Kind: "content-queued", User: actor,
		Title: "已提交审核", Description: errContentQueued.Error(), Status: http.StatusAccepted})
}

func (app *web) adminContentReviews(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	ctx, query := r.Context(), r.URL.Query()
	status := http.StatusOK
	data := view{Kind: "admin-content-review", Title: "敏感词审核", User: actor, AdminPage: true}
	id := parseAdminNodeID(query.Get("id"))
	if query.Has("id") && id == 0 {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	data.Review.ID = id
	if id != 0 && query.Has("attachments") {
		filters, err := url.ParseQuery(query.Get("attachments"))
		if err != nil {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
		data.Review.AttachmentBack = adminAttachmentsURL(filters, parseAdminNodeID(filters.Get("page")))
	}
	if r.Method == http.MethodPost {
		if !parseForm(w, r) {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
		reviewID := parseAdminNodeID(r.PostForm.Get("review_id"))
		action := r.PostForm.Get("action")
		if reviewID == 0 || id != 0 && reviewID != id || action != "approved" && action != "rejected" {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
		err := app.store.resolveContentReview(ctx, actor.ID, reviewID, action)
		var rate *trustRateError
		switch {
		case err == nil:
			back := data.Review.AttachmentBack
			if back == "" {
				back = adminReviewPath
			}
			seeOther(w, r, back)
			return
		case errors.Is(err, errPostFileLimit), errors.Is(err, errInlineImage),
			errors.Is(err, errAgentPermission), errors.Is(err, aiagents.ErrDisabled), errors.Is(err, aiagents.ErrAccount), errors.Is(err, aiagents.ErrJob), errors.Is(err, aiagents.ErrTarget), errors.Is(err, aiagents.ErrSkip),
			errors.Is(err, postenhance.ErrDisabled), errors.Is(err, postenhance.ErrLotteryLimits), errors.Is(err, postenhance.ErrLotteryTime),
			errors.Is(err, postenhance.ErrClosed), errors.Is(err, postenhance.ErrFull), errors.Is(err, postenhance.ErrDenied),
			errors.Is(err, postenhance.ErrLotteryLevel), errors.Is(err, postenhance.ErrLotteryTickets), errors.Is(err, postenhance.ErrLotteryChanged), errors.Is(err, postenhance.ErrReply):
			status, data.Review.Error = http.StatusConflict, err.Error()
		case errors.Is(err, errEditConflict), errors.Is(err, errReplyTarget), errors.Is(err, errNodeUnavailable),
			errors.Is(err, pgx.ErrNoRows), errors.Is(err, errTopicLocked), errors.Is(err, points.ErrInsufficient),
			errors.Is(err, errTrustPermission), errors.Is(err, errPostOwner), errors.Is(err, postenhance.ErrInvalid), errors.As(err, &rate):
			status = http.StatusConflict
			data.Review.Error = "当前无法发布这条内容。请检查原帖版本、节点、楼层和作者的发帖权限，或拒绝这次提交。"
		default:
			app.databaseError(w, r, err)
			return
		}
	}
	statement := `SELECT c.id, u.username, c.kind, COALESCE(c.topic_id, 0), c.payload,
		COALESCE((SELECT jsonb_agg(jsonb_build_object('key', f.key, 'name', f.original_name, 'media_type', f.media_type) ORDER BY f.key)
			FROM uploads f WHERE f.content_review_id = c.id), '[]'::jsonb)
		FROM content_reviews c JOIN users u ON u.id = c.author_id WHERE c.resolved_at IS NULL`
	var args []any
	if id != 0 {
		statement += ` AND c.id = $1`
		args = []any{id}
	} else {
		statement += ` ORDER BY c.id LIMIT 25`
	}
	rows, err := app.store.pool.Query(ctx, statement, args...)
	if err == nil {
		data.Review.Items, err = pgx.CollectRows(rows, pgx.RowToStructByPos[contentReviewItem])
	}
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	if id != 0 && len(data.Review.Items) == 0 && status == http.StatusOK {
		status = http.StatusNotFound
		data.Review.Error = "这条待审内容已处理或已不存在。"
	}
	app.render(w, r, status, data)
}

func (s store) resolveContentReview(ctx context.Context, actor, id int64, action string) error {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var content reviewPayload
		var author, topic int64
		var kind, submission string
		var settings aiagents.Settings
		if action == "approved" {
			// Topic writes, including permanent deletion, lock the parent first.
			var aiJob int64
			err := tx.QueryRow(ctx, `SELECT COALESCE(topic_id, 0), COALESCE((payload->>'AIJob')::bigint,0) FROM content_reviews
				WHERE id = $1 AND resolved_at IS NULL`, id).Scan(&topic, &aiJob)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
			if aiJob != 0 {
				settings, err = activeAISettings(ctx, tx)
				if err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(294618,1)`); err != nil {
					return err
				}
			}
			if topic != 0 {
				if _, err := lockTopicForWrite(ctx, tx, topic, true); err != nil {
					return err
				}
			}
		}
		err := tx.QueryRow(ctx, `SELECT author_id, COALESCE(topic_id, 0), kind, submission, payload FROM content_reviews
			WHERE id = $1 AND resolved_at IS NULL FOR UPDATE`, id).Scan(&author, &topic, &kind, &submission, &content)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if content.AIJob != 0 {
			job, fingerprint, err := aiagents.ReviewJob(ctx, tx, content.AIJob, submission, author)
			if err != nil {
				return err
			}
			if action == "approved" {
				if job.Frontend {
					if !settings.CanReplyAs(job.OperatorID) {
						return errAgentPermission
					}
				} else if _, _, err := checkAITarget(ctx, tx, job, settings, fingerprint); err != nil {
					return err
				}
				job.Title, job.Body = content.Title, content.Body
				topicID, postID, err := publishAIAgent(ctx, tx, job, id, content)
				if err != nil {
					return err
				}
				if err := aiagents.SetResult(ctx, tx, job, "published", "内容审核通过", postID, topicID, fingerprint); err != nil {
					return err
				}
			} else if err := aiagents.SetResult(ctx, tx, job, "failed", "内容审核未通过", 0, 0, fingerprint); err != nil {
				return err
			}
		} else if action == "approved" {
			switch kind {
			case "topic":
				_, err = publishTopicTx(ctx, tx, author, topicForm{Title: content.Title, Body: content.Body, Markdown: content.Markdown, Node: content.Node, Tags: content.Tags, Submission: submission, Activity: content.Activity}, id)
			case "reply":
				if content.Purchase != nil {
					_, _, err = buyLotteryTx(ctx, tx, topic, author, *content.Purchase, content.Body, id)
				} else {
					_, err = publishReplyTx(ctx, tx, topic, author, replyForm{Body: content.Body, Markdown: content.Markdown, Target: content.Target, Submission: submission, legacyLottery: content.LegacyLottery}, id)
				}
			case "edit":
				err = saveEditTx(ctx, tx, topic, author, editForm{Title: content.Title, Tags: content.Tags, Body: content.Body, Markdown: content.Markdown, Node: content.Node,
					Position: content.Position, Revision: content.Revision, MetadataOnly: content.MetadataOnly,
					CanMove: content.CanMove, Admin: content.AdminEdit, FrontStaff: content.FrontStaffEdit}, id)
			}
			if err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, `UPDATE content_reviews SET resolved_at = statement_timestamp(), resolved_by = $2, resolution = $3, payload = '{}' WHERE id = $1`, id, actor, action)
		return err
	})
	if err != nil || action == "approved" {
		return err
	}
	// Keep the upload records for quota enforcement and keep their names reserved.
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		type file struct{ Directory, Key string }
		rows, err := tx.Query(ctx, `SELECT f.directory, f.key FROM uploads f JOIN content_reviews c ON c.id = f.content_review_id
			WHERE c.id = $1 AND c.resolution = 'rejected' ORDER BY f.key FOR UPDATE OF f`, id)
		if err != nil {
			return err
		}
		files, err := pgx.CollectRows(rows, pgx.RowToStructByPos[file])
		if err != nil {
			return err
		}
		for _, saved := range files {
			if err := media.RemoveUploadFile(saved.Directory, saved.Key); err != nil {
				slog.WarnContext(ctx, "remove rejected upload", "review", id, "error", err)
			}
		}
		return nil
	})
	if err != nil {
		slog.WarnContext(ctx, "clean up rejected uploads", "review", id, "error", err)
	}
	return nil
}
