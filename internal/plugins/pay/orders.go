package pay

import (
	"context"
	"crypto/rand"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"nextbuf/internal/forum/points"
)

type Order struct {
	ID, MerchantID, BuyerID           int64
	Trade, Reference, Type, Name      string
	Cents, Coins, Fee                 int64
	FeeRecipientID                    int64
	NotifyURL, ReturnURL, Param       string
	CallbackOrigin                    *string
	Created                           time.Time
	PaidAt                            *time.Time
	Closed                            bool
	MerchantName, Notice, NoticeError string
	Currency, LegacyResponse          string
	CanRetry                          bool
	Attempts                          int
	Total                             int64
}

func (o Order) Money() string { return Decimal(o.Cents) }
func (o Order) Net() int64    { return o.Coins - o.Fee }
func (o Order) Paid() bool    { return o.PaidAt != nil }
func (o Order) Status() int {
	if o.Paid() {
		return 1
	}
	if o.Closed {
		return 2
	}
	return 0
}

const orderFields = `o.id,o.merchant_id,COALESCE(o.buyer_id,0),o.trade_no,o.out_trade_no,o.payment_type,o.name,o.cents,o.coins,o.fee,COALESCE(o.fee_recipient_id,0),o.notify_url,o.return_url,o.param,o.created_at,o.paid_at,o.closed,o.callback_origin`

func scanOrder(row pgx.Row, o *Order, extra ...any) error {
	fields := []any{&o.ID, &o.MerchantID, &o.BuyerID, &o.Trade, &o.Reference, &o.Type, &o.Name, &o.Cents, &o.Coins, &o.Fee, &o.FeeRecipientID, &o.NotifyURL, &o.ReturnURL, &o.Param, &o.Created, &o.PaidAt, &o.Closed, &o.CallbackOrigin}
	return row.Scan(append(fields, extra...)...)
}

func CreateOrder(ctx context.Context, pool *pgxpool.Pool, values url.Values) (Order, string, error) {
	var order Order
	for key, entries := range values {
		if (key != "sign" && key != "sign_type" && !slices.Contains(signKeys, key)) || len(entries) != 1 || !text(entries[0], 1024) || ambiguousField.MatchString(entries[0]) {
			return order, "", ErrInvalid
		}
	}
	pid, err := strconv.ParseInt(values.Get("pid"), 10, 64)
	cents, moneyOK := ParseDecimal(values.Get("money"))
	ref, kind, name, param := values.Get("out_trade_no"), values.Get("type"), values.Get("name"), values.Get("param")
	if kind == "" {
		kind = "nb"
	}
	if name == "" {
		name = "在线充值"
	}
	if err != nil || pid < 1 || !moneyOK || cents < 1 || cents > MaxCents || !orderNumber.MatchString(ref) || !payType.MatchString(kind) || !text(name, 120) || !text(param, 256) {
		return order, "", ErrInvalid
	}
	var back string
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		s, err := LockSettings(ctx, tx)
		if err != nil {
			return err
		}
		m, err := terms(ctx, tx, pid, s)
		if err != nil {
			return err
		}
		if m.Status != "active" {
			return ErrUnavailable
		}
		if !verify(values, m.Key, m.PublicKey) {
			return ErrSignature
		}
		notify, ret := values.Get("notify_url"), values.Get("return_url")
		if notify == "" {
			notify = m.NotifyURL
		}
		if ret == "" {
			ret = m.ReturnURL
		}
		// Accept signed endpoints on the reviewed merchant origin and freeze them per order.
		if !SameOrigin(notify, m.Website) || ret != "" && !SameOrigin(ret, m.Website) {
			return ErrInvalid
		}
		coins, fee := amount(cents, m.Rate, m.Fee)
		_, err = tx.Exec(ctx, `INSERT INTO epay_orders (trade_no,merchant_id,out_trade_no,payment_type,name,cents,coins,fee,notify_url,return_url,param,callback_origin)
            VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12) ON CONFLICT (merchant_id,out_trade_no) DO NOTHING`,
			rand.Text(), pid, ref, kind, name, cents, coins, fee, notify, ret, param, m.Website)
		if err != nil {
			return err
		}
		err = scanOrder(tx.QueryRow(ctx, `SELECT `+orderFields+` FROM epay_orders o WHERE o.merchant_id=$1 AND o.out_trade_no=$2`, pid, ref), &order)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrInvalid
		}
		if err != nil {
			return err
		}
		if order.Cents != cents || order.Type != kind || order.Name != name || order.Param != param || values.Get("notify_url") != "" && order.NotifyURL != notify || values.Get("return_url") != "" && order.ReturnURL != ret {
			return ErrConflict
		}
		if order.Closed {
			return ErrClosed
		}
		if order.Paid() {
			back = order.redirect(m.Key, m.Website)
		}
		return nil
	})
	return order, back, err
}

func Cashier(ctx context.Context, pool *pgxpool.Pool, trade string, buyer int64) (Order, error) {
	var order Order
	err := scanOrder(pool.QueryRow(ctx, `SELECT `+orderFields+`,m.name,m.currency FROM epay_orders o JOIN epay_merchants m ON m.id=o.merchant_id
        WHERE o.trade_no=$1 AND (o.buyer_id=$2 OR o.paid_at IS NULL AND m.status='active' AND m.owner_id IS NOT NULL)`, trade, buyer), &order, &order.MerchantName, &order.Currency)
	return order, err
}

func Pay(ctx context.Context, pool *pgxpool.Pool, trade string, buyer int64) (string, error) {
	var back string
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		s, err := LockSettings(ctx, tx)
		if err != nil {
			return err
		}
		var pid, owner, feeRecipient int64
		if err = tx.QueryRow(ctx, `SELECT o.merchant_id,COALESCE(m.owner_id,0),
			COALESCE((SELECT id FROM users WHERE id = $2 AND o.paid_at IS NULL AND NOT o.closed AND o.fee > 0), 0) FROM epay_orders o
            JOIN epay_merchants m ON m.id=o.merchant_id WHERE o.trade_no=$1`, trade, s.TreasuryUID).Scan(&pid, &owner, &feeRecipient); err != nil {
			return err
		}
		if owner == 0 {
			return ErrUnavailable
		}
		if buyer == owner {
			return ErrOwner
		}
		if err := points.LockUsers(ctx, tx, buyer, owner, feeRecipient); err != nil {
			return err
		}
		m, err := terms(ctx, tx, pid, s)
		if err != nil {
			return err
		}
		if m.Owner != owner {
			return ErrUnavailable
		}
		var order Order
		err = scanOrder(tx.QueryRow(ctx, `SELECT `+orderFields+` FROM epay_orders o WHERE o.trade_no=$1 FOR NO KEY UPDATE`, trade), &order)
		if err != nil {
			return err
		}
		if order.Closed {
			return ErrClosed
		}
		if order.Paid() {
			if order.BuyerID != buyer {
				return ErrPaid
			}
			back = order.redirect(m.Key, m.Website)
			return nil
		}
		if m.Status != "active" {
			return ErrUnavailable
		}
		if order.NotifyURL != "" && !order.callbackAllowed() {
			return ErrInvalid
		}
		var allowed bool
		err = tx.QueryRow(ctx, `SELECT count(*)=2 AND COALESCE(bool_and(NOT is_bot AND COALESCE(suspended_until<=now(),true)),false)
            AND bool_and(id<>$1 OR COALESCE(silenced_until<=now(),true)) FROM users WHERE id IN ($1,$2)`, buyer, m.Owner).Scan(&allowed)
		if err != nil {
			return err
		}
		if !allowed {
			return ErrAccount
		}
		if err = points.SettleEPay(ctx, tx, order.ID, buyer, m.Owner, order.Coins, order.Net(), feeRecipient); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `UPDATE epay_orders SET buyer_id=$2,paid_at=statement_timestamp(),fee_recipient_id=NULLIF($3::bigint, 0) WHERE id=$1`, order.ID, buyer, feeRecipient); err != nil {
			return err
		}
		if order.NotifyURL != "" {
			if _, err = tx.Exec(ctx, `INSERT INTO epay_notifications (order_id) VALUES ($1)`, order.ID); err != nil {
				return err
			}
		}
		if err = Event(ctx, tx, "epay_order_paid", buyer); err != nil {
			return err
		}
		back = order.redirect(m.Key, m.Website)
		return nil
	})
	return back, err
}

func (o Order) callbackAllowed() bool {
	if o.CallbackOrigin == nil {
		return publicURL(o.NotifyURL)
	}
	return SameOrigin(o.NotifyURL, *o.CallbackOrigin)
}

func (o Order) message(key string) url.Values {
	values := url.Values{"pid": {strconv.FormatInt(o.MerchantID, 10)}, "trade_no": {o.Trade}, "out_trade_no": {o.Reference}, "type": {o.Type},
		"name": {o.Name}, "money": {o.Money()}, "trade_status": {"TRADE_SUCCESS"}, "param": {o.Param}, "sign_type": {"MD5"}}
	values.Set("sign", signature(values, key))
	return values
}

func (o Order) redirect(key, website string) string {
	if !SameOrigin(o.ReturnURL, website) {
		return ""
	}
	u, _ := url.Parse(o.ReturnURL)
	query := u.Query()
	for k, v := range o.message(key) {
		query[k] = v
	}
	u.RawQuery = query.Encode()
	return u.String()
}

func Orders(ctx context.Context, pool *pgxpool.Pool, member, page int64) ([]Order, error) {
	rows, err := pool.Query(ctx, `SELECT `+orderFields+`,m.name,m.currency,CASE WHEN n.delivered_at IS NOT NULL THEN '已送达'
        WHEN n.attempts>=8 THEN '通知失败' WHEN n.order_id IS NOT NULL THEN '待通知' ELSE '—' END,COALESCE(n.attempts,0),
        COALESCE(n.error,''),COALESCE(CASE WHEN $1::bigint=0 OR m.owner_id=$1 THEN n.legacy_response END,''),
        COALESCE(o.paid_at IS NOT NULL AND ($1::bigint=0 OR m.owner_id=$1) AND n.delivered_at IS NULL AND n.error<>''
            AND (n.lease='' OR n.next_attempt<=now()),false),count(*) OVER ()
        FROM epay_orders o JOIN epay_merchants m ON m.id=o.merchant_id LEFT JOIN epay_notifications n ON n.order_id=o.id
        WHERE ($1::bigint=0 OR m.owner_id=$1 OR o.buyer_id=$1) ORDER BY o.id DESC LIMIT $3 OFFSET $2`, member, (page-1)*PageSize, PageSize)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var orders []Order
	for rows.Next() {
		var o Order
		if err := scanOrder(rows, &o, &o.MerchantName, &o.Currency, &o.Notice, &o.Attempts, &o.NoticeError, &o.LegacyResponse, &o.CanRetry, &o.Total); err != nil {
			return nil, err
		}
		orders = append(orders, o)
	}
	return orders, rows.Err()
}

func Lookup(ctx context.Context, pool *pgxpool.Pool, pid int64, key, action, trade, reference string) (map[string]any, error) {
	var out map[string]any
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		s, err := LockSettings(ctx, tx)
		if err != nil {
			return err
		}
		m, err := terms(ctx, tx, pid, s)
		if errors.Is(err, ErrUnavailable) {
			return ErrSignature
		}
		if err != nil {
			return err
		}
		if !m.validKey(key) {
			return ErrSignature
		}
		switch action {
		case "order":
			if trade != "" && !ValidTrade(trade) || trade == "" && !orderNumber.MatchString(reference) {
				return ErrInvalid
			}
			var o Order
			err = scanOrder(tx.QueryRow(ctx, `SELECT `+orderFields+` FROM epay_orders o WHERE o.merchant_id=$1
                AND (o.trade_no=$2 OR $2='' AND o.out_trade_no=$3)`, pid, trade, reference), &o)
			if err != nil {
				return err
			}
			paid := ""
			if o.PaidAt != nil {
				paid = o.PaidAt.Format(time.DateTime)
			}
			out = map[string]any{"code": 1, "msg": "查询订单成功", "pid": pid, "trade_no": o.Trade, "out_trade_no": o.Reference, "type": o.Type, "name": o.Name, "money": o.Money(),
				"addtime": o.Created.Format(time.DateTime), "endtime": paid, "status": o.Status()}
		case "query":
			var count, cents, net int64
			if err := tx.QueryRow(ctx, `SELECT count(*),COALESCE(sum(cents),0),COALESCE(sum(coins-fee),0) FROM epay_orders WHERE merchant_id=$1 AND paid_at IS NOT NULL`, pid).Scan(&count, &cents, &net); err != nil {
				return err
			}
			active := 0
			if m.Status == "active" {
				active = 1
			}
			out = map[string]any{"code": 1, "msg": "查询成功", "pid": pid, "name": m.Name, "url": m.Website, "active": active, "orders": count, "money": Decimal(cents),
				"net_coins": net, "fee_rate": Decimal(m.Fee), "currency": m.Currency, "exchange_rate": Decimal(m.Rate)}
		default:
			return ErrInvalid
		}
		return nil
	})
	return out, err
}
