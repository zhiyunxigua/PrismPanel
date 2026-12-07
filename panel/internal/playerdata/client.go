package playerdata

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type Client struct {
	baseURL string
	token   string
	http    *http.Client
}

type Error struct {
	Code       string
	Message    string
	StatusCode int
	RequestID  string
	Snippet    string
}

func (e *Error) Error() string {
	if e.Message == "" {
		return "PlayerData 请求失败"
	}
	return e.Message
}

type requestIDContextKey struct{}

// WithRequestID 让面板的请求标识透传给 PlayerData，便于两端按同一 ID 查日志。
func WithRequestID(ctx context.Context, requestID string) context.Context {
	requestID = strings.TrimSpace(requestID)
	if requestID == "" {
		return ctx
	}
	return context.WithValue(ctx, requestIDContextKey{}, requestID)
}

func NewClient(baseURL, token string) *Client {
	return &Client{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		token:   strings.TrimSpace(token),
		http:    &http.Client{Timeout: 15 * time.Second},
	}
}

func (c *Client) Send(ctx context.Context, input any) (json.RawMessage, error) {
	return c.doJSON(ctx, http.MethodPost, "/api/v1/mail/send", input)
}

func (c *Client) Profile(ctx context.Context, by, value string) (json.RawMessage, error) {
	query := url.Values{}
	query.Set("by", strings.TrimSpace(by))
	query.Set("value", strings.TrimSpace(value))
	return c.doJSON(ctx, http.MethodGet, "/api/v1/players/profile?"+query.Encode(), nil)
}

func (c *Client) Identities(ctx context.Context, uuid string) (json.RawMessage, error) {
	query := url.Values{}
	query.Set("uuid", strings.TrimSpace(uuid))
	return c.doJSON(ctx, http.MethodGet, "/api/v1/players/identities?"+query.Encode(), nil)
}

func (c *Client) PendingOrders(ctx context.Context, uuid string) (json.RawMessage, error) {
	query := url.Values{}
	query.Set("uuid", strings.TrimSpace(uuid))
	return c.doJSON(ctx, http.MethodGet, "/api/v1/netease/orders/pending?"+query.Encode(), nil)
}

func (c *Client) RawPendingOrders(ctx context.Context, uuid string) (json.RawMessage, error) {
	query := url.Values{}
	query.Set("uuid", strings.TrimSpace(uuid))
	return c.doJSON(ctx, http.MethodGet, "/api/v1/netease/orders/raw-pending?"+query.Encode(), nil)
}

func (c *Client) NotifyShip(ctx context.Context, input any) (json.RawMessage, error) {
	return c.doJSON(ctx, http.MethodPost, "/api/v1/netease/orders/notify-ship", input)
}

func (c *Client) doJSON(ctx context.Context, method, endpoint string, input any) (json.RawMessage, error) {
	if c == nil || c.baseURL == "" || c.token == "" {
		return nil, errors.New("PlayerData 客户端未配置")
	}
	var body io.Reader
	if input != nil {
		encoded, err := json.Marshal(input)
		if err != nil {
			return nil, fmt.Errorf("encode PlayerData request: %w", err)
		}
		body = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(ctx, method, c.baseURL+endpoint, body)
	if err != nil {
		return nil, fmt.Errorf("create PlayerData request: %w", err)
	}
	request.Header.Set("Authorization", "Bearer "+c.token)
	if input != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if ctx != nil {
		if value, _ := ctx.Value(requestIDContextKey{}).(string); value != "" {
			request.Header.Set("X-Request-ID", value)
		}
	}
	response, err := c.http.Do(request)
	if err != nil {
		return nil, fmt.Errorf("request PlayerData service: %w", err)
	}
	defer response.Body.Close()
	responseBody, err := io.ReadAll(io.LimitReader(response.Body, 2<<20))
	if err != nil {
		return nil, fmt.Errorf("read PlayerData response: %w", err)
	}
	requestID := response.Header.Get("X-Request-ID")
	var envelope struct {
		Success bool            `json:"success"`
		Data    json.RawMessage `json:"data"`
		Error   struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(responseBody, &envelope); err != nil {
		return nil, &Error{
			Code: "INVALID_RESPONSE", Message: "PlayerData 返回格式无效",
			StatusCode: response.StatusCode, RequestID: requestID, Snippet: responseSnippet(responseBody),
		}
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 || !envelope.Success {
		return nil, &Error{
			Code: envelope.Error.Code, Message: envelope.Error.Message,
			StatusCode: response.StatusCode, RequestID: requestID, Snippet: responseSnippet(responseBody),
		}
	}
	return envelope.Data, nil
}

func responseSnippet(body []byte) string {
	text := strings.TrimSpace(string(body))
	runes := []rune(text)
	if len(runes) > 256 {
		text = string(runes[:256]) + "..."
	}
	return text
}
