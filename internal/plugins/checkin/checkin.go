package checkin

import (
	"context"
	"errors"
	"math/rand/v2"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nextbuf/internal/forum/points"
	"nextbuf/internal/plugins/shop"
)

const DayLayout = "2006-01-02"

type Settings struct {
	Enabled      bool        `json:"enabled"`
	Automatic    bool        `json:"automatic"`
	Reward       int64       `json:"reward"`
	RewardMax    int64       `json:"reward_max,omitempty"`
	BonusEnabled bool        `json:"continuous_bonus_open"`
	BonusTiers   []BonusTier `json:"continuous_tiers"`
	Notify       bool        `json:"notify"`
}

type BonusTier struct {
	Days   int   `json:"days"`
	Reward int64 `json:"reward"`
}

func (s Settings) BonusText() string {
	var lines []string
	for _, tier := range s.BonusTiers {
		lines = append(lines, strconv.Itoa(tier.Days)+"="+strconv.FormatInt(tier.Reward, 10))
	}
	return strings.Join(lines, "\n")
}

func ReadSettings(form url.Values) (Settings, string) {
	enabled, automatic := form.Get("enabled"), form.Get("automatic")
	reward, err := strconv.ParseInt(form.Get("reward"), 10, 64)
	settings := Settings{Enabled: enabled == "yes", Automatic: automatic == "yes", Reward: reward}
	if enabled != "yes" && enabled != "no" || automatic != "yes" && automatic != "no" || err != nil || reward < 0 || reward > 2147483647 {
		return settings, "请选择签到和自动签到状态，并输入 0 至 2147483647 之间的整数作为奖励。"
	}
	settings.Notify = form.Has("notify")
	settings.BonusEnabled = form.Has("continuous_bonus_open")
	if raw := form.Get("reward_max"); raw != "" {
		value, err := strconv.ParseUint(raw, 10, 31)
		if err != nil {
			return settings, "签到奖励须为 0 至 2147483647 之间的整数。"
		}
		settings.RewardMax = int64(value)
	}
	seen := make(map[int]bool)
	for _, line := range strings.Split(strings.TrimSpace(form.Get("continuous_tiers")), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		daysText, rewardText, ok := strings.Cut(line, "=")
		days, daysErr := strconv.Atoi(strings.TrimSpace(daysText))
		bonus, bonusErr := strconv.ParseUint(strings.TrimSpace(rewardText), 10, 31)
		if !ok || daysErr != nil || bonusErr != nil || days < 1 || days > 2147483647 || seen[days] {
			return settings, "连签奖励每行填写一个“天数=奖励”档位，天数须为正整数且不能重复，奖励须为非负整数。"
		}
		seen[days] = true
		settings.BonusTiers = append(settings.BonusTiers, BonusTier{Days: days, Reward: int64(bonus)})
	}
	slices.SortFunc(settings.BonusTiers, func(a, b BonusTier) int { return a.Days - b.Days })
	if settings.RewardMax != 0 && settings.RewardMax < reward {
		return settings, "奖励上限须大于或等于基础奖励。"
	}
	return settings, ""
}

func (s Settings) Bonus(streak int) int64 {
	if !s.BonusEnabled {
		return 0
	}
	var best BonusTier
	for _, tier := range s.BonusTiers {
		if tier.Days > best.Days && tier.Days <= streak {
			best = tier
		}
	}
	return best.Reward
}

func (s Settings) RewardCeiling() int64 { return max(s.Reward, s.RewardMax) }

func Save(ctx context.Context, pool *pgxpool.Pool, settings Settings) error {
	_, err := pool.Exec(ctx, `UPDATE site_settings SET checkin_settings = $1 WHERE singleton`, settings)
	return err
}

var (
	ErrDisabled = errors.New("check-in is disabled")
	ErrMember   = errors.New("member cannot check in")
	ErrDay      = errors.New("check-in day has changed")
)

type Result struct {
	Day         time.Time
	Balance     int64
	AlreadyDone bool
}

// Day converts a site's local date to a date-only value for PostgreSQL.
func Day(local time.Time) time.Time {
	year, month, day := local.Date()
	return time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
}

func Claim(ctx context.Context, pool *pgxpool.Pool, userID int64, expectedDay string, automatic bool, localTime func(time.Time, string) time.Time) (Result, error) {
	return ClaimWithCard(ctx, pool, userID, expectedDay, automatic, false, localTime)
}

func ClaimWithCard(ctx context.Context, pool *pgxpool.Pool, userID int64, expectedDay string, automatic, useCard bool, localTime func(time.Time, string) time.Time) (Result, error) {
	var result Result
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		var settings Settings
		var open, pointsEnabled bool
		var zone string
		if err := tx.QueryRow(ctx, `SELECT checkin_settings, site_open, point_settings @> '{"enabled":true}',
			COALESCE(time_settings->>'zone', '') FROM site_settings WHERE singleton FOR SHARE`).Scan(&settings, &open, &pointsEnabled, &zone); err != nil {
			return err
		}
		if !open || !settings.Enabled || automatic && !settings.Automatic {
			return ErrDisabled
		}
		var untilSilenced, untilSuspended *time.Time
		err := tx.QueryRow(ctx, `SELECT copper_balance, silenced_until, suspended_until FROM users
			WHERE id = $1 AND NOT is_bot AND `+credentialCondition+` FOR NO KEY UPDATE`, userID).
			Scan(&result.Balance, &untilSilenced, &untilSuspended)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrMember
		}
		if err != nil {
			return err
		}
		at := time.Now()
		if untilSilenced != nil && untilSilenced.After(at) || untilSuspended != nil && untilSuspended.After(at) {
			return ErrMember
		}
		result.Day = Day(localTime(at, zone))
		if result.Day.Format(DayLayout) != expectedDay {
			return ErrDay
		}
		var yesterdayStreak int
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM daily_checkins WHERE user_id = $1 AND checkin_day = $2),
			COALESCE((SELECT streak FROM daily_checkins WHERE user_id = $1 AND checkin_day = $2::date - 1), 0)`,
			userID, result.Day).Scan(&result.AlreadyDone, &yesterdayStreak); err != nil || result.AlreadyDone {
			return err
		}
		source := "manual"
		if automatic {
			source = "automatic"
		}
		reward := int64(0)
		if pointsEnabled {
			reward = settings.Reward + rand.Int64N(settings.RewardCeiling()-settings.Reward+1) + settings.Bonus(yesterdayStreak+1)
		}
		if useCard {
			if automatic || reward == 0 {
				return shop.ErrItem
			}
			multiplier, err := shop.ConsumeCheckIn(ctx, tx, userID)
			if err != nil {
				return err
			}
			reward *= multiplier
		}
		if _, err := tx.Exec(ctx, `INSERT INTO daily_checkins (user_id, checkin_day, checked_in_at, source, reward, streak, notification_at)
			VALUES ($1, $2, $3::timestamptz, $4, $5, $6, CASE WHEN $7::boolean THEN $3::timestamptz END)`, userID, result.Day, at, source, reward, yesterdayStreak+1, settings.Notify && reward > 0); err != nil {
			return err
		}
		if err := points.AwardCheckIn(ctx, tx, userID, reward, result.Day, at); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO forum_events (event_type, node_id, topic_id, post_id, actor_id, created_at)
			VALUES ('member_checked_in', 0, 0, 0, $1, $2)`, userID, at); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT copper_balance FROM users WHERE id = $1`, userID).Scan(&result.Balance)
	})
	return result, err
}

const credentialCondition = `password_hash IS NOT NULL`

type Month struct {
	Days       []int
	Total      int
	Streak     int
	Today      bool
	TodayAward int64
}

type CalendarCell struct {
	Day                        int
	Today, Checked, OtherMonth bool
}

func Calendar(start, today time.Time, checked []int) []CalendarCell {
	padding := int(start.Weekday())
	last := start.AddDate(0, 1, -1).Day()
	cells := make([]CalendarCell, (padding+last+6)/7*7)
	for i := range cells {
		date := start.AddDate(0, 0, i-padding)
		cells[i] = CalendarCell{Day: date.Day(), Today: date.Equal(today) && date.Month() == start.Month(), OtherMonth: date.Month() != start.Month()}
	}
	for _, day := range checked {
		cells[padding+day-1].Checked = true
	}
	return cells
}

func MemberMonth(ctx context.Context, pool *pgxpool.Pool, userID int64, start, today time.Time) (Month, error) {
	var month Month
	yesterday := today.AddDate(0, 0, -1)
	end := start.AddDate(0, 1, 0)
	rows, err := pool.Query(ctx, `SELECT checkin_day, reward, streak FROM daily_checkins WHERE user_id = $1
		AND ((checkin_day >= $2 AND checkin_day < $3) OR checkin_day IN ($4, $5)) ORDER BY checkin_day`,
		userID, start, end, yesterday, today)
	if err != nil {
		return month, err
	}
	defer rows.Close()
	for rows.Next() {
		var date time.Time
		var reward int64
		var streak int
		if err := rows.Scan(&date, &reward, &streak); err != nil {
			return month, err
		}
		if !date.Before(start) && date.Before(end) {
			month.Days = append(month.Days, date.Day())
		}
		if date.Equal(yesterday) || date.Equal(today) {
			month.Streak = streak
		}
		if date.Equal(today) {
			month.Today, month.TodayAward = true, reward
		}
	}
	month.Total = len(month.Days)
	return month, rows.Err()
}

type Rank struct {
	Position int
	Username string
	Name     string
	Avatar   string
	Days     int
}

func Leaderboard(ctx context.Context, pool *pgxpool.Pool, start time.Time) ([]Rank, error) {
	rows, err := pool.Query(ctx, `SELECT dense_rank() OVER (ORDER BY totals.days DESC),
		u.username, u.display_name, COALESCE(u.avatar_key, ''), totals.days FROM (
			SELECT user_id, count(*) AS days FROM daily_checkins WHERE checkin_day >= $1 AND checkin_day < $2 GROUP BY user_id
		) totals JOIN users u ON u.id = totals.user_id
		WHERE NOT u.is_bot AND `+credentialCondition+` AND (u.suspended_until IS NULL OR u.suspended_until <= now())
		ORDER BY totals.days DESC, u.id LIMIT 20`, start, start.AddDate(0, 1, 0))
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Rank])
}

const RankPageSize = 10

type ActivityRank struct {
	Username, Name, Avatar string
	At                     time.Time
	Reward, Balance        int64
	Streak                 int
}

func TodayCount(ctx context.Context, pool *pgxpool.Pool, today time.Time) (int64, error) {
	var count int64
	err := pool.QueryRow(ctx, `SELECT count(*) FROM daily_checkins WHERE checkin_day = $1`, today).Scan(&count)
	return count, err
}

func ActivityLeaderboard(ctx context.Context, pool *pgxpool.Pool, today time.Time, order string, offset int64) ([]ActivityRank, error) {
	firstDay := today
	sort := "c.reward DESC, c.checked_in_at, u.id"
	switch order {
	case "time":
		sort = "c.checked_in_at, u.id"
	case "streak":
		firstDay = today.AddDate(0, 0, -1)
		sort = "c.streak DESC, c.checked_in_at, u.id"
	case "balance":
		firstDay = today.AddDate(0, 0, -1)
		sort = "u.copper_balance DESC, c.streak DESC, c.checked_in_at, u.id"
	}
	rows, err := pool.Query(ctx, `SELECT u.username, u.display_name, COALESCE(u.avatar_key, ''),
		c.checked_in_at, c.reward, u.copper_balance, c.streak
		FROM (SELECT DISTINCT ON (user_id) user_id, checked_in_at, reward, streak
			FROM daily_checkins WHERE checkin_day BETWEEN $1 AND $2 ORDER BY user_id, checkin_day DESC) c
		JOIN users u ON u.id = c.user_id
		WHERE NOT u.is_bot AND `+credentialCondition+` AND (u.suspended_until IS NULL OR u.suspended_until <= now())
		ORDER BY `+sort+` LIMIT $3 OFFSET $4`, firstDay, today, RankPageSize+1, offset)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[ActivityRank])
}
