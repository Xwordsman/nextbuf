package web

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"nextbuf/internal/forum/trust"
)

const (
	adminTrustPath          = adminPath + "/settings/trust"
	defaultTrustLevelPrefix = "TL"
	maxTrustLevelPrefix     = 16
)

func (site siteSettings) TrustLabel(level int) string {
	return trustLevelLabel(site.TrustLevelPrefix, level)
}

func trustLevelLabel(prefix string, level int) string {
	if prefix == "" {
		prefix = defaultTrustLevelPrefix
	}
	return prefix + strconv.Itoa(level)
}

type trustNumber struct {
	Key, Label, Hint string
	Value            *int
	Min, Max         int
}

func (field trustNumber) CanInherit() bool {
	return field.Min == trust.InheritTimeRule
}

func (field trustNumber) Inherits() bool {
	return field.CanInherit() && *field.Value == trust.InheritTimeRule
}

func trustFields(level int, r *trust.Rules) (limits, promotion []trustNumber) {
	limits = []trustNumber{
		{"topic_cooldown", "发主题冷却（秒）", "两次发布主题之间的最短间隔。留空使用发帖设置里的全局间隔，填 0 关闭冷却。", &r.TopicCooldown, trust.InheritTimeRule, maxPostInterval},
		{"reply_cooldown", "回复冷却（秒）", "两次发布回复之间的最短间隔。留空使用发帖设置里的全局间隔，填 0 关闭冷却。", &r.ReplyCooldown, trust.InheritTimeRule, maxPostInterval},
		{"daily_topics", "24 小时主题上限", "从当前时间往前计算 24 小时。设为 0 则不限。", &r.DailyTopics, 0, 100000},
		{"daily_replies", "24 小时回复上限", "从当前时间往前计算 24 小时。设为 0 则不限。", &r.DailyReplies, 0, 100000},
		{"daily_likes", "24 小时点赞上限", "取消点赞不会返还已使用的次数。设为 0 则不限。", &r.DailyLikes, 0, 100000},
		{"daily_reports", "24 小时举报上限", "仅适用于允许举报的等级。设为 0 则不限。", &r.DailyReports, 0, 100000},
		{"daily_edits", "每日编辑上限", "按 UTC 日期统计。设为 0 则不限。", &r.DailyEdits, 0, 100000},
		{"edit_minutes", "自有帖子编辑时限（分钟）", "从发帖起计算。留空使用发帖设置里的全局时限，填 0 则不限。管理员和 TL4 拥有跨作者编辑权限。", &r.EditMinutes, trust.InheritTimeRule, maxEditMinutes},
	}
	if level <= 1 {
		limits = append(limits,
			trustNumber{"first_day_topics", "注册首日主题上限", "注册起 24 小时内生效。设为 0 时使用常规上限。", &r.FirstDayTopics, 0, 100000},
			trustNumber{"first_day_replies", "注册首日回复上限", "注册起 24 小时内生效。设为 0 时使用常规上限。", &r.FirstDayReplies, 0, 100000},
		)
	}
	topics := trustNumber{"topics", "累计打开主题数", "按不同主题计数。", &r.Topics, 0, 1000000}
	posts := trustNumber{"posts", "累计阅读帖子数", "同一楼层只计一次，包含主题首帖。", &r.Posts, 0, 1000000}
	days := trustNumber{"days", "累计访问天数", "按不同 UTC 日期计数。", &r.Days, 0, 36500}
	replies := trustNumber{"replies", "参与回复的不同主题数", "只统计他人创建的主题。", &r.Replies, 0, 1000000}
	given := trustNumber{"likes_given", "送出点赞数", "统计有效点赞。", &r.LikesGiven, 0, 1000000}
	received := trustNumber{"likes_got", "收到点赞数", "统计有效点赞。", &r.LikesGot, 0, 1000000}
	switch level {
	case 1, 2:
		promotion = []trustNumber{topics, posts, {"minutes", "累计阅读时长（分钟）", "从可见主题页累计阅读时间。注册时长也须达到这个值。", &r.Minutes, 0, 1000000}}
		if level == 2 {
			replies.Label, replies.Hint = "回复数量", "按所选方式统计回复条数或参与的不同主题数。"
			promotion = append(promotion, days, replies, given, received)
		}
	case 3:
		days.Label, days.Hint = "访问天数", "滚动考核只计窗口内有新读楼层的日期。"
		replies.Label, replies.Hint = "回复数量", "累计晋升按回复条数统计，滚动考核按参与回复的不同他人主题数统计。"
		received.Hint = "滚动考核还会核对窗口内点赞的人数和日期分布。"
		promotion = []trustNumber{
			topics, posts, days, replies, given, received,
			{"minutes", "累计阅读时长（分钟）", "仅用于累计晋升。", &r.Minutes, 0, 1000000},
			{"window_days", "滚动考核窗口（天）", "每天 UTC 04:00 开始复核，相当于北京时间 12:00。", &r.WindowDays, 1, 36500},
			{"grace_days", "晋升保护期（天）", "保护期结束后，窗口类最低要求按 90% 复核，累计门槛和举报上限照常复核。", &r.GraceDays, 0, 10000},
			{"topic_percent", "主题浏览比例（%）", "以窗口内新公开主题总数为基数。", &r.TopicPercent, 0, 100},
			{"topic_cap", "主题浏览门槛封顶", "比例算出的门槛最高为这个数量。", &r.TopicCap, 0, 1000000},
			{"post_percent", "帖子阅读比例（%）", "以窗口内新公开帖子总数为基数。", &r.PostPercent, 0, 100},
			{"post_cap", "帖子阅读门槛封顶", "含主题首帖。", &r.PostCap, 0, 1000000},
			{"max_flags", "已确认举报上限", "帖子须有已确认的垃圾或不当内容举报。分别计算这类帖子的数量和已确认举报者的人数。", &r.MaxFlags, 0, 1000000},
		}
	}
	return limits, promotion
}

type trustSettingsForm struct {
	Level             int
	Prefix            string
	Tabs              [5]trust.Rules
	Rules             trust.Rules
	Limits, Promotion trustNumbersView
	Errors            map[string]string
	Saved             string
	Member            string
	MemberLevel       string
	PenaltyMember     string
	PenaltyPublicNote string
	PenaltyStatus     []memberPenaltyStatus
}

func (form trustSettingsForm) PrefixLimit() int { return maxTrustLevelPrefix }

type trustNumbersView struct {
	Fields []trustNumber
	Errors map[string]string
}

func (app *web) adminTrustSettings(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	level := 0
	if selection := r.URL.Query().Get("level"); selection != "" {
		var err error
		level, err = strconv.Atoi(selection)
		if err != nil || level < 0 || level > 4 {
			app.problem(w, r, http.StatusNotFound)
			return
		}
	}
	ctx := r.Context()
	rules, err := trust.LoadRules(ctx, app.store.pool)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	form := trustSettingsForm{Level: level, Prefix: currentSite(r).TrustLevelPrefix,
		Tabs: rules, Rules: rules[level], Errors: make(map[string]string)}
	limits, promotion := trustFields(level, &form.Rules)
	form.Limits = trustNumbersView{Fields: limits, Errors: form.Errors}
	form.Promotion = trustNumbersView{Fields: promotion, Errors: form.Errors}
	path := adminTrustPath + "?level=" + strconv.Itoa(level)
	status := http.StatusOK
	if r.Method == http.MethodPost {
		if !parseForm(w, r) {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
		switch r.PostForm.Get("action") {
		case "display":
			input := r.PostForm.Get("prefix")
			if !validPublishText(input, maxTrustLevelPrefix, false) {
				form.Prefix = input
				form.Errors["prefix"] = "请输入单行前缀，最多 16 个字符。"
				break
			}
			form.Prefix = strings.TrimSpace(input)
			if form.Prefix == "" {
				form.Prefix = defaultTrustLevelPrefix
			}
			if _, err := app.store.pool.Exec(ctx, `UPDATE site_settings SET trust_level_prefix = $1 WHERE singleton`, form.Prefix); err != nil {
				app.databaseError(w, r, err)
				return
			}
			seeOther(w, r, path+"&saved=display")
			return
		case "save":
			if level == 2 || level == 3 {
				switch r.PostForm.Get("promotion_mode") {
				case "cumulative":
					form.Rules.CumulativePromotion = true
				case "standard":
					form.Rules.CumulativePromotion = false
				}
			}
			form.Rules.Name = strings.TrimSpace(r.PostForm.Get("name"))
			if form.Rules.Name == "" || !validPublishText(form.Rules.Name, 24, false) {
				form.Errors["name"] = "请输入 1 至 24 个字符的等级名称。"
			}
			for _, field := range append(limits, promotion...) {
				input := r.PostForm.Get(field.Key)
				if input == "" && field.CanInherit() {
					*field.Value = trust.InheritTimeRule
					continue
				}
				value, err := strconv.Atoi(input)
				minimum := max(0, field.Min)
				if err != nil || value < minimum || value > field.Max {
					form.Errors[field.Key] = "请输入 " + strconv.Itoa(minimum) + " 至 " + strconv.Itoa(field.Max) + " 的整数。"
					continue
				}
				*field.Value = value
			}
			if level == 3 && !form.Rules.CumulativePromotion && form.Rules.Days > form.Rules.WindowDays {
				form.Errors["days"] = "访问天数应在滚动考核窗口内。"
			}
			form.Rules.Report = r.PostForm.Get("report") == "on"
			form.Rules.EditTopic = r.PostForm.Get("edit_topic") == "on"
			if len(form.Errors) == 0 {
				_, err := app.store.pool.Exec(ctx, `INSERT INTO trust_settings (level, settings) VALUES ($1, $2)
					ON CONFLICT (level) DO UPDATE SET settings = EXCLUDED.settings`, level, form.Rules)
				if err != nil {
					app.databaseError(w, r, err)
					return
				}
				seeOther(w, r, path+"&saved=rules")
				return
			}
		case "assign":
			form.Member = strings.ToLower(strings.TrimSpace(r.PostForm.Get("username")))
			form.MemberLevel = r.PostForm.Get("member_level")
			assigned, err := strconv.Atoi(form.MemberLevel)
			automatic := form.MemberLevel == "auto"
			if !usernamePattern.MatchString(form.Member) || !automatic && (err != nil || assigned < 0 || assigned > 4) {
				form.Errors["member"] = "请输入有效的用户名并选择一个等级。"
			} else if err := trust.SetLevel(ctx, app.store.pool, form.Member, actor.ID, assigned, automatic); errors.Is(err, pgx.ErrNoRows) {
				form.Errors["member"] = "没有找到该用户名。"
			} else if err != nil {
				app.databaseError(w, r, err)
				return
			} else {
				seeOther(w, r, path+"&saved=member&member="+form.Member+"#trust-member")
				return
			}
		case "penalty":
			form.PenaltyMember = strings.ToLower(strings.TrimSpace(r.PostForm.Get("penalty_member")))
			form.PenaltyPublicNote = strings.TrimSpace(r.PostForm.Get("penalty_public_note"))
			kind, action := r.PostForm.Get("penalty_kind"), r.PostForm.Get("penalty_action")
			days, err := strconv.Atoi(r.PostForm.Get("penalty_days"))
			revoke := action == "revoke"
			if !usernamePattern.MatchString(form.PenaltyMember) || kind != "silence" && kind != "suspend" ||
				!revoke && (action != "apply" || err != nil || days < 1 || days > 3650) {
				form.Errors["penalty"] = "请输入有效的用户名，选择处罚类型和操作。执行处罚时需要填写 1 至 3650 天。"
			} else if !revoke && !validPublishText(form.PenaltyPublicNote, maxPenaltyPublicNote, false) {
				form.Errors["penalty"] = "公示说明限 200 个字符，请填写单行文本。"
			} else if err := app.store.setMemberPenalty(ctx, form.PenaltyMember, actor.ID, kind, days, revoke, form.PenaltyPublicNote); errors.Is(err, pgx.ErrNoRows) {
				form.Errors["penalty"] = "没有找到可操作的普通会员。"
			} else if err != nil {
				app.databaseError(w, r, err)
				return
			} else {
				seeOther(w, r, path+"&saved=penalty&penalty_member="+form.PenaltyMember+"#trust-penalty")
				return
			}
		default:
			app.problem(w, r, http.StatusBadRequest)
			return
		}
		status = http.StatusUnprocessableEntity
	} else {
		form.Saved = r.URL.Query().Get("saved")
		if member := r.URL.Query().Get("member"); usernamePattern.MatchString(member) {
			form.Member = member
		}
		if member := r.URL.Query().Get("penalty_member"); usernamePattern.MatchString(member) {
			form.PenaltyMember = member
			form.PenaltyStatus, err = app.store.memberPenalties(ctx, member)
			if err != nil {
				app.databaseError(w, r, err)
				return
			}
		}
	}
	app.render(w, r, status, view{Kind: "admin-trust", Title: "信任等级", AdminPage: true, User: actor, TrustForm: form})
}
