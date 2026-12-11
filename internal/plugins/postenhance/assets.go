package postenhance

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"fmt"
	"net/http"

	"nextbuf/internal/themes"
)

//go:embed static/lottery-date-time.js
var lotteryDateTimeScript []byte

//go:embed static/lottery-date-time.css
var lotteryDateTimeStylesheet []byte

//go:embed static/activity-panels.css
var activityPanelsStylesheet []byte

//go:embed static/lottery-detail.js
var lotteryDetailScript []byte

var LotteryDateTimeScriptURL = fmt.Sprintf("/assets/plugins/lottery-date-time-%x.js", sha256.Sum256(lotteryDateTimeScript))
var LotteryDateTimeStylesheetURL = fmt.Sprintf("/assets/plugins/lottery-date-time-%x.css", sha256.Sum256(lotteryDateTimeStylesheet))
var ActivityPanelsStylesheetURL = fmt.Sprintf("/assets/plugins/activity-panels-%x.css", sha256.Sum256(activityPanelsStylesheet))
var LotteryDetailScriptURL = fmt.Sprintf("/assets/plugins/lottery-detail-%x.js", sha256.Sum256(lotteryDetailScript))

func RegisterAssets(mux *http.ServeMux) {
	mux.HandleFunc("GET "+LotteryDateTimeScriptURL, func(w http.ResponseWriter, r *http.Request) {
		themes.ServeImmutableAsset(w, r, "lottery-date-time.js", "text/javascript; charset=utf-8", bytes.NewReader(lotteryDateTimeScript))
	})
	mux.HandleFunc("GET "+LotteryDateTimeStylesheetURL, func(w http.ResponseWriter, r *http.Request) {
		themes.ServeImmutableAsset(w, r, "lottery-date-time.css", "text/css; charset=utf-8", bytes.NewReader(lotteryDateTimeStylesheet))
	})
	mux.HandleFunc("GET "+ActivityPanelsStylesheetURL, func(w http.ResponseWriter, r *http.Request) {
		themes.ServeImmutableAsset(w, r, "activity-panels.css", "text/css; charset=utf-8", bytes.NewReader(activityPanelsStylesheet))
	})
	mux.HandleFunc("GET "+LotteryDetailScriptURL, func(w http.ResponseWriter, r *http.Request) {
		themes.ServeImmutableAsset(w, r, "lottery-detail.js", "text/javascript; charset=utf-8", bytes.NewReader(lotteryDetailScript))
	})
}
