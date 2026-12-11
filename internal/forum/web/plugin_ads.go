package web

import (
	"bytes"
	"crypto/rand"
	"errors"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"nextbuf/internal/forum/pagination"
	"nextbuf/internal/forum/points"
	"nextbuf/internal/plugins/ads"
	"nextbuf/internal/plugins/pay"
)

const (
	adminAdsPath        = adminPluginsPath + "/ads"
	adminAdPaymentsPath = adminAdsPath + "/payments"
	mineAdsPath         = ads.MinePath + "/ads"
	minePartnersPath    = ads.MinePath + "/partners"
	mineOrdersPath      = ads.MinePath + "/orders"
)

type adsView struct {
	Settings                            ads.Settings
	Catalog                             ads.Catalog
	Products                            []ads.Product
	Product                             ads.Product
	Campaign                            ads.Campaign
	Campaigns                           []ads.Campaign
	Payment                             ads.Payment
	Payments                            []ads.Payment
	Creative                            ads.Creative
	Sidebar                             []ads.Ad
	TopicAd                             *ads.Ad
	Feed                                map[int]*ads.Ad
	Partners                            map[string]bool
	Directory                           ads.PartnerDirectory
	PartnerFilters                      []partnerFilter
	PartnerCategory, PartnerSearch      string
	Filter, Issue, Notice, Start, Owner string
	MineTab, OrderFrom                  string
	RequestKey                          string
	Months                              int
	EditOpen                            bool
}

type partnerFilter struct {
	Name, URL string
	Count     int64
	Selected  bool
}

type adImageGroup struct {
	Items  []ads.Ad
	Kind   string
	Rotate bool
}

func (v adsView) Terms() []ads.Term {
	return v.Settings.Terms(v.Product.Kind)
}

func (v adsView) SelectedTerm() ads.Term {
	term, _ := v.Settings.Quote(v.Product.Kind, v.Months)
	return term
}

func (v adsView) SidebarKind(kind string) []ads.Ad {
	var items []ads.Ad
	for _, item := range v.Sidebar {
		if item.Kind == kind {
			items = append(items, item)
		}
	}
	return items
}

func (v adsView) ImageGroup(items []ads.Ad, kind string) adImageGroup {
	return adImageGroup{Items: items, Kind: kind, Rotate: v.Settings.Rotate}
}

func (app *web) registerAdsRoutes(mux *http.ServeMux) {
	landing := app.memberOnly(privateRoute(app.adsLanding))
	mux.HandleFunc("GET "+ads.Path, func(w http.ResponseWriter, r *http.Request) {
		if !currentSite(r).Ads.Enabled {
			app.problem(w, r, http.StatusNotFound)
			return
		}
		landing(w, r)
	})
	mux.HandleFunc("GET "+ads.PartnersPath, app.adsPartnersPage)
	mux.HandleFunc("GET "+ads.PartnersPath+"/page/{page}", app.adsPartnersPage)
	member := app.memberOnly(privateRoute(app.memberAds))
	for _, path := range []string{ads.MinePath, ads.MinePath + "/page/{page}", ads.MinePath + "/order/{id}", ads.ApplyPath} {
		mux.HandleFunc("GET "+path, member)
	}
	for _, path := range []string{mineAdsPath, minePartnersPath, mineOrdersPath} {
		mux.HandleFunc("GET "+path, member)
		mux.HandleFunc("GET "+path+"/page/{page}", member)
	}
	for _, path := range []string{ads.MinePath + "/order/{id}", ads.ApplyPath} {
		mux.HandleFunc("POST "+path, member)
	}
	for _, path := range []string{adminAdsPath, adminAdsPath + "/page/{page}", adminAdsPath + "/order/{id}", adminAdsPath + "/settings", adminAdsPath + "/new"} {
		mux.HandleFunc("GET "+path, app.adminOnly(privateRoute(app.adminAds)))
	}
	for _, path := range []string{adminAdsPath + "/order/{id}", adminAdsPath + "/settings", adminAdsPath + "/new"} {
		mux.HandleFunc("POST "+path, app.adminOnly(privateRoute(app.adminAds)))
	}
	for _, admin := range []bool{false, true} {
		path := ads.PaymentsPath
		handler := privateRoute(func(w http.ResponseWriter, r *http.Request, actor sessionUser) {
			app.adPayments(w, r, actor, admin)
		})
		guarded := app.memberOnly(handler)
		if admin {
			path = adminAdPaymentsPath
			guarded = app.adminOnly(handler)
		}
		for _, suffix := range []string{"", "/page/{page}", "/{payment}"} {
			mux.HandleFunc("GET "+path+suffix, guarded)
		}
		mux.HandleFunc("POST "+path+"/{payment}", guarded)
	}
	mux.HandleFunc("GET "+ads.Path+"/media/{id}", app.adMedia)
	mux.HandleFunc("GET "+ads.Path+"/media/{id}/{slot}", app.adMedia)
	mux.HandleFunc("GET "+ads.Path+"/out/{placement}/{id}", app.adInteraction(true))
	mux.HandleFunc("POST "+ads.Path+"/click/{placement}/{id}", app.adInteraction(true))
	mux.HandleFunc("POST "+ads.Path+"/impression/{placement}/{id}", app.adInteraction(false))
}

func adsDestination(path, root string) bool {
	if root == ads.MinePath {
		for _, tab := range []string{mineAdsPath, minePartnersPath, mineOrdersPath} {
			if path == tab || adPagePath(path, tab) {
				return true
			}
		}
	}
	if path == root || root == ads.MinePath && path == ads.ApplyPath || root == adminAdsPath && (path == root+"/new" || path == root+"/settings") {
		return true
	}
	for _, prefix := range []string{"/page/", "/order/"} {
		if id, ok := strings.CutPrefix(path, root+prefix); ok {
			return parseAdminNodeID(id) > 0
		}
	}
	if path == root+"/payments" {
		return true
	}
	if rest, ok := strings.CutPrefix(path, root+"/payments/"); ok {
		return parseAdminNodeID(strings.TrimPrefix(rest, "page/")) > 0
	}
	return false
}

func adPagePath(path, base string) bool {
	number, found := strings.CutPrefix(path, base+"/page/")
	return found && parseAdminNodeID(number) > 0
}

func (app *web) adsLanding(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	site := currentSite(r)
	app.render(w, r, http.StatusOK, view{
		Kind: "ads", Title: "投放推广", User: actor,
		Ads: adsView{Catalog: site.Ads.Catalog(actor.Silenced, site.Points.Enabled, site.Points.Name), Settings: site.Ads},
	})
}

func (app *web) adsPartnersPage(w http.ResponseWriter, r *http.Request) {
	site := currentSite(r)
	page := pluginPage(r)
	if !site.Ads.Enabled || page < 1 {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	actor, err := app.store.session(r.Context(), r)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	query := r.URL.Query()
	category := query.Get("category")
	if !ads.ValidPartnerCategory(category) {
		category = ""
	}
	search := ads.PartnerSearch(query.Get("q"))
	directory, err := ads.Partners(r.Context(), app.store.pool, page, category, search)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	if page > 1 && len(directory.Entries) == 0 {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	filters := []partnerFilter{{Name: "全部", URL: partnerDirectoryURL(1, "", search), Count: directory.Total, Selected: category == ""}}
	for _, item := range ads.PartnerCategories() {
		count := directory.Counts[item.Key]
		if item.Key == "other" && count == 0 && category != item.Key {
			continue
		}
		filters = append(filters, partnerFilter{Name: item.Name, URL: partnerDirectoryURL(1, item.Key, search), Count: count, Selected: category == item.Key})
	}
	data := view{Kind: "ads-partners", Title: "合作伙伴", User: actor, Ads: adsView{
		Directory: directory, PartnerFilters: filters, PartnerCategory: category, PartnerSearch: search,
		Catalog: site.Ads.Catalog(actor.Silenced, site.Points.Enabled, site.Points.Name),
	}}
	total := directory.Total
	if category != "" {
		total = directory.Counts[category]
	}
	data.FeedPages = pagination.Numbered(page, (total+ads.PageSize-1)/ads.PageSize, func(number int64) string {
		return partnerDirectoryURL(number, category, search)
	})
	app.render(w, r, http.StatusOK, data)
}

func partnerDirectoryURL(page int64, category, search string) string {
	path := ads.PartnersPath
	if page > 1 {
		path += "/page/" + strconv.FormatInt(page, 10)
	}
	params := url.Values{}
	if category != "" {
		params.Set("category", category)
	}
	if search != "" {
		params.Set("q", search)
	}
	if len(params) > 0 {
		return path + "?" + params.Encode()
	}
	return path
}

func adTotal(c ads.Campaign) int64 { return c.Total }

func (app *web) memberAds(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	site := currentSite(r)
	if !site.Ads.Enabled {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	data := view{Kind: "ads-mine", Title: "我的推广", User: actor, Ads: adsView{Settings: site.Ads}}
	data.Ads.Notice = map[string]string{"submitted": "申请已提交，等待素材审核。", "paid": "支付成功，等待素材审核。", "pay": "付款已处理，请查看订单状态。", "edit": "素材已更新。"}[r.URL.Query().Get("notice")]
	if r.URL.Path == ads.ApplyPath {
		if !site.Ads.SelfServe || actor.Silenced {
			app.problem(w, r, http.StatusForbidden)
			return
		}
		kind := r.URL.Query().Get("kind")
		for _, offer := range site.Ads.Offers() {
			if offer.Kind == kind {
				data.Ads.Product = offer
				break
			}
		}
		if data.Ads.Product.Kind == "" {
			seeOther(w, r, ads.Path)
			return
		}
		if site.Ads.PaymentMode == ads.PayPoints && !site.Points.Enabled && !site.Ads.HasFreeTerm(kind) {
			seeOther(w, r, ads.Path)
			return
		}
		data.Kind = "ads-apply"
		data.Ads.RequestKey = rand.Text()
		data.Title = map[string]string{"partner": "申请成为合作伙伴", "banner": "申请图片广告", "text": "申请文字广告", "feed": "申请信息流广告"}[kind]
		data.Ads.Months = data.Ads.Product.Months
		if site.Ads.PaymentMode == ads.PayPoints && !site.Points.Enabled {
			for _, term := range data.Ads.Terms() {
				if term.Price == 0 {
					data.Ads.Months = term.Months
					break
				}
			}
		}
		if r.Method == http.MethodPost {
			app.submitAd(w, r, data, false)
			return
		}
	} else if raw := r.PathValue("id"); raw != "" {
		data.Kind, data.Title = "ads-order", "推广订单"
		if !app.loadAdOrder(w, r, &data, actor.ID) {
			return
		}
		data.Ads.MineTab = "orders"
		from := r.URL.Query().Get("from")
		partner := data.Ads.Campaign.Kind == "partner"
		if from == "partners" && partner || from == "ads" && !partner {
			data.Ads.MineTab, data.Ads.OrderFrom = from, from
		}
		data.Ads.EditOpen = r.URL.Query().Get("edit") == "1"
		if r.Method == http.MethodPost {
			app.changeAd(w, r, data, false)
			return
		}
	} else if !app.loadMemberPromotions(w, r, &data) {
		return
	}
	app.render(w, r, http.StatusOK, data)
}

func (app *web) loadMemberPromotions(w http.ResponseWriter, r *http.Request, data *view) bool {
	page := pluginPage(r)
	if page < 1 {
		app.problem(w, r, http.StatusNotFound)
		return false
	}
	path := r.URL.Path
	if adPagePath(path, ads.MinePath) {
		destination := mineOrdersPath
		if page > 1 {
			destination += "/page/" + strconv.FormatInt(page, 10)
		}
		seeOther(w, r, destination)
		return false
	}
	if path == mineOrdersPath || adPagePath(path, mineOrdersPath) {
		data.Ads.MineTab = "orders"
		return app.loadAdList(w, r, data, data.User.ID, mineOrdersPath)
	}
	if path == mineAdsPath {
		seeOther(w, r, ads.MinePath)
		return false
	}
	root, tab := mineAdsPath, "ads"
	if path == minePartnersPath || adPagePath(path, minePartnersPath) {
		root, tab = minePartnersPath, "partners"
	}
	data.Ads.MineTab = tab
	site := currentSite(r)
	data.Ads.Catalog = site.Ads.Catalog(data.User.Silenced, site.Points.Enabled, site.Points.Name)
	items, err := ads.MemberPromotions(r.Context(), app.store.pool, data.User.ID, page, tab == "partners")
	if err != nil {
		app.databaseError(w, r, err)
		return false
	}
	data.Ads.Campaigns = items
	return pluginPagination(w, r, app, items, page, adTotal, ads.PageSize, root, data)
}

func (app *web) adminAds(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	site := currentSite(r)
	data := view{Kind: "admin-ads", Title: "广告推广", User: actor, AdminPage: true, Ads: adsView{Settings: site.Ads, Products: site.Ads.Products()}}
	data.Ads.Notice = map[string]string{"settings": "投放设置已保存。", "scheduled": "广告已排期。", "updated": "订单已更新。", "confirm_payment": "收款已确认，请查看订单状态。", "confirm_refund": "退款已确认。"}[r.URL.Query().Get("notice")]
	switch {
	case r.URL.Path == adminAdsPath+"/settings":
		data.Ads.Filter = "settings"
		if r.Method == http.MethodPost {
			if !parseForm(w, r) {
				app.problem(w, r, http.StatusBadRequest)
				return
			}
			data.Ads.Settings = parseAdsSettings(r.PostForm)
			err := app.adWrite(r, actor, true, 0, func(tx pgx.Tx) error { return ads.SaveSettings(r.Context(), tx, actor.ID, data.Ads.Settings) })
			if err == nil {
				seeOther(w, r, adminAdsPath+"/settings?notice=settings")
				return
			}
			app.adError(w, r, data, err)
			return
		}
	case r.URL.Path == adminAdsPath+"/new":
		if !site.Ads.Enabled {
			app.problem(w, r, http.StatusNotFound)
			return
		}
		data.Ads.Filter = "new"
		if r.Method == http.MethodPost {
			app.submitAd(w, r, data, true)
			return
		}
	case r.PathValue("id") != "":
		data.Ads.Filter = "order"
		if !app.loadAdOrder(w, r, &data, 0) {
			return
		}
		if r.Method == http.MethodPost {
			app.changeAd(w, r, data, true)
			return
		}
	default:
		data.Ads.Filter = r.URL.Query().Get("status")
		if !app.loadAdList(w, r, &data, 0, adminAdsPath) {
			return
		}
	}
	app.render(w, r, http.StatusOK, data)
}

func (app *web) loadAdList(w http.ResponseWriter, r *http.Request, data *view, owner int64, path string) bool {
	page := pluginPage(r)
	filter := data.Ads.Filter
	if filter == "approved" {
		filter = "awaiting_payment"
		data.Ads.Filter = filter
	}
	if page < 1 {
		app.problem(w, r, http.StatusNotFound)
		return false
	}
	switch filter {
	case "", "review", "awaiting_payment", "rejected", "live", "paused", "refund_pending", "refunded", "retired":
	default:
		app.problem(w, r, http.StatusNotFound)
		return false
	}
	items, err := ads.List(r.Context(), app.store.pool, owner, page, filter)
	if err != nil {
		app.databaseError(w, r, err)
		return false
	}
	data.Ads.Campaigns = items
	if !pluginPagination(w, r, app, items, page, adTotal, ads.PageSize, path, data) {
		return false
	}
	if filter != "" {
		for i := range data.FeedPages {
			if data.FeedPages[i].URL != "" {
				data.FeedPages[i].URL += "?status=" + url.QueryEscape(filter)
			}
		}
	}
	return true
}

func (app *web) loadAdOrder(w http.ResponseWriter, r *http.Request, data *view, owner int64) bool {
	id := parseAdminNodeID(r.PathValue("id"))
	c, err := ads.Get(r.Context(), app.store.pool, id, owner)
	if err != nil {
		app.adError(w, r, *data, err)
		return false
	}
	data.Ads.Campaign = c
	data.Ads.Creative = c.Current()
	return true
}

func (app *web) adWrite(r *http.Request, actor sessionUser, admin bool, balanceOwner int64, write func(pgx.Tx) error) error {
	ctx := r.Context()
	return pgx.BeginFunc(ctx, app.store.pool, func(tx pgx.Tx) error {
		if balanceOwner != 0 && balanceOwner != actor.ID {
			if err := points.LockUsers(ctx, tx, actor.ID, balanceOwner); err != nil {
				return err
			}
		}
		policy, err := lockTrustPolicy(ctx, tx, actor.ID)
		if err != nil {
			return err
		}
		if policy.suspended || (admin && !policy.isAdmin) || (!admin && policy.silenced) {
			return errTrustPermission
		}
		return write(tx)
	})
}

func (app *web) submitAd(w http.ResponseWriter, r *http.Request, data view, admin bool) {
	if err := parseAdForm(w, r, admin || data.Ads.Product.Kind == "feed"); err != nil {
		app.adError(w, r, data, err)
		return
	}
	defer r.MultipartForm.RemoveAll()
	if admin {
		data.Ads.Product = currentSite(r).Ads.Product(r.PostForm.Get("kind"))
	}
	c, creativeErr := readAdCreative(r, data.Ads.Product.Kind)
	data.Ads.Creative = c
	var quotedTerm, key string
	if admin {
		data.Ads.Owner = strings.ToLower(strings.TrimSpace(r.PostForm.Get("owner")))
		data.Ads.Months, _ = strconv.Atoi(r.PostForm.Get("months"))
		if data.Ads.Product.Kind == "partner" {
			data.Ads.Months = data.Ads.Product.Months
		}
		data.Ads.Start = r.PostForm.Get("start")
	} else {
		key = r.PostForm.Get("request_key")
		if ads.ValidRequestKey(key) {
			data.Ads.RequestKey = key
		}
		quotedTerm = r.PostForm.Get("term")
		rawMonths, _, hasTerm := strings.Cut(quotedTerm, ":")
		if !hasTerm {
			app.adError(w, r, data, ads.ErrQuote)
			return
		}
		months, monthsErr := strconv.Atoi(rawMonths)
		if _, ok := data.Ads.Settings.Quote(data.Ads.Product.Kind, months); !ok || monthsErr != nil {
			app.adError(w, r, data, ads.ErrInput)
			return
		}
		data.Ads.Months = months
		if data.Ads.Product.Kind == "banner" || data.Ads.Product.Kind == "text" {
			c.Description = ""
		}
	}
	if creativeErr != nil {
		app.adError(w, r, data, creativeErr)
		return
	}
	location := currentSite(r).Time.local(time.Now()).Location()
	var requested *time.Time
	if data.Ads.Start != "" {
		date, err := time.ParseInLocation("2006-01-02T15:04", data.Ads.Start, location)
		if err != nil {
			app.adError(w, r, data, ads.ErrInput)
			return
		}
		requested = &date
	}
	var result ads.CheckoutResult
	err := app.adWrite(r, data.User, admin, 0, func(tx pgx.Tx) error {
		ctx := r.Context()
		owner := data.User.ID
		if admin && data.Ads.Owner != "" {
			err := tx.QueryRow(ctx, `SELECT id FROM users WHERE username=$1 AND account_closed_at IS NULL`, data.Ads.Owner).Scan(&owner)
			if errors.Is(err, pgx.ErrNoRows) {
				return ads.ErrOwner
			}
			if err != nil {
				return err
			}
		}
		if admin {
			return ads.Schedule(ctx, tx, data.User.ID, owner, data.Ads.Product.Kind, data.Ads.Months, requested, location, c)
		}
		var err error
		result, err = ads.Checkout(ctx, tx, owner, data.Ads.Product.Kind, data.Ads.Months, quotedTerm, key, c)
		return err
	})
	if err != nil {
		app.adError(w, r, data, err)
		return
	}
	if admin {
		seeOther(w, r, adminAdsPath+"?notice=scheduled")
		return
	}
	if result.PaymentID != 0 {
		seeOther(w, r, ads.PaymentsPath+"/"+strconv.FormatInt(result.PaymentID, 10))
		return
	}
	notice := "submitted"
	if result.Paid {
		notice = "paid"
	}
	seeOther(w, r, ads.MinePath+"/order/"+strconv.FormatInt(result.OrderID, 10)+"?notice="+notice)
}

func (app *web) adPayments(w http.ResponseWriter, r *http.Request, actor sessionUser, admin bool) {
	site := currentSite(r)
	if !site.Ads.Enabled {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	data := view{Kind: "ads-payments", Title: "人民币付款", User: actor, AdminPage: admin, Ads: adsView{Settings: site.Ads, Filter: "payments", MineTab: "orders"}}
	owner, path := actor.ID, ads.PaymentsPath
	if admin {
		owner, path = 0, adminAdPaymentsPath
		data.Kind, data.Title = "admin-ads", "核对收款"
	}
	if raw := r.PathValue("payment"); raw != "" {
		payment, err := ads.GetPayment(r.Context(), app.store.pool, parseAdminNodeID(raw), owner)
		if err != nil {
			app.adError(w, r, data, err)
			return
		}
		data.Ads.Payment = payment
		if r.Method == http.MethodPost {
			app.changeAdPayment(w, r, data, path)
			return
		}
	} else {
		page := pluginPage(r)
		if page < 1 {
			app.problem(w, r, http.StatusNotFound)
			return
		}
		items, err := ads.Payments(r.Context(), app.store.pool, owner, page)
		if err != nil {
			app.databaseError(w, r, err)
			return
		}
		data.Ads.Payments = items
		if !pluginPagination(w, r, app, items, page, func(p ads.Payment) int64 { return p.Total }, ads.PageSize, path, &data) {
			return
		}
	}
	app.render(w, r, http.StatusOK, data)
}

func (app *web) changeAdPayment(w http.ResponseWriter, r *http.Request, data view, path string) {
	if !parseForm(w, r) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	action, value := r.PostForm.Get("action"), r.PostForm.Get("reference")
	if data.AdminPage {
		value = r.PostForm.Get("note")
	}
	var order int64
	err := app.adWrite(r, data.User, data.AdminPage, 0, func(tx pgx.Tx) error {
		var err error
		order, err = ads.ChangePayment(r.Context(), tx, data.User.ID, data.Ads.Payment.ID, data.AdminPage, action, value)
		return err
	})
	if err != nil {
		app.adError(w, r, data, err)
		return
	}
	switch {
	case data.AdminPage && order > 0:
		seeOther(w, r, adminAdsPath+"/order/"+strconv.FormatInt(order, 10)+"?notice=confirm_payment")
	case order > 0:
		seeOther(w, r, ads.MinePath+"/order/"+strconv.FormatInt(order, 10)+"?notice=paid")
	case action == "cancel":
		seeOther(w, r, path)
	default:
		seeOther(w, r, r.URL.Path)
	}
}

func (app *web) changeAd(w http.ResponseWriter, r *http.Request, data view, admin bool) {
	var creative ads.Creative
	var creativeErr error
	if !admin && strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		if err := parseAdForm(w, r, data.Ads.Campaign.Kind == "feed"); err != nil {
			app.adError(w, r, data, err)
			return
		}
		defer r.MultipartForm.RemoveAll()
		creative, creativeErr = readAdCreative(r, data.Ads.Campaign.Kind)
	} else if !parseForm(w, r) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	action := r.PostForm.Get("action")
	version := parseAdminNodeID(r.PostForm.Get("creative"))
	if action == "edit" && version == data.Ads.Creative.ID {
		data.Ads.Creative.Title, data.Ads.Creative.Description, data.Ads.Creative.Destination = creative.Title, creative.Description, creative.Destination
		data.Ads.Creative.PartnerCategory = creative.PartnerCategory
		data.Ads.Creative.TextColor, data.Ads.Creative.BackgroundColor = creative.TextColor, creative.BackgroundColor
		data.Ads.Creative.FeedTitles, data.Ads.Creative.RetainedImages = creative.FeedTitles, creative.RetainedImages
	}
	if creativeErr != nil {
		app.adError(w, r, data, creativeErr)
		return
	}
	location := currentSite(r).Time.local(time.Now()).Location()
	var balanceOwner int64
	if admin && action == "reject" && data.Ads.Campaign.UsesPoints() && data.Ads.Campaign.Price > 0 {
		balanceOwner = data.Ads.Campaign.OwnerID
	}
	err := app.adWrite(r, data.User, admin, balanceOwner, func(tx pgx.Tx) error {
		return ads.ApplyAction(r.Context(), tx, data.User.ID, data.Ads.Campaign.ID, version, admin, action, r.PostForm.Get("note"), creative, location)
	})
	if err != nil {
		app.adError(w, r, data, err)
		return
	}
	if admin && action != "confirm_payment" && action != "confirm_refund" {
		action = "updated"
	}
	query := url.Values{"notice": {action}}
	if data.Ads.OrderFrom != "" {
		query.Set("from", data.Ads.OrderFrom)
	}
	seeOther(w, r, r.URL.Path+"?"+query.Encode())
}

func (app *web) adError(w http.ResponseWriter, r *http.Request, data view, err error) {
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		app.problem(w, r, http.StatusNotFound)
	case errors.Is(err, errTrustPermission):
		app.problem(w, r, http.StatusForbidden)
	case errors.Is(err, ads.ErrInput), errors.Is(err, ads.ErrFeedTitles), errors.Is(err, ads.ErrFeedImages), errors.Is(err, ads.ErrImageSize), errors.Is(err, ads.ErrImageFormat), errors.Is(err, ads.ErrFeedImagePixels), errors.Is(err, ads.ErrDisabled), errors.Is(err, ads.ErrState), errors.Is(err, ads.ErrLimit), errors.Is(err, ads.ErrOwner), errors.Is(err, ads.ErrQuote), errors.Is(err, ads.ErrSettings), errors.Is(err, ads.ErrPaymentReference), errors.Is(err, ads.ErrPartnerCategory), errors.Is(err, ads.ErrTextColors), errors.Is(err, points.ErrInsufficient):
		data.Ads.Issue = err.Error()
		app.render(w, r, http.StatusUnprocessableEntity, data)
	default:
		app.databaseError(w, r, err)
	}
}

func parseAdForm(w http.ResponseWriter, r *http.Request, multiple bool) error {
	limit := ads.MaxImage
	if multiple {
		limit *= ads.MaxFeedVariants
	}
	r.Body = http.MaxBytesReader(w, r.Body, int64(limit+(64<<10)))
	if err := r.ParseMultipartForm(ads.MaxImage); err != nil {
		if multiple {
			return ads.ErrFeedImages
		}
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return ads.ErrImageSize
		}
		return ads.ErrInput
	}
	return nil
}

func readAdCreative(r *http.Request, kind string) (ads.Creative, error) {
	c := ads.Creative{Title: r.PostForm.Get("title"), Description: r.PostForm.Get("description"), Destination: r.PostForm.Get("destination")}
	if kind == "partner" {
		c.PartnerCategory = r.PostForm.Get("partner_category")
	}
	if kind == "text" {
		c.TextColor = r.PostForm.Get("text_color")
		c.BackgroundColor = r.PostForm.Get("background_color")
	}
	if kind == "feed" {
		c.FeedTitles = r.PostForm["feed_title"]
		retained := r.PostForm["keep_image"]
		files := r.MultipartForm.File["feed_image"]
		if len(retained)+len(files) > ads.MaxFeedVariants {
			return c, ads.ErrFeedImages
		}
		c.RetainedImages = make([]int, 0, len(retained))
		for _, value := range retained {
			slot, err := strconv.Atoi(value)
			if err != nil || slot < 0 || slot > ads.MaxFeedVariants {
				return c, ads.ErrFeedImages
			}
			c.RetainedImages = append(c.RetainedImages, slot)
		}
		for _, file := range files {
			data, err := readAdImage(file)
			if err != nil {
				return c, err
			}
			c.FeedImages = append(c.FeedImages, ads.ImageUpload{Data: data})
		}
		return c, nil
	}
	files := r.MultipartForm.File["image"]
	if len(files) == 0 {
		return c, nil
	}
	if len(files) != 1 {
		return c, ads.ErrInput
	}
	var err error
	c.Image, err = readAdImage(files[0])
	return c, err
}

func readAdImage(file *multipart.FileHeader) ([]byte, error) {
	image, err := file.Open()
	if err != nil {
		return nil, ads.ErrImageFormat
	}
	defer image.Close()
	data, err := io.ReadAll(io.LimitReader(image, ads.MaxImage+1))
	if err != nil || len(data) == 0 {
		return nil, ads.ErrImageFormat
	}
	if len(data) > ads.MaxImage {
		return nil, ads.ErrImageSize
	}
	return data, nil
}

func parseAdsSettings(form url.Values) ads.Settings {
	yes := func(key string) bool { return form.Get(key) == "1" }
	integer := func(key string) int64 {
		n, e := strconv.ParseInt(form.Get(key), 10, 64)
		if e != nil {
			return -1
		}
		return n
	}
	decimal := func(key string) int64 {
		n, ok := pay.ParseDecimal(strings.TrimSpace(form.Get(key)))
		if !ok {
			return -1
		}
		return n
	}
	return ads.Settings{SelfServe: yes("self_serve"), HomeSidebar: yes("home_sidebar"), NodeSidebar: yes("node_sidebar"), TopicSidebar: yes("topic_sidebar"),
		HomeFeed: yes("home_feed"), NodeFeed: yes("node_feed"), TopicPost: yes("topic_post"), Rotate: yes("rotate"),
		ShowFeedDescription: form.Get("show_feed_description") != "0", DirectLinks: yes("direct_links"),
		BannerLimit: int(integer("banner_limit")), TextLimit: int(integer("text_limit")),
		FeedEvery: int(integer("feed_every")), FeedLimit: int(integer("feed_limit")), BannerPrice: decimal("banner_price"),
		TextPrice: decimal("text_price"), FeedPrice: decimal("feed_price"), PartnerPrice: decimal("partner_price"),
		PaymentMode: form.Get("payment_mode"), BannerPoints: integer("banner_points"), TextPoints: integer("text_points"), FeedPoints: integer("feed_points"), PartnerPoints: integer("partner_points"),
		QuarterDiscount: decimal("quarter_discount"), HalfYearDiscount: decimal("half_year_discount"), YearDiscount: decimal("year_discount"),
		PaymentInstructions: strings.TrimSpace(form.Get("payment_instructions"))}
}

func (app *web) adMedia(w http.ResponseWriter, r *http.Request) {
	if !currentSite(r).Ads.Enabled {
		http.NotFound(w, r)
		return
	}
	id := parseAdminNodeID(r.PathValue("id"))
	var slot int
	if raw := r.PathValue("slot"); raw != "" {
		var err error
		slot, err = strconv.Atoi(raw)
		if err != nil || slot < 1 || slot > ads.MaxFeedVariants {
			http.NotFound(w, r)
			return
		}
	}
	image, err := ads.Media(r.Context(), app.store.pool, id, slot, 0, false)
	if errors.Is(err, pgx.ErrNoRows) && preference(r, sessionCookie) != "" {
		actor, sessionErr := app.store.session(r.Context(), r)
		if sessionErr != nil {
			app.databaseError(w, r, sessionErr)
			return
		}
		if actor.ID != 0 {
			image, err = ads.Media(r.Context(), app.store.pool, id, slot, actor.ID, actor.IsAdmin && (currentSite(r).AdminEntryVersion == 0 || actor.AdminEntryVersion == currentSite(r).AdminEntryVersion))
		}
	}
	if errors.Is(err, pgx.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", image.Type)
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(image.Data))
}

func (app *web) adInteraction(click bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		redirect := r.Method == http.MethodGet
		site := currentSite(r)
		fetchSite := r.Header.Get("Sec-Fetch-Site")
		if redirect && fetchSite == "cross-site" || !redirect && fetchSite != "same-origin" && r.Header.Get("Origin") != site.publicOrigin(r) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		destination, err := ads.Record(r.Context(), app.store.pool, site.Ads, parseAdminNodeID(r.PathValue("id")), r.PathValue("placement"), click)
		if errors.Is(err, pgx.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			app.databaseError(w, r, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if redirect {
			http.Redirect(w, r, destination, http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func (app *web) adsFeed(r *http.Request, data *view, placement string, offset int64) {
	s := data.Site.Ads
	if !s.Placement(placement) || s.FeedEvery <= 0 {
		return
	}
	indexes := make([]int, 0, s.FeedLimit)
	for i := range data.Topics {
		if (offset+int64(i)+1)%int64(s.FeedEvery) == 0 {
			indexes = append(indexes, i)
		}
		if len(indexes) >= s.FeedLimit {
			break
		}
	}
	selected, err := ads.Select(r.Context(), app.store.pool, s, placement, offset, len(indexes))
	if err != nil {
		slog.WarnContext(r.Context(), "load feed ads", "error", err)
		return
	}
	data.Ads.Feed = make(map[int]*ads.Ad, len(selected))
	for i := range selected {
		data.Ads.Feed[indexes[i]] = &selected[i]
	}
}

func (app *web) adsPresentation(r *http.Request, data *view) {
	s := data.Site.Ads
	if !s.Enabled {
		return
	}
	placement := ""
	switch {
	case data.Kind == "list" && data.CurrentNode != nil:
		placement = "node-sidebar"
	case data.Kind == "list" && data.IsHomeFeed():
		placement = "home-sidebar"
	case data.Kind == "thread" && !data.Topic.Hidden && !data.Topic.Deleted:
		placement = "topic-sidebar"
		app.adsThreadPost(r, data)
	}
	if placement != "" && !data.HideRightSidebar() {
		items, err := ads.Select(r.Context(), app.store.pool, s, placement, 0, s.FeedLimit)
		if err != nil {
			slog.WarnContext(r.Context(), "load sidebar ads", "error", err)
		} else {
			data.Ads.Sidebar = items
			data.Ads.Settings = s
		}
	}
	app.adsPartners(r, data)
}

func (app *web) adsThreadPost(r *http.Request, data *view) {
	if len(data.Posts) == 0 || data.Posts[0].Position != 1 || data.Posts[0].Blocked ||
		data.Topic.Hidden || data.Topic.Deleted || data.Topic.AuthorRestriction != "" {
		return
	}
	items, err := ads.Select(r.Context(), app.store.pool, data.Site.Ads, "topic-post", data.Topic.ID, 1)
	if err != nil {
		slog.WarnContext(r.Context(), "load first post ad", "error", err)
	} else if len(items) > 0 {
		data.Ads.TopicAd = &items[0]
	}
}

func (app *web) adsPartners(r *http.Request, data *view) {
	if !data.Site.Ads.Enabled || data.Kind != "list" && data.Kind != "thread" {
		return
	}
	names := make([]string, 0, len(data.Topics)+len(data.Posts)+1)
	if data.Topic.Username != "" {
		names = append(names, data.Topic.Username)
	}
	for _, topic := range data.Topics {
		names = append(names, topic.Username)
	}
	for _, post := range data.Posts {
		names = append(names, post.Username)
	}
	if len(names) == 0 {
		return
	}
	partners, err := ads.PartnerAuthors(r.Context(), app.store.pool, names)
	if err != nil {
		slog.WarnContext(r.Context(), "load advertising partners", "error", err)
		return
	}
	data.Ads.Partners = partners
}
