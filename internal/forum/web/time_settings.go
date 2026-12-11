package web

import (
	"net/http"
	"strconv"
	"time"
	_ "time/tzdata"

	"nextbuf/internal/forum/trust"
)

const (
	adminTimePath       = adminPath + "/settings/time"
	defaultTimeZone     = "Asia/Shanghai"
	defaultPostInterval = 15
	defaultEditMinutes  = 1440
	maxPostInterval     = 86400
	maxEditMinutes      = 525600
)

type timeSettings struct {
	Zone         string `json:"zone"`
	DateFormat   string `json:"date_format"`
	ClockFormat  string `json:"clock_format"`
	Relative     bool   `json:"relative"`
	PostInterval int    `json:"post_interval"`
	EditMinutes  int    `json:"edit_minutes"`
}

func defaultTimeSettings() timeSettings {
	return timeSettings{
		Zone: defaultTimeZone, DateFormat: "ymd", ClockFormat: "hms", Relative: true,
		PostInterval: defaultPostInterval, EditMinutes: defaultEditMinutes,
	}
}

var timeZones = []string{
	"Asia/Shanghai", "Asia/Hong_Kong", "Asia/Taipei", "Asia/Singapore", "Asia/Tokyo", "Asia/Seoul",
	"Asia/Bangkok", "Asia/Kolkata", "Asia/Dubai", "UTC", "Europe/London", "Europe/Paris", "Europe/Berlin",
	"Africa/Johannesburg", "America/New_York", "America/Chicago", "America/Denver", "America/Los_Angeles",
	"America/Sao_Paulo", "Australia/Perth", "Australia/Sydney", "Pacific/Auckland",
}

var siteTimeLocations = func() map[string]*time.Location {
	locations := make(map[string]*time.Location, len(timeZones))
	for _, zone := range timeZones {
		location, err := time.LoadLocation(zone)
		if err != nil {
			panic(err)
		}
		locations[zone] = location
	}
	return locations
}()

type timeFormat struct {
	Key, Layout, Label string
}

var dateFormats = []timeFormat{
	{"ymd", "2006-01-02", "2026-10-06"},
	{"ymd-slash", "2006/01/02", "2026/10/06"},
	{"ymd-cn", "2006年1月2日", "2026年10月6日"},
	{"dmy", "02/01/2006", "06/10/2026"},
	{"mdy", "01/02/2006", "10/06/2026"},
}

var clockFormats = []timeFormat{
	{"hms", "15:04:05", "14:30:59"},
	{"hm", "15:04", "14:30"},
	{"12hms", "3:04:05 PM", "2:30:59 PM"},
	{"12hm", "3:04 PM", "2:30 PM"},
}

func timeLayout(formats []timeFormat, key string) string {
	for _, format := range formats {
		if format.Key == key {
			return format.Layout
		}
	}
	return ""
}

func (s timeSettings) local(t time.Time) time.Time {
	location := siteTimeLocations[s.Zone]
	if location == nil {
		location = siteTimeLocations[defaultTimeZone]
	}
	return t.In(location)
}

func (s timeSettings) DefaultLotteryDraw() string {
	return s.local(time.Now()).AddDate(0, 0, 1).Format(topicScheduleLayout)
}

func (s timeSettings) dateLayout() string {
	date := timeLayout(dateFormats, s.DateFormat)
	if date == "" {
		date = dateFormats[0].Layout
	}
	return date
}

func (s timeSettings) Date(t time.Time) string {
	return s.local(t).Format(s.dateLayout())
}

func (s timeSettings) Absolute(t time.Time) string {
	clock := timeLayout(clockFormats, s.ClockFormat)
	if clock == "" {
		clock = clockFormats[0].Layout
	}
	return s.local(t).Format(s.dateLayout() + " " + clock)
}

func (s timeSettings) TimelineDate(t time.Time) string {
	return s.local(t).Format("1月2日")
}

func (s timeSettings) Display(t time.Time) string {
	return s.displayAt(t, time.Now())
}

func (s timeSettings) displayAt(t, now time.Time) string {
	age := now.Sub(t)
	if !s.Relative || age < 0 || age >= 7*24*time.Hour {
		return s.Absolute(t)
	}
	if age < time.Minute {
		return "刚刚"
	}
	if age < time.Hour {
		return strconv.Itoa(int(age/time.Minute)) + " 分钟前"
	}
	// Compare local calendar dates independently of daylight saving time.
	localDay := func(value time.Time) time.Time {
		year, month, day := s.local(value).Date()
		return time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
	}
	days := int(localDay(now).Sub(localDay(t)) / (24 * time.Hour))
	switch {
	case days == 1:
		return "昨天"
	case days > 1:
		return strconv.Itoa(days) + " 天前"
	default:
		return strconv.Itoa(int(age/time.Hour)) + " 小时前"
	}
}

func timeRule(override, fallback int) int {
	if override == trust.InheritTimeRule {
		return fallback
	}
	return override
}

type timeSettingsForm struct {
	Values                    timeSettings
	Zones                     []string
	DateFormats, ClockFormats []timeFormat
	Errors                    map[string]string
	Saved                     bool
}

func (app *web) adminTimeSettings(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	data := view{Kind: "admin-time", Title: "时间设置", User: actor, AdminPage: true}
	form := &data.TimeForm
	*form = timeSettingsForm{
		Values: currentSite(r).Time, Zones: timeZones, DateFormats: dateFormats, ClockFormats: clockFormats,
	}
	if r.Method == http.MethodGet {
		form.Saved = r.URL.Query().Get("saved") == "1"
		app.render(w, r, http.StatusOK, data)
		return
	}
	if !parseForm(w, r) {
		form.Errors = map[string]string{"form": "无法读取设置，请重新提交。"}
		app.render(w, r, http.StatusBadRequest, data)
		return
	}
	form.Errors = make(map[string]string)
	relative := r.PostForm.Get("relative")
	form.Values.Zone = r.PostForm.Get("zone")
	form.Values.DateFormat = r.PostForm.Get("date_format")
	form.Values.ClockFormat = r.PostForm.Get("clock_format")
	form.Values.Relative = relative == "on"
	if siteTimeLocations[form.Values.Zone] == nil {
		form.Errors["zone"] = "请选择一个有效时区。"
	}
	if timeLayout(dateFormats, form.Values.DateFormat) == "" {
		form.Errors["date_format"] = "请选择一个有效的日期格式。"
	}
	if timeLayout(clockFormats, form.Values.ClockFormat) == "" {
		form.Errors["clock_format"] = "请选择一个有效的时间格式。"
	}
	if relative != "on" && relative != "off" {
		form.Errors["relative"] = "请选择开启或关闭。"
	}
	if len(form.Errors) != 0 {
		app.render(w, r, http.StatusUnprocessableEntity, data)
		return
	}
	if _, err := app.store.pool.Exec(r.Context(), `UPDATE site_settings SET time_settings = time_settings ||
		jsonb_build_object('zone', $1::text, 'date_format', $2::text, 'clock_format', $3::text, 'relative', $4::boolean)
		WHERE singleton`, form.Values.Zone, form.Values.DateFormat, form.Values.ClockFormat, form.Values.Relative); err != nil {
		app.databaseError(w, r, err)
		return
	}
	seeOther(w, r, adminTimePath+"?saved=1")
}
