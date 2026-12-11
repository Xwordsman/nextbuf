package web

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"nextbuf/internal/forum/pagination"
	"nextbuf/internal/forum/topics"
)

const badgesPath = "/badges"
const badgeFallbackPath = "/site/badges"
const badgePageSize = 25

var badgeCategories = []string{"纪念", "信任级别", "入门", "社区", "发帖"}
var badgeGrades = []adminTopicOption{{"gold", "金牌"}, {"silver", "银牌"}, {"bronze", "铜牌"}}
var badgeTitleStyles = []adminTopicOption{{"", "不可设为头衔"}, {"plain", "素雅"}, {"gold", "鎏金"}, {"rainbow", "彩虹"}, {"holographic", "全息"}}
var badgeIcons = []adminTopicOption{
	{"award", "奖章"}, {"medal", "奖牌"}, {"user", "用户"}, {"sparkles", "闪光"}, {"leaf", "叶片"}, {"user-edit", "编辑资料"},
	{"pencil", "铅笔"}, {"certificate", "证书"}, {"heart", "爱心"}, {"share", "分享"}, {"mood-smile", "笑脸"}, {"flag", "旗帜"},
	{"link", "链接"}, {"quote", "引用"}, {"file-text", "文档"}, {"book-2", "阅读"}, {"at", "提及"}, {"box", "盒子"}, {"mail", "邮件"},
	{"edit", "编辑"}, {"checkbox", "勾选"}, {"thumb-up", "点赞"}, {"cake", "蛋糕"}, {"user-plus", "邀请"}, {"eye", "访问"},
	{"arrow-back-up", "回复"}, {"file-check", "主题"},
}

type badgeRule struct {
	Key, Label string
	Threshold  string
	Secondary  string
	Maximum    int
	CanRepeat  bool
}

var badgeRules = []badgeRule{
	{Key: "manual", Label: "人工授予", CanRepeat: true},
	{Key: "trust", Label: "信任等级达标", Threshold: "最低信任等级", Maximum: 4},
	{Key: "topics", Label: "发布公开主题", Threshold: "主题数"},
	{Key: "replies", Label: "发布公开回复", Threshold: "回复数"},
	{Key: "edits", Label: "编辑自己的公开帖子", Threshold: "编辑过的帖子数"},
	{Key: "links", Label: "在公开帖子发布链接", Threshold: "含链接的帖子数"},
	{Key: "emoji", Label: "在公开帖子使用 Unicode 表情", Threshold: "含表情的帖子数"},
	{Key: "reports", Label: "提交内容举报", Threshold: "举报数"},
	{Key: "likes_given", Label: "送出有效点赞", Threshold: "送赞数"},
	{Key: "post_likes", Label: "单篇公开帖子获赞", Threshold: "单篇获赞数", CanRepeat: true},
	{Key: "topic_likes", Label: "单篇公开主题获赞", Threshold: "单篇获赞数", CanRepeat: true},
	{Key: "reply_likes", Label: "单条公开回复获赞", Threshold: "单条获赞数", CanRepeat: true},
	{Key: "liked_posts", Label: "多篇公开帖子获赞", Threshold: "获赞帖子数", Secondary: "每篇至少获赞数"},
	{Key: "mutual_likes", Label: "同时满足获赞和送赞", Threshold: "获赞帖子数", Secondary: "送赞数"},
	{Key: "visit_streak", Label: "连续访问论坛（UTC）", Threshold: "连续天数"},
	{Key: "like_days", Label: "有效送赞达标天数（UTC）", Threshold: "达标天数", Secondary: "每天至少送赞数"},
	{Key: "long_read", Label: "读完含指定回复数的公开主题", Threshold: "至少包含的公开回复数"},
	{Key: "anniversary", Label: "注册周年（周年前一年有公开发言）", Threshold: "从第几个周年起", CanRepeat: true},
	{Key: "featured", Label: "公开主题被设为精华", CanRepeat: true},
}

func findBadgeRule(key string) badgeRule {
	for _, rule := range badgeRules {
		if rule.Key == key {
			return rule
		}
	}
	return badgeRule{Label: "需要旧站对应功能"}
}

type badgeDefinition struct {
	ID, Revision, Holders, AwardCount        int64
	Name, Description, Category, Icon, Grade string
	Enabled, Builtin, Repeatable             bool
	TitleStyle, Rule                         string
	Threshold, SecondaryThreshold, SortOrder int
}

func (b badgeDefinition) AdminURL() string { return b.AdminBase() + "/awards" }
func (b badgeDefinition) AdminBase() string {
	return adminBadgesPath + "/" + strconv.FormatInt(b.ID, 10)
}
func (b badgeDefinition) RuleLabel() string { return findBadgeRule(b.Rule).Label }
func (b badgeDefinition) GradeLabel() string {
	for _, option := range badgeGrades {
		if option.Value == b.Grade {
			return option.Label
		}
	}
	return ""
}

const badgeColumns = `b.id, b.revision,
	(SELECT count(DISTINCT user_id) FROM badge_grants WHERE badge_id = b.id AND revoked_at IS NULL),
	(SELECT count(*) FROM badge_grants WHERE badge_id = b.id AND revoked_at IS NULL),
	b.name, b.description, b.category, b.icon, b.grade, b.enabled, b.builtin, b.repeatable,
	b.title_style, b.rule, b.threshold, b.secondary_threshold, b.sort_order`

func (s store) badges(ctx context.Context, public bool, search, category, status string) ([]badgeDefinition, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+badgeColumns+` FROM badges b
		WHERE (NOT $1 OR b.enabled) AND ($2 = '' OR strpos(lower(b.name || ' ' || b.description), lower($2)) > 0)
		AND ($3 = '' OR b.category = $3)
		AND CASE $4::text WHEN 'enabled' THEN b.enabled WHEN 'disabled' THEN NOT b.enabled WHEN 'unavailable' THEN b.rule = 'unavailable' ELSE true END
		ORDER BY CASE b.category WHEN '纪念' THEN 1 WHEN '信任级别' THEN 2 WHEN '入门' THEN 3 WHEN '社区' THEN 4 ELSE 5 END, b.sort_order, b.id`,
		public, search, category, status)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[badgeDefinition])
}

func (s store) badge(ctx context.Context, id int64, public bool) (badgeDefinition, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+badgeColumns+` FROM badges b WHERE b.id = $1 AND (NOT $2 OR b.enabled)`, id, public)
	if err != nil {
		return badgeDefinition{}, err
	}
	return pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[badgeDefinition])
}

type badgeGrant struct {
	ID, TopicID            int64
	Position               int
	Username, Name, Avatar string
	Operator, Reason       string
	Automatic              bool
	GrantedAt              time.Time
	RevokedAt              *time.Time
	Revoker, RevokeReason  string
}

func (s store) badgeGrants(ctx context.Context, badgeID int64, public bool, cursor int64, before bool) ([]badgeGrant, error) {
	query := `SELECT g.id, CASE WHEN access.visible THEN p.topic_id ELSE 0 END, CASE WHEN access.visible THEN p.position ELSE 0 END,
		u.username, u.display_name, COALESCE(u.avatar_key, ''), COALESCE(issuer.username, ''), g.reason, g.automatic,
		g.granted_at, g.revoked_at, COALESCE(revoker.username, ''), g.revoke_reason
		FROM badge_grants g JOIN users u ON u.id = g.user_id
		LEFT JOIN users issuer ON issuer.id = g.granted_by LEFT JOIN users revoker ON revoker.id = g.revoked_by
		LEFT JOIN posts p ON p.id = g.post_id LEFT JOIN topics t ON t.id = p.topic_id LEFT JOIN nodes n ON n.id = t.node_id
		CROSS JOIN LATERAL (SELECT (` + topics.PublicFilter + ` AND NOT p.is_hidden AND p.deleted_at IS NULL) AS visible) access
		WHERE g.badge_id = $1 AND (NOT $4 OR g.revoked_at IS NULL)`
	if before {
		query += ` AND g.id > $2 ORDER BY g.id ASC LIMIT $3`
	} else {
		query += ` AND ($2 = 0 OR g.id < $2) ORDER BY g.id DESC LIMIT $3`
	}
	rows, err := s.pool.Query(ctx, query, badgeID, cursor, badgePageSize+1, public)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[badgeGrant])
}

func badgeCursor(r *http.Request) (pagination.Request, int64, error) {
	request, err := pagination.ReadRequest(r.URL.Query())
	if err != nil || request.Cursor == "" {
		return request, 0, err
	}
	id, err := strconv.ParseUint(request.Cursor, 10, 63)
	if err == nil && id == 0 {
		err = strconv.ErrSyntax
	}
	return request, int64(id), err
}

func (app *web) badgeCatalog(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	actor, err := app.store.session(ctx, r)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	items, err := app.store.badges(ctx, true, "", "", "")
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	groups := make([]badgeCategory, 0, len(badgeCategories))
	for _, name := range badgeCategories {
		group := badgeCategory{Name: name}
		for _, b := range items {
			if b.Category == name {
				group.Items = append(group.Items, b)
			}
		}
		if len(group.Items) > 0 {
			groups = append(groups, group)
		}
	}
	nodes, err := topics.Nodes(ctx, app.store.pool)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	app.render(w, r, http.StatusOK, view{Kind: "badges", Title: "社区徽章", User: actor, Nodes: nodes, BadgeCategories: groups})
}

type badgeCategory struct {
	Name  string
	Items []badgeDefinition
}

func (app *web) badgeDetail(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := parseAdminNodeID(r.PathValue("id"))
	if id == 0 {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	badge, err := app.store.badge(ctx, id, true)
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	request, cursor, err := badgeCursor(r)
	if err != nil {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	grants, err := app.store.badgeGrants(ctx, id, true, cursor, request.Before)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	actor, err := app.store.session(ctx, r)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	nodes, err := topics.Nodes(ctx, app.store.pool)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	grants, links := pagination.Slice(grants, badgePageSize, request, currentSite(r).Links.BadgePath(id), func(item badgeGrant) string {
		return strconv.FormatInt(item.ID, 10)
	})
	app.render(w, r, http.StatusOK, view{Kind: "badge-detail", Title: badge.Name, User: actor, Nodes: nodes, Badge: badge, BadgeGrants: grants, Links: links})
}

type profileBadge struct {
	ID                                         int64
	Name, Icon, Grade, Description, TitleStyle string
	Count                                      int64
	LastAward                                  time.Time
	Selected                                   bool
}

func (b profileBadge) GradeLabel() string { return (badgeDefinition{Grade: b.Grade}).GradeLabel() }

func (s store) profileBadges(ctx context.Context, userID int64, limit *int) ([]profileBadge, error) {
	rows, err := s.pool.Query(ctx, `SELECT b.id, b.name, b.icon, b.grade, b.description, b.title_style, count(*), max(g.granted_at),
		COALESCE(bt.badge_id = b.id AND b.title_style <> '', false)
		FROM badge_grants g JOIN badges b ON b.id = g.badge_id LEFT JOIN badge_titles bt ON bt.user_id = g.user_id
		WHERE g.user_id = $1 AND g.revoked_at IS NULL AND b.enabled
		GROUP BY b.id, bt.badge_id ORDER BY CASE b.grade WHEN 'gold' THEN 1 WHEN 'silver' THEN 2 ELSE 3 END, b.sort_order, b.id LIMIT $2`, userID, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[profileBadge])
}

const badgeTitlePath = "/preferences/badge-title"

var errProfileBadgeTitle = errors.New("徽章头衔不可用")

func setMemberBadgeTitle(ctx context.Context, tx pgx.Tx, userID, badgeID int64) error {
	if badgeID == 0 {
		_, err := tx.Exec(ctx, `DELETE FROM badge_titles WHERE user_id = $1`, userID)
		return err
	}
	result, err := tx.Exec(ctx, `INSERT INTO badge_titles (user_id, badge_id)
		SELECT $1, b.id FROM badges b WHERE b.id = $2 AND b.enabled AND b.title_style <> '' AND EXISTS (
			SELECT 1 FROM badge_grants WHERE user_id = $1 AND badge_id = b.id AND revoked_at IS NULL)
		ON CONFLICT (user_id) DO UPDATE SET badge_id = EXCLUDED.badge_id`, userID, badgeID)
	if err == nil && result.RowsAffected() == 0 {
		return errProfileBadgeTitle
	}
	return err
}

func (app *web) chooseBadgeTitle(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	if !parseForm(w, r) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	raw := r.PostForm.Get("badge_id")
	id := parseAdminNodeID(raw)
	if id == 0 && raw != "0" {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	err := app.store.saveProfilePreference(ctx, actor.ID, true, true, func(tx pgx.Tx) error {
		if err := setMemberBadgeTitle(ctx, tx, actor.ID, id); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE users SET show_profile_title = true WHERE id = $1`, actor.ID)
		return err
	})
	if errors.Is(err, errProfileBadgeTitle) {
		err = errTrustPermission
	}
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	seeOther(w, r, currentSite(r).Links.UserPath(actor.Username)+"#profile-badges")
}

func validBadgeRequestKey(key string) bool {
	return len(key) == 26 && strings.IndexFunc(key, func(r rune) bool {
		return (r < 'A' || r > 'Z') && (r < '2' || r > '7')
	}) == -1
}
