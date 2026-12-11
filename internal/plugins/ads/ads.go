package ads

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	_ "golang.org/x/image/webp"

	"nextbuf/internal/forum/media"
)

//go:embed templates/*.html
var Files embed.FS

const (
	Path                  = "/ads"
	PartnersPath          = "/partners"
	MinePath              = Path + "/mine"
	ApplyPath             = Path + "/apply"
	PaymentsPath          = MinePath + "/payments"
	MaxImage              = 2 << 20
	MaxFeedVariants       = 10
	PageSize        int64 = 24
	PayPoints             = "points"
	PayCNY                = "cny"
)

var ErrInput = errors.New("请填写有效的标题、简介、链接、周期和图片素材。")
var ErrFeedTitles = errors.New("请填写 1 至 10 条广告标题，每条最多 80 字。")
var ErrFeedImages = errors.New("广告图片最多 10 张，每张不超过 2 MB。请检查新上传和保留的图片。")
var ErrImageSize = errors.New("每张广告图片不能超过 2 MB。")
var ErrImageFormat = errors.New("请选择有效的 PNG、JPEG、GIF 或 WebP 图片。")
var ErrFeedImagePixels = errors.New("每张广告图片的像素总数不能超过 800 万，请缩小图片后重试。")
var ErrState = errors.New("当前状态不支持此操作，请刷新后重试。")
var ErrDisabled = errors.New("当前无法提交或支付这项推广，请查看投放设置。")
var ErrOwner = errors.New("找不到指定的会员账号。")
var ErrLimit = errors.New("待处理的推广已达上限，请先处理已有付款或等待审核。")
var ErrQuote = errors.New("报价已更新，请核对当前金额后重新提交。")
var ErrSettings = errors.New("请检查价格、折扣、展示数量、频率和收款说明的填写范围。")
var ErrPaymentReference = errors.New("请填写有效的交易流水号，或检查该笔付款是否已提交。")
var ErrPartnerCategory = errors.New("请选择有效的商家分类。")
var ErrTextColors = errors.New("字体颜色和背景颜色须为 #RRGGBB 格式，也可以留空使用主题配色。")

const defaultPaymentInstructions = "请联系站务获取收款方式。转账后，在此提交支付平台提供的交易流水号。"

type Settings struct {
	Enabled             bool   `json:"enabled"`
	SelfServe           bool   `json:"self_serve"`
	HomeSidebar         bool   `json:"home_sidebar"`
	NodeSidebar         bool   `json:"node_sidebar"`
	TopicSidebar        bool   `json:"topic_sidebar"`
	HomeFeed            bool   `json:"home_feed"`
	NodeFeed            bool   `json:"node_feed"`
	TopicPost           bool   `json:"topic_post"`
	ShowFeedDescription bool   `json:"show_feed_description"`
	DirectLinks         bool   `json:"direct_links"`
	Rotate              bool   `json:"rotate"`
	BannerLimit         int    `json:"banner_limit"`
	SquareLimit         int    `json:"square_limit"` // Display limit for previously scheduled square ads.
	TextLimit           int    `json:"text_limit"`
	FeedEvery           int    `json:"feed_every"`
	FeedLimit           int    `json:"feed_limit"`
	PaymentMode         string `json:"payment_mode"`
	BannerPrice         int64  `json:"banner_price_cents"`
	TextPrice           int64  `json:"text_price_cents"`
	FeedPrice           int64  `json:"feed_price_cents"`
	PartnerPrice        int64  `json:"partner_price_cents"`
	BannerPoints        int64  `json:"banner_price_points"`
	TextPoints          int64  `json:"text_price_points"`
	FeedPoints          int64  `json:"feed_price_points"`
	PartnerPoints       int64  `json:"partner_price_points"`
	QuarterDiscount     int64  `json:"quarter_discount"`
	HalfYearDiscount    int64  `json:"half_year_discount"`
	YearDiscount        int64  `json:"year_discount"`
	PaymentInstructions string `json:"payment_instructions"`
}

func Defaults() Settings {
	return Settings{SelfServe: true, HomeSidebar: true, NodeSidebar: true, HomeFeed: true, NodeFeed: true, TopicPost: true,
		ShowFeedDescription: true, BannerLimit: 2, SquareLimit: 2, TextLimit: 4, FeedEvery: 10, FeedLimit: 2,
		PaymentMode: PayCNY, BannerPrice: 30000, TextPrice: 10000, FeedPrice: 50000, PartnerPrice: 28800,
		BannerPoints: 300, TextPoints: 100, FeedPoints: 500, PartnerPoints: 288,
		QuarterDiscount: 1000, HalfYearDiscount: 1000, YearDiscount: 900,
		PaymentInstructions: defaultPaymentInstructions}
}

func (s Settings) LegacyPaymentInstructions() string {
	if s.PaymentInstructions == defaultPaymentInstructions {
		return "请联系站务获取收款方式，付款时注明订单号。站务确认到账后将审核素材。"
	}
	return s.PaymentInstructions
}

func (s *Settings) UnmarshalJSON(data []byte) error {
	type storedSettings Settings
	settings := Defaults()
	if err := json.Unmarshal(data, (*storedSettings)(&settings)); err != nil {
		return err
	}
	*s = settings
	return nil
}

func (s Settings) Valid() bool {
	if s.BannerLimit < 1 || s.BannerLimit > 6 || s.TextLimit < 0 || s.TextLimit > 10 ||
		s.FeedEvery < 5 || s.FeedEvery > 100 || s.FeedLimit < 1 || s.FeedLimit > 5 ||
		utf8.RuneCountInString(s.PaymentInstructions) > 500 || strings.TrimSpace(s.PaymentInstructions) == "" ||
		s.PaymentMode != PayCNY && s.PaymentMode != PayPoints {
		return false
	}
	for _, price := range []int64{s.BannerPrice, s.TextPrice, s.FeedPrice, s.PartnerPrice, s.BannerPoints, s.TextPoints, s.FeedPoints, s.PartnerPoints} {
		if price < 0 || price > MaxPrice {
			return false
		}
	}
	for _, discount := range []int64{s.QuarterDiscount, s.HalfYearDiscount, s.YearDiscount} {
		if discount < 0 || discount > FullRate {
			return false
		}
	}
	return true
}

type Product struct {
	Kind, Name, Description, Spec, Icon string
	Price                               int64
	Months                              int
	PriceUnit                           string
}

type CatalogOffer struct {
	Product
	Amount, Unavailable string
}

type Catalog struct {
	Partner, Banner, Text, Feed *CatalogOffer
}

func (s Settings) Catalog(silenced, pointsEnabled bool, pointsName string) Catalog {
	var catalog Catalog
	for _, product := range s.Offers() {
		offer := CatalogOffer{Product: product, Amount: product.PriceText(pointsName)}
		switch {
		case !s.SelfServe:
			offer.Unavailable = "暂停自助投放"
		case silenced:
			offer.Unavailable = "当前账号暂不可申请"
		case s.PaymentMode == PayPoints && !pointsEnabled && !s.HasFreeTerm(product.Kind):
			offer.Unavailable = "论坛金币功能暂不可用"
		}
		switch product.Kind {
		case "partner":
			catalog.Partner = &offer
		case "banner":
			catalog.Banner = &offer
		case "text":
			catalog.Text = &offer
		case "feed":
			catalog.Feed = &offer
		}
	}
	return catalog
}

func (s Settings) Products() []Product {
	banner, text, feed, partner := s.BannerPrice, s.TextPrice, s.FeedPrice, s.PartnerPrice
	if s.PaymentMode == PayPoints {
		banner, text, feed, partner = s.BannerPoints, s.TextPoints, s.FeedPoints, s.PartnerPoints
	}
	return []Product{
		{"banner", "侧栏横幅", "图片显示在右侧推广栏，适合产品和活动宣传。", "约 4∶1", "photo", banner, 1, s.PaymentMode},
		{"text", "侧栏文字", "简短文案和链接，显示在图片位下方。", "最多 20 字", "list", text, 1, s.PaymentMode},
		{"feed", "信息流广告", "带广告标识，可在主题列表、卡片流和帖子内的「加入讨论」下方展示。", "多条标题、简介、可选图片", "chart-bar", feed, 1, s.PaymentMode},
		{"partner", "合作伙伴", "在合作伙伴目录展示品牌，发帖署名旁显示商家标识。", "品牌、简介、官网", "certificate", partner, 12, s.PaymentMode},
	}
}

func (s Settings) Product(kind string) Product {
	for _, product := range s.Products() {
		if product.Kind == kind {
			return product
		}
	}
	return Product{}
}

type Creative struct {
	ID                                         int64
	Title, Description, Destination, ImageType string
	PartnerCategory                            string
	TextColor, BackgroundColor                 string
	HasImage                                   bool
	Image                                      []byte
	FeedTitles                                 []string
	FeedImages                                 []ImageUpload
	ImageSlots, RetainedImages                 []int
	ImageSlot                                  int
}

type ImageUpload struct {
	Data []byte
	Type string
}

func (c Creative) ImageURL() string { return c.ImageURLAt(c.ImageSlot) }

func (c Creative) ImageURLAt(slot int) string {
	path := Path + "/media/" + strconv.FormatInt(c.ID, 10)
	if slot != 0 {
		path += "/" + strconv.Itoa(slot)
	}
	return path
}

func (c Creative) DisplayTitles() []string {
	if len(c.FeedTitles) == 0 && c.ID != 0 {
		return []string{c.Title}
	}
	return c.FeedTitles
}

func (c Creative) FeedTitleFields() [MaxFeedVariants]string {
	var fields [MaxFeedVariants]string
	copy(fields[:], c.DisplayTitles())
	return fields
}

func (c Creative) FeedPreview() Creative {
	c.Title = ""
	for _, title := range c.FeedTitles {
		if title = strings.TrimSpace(title); title != "" {
			c.Title = title
			break
		}
	}
	return c
}

func (c Creative) DisplayImageSlots() []int {
	if c.HasImage {
		return slices.Concat([]int{0}, c.ImageSlots)
	}
	return c.ImageSlots
}

func (c Creative) KeepImage(slot int) bool {
	return c.RetainedImages == nil || slices.Contains(c.RetainedImages, slot)
}

func (c Creative) BrandInitial() string {
	for _, initial := range strings.TrimSpace(c.Title) {
		return string(initial)
	}
	return "你"
}

func (c Creative) Domain() string {
	u, err := url.Parse(c.Destination)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

func (c *Creative) Validate(kind string) error {
	c.Title = strings.TrimSpace(c.Title)
	c.Description = strings.TrimSpace(c.Description)
	c.Destination = strings.TrimSpace(c.Destination)
	u, err := url.Parse(c.Destination)
	limit := 80
	if kind == "text" {
		limit = 20
		c.TextColor = strings.ToLower(strings.TrimSpace(c.TextColor))
		c.BackgroundColor = strings.ToLower(strings.TrimSpace(c.BackgroundColor))
		if !validTextAdColor(c.TextColor) || !validTextAdColor(c.BackgroundColor) {
			return ErrTextColors
		}
	} else {
		c.TextColor, c.BackgroundColor = "", ""
	}
	if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil ||
		strings.ContainsAny(c.Destination, "\\\r\n\t ") || len(c.Destination) > 2048 ||
		c.Title == "" || utf8.RuneCountInString(c.Title) > limit || utf8.RuneCountInString(c.Description) > 240 {
		return ErrInput
	}
	if kind == "feed" {
		return c.validateFeed()
	}
	if kind == "partner" && c.PartnerCategory != "" && !ValidPartnerCategory(c.PartnerCategory) {
		return ErrPartnerCategory
	}
	if len(c.Image) == 0 {
		if (kind == "banner" || kind == "square") && !c.HasImage {
			return ErrInput
		}
		return nil
	}
	if kind == "text" {
		return ErrInput
	}
	c.ImageType, err = validateImage(c.Image, kind)
	return err
}

func (c *Creative) validateFeed() error {
	if len(c.FeedTitles) > MaxFeedVariants {
		return ErrFeedTitles
	}
	titles := make([]string, 0, len(c.FeedTitles))
	for _, title := range c.FeedTitles {
		title = strings.TrimSpace(title)
		if utf8.RuneCountInString(title) > 80 {
			return ErrFeedTitles
		}
		if title != "" {
			titles = append(titles, title)
		}
	}
	if len(titles) == 0 {
		return ErrFeedTitles
	}
	c.FeedTitles = titles
	if len(c.FeedImages)+len(c.RetainedImages) > MaxFeedVariants {
		return ErrFeedImages
	}
	seen := make(map[int]bool, len(c.RetainedImages))
	for _, slot := range c.RetainedImages {
		if slot < 0 || slot > MaxFeedVariants || seen[slot] {
			return ErrFeedImages
		}
		seen[slot] = true
	}
	for i := range c.FeedImages {
		imageType, err := validateImage(c.FeedImages[i].Data, "feed")
		if err != nil {
			return err
		}
		c.FeedImages[i].Type = imageType
	}
	return nil
}

func validateImage(data []byte, kind string) (string, error) {
	if len(data) > MaxImage {
		return "", ErrImageSize
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || config.Width <= 0 || config.Height <= 0 {
		return "", ErrImageFormat
	}
	// Other forum uploads register more decoders than the advertising tables accept.
	switch format {
	case "png", "jpeg", "gif", "webp":
	default:
		return "", ErrImageFormat
	}
	if kind == "feed" {
		if config.Width > media.MaxImagePixels/config.Height {
			return "", ErrFeedImagePixels
		}
	} else if config.Width < 32 || config.Height < 32 || config.Width > 2048 || config.Height > 2048 {
		return "", ErrInput
	}
	ratio := float64(config.Width) / float64(config.Height)
	if kind == "banner" && (ratio < 3.5 || ratio > 4.5) || kind == "square" && (ratio < 0.9 || ratio > 1.1) {
		return "", ErrInput
	}
	if _, _, err := image.Decode(bytes.NewReader(data)); err != nil {
		return "", ErrImageFormat
	}
	return "image/" + format, nil
}

type Campaign struct {
	ID, OwnerID, Price, Impressions, Clicks, Total int64
	Username, Kind, Status, Note                   string
	PriceUnit                                      string
	PaymentNote, RefundNote                        string
	Months, LegacyDays                             *int
	Paid, Refunded                                 *time.Time
	Starts, Ends, RequestedStart                   *time.Time
	Approved, Pending                              Creative
}

func (c Campaign) Current() Creative {
	if c.Pending.ID != 0 {
		return c.Pending
	}
	return c.Approved
}

func (c Campaign) Label() string {
	if c.Kind == "square" {
		return "侧栏方图"
	}
	return Defaults().Product(c.Kind).Name
}

func (c Campaign) State() string {
	if c.Ends != nil && !time.Now().Before(*c.Ends) {
		return "已到期"
	}
	if c.Status == "live" && c.Starts != nil && time.Now().Before(*c.Starts) {
		return "待上线"
	}
	return map[string]string{"pending": "待审核", "awaiting_payment": "待付款", "rejected": "未通过", "live": "投放中", "paused": "已暂停",
		"refund_pending": "待退款", "refunded": "已退款", "retired": "已停止受理"}[c.Status]
}

func (c Campaign) Editable() bool {
	return c.Status == "awaiting_payment" || c.Status == "pending" || c.Status == "live" && c.Ends != nil && time.Now().Before(*c.Ends)
}

func (c Campaign) Reviewable() bool {
	return c.Pending.ID != 0 && (c.Price == 0 || c.Paid != nil) &&
		(c.Status == "pending" || (c.Status == "live" || c.Status == "paused") && c.Ends != nil && time.Now().Before(*c.Ends))
}

func (c Campaign) CTR() string {
	if c.Impressions == 0 {
		return "—"
	}
	return strconv.FormatFloat(100*float64(c.Clicks)/float64(c.Impressions), 'f', 1, 64) + "%"
}
