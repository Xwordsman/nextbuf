package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"

	"github.com/jackc/pgx/v5"

	"nextbuf/internal/forum/media"
	"nextbuf/internal/plugins/markdown"
)

const inlinePrefix = "inline-"

var errInlineImage = errors.New("正文中有图片已过期或不可用，请删除后重新上传。")

func (app *web) uploadInlineImage(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	site := currentSite(r)
	if !site.Open || !site.Markdown.Enabled {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	fail := func(status int, message string) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": message})
	}
	if actor.Silenced {
		fail(http.StatusForbidden, "当前账号无法上传图片。")
		return
	}
	files, message, status := app.readUploadForm(w, r, false)
	if message != "" {
		fail(status, message)
		return
	}
	if len(files) != 1 || !files[0].IsImage() {
		fail(http.StatusUnprocessableEntity, "请选择一张允许上传的图片。")
		return
	}
	// Inline URLs must stay unique even when normal files use their original name or digest.
	files[0].Key = inlinePrefix + randUUID() + filepath.Ext(files[0].Key)
	files[0].Inline = true
	ctx := r.Context()
	err := app.store.writeWithUploads(ctx, files, func(tx pgx.Tx) error {
		policy, err := lockTrustPolicy(ctx, tx, actor.ID)
		if err != nil {
			return err
		}
		if policy.suspended || policy.silenced {
			return errTrustPermission
		}
		return saveUploads(ctx, tx, files, actor.ID, nil, nil, "")
	})
	switch {
	case errors.Is(err, errTrustPermission):
		fail(http.StatusForbidden, "当前账号无法上传图片。")
	case errors.Is(err, errUploadQuota):
		fail(http.StatusTooManyRequests, err.Error())
	case errors.Is(err, errPostFileLimit):
		fail(http.StatusUnprocessableEntity, err.Error())
	case err != nil:
		fail(http.StatusInternalServerError, "图片上传失败，请重试。")
	default:
		_ = json.NewEncoder(w).Encode(map[string]string{"url": files[0].URL()})
	}
}

func inlineImageKeys(body string, enabled bool) ([]string, error) {
	keys := []string{}
	if !enabled || !strings.Contains(body, inlinePrefix) && !strings.Contains(body, "blob:") {
		return keys, nil
	}
	images, _ := markdown.ImageContent(body)
	seen := make(map[string]bool)
	for _, src := range images {
		if strings.HasPrefix(src, "blob:") {
			return nil, errInlineImage
		}
		if !strings.HasPrefix(src, media.UploadURLPrefix+inlinePrefix) {
			continue
		}
		u, err := url.Parse(src)
		if err != nil {
			return nil, errInlineImage
		}
		key := strings.TrimPrefix(u.Path, media.UploadURLPrefix)
		if media.ValidUploadKey(key) && !seen[key] {
			keys = append(keys, key)
			seen[key] = true
		}
	}
	return keys, nil
}

type uploadTarget struct {
	post, review int64
	draft        string
}

// A published URL can be referenced elsewhere but never changes ownership. Only
// the uploader can claim a temporary image, in the transaction saving the body.
func (target uploadTarget) syncImages(ctx context.Context, tx pgx.Tx, owner int64, body string, enabled, replacing bool) error {
	keys, err := inlineImageKeys(body, enabled)
	if err != nil {
		return err
	}
	if replacing {
		_, err = tx.Exec(ctx, `UPDATE uploads SET post_id = NULL, topic_draft = NULL,
			delete_after = statement_timestamp() + interval '24 hours'
			WHERE inline_image AND (post_id = $1 OR topic_draft = $2) AND NOT key = ANY($3)`, target.post, target.draft, keys)
		if err != nil {
			return err
		}
	}
	if len(keys) == 0 {
		return nil
	}
	result, err := tx.Exec(ctx, `UPDATE uploads SET post_id = NULLIF($1::bigint, 0), content_review_id = NULLIF($2::bigint, 0),
		topic_draft = NULLIF($3, ''), delete_after = NULL WHERE key = ANY($4) AND owner_id = $5 AND inline_image
		AND post_id IS NULL AND content_review_id IS NULL AND topic_draft IS NULL AND delete_after > statement_timestamp()`,
		target.post, target.review, target.draft, keys, owner)
	if err != nil {
		return err
	}
	if result.RowsAffected() < int64(len(keys)) {
		var found int
		err = tx.QueryRow(ctx, `SELECT count(*) FROM uploads WHERE key = ANY($1) AND delete_after IS NULL
			AND (post_id IS NOT NULL OR content_review_id = $2 OR topic_draft = $3 AND owner_id = $4)`,
			keys, target.review, target.draft, owner).Scan(&found)
		if err != nil {
			return err
		}
		if found != len(keys) {
			return errInlineImage
		}
	}
	if result.RowsAffected() > 0 {
		return target.checkLimit(ctx, tx)
	}
	return nil
}

func (target uploadTarget) checkLimit(ctx context.Context, tx pgx.Tx) error {
	var limit, count int
	err := tx.QueryRow(ctx, `SELECT COALESCE((upload_settings->>'post_limit')::int, $4),
		(SELECT count(*) FROM uploads WHERE post_id = $1 OR content_review_id = $2 OR topic_draft = $3)
		FROM site_settings WHERE singleton FOR SHARE`, target.post, target.review, target.draft, maxPostFiles).Scan(&limit, &count)
	if err == nil && count > limit {
		return errPostFileLimit
	}
	return err
}
