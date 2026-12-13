package trust

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
)

const InheritTimeRule = -1

type Rules struct {
	Name                            string
	TopicCooldown, ReplyCooldown    int
	DailyTopics, DailyReplies       int
	DailyLikes, DailyReports        int
	DailyEdits, EditMinutes         int
	FirstDayTopics, FirstDayReplies int
	Report, EditTopic               bool
	Topics, Posts, Minutes, Days    int
	Replies, LikesGiven, LikesGot   int
	CumulativePromotion             bool
	WindowDays, GraceDays           int
	TopicPercent, TopicCap          int
	PostPercent, PostCap            int
	MaxFlags                        int
}

func DefaultRules() [5]Rules {
	var rules [5]Rules
	dailyLikes := [...]int{50, 50, 75, 100, 150}
	dailyReports := [...]int{20, 20, 30, 40, 60}
	dailyEdits := [...]int{30, 30, 45, 60, 90}
	editMinutes := [...]int{InheritTimeRule, InheritTimeRule, 43200, 43200, 43200}
	for level, name := range [...]string{"见习", "新手", "会员", "核心", "领袖"} {
		rules[level] = Rules{
			Name: name, TopicCooldown: InheritTimeRule, ReplyCooldown: 5, DailyTopics: 20,
			DailyLikes: dailyLikes[level], DailyReports: dailyReports[level],
			DailyEdits: dailyEdits[level], EditMinutes: editMinutes[level],
			Report: level >= 1, EditTopic: level >= 3,
		}
	}
	rules[0].ReplyCooldown, rules[0].FirstDayTopics, rules[0].FirstDayReplies = 30, 3, 10
	rules[1].FirstDayTopics, rules[1].FirstDayReplies = 6, 30
	rules[1].Topics, rules[1].Posts, rules[1].Minutes = 5, 30, 10
	rules[2].Topics, rules[2].Posts, rules[2].Minutes, rules[2].Days = 20, 100, 60, 15
	rules[2].Replies, rules[2].LikesGiven, rules[2].LikesGot = 3, 1, 1
	rules[3].WindowDays, rules[3].GraceDays, rules[3].Days, rules[3].Replies = 100, 100, 50, 10
	rules[3].TopicPercent, rules[3].TopicCap, rules[3].PostPercent, rules[3].PostCap = 25, 250, 25, 2000
	rules[3].Topics, rules[3].Posts, rules[3].MaxFlags = 200, 500, 5
	rules[3].LikesGiven, rules[3].LikesGot = 30, 20
	return rules
}

func ForLevel(level int, override *Rules) Rules {
	if override == nil {
		return DefaultRules()[level]
	}
	rules := *override
	if level == 3 && rules.WindowDays <= 0 {
		rules.WindowDays = max(DefaultRules()[3].WindowDays, rules.Days)
	}
	return rules
}

func LoadRules(ctx context.Context, pool *pgxpool.Pool) ([5]Rules, error) {
	rules := DefaultRules()
	rows, err := pool.Query(ctx, `SELECT level, settings FROM trust_settings`)
	if err != nil {
		return rules, err
	}
	defer rows.Close()
	for rows.Next() {
		var level int
		var override Rules
		if err := rows.Scan(&level, &override); err != nil {
			return rules, err
		}
		rules[level] = ForLevel(level, &override)
	}
	return rules, rows.Err()
}
