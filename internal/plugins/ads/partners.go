package ads

import (
	"context"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type PartnerCategory struct {
	Key, Name string
}

var partnerCategories = []PartnerCategory{
	{"hosting", "主机与云"},
	{"proxy", "代理 IP"},
	{"domains", "域名"},
	{"ai", "AI 服务"},
	{"development", "开发工具"},
	{"design", "设计素材"},
	{"other", "其他"},
}

func PartnerCategories() []PartnerCategory { return slices.Clone(partnerCategories) }

func ValidPartnerCategory(key string) bool {
	return slices.ContainsFunc(partnerCategories, func(category PartnerCategory) bool { return category.Key == key })
}

func (c Creative) PartnerCategories() []PartnerCategory { return PartnerCategories() }

func (c Creative) PartnerCategoryName() string {
	for _, category := range partnerCategories {
		if category.Key == c.PartnerCategory {
			return category.Name
		}
	}
	return ""
}

type Partner struct {
	Username string
	Creative Creative
}

type PartnerDirectory struct {
	Entries []Partner
	Counts  map[string]int64
	Total   int64
}

const PartnerSearchLimit = 80

func PartnerSearch(raw string) string {
	query := []rune(strings.TrimSpace(strings.ReplaceAll(raw, "\x00", "")))
	return string(query[:min(len(query), PartnerSearchLimit)])
}

func Partners(ctx context.Context, pool *pgxpool.Pool, page int64, category, search string) (PartnerDirectory, error) {
	const matches = ` FROM ad_campaigns a JOIN users u ON u.id=a.owner_id JOIN ad_creatives p ON p.id=a.approved_id
 WHERE a.kind='partner' AND ` + active + ` AND ($1='' OR
 strpos(lower(p.title),lower($1))>0 OR strpos(lower(p.description),lower($1))>0 OR
 strpos(lower(p.destination),lower($1))>0 OR strpos(lower(u.username),lower(ltrim($1,'@')))>0 AND ltrim($1,'@')<>'')`
	var batch pgx.Batch
	batch.Queue(`SELECT p.partner_category, count(*)`+matches+` GROUP BY p.partner_category`, search)
	batch.Queue(`SELECT u.username, p.id, p.title, p.description, p.destination, p.image IS NOT NULL`+matches+
		` AND ($2='' OR p.partner_category=$2) ORDER BY a.starts_at DESC,a.id DESC LIMIT $3 OFFSET $4`, search, category, PageSize, (page-1)*PageSize)

	directory := PartnerDirectory{Counts: make(map[string]int64)}
	results := pool.SendBatch(ctx, &batch)
	defer results.Close()
	counts, err := results.Query()
	if err != nil {
		return PartnerDirectory{}, err
	}
	var key string
	var count int64
	if _, err := pgx.ForEachRow(counts, []any{&key, &count}, func() error {
		directory.Counts[key] = count
		directory.Total += count
		return nil
	}); err != nil {
		return PartnerDirectory{}, err
	}
	rows, err := results.Query()
	if err != nil {
		return PartnerDirectory{}, err
	}
	directory.Entries, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (Partner, error) {
		var partner Partner
		c := &partner.Creative
		err := row.Scan(&partner.Username, &c.ID, &c.Title, &c.Description, &c.Destination, &c.HasImage)
		return partner, err
	})
	if err != nil {
		return PartnerDirectory{}, err
	}
	return directory, results.Close()
}
