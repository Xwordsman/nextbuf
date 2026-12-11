package ads

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"nextbuf/internal/forum/points"
)

const campaignSelect = `SELECT a.id, a.owner_id, u.username, a.kind, a.status, a.price, a.price_unit, a.duration_months, a.duration_days,
 a.starts_at, a.ends_at, a.requested_start, a.review_note, a.paid_at, a.refunded_at, a.payment_note, a.refund_note,
 COALESCE(p.id,0), COALESCE(p.title,''), COALESCE(p.description,''), COALESCE(p.destination,''), p.image IS NOT NULL, COALESCE(p.partner_category,''),
 COALESCE(p.feed_titles,'{}'), ARRAY(SELECT slot FROM ad_creative_images WHERE creative_id=p.id ORDER BY slot), COALESCE(p.text_color,''), COALESCE(p.background_color,''),
 COALESCE(d.id,0), COALESCE(d.title,''), COALESCE(d.description,''), COALESCE(d.destination,''), d.image IS NOT NULL, COALESCE(d.partner_category,''),
 COALESCE(d.feed_titles,'{}'), ARRAY(SELECT slot FROM ad_creative_images WHERE creative_id=d.id ORDER BY slot), COALESCE(d.text_color,''), COALESCE(d.background_color,'')`
const campaignFrom = ` FROM ad_campaigns a JOIN users u ON u.id=a.owner_id
 LEFT JOIN ad_creatives p ON p.id=a.approved_id LEFT JOIN ad_creatives d ON d.id=a.pending_id`
const campaignListSelect = campaignSelect + `, count(*) OVER (), COALESCE(s.impressions,0), COALESCE(s.clicks,0)` + campaignFrom +
	` LEFT JOIN LATERAL (SELECT SUM(impressions)::bigint impressions, SUM(clicks)::bigint clicks FROM ad_statistics WHERE campaign_id=a.id) s ON true`
const active = `a.status='live' AND a.starts_at<=statement_timestamp() AND a.ends_at>statement_timestamp()`

func scanCampaign(c *Campaign) []any {
	return []any{&c.ID, &c.OwnerID, &c.Username, &c.Kind, &c.Status, &c.Price, &c.PriceUnit, &c.Months, &c.LegacyDays, &c.Starts, &c.Ends, &c.RequestedStart, &c.Note,
		&c.Paid, &c.Refunded, &c.PaymentNote, &c.RefundNote,
		&c.Approved.ID, &c.Approved.Title, &c.Approved.Description, &c.Approved.Destination, &c.Approved.HasImage, &c.Approved.PartnerCategory, &c.Approved.FeedTitles, &c.Approved.ImageSlots, &c.Approved.TextColor, &c.Approved.BackgroundColor,
		&c.Pending.ID, &c.Pending.Title, &c.Pending.Description, &c.Pending.Destination, &c.Pending.HasImage, &c.Pending.PartnerCategory, &c.Pending.FeedTitles, &c.Pending.ImageSlots, &c.Pending.TextColor, &c.Pending.BackgroundColor}
}

func Get(ctx context.Context, pool *pgxpool.Pool, id, owner int64) (Campaign, error) {
	var c Campaign
	err := pool.QueryRow(ctx, campaignSelect+campaignFrom+` WHERE a.id=$1 AND ($2=0 OR a.owner_id=$2)`, id, owner).Scan(scanCampaign(&c)...)
	return c, err
}

func List(ctx context.Context, pool *pgxpool.Pool, owner, page int64, filter string) ([]Campaign, error) {
	where := ` WHERE ($1=0 OR a.owner_id=$1) AND ($2='' OR a.status=$2 OR $2='review' AND a.pending_id IS NOT NULL
  AND (a.status='pending' OR a.status IN ('live','paused') AND a.ends_at>statement_timestamp()))`
	return list(ctx, pool, campaignListSelect+where+
		` ORDER BY a.id DESC LIMIT $3 OFFSET $4`, owner, filter, PageSize, (page-1)*PageSize)
}

func MemberPromotions(ctx context.Context, pool *pgxpool.Pool, owner, page int64, partners bool) ([]Campaign, error) {
	return list(ctx, pool, campaignListSelect+`
  WHERE a.owner_id=$1 AND (a.kind='partner')=$2 AND a.status IN ('pending','live','paused')
  ORDER BY a.id DESC LIMIT $3 OFFSET $4`, owner, partners, PageSize, (page-1)*PageSize)
}

func list(ctx context.Context, pool *pgxpool.Pool, query string, args ...any) ([]Campaign, error) {
	rows, err := pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Campaign, error) {
		var c Campaign
		err := row.Scan(append(scanCampaign(&c), &c.Total, &c.Impressions, &c.Clicks)...)
		return c, err
	})
}

func loadSettings(ctx context.Context, tx pgx.Tx) (Settings, error) {
	var settings Settings
	err := tx.QueryRow(ctx, `SELECT ads_settings FROM site_settings WHERE singleton FOR SHARE`).Scan(&settings)
	return settings, err
}

func SaveSettings(ctx context.Context, tx pgx.Tx, actor int64, s Settings) error {
	if !s.Valid() {
		return ErrSettings
	}
	_, err := tx.Exec(ctx, `UPDATE site_settings SET ads_settings=$1::jsonb || jsonb_build_object(
  'enabled', COALESCE((ads_settings->>'enabled')::boolean,false),
  'square_limit', COALESCE(ads_settings->'square_limit', to_jsonb($2::integer))) WHERE singleton`, s, Defaults().SquareLimit)
	if err != nil {
		return err
	}
	return event(ctx, tx, actor, "settings_updated")
}

func event(ctx context.Context, tx pgx.Tx, actor int64, action string) error {
	_, err := tx.Exec(ctx, `INSERT INTO forum_events (event_type,node_id,topic_id,post_id,actor_id) VALUES ($1,0,0,0,$2)`, "ad_"+action, actor)
	return err
}

func insertCreative(ctx context.Context, tx pgx.Tx, kind string, c Creative, previous int64) (int64, error) {
	if kind == "feed" {
		return insertFeedCreative(ctx, tx, c, previous)
	}
	var id int64
	err := tx.QueryRow(ctx, `INSERT INTO ad_creatives (title,description,destination,image,image_type,partner_category,text_color,background_color)
  SELECT $1,$2,$3,COALESCE($4::bytea,old.image),COALESCE(NULLIF($5,''),old.image_type,''),COALESCE(NULLIF($7,''),old.partner_category,'other'),$8,$9
  FROM (VALUES (1)) seed(n) LEFT JOIN ad_creatives old ON old.id=$6 RETURNING ad_creatives.id`,
		c.Title, c.Description, c.Destination, c.Image, c.ImageType, previous, c.PartnerCategory, c.TextColor, c.BackgroundColor).Scan(&id)
	return id, err
}

func insertFeedCreative(ctx context.Context, tx pgx.Tx, c Creative, previous int64) (int64, error) {
	var id int64
	err := tx.QueryRow(ctx, `INSERT INTO ad_creatives (title,description,destination,feed_titles) VALUES ($1,$2,$3,$4) RETURNING id`,
		c.Title, c.Description, c.Destination, c.FeedTitles).Scan(&id)
	if err != nil {
		return 0, err
	}
	if len(c.RetainedImages) > 0 {
		copied, err := tx.Exec(ctx, `INSERT INTO ad_creative_images (creative_id,slot,image,image_type)
  SELECT $1, retained.ordinal, old.image, old.image_type FROM unnest($3::integer[]) WITH ORDINALITY AS retained(slot,ordinal)
  JOIN (
    SELECT slot,image,image_type FROM ad_creative_images WHERE creative_id=$2
    UNION ALL SELECT 0,image,image_type FROM ad_creatives WHERE id=$2 AND image IS NOT NULL
  ) old ON old.slot=retained.slot`, id, previous, c.RetainedImages)
		if err != nil {
			return 0, err
		}
		if copied.RowsAffected() != int64(len(c.RetainedImages)) {
			return 0, ErrFeedImages
		}
	}
	for i, image := range c.FeedImages {
		_, err := tx.Exec(ctx, `INSERT INTO ad_creative_images (creative_id,slot,image,image_type) VALUES ($1,$2,$3,$4)`,
			id, len(c.RetainedImages)+i+1, image.Data, image.Type)
		if err != nil {
			return 0, err
		}
	}
	return id, nil
}

func startDate(requested *time.Time, now time.Time) time.Time {
	if requested != nil && requested.After(now) {
		return *requested
	}
	return now
}

func canBuy(settings Settings, kind string) bool {
	switch kind {
	case "banner":
		return settings.HomeSidebar || settings.NodeSidebar || settings.TopicSidebar
	case "text":
		return settings.TextLimit > 0 && (settings.HomeSidebar || settings.NodeSidebar || settings.TopicSidebar)
	case "feed":
		return settings.HomeFeed || settings.NodeFeed || settings.TopicPost
	case "partner":
		return true
	}
	return false
}

func (s Settings) Offers() []Product {
	var offers []Product
	for _, product := range s.Products() {
		if canBuy(s, product.Kind) {
			offers = append(offers, product)
		}
	}
	return offers
}

func Schedule(ctx context.Context, tx pgx.Tx, actor, owner int64, kind string, months int, requested *time.Time, location *time.Location, creative Creative) error {
	settings, err := loadSettings(ctx, tx)
	if err != nil {
		return err
	}
	if !settings.Enabled {
		return ErrDisabled
	}
	_, valid := settings.Quote(kind, months)
	now := time.Now().In(location)
	if !valid || requested != nil && requested.After(now.AddDate(1, 0, 0)) {
		return ErrInput
	}
	if err := creative.Validate(kind); err != nil {
		return err
	}
	creativeID, err := insertCreative(ctx, tx, kind, creative, 0)
	if err != nil {
		return err
	}
	start := startDate(requested, now).In(location)
	_, err = tx.Exec(ctx, `INSERT INTO ad_campaigns (owner_id,kind,status,price,duration_months,approved_id,starts_at,ends_at,requested_start)
   VALUES ($1,$2,'live',0,$3,$4,$5,$6,$7)`, owner, kind, months, creativeID, start, endDate(start, months), requested)
	if err != nil {
		return err
	}
	return event(ctx, tx, actor, "scheduled")
}

func requirePoints(ctx context.Context, tx pgx.Tx) error {
	currency, err := points.LoadSettings(ctx, tx)
	if err != nil {
		return err
	}
	if !currency.Enabled {
		return ErrDisabled
	}
	return nil
}

func ApplyAction(ctx context.Context, tx pgx.Tx, actor, id, version int64, admin bool, action, note string, creative Creative, location *time.Location) error {
	settings, err := loadSettings(ctx, tx)
	if err != nil {
		return err
	}
	if !settings.Enabled {
		return ErrDisabled
	}
	var c Campaign
	owner := actor
	if admin {
		owner = 0
	}
	err = tx.QueryRow(ctx, campaignSelect+campaignFrom+` WHERE a.id=$1 AND ($2=0 OR a.owner_id=$2) FOR NO KEY UPDATE OF a`, id, owner).Scan(scanCampaign(&c)...)
	if err != nil {
		return err
	}
	now := time.Now().In(location)
	if c.Paid != nil && (action == "pay" && !admin && c.UsesPoints() || action == "confirm_payment" && admin && c.ManualPayment()) ||
		c.Refunded != nil && action == "confirm_refund" && admin && c.ManualPayment() {
		return nil
	}
	if c.Ends != nil && !now.Before(*c.Ends) {
		return ErrState
	}
	if action == "approve" || action == "reject" || action == "edit" || action == "pay" || action == "confirm_payment" {
		if version == 0 || version != c.Current().ID {
			return ErrState
		}
	}
	note = strings.TrimSpace(note)
	if utf8.RuneCountInString(note) > 240 {
		return ErrInput
	}
	switch {
	case !admin && action == "pay" && c.Status == "awaiting_payment" && c.UsesPoints():
		if err := requirePoints(ctx, tx); err != nil {
			return err
		}
		if err := points.ChargeAdPurchase(ctx, tx, actor, id, c.Price); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE ad_campaigns SET status='pending',paid_at=statement_timestamp() WHERE id=$1`, id)
	case admin && action == "confirm_payment" && c.Status == "awaiting_payment" && c.ManualPayment():
		_, err = tx.Exec(ctx, `UPDATE ad_campaigns SET status='pending',paid_at=statement_timestamp(),payment_note=$2 WHERE id=$1`, id, note)
	case admin && action == "confirm_refund" && c.Status == "refund_pending" && c.ManualPayment():
		_, err = tx.Exec(ctx, `UPDATE ad_campaigns SET status='refunded',refunded_at=statement_timestamp(),refund_note=$2 WHERE id=$1`, id, note)
	case !admin && action == "edit" && c.Editable():
		if !settings.SelfServe {
			return ErrDisabled
		}
		err = replacePending(ctx, tx, c, creative)
	case admin && action == "approve" && c.Reviewable():
		if c.Starts == nil {
			start := startDate(c.RequestedStart, now).In(location)
			_, err = tx.Exec(ctx, `UPDATE ad_campaigns SET approved_id=pending_id,pending_id=NULL,review_note=$2,status='live',starts_at=$3,ends_at=$4 WHERE id=$1`,
				id, note, start, c.endDate(start))
		} else {
			_, err = tx.Exec(ctx, `UPDATE ad_campaigns SET approved_id=pending_id,pending_id=NULL,review_note=$2 WHERE id=$1`, id, note)
		}
		if err == nil && c.Approved.ID != 0 {
			_, err = tx.Exec(ctx, `DELETE FROM ad_creatives WHERE id=$1`, c.Approved.ID)
		}
	case admin && action == "reject" && c.Reviewable():
		if err := reject(ctx, tx, c, note); err != nil {
			return err
		}
	case admin && action == "pause" && c.Status == "live":
		_, err = tx.Exec(ctx, `UPDATE ad_campaigns SET status='paused',review_note=$2 WHERE id=$1`, id, note)
	case admin && action == "resume" && c.Status == "paused":
		_, err = tx.Exec(ctx, `UPDATE ad_campaigns SET status='live',review_note=$2 WHERE id=$1`, id, note)
	default:
		return ErrState
	}
	if err != nil {
		return err
	}
	return event(ctx, tx, actor, action)
}

func replacePending(ctx context.Context, tx pgx.Tx, c Campaign, creative Creative) error {
	previous := c.Current()
	creative.HasImage = previous.HasImage
	if err := creative.Validate(c.Kind); err != nil {
		return err
	}
	id, err := insertCreative(ctx, tx, c.Kind, creative, previous.ID)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE ad_campaigns SET pending_id=$2,review_note='' WHERE id=$1`, c.ID, id)
	if err == nil && c.Pending.ID != 0 {
		_, err = tx.Exec(ctx, `DELETE FROM ad_creatives WHERE id=$1`, c.Pending.ID)
	}
	return err
}

func reject(ctx context.Context, tx pgx.Tx, c Campaign, note string) error {
	if c.Starts != nil {
		_, err := tx.Exec(ctx, `UPDATE ad_campaigns SET pending_id=NULL,review_note=$2 WHERE id=$1`, c.ID, note)
		if err == nil {
			_, err = tx.Exec(ctx, `DELETE FROM ad_creatives WHERE id=$1`, c.Pending.ID)
		}
		return err
	}
	status := "rejected"
	if c.ManualPayment() {
		status = "refund_pending"
	} else if c.Price > 0 {
		if err := points.RefundAdPurchase(ctx, tx, c.OwnerID, c.ID); err != nil {
			return err
		}
		status = "refunded"
	}
	_, err := tx.Exec(ctx, `UPDATE ad_campaigns SET status=$2, review_note=$3,
  refunded_at=CASE WHEN $2='refunded' THEN statement_timestamp() END WHERE id=$1`, c.ID, status, note)
	return err
}

func Media(ctx context.Context, pool *pgxpool.Pool, id int64, slot int, viewer int64, admin bool) (ImageUpload, error) {
	var image ImageUpload
	err := pool.QueryRow(ctx, `SELECT media.image,media.image_type FROM (
  SELECT image,image_type FROM ad_creatives WHERE $4=0 AND id=$1 AND image IS NOT NULL
  UNION ALL SELECT image,image_type FROM ad_creative_images WHERE creative_id=$1 AND slot=$4
 ) media WHERE EXISTS (
  SELECT 1 FROM ad_campaigns a WHERE (a.approved_id=$1 AND `+active+`) OR ($2 OR a.owner_id=$3) AND (a.approved_id=$1 OR a.pending_id=$1))`,
		id, admin, viewer, slot).Scan(&image.Data, &image.Type)
	return image, err
}

// Placement is also the key under which the plugin records aggregate statistics.
func (s Settings) Placement(placement string) bool {
	return s.Enabled && map[string]bool{"home-sidebar": s.HomeSidebar, "node-sidebar": s.NodeSidebar, "topic-sidebar": s.TopicSidebar,
		"home-feed": s.HomeFeed, "node-feed": s.NodeFeed, "topic-post": s.TopicPost}[placement]
}

func (s Settings) placementKinds(placement string) []string {
	if !s.Placement(placement) {
		return nil
	}
	if strings.HasSuffix(placement, "sidebar") {
		return []string{"banner", "square", "text"}
	}
	return []string{"feed"}
}

type Ad struct {
	ID                  int64
	Kind, Placement     string
	Username            string
	directLinks         bool
	showFeedDescription bool
	Creative
}

func (a Ad) LinkURL() string {
	if a.directLinks {
		return a.Destination
	}
	return fmt.Sprintf("%s/out/%s/%d", Path, a.Placement, a.ID)
}

func (a Ad) ClickTrackingURL() string {
	if a.directLinks {
		return fmt.Sprintf("%s/click/%s/%d", Path, a.Placement, a.ID)
	}
	return ""
}

func (a Ad) FeedDescription() string {
	if a.showFeedDescription {
		return a.Description
	}
	return ""
}

func (a Ad) ImpressionURL() string {
	return fmt.Sprintf("%s/impression/%s/%d", Path, a.Placement, a.ID)
}

func HasActiveFeed(ctx context.Context, pool *pgxpool.Pool) (bool, error) {
	var present bool
	err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM ad_campaigns a WHERE a.kind='feed' AND `+active+`)`).Scan(&present)
	return present, err
}

func Select(ctx context.Context, pool *pgxpool.Pool, s Settings, placement string, offset int64, limit int) ([]Ad, error) {
	kinds := s.placementKinds(placement)
	if len(kinds) == 0 || limit <= 0 {
		return nil, nil
	}
	rows, err := pool.Query(ctx, `WITH available AS (
    SELECT a.id,a.kind,a.approved_id,a.owner_id, row_number() OVER (PARTITION BY a.kind ORDER BY a.id)-1 AS ordinal,
    count(*) OVER (PARTITION BY a.kind) AS count
    FROM ad_campaigns a WHERE a.kind=ANY($1::text[]) AND `+active+`
  ), ranked AS (
    SELECT *, (ordinal + count - (($2::bigint + $3) % count)) % count AS position FROM available
  ) SELECT a.id,a.kind,COALESCE(u.username,''),d.id,d.title,d.description,d.destination,d.image IS NOT NULL,
    d.feed_titles, ARRAY(SELECT slot FROM ad_creative_images WHERE creative_id=d.id ORDER BY slot), d.text_color, d.background_color
  FROM ranked a JOIN ad_creatives d ON d.id=a.approved_id
  LEFT JOIN users u ON a.kind='feed' AND u.id=a.owner_id AND u.account_closed_at IS NULL
  WHERE a.position < CASE a.kind WHEN 'banner' THEN $4::integer WHEN 'square' THEN $5::integer WHEN 'text' THEN $6::integer ELSE $7::integer END
  ORDER BY a.kind,a.position`, kinds, time.Now().Unix()/3600, offset, s.BannerLimit, s.SquareLimit, s.TextLimit, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Ad, error) {
		a := Ad{Placement: placement, directLinks: s.DirectLinks, showFeedDescription: s.ShowFeedDescription}
		if err := row.Scan(&a.ID, &a.Kind, &a.Username, &a.Creative.ID, &a.Title, &a.Description, &a.Destination, &a.HasImage, &a.FeedTitles, &a.ImageSlots, &a.TextColor, &a.BackgroundColor); err != nil {
			return Ad{}, err
		}
		if a.Kind == "feed" {
			if len(a.FeedTitles) > 0 {
				a.Title = a.FeedTitles[rand.IntN(len(a.FeedTitles))]
			}
			if len(a.ImageSlots) > 0 {
				a.HasImage = true
				a.ImageSlot = a.ImageSlots[rand.IntN(len(a.ImageSlots))]
			}
		}
		return a, nil
	})
}

func Record(ctx context.Context, pool *pgxpool.Pool, s Settings, id int64, placement string, click bool) (string, error) {
	kinds := s.placementKinds(placement)
	if len(kinds) == 0 {
		return "", pgx.ErrNoRows
	}
	var destination string
	err := pool.QueryRow(ctx, `WITH eligible AS (
  SELECT a.id,d.destination FROM ad_campaigns a JOIN ad_creatives d ON d.id=a.approved_id
  WHERE a.id=$1 AND a.kind=ANY($2::text[]) AND `+active+`
 ), recorded AS (
  INSERT INTO ad_statistics (campaign_id,placement,impressions,clicks)
  SELECT id,$3,(NOT $4::boolean)::integer,($4::boolean)::integer FROM eligible
  ON CONFLICT (campaign_id,placement) DO UPDATE SET impressions=ad_statistics.impressions+excluded.impressions,
  clicks=ad_statistics.clicks+excluded.clicks RETURNING campaign_id
 ) SELECT destination FROM eligible JOIN recorded ON campaign_id=id`, id, kinds, placement, click).Scan(&destination)
	return destination, err
}

func PartnerAuthors(ctx context.Context, pool *pgxpool.Pool, names []string) (map[string]bool, error) {
	rows, err := pool.Query(ctx, `SELECT DISTINCT u.username FROM users u JOIN ad_campaigns a ON a.owner_id=u.id
  WHERE u.username=ANY($1::text[]) AND a.kind='partner' AND `+active, names)
	if err != nil {
		return nil, err
	}
	names, err = pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	result := make(map[string]bool, len(names))
	for _, name := range names {
		result[name] = true
	}
	return result, nil
}
