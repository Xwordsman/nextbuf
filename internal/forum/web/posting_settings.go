package web

import (
	"fmt"
	"net/http"
	"strconv"
)

const (
	adminPostingPath = adminPath + "/settings/posting"
	postTitleLimit   = 160
)

type postingSettings struct {
	TitleMinLength int
	TopicMinLength int
	ReplyMinLength int
}

func defaultPostingSettings() postingSettings {
	return postingSettings{TitleMinLength: 1, TopicMinLength: 4, ReplyMinLength: 1}
}

func (s postingSettings) MinLength(position int) int {
	if position > 1 {
		return s.ReplyMinLength
	}
	return s.TopicMinLength
}

type postingSettingsForm struct {
	Values                         postingSettings
	Errors                         map[string]string
	Saved                          bool
	MaxBody, MaxTitle              int
	PostInterval, EditMinutes      int
	MaxPostInterval, MaxEditWindow int
}

func (app *web) adminPostingSettings(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	data := view{Kind: "admin-posting", Title: "发帖设置", User: actor, AdminPage: true}
	form := &data.PostingForm
	site := currentSite(r)
	*form = postingSettingsForm{Values: site.Posting, MaxBody: postBodyLimit, MaxTitle: postTitleLimit,
		PostInterval: site.Time.PostInterval, EditMinutes: site.Time.EditMinutes,
		MaxPostInterval: maxPostInterval, MaxEditWindow: maxEditMinutes}
	if r.Method == http.MethodGet {
		form.Saved = r.URL.Query().Get("saved") == "1"
		app.render(w, r, http.StatusOK, data)
		return
	}
	if !parseFormWithLimit(w, r, 4<<10) {
		form.Errors = map[string]string{"form": "无法读取设置，请重新提交。"}
		app.render(w, r, http.StatusBadRequest, data)
		return
	}
	form.Errors = make(map[string]string)
	readNumber := func(field string, low, high int) int {
		value, err := strconv.Atoi(r.PostForm.Get(field))
		if err != nil || value < low || value > high {
			form.Errors[field] = fmt.Sprintf("请输入 %d 至 %d 之间的整数。", low, high)
		}
		return value
	}
	form.Values.TitleMinLength = readNumber("title_min_length", 1, postTitleLimit)
	form.Values.TopicMinLength = readNumber("topic_min_length", 1, postBodyLimit)
	form.Values.ReplyMinLength = readNumber("reply_min_length", 1, postBodyLimit)
	form.PostInterval = readNumber("post_interval", 0, maxPostInterval)
	form.EditMinutes = readNumber("edit_minutes", 0, maxEditMinutes)
	if len(form.Errors) != 0 {
		app.render(w, r, http.StatusUnprocessableEntity, data)
		return
	}
	if _, err := app.store.pool.Exec(r.Context(), `UPDATE site_settings SET topic_min_length = $1, reply_min_length = $2,
		title_min_length = $3, time_settings = time_settings || jsonb_build_object('post_interval', $4::integer, 'edit_minutes', $5::integer)
		WHERE singleton`, form.Values.TopicMinLength, form.Values.ReplyMinLength, form.Values.TitleMinLength,
		form.PostInterval, form.EditMinutes); err != nil {
		app.databaseError(w, r, err)
		return
	}
	seeOther(w, r, adminPostingPath+"?saved=1")
}
