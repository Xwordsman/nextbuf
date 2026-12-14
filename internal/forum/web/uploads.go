package web

import (
	"context"
	"crypto/md5"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/HugoSmits86/nativewebp"
	"github.com/jackc/pgx/v5"
	"golang.org/x/image/bmp"
	_ "golang.org/x/image/webp"

	"nextbuf/internal/forum/media"
	"nextbuf/internal/forum/topics"
	"nextbuf/internal/plugins/blackhouse"
	"nextbuf/internal/plugins/markdown"
)

const maxPostFiles = 5

var uploadImageTypes = map[string]string{
	"jpg": "image/jpeg", "jpeg": "image/jpeg", "png": "image/png", "gif": "image/gif",
	"webp": "image/webp", "bmp": "image/bmp",
}

var unsafeUploadName = regexp.MustCompile(`[^\pL\pM\pN_-]+`)
var errUploadQuota = errors.New("已达到今天的上传文件数量上限。")
var errPostFileLimit = errors.New("附件数量超过站点当前允许的上限。")

type pendingUpload struct {
	media.Attachment
	file          *multipart.FileHeader
	directory     string
	convertToWebP bool
	watermark     *media.Watermark
	written       bool
}

func multipartUpload(r *http.Request) bool {
	return r.Method == http.MethodPost && strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "multipart/form-data")
}

func requestTimeout(r *http.Request) time.Duration {
	if multipartUpload(r) {
		return 90 * time.Second
	}
	if r.Method == http.MethodPost {
		switch r.URL.Path {
		case memberSettingsPath:
			return 15 * time.Second
		case adminAIAgentsPath:
			return 35 * time.Second
		}
	}
	return 4 * time.Second
}

func (app *web) readUploadForm(w http.ResponseWriter, r *http.Request, avatar bool) ([]pendingUpload, string, int) {
	if !multipartUpload(r) && !avatar {
		if !parseFormWithLimit(w, r, postFormLimit) {
			return nil, "无法读取表单，请重新填写后提交。", http.StatusBadRequest
		}
		return nil, "", 0
	}
	site := currentSite(r)
	settings := site.Uploads
	count, perFile := settings.PostFileLimit(), max(settings.ImageMB, settings.AttachmentMB)
	field := "attachments"
	if avatar {
		count, perFile, field = 1, settings.AvatarMB, "avatar"
	} else if r.URL.Path == markdownImagePath {
		count, perFile = min(count, 1), settings.ImageMB
	}
	// Allow slow file uploads while keeping the normal timeout for other forms.
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(80 * time.Second))
	r.Body = http.MaxBytesReader(w, r.Body, int64(max(1, count)*perFile)<<20+postFormLimit)
	if err := r.ParseMultipartForm(512 << 10); err != nil {
		var limit *http.MaxBytesError
		if errors.As(err, &limit) || errors.Is(err, multipart.ErrMessageTooLarge) {
			return nil, "上传内容超过大小限制。", http.StatusRequestEntityTooLarge
		}
		return nil, "无法读取上传表单。", http.StatusBadRequest
	}
	files := r.MultipartForm.File[field]
	if count == 0 && len(files) > 0 {
		return nil, "站点已关闭帖子图片和附件上传。", http.StatusUnprocessableEntity
	}
	if len(files) > count || avatar && len(files) != 1 {
		return nil, fmt.Sprintf("请选择 %d 个以内的文件。", count), http.StatusUnprocessableEntity
	}
	var uploads []pendingUpload
	loadWatermark := sync.OnceValues(func() (*media.Watermark, error) {
		return app.store.watermarkOverlay(r.Context(), site.Watermark)
	})
	for _, file := range files {
		upload, err := prepareUpload(file, site, avatar, loadWatermark)
		if err != nil {
			return nil, err.Error(), http.StatusUnprocessableEntity
		}
		uploads = append(uploads, upload)
	}
	return uploads, "", 0
}

func prepareUpload(file *multipart.FileHeader, site siteSettings, avatar bool, loadWatermark func() (*media.Watermark, error)) (pendingUpload, error) {
	settings := site.Uploads
	name := filepath.Base(strings.ReplaceAll(file.Filename, "\\", "/"))
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(name), "."))
	if len(name) > 255 || !validPublishText(name, 255, false) ||
		!uploadExtension.MatchString(ext) || !strings.Contains(","+settings.Extensions+",", ","+ext+",") {
		return pendingUpload{}, errors.New("文件扩展名不在允许上传的列表中，或文件名无效。")
	}
	mediaType := uploadImageTypes[ext]
	limit := settings.AttachmentMB
	if mediaType != "" {
		limit = settings.ImageMB
	}
	if avatar {
		if mediaType == "" {
			return pendingUpload{}, errors.New("头像须使用允许上传的图片格式。")
		}
		limit = settings.AvatarMB
	}
	if file.Size <= 0 || file.Size > int64(limit)<<20 {
		return pendingUpload{}, fmt.Errorf("文件 %s 须大于 0 字节，且不能超过 %d MB。", name, limit)
	}
	convert := false
	var watermark *media.Watermark
	if mediaType == "" {
		mediaType = "application/octet-stream"
		if media.VideoType(name) != "" {
			source, err := file.Open()
			if err != nil {
				return pendingUpload{}, errors.New("无法读取视频。")
			}
			defer source.Close()
			mediaType = media.DetectVideoType(name, source)
			if mediaType == "" {
				return pendingUpload{}, fmt.Errorf("文件 %s 不是有效的对应格式视频。", name)
			}
		}
	} else {
		source, err := file.Open()
		if err != nil {
			return pendingUpload{}, errors.New("无法读取图片。")
		}
		defer source.Close()
		config, format, err := image.DecodeConfig(source)
		if err != nil || "image/"+format != mediaType || config.Width <= 0 || config.Height <= 0 {
			return pendingUpload{}, fmt.Errorf("文件 %s 不是有效的对应格式图片。", name)
		}
		if config.Height > media.MaxImagePixels || config.Width > media.MaxImagePixels/config.Height {
			return pendingUpload{}, fmt.Errorf("图片 %s 的像素总数不能超过 800 万。", name)
		}
		watermarkEligible := site.Watermark.Enabled && !avatar && config.Width >= site.Watermark.MinWidth && config.Height >= site.Watermark.MinHeight
		convertible := format == "jpeg" || format == "bmp" || format == "png" && (settings.WebP || watermarkEligible) && !media.AnimatedPNG(source)
		convert = settings.WebP && convertible
		if watermarkEligible && (convertible || format == "webp" && !media.AnimatedWebP(source)) {
			watermark, err = loadWatermark()
			if err != nil {
				return pendingUpload{}, errors.New("图片水印暂不可用，请联系管理员检查水印设置。")
			}
		}
		if convert {
			mediaType, ext = "image/webp", "webp"
		}
	}
	key, err := uploadKey(file, name, ext, settings.Naming, site.Time.local(time.Now()))
	if err != nil {
		return pendingUpload{}, errors.New("无法读取上传文件。")
	}
	return pendingUpload{Attachment: media.Attachment{Key: key, Name: name, MediaType: mediaType},
		file: file, directory: settings.Directory, convertToWebP: convert, watermark: watermark}, nil
}

func uploadKey(file *multipart.FileHeader, name, ext, strategy string, now time.Time) (string, error) {
	var stem string
	switch strategy {
	case "datetime-random":
		stem = now.Format("20060102_150405") + "_" + uploadRandomSuffix()
	case "md5":
		source, err := file.Open()
		if err != nil {
			return "", err
		}
		defer source.Close()
		// Hash the original upload so conversion settings do not change the digest.
		digest := md5.New()
		if _, err := io.Copy(digest, source); err != nil {
			return "", err
		}
		stem = fmt.Sprintf("%x", digest.Sum(nil))
	case "millis-random":
		var random [4]byte
		rand.Read(random[:])
		stem = fmt.Sprintf("%d_%04d", now.UnixMilli(), binary.BigEndian.Uint32(random[:])%10_000)
	case "original-random":
		stem = safeUploadStem(strings.TrimSuffix(name, filepath.Ext(name))) + "_" + uploadRandomSuffix()
	default:
		stem = randUUID()
	}
	return stem + "." + ext, nil
}

func safeUploadStem(name string) string {
	stem := unsafeUploadName.ReplaceAllString(name, "_")
	for len(stem) > 72 {
		_, size := utf8.DecodeLastRuneInString(stem)
		stem = stem[:len(stem)-size]
	}
	if stem = strings.Trim(stem, "_-"); stem == "" {
		return "file"
	}
	return stem
}

func uploadRandomSuffix() string {
	var suffix [3]byte
	rand.Read(suffix[:])
	return fmt.Sprintf("%x", suffix[:])
}

func randUUID() string {
	var id [16]byte
	rand.Read(id[:])
	id[6] = id[6]&0x0f | 0x40
	id[8] = id[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:])
}

func ensureUploadDirectory(directory string) error {
	root, err := os.OpenRoot(".")
	if err != nil {
		return err
	}
	defer root.Close()
	return root.MkdirAll(filepath.FromSlash(directory), 0750)
}

func (u *pendingUpload) write(root *os.Root) error {
	path := filepath.Join(u.directory, u.Key)
	source, err := u.file.Open()
	if err != nil {
		return err
	}
	defer source.Close()
	output, err := root.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0640)
	if err != nil {
		return err
	}
	u.written = true
	if u.convertToWebP || u.watermark != nil {
		err = u.encodeImage(output, source)
	} else {
		_, err = io.Copy(output, source)
	}
	if err == nil {
		err = output.Sync()
	}
	return errors.Join(err, output.Close())
}

func (u *pendingUpload) encodeImage(output io.Writer, source io.Reader) error {
	decoded, _, err := image.Decode(source)
	if err != nil {
		return err
	}
	if u.watermark != nil {
		decoded = u.watermark.Apply(decoded)
	}
	switch u.MediaType {
	case "image/webp":
		return nativewebp.Encode(output, decoded, &nativewebp.Options{CompressionLevel: nativewebp.BestSpeed})
	case "image/jpeg":
		return jpeg.Encode(output, decoded, &jpeg.Options{Quality: 92})
	case "image/png":
		return png.Encode(output, decoded)
	case "image/bmp":
		return bmp.Encode(output, decoded)
	default:
		return fmt.Errorf("cannot encode upload with media type %q", u.MediaType)
	}
}

// The publishing transaction already locks the owner before calling this function.
func saveUploads(ctx context.Context, tx pgx.Tx, uploads []pendingUpload, ownerID int64, postID, reviewID *int64, draft string) error {
	if len(uploads) == 0 {
		return nil
	}
	var limit, used, postLimit int
	err := tx.QueryRow(ctx, `
		SELECT (ss.upload_settings->>'daily_limit')::int, COALESCE((ss.upload_settings->>'post_limit')::int, $2), (
			SELECT count(*) FROM uploads WHERE owner_id = $1
			AND created_at >= date_trunc('day', statement_timestamp(), ss.time_settings->>'zone')
		)
		FROM site_settings ss WHERE ss.singleton`, ownerID, maxPostFiles).Scan(&limit, &postLimit, &used)
	if err != nil {
		return err
	}
	if limit > 0 && used+len(uploads) > limit {
		return errUploadQuota
	}
	if (postID != nil || reviewID != nil || draft != "" || uploads[0].Inline) && len(uploads) > postLimit {
		return errPostFileLimit
	}
	root, err := os.OpenRoot(".")
	if err != nil {
		return err
	}
	defer root.Close()
	if err := root.MkdirAll(uploads[0].directory, 0750); err != nil {
		return err
	}
	for i := range uploads {
		if err := uploads[i].save(ctx, tx, root, ownerID, postID, reviewID, draft); err != nil {
			return err
		}
	}
	return nil
}

func (u *pendingUpload) save(ctx context.Context, tx pgx.Tx, root *os.Root, ownerID int64, postID, reviewID *int64, draft string) error {
	ext := filepath.Ext(u.Key)
	stem := strings.TrimSuffix(u.Key, ext)
	for range 5 {
		// Skip names held by concurrent uploads instead of waiting for them while
		// this transaction might already hold a different name in the same batch.
		avatar := !u.Inline && postID == nil && reviewID == nil && draft == ""
		insert, err := tx.Exec(ctx, `INSERT INTO uploads (key, owner_id, post_id, is_avatar, directory, original_name, media_type, content_review_id, topic_draft, inline_image, delete_after)
			SELECT $1, $2, $3, $4, $5, $6, $7, $8, NULLIF($9, ''), $10, CASE WHEN $10 THEN statement_timestamp() + interval '24 hours' END
			WHERE pg_try_advisory_xact_lock(hashtextextended($1, 0))
			ON CONFLICT (key) DO NOTHING`, u.Key, ownerID, postID, avatar, u.directory, u.Name, u.MediaType, reviewID, draft, u.Inline)
		if err != nil {
			return err
		}
		if insert.RowsAffected() != 0 {
			err := u.write(root)
			if !errors.Is(err, os.ErrExist) || u.written {
				return err
			}
			// A leftover file without a database row still occupies the name.
			if _, err := tx.Exec(ctx, `DELETE FROM uploads WHERE key = $1`, u.Key); err != nil {
				return err
			}
		}
		u.Key = stem + "_" + uploadRandomSuffix() + ext
	}
	return errors.New("could not allocate an upload filename")
}

func (s store) writeWithUploads(ctx context.Context, uploads []pendingUpload, write func(pgx.Tx) error) error {
	rolledBack := false
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		err := write(tx)
		rolledBack = err != nil
		return err
	})
	// A connection error during commit can leave the outcome unknown. Keep files
	// in that case so a successfully committed post can still serve its uploads.
	if rolledBack || errors.Is(err, pgx.ErrTxCommitRollback) {
		if root, openErr := os.OpenRoot("."); openErr == nil {
			defer root.Close()
			for _, u := range uploads {
				if u.written {
					_ = root.Remove(filepath.Join(u.directory, u.Key))
				}
			}
		}
	}
	return err
}

func (app *web) serveUpload(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	actor, err := app.store.session(ctx, r)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	app.readUpload(w, r.WithContext(ctx), actor, 0)
}

func (app *web) serveLegacyUpload(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	var key string
	err := app.store.pool.QueryRow(ctx, `SELECT upload_key FROM php_legacy.upload_files WHERE path = $1 AND upload_key IS NOT NULL`,
		"uploads/"+r.PathValue("legacy")).Scan(&key)
	if errors.Is(err, pgx.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	r.SetPathValue("key", key)
	app.serveUpload(w, r.WithContext(ctx))
}

func (app *web) adminTopicUpload(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	id := parseAdminNodeID(r.PathValue("id"))
	if id == 0 {
		http.NotFound(w, r)
		return
	}
	app.readUpload(w, r, actor, id)
}

func (app *web) readUpload(w http.ResponseWriter, r *http.Request, actor sessionUser, adminTopicID int64) {
	key := r.PathValue("key")
	if !media.ValidUploadKey(key) {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	var directory, name, mediaType string
	var topicID, postAuthorID, topicAuthorID, nodeID int64
	var protectedBody string
	var inlineOrLegacy bool
	entryVersion := currentSite(r).AdminEntryVersion
	canReview := actor.IsAdmin && (entryVersion == 0 || actor.AdminEntryVersion == entryVersion)
	err := app.store.pool.QueryRow(ctx, `
		SELECT f.directory, f.original_name, f.media_type, COALESCE(t.id, 0), COALESCE(p.author_id, 0),
		       COALESCE(t.author_id, 0), COALESCE(t.node_id, 0),
		       CASE WHEN p.body_markdown AND (`+topics.PublicPostBody+`) <> p.body THEN p.body || E'\n\n' || COALESCE((
				SELECT string_agg(body, E'\n\n' ORDER BY created_at, id) FROM php_legacy.topic_appendices WHERE post_id = p.id), '') ELSE '' END,
		       f.inline_image OR EXISTS (SELECT 1 FROM php_legacy.upload_files old WHERE old.upload_key = f.key)
		FROM uploads f
		JOIN users owner ON owner.id = f.owner_id
		LEFT JOIN posts p ON p.id = f.post_id
		LEFT JOIN users u ON u.id = p.author_id
		LEFT JOIN topics t ON t.id = p.topic_id
		LEFT JOIN nodes n ON n.id = t.node_id
		LEFT JOIN content_reviews c ON c.id = f.content_review_id
		WHERE f.key = $1 AND ($5::bigint = 0 AND f.inline_image AND f.owner_id = $3 AND f.post_id IS NULL
			AND f.content_review_id IS NULL AND (f.delete_after > statement_timestamp() OR f.topic_draft IS NOT NULL)
		OR f.delete_after IS NULL AND CASE WHEN $5 <> 0 THEN t.id = $5 AND NOT f.is_avatar
		ELSE (f.is_avatar AND owner.avatar_key = f.key OR NOT f.is_avatar AND n.is_public AND NOT `+blackhouse.RestrictedContent+`
			AND p.destroyed_at IS NULL AND ($2 OR t.deleted_at IS NULL AND p.deleted_at IS NULL
				AND ($6 OR t.node_id = ANY($7::bigint[]) OR NOT t.is_hidden AND NOT p.is_hidden))
			AND (p.position = 1 OR NOT EXISTS (SELECT 1 FROM user_blocks WHERE user_id = $3 AND blocked_id = p.author_id))
			OR $4 AND c.id IS NOT NULL AND c.resolved_at IS NULL) END)`,
		key, actor.IsAdmin, actor.ID, canReview, adminTopicID, actor.patrolAll(), actor.scopedPatrol()).
		Scan(&directory, &name, &mediaType, &topicID, &postAuthorID, &topicAuthorID, &nodeID, &protectedBody, &inlineOrLegacy)
	if errors.Is(err, pgx.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	if protectedBody != "" && adminTopicID == 0 && actor.ID != postAuthorID && actor.ID != topicAuthorID && !actor.CanPatrol(nodeID) {
		access, err := app.store.threadVisibilityAccess(ctx, topicID, actor)
		if err != nil {
			app.databaseError(w, r, err)
			return
		}
		parts := markdown.VisibilityParts(protectedBody)
		if parts != nil && (inlineOrLegacy || uploadReferences(protectedBody)[key]) &&
			!uploadReferences(markdown.ProjectVisibility(parts, access.allows))[key] {
			http.NotFound(w, r)
			return
		}
	}
	serveStoredUpload(w, r, directory, key, name, mediaType, false)
}

func serveStoredUpload(w http.ResponseWriter, r *http.Request, directory, key, name, mediaType string, download bool) {
	root, err := os.OpenRoot(".")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer root.Close()
	file, err := root.Open(filepath.Join(directory, key))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer file.Close()
	stat, err := file.Stat()
	if err != nil || !stat.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	if !download && mediaType == "application/octet-stream" && media.VideoType(key) != "" {
		videoType := media.DetectVideoType(key, file)
		if videoType != "" {
			mediaType = videoType
		}
	}
	w.Header().Set("Cache-Control", "private, no-cache")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("Content-Type", mediaType)
	if download || mediaType == "application/octet-stream" {
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	}
	http.ServeContent(w, r, key, stat.ModTime(), file)
}
