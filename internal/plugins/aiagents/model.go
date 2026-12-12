package aiagents

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var ErrModel = errors.New("请在插件设置中填写 API 地址和模型名称。")

type Draft struct {
	Title  string `json:"title"`
	Body   string `json:"body"`
	Skip   bool   `json:"skip"`
	Reason string `json:"reason"`
}

func ValidAPIURL(address string) bool {
	if len(address) > 2048 || strings.Contains(address, "#") {
		return false
	}
	uri, err := url.ParseRequestURI(address)
	if err != nil || uri.Hostname() == "" || uri.User != nil || uri.ForceQuery || uri.RawQuery != "" {
		return false
	}
	host := uri.Hostname()
	return uri.Scheme == "https" || (uri.Scheme == "http" && (strings.EqualFold(host, "localhost") || host == "127.0.0.1" || host == "::1"))
}

func ValidAPIKey(key string) bool {
	return len(key) <= 4096 && !strings.ContainsFunc(key, func(c rune) bool { return c <= ' ' || c >= '\x7f' })
}

func legacyEndpoint() string {
	address := strings.TrimSpace(os.Getenv("NEXTBUF_AI_CHAT_URL"))
	if ValidAPIURL(address) {
		return address
	}
	return ""
}

func legacyAPIKey() string { return strings.TrimSpace(os.Getenv("NEXTBUF_AI_API_KEY")) }

func (s Settings) APIAddress() string {
	if s.APIURL == nil {
		return legacyEndpoint()
	}
	return *s.APIURL
}

func ModelReady(settings Settings) bool {
	return settings.Model != "" && settings.APIAddress() != ""
}

func APIKeyConfigured(ctx context.Context, pool *pgxpool.Pool, settings Settings) (bool, error) {
	if settings.APIURL == nil {
		return legacyEndpoint() != "" && legacyAPIKey() != "", nil
	}
	var configured bool
	err := pool.QueryRow(ctx, `SELECT ai_agents_api_key <> '' FROM site_settings WHERE singleton`).Scan(&configured)
	return configured, err
}

type ModelConnection struct {
	address, name, apiKey string
}

func LoadModel(ctx context.Context, tx pgx.Tx, settings Settings) (ModelConnection, error) {
	model := ModelConnection{address: settings.APIAddress(), name: settings.Model}
	if model.name == "" || !ValidAPIURL(model.address) {
		return ModelConnection{}, ErrModel
	}
	if settings.APIURL == nil {
		model.apiKey = legacyAPIKey()
		return model, nil
	}
	err := tx.QueryRow(ctx, `SELECT ai_agents_api_key FROM site_settings WHERE singleton`).Scan(&model.apiKey)
	return model, err
}

var modelClient = &http.Client{
	Timeout:       25 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

type ModelError struct {
	Message string
	Retry   bool
}

func (e *ModelError) Error() string { return e.Message }

func (model ModelConnection) request(ctx context.Context, instruction string, input promptInput, report *Report) (Draft, error) {
	var draft Draft
	prompt, err := json.Marshal(input)
	if err != nil {
		return draft, err
	}
	type message struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}
	payload, err := json.Marshal(struct {
		Model    string    `json:"model"`
		Messages []message `json:"messages"`
	}{model.name, []message{{"system", instruction}, {"user", string(prompt)}}})
	if err != nil {
		return draft, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, model.address, bytes.NewReader(payload))
	if err != nil {
		return draft, ErrModel
	}
	req.Header.Set("Content-Type", "application/json")
	if model.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+model.apiKey)
	}
	resp, err := modelClient.Do(req)
	if err != nil {
		return draft, &ModelError{Message: "模型连接失败或请求超时。", Retry: true}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return draft, &ModelError{fmt.Sprintf("模型服务返回 HTTP %d。", resp.StatusCode), resp.StatusCode == 429 || resp.StatusCode >= 500}
	}
	var result struct {
		Choices []struct{ Message message } `json:"choices"`
		Usage   struct {
			Prompt     int `json:"prompt_tokens"`
			Completion int `json:"completion_tokens"`
		} `json:"usage"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 256<<10)).Decode(&result); err != nil || len(result.Choices) == 0 {
		return draft, &ModelError{Message: "模型返回了无法读取的响应。"}
	}
	report.InputTokens += result.Usage.Prompt
	report.OutputTokens += result.Usage.Completion
	answer := strings.TrimSpace(result.Choices[0].Message.Content)
	if strings.HasPrefix(answer, "```") && strings.HasSuffix(answer, "```") {
		_, answer, _ = strings.Cut(answer, "\n")
		answer = strings.TrimSuffix(answer, "```")
	}
	if err := json.Unmarshal([]byte(answer), &draft); err != nil {
		return Draft{}, &ModelError{Message: "模型未返回可用的标题和正文。"}
	}
	draft.Title, draft.Body = strings.TrimSpace(draft.Title), strings.TrimSpace(draft.Body)
	draft.Reason = strings.ReplaceAll(excerpt(draft.Reason, 120), "\x00", "")
	return draft, nil
}
