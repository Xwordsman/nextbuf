package trust

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Progress struct {
	Level, Target       int
	Name, TargetName    string
	Locked, InGrace     bool
	CumulativePromotion bool
	WindowDays          int
	Met, Unmet, Percent int
	Status              []AccountStatus
	Metrics             []Metric
}

type AccountStatus struct {
	Title, Detail string
	Met           bool
}

type Metric struct {
	Name, Detail                        string
	Current, Target, Remaining, Percent int
}

// Preview reads a consistent snapshot without triggering or rescheduling a review.
func Preview(ctx context.Context, pool *pgxpool.Pool, id int64) (Progress, error) {
	var p Progress
	options := pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}
	err := pgx.BeginTxFunc(ctx, pool, options, func(tx pgx.Tx) error {
		var user trustCandidate
		var current, next *Rules
		var silenced bool
		err := tx.QueryRow(ctx, `SELECT u.trust_level, u.trust_locked, u.registered_at, u.trust_promoted_at,
			COALESCE(u.silenced_until > now(), false), c.settings, n.settings
			FROM users u LEFT JOIN trust_settings c ON c.level = u.trust_level
			LEFT JOIN trust_settings n ON n.level = u.trust_level + 1 WHERE u.id = $1`, id).
			Scan(&user.level, &p.Locked, &user.registered, &user.promoted, &silenced, &current, &next)
		if err != nil {
			return err
		}
		p.Level, p.Target = user.level, min(user.level+1, 4)
		rules := ForLevel(p.Level, current)
		p.Name = rules.Name
		if silenced {
			p.Status = append(p.Status, AccountStatus{"已被禁言或封禁", "当前", false})
		} else if p.Level == 4 {
			p.Status = append(p.Status, AccountStatus{"账号状态", "当前 · " + p.Name + "特权", true})
		} else {
			p.Status = append(p.Status, AccountStatus{"未被禁言或封禁", "当前", true})
		}
		if p.Level == 4 {
			return nil
		}
		target := ForLevel(p.Target, next)
		p.TargetName = target.Name
		now := time.Now().UTC()
		if p.Level < 3 {
			rules = target
		}
		p.CumulativePromotion = rules.CumulativePromotion
		if p.Level == 3 && (p.Locked || p.CumulativePromotion) {
			return nil
		}
		if p.Level < 2 || p.CumulativePromotion {
			stats, err := lifetimeTrustStats(ctx, tx, id, rules, p.Target)
			if err != nil {
				return err
			}
			p.basicMetrics(stats, rules, user.registered, now)
			return nil
		}
		p.InGrace = user.inGrace(now, rules)
		since := now.AddDate(0, 0, -rules.WindowDays)
		topics, posts, err := windowCounts(ctx, tx, since)
		if err != nil {
			return err
		}
		stats, err := windowTrustStats(ctx, tx, id, since)
		if err != nil {
			return err
		}
		p.regularMetrics(stats, rules, regularMinimums(rules, topics, posts, p.Level == 3))
		return nil
	})
	if err != nil {
		return Progress{}, err
	}
	p.summarize()
	return p, nil
}

func (p *Progress) basicMetrics(s trustStats, r Rules, registered *time.Time, now time.Time) {
	if p.Target == 3 {
		p.penaltyStatus(s)
	} else if registered != nil && now.Before(registered.Add(time.Duration(r.Minutes)*time.Minute)) {
		p.Status = append(p.Status, AccountStatus{fmt.Sprintf("注册未满 %d 分钟", r.Minutes), "当前", false})
	}
	if r.Minutes > 0 {
		// Display whole minutes, but count partial minutes in the progress bar.
		p.Metrics = append(p.Metrics, Metric{Name: "阅读时长 (分钟)", Current: s.seconds / 60, Target: r.Minutes,
			Remaining: max(0, r.Minutes-s.seconds/60), Percent: min(100, s.seconds*100/(r.Minutes*60))})
	}
	p.metric("进入话题", s.topics, r.Topics)
	p.metric("阅读帖子", s.posts, r.Posts)
	p.metric("访问天数", s.days, r.Days)
	p.metric("送出的赞", s.likesGiven, r.LikesGiven)
	if received := p.metric("收到的赞", s.likesGot, r.LikesGot); received != nil && r.CumulativePromotion {
		received.Detail = fmt.Sprintf("获赞人数 %d", s.likeUsers)
	}
	if r.CumulativePromotion {
		p.metric("回复条数", s.replies, r.Replies)
	} else {
		p.metric("回复话题", s.replies, r.Replies)
	}
}

func (p *Progress) penaltyStatus(s trustStats) {
	if s.penalized {
		p.Status = append(p.Status, AccountStatus{"有禁言或封禁记录", "近 6 个月内", false})
	} else {
		p.Status = append(p.Status, AccountStatus{"未被禁言或封禁", "近 6 个月内", true})
	}
}

func (p *Progress) regularMetrics(s trustStats, r Rules, minimum trustStats) {
	p.WindowDays = r.WindowDays
	p.penaltyStatus(s)
	p.Status = append(p.Status, AccountStatus{
		Title:  fmt.Sprintf("已确认举报 · %d 个帖子，%d 人", s.flagged, s.reporters),
		Detail: fmt.Sprintf("近 %d 天内，分别不超过 %d", r.WindowDays, r.MaxFlags),
		Met:    s.flagged <= r.MaxFlags && s.reporters <= r.MaxFlags,
	})
	p.metric("累计进入话题", s.topics, r.Topics)
	p.metric("累计阅读帖子", s.posts, r.Posts)
	p.metric("进入话题", s.windowTopics, minimum.windowTopics)
	p.metric("阅读帖子", s.windowPosts, minimum.windowPosts)
	p.metric("访问天数", s.days, minimum.days)
	p.metric("回复话题", s.replies, minimum.replies)
	p.metric("送出的赞", s.likesGiven, minimum.likesGiven)
	p.metric("收到的赞", s.likesGot, minimum.likesGot)
	p.metric("获赞人数", s.likeUsers, minimum.likeUsers)
	p.metric("获赞天数", s.likeDays, minimum.likeDays)
}

func (p *Progress) metric(name string, current, target int) *Metric {
	if target <= 0 {
		return nil
	}
	p.Metrics = append(p.Metrics, Metric{Name: name, Current: current, Target: target,
		Remaining: max(0, target-current), Percent: min(100, current*100/target)})
	return &p.Metrics[len(p.Metrics)-1]
}

func (p *Progress) summarize() {
	sum := 0
	for _, status := range p.Status {
		if status.Met {
			p.Met++
			sum += 100
		}
	}
	for _, metric := range p.Metrics {
		if metric.Remaining == 0 {
			p.Met++
		}
		sum += metric.Percent
	}
	count := len(p.Status) + len(p.Metrics)
	p.Unmet = count - p.Met
	p.Percent = (sum + count/2) / count
	if p.Unmet > 0 {
		p.Percent = min(p.Percent, 99)
	}
	if p.Level == 4 {
		p.Percent = 100
	}
}
