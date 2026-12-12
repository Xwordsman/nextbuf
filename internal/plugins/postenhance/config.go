package postenhance

import (
	"context"
	"embed"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	ID                     = "post-enhance"
	Poll                   = "poll"
	Bounty                 = "bounty"
	Lottery                = "lottery"
	Redpacket              = "redpacket"
	PacketOnReply          = "reply"
	PacketDrawEntry        = "draw"
	PacketDrawHours        = 24
	MaxLotteryTickets      = 100
	MaxLotteryParticipants = 500
	MaxLotteryPrizes       = 20
	MaxLotteryDays         = 30
	MaxLotteryDuration     = MaxLotteryDays * 24 * time.Hour
)

//go:embed templates/*.html
var Templates embed.FS

var (
	ErrDisabled       = errors.New("发帖增强已停用。")
	ErrInvalid        = errors.New("请检查活动类型、选项、金额和时间设置。")
	ErrClosed         = errors.New("此活动已截止、取消或结算。")
	ErrDenied         = errors.New("当前账号无法执行此操作。")
	ErrReply          = errors.New("请选择一条符合条件的公开回帖。")
	ErrFull           = errors.New("参与人数已达上限。")
	ErrLotteryTime    = errors.New("请选择晚于发布时间且在未来 30 天内的开奖时间。")
	ErrLotteryLevel   = errors.New("你的信任等级未达到本次抽奖的参与要求。")
	ErrLotteryLimits  = errors.New("请检查参与人数和购票张数，最少值须小于或等于最多值。")
	ErrLotteryTickets = errors.New("购票张数不在本次抽奖允许的范围内。")
	ErrLotteryChanged = errors.New("购票信息已更新，请刷新页面后重新确认。")
)

type Settings struct {
	Poll                bool   `json:"poll"`
	MaxOptions          int    `json:"max_options"`
	Bounty              bool   `json:"bounty"`
	BountyMin           int64  `json:"bounty_min"`
	BountyMax           int64  `json:"bounty_max"`
	Lottery             bool   `json:"lottery"`
	LotteryCost         int64  `json:"lottery_cost"`
	LotteryTicketPrice  int64  `json:"lottery_ticket_price"`
	LotteryReply        bool   `json:"lottery_reply"`
	LotteryReplyText    string `json:"lottery_reply_text"`
	LotteryReplyBump    bool   `json:"lottery_reply_bump"`
	LotteryReplyRewards bool   `json:"lottery_reply_rewards"`
	LotteryReplyTrust   bool   `json:"lottery_reply_trust"`
	LotteryReplyNotify  bool   `json:"lottery_reply_notify"`
	Redpacket           bool   `json:"redpacket"`
	PacketMin           int64  `json:"packet_min"`
	PacketMax           int64  `json:"packet_max"`
	PacketCountMax      int    `json:"packet_count_max"`
}

func (s Settings) Available(points bool) bool {
	return s.Poll || points && (s.Bounty || s.Lottery || s.Redpacket)
}

func (s Settings) Valid() bool {
	return s.MaxOptions >= 2 && s.MaxOptions <= 50 && s.BountyMin >= 1 && s.BountyMax >= s.BountyMin && s.BountyMax <= 1000000 &&
		s.LotteryCost >= 1 && s.LotteryCost <= 1000000 && s.LotteryTicketPrice >= 1 && s.LotteryTicketPrice <= 1000000 &&
		uniqueText([]string{s.LotteryReplyText}, 120) &&
		s.PacketMin >= 1 && s.PacketMax >= s.PacketMin && s.PacketMax <= 1000000 && s.PacketCountMax >= 1 && s.PacketCountMax <= 500
}

type Prize struct {
	Name, Reward string
	Quota        int
	Codes        []string
}

type Config struct {
	Kind                    string
	Hours                   int
	Choices                 int
	Results                 string
	Options                 []string
	Amount                  int64
	Count                   int
	Entry                   string
	Random                  bool
	CreateCost              int64
	Prizes                  []Prize
	DrawAt                  *time.Time `json:",omitempty"`
	MinTrust                int        `json:",omitempty"`
	MinPeople               int        `json:",omitempty"`
	MaxPeople               int        `json:",omitempty"`
	MinTickets              int        `json:",omitempty"`
	MaxTickets              int        `json:",omitempty"`
	LegacyManualDraw        bool       `json:",omitempty"`
	LegacyReply             string     `json:",omitempty"`
	LegacyPacketShares      []int64    `json:",omitempty"`
	LegacyPacketUnavailable bool       `json:",omitempty"`
}

func (c Config) TicketLottery() bool { return c.Kind == Lottery && c.DrawAt != nil }

func (c Config) PaidLottery() bool { return c.TicketLottery() && c.Amount > 0 }

func (c Config) DrawsPacket() bool { return c.Kind == Redpacket && c.Entry == PacketDrawEntry }

func (c Config) ParticipantLimit() int {
	if c.MaxPeople > 0 {
		return c.MaxPeople
	}
	return MaxLotteryParticipants
}

func (c Config) MinTicketQuantity() int { return max(1, c.MinTickets) }

func (c Config) purchaseRange(held int) (minimum, remaining int) {
	minimum = c.MinTicketQuantity()
	if held > 0 {
		minimum = 1
	}
	return minimum, max(0, max(1, c.MaxTickets)-held)
}

func (c Config) Validate(s Settings, points bool) error {
	if c.Kind == "" {
		return nil
	}
	if c.Hours < 0 || c.Hours > 2160 {
		return ErrInvalid
	}
	valid := false
	switch c.Kind {
	case Poll:
		valid = s.Poll && len(c.Options) >= 2 && len(c.Options) <= s.MaxOptions && c.Choices >= 1 && c.Choices <= len(c.Options) &&
			slices.Contains([]string{"public", "after-vote", "after-close"}, c.Results) && (c.Results != "after-close" || c.Hours > 0) && uniqueText(c.Options, 120)
	case Bounty:
		valid = s.Bounty && points && c.Amount >= s.BountyMin && c.Amount <= s.BountyMax
	case Lottery:
		if c.MinPeople < 1 || c.MinPeople > c.MaxPeople || c.MaxPeople > MaxLotteryParticipants ||
			c.MinTickets < 1 || c.MinTickets > c.MaxTickets || c.MaxTickets > MaxLotteryTickets {
			return ErrLotteryLimits
		}
		valid = s.Lottery && points && s.LotteryCost > 0 && s.LotteryTicketPrice > 0 && c.TicketLottery() &&
			c.MinTrust >= 0 && c.MinTrust <= 4 && validPrizes(c.Prizes)
		for _, prize := range c.Prizes {
			valid = valid && uniqueText([]string{prize.Reward}, 120)
		}
	case Redpacket:
		valid = s.Redpacket && points && c.Amount >= s.PacketMin && c.Amount <= s.PacketMax && c.Count >= 1 && c.Count <= s.PacketCountMax &&
			c.Amount >= int64(c.Count) && (c.Entry == "click" || c.Entry == PacketOnReply || c.DrawsPacket())
	}
	if !valid {
		return ErrInvalid
	}
	return nil
}

func (c Config) ValidateLotteryTime(now time.Time, scheduledAt *time.Time) error {
	if c.TicketLottery() && (!c.DrawAt.After(now) || c.DrawAt.After(now.Add(MaxLotteryDuration)) || scheduledAt != nil && !c.DrawAt.After(*scheduledAt)) {
		return ErrLotteryTime
	}
	return nil
}

func uniqueText(items []string, limit int) bool {
	seen := make(map[string]bool, len(items))
	for _, item := range items {
		key := strings.ToLower(item)
		if item == "" || !utf8.ValidString(item) || utf8.RuneCountInString(item) > limit || strings.ContainsFunc(item, unicode.IsControl) || seen[key] {
			return false
		}
		seen[key] = true
	}
	return true
}

func validPrizes(prizes []Prize) bool {
	if len(prizes) == 0 || len(prizes) > MaxLotteryPrizes {
		return false
	}
	quota := 0
	var names, codes []string
	for _, prize := range prizes {
		if prize.Quota < 1 || prize.Quota > 100 || len(prize.Codes) != 0 && len(prize.Codes) != prize.Quota {
			return false
		}
		quota += prize.Quota
		names = append(names, prize.Name)
		codes = append(codes, prize.Codes...)
	}
	return quota <= 100 && uniqueText(names, 120) && uniqueText(codes, 200)
}

func LoadForWrite(ctx context.Context, tx pgx.Tx) (Settings, bool, error) {
	var settings Settings
	var enabled, points bool
	err := tx.QueryRow(ctx, `SELECT post_enhance_enabled, post_enhance_settings, point_settings @> '{"enabled":true}' FROM site_settings WHERE singleton FOR SHARE`).Scan(&enabled, &settings, &points)
	if err == nil && !enabled {
		err = ErrDisabled
	}
	return settings, points, err
}

func EnabledForWrite(ctx context.Context, tx pgx.Tx) (bool, error) {
	var enabled bool
	err := tx.QueryRow(ctx, `SELECT post_enhance_enabled FROM site_settings WHERE singleton FOR SHARE`).Scan(&enabled)
	return enabled, err
}

func Save(ctx context.Context, db *pgxpool.Pool, settings Settings) error {
	if !settings.Valid() {
		return ErrInvalid
	}
	_, err := db.Exec(ctx, `UPDATE site_settings SET post_enhance_settings = $1 WHERE singleton`, settings)
	return err
}
