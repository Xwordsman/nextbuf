package pay

import (
	"crypto"
	"crypto/md5"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	Path        = "/pay"
	OrdersPath  = Path + "/orders"
	DocsPath    = Path + "/docs"
	CashierPath = Path + "/cashier/"
	LegacyPath  = "/epay"
	PageSize    = 20
	MaxCents    = 100000000
	MaxRate     = 10000000
)

//go:embed templates/*.html
var Templates embed.FS

var (
	ErrInvalid         = errors.New("请检查商户资料、回调地址或订单参数。")
	ErrUnavailable     = errors.New("开放支付当前不可用，或商户尚未启用。")
	ErrRSAConfirmation = errors.New("请确认替换当前 RSA 公钥后重新提交。")
	ErrSignature       = errors.New("商户密钥或签名校验失败。")
	ErrConflict        = errors.New("该商户订单号已用于另一笔交易。")
	ErrOwner           = errors.New("不能支付自己的商户订单。")
	ErrPaid            = errors.New("该订单已经支付。")
	ErrClosed          = errors.New("该订单已关闭。")
	ErrPendingOrders   = errors.New("商户仍有待支付的订单，无法注销。")
	ErrLimit           = errors.New("每个会员最多可管理 20 个商户。")
	ErrRate            = errors.New("汇率须在 0.01 至 100000 之间，最多保留两位小数。")
	ErrAccount         = errors.New("该账号当前无法进行交易。")
	ErrTrust           = errors.New("达到设定的信任等级后才能申请商户。")
	ErrTreasury        = errors.New("请填写有效的金库会员 UID。")
	ErrConfiguration   = errors.New("请先启用积分，并在站点设置填写 HTTPS 网站域名。本地可使用 localhost。")
	orderNumber        = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,64}$`)
	hostname           = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9.-]{0,251}[a-z0-9])?$`)
	tradeNumber        = regexp.MustCompile(`^[A-Za-z0-9]{16,64}$`)
	payType            = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,24}$`)
	decimal            = regexp.MustCompile(`^([0-9]{1,9})(?:\.([0-9]{1,2}))?$`)
)

type Settings struct {
	Enabled     bool  `json:"enabled"`
	Rate        int64 `json:"rate"`
	Fee         int64 `json:"fee"`
	MinTrust    int   `json:"min_apply_trust_level"`
	AutoApprove bool  `json:"auto_approve"`
	TreasuryUID int64 `json:"treasury_uid"`
}

func (s Settings) Valid() bool {
	return s.Rate >= 1 && s.Rate <= MaxRate && s.Fee >= 0 && s.Fee <= 10000 && s.MinTrust >= 0 && s.MinTrust <= 4 && s.TreasuryUID >= 0
}
func (s Settings) RateText() string { return Decimal(s.Rate) }
func (s Settings) FeeText() string  { return Decimal(s.Fee) }

func ParseDecimal(value string) (int64, bool) {
	match := decimal.FindStringSubmatch(value)
	if match == nil {
		return 0, false
	}
	whole, _ := strconv.ParseInt(match[1], 10, 64)
	fraction, _ := strconv.ParseInt((match[2] + "00")[:2], 10, 64)
	return whole*100 + fraction, true
}

func Decimal(value int64) string   { return fmt.Sprintf("%d.%02d", value/100, value%100) }
func ValidTrade(value string) bool { return tradeNumber.MatchString(value) }

func amount(cents, rate, fee int64) (int64, int64) {
	coins := max(1, (cents*rate+5000)/10000)
	return coins, (coins*fee + 5000) / 10000
}

func text(input string, max int) bool {
	return utf8.ValidString(input) && utf8.RuneCountInString(input) <= max && !strings.ContainsFunc(input, unicode.IsControl)
}

func webURL(raw string) (*url.URL, bool) {
	if len(raw) > 512 || !text(raw, 512) || strings.ContainsAny(raw, "\\#") || strings.ContainsFunc(raw, unicode.IsSpace) {
		return nil, false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Hostname() == "" || u.Port() != "" && u.Port() != "443" {
		return nil, false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if ip, err := netip.ParseAddr(host); err == nil {
		return u, publicIP(ip)
	}
	if !hostname.MatchString(host) {
		return nil, false
	}
	return u, strings.Contains(host, ".") && !strings.HasSuffix(host, ".localhost") && !strings.HasSuffix(host, ".local")
}

func SameOrigin(a, b string) bool {
	u, ok := webURL(a)
	v, valid := webURL(b)
	return ok && valid && strings.EqualFold(u.Hostname(), v.Hostname())
}

func publicURL(raw string) bool { _, ok := webURL(raw); return ok }

func ParsePublicKey(raw string) *rsa.PublicKey {
	block, rest := pem.Decode([]byte(raw))
	if block == nil || strings.TrimSpace(string(rest)) != "" {
		return nil
	}
	var key *rsa.PublicKey
	switch block.Type {
	case "PUBLIC KEY":
		public, err := x509.ParsePKIXPublicKey(block.Bytes)
		if err == nil {
			key, _ = public.(*rsa.PublicKey)
		}
	case "RSA PUBLIC KEY":
		key, _ = x509.ParsePKCS1PublicKey(block.Bytes)
	}
	if key == nil || key.N.BitLen() < 2048 || key.N.BitLen() > 4096 {
		return nil
	}
	return key
}

var signKeys = []string{"pid", "type", "out_trade_no", "notify_url", "return_url", "name", "money", "param", "sitename", "device", "clientip", "cid", "trade_no", "trade_status"}
var ambiguousField = regexp.MustCompile(`&(?:` + strings.Join(signKeys, "|") + `)=`)

func signingInput(values url.Values) string {
	keys := make([]string, 0, len(values))
	for key := range values {
		if slices.Contains(signKeys, key) && values.Get(key) != "" {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	var pairs []string
	for _, key := range keys {
		pairs = append(pairs, key+"="+values.Get(key))
	}
	return strings.Join(pairs, "&")
}

func signature(values url.Values, key string) string {
	digest := md5.Sum([]byte(signingInput(values) + key))
	return hex.EncodeToString(digest[:])
}

func verify(values url.Values, key, public string) bool {
	sign := values.Get("sign")
	switch strings.ToUpper(values.Get("sign_type")) {
	case "", "MD5":
		return len(sign) == 32 && key != "" && subtle.ConstantTimeCompare([]byte(strings.ToLower(sign)), []byte(signature(values, key))) == 1
	case "RSA":
		rsaKey := ParsePublicKey(public)
		sig, err := base64.StdEncoding.DecodeString(sign)
		if rsaKey == nil || err != nil {
			return false
		}
		digest := sha256.Sum256([]byte(signingInput(values)))
		return rsa.VerifyPKCS1v15(rsaKey, crypto.SHA256, digest[:], sig) == nil
	default:
		return false
	}
}
