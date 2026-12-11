package web

import (
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"nextbuf/internal/forum/topics"
)

const (
	adminSearchPath = adminPath + "/settings/search"

	maxSearchLength          = 120
	maxSearchCooldown        = 60
	maxSearchPageSize        = 100
	maxSearchRecommendations = 12
)

type searchSettings struct {
	Enabled         bool     `json:"enabled"`
	MinLength       int      `json:"min_length"`
	CooldownSeconds int      `json:"cooldown_seconds"`
	PageSize        int64    `json:"page_size"`
	Scope           string   `json:"scope"`
	Recommendations []string `json:"recommendations"`
}

func defaultSearchSettings() searchSettings {
	return searchSettings{Enabled: true, MinLength: 2, CooldownSeconds: 3, PageSize: 20, Scope: topics.SearchTitleBody}
}

type searchSettingsForm struct {
	Values          searchSettings
	Recommendations string
	Errors          map[string]string
	Saved           bool
}

func (app *web) adminSearchSettings(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	data := view{Kind: "admin-search", Title: "搜索设置", User: actor, AdminPage: true}
	form := &data.SearchForm
	form.Values = currentSite(r).Search
	form.Recommendations = strings.Join(form.Values.Recommendations, "，")
	if r.Method == http.MethodGet {
		form.Saved = r.URL.Query().Get("saved") == "1"
		app.render(w, r, http.StatusOK, data)
		return
	}
	if !parseFormWithLimit(w, r, 24<<10) {
		form.Errors = map[string]string{"form": "无法读取设置，请重新提交。"}
		app.render(w, r, http.StatusBadRequest, data)
		return
	}

	issues := make(map[string]string)
	input := r.PostForm
	readNumber := func(key string, minValue, maxValue int) int {
		value, err := strconv.Atoi(input.Get(key))
		if err != nil || value < minValue || value > maxValue {
			issues[key] = "请输入 " + strconv.Itoa(minValue) + " 至 " + strconv.Itoa(maxValue) + " 之间的整数。"
		}
		return value
	}
	settings := searchSettings{
		Enabled: input.Get("enabled") == "on", Scope: input.Get("scope"),
		MinLength:       readNumber("min_length", 1, maxSearchLength),
		CooldownSeconds: readNumber("cooldown_seconds", 0, maxSearchCooldown),
		PageSize:        int64(readNumber("page_size", 1, maxSearchPageSize)),
	}
	if input.Get("enabled") != "on" && input.Get("enabled") != "off" {
		issues["enabled"] = "请选择开启或关闭。"
	}
	if settings.Scope != topics.SearchTitleBody && settings.Scope != topics.SearchTitleOnly && settings.Scope != topics.SearchAllPosts {
		issues["scope"] = "请选择检索范围。"
	}
	form.Recommendations = input.Get("recommendations")
	settings.Recommendations = parseSearchRecommendations(form.Recommendations, settings.MinLength, issues)
	form.Values, form.Errors = settings, issues
	if len(issues) != 0 {
		app.render(w, r, http.StatusUnprocessableEntity, data)
		return
	}
	if _, err := app.store.pool.Exec(r.Context(), `UPDATE site_settings SET search_settings = $1 WHERE singleton`, settings); err != nil {
		app.databaseError(w, r, err)
		return
	}
	seeOther(w, r, adminSearchPath+"?saved=1")
}

func parseSearchRecommendations(value string, minLength int, issues map[string]string) []string {
	words := []string{}
	seen := make(map[string]bool)
	for _, part := range strings.FieldsFunc(value, func(r rune) bool { return r == ',' || r == '，' }) {
		word := strings.TrimSpace(part)
		key := strings.ToLower(word)
		if word == "" || seen[key] {
			continue
		}
		if !validPublishText(word, maxSearchLength, false) || utf8.RuneCountInString(word) < minLength {
			issues["recommendations"] = "每个推荐词须达到最小关键词长度，且最多 120 个字符。"
			break
		}
		if len(words) == maxSearchRecommendations {
			issues["recommendations"] = "最多可以设置 12 个推荐词。"
			break
		}
		words = append(words, word)
		seen[key] = true
	}
	return words
}
