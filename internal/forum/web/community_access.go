package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"nextbuf/internal/forum/messages"
	"nextbuf/internal/forum/topics"
	"nextbuf/internal/forum/trust"
)

const (
	communityAccessPath       = "/access"
	legacyCommunityAccessPath = "/community-access"
	communityAccessKind       = "community-access"
)

var communityAccessPage = communityDocument{
	Path: communityAccessPath, Title: "等级与权限", Icon: "ti-chart-bar",
	Description: "查看不同信任等级可以参与的社区活动，以及各管理身份负责的范围。",
}

type accessColumn struct {
	Key, Name, Caption string
}

type accessRow struct {
	Label, Note string
	Values      []string
}

type accessSection struct {
	Title string
	Rows  []accessRow
}

type communityAccessView struct {
	Roles             bool
	Current, Selected string
	Columns           []accessColumn
	Sections          []accessSection
}

func (data communityAccessView) ColumnURL(key string) string {
	query := url.Values{"show": {key}}
	if data.Roles {
		query.Set("view", "roles")
	}
	return linkAddress(communityAccessPath, query.Encode())
}

func (data communityAccessView) TableWidth() int { return len(data.Columns) + 1 }

func (app *web) trustProgress(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	progress, err := trust.Preview(r.Context(), app.store.pool, actor.ID)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; fragment=trust-progress; charset=utf-8")
	renderPage(w, r, http.StatusOK, "trust-progress", struct {
		trust.Progress
		Site siteSettings
	}{progress, currentSite(r)})
}

func (app *web) communityAccess(w http.ResponseWriter, r *http.Request) {
	page := communityAccessPage
	data := view{Kind: communityAccessKind, Title: page.Title, Description: page.Description, CommunityPage: page}
	ctx := r.Context()
	var err error
	data.User, err = app.store.session(ctx, r)
	if err == nil {
		data.Nodes, err = topics.Nodes(ctx, app.store.pool)
	}
	if err == nil {
		query := r.URL.Query()
		if query.Get("view") == "roles" {
			data.CommunityAccess, err = app.store.communityRoles(ctx)
		} else {
			data.CommunityAccess, err = app.store.communityLevels(ctx, currentSite(r), data.User)
		}
		for _, column := range data.CommunityAccess.Columns {
			if column.Key == query.Get("show") {
				data.CommunityAccess.Selected = column.Key
				break
			}
		}
	}
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	app.render(w, r, http.StatusOK, data)
}

func (s store) communityLevels(ctx context.Context, site siteSettings, actor sessionUser) (communityAccessView, error) {
	rules, err := trust.LoadRules(ctx, s.pool)
	if err != nil {
		return communityAccessView{}, err
	}
	registration, err := s.registrationSettings(ctx)
	if err != nil {
		return communityAccessView{}, err
	}
	return buildCommunityLevels(site, registration.InitialTrust, actor, rules), nil
}

const accessUnavailable = "—"

func accessAllowed(allowed bool) string {
	if allowed {
		return "可用"
	}
	return accessUnavailable
}

func accessAmount(value int, unit, zero string) string {
	if value == 0 {
		return zero
	}
	return strconv.Itoa(value) + " " + unit
}

func accessLimit(value int) string { return accessAmount(value, "次", "不限") }

func buildCommunityLevels(site siteSettings, initial int, actor sessionUser, rules [5]trust.Rules) communityAccessView {
	data := communityAccessView{
		Selected: "guest",
		Columns:  []accessColumn{{"guest", "游客", "未登录"}},
	}
	promotion := []string{accessUnavailable}
	for level, rule := range rules {
		key := "tl" + strconv.Itoa(level)
		data.Columns = append(data.Columns, accessColumn{key, rule.Name, site.TrustLabel(level)})
		promotion = append(promotion, accessPromotion(level, initial, rule))
		if actor.ID != 0 && actor.Trust == level {
			data.Selected, data.Current = key, key
		}
	}
	byLevel := func(label, note string, value func(int, trust.Rules) string) accessRow {
		row := accessRow{Label: label, Note: note, Values: []string{accessUnavailable}}
		for level, rule := range rules {
			row.Values = append(row.Values, value(level, rule))
		}
		return row
	}
	everyMember := func(value string) func(int, trust.Rules) string {
		return func(int, trust.Rules) string { return value }
	}
	data.Sections = []accessSection{
		{"阅读与等级", []accessRow{
			{"浏览公开讨论", "", []string{"可用", "可用", "可用", "可用", "可用", "可用"}},
			{"获得等级", "管理员也可以手动授予等级。", promotion},
			byLevel("收藏、关注与订阅", "", everyMember("可用")),
		}},
		{"发帖与回复", []accessRow{
			byLevel("发主题间隔", "", func(_ int, r trust.Rules) string {
				return accessAmount(timeRule(r.TopicCooldown, site.Time.PostInterval), "秒", "无间隔")
			}),
			byLevel("回复间隔", "", func(_ int, r trust.Rules) string {
				return accessAmount(timeRule(r.ReplyCooldown, site.Time.PostInterval), "秒", "无间隔")
			}),
			byLevel("发主题上限", "最近 24 小时", func(_ int, r trust.Rules) string { return accessLimit(r.DailyTopics) }),
			byLevel("回复上限", "最近 24 小时", func(_ int, r trust.Rules) string { return accessLimit(r.DailyReplies) }),
			byLevel("注册首日额度", "发主题 / 回复", func(_ int, r trust.Rules) string {
				return accessLimit(firstDayLimit(r.DailyTopics, r.FirstDayTopics)) + " / " + accessLimit(firstDayLimit(r.DailyReplies, r.FirstDayReplies))
			}),
			byLevel("帖子附件", "每帖附件上限", everyMember(accessAmount(site.Uploads.PostFileLimit(), "个", accessUnavailable))),
			byLevel("编辑自己的帖子", "发布后可编辑的时长", func(level int, r trust.Rules) string {
				minutes := timeRule(r.EditMinutes, site.Time.EditMinutes)
				if level == 4 || minutes == 0 {
					return "不限时长"
				}
				if minutes > 0 && minutes%1440 == 0 {
					return accessAmount(minutes/1440, "天", "")
				}
				return accessAmount(minutes, "分钟", accessUnavailable)
			}),
		}},
		{"互动与社区协作", []accessRow{
			byLevel("点赞", "最近 24 小时", func(_ int, r trust.Rules) string { return accessLimit(r.DailyLikes) }),
			byLevel("举报内容", "最近 24 小时", func(_ int, r trust.Rules) string {
				if !r.Report {
					return accessUnavailable
				}
				return accessLimit(r.DailyReports)
			}),
			byLevel("回复已有私信", "受双方隐私与屏蔽设置影响", everyMember("可用")),
			byLevel("发起私信", "受对方隐私与屏蔽设置影响", func(level int, _ trust.Rules) string { return accessAllowed(level >= messages.StartTrust) }),
			byLevel("协助整理公开主题", "修改标题或移动节点", func(_ int, r trust.Rules) string { return accessAllowed(r.EditTopic) }),
			byLevel("协助关闭或开放主题", "限公开主题", func(level int, _ trust.Rules) string { return accessAllowed(level == 4) }),
		}},
	}
	var pluginRows []accessRow
	if site.Invite.Active() {
		pluginRows = append(pluginRows, byLevel("生成邀请码", "受邀请码额度和账号状态影响", func(level int, _ trust.Rules) string { return accessAllowed(level >= site.Invite.MinTrust) }))
	}
	if site.PostEnhanceEnabled && site.PostEnhance.Lottery && site.Points.Enabled {
		pluginRows = append(pluginRows, byLevel("参与抽奖", "", everyMember("按主题设置")))
	}
	if len(pluginRows) > 0 {
		data.Sections = append(data.Sections, accessSection{"社区功能", pluginRows})
	}
	return data
}

func accessPromotion(level, initial int, rule trust.Rules) string {
	var conditions []string
	switch level {
	case 0:
		if initial != 0 {
			return "基础等级"
		}
	case 1, 2, 3:
		if level == 3 && !rule.CumulativePromotion {
			return fmt.Sprintf("累计打开 %d 个主题、阅读 %d 个帖子，并通过最近 %d 天的活跃考核", rule.Topics, rule.Posts, rule.WindowDays)
		}
		conditions = append(conditions, "按累计数据自动评估")
		if rule.Topics > 0 || rule.Posts > 0 {
			conditions = append(conditions, fmt.Sprintf("打开 %d 个主题，阅读 %d 个帖子", rule.Topics, rule.Posts))
		}
		if level == 3 && rule.Minutes > 0 {
			conditions = append(conditions, fmt.Sprintf("阅读满 %d 分钟", rule.Minutes))
		} else if rule.Minutes > 0 {
			conditions = append(conditions, fmt.Sprintf("阅读与注册时长均满 %d 分钟", rule.Minutes))
		}
		if level >= 2 && (rule.Days > 0 || rule.Replies > 0 || rule.LikesGiven > 0 || rule.LikesGot > 0) {
			unit := "个主题"
			if rule.CumulativePromotion {
				unit = "条"
			}
			conditions = append(conditions, fmt.Sprintf("访问 %d 天，回复 %d %s，送出 %d 个赞并收到 %d 个赞", rule.Days, rule.Replies, unit, rule.LikesGiven, rule.LikesGot))
		}
		if level == 3 {
			conditions = append(conditions, "当前或近六个月内无未经人工解除的禁言或停权记录")
		}
	case 4:
		return "管理员授予"
	}
	if level == initial {
		return "新账号默认等级"
	}
	return strings.Join(conditions, "。")
}

func (s store) communityRoles(ctx context.Context) (communityAccessView, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, name, backend, patrol,
		EXISTS (SELECT 1 FROM admin_group_nodes gn JOIN nodes n ON n.id = gn.node_id WHERE gn.group_id = g.id AND n.is_public)
		FROM admin_groups g WHERE id IN ($1, 10, 20, $2) ORDER BY id`, memberGroupID, superGroupID)
	if err != nil {
		return communityAccessView{}, err
	}
	groups, err := pgx.CollectRows(rows, pgx.RowToStructByPos[struct {
		ID                   int64
		Name                 string
		Backend              bool
		Patrol               string
		HasPublicPatrolNodes bool
	}])
	if err != nil {
		return communityAccessView{}, err
	}
	data := communityAccessView{Roles: true, Selected: "node-owner", Columns: []accessColumn{{"node-owner", "节点负责人", "单个节点"}}}
	nodeSettings := accessRow{"维护节点资料及成员", "", []string{"负责的节点"}}
	nodePin := accessRow{"节点内置顶", "", []string{"负责的节点"}}
	patrol := accessRow{"前台巡查", "隐藏或恢复内容、关闭主题及处理举报", []string{accessUnavailable}}
	backend := accessRow{"进入管理后台", "开放范围按管理组设置", []string{accessUnavailable}}
	content := accessRow{"后台内容管理", "主题、回复、附件及举报", []string{accessUnavailable}}
	announcements := accessRow{"推送首页公告", "", []string{accessUnavailable}}
	accounts := accessRow{"管理用户与管理组", "含账号处罚", []string{accessUnavailable}}
	settings := accessRow{"管理站点设置", "", []string{accessUnavailable}}
	for _, group := range groups {
		admin := group.ID == superGroupID
		scope, caption := accessUnavailable, "站点管理组"
		switch {
		case admin, group.Patrol == "all":
			scope = "全站公开节点"
		case group.Patrol == "nodes" && group.HasPublicPatrolNodes:
			scope = "指定公开节点"
		case group.Patrol == "nodes":
			scope = "尚无可巡查节点"
		case group.ID == memberGroupID:
			caption = "基础成员身份"
		}
		data.Columns = append(data.Columns, accessColumn{"group-" + strconv.FormatInt(group.ID, 10), group.Name, caption})
		nodeSettings.Values = append(nodeSettings.Values, accessAllowed(admin))
		nodePin.Values = append(nodePin.Values, accessAllowed(admin))
		patrol.Values = append(patrol.Values, scope)
		backend.Values = append(backend.Values, accessAllowed(group.Backend))
		content.Values = append(content.Values, accessAllowed(group.Backend))
		announcements.Values = append(announcements.Values, accessAllowed(admin))
		accounts.Values = append(accounts.Values, accessAllowed(admin))
		settings.Values = append(settings.Values, accessAllowed(admin))
	}
	// Keep regular membership first, followed by the separately assigned node role.
	if len(data.Columns) > 1 && groups[0].ID == memberGroupID {
		data.Columns[0], data.Columns[1] = data.Columns[1], data.Columns[0]
		for _, row := range []accessRow{nodeSettings, nodePin, patrol, backend, content, announcements, accounts, settings} {
			row.Values[0], row.Values[1] = row.Values[1], row.Values[0]
		}
		data.Selected = data.Columns[0].Key
	}
	data.Sections = []accessSection{
		{"节点与内容", []accessRow{nodeSettings, nodePin, patrol, content, announcements}},
		{"站点管理", []accessRow{backend, accounts, settings}},
	}
	return data, nil
}
