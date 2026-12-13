package web

import (
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"nextbuf/internal/forum/points"
	"nextbuf/internal/plugins/oauth"
	"nextbuf/internal/plugins/pay"
)

const adminPayPath = adminPluginsPath + "/pay"

type payView struct {
	Merchants                              []pay.Merchant
	Orders                                 []pay.Order
	Order                                  pay.Order
	Merchant                               pay.Merchant
	Settings                               pay.Settings
	Overview                               pay.Overview
	Base, Issue, Key, Notice               string
	RSAPrivateKey                          string
	PointsName, RateInput                  string
	MerchantID, Shortfall                  int64
	ApplyIssue                             string
	OrdersTab, DocsTab, Cashier, ApplyOpen bool
}

type payMerchantForm struct {
	Merchant                             pay.Merchant
	PreviousRSA, PreviousRate, RateInput string
	DefaultRate, PointsName, Issue       string
	AutoApprove                          bool
}

func (data payView) ApplicationForm() payMerchantForm {
	rate := strings.TrimSuffix(data.Settings.RateText(), ".00")
	form := payMerchantForm{AutoApprove: data.Settings.AutoApprove, RateInput: rate, DefaultRate: rate, PointsName: data.PointsName}
	if data.ApplyOpen && data.Issue != "" {
		form.Merchant, form.RateInput, form.Issue = data.Merchant, data.RateInput, data.Issue
	}
	return form
}

func (data payView) EditForm(merchant pay.Merchant) payMerchantForm {
	rate := merchant.RateText()
	form := payMerchantForm{Merchant: merchant, PreviousRSA: merchant.RSAFingerprint(), PreviousRate: rate, RateInput: rate,
		DefaultRate: data.Settings.RateText(), PointsName: data.PointsName, AutoApprove: data.Settings.AutoApprove}
	if data.Issue != "" && data.Merchant.ID == merchant.ID {
		form.Merchant, form.RateInput = data.Merchant, data.RateInput
	}
	return form
}

func (app *web) registerPayRoutes(mux *http.ServeMux, origin *http.CrossOriginProtection) {
	for _, root := range []string{pay.Path, adminPayPath} {
		handler := app.memberOnly(privateRoute(app.memberPay))
		if root == adminPayPath {
			handler = app.adminOnly(privateRoute(app.adminPay))
		}
		for _, suffix := range []string{"", "/page/{page}", "/orders", "/orders/page/{page}"} {
			mux.HandleFunc("GET "+root+suffix, handler)
		}
		mux.HandleFunc("POST "+root, handler)
		mux.HandleFunc("POST "+root+"/orders", handler)
		if root == adminPayPath {
			mux.HandleFunc("POST "+root+"/page/{page}", handler)
		}
	}
	mux.HandleFunc("GET "+pay.DocsPath, app.memberOnly(privateRoute(app.memberPay)))
	for _, method := range []string{"GET", "POST"} {
		mux.HandleFunc(method+" "+pay.CashierPath+"{trade}", app.memberOnly(privateRoute(app.payCashier)))
	}
	for _, root := range []string{pay.LegacyPath, adminPluginsPath + pay.LegacyPath} {
		suffixes := []string{"", "/page/{page}", "/orders", "/orders/page/{page}"}
		if root == pay.LegacyPath {
			suffixes = append(suffixes, "/cashier/{trade}")
		}
		for _, suffix := range suffixes {
			mux.HandleFunc("GET "+root+suffix, redirectLegacyPay)
			if suffix == "" || suffix == "/orders" || suffix == "/cashier/{trade}" {
				mux.HandleFunc("POST "+root+suffix, redirectLegacyPay)
			}
		}
	}
	for _, prefix := range []string{pay.Path + "/", pay.LegacyPath + "/", "/plugins" + pay.LegacyPath + "/"} {
		for _, endpoint := range []string{"submit.php", "mapi.php", "api.php"} {
			path := prefix + endpoint
			mux.HandleFunc("GET "+path, app.payGateway)
			mux.HandleFunc("POST "+path, app.payGateway)
			// These endpoints authenticate signed orders or merchant credentials and do not use the session.
			origin.AddInsecureBypassPattern("POST " + path)
		}
	}
}

func redirectLegacyPay(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	if suffix, ok := strings.CutPrefix(path, pay.LegacyPath); ok {
		path = pay.Path + suffix
	} else {
		path = adminPayPath + strings.TrimPrefix(path, adminPluginsPath+pay.LegacyPath)
	}
	redirectLegacyPlugin(w, r, (&url.URL{Path: path}).EscapedPath())
}

func payManagementDestination(path, root string) bool {
	return pluginPagePath(path, root) || pluginPagePath(path, root+"/orders")
}

func payLoginDestination(raw string) bool {
	u, err := url.ParseRequestURI(raw)
	if err != nil || u.IsAbs() || u.Host != "" || u.EscapedPath() != u.Path {
		return false
	}
	if u.Path == pay.Path && u.RawQuery == "apply=1" {
		return true
	}
	if u.RawQuery != "" {
		return false
	}
	trade, cashier := strings.CutPrefix(u.Path, pay.CashierPath)
	return payManagementDestination(u.Path, pay.Path) || u.Path == pay.DocsPath || cashier && pay.ValidTrade(trade)
}

func payReady(site siteSettings) bool {
	return site.Open && site.Points.Enabled && site.Pay.Enabled && oauth.ValidIssuer(site.Origin)
}

func (app *web) payGateway(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	page := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
	issue := func(status int, message string) {
		if page == "submit.php" {
			app.render(w, r, status, view{Kind: "pay", Title: "开放支付", Pay: payView{Cashier: true, Issue: message}})
			return
		}
		protocolJSON(w, status, map[string]any{"code": -1, "msg": message})
	}
	site := currentSite(r)
	if !payReady(site) {
		issue(http.StatusServiceUnavailable, pay.ErrUnavailable.Error())
		return
	}
	values, ok := payGatewayValues(w, r, page == "api.php")
	if !ok {
		issue(http.StatusBadRequest, pay.ErrInvalid.Error())
		return
	}
	ctx := r.Context()
	var err error
	if page == "api.php" {
		for key, entries := range values {
			switch key {
			case "pid", "key", "act", "trade_no", "out_trade_no":
				if len(entries) == 1 && len(entries[0]) <= 256 {
					continue
				}
			}
			issue(http.StatusBadRequest, pay.ErrInvalid.Error())
			return
		}
		var result map[string]any
		result, err = pay.Lookup(ctx, app.store.pool, parseAdminNodeID(values.Get("pid")), values.Get("key"), values.Get("act"), values.Get("trade_no"), values.Get("out_trade_no"))
		if err == nil {
			protocolJSON(w, http.StatusOK, result)
			return
		}
	} else {
		var order pay.Order
		var back string
		order, back, err = pay.CreateOrder(ctx, app.store.pool, values)
		if err == nil {
			cashier := pay.CashierPath + order.Trade
			if page == "mapi.php" {
				payURL := site.Origin + cashier
				protocolJSON(w, http.StatusOK, map[string]any{"code": 1, "msg": "success", "trade_no": order.Trade, "payurl": payURL, "qrcode": payURL})
			} else {
				if back == "" {
					back = cashier
				}
				seeOther(w, r, back)
			}
			return
		}
	}
	status, message := payError(err)
	if status == http.StatusInternalServerError {
		slog.ErrorContext(ctx, "pay gateway", "route", r.Pattern, "error", err)
	} else if page != "submit.php" {
		// Older clients use the result code for business errors.
		status = http.StatusOK
	}
	issue(status, message)
}

func payGatewayValues(w http.ResponseWriter, r *http.Request, lookup bool) (url.Values, bool) {
	const limit = 16 << 10
	if len(r.URL.RawQuery) > limit {
		return nil, false
	}
	if r.Method != http.MethodPost {
		values, err := url.ParseQuery(r.URL.RawQuery)
		return values, err == nil
	}
	if !lookup && r.URL.RawQuery != "" || !parseFormWithLimit(w, r, limit) {
		return nil, false
	}
	if r.URL.RawQuery == "" {
		return r.PostForm, true
	}

	// Some EasyPay clients send the same lookup fields in both places.
	// Allow identical values across sources while rejecting conflicting or repeated fields.
	query := r.URL.Query() // ParseForm already checked the raw query for errors.
	for key, body := range r.PostForm {
		if existing, ok := query[key]; ok && (len(existing) != 1 || len(body) != 1 || existing[0] != body[0]) {
			return nil, false
		}
		query[key] = body
	}
	return query, true
}

func payError(err error) (int, string) {
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return http.StatusNotFound, "未找到订单。"
	case errors.Is(err, pay.ErrSignature), errors.Is(err, pay.ErrOwner), errors.Is(err, pay.ErrAccount):
		return http.StatusForbidden, err.Error()
	case errors.Is(err, pay.ErrInvalid), errors.Is(err, pay.ErrRate), errors.Is(err, pay.ErrLimit), errors.Is(err, pay.ErrConfiguration), errors.Is(err, pay.ErrTrust), errors.Is(err, pay.ErrTreasury):
		return http.StatusUnprocessableEntity, err.Error()
	case errors.Is(err, pay.ErrUnavailable), errors.Is(err, pay.ErrRSAConfirmation), errors.Is(err, pay.ErrConflict), errors.Is(err, pay.ErrPaid), errors.Is(err, pay.ErrClosed), errors.Is(err, pay.ErrPendingOrders), errors.Is(err, points.ErrInsufficient):
		return http.StatusConflict, err.Error()
	default:
		return http.StatusInternalServerError, "请求暂时无法处理。"
	}
}

func (app *web) payCashier(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	trade := r.PathValue("trade")
	if !payReady(currentSite(r)) || !pay.ValidTrade(trade) {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	ctx := r.Context()
	order, err := pay.Cashier(ctx, app.store.pool, trade, actor.ID)
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	data := view{Kind: "pay", Title: "开放支付收银台", User: actor, Pay: payView{
		Cashier: true, Order: order, Shortfall: max(0, order.Coins-actor.PointBalance),
	}}
	status := http.StatusOK
	if r.Method == http.MethodPost {
		if !parseForm(w, r) || r.PostForm.Get("action") != "pay" {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
		back, err := pay.Pay(ctx, app.store.pool, trade, actor.ID)
		if err == nil {
			if back == "" {
				seeOther(w, r, pay.CashierPath+trade)
				return
			}
			continueToCallback(w, r, back)
			return
		}
		status, data.Pay.Issue = payError(err)
		if status == http.StatusInternalServerError {
			app.databaseError(w, r, err)
			return
		}
	}
	app.render(w, r, status, data)
}

func (app *web) memberPay(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	if !payReady(currentSite(r)) {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	app.managePay(w, r, actor, false)
}

func (app *web) adminPay(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	app.managePay(w, r, actor, true)
}

func (app *web) managePay(w http.ResponseWriter, r *http.Request, actor sessionUser, admin bool) {
	ctx := r.Context()
	data := view{Kind: "pay", Title: "开放支付", User: actor, AdminPage: admin}
	view := &data.Pay
	site := currentSite(r)
	view.Base, view.Settings, view.PointsName = pay.Path, site.Pay, site.Points.Name
	owner := actor.ID
	if admin {
		data.Kind, view.Base, owner = "admin-pay", adminPayPath, 0
	}
	if !admin && r.URL.Path == pay.DocsPath {
		data.Title = "开放支付接入指南"
		view.DocsTab = true
		app.render(w, r, http.StatusOK, data)
		return
	}
	view.OrdersTab = strings.HasPrefix(r.URL.Path, view.Base+"/orders")
	root := view.Base
	if view.OrdersTab {
		root += "/orders"
		data.Title = "开放支付订单记录"
	} else if !admin {
		view.ApplyOpen = r.URL.Query().Get("apply") == "1"
		if actor.Silenced {
			view.ApplyIssue = pay.ErrAccount.Error()
		} else if actor.Trust < view.Settings.MinTrust {
			view.ApplyIssue = pay.ErrTrust.Error()
		}
		view.ApplyOpen = view.ApplyOpen && view.ApplyIssue == ""
	}
	page := pluginPage(r)
	if page < 1 {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	status := http.StatusOK
	if r.Method == http.MethodPost {
		if !parseFormWithLimit(w, r, 16<<10) {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
		action := r.PostForm.Get("action")
		err := app.changePay(r, actor, admin, view, action)
		if err == nil && view.Key == "" && view.RSAPrivateKey == "" {
			if admin && action == "terms" && page > 1 {
				root += "/page/" + strconv.FormatInt(page, 10)
			}
			seeOther(w, r, root+"?saved=1")
			return
		}
		if err != nil {
			if !admin && action == "save" && r.PostForm.Get("id") == "" {
				view.ApplyOpen = true
			}
			view.Key, view.RSAPrivateKey = "", ""
			if action == "save" && errors.Is(err, pay.ErrRSAConfirmation) {
				view.MerchantID = view.Merchant.ID
				view.Merchant = pay.Merchant{}
			}
			status, view.Issue = payError(err)
			if errors.Is(err, errTrustPermission) {
				status, view.Issue = http.StatusForbidden, pay.ErrAccount.Error()
			}
			if status == http.StatusInternalServerError {
				app.databaseError(w, r, err)
				return
			}
		}
	}
	if r.URL.Query().Get("saved") == "1" {
		view.Notice = "操作已保存。"
	}
	if view.OrdersTab {
		rows, err := pay.Orders(ctx, app.store.pool, owner, page)
		if err != nil {
			app.databaseError(w, r, err)
			return
		}
		view.Orders = rows
		if !pluginPagination(w, r, app, rows, page, func(o pay.Order) int64 { return o.Total }, pay.PageSize, root, &data) {
			return
		}
	} else {
		rows, err := pay.Merchants(ctx, app.store.pool, owner, page)
		if err != nil {
			app.databaseError(w, r, err)
			return
		}
		view.Merchants = rows
		if !pluginPagination(w, r, app, rows, page, func(m pay.Merchant) int64 { return m.Total }, pay.PageSize, root, &data) {
			return
		}
		if !admin {
			var err error
			view.Overview, err = pay.MemberOverview(ctx, app.store.pool, owner)
			if err != nil {
				app.databaseError(w, r, err)
				return
			}
		}
	}
	app.render(w, r, status, data)
}

func (app *web) changePay(r *http.Request, actor sessionUser, admin bool, view *payView, action string) error {
	ctx, form := r.Context(), r.PostForm
	if admin && action == "settings" && !view.OrdersTab {
		rate, validRate := pay.ParseDecimal(form.Get("rate"))
		fee, validFee := pay.ParseDecimal(form.Get("fee"))
		trust, trustErr := strconv.Atoi(form.Get("min_apply_trust_level"))
		var treasury int64
		if raw := form.Get("treasury_uid"); raw != "" && raw != "0" {
			treasury = parseAdminNodeID(raw)
			if treasury == 0 {
				return pay.ErrTreasury
			}
		}
		settings := pay.Settings{Enabled: form.Has("enabled"), Rate: rate, Fee: fee, MinTrust: trust, AutoApprove: form.Has("auto_approve"), TreasuryUID: treasury}
		if !validRate || !validFee || trustErr != nil {
			return pay.ErrInvalid
		}
		return pay.SaveSettings(ctx, app.store.pool, settings, actor.ID)
	}
	id := parseAdminNodeID(form.Get("id"))
	if view.OrdersTab != (action == "retry") || id == 0 && (action != "save" || form.Get("id") != "") {
		return pay.ErrInvalid
	}
	return pgx.BeginFunc(ctx, app.store.pool, func(tx pgx.Tx) error {
		var settings pay.Settings
		var policy trustPolicy
		if !admin {
			var err error
			settings, err = pay.LockSettings(ctx, tx)
			if err != nil {
				return err
			}
			policy, err = lockTrustPolicy(ctx, tx, actor.ID)
			if err != nil {
				return err
			}
			if policy.suspended || policy.silenced {
				return errTrustPermission
			}
		}
		var err error
		switch {
		case action == "retry":
			err = pay.RetryNotification(ctx, tx, id, actor.ID, admin)
		case !admin && action == "save":
			view.RateInput = strings.TrimSpace(form.Get("rate"))
			rate, validRate := optionalPayDecimal(view.RateInput)
			view.Merchant = pay.Merchant{ID: id, Name: strings.TrimSpace(form.Get("name")), Website: strings.TrimSpace(form.Get("website")),
				NotifyURL: strings.TrimSpace(form.Get("notify_url")), ReturnURL: strings.TrimSpace(form.Get("return_url")), PublicKey: strings.TrimSpace(form.Get("rsa_key")),
				Description: strings.TrimSpace(strings.ReplaceAll(form.Get("description"), "\r\n", "\n")), Currency: strings.TrimSpace(form.Get("currency")), Rate: rate}
			if !validRate || rate != nil && (*rate < 1 || *rate > pay.MaxRate) {
				return pay.ErrRate
			}
			updateRate := form.Has("rate") && (!form.Has("previous_rate") || view.RateInput != form.Get("previous_rate"))
			view.MerchantID, view.Key, err = pay.SaveMerchant(ctx, tx, actor.ID, policy.level, view.Merchant, settings, form.Get("previous_rsa"), updateRate, form.Has("return_url"))
		case !admin && action == "generate-rsa":
			view.MerchantID = id
			view.RSAPrivateKey, err = pay.GenerateMerchantRSA(ctx, tx, id, actor.ID, form.Get("replace_rsa"))
		case admin && action == "terms":
			rate, okRate := optionalPayDecimal(form.Get("rate"))
			fee, okFee := optionalPayDecimal(form.Get("fee"))
			if !okRate || !okFee {
				return pay.ErrInvalid
			}
			_, err = pay.ChangeMerchant(ctx, tx, actor.ID, id, action, admin, rate, fee, "")
		default:
			view.MerchantID = id
			view.Key, err = pay.ChangeMerchant(ctx, tx, actor.ID, id, action, admin, nil, nil, strings.TrimSpace(form.Get("reject_reason")))
		}
		if err != nil {
			return err
		}
		return pay.Event(ctx, tx, "epay_"+action, actor.ID)
	})
}

func optionalPayDecimal(raw string) (*int64, bool) {
	if raw == "" {
		return nil, true
	}
	value, ok := pay.ParseDecimal(raw)
	return &value, ok
}
