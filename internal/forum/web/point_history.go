package web

import (
	"net/http"
	"net/url"
	"strconv"

	"nextbuf/internal/forum/points"
)

const pointHistoryPath = "/preferences/points"

func (app *web) pointHistory(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	const limit int64 = 25
	page := int64(1)
	if raw := r.URL.Query().Get("page"); raw != "" {
		page = parseAdminNodeID(raw)
		if page == 0 || page > 1000000 {
			app.problem(w, r, http.StatusNotFound)
			return
		}
	}
	entries, err := points.History(r.Context(), app.store.pool, actor.ID, limit+1, (page-1)*limit)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	if page > 1 && len(entries) == 0 {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	data := view{Kind: "point-history", Title: currentSite(r).Points.Name + "明细", User: actor, PointEntries: entries}
	pageURL := func(n int64) string {
		return pointHistoryPath + "?" + url.Values{"page": {strconv.FormatInt(n, 10)}}.Encode()
	}
	if page > 1 {
		data.Links.Previous = pageURL(page - 1)
	}
	if int64(len(entries)) > limit {
		data.Links.Next, data.PointEntries = pageURL(page+1), entries[:limit]
	}
	app.render(w, r, http.StatusOK, data)
}
