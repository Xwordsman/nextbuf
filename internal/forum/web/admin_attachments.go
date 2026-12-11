package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"nextbuf/internal/forum/media"
	"nextbuf/internal/forum/pagination"
)

const adminAttachmentsPath = adminPath + "/forum/attachments"
const adminAttachmentPageSize = 25

type adminAttachment struct {
	Key, Name, MediaType, Directory string
	OwnerID                         int64
	Owner, Username                 string
	CreatedAt                       time.Time
	TopicID                         int64
	Topic                           string
	Position                        int
	ReviewID                        int64
	Size                            *int64
}

func (f adminAttachment) Path() string      { return adminAttachmentsPath + "/" + f.Key }
func (f adminAttachment) Extension() string { return filepath.Ext(f.Key) }
func (f adminAttachment) IsImage() bool     { return strings.HasPrefix(f.MediaType, "image/") }

func (f adminAttachment) TopicLocation(back string) string {
	query := url.Values{"attachments": {strings.TrimPrefix(back, "?")}}
	location := url.URL{Path: adminTopicsPath + "/" + strconv.FormatInt(f.TopicID, 10)}
	if f.Position > 0 {
		setReplyPageCursor(query, f.Position)
		location.Fragment = "post-" + strconv.Itoa(f.Position)
	}
	location.RawQuery = query.Encode()
	return location.String()
}

func (f adminAttachment) ReviewLocation(back string) string {
	query := url.Values{"id": {strconv.FormatInt(f.ReviewID, 10)}, "attachments": {strings.TrimPrefix(back, "?")}}
	return adminReviewPath + "?" + query.Encode()
}

func (f adminAttachment) SizeLabel() string {
	if f.Size == nil {
		return "文件缺失"
	}
	if *f.Size < 1024 {
		return fmt.Sprintf("%d B", *f.Size)
	}
	if *f.Size < 1024*1024 {
		return fmt.Sprintf("%.1f KB", float64(*f.Size)/1024)
	}
	return fmt.Sprintf("%.1f MB", float64(*f.Size)/(1024*1024))
}

type adminAttachmentsView struct {
	Items                                []adminAttachment
	Query, Type, Extension, Owner, Topic string
	Total                                int64
	Back                                 string
	Deleted                              bool
	File                                 adminAttachment
}

const adminAttachmentActive = `NOT f.is_avatar AND f.delete_after IS NULL
	AND NOT EXISTS (SELECT 1 FROM content_reviews review WHERE review.id = f.content_review_id AND review.resolved_at IS NOT NULL)`

const adminAttachmentSource = ` FROM uploads f JOIN users u ON u.id = f.owner_id
	LEFT JOIN posts p ON p.id = f.post_id
	LEFT JOIN content_reviews c ON c.id = f.content_review_id
	LEFT JOIN topics t ON t.id = COALESCE(p.topic_id, c.topic_id)
	WHERE ` + adminAttachmentActive

const adminAttachmentColumns = `SELECT f.key, f.original_name, f.media_type, f.directory,
	f.owner_id, u.display_name, u.username, f.created_at, COALESCE(t.id, 0),
	COALESCE(t.title, c.payload->>'Title', ''), COALESCE(p.position, 0), COALESCE(c.id, 0)`

const adminAttachmentFilters = adminAttachmentSource + `
	AND ($1 = '' OR strpos(lower(f.original_name), lower($1)) > 0)
	AND CASE $2::text WHEN 'image' THEN f.media_type LIKE 'image/%' WHEN 'file' THEN f.media_type NOT LIKE 'image/%' ELSE true END
	AND ($3 = '' OR split_part(f.key, '.', 2) = $3)
	AND ($4::bigint = 0 OR f.owner_id = $4)
	AND ($5::bigint = 0 OR t.id = $5)`

func adminAttachmentsURL(query url.Values, page int64) string {
	filters := make(url.Values)
	for _, key := range []string{"q", "type", "ext", "owner", "topic"} {
		if value := strings.TrimSpace(query.Get(key)); value != "" && validFeedFilter(value) {
			filters.Set(key, value)
		}
	}
	if page > 1 {
		filters.Set("page", strconv.FormatInt(page, 10))
	}
	return (&url.URL{Path: adminAttachmentsPath, RawQuery: filters.Encode()}).RequestURI()
}

func (app *web) adminAttachments(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	ctx, query := r.Context(), r.URL.Query()
	data := adminAttachmentsView{
		Query: strings.TrimSpace(query.Get("q")), Type: query.Get("type"), Extension: strings.TrimSpace(query.Get("ext")),
		Owner: strings.TrimSpace(query.Get("owner")), Topic: strings.TrimSpace(query.Get("topic")), Deleted: query.Get("result") == "deleted",
	}
	ownerID, topicID := parseAdminNodeID(data.Owner), parseAdminNodeID(data.Topic)
	ext := strings.ToLower(strings.TrimPrefix(data.Extension, "."))
	if !validFeedFilter(data.Query) || data.Type != "" && data.Type != "image" && data.Type != "file" ||
		data.Extension != "" && !media.ValidUploadKey("file."+ext) ||
		data.Owner != "" && ownerID == 0 || data.Topic != "" && topicID == 0 {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	args := []any{data.Query, data.Type, ext, ownerID, topicID}
	if err := app.store.pool.QueryRow(ctx, `SELECT count(*)`+adminAttachmentFilters, args...).Scan(&data.Total); err != nil {
		app.databaseError(w, r, err)
		return
	}
	page := max(1, parseAdminNodeID(query.Get("page")))
	last := max(1, (data.Total+adminAttachmentPageSize-1)/adminAttachmentPageSize)
	if page > last {
		back := adminAttachmentsURL(query, last)
		if data.Deleted {
			back = adminAttachmentDeletedURL(back)
		}
		seeOther(w, r, back)
		return
	}
	rows, err := app.store.pool.Query(ctx, adminAttachmentColumns+adminAttachmentFilters+
		` ORDER BY f.created_at DESC, f.key DESC LIMIT $6 OFFSET $7`, append(args, adminAttachmentPageSize, (page-1)*adminAttachmentPageSize)...)
	if err == nil {
		data.Items, err = pgx.CollectRows(rows, scanAdminAttachment)
	}
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	if root, err := os.OpenRoot("."); err == nil {
		defer root.Close()
		for i := range data.Items {
			file := &data.Items[i]
			if info, err := root.Stat(filepath.Join(file.Directory, file.Key)); err == nil && info.Mode().IsRegular() {
				size := info.Size()
				file.Size = &size
			}
		}
	}
	data.Back = strings.TrimPrefix(adminAttachmentsURL(query, page), adminAttachmentsPath)
	app.render(w, r, http.StatusOK, view{Kind: "admin-attachments", Title: "附件管理", User: actor,
		AdminPage: true, AdminForumPath: adminAttachmentsPath, AdminAttachments: data,
		FeedPages: pagination.Numbered(page, last, func(number int64) string { return adminAttachmentsURL(query, number) })})
}

func scanAdminAttachment(row pgx.CollectableRow) (adminAttachment, error) {
	var f adminAttachment
	err := row.Scan(&f.Key, &f.Name, &f.MediaType, &f.Directory, &f.OwnerID, &f.Owner, &f.Username,
		&f.CreatedAt, &f.TopicID, &f.Topic, &f.Position, &f.ReviewID)
	return f, err
}

func (app *web) adminAttachmentFile(w http.ResponseWriter, r *http.Request, _ sessionUser) {
	key := r.PathValue("key")
	if !media.ValidUploadKey(key) {
		http.NotFound(w, r)
		return
	}
	var directory, name, mediaType string
	err := app.store.pool.QueryRow(r.Context(), `SELECT f.directory, f.original_name, f.media_type FROM uploads f
		WHERE f.key = $1 AND `+adminAttachmentActive, key).Scan(&directory, &name, &mediaType)
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	serveStoredUpload(w, r, directory, key, name, mediaType, r.URL.Query().Has("download"))
}

func (app *web) adminAttachmentDelete(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	key := r.PathValue("key")
	if !media.ValidUploadKey(key) {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	ctx, query := r.Context(), r.URL.Query()
	back := adminAttachmentsURL(query, parseAdminNodeID(query.Get("page")))
	if r.Method == http.MethodPost {
		if !parseForm(w, r) {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
		version, err := strconv.ParseInt(r.PostForm.Get("created"), 10, 64)
		if err != nil {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
		if err := app.store.deleteAdminAttachment(ctx, actor.ID, key, time.UnixMicro(version)); err != nil {
			app.contentError(w, r, err)
			return
		}
		seeOther(w, r, adminAttachmentDeletedURL(back))
		return
	}
	rows, err := app.store.pool.Query(ctx, adminAttachmentColumns+adminAttachmentSource+` AND f.key = $1`, key)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	file, err := pgx.CollectOneRow(rows, scanAdminAttachment)
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	app.render(w, r, http.StatusOK, view{Kind: "admin-attachment-delete", Title: "删除附件", User: actor,
		AdminPage: true, AdminForumPath: adminAttachmentsPath, AdminAttachments: adminAttachmentsView{File: file, Back: back}})
}

func adminAttachmentDeletedURL(back string) string {
	destination, _ := url.Parse(back)
	filters := destination.Query()
	filters.Set("result", "deleted")
	destination.RawQuery = filters.Encode()
	return destination.RequestURI()
}

func (s store) deleteAdminAttachment(ctx context.Context, actorID int64, key string, created time.Time) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		policy, err := lockTrustPolicy(ctx, tx, actorID)
		if err != nil {
			return err
		}
		if !policy.canManageForum() {
			return errTrustPermission
		}
		// An old confirmation must not delete a newer upload that reused the name.
		result, err := tx.Exec(ctx, `UPDATE uploads f SET post_id = NULL, content_review_id = NULL, delete_after = statement_timestamp()
			WHERE f.key = $1 AND f.created_at = $2 AND `+adminAttachmentActive, key, created)
		if err == nil && result.RowsAffected() == 0 {
			return pgx.ErrNoRows
		}
		return err
	})
}
