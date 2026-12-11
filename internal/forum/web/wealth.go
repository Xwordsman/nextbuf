package web

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"nextbuf/internal/forum/topics"
)

const (
	wealthPath     = "/wealth"
	wealthPageSize = 25
	wealthEligible = `copper_balance > 0 AND NOT is_bot AND account_closed_at IS NULL
		AND (suspended_until > now()) IS NOT TRUE`
)

type wealthMember struct {
	ID                     int64
	Username, Name, Avatar string
	Balance                int64
	Rank                   int64
}

type wealthView struct {
	Podium, Members []wealthMember
	Rank, Balance   int64
	Rewards         []wealthReward
}

type wealthReward struct {
	Label       string
	Amount, Max int64
}

func (s store) wealthMembers(ctx context.Context, offset int64) ([]wealthMember, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, username, display_name, COALESCE(avatar_key, ''), copper_balance
		FROM users
		WHERE `+wealthEligible+`
		ORDER BY copper_balance DESC, id
		LIMIT $1 OFFSET $2`, wealthPageSize+1, offset)
	if err != nil {
		return nil, err
	}
	members, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (wealthMember, error) {
		var member wealthMember
		err := row.Scan(&member.ID, &member.Username, &member.Name, &member.Avatar, &member.Balance)
		return member, err
	})
	for i := range members {
		members[i].Rank = offset + int64(i) + 1
	}
	return members, err
}

func (s store) wealthPosition(ctx context.Context, actor sessionUser, members []wealthMember) (rank, balance int64, err error) {
	for _, member := range members {
		if member.ID == actor.ID {
			return member.Rank, member.Balance, nil
		}
	}
	err = s.pool.QueryRow(ctx, `SELECT member.copper_balance, 1 + (
		SELECT count(*) FROM users WHERE `+wealthEligible+`
		AND (copper_balance > member.copper_balance OR (copper_balance = member.copper_balance AND id < member.id))
	) FROM (SELECT id, copper_balance FROM users WHERE id = $1 AND `+wealthEligible+`) member`, actor.ID).Scan(&balance, &rank)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, actor.PointBalance, nil
	}
	return rank, balance, err
}

func wealthRewards(site siteSettings) []wealthReward {
	settings := site.Points
	var rewards []wealthReward
	if site.Open && site.CheckIn.Enabled && site.CheckIn.RewardCeiling() > 0 {
		rewards = append(rewards, wealthReward{"每日签到基础奖励", site.CheckIn.Reward, site.CheckIn.RewardCeiling()})
	}
	if site.Open && site.RegistrationOpen && settings.Initial > 0 {
		rewards = append(rewards, wealthReward{Label: "注册赠送", Amount: settings.Initial})
	}
	if settings.DailyTotal > 0 && settings.Topic.Mode == "reward" && settings.Topic.Amount > 0 && settings.Topic.Daily > 0 {
		rewards = append(rewards, wealthReward{Label: "发布有效主题", Amount: min(settings.Topic.Amount, settings.DailyTotal)})
	}
	if settings.DailyTotal > 0 && settings.TopicLimit > 0 && settings.Reply.Mode == "reward" && settings.Reply.Amount > 0 && settings.Reply.Daily > 0 {
		rewards = append(rewards, wealthReward{Label: "发表有效回复", Amount: min(settings.Reply.Amount, settings.DailyTotal, settings.TopicLimit)})
	}
	if settings.InteractionRewards() && settings.LikeAward > 0 {
		rewards = append(rewards, wealthReward{Label: "收到首次点赞", Amount: min(settings.LikeAward, settings.DailyTotal, settings.TopicLimit, settings.PairLimit)})
	}
	return rewards
}

func wealthNumber(value int64) string {
	digits := strconv.FormatInt(value, 10)
	var grouped strings.Builder
	if value < 0 {
		grouped.WriteByte('-')
		digits = digits[1:]
	}
	if len(digits) <= 3 {
		grouped.WriteString(digits)
		return grouped.String()
	}
	for i, digit := range digits {
		if i > 0 && (len(digits)-i)%3 == 0 {
			grouped.WriteByte(',')
		}
		grouped.WriteRune(digit)
	}
	return grouped.String()
}

func (app *web) wealthLeaderboard(w http.ResponseWriter, r *http.Request) {
	page := int64(1)
	if raw := r.URL.Query().Get("page"); raw != "" {
		page = parseAdminNodeID(raw)
		if page == 0 || page > 1000000 {
			app.problem(w, r, http.StatusNotFound)
			return
		}
	}
	ctx := r.Context()
	site := currentSite(r)
	data := view{Kind: "wealth", Title: "财富榜"}
	var members []wealthMember
	var err error
	if site.Points.Enabled {
		members, err = app.store.wealthMembers(ctx, (page-1)*wealthPageSize)
		if err != nil {
			app.databaseError(w, r, err)
			return
		}
	}
	if page > 1 && len(members) == 0 {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	if page == 2 {
		data.Links.Previous = wealthPath
	} else if page > 2 {
		data.Links.Previous = wealthPath + "?page=" + strconv.FormatInt(page-1, 10)
	}
	if len(members) > wealthPageSize {
		data.Links.Next = wealthPath + "?page=" + strconv.FormatInt(page+1, 10)
		members = members[:wealthPageSize]
	}
	data.User, err = app.store.session(ctx, r)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	if site.Points.Enabled {
		if data.User.ID > 0 {
			data.Wealth.Rank, data.Wealth.Balance, err = app.store.wealthPosition(ctx, data.User, members)
			if err != nil {
				app.databaseError(w, r, err)
				return
			}
		}
		data.Wealth.Rewards = wealthRewards(site)
		if page == 1 {
			podiumSize := min(3, len(members))
			data.Wealth.Podium, members = members[:podiumSize], members[podiumSize:]
		}
		data.Wealth.Members = members
	}
	data.Nodes, err = topics.Nodes(ctx, app.store.pool)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	app.render(w, r, http.StatusOK, data)
}
