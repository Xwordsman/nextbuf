package ads

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

const (
	MaxPrice = 99_999_999_999 // In fen or whole forum coins.
	FullRate = 1000           // 10 折, with two decimal places in 折.
)

type Term struct {
	Months                int
	Price, BeforeDiscount int64
	Discount              int64
	PriceUnit             string
}

func (s Settings) Quote(kind string, months int) (Term, bool) {
	product := s.Product(kind)
	term := Term{Months: months, Discount: FullRate, PriceUnit: product.PriceUnit}
	switch {
	case product.Kind == "":
		return Term{}, false
	case kind == "partner":
		if months != 12 {
			return Term{}, false
		}
		term.Price, term.BeforeDiscount = product.Price, product.Price
		return term, true
	}
	switch months {
	case 1:
	case 3:
		term.Discount = s.QuarterDiscount
	case 6:
		term.Discount = s.HalfYearDiscount
	case 12:
		term.Discount = s.YearDiscount
	default:
		return Term{}, false
	}
	term.BeforeDiscount = product.Price * int64(months)
	term.Price = (term.BeforeDiscount*term.Discount + FullRate/2) / FullRate
	return term, true
}

func (s Settings) Terms(kind string) []Term {
	var terms []Term
	for _, months := range []int{1, 3, 6, 12} {
		if quote, ok := s.Quote(kind, months); ok {
			terms = append(terms, quote)
		}
	}
	return terms
}

func (s Settings) HasFreeTerm(kind string) bool {
	for _, term := range s.Terms(kind) {
		if term.Price == 0 {
			return true
		}
	}
	return false
}

func (t Term) FormValue() string               { return fmt.Sprintf("%d:%s:%d", t.Months, t.PriceUnit, t.Price) }
func (t Term) Label() string                   { return termLabel(t.Months) }
func (t Term) Amount(pointsName string) string { return priceLabel(t.Price, t.PriceUnit, pointsName) }
func (t Term) CheckoutLabel(pointsName string) string {
	switch {
	case t.Price == 0:
		return "提交审核"
	case t.PriceUnit == PayPoints:
		return "支付 " + t.Amount(pointsName) + " 并提交审核"
	default:
		return "前往付款"
	}
}
func (t Term) Original(pointsName string) string {
	return priceLabel(t.BeforeDiscount, t.PriceUnit, pointsName)
}
func (t Term) DiscountText() string {
	if t.Discount == FullRate || t.BeforeDiscount == 0 || t.Price == t.BeforeDiscount {
		return ""
	}
	return decimalText(t.Discount) + " 折"
}

func termLabel(months int) string {
	if months == 12 {
		return "1 年"
	}
	return strconv.Itoa(months) + " 个月"
}

func decimalText(value int64) string {
	if value < 0 {
		return ""
	}
	return strings.TrimSuffix(strings.TrimRight(fmt.Sprintf("%d.%02d", value/100, value%100), "0"), ".")
}

func priceLabel(price int64, unit, pointsName string) string {
	if price == 0 {
		return "免费"
	}
	if unit == PayPoints {
		return strconv.FormatInt(price, 10) + " " + pointsName
	}
	return decimalText(price) + " 元"
}

func (p Product) PriceText(pointsName string) string {
	return priceLabel(p.Price, p.PriceUnit, pointsName)
}
func (p Product) Unit() string {
	if p.Months == 12 {
		return "年"
	}
	return "月"
}

func (s Settings) PartnerPriceInput() string     { return decimalText(s.PartnerPrice) }
func (s Settings) BannerPriceInput() string      { return decimalText(s.BannerPrice) }
func (s Settings) TextPriceInput() string        { return decimalText(s.TextPrice) }
func (s Settings) FeedPriceInput() string        { return decimalText(s.FeedPrice) }
func (s Settings) QuarterDiscountInput() string  { return decimalText(s.QuarterDiscount) }
func (s Settings) HalfYearDiscountInput() string { return decimalText(s.HalfYearDiscount) }
func (s Settings) YearDiscountInput() string     { return decimalText(s.YearDiscount) }

func (c Campaign) Amount(pointsName string) string {
	return priceLabel(c.Price, c.PriceUnit, pointsName)
}

func (c Campaign) UsesPoints() bool    { return c.PriceUnit == PayPoints }
func (c Campaign) ManualPayment() bool { return c.PriceUnit == PayCNY && c.Price > 0 }

func (c Campaign) TermLabel() string {
	if c.Months != nil {
		return termLabel(*c.Months)
	}
	if c.LegacyDays != nil {
		switch *c.LegacyDays {
		case 30, 90, 180, 360:
			return termLabel(*c.LegacyDays / 30)
		case 365:
			return termLabel(12)
		}
	}
	return "历史周期"
}

func endDate(start time.Time, months int) time.Time {
	year, month, day := start.Date()
	hour, minute, second := start.Clock()
	target := month + time.Month(months)
	lastDay := time.Date(year, target+1, 0, 12, 0, 0, 0, start.Location()).Day()
	return time.Date(year, target, min(day, lastDay), hour, minute, second, start.Nanosecond(), start.Location())
}

func (c Campaign) endDate(start time.Time) time.Time {
	if c.Months != nil {
		return endDate(start, *c.Months)
	}
	return start.Add(time.Duration(*c.LegacyDays) * 24 * time.Hour)
}
