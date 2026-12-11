package web

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"nextbuf/internal/forum/pagination"
	"nextbuf/internal/forum/points"
	"nextbuf/internal/forum/topics"
	"nextbuf/internal/plugins/verify"
)

const adminVerifyPath = adminPluginsPath + "/" + verify.ID

type verificationView struct {
	Settings         verify.Settings
	Input            verify.Application
	Record           verify.Record
	Records          []verify.Record
	Members          []verify.PublicMember
	Types            []verify.Badge
	Username, Filter string
	Error, Notice    string
	ApplyIssue       string
	Evidence         verify.Evidence
	AdminTab         string
	ReviewQuery      string
	ReviewPath       string
	ReviewNote       string
	RecordsPath      string
}

func (app *web) registerVerificationRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET "+verify.Path, app.verificationOverview)
	mux.HandleFunc("GET "+verify.ApplyPath, app.memberOnly(privateRoute(app.verificationApply)))
	mux.HandleFunc("POST "+verify.Path, app.memberOnly(privateRoute(app.submitVerification)))
	for _, suffix := range []string{"", "/page/{page}"} {
		mux.HandleFunc("GET "+verify.RecordsPath+suffix, app.memberOnly(privateRoute(app.memberVerificationRecords)))
		mux.HandleFunc("GET "+verify.DirectoryPath+suffix, app.verificationDirectory)
		mux.HandleFunc("GET /site/verification/directory"+suffix, func(w http.ResponseWriter, r *http.Request) {
			redirectLegacyPlugin(w, r, verify.DirectoryPath+strings.TrimPrefix(r.URL.EscapedPath(), "/site/verification/directory"))
		})
	}
	mux.HandleFunc("GET /site/verification", func(w http.ResponseWriter, r *http.Request) {
		path := verify.Path
		if r.URL.Query().Has("kind") {
			path = verify.ApplyPath
		}
		redirectLegacyPlugin(w, r, path)
	})
	mux.HandleFunc("GET /site/verification/page/{page}", func(w http.ResponseWriter, r *http.Request) {
		redirectLegacyPlugin(w, r, verify.RecordsPath+strings.TrimPrefix(r.URL.EscapedPath(), "/site/verification"))
	})
	mux.HandleFunc("POST /site/verification", func(w http.ResponseWriter, r *http.Request) {
		redirectLegacyPlugin(w, r, verify.Path)
	})
}

func (app *web) verificationOverview(w http.ResponseWriter, r *http.Request) {
	site := currentSite(r)
	if !site.Verification.Enabled {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	actor, err := app.store.session(r.Context(), r)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	data := view{Kind: "verification", Title: "身份认证中心", User: actor}
	if !app.loadVerificationStatus(w, r, &data) || !app.loadVerificationMembers(w, r, &data, 1, 4) {
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	app.renderVerification(w, r, http.StatusOK, data)
}

func (app *web) loadVerificationStatus(w http.ResponseWriter, r *http.Request, data *view) bool {
	site := currentSite(r)
	form := &data.Verification
	form.ApplyIssue = verificationApplyIssue(site, data.User)
	if data.User.ID == 0 {
		return true
	}
	record, err := verify.MemberStatus(r.Context(), app.store.pool, data.User.ID)
	if err != nil {
		app.databaseError(w, r, err)
		return false
	}
	form.Record = record
	switch record.Status {
	case "pending":
		form.ApplyIssue = "你已有一份申请正在审核中。"
	case "approved":
		form.ApplyIssue = "你的身份认证已生效。"
	}
	return true
}

func verificationApplyIssue(site siteSettings, actor sessionUser) string {
	settings := site.Verification
	switch {
	case !settings.ApplicationsOpen:
		return "社区暂时停止接收认证申请。"
	case settings.Fee != 0 && !site.Points.Enabled:
		return "认证申请费用暂时无法支付。"
	case actor.Silenced:
		return "禁言期间无法提交认证申请。"
	case actor.ID != 0 && actor.Trust < settings.MinTrust:
		return "申请需要达到信任等级 TL" + strconv.Itoa(settings.MinTrust) + "。"
	default:
		return ""
	}
}

func (app *web) renderVerification(w http.ResponseWriter, r *http.Request, status int, data view) {
	nodes, err := topics.Nodes(r.Context(), app.store.pool)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	data.Nodes = nodes
	if data.Kind == "verification" || data.Kind == "verification-apply" {
		settings := currentSite(r).Verification
		for _, kind := range []string{"personal", "organization", "official"} {
			data.Verification.Types = append(data.Verification.Types, settings.Badge(verify.Badge{Kind: kind}))
		}
	}
	app.render(w, r, status, data)
}

func (app *web) verificationDirectory(w http.ResponseWriter, r *http.Request) {
	site := currentSite(r)
	page := pluginPage(r)
	if !site.Verification.Enabled || page < 1 {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	actor, err := app.store.session(r.Context(), r)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	data := view{Kind: "verification-directory", Title: "认证会员", User: actor}
	if !app.loadVerificationMembers(w, r, &data, page, verify.PageSize) {
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	if pluginPagination(w, r, app, data.Verification.Members, page, func(m verify.PublicMember) int64 { return m.Total }, verify.PageSize, verify.DirectoryPath, &data) {
		app.renderVerification(w, r, http.StatusOK, data)
	}
}

func (app *web) loadVerificationMembers(w http.ResponseWriter, r *http.Request, data *view, page, size int64) bool {
	members, err := verify.Directory(r.Context(), app.store.pool, page, size)
	if err != nil {
		app.databaseError(w, r, err)
		return false
	}
	settings := currentSite(r).Verification
	for i := range members {
		members[i].Badge = settings.Badge(members[i].Badge)
	}
	data.Verification.Members = members
	return true
}

func isVerificationDestination(path, root string) bool {
	if path == root {
		return true
	}
	number, ok := strings.CutPrefix(path, root+"/page/")
	return ok && parseAdminNodeID(number) > 0
}

func verificationLoginDestination(raw string) bool {
	u, err := url.ParseRequestURI(raw)
	if err != nil || u.IsAbs() || u.Host != "" {
		return false
	}
	return u.Path == verify.ApplyPath || isVerificationDestination(u.Path, verify.RecordsPath)
}

func (app *web) verificationApply(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	if !currentSite(r).Verification.Enabled {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	data := view{Kind: "verification-apply", Title: "申请身份认证", User: actor}
	data.Verification.Input.Kind = verificationKind(r.URL.Query().Get("kind"))
	if app.loadVerificationStatus(w, r, &data) {
		app.renderVerification(w, r, http.StatusOK, data)
	}
}

func (app *web) memberVerificationRecords(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	if !currentSite(r).Verification.Enabled {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	data := view{Kind: "verification-records", Title: "认证记录", User: actor}
	data.Verification.Notice = map[string]string{"applied": "申请已提交。", "withdrawn": "申请已撤回。"}[r.URL.Query().Get("notice")]
	app.renderVerificationList(w, r, data, actor.ID, verify.RecordsPath, http.StatusOK)
}

func (app *web) submitVerification(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	site := currentSite(r)
	settings := site.Verification
	if !settings.Enabled {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	data := view{Kind: "verification-apply", Title: "申请身份认证", User: actor}
	form := &data.Verification
	form.Input.Kind = "personal"
	form.ApplyIssue = verificationApplyIssue(site, actor)
	if multipartUpload(r) {
		r.Body = http.MaxBytesReader(w, r.Body, 2*verify.MaxDocumentSize+(64<<10))
		if err := r.ParseMultipartForm(256 << 10); err != nil {
			form.Error = "无法读取申请表单。每张证件图片最多 5 MB。"
			app.renderVerification(w, r, http.StatusBadRequest, data)
			return
		}
		defer r.MultipartForm.RemoveAll()
	} else if !parseFormWithLimit(w, r, 48<<10) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	action := r.PostForm.Get("action")
	form.Input = readVerificationApplication(r)
	fee, feeErr := strconv.ParseInt(r.PostForm.Get("fee"), 10, 64)
	if action != "apply" && action != "withdraw" {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	if action == "apply" {
		if form.ApplyIssue != "" {
			app.problem(w, r, http.StatusForbidden)
			return
		}
		if err := readVerificationEvidence(r, &form.Input); err != nil {
			form.Error = err.Error()
		} else if !form.Input.Valid(true) {
			form.Error = "请填写认证头衔、申请说明、有效的证件号码及对应的证件图片。"
		}
		if form.Error != "" {
			form.Input.Kind = verificationKind(form.Input.Kind)
			app.renderVerification(w, r, http.StatusUnprocessableEntity, data)
			return
		}
	}
	err := pgx.BeginFunc(ctx, app.store.pool, func(tx pgx.Tx) error {
		policy, err := lockTrustPolicy(ctx, tx, actor.ID)
		if err != nil {
			return err
		}
		current, pointsEnabled, err := verify.LoadForWrite(ctx, tx)
		if err != nil {
			return err
		}
		if !current.Enabled || policy.suspended {
			return errTrustPermission
		}
		if action == "withdraw" {
			return verify.Change(ctx, tx, parseAdminNodeID(r.PostForm.Get("id")), actor.ID, action, "", verify.Badge{})
		}
		if !current.ApplicationsOpen || policy.silenced || policy.level < current.MinTrust || current.Fee != 0 && !pointsEnabled {
			return errTrustPermission
		}
		if feeErr != nil || fee != current.Fee {
			return verify.ErrFee
		}
		return verify.Create(ctx, tx, actor.ID, 0, fee, form.Input)
	})
	if err != nil {
		if errors.Is(err, verify.ErrCurrent) || errors.Is(err, verify.ErrChanged) || errors.Is(err, verify.ErrFee) || errors.Is(err, points.ErrInsufficient) {
			form.Error = err.Error()
			if action == "withdraw" {
				data.Kind, data.Title = "verification-records", "认证记录"
				app.renderVerificationList(w, r, data, actor.ID, verify.RecordsPath, http.StatusConflict)
			} else {
				if errors.Is(err, verify.ErrCurrent) && !app.loadVerificationStatus(w, r, &data) {
					return
				}
				app.renderVerification(w, r, http.StatusConflict, data)
			}
		} else {
			app.contentError(w, r, err)
		}
		return
	}
	notice := "applied"
	if action == "withdraw" {
		notice = "withdrawn"
	}
	seeOther(w, r, verify.RecordsPath+"?notice="+notice)
}

func verificationKind(kind string) string {
	switch kind {
	case "organization", "official":
		return kind
	default:
		return "personal"
	}
}

func readVerificationApplication(r *http.Request) verify.Application {
	return verify.Application{Badge: verify.Badge{Kind: r.PostForm.Get("kind"), Title: strings.TrimSpace(r.PostForm.Get("title")),
		Organization: strings.TrimSpace(r.PostForm.Get("organization"))}, Materials: strings.TrimSpace(r.PostForm.Get("materials"))}
}

func readVerificationEvidence(r *http.Request, input *verify.Application) error {
	evidence := &input.Evidence
	evidence.LegalName = strings.TrimSpace(r.PostForm.Get("legal_name"))
	evidence.DocumentNumber = strings.TrimSpace(r.PostForm.Get("document_number"))
	evidence.Contact = strings.TrimSpace(r.PostForm.Get("contact"))
	kinds := []string{"identity-front", "identity-back"}
	if input.Kind == "organization" {
		input.Organization = evidence.LegalName
		kinds = []string{"license", "authorization"}
	} else {
		input.Organization = ""
	}
	if r.MultipartForm == nil {
		return nil
	}
	for _, kind := range kinds {
		files := r.MultipartForm.File[kind]
		if len(files) == 0 {
			continue
		}
		if len(files) != 1 {
			return errors.New("每一项证件材料只能上传一张图片。")
		}
		document, err := verify.ReadDocument(kind, files[0])
		if err != nil {
			return err
		}
		evidence.Documents = append(evidence.Documents, document)
	}
	return nil
}

func (app *web) renderVerificationList(w http.ResponseWriter, r *http.Request, data view, userID int64, root string, status int) {
	page := int64(1)
	if raw := r.PathValue("page"); raw != "" {
		page = parseAdminNodeID(raw)
	}
	if page < 1 || page > 1<<40 {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	form := &data.Verification
	records, err := verify.List(r.Context(), app.store.pool, userID, form.Filter, page)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	if len(records) == 0 && page != 1 {
		if data.AdminPage {
			seeOther(w, r, verificationListPath(root, 1, form.Filter))
			return
		}
		app.problem(w, r, http.StatusNotFound)
		return
	}
	if len(records) != 0 {
		data.FeedPages = pagination.Numbered(page, (records[0].Total-1)/verify.PageSize+1, func(target int64) string {
			return verificationListPath(root, target, form.Filter)
		})
	}
	form.Records = records
	if !data.AdminPage {
		app.renderVerification(w, r, status, data)
		return
	}
	form.ReviewQuery = verificationReviewQuery(page, form.Filter).Encode()
	app.render(w, r, status, data)
}

func verificationListPath(root string, page int64, filter string) string {
	if page > 1 {
		root += "/page/" + strconv.FormatInt(page, 10)
	}
	if filter != "" {
		root += "?status=" + filter
	}
	return root
}

func verificationFilterValid(filter string) bool {
	switch filter {
	case "", "pending", "approved", "rejected", "withdrawn", "revoked":
		return true
	default:
		return false
	}
}

func verificationReviewQuery(page int64, filter string) url.Values {
	query := url.Values{}
	if page > 1 && page <= 1<<40 {
		query.Set("page", strconv.FormatInt(page, 10))
	}
	if filter != "" && verificationFilterValid(filter) {
		query.Set("status", filter)
	}
	return query
}

func (app *web) adminVerification(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	data := view{Kind: "admin-verification", Title: "身份认证", AdminPage: true, User: actor}
	form := &data.Verification
	form.Settings = currentSite(r).Verification
	form.Filter = r.URL.Query().Get("status")
	if !verificationFilterValid(form.Filter) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	if r.Method != http.MethodPost {
		if r.PathValue("page") == "" {
			form.AdminTab = r.URL.Query().Get("tab")
			switch r.URL.Query().Get("notice") {
			case "saved":
				form.AdminTab, form.Notice = "settings", "认证设置已保存。"
			case "granted":
				form.AdminTab, form.Notice = "grant", "已授予身份认证。"
			}
			if form.AdminTab == "settings" || form.AdminTab == "grant" {
				app.render(w, r, http.StatusOK, data)
				return
			}
		}
		form.AdminTab = "records"
		app.renderVerificationList(w, r, data, 0, adminVerifyPath, http.StatusOK)
		return
	}
	if !parseForm(w, r) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	switch r.PostForm.Get("action") {
	case "settings":
		form.AdminTab = "settings"
		level, levelErr := strconv.Atoi(r.PostForm.Get("min_trust"))
		fee, feeErr := strconv.ParseInt(r.PostForm.Get("fee"), 10, 64)
		if levelErr != nil || feeErr != nil || level < 0 || level > 4 || fee < 0 || fee > 1000000 {
			form.Error = "请选择有效的信任等级，并填写 0 至 1,000,000 的申请费用。"
			break
		}
		settings := verify.Settings{Enabled: r.PostForm.Has("enabled"), ApplicationsOpen: r.PostForm.Has("applications_open"), MinTrust: level, Fee: fee,
			PersonalName: strings.TrimSpace(r.PostForm.Get("personal_name")), OrganizationName: strings.TrimSpace(r.PostForm.Get("organization_name")), OfficialName: strings.TrimSpace(r.PostForm.Get("official_name")),
			ShowList: r.PostForm.Has("show_list"), HideTopic: !r.PostForm.Has("show_topic"), HideReply: !r.PostForm.Has("show_reply"), HideCard: !r.PostForm.Has("show_card"), HideAvatar: !r.PostForm.Has("show_avatar")}
		form.Settings = settings
		if !verify.TextValid(settings.PersonalName, 40, false) || !verify.TextValid(settings.OrganizationName, 40, false) || !verify.TextValid(settings.OfficialName, 40, false) {
			form.Error = "认证名称限 40 字，请填写单行文本。"
			break
		}
		if err := verify.Save(ctx, app.store.pool, settings); err != nil {
			app.databaseError(w, r, err)
			return
		}
		seeOther(w, r, adminVerifyPath+"?tab=settings&notice=saved")
		return
	case "grant":
		form.AdminTab = "grant"
		form.Input = readVerificationApplication(r)
		form.Username = strings.ToLower(strings.TrimSpace(r.PostForm.Get("username")))
		if !usernamePattern.MatchString(form.Username) || !form.Input.Valid(false) {
			form.Error = "请填写有效的用户名、认证类型和公开信息。"
			break
		}
		err := pgx.BeginFunc(ctx, app.store.pool, func(tx pgx.Tx) error {
			var userID int64
			if err := tx.QueryRow(ctx, `SELECT id FROM users WHERE username = $1 AND NOT is_bot FOR NO KEY UPDATE`, form.Username).Scan(&userID); err != nil {
				return err
			}
			return verify.Create(ctx, tx, userID, actor.ID, 0, form.Input)
		})
		if errors.Is(err, pgx.ErrNoRows) {
			form.Error = "找不到该会员。"
			break
		}
		if errors.Is(err, verify.ErrCurrent) {
			form.Error = err.Error()
			break
		}
		if err != nil {
			app.databaseError(w, r, err)
			return
		}
		seeOther(w, r, adminVerifyPath+"?tab=grant&notice=granted")
		return
	default:
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	app.render(w, r, http.StatusUnprocessableEntity, data)
}

func (app *web) reviewVerification(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	id := parseAdminNodeID(r.PathValue("id"))
	ctx := r.Context()
	record, err := verify.ReviewRecord(ctx, app.store.pool, id)
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	data := view{Kind: "admin-verification-review", Title: "审核身份认证", AdminPage: true, User: actor,
		Verification: verificationView{Record: record}}
	page := parseAdminNodeID(r.URL.Query().Get("page"))
	query := verificationReviewQuery(page, r.URL.Query().Get("status"))
	data.Verification.RecordsPath = verificationListPath(adminVerifyPath, parseAdminNodeID(query.Get("page")), query.Get("status"))
	reviewURL := url.URL{Path: adminVerifyPath + "/review/" + strconv.FormatInt(id, 10), RawQuery: query.Encode()}
	data.Verification.ReviewPath = reviewURL.String()
	data.Verification.Input.Badge = record.Badge()
	evidence, err := verify.ReviewEvidence(ctx, app.store.pool, id)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	data.Verification.Evidence = evidence
	if r.Method != http.MethodPost {
		if r.URL.Query().Get("saved") == "1" {
			data.Verification.Notice = "认证状态已更新。"
		}
		app.render(w, r, http.StatusOK, data)
		return
	}
	if !parseForm(w, r) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	action, note := r.PostForm.Get("action"), strings.TrimSpace(r.PostForm.Get("note"))
	if action != "approve" && action != "reject" && action != "revoke" {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	data.Verification.ReviewNote = note
	if r.PostForm.Has("kind") {
		data.Verification.Input.Badge = readVerificationApplication(r).Badge
	}
	if !verify.TextValid(note, 500, true) || action != "approve" && note == "" {
		data.Verification.Error = "请填写处理原因，最多 500 字。"
		app.render(w, r, http.StatusUnprocessableEntity, data)
		return
	}
	badge := record.Badge()
	if action == "approve" && r.PostForm.Has("kind") {
		badge = data.Verification.Input.Badge
		if badge.Kind != "organization" {
			badge.Organization = ""
		}
		data.Verification.Input.Badge = badge
		if !badge.Valid(60) {
			data.Verification.Error = "请选择认证类型并填写公开头衔。机构认证需要公开机构名称。"
			app.render(w, r, http.StatusUnprocessableEntity, data)
			return
		}
	}
	err = pgx.BeginFunc(ctx, app.store.pool, func(tx pgx.Tx) error {
		return verify.Change(ctx, tx, id, actor.ID, action, note, badge)
	})
	if errors.Is(err, verify.ErrChanged) {
		data.Verification.Error = err.Error()
		app.render(w, r, http.StatusConflict, data)
		return
	}
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	query.Set("saved", "1")
	reviewURL.RawQuery = query.Encode()
	seeOther(w, r, reviewURL.String())
}

func (app *web) reviewVerificationDocument(w http.ResponseWriter, r *http.Request, _ sessionUser) {
	id := parseAdminNodeID(r.PathValue("id"))
	document, err := verify.ReviewDocument(r.Context(), app.store.pool, id, r.PathValue("kind"))
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", document.MediaType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", "inline")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Length", strconv.Itoa(len(document.Content)))
	_, _ = w.Write(document.Content)
}

func (app *web) openVerificationNotification(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	id := parseAdminNodeID(r.PathValue("id"))
	err := app.store.pool.QueryRow(r.Context(), `UPDATE verification_notifications SET read_at = COALESCE(read_at, now())
		WHERE id = $1 AND user_id = $2 RETURNING id`, id, actor.ID).Scan(&id)
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	seeOther(w, r, verify.RecordsPath)
}
