package verify

import (
	"bytes"
	"context"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"mime/multipart"
	"regexp"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	_ "golang.org/x/image/webp"
)

const MaxDocumentSize = 5 << 20

var identityNumber = regexp.MustCompile(`^(?:[0-9]{15}|[0-9]{17}[0-9Xx])$`)

type Evidence struct {
	LegalName, DocumentNumber, Contact string
	Documents                          []Document
}

type Document struct {
	Kind, MediaType string
	Content         []byte
}

func (d Document) Label() string {
	switch d.Kind {
	case "identity-front":
		return "身份证人像面"
	case "identity-back":
		return "身份证国徽面"
	case "license":
		return "营业执照或机构资质"
	case "authorization":
		return "授权委托书"
	}
	return ""
}

func (e Evidence) Valid(kind string) bool {
	if e.LegalName == "" || !TextValid(e.LegalName, 120, false) || !TextValid(e.Contact, 120, false) ||
		e.DocumentNumber == "" || !TextValid(e.DocumentNumber, 64, false) {
		return false
	}
	if kind == "organization" {
		return (len(e.Documents) == 1 || len(e.Documents) == 2 && e.Documents[1].Kind == "authorization") && e.Documents[0].Kind == "license"
	}
	return identityNumber.MatchString(e.DocumentNumber) && len(e.Documents) == 2 &&
		e.Documents[0].Kind == "identity-front" && e.Documents[1].Kind == "identity-back"
}

func ReadDocument(kind string, header *multipart.FileHeader) (Document, error) {
	document := Document{Kind: kind}
	if document.Label() == "" || header.Size > MaxDocumentSize {
		return Document{}, errors.New("每张证件图片须小于或等于 5 MB。")
	}
	file, err := header.Open()
	if err != nil {
		return Document{}, errors.New("无法读取证件图片，请重新选择文件。")
	}
	defer file.Close()
	content, err := io.ReadAll(io.LimitReader(file, MaxDocumentSize+1))
	if err != nil || len(content) > MaxDocumentSize {
		return Document{}, errors.New("无法读取证件图片，请检查文件大小后重试。")
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(content))
	if err != nil || config.Width < 1 || config.Height < 1 || config.Width > 10000 || config.Height > 10000 || int64(config.Width)*int64(config.Height) > 25_000_000 {
		return Document{}, errors.New("请上传有效的 JPG、PNG 或 WebP 证件图片。")
	}
	switch format {
	case "jpeg", "png", "webp":
		document.MediaType = "image/" + format
	default:
		return Document{}, errors.New("请上传有效的 JPG、PNG 或 WebP 证件图片。")
	}
	if _, _, err := image.Decode(bytes.NewReader(content)); err != nil {
		return Document{}, errors.New("图片内容不完整，请重新选择证件图片。")
	}
	document.Content = content
	return document, nil
}

func saveEvidence(ctx context.Context, tx pgx.Tx, id int64, evidence Evidence) error {
	if _, err := tx.Exec(ctx, `INSERT INTO verification_evidence (verification_id, legal_name, document_number, contact)
		VALUES ($1, $2, $3, $4)`, id, evidence.LegalName, evidence.DocumentNumber, evidence.Contact); err != nil {
		return err
	}
	var batch pgx.Batch
	for _, document := range evidence.Documents {
		batch.Queue(`INSERT INTO verification_documents (verification_id, kind, media_type, content) VALUES ($1, $2, $3, $4)`,
			id, document.Kind, document.MediaType, document.Content)
	}
	return tx.SendBatch(ctx, &batch).Close()
}

func ReviewEvidence(ctx context.Context, pool *pgxpool.Pool, id int64) (Evidence, error) {
	var evidence Evidence
	var kinds []string
	err := pool.QueryRow(ctx, `SELECT legal_name, document_number, contact,
		ARRAY(SELECT kind FROM verification_documents WHERE verification_id = $1 ORDER BY kind DESC)
		FROM verification_evidence WHERE verification_id = $1`, id).
		Scan(&evidence.LegalName, &evidence.DocumentNumber, &evidence.Contact, &kinds)
	if errors.Is(err, pgx.ErrNoRows) {
		return Evidence{}, nil
	}
	for _, kind := range kinds {
		evidence.Documents = append(evidence.Documents, Document{Kind: kind})
	}
	return evidence, err
}

func ReviewDocument(ctx context.Context, pool *pgxpool.Pool, id int64, kind string) (Document, error) {
	document := Document{Kind: kind}
	err := pool.QueryRow(ctx, `SELECT media_type, content FROM verification_documents WHERE verification_id=$1 AND kind=$2`, id, kind).
		Scan(&document.MediaType, &document.Content)
	return document, err
}
