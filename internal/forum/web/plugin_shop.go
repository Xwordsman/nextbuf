package web

import (
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"nextbuf/internal/forum/pagination"
	"nextbuf/internal/forum/points"
	"nextbuf/internal/forum/topics"
	"nextbuf/internal/plugins/shop"
)

const adminShopPath = adminPluginsPath + "/shop"

type shopView struct {
	Products                 []shop.Product
	Items                    []shop.Item
	Topics                   []shopTopicOption
	History                  []shop.Operation
	Product                  shop.Product
	Settings                 shop.Settings
	Kinds, Tones             []string
	NumberCategory           string
	NumberCategories         []string
	Tab, Base, Notice, Issue string
	Editing                  bool
}

type shopTopicOption struct {
	ID    int64
	Title string
}

func shopDestination(path, root string) bool {
	if path == root {
		return true
	}
	suffix, ok := strings.CutPrefix(path, root+"/")
	if !ok {
		return false
	}
	route, tail, _ := strings.Cut(suffix, "/")
	if root == adminShopPath && route == "product" {
		return tail == "new" || parseAdminNodeID(tail) > 0
	}
	if route == "page" {
		return parseAdminNodeID(tail) > 0
	}
	if root == shop.Path && route == "numbers" && strings.HasPrefix(tail, "category/") {
		category, rest, _ := strings.Cut(strings.TrimPrefix(tail, "category/"), "/")
		page, paginated := strings.CutPrefix(rest, "page/")
		return slices.Contains(shop.NumberCategories, category) && (rest == "" || paginated && parseAdminNodeID(page) > 0)
	}
	if root == shop.Path && route == "category" {
		kind, rest, _ := strings.Cut(tail, "/")
		page, paginated := strings.CutPrefix(rest, "page/")
		return slices.Contains(shop.Kinds, kind) && kind != "number" && (rest == "" || paginated && parseAdminNodeID(page) > 0)
	}
	if route != "history" && !(root == shop.Path && (route == "inventory" || route == "numbers")) {
		return false
	}
	if tail == "" {
		return true
	}
	page, ok := strings.CutPrefix(tail, "page/")
	return ok && parseAdminNodeID(page) > 0
}

func (app *web) registerShopRoutes(mux *http.ServeMux) {
	for _, root := range []string{shop.Path, shop.Path + "/numbers", shop.Path + "/numbers/category/{numberCategory}", shop.Path + "/category/{kind}"} {
		registerPluginRoute(mux, "GET", root, app.shopCatalog)
		registerPluginRoute(mux, "GET", root+"/page/{page}", app.shopCatalog)
	}
	for _, tab := range []string{"inventory", "history"} {
		for _, suffix := range []string{"", "/page/{page}"} {
			registerPluginRoute(mux, "GET", shop.Path+"/"+tab+suffix, app.memberOnly(privateRoute(app.memberShop)))
		}
	}
	registerPluginRoute(mux, "POST", shop.Path, app.memberOnly(privateRoute(app.shopAction)))
	for _, suffix := range []string{"", "/page/{page}", "/history", "/history/page/{page}", "/product/{id}"} {
		mux.HandleFunc("GET "+adminShopPath+suffix, app.adminOnly(privateRoute(app.adminShop)))
	}
	mux.HandleFunc("POST "+adminShopPath, app.adminOnly(privateRoute(app.adminShop)))
	mux.HandleFunc("POST "+adminShopPath+"/page/{page}", app.adminOnly(privateRoute(app.adminShop)))
	mux.HandleFunc("POST "+adminShopPath+"/product/{id}", app.adminOnly(privateRoute(app.adminShop)))
	mux.HandleFunc("GET /assets/plugins/shop/shop.css", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFileFS(w, r, shop.Files, "static/shop.css")
	})
}

func pluginPage(r *http.Request) int64 {
	if r.PathValue("page") == "" {
		return 1
	}
	page := parseAdminNodeID(r.PathValue("page"))
	if page > 1<<40 {
		return 0
	}
	return page
}

func pluginPagination[T any](w http.ResponseWriter, r *http.Request, app *web, items []T, page int64, total func(T) int64, size int64, path string, data *view) bool {
	if len(items) == 0 {
		if page > 1 {
			app.problem(w, r, http.StatusNotFound)
			return false
		}
		return true
	}
	data.FeedPages = pagination.Numbered(page, (total(items[0])-1)/size+1, func(number int64) string {
		if number == 1 {
			return path
		}
		return path + "/page/" + strconv.FormatInt(number, 10)
	})
	return true
}

func shopEnabled(site siteSettings) bool { return site.Shop.Enabled && site.Points.Enabled }

func (app *web) shopCatalog(w http.ResponseWriter, r *http.Request) {
	page := pluginPage(r)
	kind := r.PathValue("kind")
	category := r.PathValue("numberCategory")
	if !shopEnabled(currentSite(r)) || page < 1 || kind != "" && (kind == "number" || !slices.Contains(shop.Kinds, kind)) ||
		category != "" && !slices.Contains(shop.NumberCategories, category) {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	actor, err := app.store.session(r.Context(), r)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	if strings.HasPrefix(r.URL.Path, shop.Path+"/numbers") {
		kind = "number"
	}
	app.renderShopCatalog(w, r, actor, page, http.StatusOK, kind, category, "")
}

func (app *web) renderShopCatalog(w http.ResponseWriter, r *http.Request, actor sessionUser, page int64, status int, kind, category, issue string) {
	w.Header().Set("Cache-Control", "private, no-store")
	items, err := shop.Products(r.Context(), app.store.pool, false, kind, category, page)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	root, title := shop.Path, "积分商城"
	if kind == "number" {
		root, title = root+"/numbers", "独立靓号"
		if category != "" {
			root += "/category/" + category
		}
	} else if kind != "" {
		root += "/category/" + kind
	}
	data := view{Kind: "shop", Title: title, User: actor, Shop: shopView{Products: items, Issue: issue, Base: root,
		Tab: kind, Kinds: shop.Kinds, NumberCategory: category, NumberCategories: shop.NumberCategories}}
	if kind == "" && page == 1 {
		data.Shop.History, err = shop.RecentPurchases(r.Context(), app.store.pool)
		if err != nil {
			app.databaseError(w, r, err)
			return
		}
	}
	if pluginPagination(w, r, app, items, page, func(p shop.Product) int64 { return p.Total }, shop.PageSize, root, &data) {
		app.render(w, r, status, data)
	}
}

func (app *web) memberShop(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	page := pluginPage(r)
	if !shopEnabled(currentSite(r)) || page < 1 {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	app.renderMemberShop(w, r, actor, page, strings.HasPrefix(r.URL.Path, shop.Path+"/history"), http.StatusOK, "")
}

func (app *web) renderMemberShop(w http.ResponseWriter, r *http.Request, actor sessionUser, page int64, history bool, status int, issue string) {
	data := view{Kind: "shop-inventory", Title: "我的背包", User: actor, Shop: shopView{Issue: issue}}
	data.Shop.Notice = map[string]string{"purchased": "购买成功，道具已放入背包。", "used": "道具状态已更新。"}[r.URL.Query().Get("notice")]
	if history {
		data.Kind, data.Title = "shop-history", "商城记录"
		items, err := shop.History(r.Context(), app.store.pool, actor.ID, page)
		if err != nil {
			app.databaseError(w, r, err)
			return
		}
		data.Shop.History = items
		if !pluginPagination(w, r, app, items, page, func(o shop.Operation) int64 { return o.Total }, shop.PageSize, shop.Path+"/history", &data) {
			return
		}
	} else {
		items, err := shop.Inventory(r.Context(), app.store.pool, actor.ID, page)
		if err != nil {
			app.databaseError(w, r, err)
			return
		}
		data.Shop.Items = items
		if !actor.Silenced && slices.ContainsFunc(items, shop.Item.TopicEffect) {
			rows, err := app.store.pool.Query(r.Context(), `SELECT t.id, t.title FROM topics t JOIN nodes n ON n.id=t.node_id
				WHERE t.author_id=$1 AND `+topics.PublicFilter+` ORDER BY t.id DESC LIMIT 20`, actor.ID)
			if err != nil {
				app.databaseError(w, r, err)
				return
			}
			data.Shop.Topics, err = pgx.CollectRows(rows, pgx.RowToStructByPos[shopTopicOption])
			if err != nil {
				app.databaseError(w, r, err)
				return
			}
		}
		if !pluginPagination(w, r, app, items, page, func(i shop.Item) int64 { return i.Total }, shop.PageSize, shop.Path+"/inventory", &data) {
			return
		}
	}
	app.render(w, r, status, data)
}

func (app *web) shopAction(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	if !shopEnabled(currentSite(r)) {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	if !parseForm(w, r) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	action, key := r.PostForm.Get("action"), r.PostForm.Get("request_key")
	id := parseAdminNodeID(r.PostForm.Get("id"))
	kind := r.PostForm.Get("catalog_kind")
	category := r.PostForm.Get("number_category")
	if !slices.Contains(shop.Kinds, kind) {
		kind = ""
	}
	if kind != "number" || !slices.Contains(shop.NumberCategories, category) {
		category = ""
	}
	var topicID, price int64
	quantity := 1
	color := strings.ToLower(strings.TrimSpace(r.PostForm.Get("color")))
	var inputErr error
	switch action {
	case "purchase":
		price, inputErr = strconv.ParseInt(r.PostForm.Get("price"), 10, 64)
		if raw := r.PostForm.Get("quantity"); raw != "" && inputErr == nil {
			quantity, inputErr = strconv.Atoi(raw)
		}
	case "use":
		topic := r.PostForm.Get("topic")
		if manual := strings.TrimSpace(r.PostForm.Get("topic_id")); manual != "" {
			topic = manual
		}
		topicID = parseAdminNodeID(topic)
		if topicID == 0 {
			inputErr = shop.ErrInvalid
		}
	case "equip", "remove":
	default:
		inputErr = shop.ErrInvalid
	}
	if id == 0 || price < 0 || inputErr != nil || !shop.ValidRequestKey(key) || color != "" && action != "use" {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	err := pgx.BeginFunc(ctx, app.store.pool, func(tx pgx.Tx) error {
		if topicID > 0 {
			topic, err := lockTopic(ctx, tx, topicID)
			if err != nil {
				return err
			}
			if topic.hidden {
				return pgx.ErrNoRows
			}
			if topic.authorID != actor.ID {
				return errPostOwner
			}
		}
		policy, err := lockTrustPolicy(ctx, tx, actor.ID)
		if err != nil {
			return err
		}
		if policy.suspended || policy.silenced {
			return errTrustPermission
		}
		if action == "purchase" {
			return shop.Purchase(ctx, tx, actor.ID, id, price, quantity, key)
		}
		return shop.Use(ctx, tx, actor.ID, id, topicID, key, action, color)
	})
	switch {
	case err == nil:
		notice := "used"
		if action == "purchase" {
			notice = "purchased"
		}
		seeOther(w, r, shop.Path+"/inventory?notice="+notice)
	case errors.Is(err, shop.ErrDisabled):
		app.problem(w, r, http.StatusNotFound)
	case errors.Is(err, shop.ErrUnavailable), errors.Is(err, shop.ErrLimit), errors.Is(err, shop.ErrItem), errors.Is(err, shop.ErrDuplicate), errors.Is(err, shop.ErrPromotion), errors.Is(err, shop.ErrInvalid), errors.Is(err, points.ErrInsufficient):
		if action == "purchase" {
			app.renderShopCatalog(w, r, actor, 1, http.StatusConflict, kind, category, err.Error())
			return
		}
		app.renderMemberShop(w, r, actor, 1, false, http.StatusConflict, err.Error())
	default:
		app.contentError(w, r, err)
	}
}

func (app *web) adminShop(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	page := pluginPage(r)
	if page < 1 {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	data := view{Kind: "admin-shop", Title: "积分商城", AdminPage: true, User: actor}
	view := &data.Shop
	view.Settings = currentSite(r).Shop
	view.Base = adminShopPath
	if r.URL.Query().Get("saved") == "1" {
		view.Notice = "商城设置已保存。"
	}
	ctx := r.Context()
	status := http.StatusOK
	var err error
	if id := r.PathValue("id"); id != "" {
		view.Editing, view.Kinds, view.Tones = true, shop.Kinds, shop.Tones
		view.NumberCategories = shop.NumberCategories
		if id == "new" {
			view.Product = shop.Product{Stock: -1, Hold: 1, Listed: true, Kind: "color", Appearance: "blue", Hours: 720}
		} else {
			view.Product, err = shop.FindProduct(ctx, app.store.pool, parseAdminNodeID(id))
			if err != nil {
				app.contentError(w, r, err)
				return
			}
		}
	}
	if r.Method == http.MethodPost {
		if !parseForm(w, r) {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
		err = pgx.BeginFunc(ctx, app.store.pool, func(tx pgx.Tx) error {
			if view.Editing {
				var err error
				view.Product, err = readShopProduct(r, view.Product)
				if err != nil {
					return err
				}
				return shop.SaveProduct(ctx, tx, actor.ID, view.Product)
			}
			if r.PostForm.Get("action") == "save-prices" {
				changes, err := readShopPrices(r)
				if err != nil {
					return err
				}
				return shop.SavePrices(ctx, tx, actor.ID, changes)
			}
			limit, _ := strconv.Atoi(r.PostForm.Get("promotion_limit"))
			multiplier, err := strconv.Atoi(r.PostForm.Get("checkin_multiplier"))
			if err != nil || multiplier < 1 {
				return shop.ErrInvalid
			}
			view.Settings = shop.Settings{Enabled: r.PostForm.Has("enabled"), PromotionLimit: limit, CheckInMultiplier: multiplier}
			return shop.SaveSettings(ctx, tx, actor.ID, view.Settings)
		})
		if err == nil {
			path := adminShopPath
			if r.PostForm.Get("action") == "save-prices" && page > 1 {
				path += "/page/" + strconv.FormatInt(page, 10) + "?saved=1"
			} else {
				path += "?saved=1"
			}
			seeOther(w, r, path)
			return
		}
		var pgErr *pgconn.PgError
		if errors.Is(err, shop.ErrInvalid) {
			status, view.Issue = http.StatusUnprocessableEntity, err.Error()
		} else if errors.Is(err, shop.ErrProductChanged) {
			status, view.Issue = http.StatusConflict, err.Error()
		} else if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			status, view.Issue = http.StatusConflict, "商品标识或靓号已存在。"
		} else {
			app.databaseError(w, r, err)
			return
		}
	}
	if strings.HasPrefix(r.URL.Path, adminShopPath+"/history") {
		view.Tab = "history"
		items, err := shop.History(ctx, app.store.pool, 0, page)
		if err != nil {
			app.databaseError(w, r, err)
			return
		}
		view.History = items
		if !pluginPagination(w, r, app, items, page, func(o shop.Operation) int64 { return o.Total }, shop.PageSize, adminShopPath+"/history", &data) {
			return
		}
	} else if !view.Editing {
		items, err := shop.Products(ctx, app.store.pool, true, "", "", page)
		if err != nil {
			app.databaseError(w, r, err)
			return
		}
		view.Products = items
		if !pluginPagination(w, r, app, items, page, func(p shop.Product) int64 { return p.Total }, shop.PageSize, adminShopPath, &data) {
			return
		}
	}
	app.render(w, r, status, data)
}

func readShopPrices(r *http.Request) ([]shop.ProductPrice, error) {
	form := r.PostForm
	ids := form["product"]
	if len(ids) == 0 || len(ids) > shop.PageSize {
		return nil, shop.ErrInvalid
	}
	changes := make([]shop.ProductPrice, 0, len(ids))
	for _, rawID := range ids {
		id := parseAdminNodeID(rawID)
		price, err := strconv.ParseInt(form.Get("price-"+rawID), 10, 64)
		previous, previousErr := strconv.ParseInt(form.Get("previous-price-"+rawID), 10, 64)
		listed, listedErr := strconv.ParseBool(form.Get("previous-listed-" + rawID))
		if id == 0 || err != nil || previousErr != nil || listedErr != nil {
			return nil, shop.ErrInvalid
		}
		changes = append(changes, shop.ProductPrice{ID: id, Price: price, PreviousPrice: previous,
			Listed: form.Has("listed-" + rawID), PreviouslyListed: listed})
	}
	return changes, nil
}

func readShopProduct(r *http.Request, product shop.Product) (shop.Product, error) {
	form := r.PostForm
	product.Name, product.Description = strings.TrimSpace(form.Get("name")), strings.TrimSpace(form.Get("description"))
	product.Appearance, product.Listed = form.Get("appearance"), form.Has("listed")
	product.NumberCategory = form.Get("number_category")
	if product.ID == 0 {
		product.Code, product.Kind = strings.TrimSpace(form.Get("code")), form.Get("kind")
		if product.Kind == "number" {
			product.Number, _ = strconv.ParseInt(form.Get("number"), 10, 64)
		}
	}
	var err error
	for _, value := range []struct {
		field  string
		target *int
	}{{"hours", &product.Hours}, {"stock", &product.Stock}, {"hold", &product.Hold}} {
		*value.target, err = strconv.Atoi(form.Get(value.field))
		if err != nil {
			return product, shop.ErrInvalid
		}
	}
	product.Price, err = strconv.ParseInt(form.Get("price"), 10, 64)
	if err != nil {
		return product, shop.ErrInvalid
	}
	return product, nil
}

func (app *web) shopPresentation(r *http.Request, data *view) error {
	var names []string
	var ids []int64
	if data.User.ID != 0 && (data.Kind == "list" || data.Kind == "thread") {
		names = append(names, data.User.Username)
	}
	for _, topic := range data.Topics {
		ids = append(ids, topic.ID)
		names = append(names, topic.Username)
		for _, member := range topic.Participants {
			names = append(names, member.Username)
		}
	}
	for _, topic := range data.Announcements {
		ids = append(ids, topic.ID)
	}
	if data.Topic.ID > 0 && !data.Topic.Hidden && !data.Topic.Deleted {
		ids = append(ids, data.Topic.ID)
		names = append(names, data.Topic.Username)
		for _, post := range data.Posts {
			if !post.Hidden && !post.Deleted && !post.Destroyed && !post.Blocked {
				names = append(names, post.Username)
			}
		}
	}
	if data.Profile.Username != "" {
		names = append(names, data.Profile.Username)
		for _, member := range data.Profile.Connections {
			names = append(names, member.Username)
		}
	}
	slices.Sort(names)
	ctx := r.Context()
	var err error
	data.ShopLooks, err = shop.Appearances(ctx, app.store.pool, slices.Compact(names))
	if err != nil {
		return fmt.Errorf("load shop appearances: %w", err)
	}
	data.ShopHighlights, err = shop.Highlights(ctx, app.store.pool, ids)
	if err != nil {
		return fmt.Errorf("load shop highlights: %w", err)
	}
	return nil
}

func shopRequestKey() string { return rand.Text() }

func (app *web) loadShopPromotions(r *http.Request, data *view) {
	promotions, err := shop.Promotions(r.Context(), app.store.pool, data.ActiveNode)
	if err != nil {
		slog.ErrorContext(r.Context(), "load shop promotions", "error", err)
		return
	}
	data.ShopPromotions = promotions
}
