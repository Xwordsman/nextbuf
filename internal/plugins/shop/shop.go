package shop

import (
	"cmp"
	"context"
	"embed"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nextbuf/internal/forum/points"
)

const Path = "/shop"
const PageSize = 20
const MaxQuantity = 100

//go:embed templates/*.html static/*.css
var Files embed.FS

var (
	ErrDisabled    = errors.New("商城暂不可用。")
	ErrInvalid     = errors.New("请检查填写的商城信息。")
	ErrUnavailable = errors.New("该商品已售罄、价格已变动或已下架，请刷新后重试。")
	ErrLimit       = errors.New("已达到该商品的持有上限。")
	ErrItem        = errors.New("该道具不可使用，或已过期。")
	ErrPromotion   = errors.New("推广名额已满，或你已有同类主题效果在生效。")
	ErrDuplicate   = errors.New("此操作已提交，请刷新后再试。")
	codePattern    = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{1,63}$`)
	requestPattern = regexp.MustCompile(`^[A-Za-z0-9]{26}$`)
	colorPattern   = regexp.MustCompile(`^#[0-9a-f]{6}$`)
)

var Kinds = []string{"color", "frame", "uid-mark", "number", "checkin", "highlight", "node", "global"}
var Tones = []string{"red", "orange", "gold", "green", "cyan", "blue", "purple", "silver", "iron", "bronze", "platinum", "emerald", "diamond", "master", "grandmaster", "challenger", "rainbow", "blackgold", "cyber", "neon", "cartoon", "pop"}

var NumberCategories = []string{"triple", "quadruple", "love", "sequence", "symmetric", "brands", "geek", "featured", "prestige", "year", "fortune"}

func NumberCategoryLabel(category string) string {
	return map[string]string{"triple": "三位豹子", "quadruple": "四位豹子", "love": "爱情靓号", "sequence": "顺子靓号",
		"symmetric": "对称靓号", "brands": "名牌名校", "geek": "极客精神", "featured": "精选专区",
		"prestige": "登峰造极", "year": "纪元年份", "fortune": "顺意发财"}[category]
}

func Label(value string) string {
	if label := map[string]string{"platinum": "铂金", "emerald": "翡翠", "diamond": "钻石", "master": "大师", "grandmaster": "宗师", "challenger": "王者"}[value]; label != "" {
		return label
	}
	return map[string]string{"color": "昵称颜色", "frame": "头像框", "uid-mark": "UID 金标", "number": "独立靓号", "checkin": "签到道具", "highlight": "标题高亮", "node": "节点推广", "global": "全站推广", "purchase": "购买", "equip": "装备", "remove": "卸下", "use": "使用", "red": "红色", "orange": "橙色", "gold": "金色", "green": "绿色", "cyan": "青色", "blue": "蓝色", "purple": "紫色", "silver": "银色", "iron": "黑铁", "bronze": "青铜", "rainbow": "彩虹", "blackgold": "黑金", "cyber": "赛博", "neon": "霓虹", "cartoon": "卡通", "pop": "波普"}[value]
}

type Settings struct {
	Enabled           bool `json:"enabled"`
	PromotionLimit    int  `json:"promotion_limit"`
	CheckInMultiplier int  `json:"checkin_multiplier,omitempty"`
}

func (s Settings) Multiplier() int {
	if s.CheckInMultiplier == 0 {
		return 2
	}
	return s.CheckInMultiplier
}

func SaveSettings(ctx context.Context, tx pgx.Tx, userID int64, cfg Settings) error {
	if cfg.PromotionLimit < 1 || cfg.PromotionLimit > 50 || cfg.Multiplier() < 1 || cfg.Multiplier() > 100 {
		return ErrInvalid
	}
	if _, err := tx.Exec(ctx, `UPDATE site_settings SET shop_settings = $1 WHERE singleton`, cfg); err != nil {
		return err
	}
	return event(ctx, tx, "shop_settings_saved", userID, 0)
}

type Product struct {
	ID                                        int64
	Code, Name, Description, Kind, Appearance string
	NumberCategory                            string
	Number, Price                             int64
	Hours, Stock, Sold, Hold                  int
	Listed                                    bool
	Total                                     int64
}

func (p Product) SoldOut() bool { return p.Stock >= 0 && p.Sold >= p.Stock }

func (p Product) PurchaseLimit() int {
	if p.Kind != "checkin" {
		return 1
	}
	if p.Stock >= 0 {
		return min(p.Hold, p.Stock-p.Sold)
	}
	return p.Hold
}

func (p Product) Valid() bool {
	if !codePattern.MatchString(p.Code) || strings.TrimSpace(p.Name) == "" || utf8.RuneCountInString(p.Name) > 64 ||
		utf8.RuneCountInString(p.Description) > 255 || strings.ContainsFunc(p.Name+p.Description, unicode.IsControl) ||
		p.Price < 0 || p.Price > 1000000000 || p.Stock < -1 || p.Stock > 1000000000 || p.Hold < 1 || p.Hold > 100 || p.Hours < 0 || p.Hours > 8760 {
		return false
	}
	if p.Kind == "number" {
		return p.Number > 0 && p.Hours == 0 && p.Stock == 1 && p.Hold == 1 && p.Appearance == "" &&
			(p.NumberCategory == "" || slices.Contains(NumberCategories, p.NumberCategory))
	}
	if p.Number != 0 || p.NumberCategory != "" {
		return false
	}
	switch p.Kind {
	case "color", "frame":
		return slices.Contains(Tones, p.Appearance)
	case "highlight":
		return p.Hours > 0 && slices.Contains(Tones, p.Appearance)
	case "node", "global":
		return p.Hours > 0 && p.Appearance == ""
	case "checkin", "uid-mark":
		return p.Hours == 0 && p.Appearance == ""
	}
	return false
}

const productColumns = `id, code, name, description, kind, appearance, number_category, COALESCE(vanity_number, 0),
    price, duration_hours, COALESCE(stock, -1), sold, hold_limit, listed`

func Products(ctx context.Context, pool *pgxpool.Pool, admin bool, kind, category string, page int64) ([]Product, error) {
	rows, err := pool.Query(ctx, `SELECT `+productColumns+`, count(*) OVER() FROM shop_products
		WHERE ($1 OR listed) AND ($2 = '' OR kind = $2) AND ($5 = '' OR number_category = $5)
		ORDER BY CASE WHEN $2 = 'number' THEN COALESCE(stock,1) <= sold ELSE false END,
			CASE WHEN $2 = 'number' THEN price END, CASE WHEN $2 = 'number' THEN vanity_number END, id
		LIMIT $3 OFFSET $4`, admin, kind, PageSize, (page-1)*PageSize, category)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Product])
}

func FindProduct(ctx context.Context, pool *pgxpool.Pool, id int64) (Product, error) {
	return findProduct(ctx, pool, id, false)
}

type rowQuerier interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func findProduct(ctx context.Context, db rowQuerier, id int64, lock bool) (Product, error) {
	query := `SELECT ` + productColumns + `, 0::bigint FROM shop_products WHERE id = $1`
	if lock {
		query += ` FOR UPDATE`
	}
	var p Product
	err := db.QueryRow(ctx, query, id).Scan(&p.ID, &p.Code, &p.Name, &p.Description, &p.Kind, &p.Appearance, &p.NumberCategory,
		&p.Number, &p.Price, &p.Hours, &p.Stock, &p.Sold, &p.Hold, &p.Listed, &p.Total)
	return p, err
}

func SaveProduct(ctx context.Context, tx pgx.Tx, userID int64, p Product) error {
	if !p.Valid() {
		return ErrInvalid
	}
	if p.ID != 0 {
		result, err := tx.Exec(ctx, `UPDATE shop_products SET name=$2, description=$3, appearance=$4, price=$5,
			 duration_hours=$6, stock=NULLIF($7,-1), hold_limit=$8, listed=$9, number_category=$13
            WHERE id=$1 AND code=$10 AND kind=$11 AND COALESCE(vanity_number,0)=$12 AND ($7=-1 OR sold <= $7)`,
			p.ID, p.Name, p.Description, p.Appearance, p.Price, p.Hours, p.Stock, p.Hold, p.Listed, p.Code, p.Kind, p.Number, p.NumberCategory)
		if err != nil {
			return err
		}
		if result.RowsAffected() != 1 {
			return ErrInvalid
		}
	} else {
		_, err := tx.Exec(ctx, `INSERT INTO shop_products (code,name,description,kind,appearance,vanity_number,price,duration_hours,stock,hold_limit,listed,number_category)
			VALUES ($1,$2,$3,$4,$5,NULLIF($6::bigint,0),$7,$8,NULLIF($9,-1),$10,$11,$12)`, p.Code, p.Name, p.Description, p.Kind, p.Appearance,
			p.Number, p.Price, p.Hours, p.Stock, p.Hold, p.Listed, p.NumberCategory)
		if err != nil {
			return err
		}
	}
	return event(ctx, tx, "shop_product_saved", userID, 0)
}

type ProductPrice struct {
	ID, Price, PreviousPrice int64
	Listed, PreviouslyListed bool
}

var ErrProductChanged = errors.New("商品价格或上架状态已变化，请核对后再保存。")

func SavePrices(ctx context.Context, tx pgx.Tx, userID int64, changes []ProductPrice) error {
	if len(changes) == 0 || len(changes) > PageSize {
		return ErrInvalid
	}
	slices.SortFunc(changes, func(a, b ProductPrice) int { return cmp.Compare(a.ID, b.ID) })
	changed := false
	for index, p := range changes {
		if p.ID < 1 || p.Price < 0 || p.Price > 1000000000 || index > 0 && changes[index-1].ID == p.ID {
			return ErrInvalid
		}
		if p.Price == p.PreviousPrice && p.Listed == p.PreviouslyListed {
			continue
		}
		result, err := tx.Exec(ctx, `UPDATE shop_products SET price = $2, listed = $3
			WHERE id = $1 AND price = $4 AND listed = $5`, p.ID, p.Price, p.Listed, p.PreviousPrice, p.PreviouslyListed)
		if err != nil {
			return err
		}
		if result.RowsAffected() != 1 {
			return ErrProductChanged
		}
		changed = true
	}
	if changed {
		return event(ctx, tx, "shop_product_saved", userID, 0)
	}
	return nil
}

func (p Product) Duration() string { return duration(p.Hours) }

func duration(hours int) string {
	if hours == 0 {
		return "永久 / 一次性"
	}
	if hours%24 == 0 {
		return strconv.Itoa(hours/24) + " 天"
	}
	return strconv.Itoa(hours) + " 小时"
}

type Item struct {
	ID                     int64
	Name, Kind, Appearance string
	Number                 int64
	Hours                  int
	Equipped               bool
	Expires, Consumed      *time.Time
	Expired                bool
	Total                  int64
}

func (i Item) Equipment() bool {
	return slices.Contains([]string{"color", "frame", "uid-mark"}, i.Kind)
}
func (i Item) TopicEffect() bool {
	return slices.Contains([]string{"highlight", "node", "global"}, i.Kind)
}
func (i Item) Duration() string { return duration(i.Hours) }

func Inventory(ctx context.Context, pool *pgxpool.Pool, userID int64, page int64) ([]Item, error) {
	rows, err := pool.Query(ctx, `SELECT id, name, kind, appearance, COALESCE(vanity_number,0), duration_hours, equipped,
        expires_at, consumed_at, COALESCE(expires_at <= statement_timestamp(),false), count(*) OVER()
        FROM shop_inventory WHERE user_id=$1 AND consumed_at IS NULL AND (expires_at IS NULL OR expires_at > statement_timestamp())
        ORDER BY id DESC LIMIT $2 OFFSET $3`, userID, PageSize, (page-1)*PageSize)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Item])
}

type Operation struct {
	Username, Action, Name, Kind string
	Price                        int64
	Quantity                     int
	At                           time.Time
	Total                        int64
}

func History(ctx context.Context, pool *pgxpool.Pool, userID, page int64) ([]Operation, error) {
	rows, err := pool.Query(ctx, `SELECT o.username, o.action, i.name, i.kind, o.price, o.quantity, o.created_at, count(*) OVER()
        FROM shop_operations o JOIN shop_inventory i ON i.id=o.inventory_id WHERE ($1=0 OR o.user_id=$1)
        ORDER BY o.id DESC LIMIT $2 OFFSET $3`, userID, PageSize, (page-1)*PageSize)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Operation])
}

func RecentPurchases(ctx context.Context, pool *pgxpool.Pool) ([]Operation, error) {
	rows, err := pool.Query(ctx, `SELECT u.username, o.action, i.name, i.kind, o.price, o.quantity, o.created_at, 0::bigint
		FROM shop_operations o JOIN shop_inventory i ON i.id=o.inventory_id JOIN users u ON u.id=o.user_id
		WHERE o.action='purchase' ORDER BY o.id DESC LIMIT $1`, PageSize)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Operation])
}

func available(ctx context.Context, tx pgx.Tx) (Settings, error) {
	var settings Settings
	var enabled bool
	err := tx.QueryRow(ctx, `SELECT shop_settings, site_open AND point_settings @> '{"enabled":true}' FROM site_settings WHERE singleton`).Scan(&settings, &enabled)
	if err == nil && !(enabled && settings.Enabled) {
		err = ErrDisabled
	}
	return settings, err
}

func ValidRequestKey(key string) bool { return requestPattern.MatchString(key) }
func ValidColor(color string) bool    { return colorPattern.MatchString(color) }

func alreadyDone(ctx context.Context, tx pgx.Tx, member int64, key, action string, id, topicID, price int64, quantity int, color string) (bool, error) {
	var matches bool
	err := tx.QueryRow(ctx, `SELECT o.action=$3 AND COALESCE(o.topic_id,0)=$5 AND o.price=$6 AND o.quantity=$7 AND o.requested_color=$8
        AND (CASE WHEN $3='purchase' THEN i.product_id ELSE i.id END)=$4
        FROM shop_operations o JOIN shop_inventory i ON i.id=o.inventory_id WHERE o.user_id=$1 AND o.request_key=$2`,
		member, key, action, id, topicID, price, quantity, color).Scan(&matches)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err == nil && !matches {
		return false, ErrDuplicate
	}
	return matches, err
}

func record(ctx context.Context, tx pgx.Tx, userID, inventoryID, topicID, price int64, quantity int, key, action, color string) (int64, error) {
	var id int64
	err := tx.QueryRow(ctx, `INSERT INTO shop_operations (user_id,username,request_key,action,inventory_id,topic_id,price,quantity,requested_color)
		SELECT id,username,NULLIF($5,''),$6,$2,NULLIF($3::bigint,0),$4,$7,$8 FROM users WHERE id=$1 RETURNING id`,
		userID, inventoryID, topicID, price, key, action, quantity, color).Scan(&id)
	return id, err
}

func event(ctx context.Context, tx pgx.Tx, kind string, userID, topicID int64) error {
	_, err := tx.Exec(ctx, `INSERT INTO forum_events (event_type, node_id, topic_id, post_id, actor_id)
        VALUES ($1, COALESCE((SELECT node_id FROM topics WHERE id=$3),0), $3, 0, $2)`, kind, userID, topicID)
	return err
}

// The host holds the member row for the duration of the transaction.
func Purchase(ctx context.Context, tx pgx.Tx, userID, productID, price int64, quantity int, key string) error {
	if quantity < 1 || quantity > MaxQuantity || price < 0 || price > 1_000_000_000 {
		return ErrInvalid
	}
	total := price * int64(quantity)
	if done, err := alreadyDone(ctx, tx, userID, key, "purchase", productID, 0, total, quantity, ""); done || err != nil {
		return err
	}
	if _, err := available(ctx, tx); err != nil {
		return err
	}
	product, err := findProduct(ctx, tx, productID, true)
	if err != nil {
		return err
	}
	if !product.Listed || product.Stock >= 0 && product.Stock-product.Sold < quantity || product.Price != price {
		return ErrUnavailable
	}
	if product.Kind != "checkin" && quantity != 1 {
		return ErrInvalid
	}
	var count int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM shop_inventory WHERE user_id=$1 AND consumed_at IS NULL
        AND (expires_at IS NULL OR expires_at > statement_timestamp()) AND (product_id=$2 OR ($3='number' AND kind='number'))`,
		userID, productID, product.Kind).Scan(&count); err != nil {
		return err
	}
	if count+quantity > product.Hold {
		return ErrLimit
	}
	var itemID int64
	if err := tx.QueryRow(ctx, `WITH items AS (
		INSERT INTO shop_inventory (user_id,product_id,name,kind,appearance,vanity_number,duration_hours)
		SELECT $1,id,name,kind,appearance,vanity_number,duration_hours FROM shop_products
		CROSS JOIN generate_series(1, $3::integer) WHERE id=$2 RETURNING id)
		SELECT min(id) FROM items`, userID, productID, quantity).Scan(&itemID); err != nil {
		return err
	}
	operationID, err := record(ctx, tx, userID, itemID, 0, total, quantity, key, "purchase", "")
	if err != nil {
		return err
	}
	if err := points.ChargeShopPurchase(ctx, tx, userID, operationID, total); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE shop_products SET sold=sold+$2 WHERE id=$1`, productID, quantity); err != nil {
		return err
	}
	if (Item{Kind: product.Kind}).Equipment() {
		var active bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM shop_inventory WHERE user_id=$1 AND kind=$2
			AND equipped AND consumed_at IS NULL AND (expires_at IS NULL OR expires_at > statement_timestamp()))`, userID, product.Kind).Scan(&active); err != nil {
			return err
		}
		if !active {
			if err := equip(ctx, tx, userID, itemID, product.Kind); err != nil {
				return err
			}
		}
	}
	return event(ctx, tx, "shop_purchased", userID, 0)
}

func equip(ctx context.Context, tx pgx.Tx, userID, itemID int64, kind string) error {
	if _, err := tx.Exec(ctx, `UPDATE shop_inventory SET equipped=false WHERE user_id=$1 AND kind=$2 AND equipped`, userID, kind); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE shop_inventory SET equipped=true, expires_at=COALESCE(expires_at,
		statement_timestamp()+NULLIF(duration_hours,0)*interval '1 hour') WHERE id=$1`, itemID)
	return err
}

// The host checks topic ownership and visibility before using a topic effect.
func Use(ctx context.Context, tx pgx.Tx, userID, itemID, topicID int64, key, action, color string) error {
	if color != "" && (action != "use" || !ValidColor(color)) {
		return ErrInvalid
	}
	if done, err := alreadyDone(ctx, tx, userID, key, action, itemID, topicID, 0, 1, color); done || err != nil {
		return err
	}
	cfg, err := available(ctx, tx)
	if err != nil {
		return err
	}
	var item Item
	err = tx.QueryRow(ctx, `SELECT id,kind,appearance,duration_hours,equipped FROM shop_inventory
        WHERE user_id=$1 AND id=$2 AND consumed_at IS NULL AND (expires_at IS NULL OR expires_at > statement_timestamp())`,
		userID, itemID).Scan(&item.ID, &item.Kind, &item.Appearance, &item.Hours, &item.Equipped)
	if err != nil {
		return err
	}
	if color != "" {
		if item.Kind != "highlight" {
			return ErrInvalid
		}
		item.Appearance = color
	}
	switch {
	case action == "use" && topicID > 0 && item.TopicEffect():
		err = promote(ctx, tx, userID, topicID, item, cfg.PromotionLimit)
	case action == "equip" && topicID == 0 && item.Equipment() && !item.Equipped:
		err = equip(ctx, tx, userID, itemID, item.Kind)
	case action == "remove" && topicID == 0 && item.Equipment() && item.Equipped:
		_, err = tx.Exec(ctx, `UPDATE shop_inventory SET equipped=false WHERE id=$1`, itemID)
	default:
		return ErrItem
	}
	if err != nil {
		return err
	}
	if _, err := record(ctx, tx, userID, itemID, topicID, 0, 1, key, action, color); err != nil {
		return err
	}
	return event(ctx, tx, "shop_item_used", userID, topicID)
}

func promote(ctx context.Context, tx pgx.Tx, userID, topicID int64, item Item, limit int) error {
	// Serialize the site-wide capacity check across different topics and members.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(684115973, 1)`); err != nil {
		return err
	}
	var member, total int
	err := tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE user_id=$1), count(*) FROM shop_promotions
        WHERE topic_id IS NOT NULL AND expires_at > statement_timestamp() AND (kind='highlight')=$2`, userID, item.Kind == "highlight").Scan(&member, &total)
	if err != nil {
		return err
	}
	if member > 0 || item.Kind != "highlight" && total >= limit {
		return ErrPromotion
	}
	if _, err := tx.Exec(ctx, `INSERT INTO shop_promotions (inventory_id,user_id,topic_id,kind,appearance,expires_at)
        VALUES ($1,$2,$3,$4,$5,statement_timestamp()+$6*interval '1 hour')`, item.ID, userID, topicID, item.Kind, item.Appearance, item.Hours); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE shop_inventory SET consumed_at=statement_timestamp() WHERE id=$1`, item.ID)
	return err
}

func HasCheckInCard(ctx context.Context, db rowQuerier, userID int64) (bool, error) {
	var has bool
	err := db.QueryRow(ctx, `SELECT EXISTS (SELECT FROM shop_inventory WHERE user_id=$1 AND kind='checkin' AND consumed_at IS NULL)`, userID).Scan(&has)
	return has, err
}

// ConsumeCheckIn runs only after the host has checked the day and locked the member.
func ConsumeCheckIn(ctx context.Context, tx pgx.Tx, userID int64) (int64, error) {
	settings, err := available(ctx, tx)
	if err != nil {
		return 0, err
	}
	var id int64
	err = tx.QueryRow(ctx, `UPDATE shop_inventory SET consumed_at=statement_timestamp() WHERE id=(SELECT id FROM shop_inventory
        WHERE user_id=$1 AND kind='checkin' AND consumed_at IS NULL ORDER BY id LIMIT 1) RETURNING id`, userID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrItem
	}
	if err != nil {
		return 0, err
	}
	if _, err := record(ctx, tx, userID, id, 0, 0, 1, "", "checkin", ""); err != nil {
		return 0, err
	}
	return int64(settings.Multiplier()), event(ctx, tx, "shop_checkin_card_used", userID, 0)
}
