package postenhance

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type FeedCard struct {
	Kind, Label, Detail string
	DrawAt              *time.Time
}

type feedActivity struct {
	TopicID             int64
	Kind, Status, Entry string
	Amount              int64
	RemainingCount      int
	Deadline            *time.Time
}

func (a Activity) TitleCard(pointName string) FeedCard {
	return feedActivity{
		Kind: a.Config.Kind, Status: a.Status, Entry: a.Config.Entry, Amount: a.Config.Amount,
		RemainingCount: a.RemainingCount, Deadline: a.Deadline,
	}.feedCard(time.Now(), pointName)
}

func FeedCards(ctx context.Context, db *pgxpool.Pool, topicIDs []int64, pointName string) (map[int64]FeedCard, error) {
	if len(topicIDs) == 0 {
		return nil, nil
	}
	rows, err := db.Query(ctx, `SELECT topic_id, kind, status, COALESCE(config->>'Entry', ''),
		CASE WHEN kind = 'bounty' THEN COALESCE((config->>'Amount')::bigint, 0) ELSE 0 END,
		remaining_count, deadline FROM post_enhancements WHERE topic_id = ANY($1)`, topicIDs)
	if err != nil {
		return nil, err
	}
	activities, err := pgx.CollectRows(rows, pgx.RowToStructByPos[feedActivity])
	if err != nil {
		return nil, err
	}
	cards := make(map[int64]FeedCard, len(activities))
	now := time.Now()
	for _, activity := range activities {
		cards[activity.TopicID] = activity.feedCard(now, pointName)
	}
	return cards, nil
}

func (a feedActivity) feedCard(now time.Time, pointName string) FeedCard {
	card := FeedCard{Kind: a.Kind}
	switch a.Kind {
	case Bounty:
		card.Label = "悬赏"
		card.Detail = fmt.Sprintf("%d %s", a.Amount, pointName)
		if a.Status == "settled" {
			card.Detail += " · 已发放"
		}
	case Poll:
		card.Label = "投票"
		card.Detail = "进行中"
		if a.Status == "settled" || a.Deadline != nil && !a.Deadline.After(now) {
			card.Detail = "已结束"
		}
	case Lottery:
		card.Label = "抽奖"
		card.Detail, card.DrawAt = a.drawDetail(now)
	case Redpacket:
		card.Label = "红包"
		switch {
		case a.Entry == PacketDrawEntry:
			card.Detail, card.DrawAt = a.drawDetail(now)
		case a.Status == "settled":
			card.Detail = "已领完"
		case a.Deadline != nil && !a.Deadline.After(now):
			card.Detail = "已截止"
		default:
			card.Detail = fmt.Sprintf("剩 %d 份", a.RemainingCount)
		}
	}
	if a.Status == "cancelled" {
		card.Detail, card.DrawAt = "已取消", nil
	}
	return card
}

func (a feedActivity) drawDetail(now time.Time) (string, *time.Time) {
	switch a.Status {
	case "settled":
		return "已开奖", nil
	case "failed":
		return "未达开奖条件", nil
	}
	if a.Deadline == nil || !a.Deadline.After(now) {
		return "待开奖", nil
	}
	remaining := a.Deadline.Sub(now)
	switch {
	case remaining >= 24*time.Hour:
		return fmt.Sprintf("%d 天后", remaining/(24*time.Hour)), a.Deadline
	case remaining >= time.Hour:
		return fmt.Sprintf("%d 小时后", remaining/time.Hour), a.Deadline
	case remaining >= time.Minute:
		return fmt.Sprintf("%d 分钟后", remaining/time.Minute), a.Deadline
	default:
		return "即将开奖", a.Deadline
	}
}
