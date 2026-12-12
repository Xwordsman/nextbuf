package web

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"nextbuf/internal/forum/topics"
	"nextbuf/internal/plugins/ads"
)

const (
	publicPageTTL     = 20 * time.Second
	publicPageMaxSize = 512 << 10
	publicPageWait    = 50 * time.Millisecond
)

// Deployments can briefly serve different versions of the templates against
// the same database and Redis. Cache rendered documents within this process.
var publicPageNamespace = "nextbuf:public-page:" + rand.Text() + ":"

type publicPageCacheKey struct{}

type publicPageDocument struct {
	Body string `json:"body"`
	CSP  string `json:"csp"`
}

func publicPageKey(r *http.Request, actor sessionUser) string {
	site := currentSite(r)
	if actor.ID != 0 || !site.Open || site.PublicPageRevision == "" || r.Method != http.MethodGet ||
		r.URL.RawQuery != "" || r.URL.ForceQuery || r.Header.Get("Authorization") != "" || r.Header.Get("Range") != "" {
		return ""
	}
	for _, name := range []string{sessionCookie, activitySuccessCookie} {
		if _, err := r.Cookie(name); err == nil {
			return ""
		}
	}
	if accept := r.Header.Get("Accept"); accept != "" && accept != "*/*" && !strings.HasPrefix(accept, "text/html") {
		return ""
	}
	variant := strings.Join([]string{r.Host, r.URL.EscapedPath(), actor.themeMode(r, site), actor.feedLayout(r), actor.replyLayout(r)}, "\n")
	return fmt.Sprintf("%s%s:%x", publicPageNamespace, site.PublicPageRevision, sha256.Sum256([]byte(variant)))
}

// Called after routing and session checks, and only for the supported public
// document routes. A hit still records a view for a readable topic.
func (app *web) cachedPublicPage(w http.ResponseWriter, r *http.Request, actor sessionUser, topicID int64) (*http.Request, bool) {
	if app.cache == nil {
		return r, false
	}
	key := publicPageKey(r, actor)
	if key == "" {
		return r, false
	}
	settings := currentSite(r).Ads
	placement := "node-feed"
	if topicID != 0 {
		placement = "topic-post"
	} else if r.URL.Path == "/" {
		placement = "home-feed"
	}
	// Feed ads choose their title and image per visit.
	if settings.Placement(placement) {
		active, err := ads.HasActiveFeed(r.Context(), app.store.pool)
		if err != nil || active {
			return r, false
		}
	}
	readCtx, cancel := context.WithTimeout(r.Context(), publicPageWait)
	value, err := app.cache.Get(readCtx, key).Bytes()
	cancel()
	if err != nil && err != redis.Nil {
		return r, false
	}
	var page publicPageDocument
	if err == nil && json.Unmarshal(value, &page) == nil && page.Body != "" && page.CSP != "" {
		if topicID != 0 {
			if _, err := topics.RecordView(r.Context(), app.store.pool, topicID); err != nil {
				return r, false
			}
		}
		w.Header().Add("Vary", "Accept")
		w.Header().Set("Content-Security-Policy", page.CSP)
		w.Header().Add("Server-Timing", "nextbuf_page_cache;desc=HIT")
		writePage(w, http.StatusOK, []byte(page.Body))
		return r, true
	}
	w.Header().Add("Server-Timing", "nextbuf_page_cache;desc=MISS")
	return r.WithContext(context.WithValue(r.Context(), publicPageCacheKey{}, key)), false
}

func (app *web) savePublicPage(w http.ResponseWriter, r *http.Request, status int, data view, body string) {
	key, _ := r.Context().Value(publicPageCacheKey{}).(string)
	publicThread := data.Kind == "thread" && !data.Topic.Hidden && !data.Topic.Deleted && len(data.Posts) != 0
	if key == "" || status != http.StatusOK || data.User.ID != 0 || data.PreviewThemeName != "" || data.Kind != "list" && !publicThread ||
		len(body) == 0 || len(body) > publicPageMaxSize || w.Header().Get("Set-Cookie") != "" {
		return
	}
	payload, err := json.Marshal(publicPageDocument{Body: body, CSP: w.Header().Get("Content-Security-Policy")})
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), publicPageWait)
	defer cancel()
	_ = app.cache.Set(ctx, key, payload, publicPageTTL).Err()
}
