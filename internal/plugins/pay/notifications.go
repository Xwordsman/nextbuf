package pay

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var nonPublicNetworks = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.PrefixFrom(netip.AddrFrom4([4]byte{192, 88, 99}), 24), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"), netip.PrefixFrom(netip.AddrFrom16([16]byte{0x20, 0x01}), 23),
	netip.MustParsePrefix("2001:db8::/32"), netip.PrefixFrom(netip.AddrFrom16([16]byte{0x20, 0x02}), 16),
	netip.PrefixFrom(netip.AddrFrom16([16]byte{0x3f, 0xff}), 20),
}

var globalIPv6 = netip.PrefixFrom(netip.AddrFrom16([16]byte{0x20}), 3)

func publicIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Zone() != "" || ip.Is6() && !globalIPv6.Contains(ip) {
		return false
	}
	for _, prefix := range nonPublicNetworks {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}

func dialCallback(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil || port != "443" {
		return nil, ErrInvalid
	}
	addresses, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	dialer := net.Dialer{Timeout: 3 * time.Second}
	for _, ip := range addresses {
		if publicIP(ip) {
			conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			if err == nil {
				return conn, nil
			}
		}
	}
	return nil, errors.New("no reachable public address for callback")
}

func deliver(ctx context.Context, client *http.Client, order Order, key string) string {
	if !publicURL(order.NotifyURL) || key == "" {
		return "回调地址或商户密钥无效"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, order.NotifyURL, strings.NewReader(order.message(key).Encode()))
	if err != nil {
		return "无法构建回调请求"
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", "NextBuf-EPay-Notify/1.0")
	response, err := client.Do(req)
	if err != nil {
		return "无法建立 HTTPS 连接"
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "商户响应 HTTP " + strconv.Itoa(response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, 513))
	if err != nil || len(body) > 512 || !strings.EqualFold(strings.TrimSpace(string(body)), "success") {
		return "商户响应应为 success"
	}
	return ""
}

func RetryNotification(ctx context.Context, tx pgx.Tx, id, actor int64, admin bool) error {
	result, err := tx.Exec(ctx, `UPDATE epay_notifications n SET attempts=0,next_attempt=now(),lease='',error=''
		FROM epay_orders o JOIN epay_merchants m ON m.id=o.merchant_id
		WHERE n.order_id=o.id AND o.id=$1 AND o.paid_at IS NOT NULL AND ($3 OR m.owner_id=$2) AND n.delivered_at IS NULL
		AND n.error<>'' AND (n.lease='' OR n.next_attempt<=now())`, id, actor, admin)
	if err == nil && result.RowsAffected() == 0 {
		return ErrUnavailable
	}
	return err
}

func runNotification(ctx context.Context, pool *pgxpool.Pool, client *http.Client) (bool, error) {
	lease := rand.Text()
	var order Order
	var key string
	err := scanOrder(pool.QueryRow(ctx, `WITH due AS (
			SELECT order_id FROM epay_notifications WHERE delivered_at IS NULL AND attempts<8 AND next_attempt<=now()
			AND EXISTS (SELECT FROM epay_orders WHERE id=order_id AND paid_at IS NOT NULL)
			ORDER BY next_attempt,order_id LIMIT 1 FOR UPDATE SKIP LOCKED
		), claimed AS (
			UPDATE epay_notifications n SET lease=$1,next_attempt=now()+interval '30 seconds'
			FROM due WHERE n.order_id=due.order_id RETURNING n.order_id,n.attempts
		)
		SELECT `+orderFields+`,m.signing_key,c.attempts FROM claimed c JOIN epay_orders o ON o.id=c.order_id
		JOIN epay_merchants m ON m.id=o.merchant_id`, lease), &order, &key, &order.Attempts)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	issue := "回调地址与商户网站不同源"
	if order.callbackAllowed() {
		issue = deliver(ctx, client, order, key)
	}
	delay := min(3600, 30<<order.Attempts)
	_, err = pool.Exec(ctx, `UPDATE epay_notifications SET attempts=attempts+1,lease='',error=$3,
		delivered_at=CASE WHEN $3='' THEN now() END,
		next_attempt=now()+make_interval(secs=>CASE WHEN attempts+1>=8 THEN 0 ELSE $4::int END)
		WHERE order_id=$1 AND lease=$2`, order.ID, lease, issue, delay)
	return true, err
}

func RunNotifications(ctx context.Context, pool *pgxpool.Pool) {
	transport := &http.Transport{DialContext: dialCallback, TLSHandshakeTimeout: 3 * time.Second, DisableKeepAlives: true, MaxResponseHeaderBytes: 16 << 10}
	client := &http.Client{Transport: transport, Timeout: 6 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		processed, err := runNotification(ctx, pool, client)
		if err != nil && ctx.Err() == nil {
			slog.ErrorContext(ctx, "process EPay notification", "error", err)
		}
		if processed && err == nil {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
