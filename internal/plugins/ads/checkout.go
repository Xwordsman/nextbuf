package ads

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"nextbuf/internal/forum/points"
)

var requestKeyPattern = regexp.MustCompile(`^[A-Z2-7]{26}$`)

func ValidRequestKey(key string) bool { return requestKeyPattern.MatchString(key) }

type CheckoutResult struct {
	OrderID, PaymentID int64
	Paid               bool
}

// Checkout runs while the buyer's user row is locked, so retries see the first committed result.
func Checkout(ctx context.Context, tx pgx.Tx, owner int64, kind string, months int, quotedTerm, key string, creative Creative) (CheckoutResult, error) {
	var result CheckoutResult
	if !ValidRequestKey(key) {
		return result, ErrInput
	}
	err := tx.QueryRow(ctx, `SELECT id, price > 0 FROM ad_campaigns WHERE owner_id=$1 AND request_key=$2`, owner, key).Scan(&result.OrderID, &result.Paid)
	if !errors.Is(err, pgx.ErrNoRows) {
		return result, err
	}
	err = tx.QueryRow(ctx, `SELECT id FROM ad_checkouts WHERE owner_id=$1 AND request_key=$2`, owner, key).Scan(&result.PaymentID)
	if !errors.Is(err, pgx.ErrNoRows) {
		return result, err
	}
	settings, err := loadSettings(ctx, tx)
	if err != nil {
		return result, err
	}
	if !settings.Enabled || !settings.SelfServe || !canBuy(settings, kind) {
		return result, ErrDisabled
	}
	quote, valid := settings.Quote(kind, months)
	if !valid || quote.FormValue() != quotedTerm {
		return result, ErrQuote
	}
	if err := creative.Validate(kind); err != nil {
		return result, err
	}
	if quote.PriceUnit == PayPoints && quote.Price > 0 {
		if err := requirePoints(ctx, tx); err != nil {
			return result, err
		}
	}
	var count int
	if err := tx.QueryRow(ctx, `SELECT
  (SELECT count(*) FROM ad_campaigns WHERE owner_id=$1 AND status IN ('pending','awaiting_payment')) +
  (SELECT count(*) FROM ad_checkouts WHERE owner_id=$1 AND campaign_id IS NULL AND NOT returned)`, owner).Scan(&count); err != nil {
		return result, err
	}
	if count >= 8 {
		return result, ErrLimit
	}
	creativeID, err := insertCreative(ctx, tx, kind, creative, 0)
	if err != nil {
		return result, err
	}
	if quote.PriceUnit == PayCNY && quote.Price > 0 {
		err := tx.QueryRow(ctx, `INSERT INTO ad_checkouts (owner_id,request_key,kind,duration_months,price,title,creative_id)
  VALUES ($1,$2,$3,$4,$5,$6,$7) RETURNING id`, owner, key, kind, months, quote.Price, creative.Title, creativeID).Scan(&result.PaymentID)
		return result, err
	}
	result.OrderID, err = insertPaidCampaign(ctx, tx, owner, kind, months, quote.Price, quote.PriceUnit, creativeID, key, "")
	if err != nil {
		return result, err
	}
	if quote.Price > 0 {
		if err := points.ChargeAdPurchase(ctx, tx, owner, result.OrderID, quote.Price); err != nil {
			return result, err
		}
		result.Paid = true
	}
	return result, event(ctx, tx, owner, "submitted")
}

func insertPaidCampaign(ctx context.Context, tx pgx.Tx, owner int64, kind string, months int, price int64, unit string, creativeID int64, key, note string) (int64, error) {
	var id int64
	err := tx.QueryRow(ctx, `INSERT INTO ad_campaigns (owner_id,kind,status,price,price_unit,duration_months,pending_id,request_key,paid_at,payment_note)
  VALUES ($1,$2,'pending',$3::bigint,$4,$5,$6,NULLIF($7,''),CASE WHEN $3::bigint>0 THEN statement_timestamp() END,$8) RETURNING id`,
		owner, kind, price, unit, months, creativeID, key, note).Scan(&id)
	return id, err
}

type Payment struct {
	ID, OwnerID, Price, OrderID, CreativeID, Total int64
	Months                                         int
	Kind, Title, Username, Reference, Note         string
	Returned                                       bool
}

func (p Payment) Amount() string    { return priceLabel(p.Price, PayCNY, "") }
func (p Payment) TermLabel() string { return termLabel(p.Months) }
func (p Payment) Label() string     { return (Campaign{Kind: p.Kind}).Label() }
func (p Payment) State() string {
	switch {
	case p.OrderID != 0:
		return "已确认收款"
	case p.Returned:
		return "核对未通过"
	case p.Reference != "":
		return "待核对收款"
	default:
		return "待提交流水号"
	}
}

const checkoutSelect = `SELECT p.id,p.owner_id,p.price,COALESCE(p.campaign_id,0),COALESCE(p.creative_id,0),p.duration_months,
 p.kind,p.title,u.username,p.reference,p.note,p.returned`
const checkoutFrom = ` FROM ad_checkouts p JOIN users u ON u.id=p.owner_id`
const checkoutAccess = `(($2::bigint>0 AND p.owner_id=$2) OR ($2=0 AND p.reference<>''))`

func scanPayment(p *Payment) []any {
	return []any{&p.ID, &p.OwnerID, &p.Price, &p.OrderID, &p.CreativeID, &p.Months, &p.Kind, &p.Title, &p.Username, &p.Reference, &p.Note, &p.Returned}
}

func GetPayment(ctx context.Context, pool *pgxpool.Pool, id, owner int64) (Payment, error) {
	var p Payment
	err := pool.QueryRow(ctx, checkoutSelect+checkoutFrom+` WHERE p.id=$1 AND `+checkoutAccess, id, owner).Scan(scanPayment(&p)...)
	return p, err
}

func Payments(ctx context.Context, pool *pgxpool.Pool, owner, page int64) ([]Payment, error) {
	rows, err := pool.Query(ctx, checkoutSelect+`, count(*) OVER ()`+checkoutFrom+`
  WHERE ($1::bigint>0 AND p.owner_id=$1) OR ($1=0 AND p.reference<>'' AND p.campaign_id IS NULL AND NOT p.returned)
  ORDER BY p.id DESC LIMIT $2 OFFSET $3`, owner, PageSize, (page-1)*PageSize)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Payment, error) {
		var p Payment
		err := row.Scan(append(scanPayment(&p), &p.Total)...)
		return p, err
	})
}

func ChangePayment(ctx context.Context, tx pgx.Tx, actor, id int64, admin bool, action, value string) (int64, error) {
	settings, err := loadSettings(ctx, tx)
	if err != nil {
		return 0, err
	}
	if !settings.Enabled {
		return 0, ErrDisabled
	}
	owner := actor
	if admin {
		owner = 0
	}
	var p Payment
	err = tx.QueryRow(ctx, checkoutSelect+checkoutFrom+` WHERE p.id=$1 AND `+checkoutAccess+` FOR NO KEY UPDATE OF p`, id, owner).Scan(scanPayment(&p)...)
	if err != nil {
		return 0, err
	}
	value = strings.TrimSpace(value)
	if !admin && action == "reference" && p.Reference != "" && strings.EqualFold(p.Reference, value) {
		return p.OrderID, nil
	}
	if admin && (action == "confirm" && p.OrderID != 0 || action == "return" && p.Returned) {
		return p.OrderID, nil
	}
	if p.OrderID != 0 || p.Returned {
		return 0, ErrState
	}
	switch {
	case !admin && action == "reference" && p.Reference == "":
		if value == "" || utf8.RuneCountInString(value) > 100 || strings.ContainsFunc(value, unicode.IsControl) {
			return 0, ErrPaymentReference
		}
		var duplicate bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM ad_checkouts WHERE id<>$1 AND lower(reference)=lower($2)
  AND (campaign_id IS NOT NULL OR owner_id=$3 AND NOT returned))`, id, value, actor).Scan(&duplicate); err != nil {
			return 0, err
		}
		if duplicate {
			return 0, ErrPaymentReference
		}
		_, err = tx.Exec(ctx, `UPDATE ad_checkouts SET reference=$2 WHERE id=$1`, id, value)
	case !admin && action == "cancel" && p.Reference == "":
		if _, err := tx.Exec(ctx, `DELETE FROM ad_checkouts WHERE id=$1`, id); err != nil {
			return 0, err
		}
		_, err = tx.Exec(ctx, `DELETE FROM ad_creatives WHERE id=$1`, p.CreativeID)
	case admin && action == "return" && value != "" && utf8.RuneCountInString(value) <= 240:
		if _, err := tx.Exec(ctx, `UPDATE ad_checkouts SET returned=true,creative_id=NULL,note=$2 WHERE id=$1`, id, value); err != nil {
			return 0, err
		}
		_, err = tx.Exec(ctx, `DELETE FROM ad_creatives WHERE id=$1`, p.CreativeID)
	case admin && action == "confirm" && utf8.RuneCountInString(value) <= 240:
		p.OrderID, err = insertPaidCampaign(ctx, tx, p.OwnerID, p.Kind, p.Months, p.Price, PayCNY, p.CreativeID, "", value)
		if err != nil {
			return 0, err
		}
		_, err = tx.Exec(ctx, `UPDATE ad_checkouts SET campaign_id=$2,creative_id=NULL,note=$3 WHERE id=$1`, id, p.OrderID, value)
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.ConstraintName == "ad_checkouts_settled_reference_idx" {
			return 0, ErrPaymentReference
		}
	default:
		return 0, ErrInput
	}
	if err != nil {
		return 0, err
	}
	return p.OrderID, event(ctx, tx, actor, "checkout_"+action)
}
