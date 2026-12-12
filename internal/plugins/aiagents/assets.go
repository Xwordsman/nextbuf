package aiagents

import (
	"bytes"
	_ "embed"
	"net/http"

	"nextbuf/internal/themes"
)

//go:embed static/admin.css
var adminStylesheet []byte

//go:embed static/reply.css
var replyStylesheet []byte

//go:embed static/reply.js
var replyScript []byte

var AdminStylesheetURL = "/assets/plugins/ai-agents-admin-" + themes.AssetVersion(adminStylesheet) + ".css"
var ReplyStylesheetURL = "/assets/plugins/ai-agents-reply-" + themes.AssetVersion(replyStylesheet) + ".css"
var ReplyScriptURL = "/assets/plugins/ai-agents-reply-" + themes.AssetVersion(replyScript) + ".js"

func RegisterAssets(mux *http.ServeMux) {
	mux.HandleFunc("GET "+AdminStylesheetURL, func(w http.ResponseWriter, r *http.Request) {
		themes.ServeImmutableAsset(w, r, "admin.css", "text/css; charset=utf-8", bytes.NewReader(adminStylesheet))
	})
	mux.HandleFunc("GET "+ReplyStylesheetURL, func(w http.ResponseWriter, r *http.Request) {
		themes.ServeImmutableAsset(w, r, "reply.css", "text/css; charset=utf-8", bytes.NewReader(replyStylesheet))
	})
	mux.HandleFunc("GET "+ReplyScriptURL, func(w http.ResponseWriter, r *http.Request) {
		themes.ServeImmutableAsset(w, r, "reply.js", "text/javascript; charset=utf-8", bytes.NewReader(replyScript))
	})
}
