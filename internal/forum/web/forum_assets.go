package web

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"nextbuf/internal/plugins/ads"
	"nextbuf/internal/plugins/aiagents"
	"nextbuf/internal/plugins/blackhouse"
	"nextbuf/internal/plugins/checkin"
	"nextbuf/internal/plugins/markdown"
	"nextbuf/internal/plugins/oauth"
	"nextbuf/internal/plugins/onlineusers"
	"nextbuf/internal/plugins/pay"
	"nextbuf/internal/plugins/postenhance"
	"nextbuf/internal/plugins/shop"
	"nextbuf/internal/plugins/tip"
	"nextbuf/internal/plugins/usercard"
	"nextbuf/internal/plugins/verify"
	"nextbuf/internal/themes"
	defaulttheme "nextbuf/internal/themes/default"
)

const shopStylesheetURL = "/assets/plugins/shop/shop.css"

type browserBundle struct {
	path    string
	content []byte
	gzip    []byte
}

var forumAssets = buildForumAssets()

func buildForumAssets() (assets struct {
	style, site, thread, member browserBundle
	colors                      *http.ServeMux
}) {
	sources := http.NewServeMux()
	for _, register := range []func(*http.ServeMux){
		defaulttheme.RegisterAssets, ads.RegisterAssets, aiagents.RegisterAssets, blackhouse.RegisterAssets,
		checkin.RegisterAssets, markdown.RegisterAssets, oauth.RegisterAssets,
		onlineusers.RegisterAssets, pay.RegisterAssets, postenhance.RegisterAssets,
		tip.RegisterAssets, usercard.RegisterAssets, verify.RegisterAssets,
	} {
		register(sources)
	}
	sources.HandleFunc("GET "+shopStylesheetURL, serveShopStylesheet)
	assets.colors = sources

	bundle := func(name, ext, separator string, urls ...string) browserBundle {
		var body bytes.Buffer
		for _, path := range urls {
			resource := readAsset(sources, path)
			if resource.status != http.StatusOK {
				panic(fmt.Sprintf("bundle %s: %s returned %d", name, path, resource.status))
			}
			if ext == ".js" {
				body.WriteString("(() => {\n")
			}
			body.Write(resource.Bytes())
			if ext == ".js" {
				body.WriteString("\n})();")
			}
			body.WriteString(separator)
		}
		content := body.Bytes()
		return browserBundle{path: "/assets/" + name + "-" + themes.AssetVersion(content) + ext, content: content, gzip: gzipContent(content)}
	}
	assets.style = bundle("community", ".css", "\n",
		defaulttheme.StylesheetURL, defaulttheme.HomeStylesheetURL, verify.BadgeStylesheetURL,
		ads.StylesheetURL, verify.StylesheetURL, pay.StylesheetURL, oauth.StylesheetURL,
		checkin.StylesheetURL, markdown.StylesheetURL, onlineusers.StylesheetURL,
		postenhance.ActivityPanelsStylesheetURL, usercard.StylesheetURL, shopStylesheetURL,
		blackhouse.StylesheetURL, tip.StylesheetURL, aiagents.ReplyStylesheetURL,
	)
	assets.site = bundle("community", ".js", "\n;\n",
		ads.PlacementScriptURL, checkin.DialogScriptURL, usercard.ScriptURL,
		defaulttheme.NavigationProgressURL, defaulttheme.AccountMenuURL, defaulttheme.AuthDialogURL,
		defaulttheme.RealtimeURL, defaulttheme.ActivityToastURL, defaulttheme.FeedLayoutURL,
		defaulttheme.CommunityAccessURL,
	)
	assets.thread = bundle("thread", ".js", "\n;\n",
		defaulttheme.ThreadTimelineURL, tip.ScriptURL, defaulttheme.ThreadReplyURL,
		defaulttheme.ReplyActionsURL, defaulttheme.ThreadMoveURL, defaulttheme.ThreadReportURL,
		defaulttheme.ThreadShareURL, defaulttheme.ThreadHighlightURL, postenhance.LotteryDetailScriptURL,
		defaulttheme.ThreadScrollURL, defaulttheme.ThreadRelatedURL, aiagents.ReplyScriptURL,
	)
	assets.member = bundle("member", ".js", "\n;\n",
		defaulttheme.PrivatePanelURL, blackhouse.ScriptURL, defaulttheme.MemberAccountURL,
		defaulttheme.TopicComposerURL, onlineusers.ScriptURL, checkin.AutomaticScriptURL,
		defaulttheme.TrustReadingURL,
	)
	return assets
}

type assetBuffer struct {
	bytes.Buffer
	header http.Header
	status int
}

func (a *assetBuffer) Header() http.Header  { return a.header }
func (a *assetBuffer) WriteHeader(code int) { a.status = code }

func readAsset(mux *http.ServeMux, path string) *assetBuffer {
	request, err := http.NewRequest(http.MethodGet, path, nil)
	if err != nil {
		panic(err)
	}
	asset := &assetBuffer{header: make(http.Header), status: http.StatusOK}
	mux.ServeHTTP(asset, request)
	return asset
}

func serveShopStylesheet(w http.ResponseWriter, r *http.Request) {
	http.ServeFileFS(w, r, shop.Files, "static/shop.css")
}

var gzipWriters = sync.Pool{New: func() any { return gzip.NewWriter(nil) }}

func gzipContent(content []byte) []byte {
	var compressed bytes.Buffer
	writer := gzipWriters.Get().(*gzip.Writer)
	writer.Reset(&compressed)
	_, _ = writer.Write(content)
	_ = writer.Close()
	writer.Reset(nil)
	gzipWriters.Put(writer)
	return compressed.Bytes()
}

func acceptsGzip(r *http.Request) bool {
	for _, value := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		name, param, _ := strings.Cut(value, ";")
		if !strings.EqualFold(strings.TrimSpace(name), "gzip") {
			continue
		}
		if param = strings.TrimSpace(param); param == "" {
			return true
		}
		weight, err := strconv.ParseFloat(strings.TrimPrefix(param, "q="), 64)
		return err == nil && strings.HasPrefix(param, "q=") && weight > 0 && weight <= 1
	}
	return false
}

func serveBrowserBundle(w http.ResponseWriter, r *http.Request, name, contentType string, plain, compressed []byte) {
	w.Header().Add("Vary", "Accept-Encoding")
	if r.Header.Get("Range") == "" && acceptsGzip(r) {
		w.Header().Set("Content-Encoding", "gzip")
		if len(compressed) == 0 {
			compressed = gzipContent(plain)
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(compressed)))
		plain = compressed
	}
	themes.ServeImmutableAsset(w, r, name, contentType, bytes.NewReader(plain))
}

func registerForumAssets(mux *http.ServeMux) {
	for _, asset := range []browserBundle{forumAssets.site, forumAssets.thread, forumAssets.member} {
		mux.HandleFunc("GET "+asset.path, func(w http.ResponseWriter, r *http.Request) {
			serveBrowserBundle(w, r, asset.path, "text/javascript; charset=utf-8", asset.content, asset.gzip)
		})
	}
	mux.HandleFunc("GET "+forumAssets.style.path, func(w http.ResponseWriter, r *http.Request) {
		serveBrowserBundle(w, r, "community.css", "text/css; charset=utf-8", forumAssets.style.content, forumAssets.style.gzip)
	})
	mux.HandleFunc("GET "+forumAssets.style.path+"/{colors}", func(w http.ResponseWriter, r *http.Request) {
		onlineColor, editorColor, ok := strings.Cut(r.PathValue("colors"), "-")
		if !ok || onlineColor == "none" && editorColor == "none" {
			http.NotFound(w, r)
			return
		}
		var body bytes.Buffer
		body.Write(forumAssets.style.content)
		for _, option := range []struct{ value, prefix string }{
			{onlineColor, "/assets/plugins/online-dot/"},
			{editorColor, "/assets/plugins/markdown-color/"},
		} {
			if option.value == "none" {
				continue
			}
			if !topicHighlightHex.MatchString("#" + option.value) {
				http.NotFound(w, r)
				return
			}
			resource := readAsset(forumAssets.colors, option.prefix+option.value)
			if resource.status != http.StatusOK {
				http.NotFound(w, r)
				return
			}
			body.Write(resource.Bytes())
			body.WriteByte('\n')
		}
		serveBrowserBundle(w, r, "community.css", "text/css; charset=utf-8", body.Bytes(), nil)
	})
}

func (data view) Stylesheet() string {
	if data.AdminPage {
		return defaulttheme.StylesheetURL
	}
	color := func(path string) string {
		if path == "" {
			return "none"
		}
		return path[strings.LastIndexByte(path, '/')+1:]
	}
	onlineColor := color(data.Site.OnlineUsers.DotStylesheet())
	editorColor := color(data.Site.Markdown.ColorStylesheet())
	if onlineColor == "none" && editorColor == "none" {
		return forumAssets.style.path
	}
	return forumAssets.style.path + "/" + onlineColor + "-" + editorColor
}
