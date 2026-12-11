package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nextbuf/internal/forum/media"
	"nextbuf/internal/plugins/markdown"
)

const legacyUploadDirectory = "php-import"

type legacyFile struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
	Key    string `json:"-"`
}

type legacyAsset struct {
	File    *legacyFile
	Owner   int64
	Created int64
	Name    string
	Avatar  bool
	Linked  bool
	Post    int64
	Rank    int
}

var legacyPathReference = regexp.MustCompile(`(?i)https?://[^\s/"'<>)]*/uploads/[a-z0-9_./%+-]+|/?uploads/[a-z0-9_./%+-]+`)

func oldUploadPath(input string) string {
	address, err := url.Parse(input)
	if err != nil || address.Host != "" && !strings.EqualFold(address.Host, "nextbuf.com") && !strings.EqualFold(address.Host, "www.nextbuf.com") && !strings.EqualFold(address.Host, "bbs.nextbuf.com") {
		return ""
	}
	name := strings.TrimPrefix(address.Path, "/")
	if !strings.HasPrefix(name, "uploads/") || name != path.Clean(name) || !filepath.IsLocal(filepath.FromSlash(name)) {
		return ""
	}
	return name
}

func legacyFileManifest(source *os.Root) (map[string]*legacyFile, error) {
	manifest, err := source.Open("manifest.jsonl")
	if err != nil {
		return nil, err
	}
	defer manifest.Close()
	files := make(map[string]*legacyFile)
	scanner := bufio.NewScanner(manifest)
	for scanner.Scan() {
		var file legacyFile
		if err := json.Unmarshal(scanner.Bytes(), &file); err != nil {
			return nil, errors.New("invalid upload manifest record")
		}
		if file.Path != oldUploadPath(file.Path) || file.Path == "" || files[file.Path] != nil {
			return nil, errors.New("invalid or duplicate path in upload manifest")
		}
		_, err := checkLegacyFile(source, &file, io.Discard)
		if err != nil {
			return nil, err
		}
		file.Key = fmt.Sprintf("php-%x%s", sha256.Sum256([]byte(file.Path)), strings.ToLower(path.Ext(file.Path)))
		files[file.Path] = &file
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, errors.New("empty upload manifest")
	}
	return files, nil
}

func checkLegacyFile(root *os.Root, legacy *legacyFile, output io.Writer) (string, error) {
	file, err := root.Open(filepath.FromSlash(legacy.Path))
	if err != nil {
		return "", err
	}
	defer file.Close()
	stat, err := file.Stat()
	if err != nil || !stat.Mode().IsRegular() || stat.Size() != legacy.Size {
		return "", fmt.Errorf("upload size or file type mismatch for %s", legacy.Path)
	}
	var sample [512]byte
	n, err := file.Read(sample[:])
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	digest := sha256.New()
	count, err := io.Copy(io.MultiWriter(output, digest), file)
	if err != nil {
		return "", err
	}
	if count != legacy.Size || fmt.Sprintf("%x", digest.Sum(nil)) != legacy.SHA256 {
		return "", fmt.Errorf("upload hash mismatch for %s", legacy.Path)
	}
	contentType := http.DetectContentType(sample[:n])
	if strings.EqualFold(path.Ext(legacy.Path), ".svg") && strings.Contains(string(sample[:n]), "<svg") {
		return "image/svg+xml", nil
	}
	if strings.HasPrefix(contentType, "image/") || contentType == "application/pdf" {
		return contentType, nil
	}
	return "application/octet-stream", nil
}

func copyLegacyAsset(source *os.Root, directory string, file *legacyFile) (string, error) {
	temporary, err := os.CreateTemp(directory, ".php-upload-")
	if err != nil {
		return "", err
	}
	defer os.Remove(temporary.Name())
	contentType, writeErr := checkLegacyFile(source, file, temporary)
	modeErr := temporary.Chmod(0o644)
	closeErr := temporary.Close()
	if err := errors.Join(writeErr, modeErr, closeErr); err != nil {
		return "", err
	}
	if err := os.Rename(temporary.Name(), filepath.Join(directory, file.Key)); err != nil {
		return "", err
	}
	return contentType, nil
}

func legacyAssets(ctx context.Context, tx pgx.Tx, files map[string]*legacyFile) (map[string]*legacyAsset, error) {
	rows, err := tx.Query(ctx, `SELECT (data->>'uid')::bigint, (data->>'reg_time')::bigint, data->>'avatar', '', true
		FROM (SELECT payload::jsonb AS data FROM php_legacy.source_rows WHERE table_name = 'bbs_user') members WHERE data->>'avatar' <> ''
		UNION ALL SELECT (data->>'uid')::bigint, (data->>'create_time')::bigint, data->>'filepath', data->>'filename', false
		FROM (SELECT payload::jsonb AS data FROM php_legacy.source_rows WHERE table_name = 'bbs_attach') attachments`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	assets := make(map[string]*legacyAsset)
	for rows.Next() {
		var asset legacyAsset
		var input string
		if err := rows.Scan(&asset.Owner, &asset.Created, &input, &asset.Name, &asset.Avatar); err != nil {
			return nil, err
		}
		name := oldUploadPath(input)
		file := files[name]
		if file == nil || assets[name] != nil || !media.ValidUploadKey(file.Key) {
			return nil, errors.New("registered legacy upload is missing, duplicated, or has an unsupported key")
		}
		if asset.Name == "" {
			asset.Name = path.Base(name)
		}
		asset.File = file
		assets[name] = &asset
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for name, file := range files {
		if strings.HasPrefix(name, "uploads/default/") && media.ValidUploadKey(file.Key) && assets[name] == nil {
			assets[name] = &legacyAsset{File: file, Name: path.Base(name), Linked: true}
		}
	}
	return assets, nil
}

// Prefer a protected reference over a public reference to the same file. In the
// same visibility class prefer a post authored by the uploader, then the lowest ID.
func matchPostAttachments(post, author, created int64, body, rendered string, assets map[string]*legacyAsset) (string, *string) {
	protected := markdown.PublicProjection(body, true)
	visible := make(map[string]bool)
	if protected != nil {
		for _, reference := range legacyPathReference.FindAllString(*protected, -1) {
			visible[oldUploadPath(reference)] = true
		}
	}
	for _, reference := range legacyPathReference.FindAllString(body+"\n"+html.UnescapeString(rendered), -1) {
		name := oldUploadPath(reference)
		asset := assets[name]
		if asset == nil || asset.Avatar {
			continue
		}
		rank := 1
		if protected != nil && !visible[name] {
			rank += 2
		}
		if !asset.Linked && asset.Owner == author {
			rank++
		}
		if rank > asset.Rank || rank == asset.Rank && post < asset.Post {
			asset.Post, asset.Rank = post, rank
			if asset.Linked {
				asset.Owner, asset.Created = author, created
			}
		}
	}
	body = legacyPathReference.ReplaceAllStringFunc(body, func(reference string) string {
		if asset := assets[oldUploadPath(reference)]; asset != nil {
			return media.UploadURLPrefix + asset.File.Key
		}
		return reference
	})
	return body, markdown.PublicProjection(body, true)
}

func updateLegacyPostUploads(ctx context.Context, tx pgx.Tx, assets map[string]*legacyAsset) error {
	rows, err := tx.Query(ctx, `WITH source AS MATERIALIZED (
		SELECT table_name, (CASE table_name WHEN 'bbs_topic' THEN data->>'topic_id' ELSE data->>'reply_id' END)::bigint AS id,
		       COALESCE(data->>'content_html', '') AS body
		FROM (SELECT table_name, payload::jsonb data FROM php_legacy.source_rows WHERE table_name IN ('bbs_topic', 'bbs_reply')) source_content
	) SELECT p.id, p.author_id, extract(epoch FROM p.created_at)::bigint, p.body, src.body
		FROM posts p JOIN php_legacy.post_map m ON m.post_id = p.id
		JOIN source src ON src.table_name = m.source_table AND src.id = m.source_id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var changes pgx.Batch
	for rows.Next() {
		var id, author, created int64
		var body, rendered string
		if err := rows.Scan(&id, &author, &created, &body, &rendered); err != nil {
			return err
		}
		updated, public := matchPostAttachments(id, author, created, body, rendered, assets)
		if updated != body || public != nil {
			changes.Queue(`UPDATE posts SET body = $2, public_body = $3 WHERE id = $1`, id, updated, public)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return tx.SendBatch(ctx, &changes).Close()
}

func importUploads(ctx context.Context, pool *pgxpool.Pool, filesFrom, uploads string) error {
	source, err := os.OpenRoot(filesFrom)
	if err != nil {
		return err
	}
	defer source.Close()
	files, err := legacyFileManifest(source)
	if err != nil {
		return err
	}
	destination := filepath.Join(uploads, legacyUploadDirectory)
	if err := os.MkdirAll(destination, 0o755); err != nil {
		return err
	}
	var active, withoutPost int64
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('nextbuf:php-import'))`); err != nil {
			return err
		}
		var completed bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM php_legacy.import_steps WHERE name = 'uploads')`).Scan(&completed); err != nil {
			return err
		}
		if !completed {
			assets, err := legacyAssets(ctx, tx, files)
			if err != nil {
				return err
			}
			if err := updateLegacyPostUploads(ctx, tx, assets); err != nil {
				return err
			}
			var changes pgx.Batch
			for name, asset := range assets {
				if asset.Linked && asset.Post == 0 {
					delete(assets, name)
					continue
				}
				contentType, err := copyLegacyAsset(source, destination, asset.File)
				if err != nil {
					return err
				}
				changes.Queue(`INSERT INTO uploads (key, owner_id, post_id, is_avatar, directory, original_name, media_type, created_at)
					VALUES ($1, $2, NULLIF($3, 0), $4, $5, $6, $7, to_timestamp($8))`, asset.File.Key, asset.Owner, asset.Post, asset.Avatar,
					path.Join("uploads", legacyUploadDirectory), asset.Name, contentType, asset.Created)
				if asset.Avatar {
					changes.Queue(`UPDATE users SET avatar_key = $1 WHERE id = $2`, asset.File.Key, asset.Owner)
				}
			}
			for name, file := range files {
				var key *string
				if assets[name] != nil {
					key = &file.Key
				}
				changes.Queue(`INSERT INTO php_legacy.upload_files (path, size_bytes, sha256, upload_key) VALUES ($1, $2, $3, $4)`, name, file.Size, file.SHA256, key)
			}
			if err := tx.SendBatch(ctx, &changes).Close(); err != nil {
				return err
			}
		}
		if err := verifyLegacyUploads(ctx, tx, files, destination); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT count(f.upload_key), count(*) FILTER (WHERE NOT u.is_avatar AND u.post_id IS NULL)
			FROM php_legacy.upload_files f LEFT JOIN uploads u ON u.key = f.upload_key`).Scan(&active, &withoutPost); err != nil {
			return err
		}
		if !completed {
			_, err := tx.Exec(ctx, `INSERT INTO php_legacy.import_steps (name) VALUES ('uploads')`)
			return err
		}
		return nil
	})
	if err != nil {
		return importError("uploads", err)
	}
	fmt.Printf("Verified %d archived upload files and %d stored avatars and attachments, including %d without a post at the time of this check.\n", len(files), active, withoutPost)
	return nil
}

func verifyLegacyUploads(ctx context.Context, tx pgx.Tx, files map[string]*legacyFile, directory string) error {
	stored, err := os.OpenRoot(directory)
	if err != nil {
		return err
	}
	defer stored.Close()
	rows, err := tx.Query(ctx, `SELECT path, size_bytes, sha256, COALESCE(upload_key, '') FROM php_legacy.upload_files`)
	if err != nil {
		return err
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var name, digest, key string
		var size int64
		if err := rows.Scan(&name, &size, &digest, &key); err != nil {
			return err
		}
		count++
		file := files[name]
		if file == nil || file.Size != size || file.SHA256 != digest || key != "" && key != file.Key {
			return errors.New("archived upload metadata differs from the file manifest")
		}
		if key != "" {
			copy := legacyFile{Path: key, Size: size, SHA256: digest}
			if _, err := checkLegacyFile(stored, &copy, io.Discard); err != nil {
				return err
			}
		}
	}
	if count != len(files) {
		return errors.New("archived upload count differs from the file manifest")
	}
	return rows.Err()
}
