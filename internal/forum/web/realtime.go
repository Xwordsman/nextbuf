package web

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const livePath = "/_live"

func writeLiveJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Add("Vary", "Accept")
	_ = json.NewEncoder(w).Encode(value)
}

const (
	liveFeed uint32 = 1 << iota
	liveThread
	liveMember
	liveMessages
	liveOffline
	liveFeedPreference
	liveChat
)

type liveSubscriber struct {
	pending atomic.Uint32
	wake    chan struct{}
}

type liveHub struct {
	mu          sync.Mutex
	online      bool
	subscribers map[string]map[*liveSubscriber]uint32
}

func (h *liveHub) subscribe(keys map[string]uint32) (*liveSubscriber, func(), bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.online {
		return nil, nil, false
	}
	sub := &liveSubscriber{wake: make(chan struct{}, 1)}
	for key, flags := range keys {
		if h.subscribers[key] == nil {
			h.subscribers[key] = make(map[*liveSubscriber]uint32)
		}
		h.subscribers[key][sub] = flags
	}
	return sub, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		for key := range keys {
			delete(h.subscribers[key], sub)
			if len(h.subscribers[key]) == 0 {
				delete(h.subscribers, key)
			}
		}
	}, true
}

func (sub *liveSubscriber) signal(flags uint32) {
	sub.pending.Or(flags)
	select {
	case sub.wake <- struct{}{}:
	default:
	}
}

func (h *liveHub) signal(key string, extra uint32) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for sub, flags := range h.subscribers[key] {
		sub.signal(flags | extra)
	}
}

func (h *liveHub) setOnline(online bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.online = online
	if !online {
		for _, subscribers := range h.subscribers {
			for sub := range subscribers {
				sub.signal(liveOffline)
			}
		}
	}
}

func (h *liveHub) listen(ctx context.Context, pool *pgxpool.Pool) {
	delay := time.Second
	for ctx.Err() == nil {
		connectCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		conn, err := pgx.ConnectConfig(connectCtx, pool.Config().ConnConfig)
		if err == nil {
			_, err = conn.Exec(connectCtx, "LISTEN nextbuf_live")
		}
		cancel()
		if err == nil {
			h.setOnline(true)
			delay = time.Second
			err = h.receive(ctx, pool, conn)
			h.setOnline(false)
		}
		if conn != nil {
			closeCtx, cancel := context.WithTimeout(context.Background(), time.Second)
			_ = conn.Close(closeCtx)
			cancel()
		}
		if ctx.Err() != nil {
			return
		}
		slog.Warn("reconnect realtime listener", "error", err, "retry", delay)
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
			delay = min(delay*2, 30*time.Second)
		}
	}
}

func (h *liveHub) receive(ctx context.Context, pool *pgxpool.Pool, conn *pgx.Conn) error {
	for {
		notification, err := conn.WaitForNotification(ctx)
		if err != nil {
			return err
		}
		key := notification.Payload
		switch {
		case strings.HasPrefix(key, "m:"):
			h.signal("u:"+key[2:], liveMessages)
		case strings.HasPrefix(key, "c:") && len(key) > 2:
			h.signal("u:"+key[2:], liveChat)
		case strings.HasPrefix(key, "n:"):
			if err := h.nodeNotice(ctx, pool, parseAdminNodeID(key[2:])); err != nil {
				return err
			}
		default:
			h.signal(key, 0)
		}
	}
}

func (h *liveHub) nodeNotice(ctx context.Context, pool *pgxpool.Pool, noticeID int64) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	rows, err := pool.Query(ctx, `
		SELECT u.id FROM node_notices nn
		JOIN topics t ON t.id = nn.topic_id AND t.node_id = nn.node_id
		JOIN nodes n ON n.id = nn.node_id AND n.is_public
		JOIN LATERAL (
			SELECT p.user_id FROM node_notification_preferences p
			WHERE p.node_id = nn.node_id AND p.changed_at <= nn.created_at
			AND p.level = CASE nn.kind WHEN 'node_new_topic' THEN 'all' WHEN 'node_hot_topic' THEN 'hot' END
			UNION ALL
			SELECT m.user_id FROM node_memberships m JOIN users member ON member.id = m.user_id
			WHERE m.node_id = nn.node_id AND m.joined_at <= nn.created_at
			AND member.member_preferences #> ARRAY['notification_channels', nn.kind, 'site'] = 'true'::jsonb
			AND NOT EXISTS (SELECT 1 FROM node_notification_preferences p WHERE p.user_id = m.user_id AND p.node_id = m.node_id)
		) audience ON true
		JOIN users u ON u.id = audience.user_id
		WHERE nn.id = $1 AND NOT t.is_hidden AND t.deleted_at IS NULL AND t.author_id <> u.id
		AND u.member_preferences->'notification_site' IS DISTINCT FROM 'false'::jsonb
		AND NOT EXISTS (SELECT 1 FROM user_blocks WHERE (user_id, blocked_id) IN ((u.id, t.author_id), (t.author_id, u.id)))
		AND NOT EXISTS (SELECT 1 FROM user_node_blocks WHERE user_id = u.id AND node_id = n.id)
		AND NOT EXISTS (SELECT 1 FROM topic_notification_preferences WHERE user_id = u.id AND topic_id = t.id AND level = 'muted')
	`, noticeID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return err
		}
		h.signal("u:"+strconv.FormatInt(id, 10), 0)
	}
	return rows.Err()
}

func (s store) liveIdentity(ctx context.Context, r *http.Request) (int64, error) {
	token := preference(r, sessionCookie)
	if token == "" {
		return 0, nil
	}
	hash := sha256.Sum256([]byte(token))
	var id int64
	err := s.pool.QueryRow(ctx, `SELECT u.id `+sessionFrom+` WHERE `+sessionValid+`
		AND NOT ($2 AND g.backend AND t.user_id IS NULL)`, hash[:], currentSite(r).Security.RequireTOTP).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

func (app *web) liveEvents(w http.ResponseWriter, r *http.Request) {
	if !strings.Contains(r.Header.Get("Accept"), "text/event-stream") ||
		r.Header.Get("Sec-Fetch-Site") == "cross-site" || r.Header.Get("Sec-Fetch-Site") == "same-site" {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	keys := make(map[string]uint32, 2)
	query := r.URL.Query()
	if feed := query.Get("feed"); feed != "" {
		switch {
		case feed == "home":
			keys["h:"] = liveFeed
		case strings.HasPrefix(feed, "node:") && slugPattern.MatchString(feed[5:]):
			keys["f:"+feed[5:]] = liveFeed
		case strings.HasPrefix(feed, "tag:") && len(feed) > 4 && validFeedFilter(feed[4:]):
			keys["g:"+feed[4:]] = liveFeed
		default:
			w.WriteHeader(http.StatusBadRequest)
			return
		}
	}
	if query.Has("topic") {
		topic := parseAdminNodeID(query.Get("topic"))
		if topic == 0 || len(keys) != 0 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var public bool
		err := app.store.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM topics t JOIN nodes n ON n.id = t.node_id
			WHERE t.id = $1 AND n.is_public AND NOT t.is_hidden AND t.deleted_at IS NULL)`, topic).Scan(&public)
		if err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if !public {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		keys["t:"+strconv.FormatInt(topic, 10)] = liveThread
	}
	id, err := app.store.liveIdentity(ctx, r)
	if err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	if id != 0 {
		keys["u:"+strconv.FormatInt(id, 10)] = liveMember
		if query.Get("chat") == "1" {
			keys["c:"] = liveChat
		}
		if query.Get("feed") != "" {
			keys["p:"+strconv.FormatInt(id, 10)] = liveFeed | liveFeedPreference
		}
	}
	if len(keys) == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if app.live == nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	sub, unsubscribe, online := app.live.subscribe(keys)
	if !online {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	defer unsubscribe()
	cancel()
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "private, no-store, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	controller := http.NewResponseController(w)
	write := func(data string) error {
		_ = controller.SetWriteDeadline(time.Now().Add(5 * time.Second))
		if _, err := fmt.Fprint(w, data); err != nil {
			return err
		}
		return controller.Flush()
	}
	if err := write("event: ready\ndata: 1\n\n"); err != nil {
		return
	}
	heartbeat := time.NewTicker(25 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-heartbeat.C:
			if err := write(": heartbeat\n\n"); err != nil {
				return
			}
		case <-sub.wake:
			select {
			case <-r.Context().Done():
				return
			case <-time.After(120 * time.Millisecond):
			}
			flags := sub.pending.Swap(0)
			if flags&liveOffline != 0 {
				return
			}
			if flags&(liveMember|liveFeedPreference|liveChat) != 0 {
				ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
				current, err := app.store.liveIdentity(ctx, r)
				cancel()
				if err != nil || current != id {
					return
				}
			}
			flags &^= liveFeedPreference
			if flags != 0 {
				if err := write("event: change\ndata: " + strconv.FormatUint(uint64(flags), 10) + "\n\n"); err != nil {
					return
				}
			}
		}
	}
}
