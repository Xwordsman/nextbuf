package web

import (
	"net/http"
	"strconv"
	"strings"
)

const activitySuccessCookie = "nextbuf_activity_success"

func setActivitySuccess(w http.ResponseWriter, r *http.Request, path string, userID int64, action string) {
	writeActivitySuccessCookie(w, r, path, strconv.FormatInt(userID, 10)+":"+action, 60)
}

func takeActivitySuccess(w http.ResponseWriter, r *http.Request, path string, userID int64) string {
	value := preference(r, activitySuccessCookie)
	if value == "" {
		return ""
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeActivitySuccessCookie(w, r, path, "", -1)
	owner, payload, _ := strings.Cut(value, ":")
	if userID == 0 || owner != strconv.FormatInt(userID, 10) {
		return ""
	}
	if action, ok := strings.CutPrefix(payload, "topic-management:"); ok {
		return threadManagementNotice(action)
	}
	switch payload {
	case "blackhouse:apply":
		return "已执行小黑屋处罚。"
	case "blackhouse:revoke":
		return "已解除小黑屋处罚。"
	case "tip":
		return tipSuccessMessage
	}
	return postEnhanceSuccessMessage(payload)
}

func writeActivitySuccessCookie(w http.ResponseWriter, r *http.Request, path, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: activitySuccessCookie, Value: value, Path: path, MaxAge: maxAge,
		HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteLaxMode})
}
