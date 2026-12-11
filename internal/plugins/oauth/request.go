package oauth

import (
	"crypto/sha256"
	"embed"
	"errors"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

const (
	Path          = "/oauth"
	DocsPath      = Path + "/docs"
	AuthorizePath = Path + "/authorize"
	DiscoveryPath = "/.well-known/openid-configuration"
	TokenPath     = Path + "/token"
	UserInfoPath  = Path + "/userinfo"
	KeysPath      = Path + "/jwks"
)

//go:embed templates/*.html
var Templates embed.FS

var (
	ErrInvalid        = errors.New("请检查应用名称、回调地址和授权范围。")
	ErrUnavailable    = errors.New("开放登录未启用，或应用当前不可用。")
	ErrLimit          = errors.New("每个会员最多可管理 20 个应用。")
	ErrChanged        = errors.New("应用配置已变更，请刷新后重试。")
	ErrIssuer         = errors.New("请先在站点设置填写 HTTPS 网站域名。本地可使用 localhost。")
	ErrClient         = errors.New("invalid_client")
	ErrGrant          = errors.New("invalid_grant")
	ErrToken          = errors.New("invalid_token")
	tokenPattern      = regexp.MustCompile(`^[a-zA-Z0-9._~-]{43,128}$`)
	legacyCodePattern = regexp.MustCompile(`^[0-9a-f]{40}$`)
	challengePattern  = regexp.MustCompile(`^[a-zA-Z0-9_-]{43}$`)
	clientPattern     = regexp.MustCompile(`^[a-zA-Z0-9_-]{4,128}$`)
)

func Hash(secret string) []byte {
	sum := sha256.Sum256([]byte(secret))
	return sum[:]
}

func SafeWebURL(raw string, loopback bool) bool {
	if len(raw) > 512 || strings.ContainsAny(raw, "\\#") || strings.ContainsFunc(raw, unicode.IsSpace) || strings.ContainsFunc(raw, unicode.IsControl) {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Opaque != "" {
		return false
	}
	return u.Scheme == "https" || loopback && u.Scheme == "http" && slices.Contains([]string{"localhost", "127.0.0.1", "::1"}, u.Hostname())
}

func ValidIssuer(raw string) bool {
	if !SafeWebURL(raw, true) {
		return false
	}
	u, _ := url.Parse(raw)
	return u.Path == "" && u.RawQuery == "" && !u.ForceQuery
}

func ValidClientID(id string) bool { return clientPattern.MatchString(id) }

func validScopes(scopes []string) bool {
	if len(scopes) < 1 || len(scopes) > 3 {
		return false
	}
	for i, scope := range scopes {
		if (scope != "openid" && scope != "profile" && scope != "email") || slices.Contains(scopes[:i], scope) {
			return false
		}
	}
	return true
}

type Request struct {
	ClientID, Redirect, Scope, State, Nonce, Challenge string
}

func ParseAuthorization(values url.Values) (Request, string) {
	for key, value := range values {
		switch key {
		case "client_id", "redirect_uri", "scope", "state", "nonce", "code_challenge", "code_challenge_method", "response_type", "response_mode", "prompt":
			if len(value) != 1 || len(value[0]) > 512 || strings.ContainsFunc(value[0], unicode.IsControl) {
				return Request{}, "invalid_request"
			}
		default:
			return Request{}, "invalid_request"
		}
	}
	input := Request{ClientID: values.Get("client_id"), Redirect: values.Get("redirect_uri"), Scope: values.Get("scope"), State: values.Get("state"), Nonce: values.Get("nonce"), Challenge: values.Get("code_challenge")}
	if !ValidClientID(input.ClientID) || !SafeWebURL(input.Redirect, true) {
		return Request{}, "invalid_request"
	}
	if input.Scope == "" {
		input.Scope = "openid"
	}
	scopes := strings.Fields(input.Scope)
	if !validScopes(scopes) {
		return input, "invalid_scope"
	}
	input.Scope = strings.Join(scopes, " ")
	if values.Get("response_type") != "code" {
		return input, "unsupported_response_type"
	}
	if prompt := values.Get("prompt"); prompt != "" && prompt != "consent" {
		if prompt == "none" {
			return input, "consent_required"
		}
		return input, "invalid_request"
	}
	if mode := values.Get("response_mode"); mode != "" && mode != "query" {
		return input, "invalid_request"
	}
	method := values.Get("code_challenge_method")
	if (input.Challenge != "" || method != "") && (!challengePattern.MatchString(input.Challenge) || method != "S256") {
		return input, "invalid_request"
	}
	return input, ""
}

func (r Request) URL() string {
	values := url.Values{"client_id": {r.ClientID}, "redirect_uri": {r.Redirect}, "scope": {r.Scope}, "response_type": {"code"}}
	if r.Challenge != "" {
		values.Set("code_challenge", r.Challenge)
		values.Set("code_challenge_method", "S256")
	}
	if r.Nonce != "" {
		values.Set("nonce", r.Nonce)
	}
	if r.State != "" {
		values.Set("state", r.State)
	}
	return AuthorizePath + "?" + values.Encode()
}

func (r Request) Return(key, value string) string {
	u, _ := url.Parse(r.Redirect)
	query := u.Query()
	query.Del("code")
	query.Del("state")
	query.Del("error")
	query.Del("error_description")
	query.Set(key, value)
	if r.State != "" {
		query.Set("state", r.State)
	}
	u.RawQuery = query.Encode()
	return u.String()
}
