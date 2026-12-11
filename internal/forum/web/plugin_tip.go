package web

import (
	"crypto/rand"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"nextbuf/internal/forum/pagination"
	"nextbuf/internal/forum/points"
	"nextbuf/internal/plugins/blackhouse"
	"nextbuf/internal/plugins/tip"
)

const adminTipPath = adminPluginsPath + "/" + tip.ID
const tipFragment = "text/vnd.nextbuf.tip+html"
const tipSuccessMessage = "打赏成功。"

type tipView struct {
	Settings               tip.Settings
	Input                  tip.Request
	Target                 tip.Target
	Record                 tip.Record
	Records                []tip.Record
	Totals                 map[int]int64
	PostURL, ActionURL     string
	Error, Notice, Presets string
	Dialog                 bool
}

type tipTotalBadge struct {
	Position int
	Amount   int64
	Currency string
}

func (data tipView) Badge(position int, currency string) tipTotalBadge {
	return tipTotalBadge{Position: position, Amount: data.Totals[position], Currency: currency}
}

func (data view) ShowTipTotals() bool {
	return data.Site.Tip.Enabled && data.Site.Points.Enabled && !data.Topic.Hidden && !data.Topic.Deleted
}

func (data view) CanOpenTipDialog() bool {
	return data.ShowTipTotals() && data.User.ID != 0 && !data.User.Silenced &&
		(!data.Site.Tip.DisableTopic || !data.Site.Tip.DisableReply)
}

func (app *web) loadThreadTipTotals(r *http.Request, data *view, includeOpening bool) error {
	if !data.ShowTipTotals() {
		return nil
	}
	positions := make([]int, 0, len(data.Posts)+1)
	if includeOpening {
		positions = append(positions, 1)
	}
	for _, post := range data.Posts {
		if post.Position > 1 && !post.ContextOnly && !post.Hidden && !post.Deleted && !post.Destroyed && !post.Blocked && post.AuthorRestriction == "" {
			positions = append(positions, post.Position)
		}
	}
	if len(positions) == 0 {
		return nil
	}
	var err error
	data.Tip.Totals, err = tip.ReceivedTotals(r.Context(), app.store.pool, data.Topic.ID, positions)
	return err
}

func tipPath(topicID int64, position int) string {
	return topicActionPath(topicID) + "/tip/" + strconv.Itoa(position)
}

func tipDestination(path string) bool {
	topic, position, ok := strings.Cut(strings.TrimPrefix(path, topicRoutePrefix), "/tip/")
	return ok && strings.HasPrefix(path, topicRoutePrefix) && parseAdminNodeID(topic) > 0 && parseAdminNodeID(position) > 0
}

func (app *web) memberTip(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	site := currentSite(r)
	if !site.Tip.Enabled || !site.Points.Enabled {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	position, err := strconv.ParseInt(r.PathValue("position"), 10, 32)
	if err != nil || position < 1 || !site.Tip.Allows(int(position)) {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	topicID, ok := app.routeTopic(w, r, actor)
	if !ok {
		return
	}
	ctx := r.Context()
	target, err := tip.FindTarget(ctx, app.store.pool, topicID, int(position))
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	if actor.Silenced || actor.ID == target.RecipientID {
		app.problem(w, r, http.StatusForbidden)
		return
	}
	data := view{Kind: "tip", Title: "打赏", Site: site, User: actor, NoIndex: true}
	form := &data.Tip
	form.Dialog = r.Header.Get("Accept") == tipFragment
	w.Header().Add("Vary", "Accept")
	renderTip := func(status int) {
		if form.Dialog {
			w.Header().Set("Content-Type", tipFragment+"; charset=utf-8")
			renderPage(w, r, status, "tip-fragment", data)
			return
		}
		app.render(w, r, status, data)
	}
	form.Settings, form.Target = site.Tip, target
	form.PostURL = site.Links.ReplyLocation(topicID, int(position))
	form.ActionURL = tipPath(topicID, int(position))
	form.Input = tip.Request{Key: rand.Text(), FeePercent: site.Tip.FeePercent}
	if r.Method != http.MethodPost {
		renderTip(http.StatusOK)
		return
	}
	if !parseForm(w, r) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	amount, amountErr := strconv.ParseInt(r.PostForm.Get("amount"), 10, 64)
	percent, feeErr := strconv.ParseInt(r.PostForm.Get("fee_percent"), 10, 64)
	note := normalizePostBody(r.PostForm.Get("note"))
	if note == "" && slices.Contains(site.Tip.QuickMessages, r.PostForm.Get("quick_message")) {
		note = r.PostForm.Get("quick_message")
	}
	input := tip.Request{Key: r.PostForm.Get("request_key"), Note: note,
		Amount: amount, FeePercent: percent, Anonymous: r.PostForm.Has("anonymous")}
	form.Input.Amount, form.Input.Anonymous, form.Input.Note = amount, input.Anonymous, input.Note
	if input.ValidKey() {
		form.Input.Key = input.Key
	}
	if !input.ValidKey() || !validPublishText(input.Note, 300, true) || amountErr != nil || amount < 1 || amount > 1000000 || feeErr != nil || percent < 0 || percent > 99 {
		form.Error = "请填写有效的打赏金额，留言最多 300 字。"
		renderTip(http.StatusUnprocessableEntity)
		return
	}
	err = pgx.BeginFunc(ctx, app.store.pool, func(tx pgx.Tx) error {
		topic, err := lockTopic(ctx, tx, topicID)
		if err != nil {
			return err
		}
		if topic.hidden {
			return pgx.ErrNoRows
		}
		var postID, authorID int64
		if err := tx.QueryRow(ctx, `SELECT id, author_id FROM posts WHERE topic_id = $1 AND position = $2
			AND NOT is_hidden AND deleted_at IS NULL AND destroyed_at IS NULL`, topicID, position).Scan(&postID, &authorID); err != nil {
			return err
		}
		if postID != target.PostID || authorID != target.RecipientID {
			return pgx.ErrNoRows
		}
		if err := points.LockUsers(ctx, tx, actor.ID, authorID); err != nil {
			return err
		}
		policy, err := lockTrustPolicy(ctx, tx, actor.ID)
		if err != nil {
			return err
		}
		var available bool
		if err := tx.QueryRow(ctx, `SELECT NOT u.is_bot AND NOT `+blackhouse.RestrictedContent+` AND NOT EXISTS (
			SELECT 1 FROM user_blocks WHERE (user_id, blocked_id) IN (($1, $2), ($2, $1))) FROM users u WHERE u.id = $2`, actor.ID, authorID).
			Scan(&available); err != nil {
			return err
		}
		if !available || policy.suspended || policy.silenced || actor.ID == authorID {
			return errTrustPermission
		}
		settings, enabled, err := tip.LoadForWrite(ctx, tx)
		if err != nil {
			return err
		}
		form.Settings, form.Input.FeePercent = settings, settings.FeePercent
		sendErr := tip.Send(ctx, tx, target, actor.ID, input, settings, enabled)
		if form.Dialog && (sendErr == nil || errors.Is(sendErr, points.ErrInsufficient)) {
			if err := tx.QueryRow(ctx, `SELECT copper_balance FROM users WHERE id = $1`, actor.ID).Scan(&data.User.PointBalance); err != nil {
				return err
			}
		}
		if form.Dialog && sendErr == nil {
			form.Totals, sendErr = tip.ReceivedTotals(ctx, tx, topicID, []int{target.Position})
		}
		return sendErr
	})
	if err != nil {
		if errors.Is(err, tip.ErrChanged) || errors.Is(err, tip.ErrKey) || errors.Is(err, points.ErrInsufficient) {
			form.Error = err.Error()
			renderTip(http.StatusConflict)
		} else {
			app.contentError(w, r, err)
		}
		return
	}
	if form.Dialog {
		form.Notice = tipSuccessMessage
		renderTip(http.StatusOK)
		return
	}
	setActivitySuccess(w, r, site.Links.TopicPath(topicID), actor.ID, "tip")
	seeOther(w, r, form.PostURL)
}

func (app *web) tipReceipt(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	record, err := tip.Receipt(r.Context(), app.store.pool, parseAdminNodeID(r.PathValue("id")), actor.ID)
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	form := tipView{Record: record}
	if record.Public {
		form.PostURL = currentSite(r).Links.ReplyLocation(record.TopicID, record.Position)
	}
	app.render(w, r, http.StatusOK, view{Kind: "tip-receipt", Title: "收到打赏", User: actor, NoIndex: true, Tip: form})
}

func (app *web) adminTip(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	data := view{Kind: "admin-tip", Title: "打赏设置", AdminPage: true, User: actor}
	form := &data.Tip
	form.Settings = currentSite(r).Tip
	var presets []string
	for _, preset := range form.Settings.Presets {
		presets = append(presets, strconv.FormatInt(preset, 10))
	}
	form.Presets = strings.Join(presets, ", ")
	status := http.StatusOK
	if r.Method == http.MethodPost {
		if !parseForm(w, r) {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
		form.Presets = r.PostForm.Get("presets")
		settings := tip.Settings{Enabled: r.PostForm.Has("enabled"), DisableTopic: !r.PostForm.Has("allow_topic"), DisableReply: !r.PostForm.Has("allow_reply"),
			DisableAnonymous: !r.PostForm.Has("allow_anonymous")}
		for _, raw := range strings.Split(r.PostForm.Get("quick_messages"), "\n") {
			if message := strings.TrimSpace(raw); message != "" {
				settings.QuickMessages = append(settings.QuickMessages, message)
			}
		}
		var minErr, maxErr, feeErr error
		settings.Minimum, minErr = strconv.ParseInt(r.PostForm.Get("minimum"), 10, 64)
		settings.Maximum, maxErr = strconv.ParseInt(r.PostForm.Get("maximum"), 10, 64)
		settings.FeePercent, feeErr = strconv.ParseInt(r.PostForm.Get("fee_percent"), 10, 64)
		for _, raw := range strings.FieldsFunc(form.Presets, func(r rune) bool { return slices.Contains([]rune{',', '，', ' ', '\t'}, r) }) {
			preset, err := strconv.ParseInt(raw, 10, 64)
			if err != nil {
				preset = 0
			}
			settings.Presets = append(settings.Presets, preset)
		}
		form.Settings = settings
		if minErr != nil || maxErr != nil || feeErr != nil || !settings.Valid() {
			status = http.StatusUnprocessableEntity
			form.Error = "请检查金额区间和抽成。快捷金额最多 12 个且各不相同，快捷留言最多 20 条，每条最多 300 字。"
		} else {
			if err := tip.Save(r.Context(), app.store.pool, settings); err != nil {
				app.databaseError(w, r, err)
				return
			}
			seeOther(w, r, adminTipPath+"?saved=1")
			return
		}
	}
	if r.URL.Query().Get("saved") == "1" {
		form.Notice = "打赏设置已保存。"
	}
	page := int64(1)
	if raw := r.PathValue("page"); raw != "" {
		page = parseAdminNodeID(raw)
	}
	if page < 1 || page > 1<<40 {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	records, err := tip.History(r.Context(), app.store.pool, page)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	if len(records) == 0 && page != 1 {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	form.Records = records
	if len(records) != 0 {
		data.FeedPages = pagination.Numbered(page, (records[0].Total-1)/tip.PageSize+1, func(target int64) string {
			if target == 1 {
				return adminTipPath
			}
			return adminTipPath + "/page/" + strconv.FormatInt(target, 10)
		})
	}
	app.render(w, r, status, data)
}
