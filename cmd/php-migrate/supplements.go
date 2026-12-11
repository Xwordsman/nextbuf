package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"os"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	_ "golang.org/x/image/webp"
	"golang.org/x/net/html"

	"nextbuf/internal/forum/media"
	"nextbuf/internal/plugins/markdown"
)

func importSupplements(ctx context.Context, pool *pgxpool.Pool, filesFrom string) error {
	source, err := os.OpenRoot(filesFrom)
	if err != nil {
		return err
	}
	defer source.Close()
	var appendices, verifications, documents int64
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('nextbuf:php-import'))`); err != nil {
			return err
		}
		var completed bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM php_legacy.import_steps WHERE name = 'supplements')`).Scan(&completed); err != nil {
			return err
		}
		if !completed {
			if err := importAppendices(ctx, tx); err != nil {
				return err
			}
			if err := importVerifications(ctx, tx, source); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO php_legacy.import_steps (name) VALUES ('supplements')`); err != nil {
				return err
			}
		}
		return tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM php_legacy.topic_appendices),
			(SELECT count(*) FROM php_legacy.verification_map),
			(SELECT count(*) FROM verification_documents d JOIN php_legacy.verification_map m ON m.verification_id = d.verification_id)`).Scan(&appendices, &verifications, &documents)
	})
	if err != nil {
		return importError("post appendices and verification", err)
	}
	fmt.Printf("Verified %d post appendices, %d verification records and %d private verification documents.\n", appendices, verifications, documents)
	return nil
}

func importAppendices(ctx context.Context, tx pgx.Tx) error {
	rows, err := tx.Query(ctx, `SELECT path, upload_key FROM php_legacy.upload_files WHERE upload_key IS NOT NULL`)
	if err != nil {
		return err
	}
	defer rows.Close()
	keys := make(map[string]string)
	for rows.Next() {
		var name, key string
		if err := rows.Scan(&name, &key); err != nil {
			return err
		}
		keys[name] = key
	}
	if rows.Err() != nil {
		return rows.Err()
	}
	rows, err = tx.Query(ctx, `SELECT p.id, a.id, a.content, COALESCE(a.content_html, ''), a.create_time
		FROM php_legacy.source_rows src
		CROSS JOIN LATERAL jsonb_to_record(src.payload::jsonb) a (id bigint, topic_id bigint, content text, content_html text, create_time bigint)
		LEFT JOIN php_legacy.post_map pmap ON pmap.source_table = 'bbs_topic' AND pmap.source_id = a.topic_id
		LEFT JOIN posts p ON p.id = pmap.post_id WHERE src.table_name = 'bbs_topic_append' ORDER BY a.id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var changes pgx.Batch
	for rows.Next() {
		var postID, id, created int64
		var body, rendered string
		if err := rows.Scan(&postID, &id, &body, &rendered, &created); err != nil {
			return err
		}
		if markdown.VisibilityParts(body) != nil {
			return errors.New("appendix requires a protected content mapping")
		}
		body = legacyPathReference.ReplaceAllStringFunc(body, func(reference string) string {
			if key := keys[oldUploadPath(reference)]; key != "" {
				return media.UploadURLPrefix + key
			}
			return reference
		})
		changes.Queue(`INSERT INTO php_legacy.topic_appendices (id, post_id, body, created_at) VALUES ($1, $2, $3, to_timestamp($4))`, id, postID, body, created)
		for _, reference := range legacyPathReference.FindAllString(rendered, -1) {
			if key := keys[oldUploadPath(reference)]; key != "" {
				changes.Queue(`UPDATE uploads SET post_id = $1 WHERE key = $2 AND post_id IS NULL AND NOT is_avatar`, postID, key)
			}
		}
	}
	if rows.Err() != nil {
		return rows.Err()
	}
	if err := tx.SendBatch(ctx, &changes).Close(); err != nil {
		return err
	}
	rows, err = tx.Query(ctx, `WITH source AS MATERIALIZED (
		SELECT payload::jsonb AS data FROM php_legacy.source_rows WHERE table_name = 'bbs_reply'
	) SELECT m.post_id, data->>'content_html' FROM source s JOIN php_legacy.post_map m
		ON m.source_table = 'bbs_reply' AND m.source_id = (data->>'reply_id')::bigint
		WHERE COALESCE(data->>'content', '') = '' AND COALESCE(data->>'content_html', '') <> ''`)
	if err != nil {
		return err
	}
	defer rows.Close()
	changes = pgx.Batch{}
	for rows.Next() {
		var id int64
		var rendered string
		if err := rows.Scan(&id, &rendered); err != nil {
			return err
		}
		text, err := legacyParagraphText(rendered)
		if err != nil {
			return err
		}
		if text != "" {
			changes.Queue(`UPDATE posts SET body = $2, body_markdown = false, public_body = NULL WHERE id = $1`, id, text)
		}
	}
	if rows.Err() != nil {
		return rows.Err()
	}
	return tx.SendBatch(ctx, &changes).Close()
}

func legacyParagraphText(source string) (string, error) {
	var text strings.Builder
	tokens := html.NewTokenizer(strings.NewReader(source))
	for {
		kind := tokens.Next()
		switch kind {
		case html.ErrorToken:
			if errors.Is(tokens.Err(), io.EOF) {
				return strings.TrimSpace(text.String()), nil
			}
			return "", tokens.Err()
		case html.TextToken:
			text.Write(tokens.Text())
		case html.StartTagToken, html.EndTagToken, html.SelfClosingTagToken:
			name, _ := tokens.TagName()
			if string(name) != "p" && string(name) != "br" {
				return "", errors.New("historical reply has non-paragraph HTML and needs an explicit conversion")
			}
			if kind != html.StartTagToken || string(name) == "br" {
				text.WriteString("\n\n")
			}
		}
	}
}

type legacyVerificationForm struct {
	id                         int64
	name, number, contact      string
	front, back, license, auth string
}

func importVerifications(ctx context.Context, tx pgx.Tx, source *os.Root) error {
	if _, err := tx.Exec(ctx, `WITH inserted AS (
		INSERT INTO user_verifications (id, user_id, kind, title, materials, status, created_at, reviewed_by, reviewed_at, review_note)
		OVERRIDING SYSTEM VALUE
		SELECT a.id, a.uid, CASE a.type WHEN 1 THEN 'personal' WHEN 3 THEN 'official' END,
			a.title, COALESCE(a.material, ''), CASE a.status WHEN 0 THEN 'pending' WHEN 1 THEN 'approved' WHEN 2 THEN 'rejected' END,
			to_timestamp(a.apply_time), NULLIF(a.review_uid, 0), to_timestamp(NULLIF(a.review_time, 0)), COALESCE(a.reject_reason, '')
		FROM php_legacy.source_rows src
		CROSS JOIN LATERAL jsonb_to_record(src.payload::jsonb) a (id bigint, uid bigint, type integer, title text,
			material text, status integer, apply_time bigint, review_uid bigint, review_time bigint, reject_reason text)
		WHERE src.table_name = 'bbs_verify_apply' RETURNING id
	) INSERT INTO php_legacy.verification_map SELECT 'bbs_verify_apply', id, id FROM inserted;
	SELECT setval(pg_get_serial_sequence('user_verifications','id'), COALESCE((SELECT max(id) FROM user_verifications), 0) + 1, false);
	WITH inserted AS (
		INSERT INTO user_verifications (user_id, kind, title, organization, status, created_at, reviewed_by, reviewed_at, review_note)
		SELECT a.uid, CASE a.type WHEN 1 THEN 'personal' WHEN 2 THEN 'organization' WHEN 3 THEN 'official' END,
			a.title, COALESCE(a.org_name, ''), CASE a.status WHEN 1 THEN 'approved' WHEN 0 THEN 'revoked' END,
			to_timestamp(a.verify_time), NULLIF(a.admin_uid, 0), to_timestamp(a.verify_time), COALESCE(a.remarks, '')
		FROM php_legacy.source_rows src
		CROSS JOIN LATERAL jsonb_to_record(src.payload::jsonb) a (uid bigint, type integer, title text, org_name text,
			status integer, verify_time bigint, admin_uid bigint, remarks text)
		WHERE src.table_name = 'bbs_user_verify' RETURNING id, user_id
	) INSERT INTO php_legacy.verification_map SELECT 'bbs_user_verify', user_id, id FROM inserted;`); err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT a.id, a.real_name, a.id_card, COALESCE(a.contact, ''), COALESCE(a.id_card_front, ''),
		COALESCE(a.id_card_back, ''), COALESCE(a.license_img, ''), COALESCE(a.auth_letter, '')
		FROM php_legacy.source_rows src CROSS JOIN LATERAL jsonb_to_record(src.payload::jsonb) a
		(id bigint, real_name text, id_card text, contact text, id_card_front text, id_card_back text, license_img text, auth_letter text)
		WHERE src.table_name = 'bbs_verify_apply'`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var forms []legacyVerificationForm
	for rows.Next() {
		var form legacyVerificationForm
		if err := rows.Scan(&form.id, &form.name, &form.number, &form.contact, &form.front, &form.back, &form.license, &form.auth); err != nil {
			return err
		}
		forms = append(forms, form)
	}
	if rows.Err() != nil {
		return rows.Err()
	}
	for _, form := range forms {
		if _, err := tx.Exec(ctx, `INSERT INTO verification_evidence (verification_id, legal_name, document_number, contact)
			VALUES ($1, $2, $3, $4)`, form.id, form.name, form.number, form.contact); err != nil {
			return err
		}
		for kind, reference := range map[string]string{"identity-front": form.front, "identity-back": form.back, "license": form.license, "authorization": form.auth} {
			if reference != "" {
				if err := importVerificationDocument(ctx, tx, source, form.id, kind, reference); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func importVerificationDocument(ctx context.Context, tx pgx.Tx, source *os.Root, id int64, kind, reference string) error {
	name := oldUploadPath(reference)
	if !strings.HasPrefix(name, "uploads/verify/") {
		return errors.New("verification document is outside the private legacy directory")
	}
	var digest string
	var size int64
	if err := tx.QueryRow(ctx, `SELECT sha256, size_bytes FROM php_legacy.upload_files WHERE path = $1 AND upload_key IS NULL`, name).Scan(&digest, &size); err != nil {
		return err
	}
	if size <= 0 || size > 5<<20 {
		return errors.New("historical verification document exceeds storage limits")
	}
	content, err := source.ReadFile(name)
	if err != nil || int64(len(content)) != size || fmt.Sprintf("%x", sha256.Sum256(content)) != digest {
		return errors.New("private verification document did not match the archive")
	}
	_, format, err := image.DecodeConfig(bytes.NewReader(content))
	if err != nil {
		return errors.New("invalid historical verification image")
	}
	_, err = tx.Exec(ctx, `INSERT INTO verification_documents (verification_id, kind, media_type, content)
		VALUES ($1, $2, $3, $4)`, id, kind, "image/"+format, content)
	return err
}
