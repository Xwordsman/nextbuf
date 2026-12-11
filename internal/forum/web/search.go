package web

import (
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

type searchClient struct {
	userID int64
	ip     netip.Addr
}

type searchAttempt struct {
	keyword string
	started time.Time
}

type searchLimiter struct {
	mu        sync.Mutex
	attempts  map[searchClient]searchAttempt
	nextSweep time.Time
}

func (l *searchLimiter) wait(client searchClient, keyword string, cooldown time.Duration, now time.Time) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !now.Before(l.nextSweep) {
		for key, attempt := range l.attempts {
			if now.Sub(attempt.started) >= maxSearchCooldown*time.Second {
				delete(l.attempts, key)
			}
		}
		l.nextSweep = now.Add(15 * time.Second)
	}
	last, exists := l.attempts[client]
	if exists {
		if last.keyword == keyword {
			return 0
		}
		if remaining := cooldown - now.Sub(last.started); remaining > 0 {
			return remaining
		}
	}
	if !exists && len(l.attempts) >= 16384 {
		return l.nextSweep.Sub(now)
	}
	if l.attempts == nil {
		l.attempts = make(map[searchClient]searchAttempt)
	}
	l.attempts[client] = searchAttempt{keyword: keyword, started: now}
	return 0
}

func (app *web) validateSearch(w http.ResponseWriter, r *http.Request, keyword string, settings searchSettings) bool {
	if !settings.Enabled {
		app.render(w, r, http.StatusForbidden, view{Kind: "problem", Status: http.StatusForbidden,
			Title: "站内搜索已关闭", Description: "你仍可以通过主题列表和节点浏览社区。"})
		return false
	}
	if utf8.RuneCountInString(keyword) < settings.MinLength {
		app.render(w, r, http.StatusBadRequest, view{Kind: "problem", Status: http.StatusBadRequest, Search: keyword,
			Title: "搜索词太短", Description: "请输入至少 " + strconv.Itoa(settings.MinLength) + " 个字符。"})
		return false
	}
	return true
}

func (app *web) allowSearch(w http.ResponseWriter, r *http.Request, keyword string, actor sessionUser, seconds int) bool {
	if seconds == 0 {
		return true
	}
	client := searchClient{userID: actor.ID}
	if actor.ID == 0 {
		client.ip = app.clientIP(r)
	}
	wait := app.searchLimiter.wait(client, strings.ToLower(keyword), time.Duration(seconds)*time.Second, time.Now())
	if wait <= 0 {
		return true
	}
	delay := strconv.FormatInt(int64((wait+time.Second-1)/time.Second), 10)
	w.Header().Set("Retry-After", delay)
	app.render(w, r, http.StatusTooManyRequests, view{Kind: "problem", Status: http.StatusTooManyRequests, Search: keyword, User: actor,
		Title: "搜索间隔过短", Description: "请等待 " + delay + " 秒后再搜索。"})
	return false
}
