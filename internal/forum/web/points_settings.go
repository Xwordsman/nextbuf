package web

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"nextbuf/internal/forum/points"
)

const adminPointsPath = adminPath + "/settings/points"
const pointSettingMax = 2147483647

type pointSettingsForm struct {
	Values points.Settings
	Errors map[string]string
	Preset string
	Saved  bool
}

type pointNumber struct {
	Key, Label, Hint string
	Value, Max       int64
	Error            string
}

func (form pointSettingsForm) Numbers() []pointNumber {
	v := form.Values
	return []pointNumber{
		{"initial", "新会员初始赠送", "新会员完成注册时一次性发放。", v.Initial, pointSettingMax, form.Errors["initial"]},
		{"gift_fee_percent", "会员赠送手续费（%）", "按赠送数量计算并向下取整，由赠送方额外支付。填 0 免收手续费。", v.GiftFeePercent, points.MaxGiftFeePercent, form.Errors["gift_fee_percent"]},
		{"owner_award", "回帖奖励楼主", "其他会员发表有效回复时发给楼主。填 0 关闭此项。", v.OwnerAward, pointSettingMax, form.Errors["owner_award"]},
		{"like_cost", "首次点赞扣费", "同一会员对同一楼层首次点赞时扣费。填 0 表示免费。", v.LikeCost, pointSettingMax, form.Errors["like_cost"]},
		{"like_award", "首次被赞奖励", "首次点赞可奖励有效内容的作者。取消再赞沿用首次记录。", v.LikeAward, pointSettingMax, form.Errors["like_award"]},
		{"daily_total", "每日奖励总额", "单个会员当天可领到的内容奖励总额。填 0 关闭内容奖励。", v.DailyTotal, pointSettingMax, form.Errors["daily_total"]},
		{"pair_limit", "同两人奖励上限", "同一对会员当天通过回复和点赞产生的双向奖励合计，跨主题计算。填 0 关闭两人之间的互动奖励。", v.PairLimit, pointSettingMax, form.Errors["pair_limit"]},
		{"topic_limit", "单主题奖励上限", "同一会员在一个主题里一天可拿到的互动奖励。发主题的奖励单独计算。填 0 关闭主题内互动奖励。", v.TopicLimit, pointSettingMax, form.Errors["topic_limit"]},
		{"min_letters", "奖励有效字数", "忽略引用、链接、@ 提及、数字和标点。短回复与近 24 小时重复的内容仍可发表。", v.MinLetters, postBodyLimit, form.Errors["min_letters"]},
	}
}

type pointRuleField struct {
	Key, Label string
	points.Rule
	Errors map[string]string
}

func (form pointSettingsForm) Rules() []pointRuleField {
	return []pointRuleField{
		{"topic", "发布主题机制", form.Values.Topic, form.Errors},
		{"reply", "发表回复机制", form.Values.Reply, form.Errors},
	}
}

func (form *pointSettingsForm) applyPreset(preset string) {
	v := points.Settings{
		Enabled: true, Name: form.Values.Name, Initial: form.Values.Initial, GiftFeePercent: form.Values.GiftFeePercent,
		Topic: points.Rule{Mode: "free"}, Reply: points.Rule{Mode: "free"},
		DailyTotal: 50, PairLimit: 5, TopicLimit: 3, MinLetters: 12,
	}
	switch preset {
	case "free":
		v.LikeAward = 1
	case "launch":
		v.Topic = points.Rule{Mode: "reward", Amount: 10, Daily: 5}
		v.Reply = points.Rule{Mode: "reward", Amount: 2, Daily: 50}
		v.LikeAward = 1
	case "v2ex":
		v.Topic = points.Rule{Mode: "charge", Amount: 20}
		v.Reply = points.Rule{Mode: "charge", Amount: 5}
		v.OwnerAward = 3
		v.Initial = max(v.Initial, 100)
	default:
		return
	}
	form.Values, form.Preset = v, preset
}

func (app *web) adminPointsSettings(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	data := view{Kind: "admin-points", Title: "积分设置", User: actor, AdminPage: true}
	form := &data.PointsForm
	form.Values = currentSite(r).Points
	if r.Method == http.MethodGet {
		form.applyPreset(r.URL.Query().Get("preset"))
		form.Saved = r.URL.Query().Get("saved") == "1" && form.Preset == ""
		app.render(w, r, http.StatusOK, data)
		return
	}
	if !parseForm(w, r) {
		form.Errors = map[string]string{"form": "无法读取设置，请重新提交。"}
		app.render(w, r, http.StatusBadRequest, data)
		return
	}
	form.Values, form.Errors = readPointSettings(r.PostForm)
	if len(form.Errors) != 0 {
		app.render(w, r, http.StatusUnprocessableEntity, data)
		return
	}
	if _, err := app.store.pool.Exec(r.Context(), `UPDATE site_settings SET point_settings = $1 WHERE singleton`, form.Values); err != nil {
		app.databaseError(w, r, err)
		return
	}
	seeOther(w, r, adminPointsPath+"?saved=1")
}

func readPointSettings(form url.Values) (points.Settings, map[string]string) {
	issues := make(map[string]string)
	number := func(key string, limit int64) int64 {
		value, err := strconv.ParseInt(form.Get(key), 10, 64)
		if err != nil || value < 0 || value > limit {
			issues[key] = "请输入 0 至 " + strconv.FormatInt(limit, 10) + " 之间的整数。"
		}
		return value
	}
	rule := func(key string) points.Rule {
		mode := form.Get(key)
		if mode != "free" && mode != "reward" && mode != "charge" {
			issues[key] = "请选择一种有效机制。"
		}
		return points.Rule{Mode: mode, Amount: number(key+"_amount", pointSettingMax), Daily: number(key+"_daily", pointSettingMax)}
	}
	enabled := form.Get("enabled")
	if enabled != "yes" && enabled != "no" {
		issues["enabled"] = "请选择开启或关闭。"
	}
	name := strings.TrimSpace(form.Get("name"))
	if name == "" || !validPublishText(name, 24, false) {
		issues["name"] = "请输入 1 至 24 个字符的积分名称。"
	}
	return points.Settings{
		Enabled: enabled == "yes", Name: name, Initial: number("initial", pointSettingMax), Topic: rule("topic"), Reply: rule("reply"),
		OwnerAward: number("owner_award", pointSettingMax), LikeCost: number("like_cost", pointSettingMax), LikeAward: number("like_award", pointSettingMax),
		GiftFeePercent: number("gift_fee_percent", points.MaxGiftFeePercent),
		DailyTotal:     number("daily_total", pointSettingMax), PairLimit: number("pair_limit", pointSettingMax),
		TopicLimit: number("topic_limit", pointSettingMax), MinLetters: number("min_letters", postBodyLimit),
	}, issues
}
