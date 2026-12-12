package web

import (
	"context"
	"crypto/rand"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nextbuf/internal/forum/pagination"
	"nextbuf/internal/forum/points"
	"nextbuf/internal/forum/topics"
	"nextbuf/internal/plugins/postenhance"
)

const adminPostEnhancePath = adminPluginsPath + "/" + postenhance.ID
const lotteryPurchaseFragment = "text/html; fragment=lottery-purchase"

type postEnhanceInput struct {
	Kind, Options, Prizes, PacketEntry   string
	PollHours, PollChoices, PollResults  string
	PacketCount                          int
	BountyAmount, PacketAmount           int64
	PacketRandom                         bool
	LotteryDraw                          string
	LotteryMinTrust                      int
	LotteryMinPeople, LotteryMaxPeople   string
	LotteryMinTickets, LotteryMaxTickets string
	LotteryPrizes                        []lotteryPrizeInput
}

type lotteryPrizeInput struct{ Name, Reward, Quota, Codes string }

func (i postEnhanceInput) PrizeRows() []lotteryPrizeInput {
	if len(i.LotteryPrizes) > 0 {
		return i.LotteryPrizes
	}
	var rows []lotteryPrizeInput
	for _, line := range trimmedLines(i.Prizes) {
		parts := strings.SplitN(line, "|", 3)
		row := lotteryPrizeInput{Name: strings.TrimSpace(parts[0]), Reward: strings.TrimSpace(parts[0])}
		if len(parts) > 1 {
			row.Quota = strings.TrimSpace(parts[1])
		}
		if len(parts) == 3 {
			row.Codes = strings.ReplaceAll(parts[2], ",", "\n")
		}
		rows = append(rows, row)
	}
	return rows
}

func (i postEnhanceInput) LotteryLevels() [5]int      { return [5]int{0, 1, 2, 3, 4} }
func (i postEnhanceInput) LotteryLevel() int          { return min(4, max(0, i.LotteryMinTrust)) }
func (postEnhanceInput) LotteryPrizeLimit() int       { return postenhance.MaxLotteryPrizes }
func (postEnhanceInput) LotteryTicketLimit() int      { return postenhance.MaxLotteryTickets }
func (postEnhanceInput) LotteryParticipantLimit() int { return postenhance.MaxLotteryParticipants }
func (postEnhanceInput) LotteryDayLimit() int         { return postenhance.MaxLotteryDays }
func (postEnhanceInput) PacketDrawHours() int         { return postenhance.PacketDrawHours }

type postEnhanceView struct {
	postenhance.Detail
	Settings              postenhance.Settings
	Wins                  []postenhance.Win
	Action, Error, Notice string
	Success               string
	LotteryPurchaseKey    string
	CanAct, PaidJoinOpen  bool
	CanDraw               bool
	EditingPoll           bool
}

func (app *web) openLotteryNotification(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	id := parseAdminNodeID(r.PathValue("id"))
	err := app.store.pool.QueryRow(r.Context(), `UPDATE post_enhancement_members SET read_at=COALESCE(read_at,now())
		WHERE id=$1 AND user_id=$2 AND prize IS NOT NULL RETURNING id`, id, actor.ID).Scan(&id)
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	seeOther(w, r, postenhance.WinsPath)
}

func readPostEnhanceInput(form url.Values, siteTime timeSettings) (postEnhanceInput, postenhance.Config, error) {
	input := postEnhanceInput{Kind: form.Get("enhance_kind"), Options: form.Get("poll_options")}
	valid := true
	number := func(key string) int64 {
		value, err := strconv.ParseInt(form.Get(key), 10, 32)
		valid = valid && err == nil
		return value
	}
	config := postenhance.Config{Kind: input.Kind}
	switch input.Kind {
	case postenhance.Poll:
		config.Choices, config.Results = 1, "public"
		input.PollHours, input.PollChoices, input.PollResults = form.Get("poll_hours"), form.Get("poll_choices"), form.Get("poll_results")
		if form.Has("poll_hours") {
			config.Hours = int(number("poll_hours"))
		}
		if form.Has("poll_choices") {
			config.Choices = int(number("poll_choices"))
		}
		if form.Has("poll_results") {
			config.Results = input.PollResults
		}
		config.Options = trimmedLines(input.Options)
	case postenhance.Bounty:
		input.BountyAmount = number("bounty_amount")
		config.Amount = input.BountyAmount
	case postenhance.Lottery:
		return readLotteryInput(form, siteTime, input)
	case postenhance.Redpacket:
		input.PacketAmount, input.PacketCount = number("packet_amount"), int(number("packet_count"))
		input.PacketEntry = form.Get("packet_entry")
		if input.PacketEntry == "" {
			input.PacketEntry = postenhance.PacketOnReply
		}
		split := form.Get("packet_split")
		input.PacketRandom = split != "equal"
		valid = valid && (split == "" || split == "random" || split == "equal")
		config.Amount, config.Count, config.Entry, config.Random = input.PacketAmount, input.PacketCount, input.PacketEntry, input.PacketRandom
	}
	if !valid {
		return input, config, postenhance.ErrInvalid
	}
	return input, config, nil
}

func readLotteryInput(form url.Values, siteTime timeSettings, input postEnhanceInput) (postEnhanceInput, postenhance.Config, error) {
	input.LotteryDraw = form.Get("lottery_draw_at")
	input.LotteryMinPeople, input.LotteryMaxPeople = form.Get("lottery_min_people"), form.Get("lottery_max_people")
	input.LotteryMinTickets, input.LotteryMaxTickets = form.Get("lottery_min_tickets"), form.Get("lottery_max_tickets")
	valid := true
	number := func(raw string) int {
		value, err := strconv.Atoi(raw)
		valid = valid && err == nil
		return value
	}
	input.LotteryMinTrust = number(form.Get("lottery_min_trust"))
	config := postenhance.Config{Kind: postenhance.Lottery, MinTrust: input.LotteryMinTrust,
		MinPeople: number(input.LotteryMinPeople), MaxPeople: number(input.LotteryMaxPeople),
		MinTickets: number(input.LotteryMinTickets), MaxTickets: number(input.LotteryMaxTickets)}
	names, rewards, quotas, codes := form["lottery_prize_name"], form["lottery_prize_reward"], form["lottery_prize_quota"], form["lottery_prize_codes"]
	if len(names) > postenhance.MaxLotteryPrizes || len(names) != len(rewards) || len(names) != len(quotas) || len(names) != len(codes) {
		valid = false
	} else {
		for i, name := range names {
			input.LotteryPrizes = append(input.LotteryPrizes, lotteryPrizeInput{name, rewards[i], quotas[i], codes[i]})
			config.Prizes = append(config.Prizes, postenhance.Prize{Name: strings.TrimSpace(name), Reward: strings.TrimSpace(rewards[i]), Quota: number(quotas[i]), Codes: trimmedLines(codes[i])})
		}
	}
	when, err := time.ParseInLocation(topicScheduleLayout, input.LotteryDraw, siteTime.local(time.Now()).Location())
	if err != nil || when.Format(topicScheduleLayout) != input.LotteryDraw {
		return input, config, postenhance.ErrLotteryTime
	}
	config.DrawAt = &when
	if !valid {
		return input, config, postenhance.ErrInvalid
	}
	return input, config, nil
}

func trimmedLines(raw string) []string {
	var lines []string
	for _, line := range strings.Split(raw, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

func (app *web) postEnhanceDetail(r *http.Request, topic topics.Topic, actor sessionUser) (postEnhanceView, error) {
	if !currentSite(r).PostEnhanceEnabled || topic.Hidden || topic.Deleted {
		return postEnhanceView{}, nil
	}
	detail, err := postenhance.Read(r.Context(), app.store.pool, topic.ID, actor.ID)
	if err != nil || detail.Config.Kind == "" || detail.Blocked {
		return postEnhanceView{}, err
	}
	canAct := actor.ID != 0 && !actor.Silenced && !topic.Locked
	detail.CanAdopt = canAct && actor.ID == detail.OwnerID && detail.Config.Kind == postenhance.Bounty && detail.Open()
	view := postEnhanceView{Detail: detail, Action: topicActionPath(topic.ID) + "/enhancement", CanAct: canAct,
		PaidJoinOpen: currentSite(r).Points.Enabled || detail.Config.Amount == 0}
	view.CanDraw = detail.Config.Kind == postenhance.Lottery && detail.Config.LegacyManualDraw && detail.Status == "open" && actor.ID != 0 && !actor.Silenced && (actor.ID == detail.OwnerID || actor.IsAdmin)
	view.EditingPoll = detail.Config.Kind == postenhance.Poll && canAct && detail.Open() && detail.Participated && r.URL.Query().Get("poll") == "edit"
	if canAct && detail.Open() && detail.Config.PaidLottery() {
		view.LotteryPurchaseKey = rand.Text()
	}
	return view, nil
}

func (app *web) lotteryParticipants(w http.ResponseWriter, r *http.Request) {
	site := currentSite(r)
	if !site.PostEnhanceEnabled {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), requestTimeout(r))
	defer cancel()
	r = r.WithContext(ctx)
	actor, err := app.store.session(ctx, r)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	topicID, ok := app.routeTopic(w, r, actor)
	if !ok {
		return
	}
	roster, err := postenhance.ReadLotteryRoster(ctx, app.store.pool, topicID, actor.ID)
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	w.Header().Set("X-Robots-Tag", "noindex")
	renderPage(w, r, http.StatusOK, "lottery-participant-list", struct {
		postenhance.LotteryRoster
		Links           linkSettings
		UserCardEnabled bool
	}{roster, site.Links, site.UserCardEnabled})
}

func (app *web) postEnhanceAction(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	if !parseForm(w, r) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	topicID, ok := app.routeTopic(w, r, actor)
	if !ok {
		return
	}
	ctx := r.Context()
	action := r.PostForm.Get("action")
	inlinePurchase := action == "buy" && r.Header.Get("Accept") == lotteryPurchaseFragment
	path := currentSite(r).Links.TopicPath(topicID)
	var succeeded bool
	tickets := 1
	var replyPosition int
	err := app.store.writeContent(ctx, nil, func(tx pgx.Tx) error {
		if action == "buy" {
			var err error
			tickets, err = strconv.Atoi(r.PostForm.Get("tickets"))
			purchase := postenhance.Purchase{Key: r.PostForm.Get("purchase_key"), Tickets: tickets, Reply: r.PostForm.Get("lottery_reply")}
			if err != nil || inlinePurchase && purchase.Key == "" {
				return postenhance.ErrInvalid
			}
			succeeded, replyPosition, err = buyLotteryTx(ctx, tx, topicID, actor.ID, purchase, "", 0)
			return err
		}
		_, pointsEnabled, err := postenhance.LoadForWrite(ctx, tx)
		if err != nil {
			return err
		}
		topic, err := lockTopic(ctx, tx, topicID)
		if err != nil {
			return err
		}
		if topic.hidden {
			return pgx.ErrNoRows
		}
		a, err := postenhance.Lock(ctx, tx, topicID)
		if err != nil {
			return err
		}
		var replyID, recipientID int64
		var position int
		if action == "adopt" {
			position = int(parseAdminNodeID(r.PostForm.Get("position")))
			err := tx.QueryRow(ctx, `SELECT p.id,p.author_id FROM posts p JOIN users u ON u.id=p.author_id
				WHERE p.topic_id=$1 AND p.position=$2 AND p.position>1 AND NOT p.is_hidden AND p.deleted_at IS NULL
				AND p.destroyed_at IS NULL AND NOT u.is_bot`, topicID, position).Scan(&replyID, &recipientID)
			if errors.Is(err, pgx.ErrNoRows) {
				return postenhance.ErrReply
			}
			if err != nil {
				return err
			}
			if err := points.LockUsers(ctx, tx, actor.ID, recipientID); err != nil {
				return err
			}
			restricted, err := restrictedPostAuthor(ctx, tx, recipientID)
			if err != nil {
				return err
			}
			if restricted {
				return postenhance.ErrReply
			}
		}
		policy, err := lockTrustPolicy(ctx, tx, actor.ID)
		if err != nil {
			return err
		}
		if policy.suspended || policy.silenced || topic.locked && action != "draw" {
			return errTrustPermission
		}
		var denied bool
		if err := tx.QueryRow(ctx, `SELECT (SELECT is_bot FROM users WHERE id=$1) OR EXISTS (
			SELECT 1 FROM user_blocks WHERE (user_id,blocked_id) IN (($1,$2),($2,$1),($1,$3),($3,$1)))`, actor.ID, a.OwnerID, recipientID).Scan(&denied); err != nil {
			return err
		}
		if denied {
			return errTrustPermission
		}
		var changed bool
		var event string
		switch action {
		case "vote", "change-vote":
			raw := r.PostForm["choice"]
			if len(raw) > 50 {
				return postenhance.ErrInvalid
			}
			choices := make([]int32, 0, len(raw))
			for _, value := range raw {
				choice, err := strconv.ParseInt(value, 10, 32)
				if err != nil {
					return postenhance.ErrInvalid
				}
				choices = append(choices, int32(choice))
			}
			if action == "change-vote" {
				changed, err = postenhance.ChangeVote(ctx, tx, a, actor.ID, choices)
				event = "poll_vote_changed"
			} else {
				changed, err = postenhance.Vote(ctx, tx, a, actor.ID, choices)
				event = "poll_voted"
			}
		case "withdraw-vote":
			changed, err = postenhance.WithdrawVote(ctx, tx, a, actor.ID)
			event = "poll_vote_withdrawn"
		case "adopt":
			if actor.ID != a.OwnerID {
				return errTrustPermission
			}
			changed, err = postenhance.Adopt(ctx, tx, a, recipientID, replyID, position)
			event = "bounty_awarded"
		case "join":
			if a.Config.PaidLottery() {
				return postenhance.ErrInvalid
			}
			if a.Config.Kind == postenhance.Lottery && a.Config.LegacyReply != "" {
				result, err := publishReplyTx(ctx, tx, topicID, actor.ID, replyForm{legacyLottery: true}, 0)
				succeeded = err == nil && result.lotteryJoined
				return err
			}
			if a.Config.Kind == postenhance.Lottery && a.Config.Entry == "reply" {
				err := tx.QueryRow(ctx, `SELECT id FROM posts WHERE topic_id=$1 AND author_id=$2 AND position>1 AND NOT is_hidden
					AND deleted_at IS NULL AND destroyed_at IS NULL ORDER BY position LIMIT 1`, topicID, actor.ID).Scan(&replyID)
				if errors.Is(err, pgx.ErrNoRows) {
					return postenhance.ErrReply
				}
				if err != nil {
					return err
				}
			}
			changed, err = postenhance.Join(ctx, tx, a, actor.ID, replyID, policy.level, pointsEnabled, postenhance.Purchase{Tickets: 1}, nil)
			if err != nil {
				return err
			}
			event = "lottery_joined"
		case "draw":
			if actor.ID != a.OwnerID && !policy.isAdmin {
				return errTrustPermission
			}
			event, err = postenhance.Draw(ctx, tx, a, true)
			changed = event != ""
		case "claim":
			changed, err = postenhance.Claim(ctx, tx, a, actor.ID, 0)
			event = "redpacket_claimed"
		default:
			return postenhance.ErrInvalid
		}
		if err != nil || !changed {
			return err
		}
		succeeded = true
		return recordForumEvent(ctx, tx, event, topic.nodeID, topicID, replyID, actor.ID)
	})
	if errors.Is(err, postenhance.ErrDenied) {
		err = errTrustPermission
	}
	if errors.Is(err, postenhance.ErrDisabled) {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	if errors.Is(err, errContentQueued) {
		if action == "buy" {
			if inlinePurchase {
				app.renderLotteryPurchase(w, r, topicID, "已提交审核，审核通过后才会扣款并参加抽奖。")
			} else {
				seeOther(w, r, path+"#post-enhancement")
			}
			return
		}
		app.contentQueued(w, r, actor)
		return
	}
	if err != nil {
		var rate *trustRateError
		if errors.As(err, &rate) {
			if inlinePurchase {
				http.Error(w, rate.Error(), http.StatusTooManyRequests)
				return
			}
			app.render(w, r, http.StatusTooManyRequests, view{Kind: "enhancement-error", Title: "帖子活动", User: actor, NoIndex: true,
				Topic: topics.Topic{ID: topicID}, Enhancement: postEnhanceView{Error: rate.Error()}})
			return
		}
		var length *postBodyLengthError
		if errors.Is(err, postenhance.ErrLotteryChanged) || errors.As(err, &length) || errors.Is(err, postenhance.ErrInvalid) || errors.Is(err, postenhance.ErrClosed) || errors.Is(err, postenhance.ErrReply) || errors.Is(err, postenhance.ErrFull) || errors.Is(err, postenhance.ErrLotteryLevel) || errors.Is(err, postenhance.ErrLotteryTickets) || errors.Is(err, points.ErrInsufficient) || errors.Is(err, errSensitiveContent) || errors.Is(err, errInvalidFilteredContent) || errors.Is(err, errReviewRejected) {
			if inlinePurchase {
				http.Error(w, err.Error(), http.StatusConflict)
			} else {
				app.render(w, r, http.StatusConflict, view{Kind: "enhancement-error", Title: "帖子活动", User: actor, NoIndex: true,
					Topic: topics.Topic{ID: topicID}, Enhancement: postEnhanceView{Error: err.Error()}})
			}
		} else {
			app.contentError(w, r, err)
		}
		return
	}
	if inlinePurchase {
		message := "这笔购票已处理，持票数已更新。"
		if succeeded {
			message = lotteryPurchaseMessage(tickets)
		}
		if replyPosition > 1 {
			w.Header().Set("X-Lottery-Reply", strconv.Itoa(replyPosition))
		}
		app.renderLotteryPurchase(w, r, topicID, message)
		return
	}
	if succeeded {
		setPostEnhanceSuccess(w, r, path, actor.ID, action, tickets)
	}
	if action != "buy" {
		path += "#post-enhancement"
	}
	seeOther(w, r, path)
}

func buyLotteryTx(ctx context.Context, tx pgx.Tx, topicID, actorID int64, purchase postenhance.Purchase, reviewedBody string, reviewID int64) (bool, int, error) {
	settings, pointsEnabled, err := postenhance.LoadForWrite(ctx, tx)
	if err != nil {
		return false, 0, err
	}
	topic, err := lockTopic(ctx, tx, topicID)
	if err != nil {
		return false, 0, err
	}
	if topic.hidden || topic.locked {
		return false, 0, errTrustPermission
	}
	a, err := postenhance.Lock(ctx, tx, topicID)
	if err != nil {
		return false, 0, err
	}
	if !a.Config.PaidLottery() {
		return false, 0, postenhance.ErrInvalid
	}
	if settings.LotteryReplyRewards {
		if err := points.LockUsers(ctx, tx, actorID, topic.authorID); err != nil {
			return false, 0, err
		}
	}
	policy, err := lockTrustPolicy(ctx, tx, actorID)
	if err != nil {
		return false, 0, err
	}
	var denied, pending bool
	err = tx.QueryRow(ctx, `SELECT (SELECT is_bot FROM users WHERE id=$1) OR EXISTS (
		SELECT 1 FROM user_blocks WHERE (user_id,blocked_id) IN (($1,$2),($2,$1))),
		EXISTS (SELECT 1 FROM content_reviews WHERE author_id=$1 AND topic_id=$3 AND resolved_at IS NULL AND payload ? 'Purchase')`,
		actorID, a.OwnerID, topicID).Scan(&denied, &pending)
	if err != nil {
		return false, 0, err
	}
	if denied || policy.suspended || policy.silenced {
		return false, 0, errTrustPermission
	}
	if pending && reviewID == 0 {
		return false, 0, errContentQueued
	}
	var replyID int64
	if a.Config.Entry == "reply" {
		err = tx.QueryRow(ctx, `SELECT id FROM posts WHERE topic_id=$1 AND author_id=$2 AND position>1 AND NOT is_hidden
			AND deleted_at IS NULL AND destroyed_at IS NULL ORDER BY position LIMIT 1`, topicID, actorID).Scan(&replyID)
		if errors.Is(err, pgx.ErrNoRows) {
			return false, 0, postenhance.ErrReply
		}
		if err != nil {
			return false, 0, err
		}
	}
	var position int
	submission := "lottery-buy-" + strconv.FormatInt(topicID, 10) + "-" + purchase.Key
	changed, err := postenhance.Join(ctx, tx, a, actorID, replyID, policy.level, pointsEnabled, purchase, func() (int64, error) {
		if reviewID == 0 {
			if !settings.LotteryReply && purchase.Reply == "" {
				return replyID, nil
			}
			if !settings.LotteryReply || purchase.Key == "" || purchase.Reply != settings.LotteryReplyText {
				return 0, postenhance.ErrLotteryChanged
			}
			reviewedBody = settings.LotteryReplyText
		}
		form := replyForm{Body: reviewedBody, purchase: &purchase, lotterySettings: settings, Submission: submission}
		result, err := publishReplyTx(ctx, tx, topicID, actorID, form, reviewID)
		replyID, position = result.postID, result.position
		return replyID, err
	})
	if !changed && err == nil && purchase.Reply != "" {
		// Recover the original floor if the buyer missed the first response.
		err = tx.QueryRow(ctx, `SELECT COALESCE(max(position),0) FROM posts WHERE topic_id=$1 AND author_id=$2
			AND lottery_reply AND submission_key=$3 AND NOT is_hidden AND deleted_at IS NULL AND destroyed_at IS NULL`,
			topicID, actorID, submission).Scan(&position)
	}
	if err != nil || !changed {
		return false, position, err
	}
	return true, position, recordForumEvent(ctx, tx, "lottery_joined", topic.nodeID, topicID, replyID, actorID)
}

func (app *web) renderLotteryPurchase(w http.ResponseWriter, r *http.Request, topicID int64, message string) {
	actor, err := app.store.session(r.Context(), r)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	if actor.ID == 0 {
		app.problem(w, r, http.StatusForbidden)
		return
	}
	topic, err := topics.Find(r.Context(), app.store.pool, topicID, actor.topicReader())
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	enhancement, err := app.postEnhanceDetail(r, topic, actor)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	if enhancement.Config.Kind != postenhance.Lottery {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	enhancement.Success = message
	w.Header().Set("X-Thread-Reply-Count", strconv.Itoa(topic.ReplyCount))
	renderPage(w, r, http.StatusOK, "lottery-purchase-result", view{Site: currentSite(r), Topic: topic, User: actor, Enhancement: enhancement})
}

func lotteryPurchaseMessage(tickets int) string {
	return "已购买 " + strconv.Itoa(tickets) + " 张奖券。中奖后会收到站内通知。"
}

func setPostEnhanceSuccess(w http.ResponseWriter, r *http.Request, path string, userID int64, action string, tickets int) {
	setActivitySuccess(w, r, path, userID, action+":"+strconv.Itoa(tickets))
}

func postEnhanceSuccessMessage(payload string) string {
	action, count, _ := strings.Cut(payload, ":")
	switch action {
	case "vote":
		return "投票成功。"
	case "change-vote":
		return "改投成功。"
	case "withdraw-vote":
		return "已撤回投票。"
	case "adopt":
		return "已采纳回复，悬赏奖励已发放。"
	case "join":
		return "已成功参加抽奖。中奖后会收到站内通知。"
	case "draw":
		return "抽奖已开奖。"
	case "buy":
		if tickets, err := strconv.Atoi(count); err == nil && tickets > 0 && tickets <= postenhance.MaxLotteryTickets {
			return lotteryPurchaseMessage(tickets)
		}
	case "claim":
		return "红包领取成功。"
	case "packet-draw":
		return "已参与红包抽取。"
	}
	return ""
}

func (app *web) adminPostEnhance(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	data := view{Kind: "admin-post-enhance", Title: "发帖增强设置", AdminPage: true, User: actor}
	form := &data.Enhancement
	form.Settings = currentSite(r).PostEnhance
	status := http.StatusOK
	if r.Method == http.MethodPost {
		if !parseForm(w, r) {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
		fields := r.PostForm
		number := func(key string) int64 {
			value, err := strconv.ParseInt(fields.Get(key), 10, 32)
			if err != nil {
				return -1
			}
			return value
		}
		form.Settings = postenhance.Settings{Poll: fields.Has("poll"), MaxOptions: int(number("max_options")),
			Bounty: fields.Has("bounty"), BountyMin: number("bounty_min"), BountyMax: number("bounty_max"),
			Lottery: fields.Has("lottery"), LotteryCost: number("lottery_cost"), LotteryTicketPrice: number("lottery_ticket_price"),
			LotteryReply: fields.Has("lottery_reply"), LotteryReplyText: strings.TrimSpace(fields.Get("lottery_reply_text")),
			LotteryReplyBump: fields.Has("lottery_reply_bump"), LotteryReplyRewards: fields.Has("lottery_reply_rewards"),
			LotteryReplyTrust: fields.Has("lottery_reply_trust"), LotteryReplyNotify: fields.Has("lottery_reply_notify"),
			Redpacket: fields.Has("redpacket"), PacketMin: number("packet_min"), PacketMax: number("packet_max"), PacketCountMax: int(number("packet_count_max"))}
		var err error
		if minimum := currentSite(r).Posting.ReplyMinLength; form.Settings.LotteryReply && nonWhitespaceLength(form.Settings.LotteryReplyText) < minimum {
			err = &postBodyLengthError{min: minimum}
		} else {
			err = postenhance.Save(r.Context(), app.store.pool, form.Settings)
		}
		if err == nil {
			seeOther(w, r, adminPostEnhancePath+"?saved=1")
			return
		}
		var length *postBodyLengthError
		if !errors.Is(err, postenhance.ErrInvalid) && !errors.As(err, &length) {
			app.databaseError(w, r, err)
			return
		}
		status, form.Error = http.StatusUnprocessableEntity, err.Error()
	}
	if status == http.StatusOK && r.URL.Query().Get("saved") == "1" {
		form.Notice = "发帖增强设置已保存。"
	}
	app.render(w, r, status, data)
}

func (app *web) postEnhanceWins(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	page := int64(1)
	if value := r.PathValue("page"); value != "" {
		page = parseAdminNodeID(value)
	}
	if page < 1 || page > 1<<40 {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	wins, err := postenhance.Wins(r.Context(), app.store.pool, actor.ID, page)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	if len(wins) == 0 && page != 1 {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	data := view{Kind: "enhancement-wins", Title: "我的中奖记录", User: actor, NoIndex: true, Enhancement: postEnhanceView{Wins: wins}}
	if len(wins) > 0 {
		data.FeedPages = pagination.Numbered(page, (wins[0].Total-1)/postenhance.WinPageSize+1, func(target int64) string {
			if target == 1 {
				return postenhance.WinsPath
			}
			return postenhance.WinsPath + "/page/" + strconv.FormatInt(target, 10)
		})
	}
	app.render(w, r, http.StatusOK, data)
}

func RunPostEnhancementDraws(ctx context.Context, pool *pgxpool.Pool) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		ids, err := postenhance.Due(ctx, pool)
		if err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "list pending draws", "error", err)
		}
		for _, id := range ids {
			if err := drawPostEnhancement(ctx, pool, id); err != nil && ctx.Err() == nil {
				slog.WarnContext(ctx, "draw post enhancement", "topic", id, "error", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func drawPostEnhancement(ctx context.Context, pool *pgxpool.Pool, id int64) error {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		topic, err := lockTopicForWrite(ctx, tx, id, true)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		a, err := postenhance.Lock(ctx, tx, id)
		if err != nil {
			return err
		}
		if topic.hidden || topic.deleted || !topic.nodePublic {
			if !(a.Config.TicketLottery() || a.Config.DrawsPacket()) || !a.Expired || a.Status != "open" {
				return nil
			}
			if err := postenhance.LockCancellationUsers(ctx, tx, id, 0, false); err != nil {
				return err
			}
			changed, err := postenhance.Cancel(ctx, tx, a)
			if err != nil || !changed {
				return err
			}
			return recordForumEvent(ctx, tx, "post_enhancement_cancelled", topic.nodeID, id, 0, 0)
		}
		if a.Config.DrawsPacket() {
			winners, err := postenhance.DrawPacket(ctx, tx, a)
			if err != nil {
				return err
			}
			for _, winner := range winners {
				if err := recordForumEvent(ctx, tx, "redpacket_claimed", topic.nodeID, id, winner.PostID, winner.UserID); err != nil {
					return err
				}
			}
			return nil
		}
		event, err := postenhance.Draw(ctx, tx, a, false)
		if err != nil || event == "" {
			return err
		}
		return recordForumEvent(ctx, tx, event, topic.nodeID, id, 0, 0)
	})
}
