package web

import (
	"crypto/rand"
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"nextbuf/internal/plugins/aiagents"
	md "nextbuf/internal/plugins/markdown"
)

const adminAIAgentsPath = adminPluginsPath + "/ai-agents"

func (app *web) adminAIAgents(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	ctx := r.Context()
	params := r.URL.Query()
	page := aiagents.AdminView{Settings: currentSite(r).AIAgents, Tab: params.Get("tab"), RequestKey: rand.Text()}
	page.ReplyOperators = page.Settings.ReplyOperators()
	if !slices.Contains([]string{"settings", "accounts", "compose", "jobs", "test"}, page.Tab) {
		page.Tab = "settings"
	}
	page.ModelReady = aiagents.ModelReady(page.Settings)
	page.Notice = map[string]string{
		"settings": "插件设置已保存。", "accounts": "虚拟会员已保存。", "assigned": "已更新所选账号的领域和负责节点。",
		"compose": "草稿已保存。", "jobs": "任务已提交，可在此查看执行结果。", "cancelled": "任务已取消。",
	}[params.Get("saved")]
	code := http.StatusOK
	if r.Method == http.MethodPost {
		if !parseForm(w, r) {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
		destination, err := app.updateAIAgents(r, actor, &page)
		if err == nil && destination != "" {
			seeOther(w, r, adminAIAgentsPath+destination)
			return
		}
		if err != nil && page.Error == "" {
			var rowError *pgconn.PgError
			switch {
			case errors.As(err, &rowError) && rowError.Code == "23505":
				page.Error = aiagents.ErrAccount.Error()
			case errors.Is(err, pgx.ErrNoRows):
				page.Error = aiagents.ErrJob.Error()
			case errors.Is(err, aiagents.ErrReplyOperators), errors.Is(err, aiagents.ErrAccount), errors.Is(err, aiagents.ErrJob), errors.Is(err, aiagents.ErrTarget),
				errors.Is(err, aiagents.ErrDisabled), errors.Is(err, aiagents.ErrModel), errors.Is(err, aiagents.ErrSkip):
				page.Error = err.Error()
			default:
				var modelErr *aiagents.ModelError
				if errors.As(err, &modelErr) {
					page.Error = modelErr.Error()
				} else if page.Error == "" {
					app.databaseError(w, r, err)
					return
				}
			}
		}
		if err != nil {
			code = http.StatusUnprocessableEntity
		}
	}
	var err error
	if page.Tab == "settings" {
		page.HasAPIKey, err = aiagents.APIKeyConfigured(ctx, app.store.pool, currentSite(r).AIAgents)
	}
	if page.Tab == "compose" || page.Tab == "accounts" || page.Tab == "test" {
		page.Accounts, err = aiagents.Accounts(ctx, app.store.pool)
		if err == nil {
			page.Nodes, err = aiagents.Nodes(ctx, app.store.pool)
		}
	}
	if err == nil && page.Tab == "test" && r.Method == http.MethodGet {
		page.Job.AgentID = parseAdminNodeID(params.Get("agent"))
	}
	if err == nil && page.Tab == "accounts" && (r.Method == http.MethodGet || r.PostForm.Get("action") == "assign") {
		page.Account.Enabled = true
		page.Account.Style = "concise"
		page.Account.ReplyLimit = 120
		if id := parseAdminNodeID(params.Get("account")); id > 0 {
			index := slices.IndexFunc(page.Accounts, func(account aiagents.Account) bool { return account.ID == id })
			if index < 0 {
				app.problem(w, r, http.StatusNotFound)
				return
			}
			page.Account = page.Accounts[index]
		}
	}
	if page.Tab == "accounts" {
		page.Search = strings.TrimSpace(params.Get("q"))
		page.Filter = params.Get("status")
		page.FilterAccounts()
	}
	if err == nil && page.Tab == "compose" && r.Method == http.MethodGet {
		if id := parseAdminNodeID(params.Get("job")); id > 0 {
			page.Job, err = aiagents.GetJob(ctx, app.store.pool, id)
			if errors.Is(err, pgx.ErrNoRows) {
				app.problem(w, r, http.StatusNotFound)
				return
			}
			if (page.Job.Status != "draft" || page.Job.Suggestion()) && page.Job.Body != "" {
				page.Preview = renderAIAgentDraft(page.Job)
			}
		}
	}
	if err == nil && page.Tab == "jobs" {
		if slices.Contains([]string{"suggestion", "draft", "queued", "running", "review", "published", "skipped", "failed", "cancelled"}, params.Get("status")) {
			page.Filter = params.Get("status")
		}
		page.Jobs, err = aiagents.SelectJobs(ctx, app.store.pool, page.Filter, parseAdminNodeID(params.Get("before")))
		if len(page.Jobs) > 30 {
			page.Jobs = page.Jobs[:30]
			page.Next = page.Jobs[29].ID
		}
	}
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	app.render(w, r, code, view{Kind: "admin-ai-agents", Title: "AI 虚拟会员", AdminPage: true, User: actor, AIAgents: page})
}

func (app *web) updateAIAgents(r *http.Request, actor sessionUser, page *aiagents.AdminView) (string, error) {
	ctx, pool, form := r.Context(), app.store.pool, r.PostForm
	action := form.Get("action")
	switch action {
	case "settings":
		page.Tab = "settings"
		page.Settings.Direct, page.Settings.Warm = form.Has("direct"), form.Has("warm")
		page.Settings.AutoPublish = form.Has("auto_publish")
		page.Settings.Model = strings.TrimSpace(form.Get("model"))
		page.Settings.Daily, _ = strconv.Atoi(form.Get("daily"))
		page.Settings.WarmHours, _ = strconv.Atoi(form.Get("warm_hours"))
		if form.Has("reply_operator_ids") {
			page.ReplyOperators = form.Get("reply_operator_ids")
			ids, err := aiagents.ParseReplyOperators(page.ReplyOperators)
			if err != nil {
				return "", err
			}
			page.Settings.ReplyOperatorIDs = ids
		}
		address := strings.TrimSpace(form.Get("api_url"))
		if address != "" && !aiagents.ValidAPIURL(address) {
			page.Error = "请填写有效的 HTTPS API 地址。本机可使用 HTTP。地址请省略凭据、查询参数和片段。"
			return "", aiagents.ErrModel
		}
		page.Settings.APIURL = &address
		apiKey, clearKey := strings.TrimSpace(form.Get("api_key")), form.Has("clear_api_key")
		if !aiagents.ValidAPIKey(apiKey) || apiKey != "" && (clearKey || address == "") {
			page.Error = "请填写 API 地址。密钥须为 4096 字节以内且不含空白的可打印 ASCII 字符，更新和清除请选择一项。"
			return "", aiagents.ErrModel
		}
		if page.Settings.Daily < 1 || page.Settings.Daily > 20 || page.Settings.WarmHours < 1 || page.Settings.WarmHours > 24 ||
			!validPublishText(page.Settings.Model, 150, false) {
			page.Error = "每日上限须为 1 至 20 条，无人解答等待须为 1 至 24 小时，模型名称最多 150 个字符。"
			return "", aiagents.ErrModel
		}
		if (page.Settings.Direct || page.Settings.Warm) && !aiagents.ModelReady(page.Settings) {
			page.Error = "开启自动回复时，请填写 API 地址和模型名称。"
			return "", aiagents.ErrModel
		}
		return "?tab=settings&saved=settings", aiagents.SaveSettings(ctx, pool, page.Settings, apiKey, clearKey)
	case "account":
		page.Tab = "accounts"
		account, err := parseAIAgentAccount(form)
		page.Account = account
		if err != nil {
			return "", err
		}
		id, err := aiagents.SaveAccount(ctx, pool, account)
		if errors.Is(err, pgx.ErrNoRows) {
			err = aiagents.ErrAccount
		}
		return "?tab=accounts&saved=accounts&account=" + strconv.FormatInt(id, 10), err
	case "assign":
		page.Tab = "accounts"
		var ids []int64
		for _, raw := range form["accounts"] {
			ids = append(ids, parseAdminNodeID(raw))
		}
		var assignment aiagents.Account
		err := parseAIAgentAssignment(form, &assignment)
		if err != nil || len(ids) == 0 || len(assignment.NodeIDs) == 0 || len(assignment.Specialties) == 0 {
			page.Error = "请勾选账号和负责节点，填写 1 至 16 个领域关键词，每个最多 40 字。"
			return "", aiagents.ErrAccount
		}
		return "?tab=accounts&saved=assigned", aiagents.AssignAccounts(ctx, pool, ids, assignment.NodeIDs, assignment.Specialties)
	case "inspect", "test":
		page.Tab = "test"
		return "", app.testAIAgent(r, page, action == "test")
	case "approve":
		page.Tab = "jobs"
		revision, _ := strconv.Atoi(form.Get("revision"))
		return "?tab=jobs&saved=jobs", aiagents.Approve(ctx, pool, parseAdminNodeID(form.Get("job")), revision, actor.ID)
	case "cancel":
		page.Tab = "jobs"
		return "?tab=jobs&saved=cancelled", aiagents.Cancel(ctx, pool, parseAdminNodeID(form.Get("job")))
	case "generate", "preview", "draft", "publish", "schedule":
		page.Tab = "compose"
		return app.submitAIAgent(r, actor, page, action)
	default:
		return "", aiagents.ErrJob
	}
}

func parseAIAgentAccount(form url.Values) (aiagents.Account, error) {
	a := aiagents.Account{ID: parseAdminNodeID(form.Get("account")), Username: strings.ToLower(strings.TrimSpace(form.Get("username"))),
		Name: strings.TrimSpace(form.Get("name")), Style: form.Get("style"), Enabled: form.Has("enabled")}
	a.ReplyLimit, _ = strconv.Atoi(form.Get("reply_limit"))
	if raw := strings.TrimSpace(form.Get("legacy_uid")); raw != "" {
		id := parseAdminNodeID(raw)
		if id == 0 {
			return a, aiagents.ErrAccount
		}
		a.LegacyUID = &id
	}
	if err := parseAIAgentAssignment(form, &a); err != nil {
		return a, err
	}
	if a.ID == 0 && !usernamePattern.MatchString(a.Username) || a.Name == "" || !validPublishText(a.Name, 40, false) ||
		!slices.Contains([]string{"concise", "steps", "reference"}, a.Style) || a.ReplyLimit < 30 || a.ReplyLimit > 600 {
		return a, aiagents.ErrAccount
	}
	return a, nil
}

func parseAIAgentAssignment(form url.Values, a *aiagents.Account) error {
	a.Specialties = []string{}
	a.NodeIDs = []int64{}
	for _, raw := range strings.FieldsFunc(form.Get("specialties"), func(ch rune) bool { return strings.ContainsRune(",，、\n", ch) }) {
		word := strings.TrimSpace(raw)
		if word == "" || slices.ContainsFunc(a.Specialties, func(s string) bool { return strings.EqualFold(s, word) }) {
			continue
		}
		if len(a.Specialties) >= 16 || !validPublishText(word, 40, false) {
			return aiagents.ErrAccount
		}
		a.Specialties = append(a.Specialties, word)
	}
	for _, raw := range form["node_ids"] {
		id := parseAdminNodeID(raw)
		if id == 0 || len(a.NodeIDs) >= 100 {
			return aiagents.ErrTarget
		}
		a.NodeIDs = append(a.NodeIDs, id)
	}
	slices.Sort(a.NodeIDs)
	a.NodeIDs = slices.Compact(a.NodeIDs)
	return nil
}

func (app *web) testAIAgent(r *http.Request, page *aiagents.AdminView, generate bool) error {
	form := r.PostForm
	job := aiagents.Job{AgentID: parseAdminNodeID(form.Get("agent")), TopicID: parseAdminNodeID(form.Get("topic")), Kind: "test"}
	job.Target, _ = strconv.Atoi(form.Get("target"))
	page.Job = job
	if job.TopicID == 0 || job.AgentID == 0 || job.Target < 0 || job.Target > 1<<31-1 || form.Get("target") != "" && job.Target == 0 {
		return aiagents.ErrTarget
	}
	var account aiagents.Account
	var model aiagents.ModelConnection
	ctx := r.Context()
	err := pgx.BeginTxFunc(ctx, app.store.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		var settings aiagents.Settings
		if err := tx.QueryRow(ctx, `SELECT ai_agents_settings FROM site_settings WHERE singleton FOR SHARE`).Scan(&settings); err != nil {
			return err
		}
		var err error
		account, page.Discussion, err = checkAITarget(ctx, tx, job, settings, nil)
		if err != nil || !generate {
			return err
		}
		if !settings.Enabled {
			return aiagents.ErrDisabled
		}
		model, err = aiagents.LoadModel(ctx, tx, settings)
		return err
	})
	if err != nil || !generate {
		return err
	}
	result, err := model.Generate(ctx, account, job, page.Discussion)
	page.Test = &result
	return err
}

func (app *web) submitAIAgent(r *http.Request, actor sessionUser, page *aiagents.AdminView, action string) (string, error) {
	ctx, pool, form := r.Context(), app.store.pool, r.PostForm
	job := aiagents.Job{ID: parseAdminNodeID(form.Get("job")), AgentID: parseAdminNodeID(form.Get("agent")),
		NodeID: parseAdminNodeID(form.Get("node")), TopicID: parseAdminNodeID(form.Get("topic")), Kind: "manual", Status: "draft",
		Title: strings.TrimSpace(form.Get("title")), Body: strings.TrimSpace(form.Get("body")), Brief: strings.TrimSpace(form.Get("brief"))}
	job.Target, _ = strconv.Atoi(form.Get("target"))
	job.Revision, _ = strconv.Atoi(form.Get("revision"))
	page.Job, page.RequestKey = job, form.Get("request_key")
	page.ScheduleAt = form.Get("run_at")
	if job.AgentID == 0 || (job.NodeID == 0) == (job.TopicID == 0) || job.Target < 0 || job.Target > 1<<31-1 || job.TopicID == 0 && job.Target > 0 {
		return "", aiagents.ErrTarget
	}
	valid := func(value string, limit int, multiline bool) bool {
		return value == "" || validPublishText(value, limit, multiline)
	}
	if !valid(job.Title, postTitleLimit, false) || !valid(job.Body, postBodyLimit, true) || !valid(job.Brief, 2000, true) {
		page.Error = "请检查标题、正文和写作要求的长度或字符。"
		return "", aiagents.ErrJob
	}
	if action == "generate" {
		model, account, discussion, err := readAIGeneration(ctx, pool, job)
		if err != nil {
			return "", err
		}
		draft, err := model.Generate(ctx, account, job, discussion)
		if err != nil {
			return "", err
		}
		page.Test = &draft
		if draft.Skip || !validPublishText(draft.Body, postBodyLimit, true) || job.TopicID == 0 && !validPublishText(draft.Title, postTitleLimit, false) {
			return "", aiagents.ErrSkip
		}
		if job.TopicID == 0 {
			page.Job.Title = draft.Title
		}
		page.Job.Body = draft.Body
		page.Preview = renderAIAgentDraft(page.Job)
		page.Notice = "草稿已生成，可以编辑后保存或提交发表。"
		return "", nil
	}
	if action == "preview" {
		page.Preview = renderAIAgentDraft(job)
		return "", nil
	}
	if action != "draft" && (job.Body == "" || job.TopicID == 0 && job.Title == "") {
		page.Error = "请先填写正文。发布新主题还需填写标题。"
		return "", aiagents.ErrJob
	}
	if !replySubmissionPattern.MatchString(page.RequestKey) {
		page.RequestKey = rand.Text()
		return "", aiagents.ErrJob
	}
	var due *time.Time
	if action == "schedule" {
		when, err := time.ParseInLocation(topicScheduleLayout, page.ScheduleAt, currentSite(r).Time.local(time.Now()).Location())
		if err != nil || !when.After(time.Now()) || when.After(time.Now().AddDate(1, 0, 0)) {
			page.Error = "请选择未来一年内的发表时间。"
			return "", aiagents.ErrJob
		}
		due = &when
	}
	var id int64
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		settings, err := activeAISettings(ctx, tx)
		if err != nil {
			return err
		}
		if err := lockAITarget(ctx, tx, job.TopicID, false); err != nil {
			return err
		}
		var changed bool
		id, changed, err = aiagents.SaveDraft(ctx, tx, job, actor.ID, page.RequestKey)
		if err != nil || !changed {
			return err
		}
		if _, _, err := checkAITarget(ctx, tx, job, settings, nil); err != nil || action == "draft" {
			return err
		}
		revision := job.Revision + 1
		return aiagents.Queue(ctx, tx, id, revision, due)
	})
	if action == "draft" {
		return "?tab=compose&saved=compose&job=" + strconv.FormatInt(id, 10), err
	}
	return "?tab=jobs&saved=jobs", err
}

func renderAIAgentDraft(job aiagents.Job) template.HTML {
	if job.Kind == "manual" {
		return md.RenderEditable(job.Body, false)
	}
	return md.Render(job.Body, false)
}
