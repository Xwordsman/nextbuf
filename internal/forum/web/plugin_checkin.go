package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"nextbuf/internal/plugins/checkin"
	"nextbuf/internal/plugins/shop"
)

const (
	checkInPath      = "/checkin"
	adminCheckInPath = adminPluginsPath + "/checkin"
	checkInCookie    = "nextbuf_checkin_day"
	checkInFragment  = "text/vnd.nextbuf.checkin+html"
)

type checkInForm struct {
	Values checkin.Settings
	Error  string
	Saved  bool
}

type checkInView struct {
	Day, Month, Label, Previous, Current, Next, Notice string
	Cells                                              []checkin.CalendarCell
	Member                                             checkin.Month
	MonthlyRanks                                       []checkin.Rank
	Ranks                                              []checkInRank
	RankOrder, RankPrevious, RankNext                  string
	RankPage                                           int64
	TodayCount, Reward                                 int64
	HasShopCard                                        bool
}

type checkInRank struct {
	checkin.ActivityRank
	Position int64
	Clock    string
}

func (p checkInView) MyURL() string { return checkInURL(p.Month, "", 1) }

func (p checkInView) RankURL(order string) string { return checkInURL(p.Month, order, 1) }

func (p checkInView) IsStreakRank() bool { return p.RankOrder == "streak" || p.RankOrder == "balance" }

func (app *web) adminCheckIn(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	data := view{Kind: "admin-checkin", Title: "每日签到", User: actor, AdminPage: true}
	form := &data.CheckInForm
	form.Values = currentSite(r).CheckIn
	if r.Method != http.MethodPost {
		form.Saved = r.URL.Query().Get("saved") == "1"
		app.render(w, r, http.StatusOK, data)
		return
	}
	if !parseForm(w, r) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	form.Values, form.Error = checkin.ReadSettings(r.PostForm)
	if form.Error != "" {
		app.render(w, r, http.StatusUnprocessableEntity, data)
		return
	}
	if err := checkin.Save(r.Context(), app.store.pool, form.Values); err != nil {
		app.databaseError(w, r, err)
		return
	}
	seeOther(w, r, adminCheckInPath+"?saved=1")
}

func (app *web) checkInPage(w http.ResponseWriter, r *http.Request) {
	site := currentSite(r)
	if !site.Open || !site.CheckIn.Enabled {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	today := checkin.Day(site.Time.local(time.Now()))
	month := today.AddDate(0, 0, 1-today.Day())
	start := month
	query := r.URL.Query()
	rawMonth := query.Get("month")
	if rawMonth != "" {
		parsed, err := time.Parse("2006-01", rawMonth)
		if err != nil || parsed.Year() < 1 || parsed.After(month) {
			app.problem(w, r, http.StatusNotFound)
			return
		}
		start = parsed
	}
	w.Header().Add("Vary", "Accept")
	fragment := r.Header.Get("Accept") == checkInFragment
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	actor, err := app.store.session(ctx, r)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	data := view{Kind: "checkin", Title: "每日签到", Site: site, User: actor}
	page := &data.CheckIn
	page.Month = rawMonth
	notices := map[string]string{"done": "签到成功。", "already": "今天已签到。", "day": "签到日期已变化，请重新提交。", "card": "当前无法使用签到双倍卡，请重新签到。"}
	page.Notice = notices[query.Get("notice")]
	page.RankOrder = query.Get("rank")
	switch page.RankOrder {
	case "", "time", "streak":
	case "reward":
		if !site.Points.Enabled {
			page.RankOrder = "time"
		}
	case "balance":
		if !site.Points.Enabled {
			page.RankOrder = "streak"
		}
	default:
		app.problem(w, r, http.StatusNotFound)
		return
	}
	if page.RankOrder != "" {
		page.RankPage = 1
		if raw := query.Get("page"); raw != "" {
			page.RankPage, err = strconv.ParseInt(raw, 10, 32)
			if err != nil || page.RankPage < 1 {
				app.problem(w, r, http.StatusNotFound)
				return
			}
		}
		offset := (page.RankPage - 1) * checkin.RankPageSize
		var ranks []checkin.ActivityRank
		ranks, err = checkin.ActivityLeaderboard(ctx, app.store.pool, today, page.RankOrder, offset)
		if len(ranks) > checkin.RankPageSize {
			ranks = ranks[:checkin.RankPageSize]
			page.RankNext = checkInURL(page.Month, page.RankOrder, page.RankPage+1)
		}
		for index, rank := range ranks {
			page.Ranks = append(page.Ranks, checkInRank{rank, offset + int64(index) + 1, site.Time.local(rank.At).Format("15:04")})
		}
		if page.RankPage > 1 {
			page.RankPrevious = checkInURL(page.Month, page.RankOrder, page.RankPage-1)
		}
	} else {
		err = app.populateCheckInCalendar(ctx, &data, start, today, !fragment)
	}
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	if fragment {
		w.Header().Set("Content-Type", checkInFragment+"; charset=utf-8")
		renderPage(w, r, http.StatusOK, "checkin-content", data)
		return
	}
	app.render(w, r, http.StatusOK, data)
}

func (app *web) populateCheckInCalendar(ctx context.Context, data *view, start, today time.Time, fullPage bool) error {
	page, site, actor := &data.CheckIn, data.Site, data.User
	month := today.AddDate(0, 0, 1-today.Day())
	page.Day, page.Label, page.Current = today.Format(checkin.DayLayout), start.Format("2006年1月"), checkInPath
	if start.Year() > 1 || start.Month() > time.January {
		page.Previous = checkInURL(start.AddDate(0, -1, 0).Format("2006-01"), "", 1)
	}
	if start.Before(month) {
		page.Next = checkInURL(start.AddDate(0, 1, 0).Format("2006-01"), "", 1)
	}
	var err error
	page.TodayCount, err = checkin.TodayCount(ctx, app.store.pool, today)
	if err != nil {
		return err
	}
	if site.Points.Enabled {
		page.Reward = site.CheckIn.RewardCeiling()
	}
	if actor.ID != 0 {
		page.Member, err = checkin.MemberMonth(ctx, app.store.pool, actor.ID, start, today)
		if err != nil {
			return err
		}
		if !page.Member.Today && !actor.Silenced && site.Points.Enabled && page.Reward+site.CheckIn.Bonus(page.Member.Streak+1) > 0 && shopEnabled(site) {
			page.HasShopCard, err = shop.HasCheckInCard(ctx, app.store.pool, actor.ID)
			if err != nil {
				return err
			}
		}
	}
	page.Cells = checkin.Calendar(start, today, page.Member.Days)
	if fullPage {
		page.MonthlyRanks, err = checkin.Leaderboard(ctx, app.store.pool, start)
	}
	return err
}

func checkInURL(month, rank string, page int64) string {
	query := url.Values{}
	if month != "" {
		query.Set("month", month)
	}
	if rank != "" {
		query.Set("rank", rank)
	}
	if page > 1 {
		query.Set("page", strconv.FormatInt(page, 10))
	}
	if len(query) == 0 {
		return checkInPath
	}
	return checkInPath + "?" + query.Encode()
}

func checkInNoticeURL(r *http.Request, notice string) string {
	query := url.Values{"notice": {notice}}
	if month := r.URL.Query().Get("month"); month != "" {
		if parsed, err := time.Parse("2006-01", month); err == nil {
			query.Set("month", parsed.Format("2006-01"))
		}
	}
	return checkInPath + "?" + query.Encode()
}

func (app *web) submitCheckIn(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	if !parseForm(w, r) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	day, mode := r.PostForm.Get("day"), r.PostForm.Get("mode")
	if _, err := time.Parse(checkin.DayLayout, day); err != nil || mode != "manual" && mode != "automatic" {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	automatic := mode == "automatic"
	useCard := r.PostForm.Get("shop_card") == "yes"
	if automatic && useCard {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	result, err := checkin.ClaimWithCard(r.Context(), app.store.pool, actor.ID, day, automatic, useCard, func(at time.Time, zone string) time.Time {
		return (timeSettings{Zone: zone}).local(at)
	})
	switch {
	case errors.Is(err, checkin.ErrMember):
		app.problem(w, r, http.StatusForbidden)
	case errors.Is(err, checkin.ErrDisabled):
		app.problem(w, r, http.StatusNotFound)
	case errors.Is(err, shop.ErrItem), errors.Is(err, shop.ErrDisabled):
		seeOther(w, r, checkInNoticeURL(r, "card"))
	case errors.Is(err, checkin.ErrDay):
		if automatic {
			w.WriteHeader(http.StatusConflict)
		} else {
			seeOther(w, r, checkInNoticeURL(r, "day"))
		}
	case err != nil:
		app.databaseError(w, r, err)
	default:
		http.SetCookie(w, &http.Cookie{Name: checkInCookie, Value: checkInMarker(actor.ID, day), Path: "/", MaxAge: 48 * 60 * 60,
			HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteLaxMode})
		if automatic {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			_ = json.NewEncoder(w).Encode(map[string]string{"balance": strconv.FormatInt(result.Balance, 10)})
			return
		}
		notice := "done"
		if result.AlreadyDone {
			notice = "already"
		}
		seeOther(w, r, checkInNoticeURL(r, notice))
	}
}

func checkInMarker(userID int64, day string) string {
	return strconv.FormatInt(userID, 10) + ":" + day
}

func (app *web) automaticCheckInDay(r *http.Request, data view) string {
	if !data.Site.CheckIn.Enabled || !data.Site.CheckIn.Automatic || data.User.ID == 0 || data.User.Silenced ||
		r.Method != http.MethodGet || (data.Kind != "list" && data.Kind != "thread") || data.Topic.Hidden || data.Topic.Deleted ||
		app.isThemePreview(r, data.User, data.Site) {
		return ""
	}
	day := data.Site.Time.local(time.Now()).Format(checkin.DayLayout)
	if preference(r, checkInCookie) == checkInMarker(data.User.ID, day) {
		return ""
	}
	return day
}
