package playerdata

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

type Ticket struct {
	ID            uint64         `json:"id"`
	Reference     string         `json:"reference"`
	PlayerUUID    string         `json:"player_uuid"`
	TargetUUID    *string        `json:"target_uuid,omitempty"`
	Type          string         `json:"type"`
	Title         string         `json:"title"`
	Content       string         `json:"content"`
	Metadata      map[string]any `json:"metadata,omitempty"`
	Progress      string         `json:"progress"`
	AssignedAdmin *string        `json:"assigned_admin,omitempty"`
	AssignedAt    *time.Time     `json:"assigned_at,omitempty"`
	CreatedAt     time.Time      `json:"created_at"`
	UpdatedAt     time.Time      `json:"updated_at"`
	ResolvedAt    *time.Time     `json:"resolved_at,omitempty"`
	RejectedAt    *time.Time     `json:"rejected_at,omitempty"`
	WithdrawnAt   *time.Time     `json:"withdrawn_at,omitempty"`
}

type TicketMessage struct {
	MailID        string     `json:"mail_id"`
	Type          string     `json:"type"`
	SenderUUID    *string    `json:"sender_uuid,omitempty"`
	SenderDisplay string     `json:"sender_display,omitempty"`
	Title         string     `json:"title"`
	Pages         []string   `json:"pages"`
	CreatedAt     time.Time  `json:"created_at"`
	ExpiresAt     *time.Time `json:"expires_at,omitempty"`
}

type TicketDetail struct {
	Ticket
	Messages []TicketMessage `json:"messages"`
}

func (c *Client) AdminTickets(ctx context.Context, query url.Values) ([]Ticket, error) {
	endpoint := "/api/v1/tickets/admin"
	if encoded := query.Encode(); encoded != "" {
		endpoint += "?" + encoded
	}
	data, err := c.doJSON(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	var envelope struct {
		Tickets []Ticket `json:"tickets"`
	}
	if err := json.Unmarshal(data, &envelope); err != nil {
		return nil, fmt.Errorf("decode PlayerData tickets: %w", err)
	}
	return envelope.Tickets, nil
}

func (c *Client) TicketDetail(ctx context.Context, ticketID uint64) (TicketDetail, error) {
	query := url.Values{}
	query.Set("ticket_id", fmt.Sprintf("%d", ticketID))
	data, err := c.doJSON(ctx, http.MethodGet, "/api/v1/tickets/detail?"+query.Encode(), nil)
	if err != nil {
		return TicketDetail{}, err
	}
	var envelope struct {
		Ticket TicketDetail `json:"ticket"`
	}
	if err := json.Unmarshal(data, &envelope); err != nil {
		return TicketDetail{}, fmt.Errorf("decode PlayerData ticket detail: %w", err)
	}
	return envelope.Ticket, nil
}

// TicketCounts 返回各状态的工单数量。旧版 PlayerData 没有该接口，调用方可以降级为按列表统计。
func (c *Client) TicketCounts(ctx context.Context) (map[string]int, error) {
	data, err := c.doJSON(ctx, http.MethodGet, "/api/v1/tickets/admin/summary", nil)
	if err != nil {
		return nil, err
	}
	var envelope struct {
		Counts map[string]int `json:"counts"`
	}
	if err := json.Unmarshal(data, &envelope); err != nil {
		return nil, fmt.Errorf("decode PlayerData ticket counts: %w", err)
	}
	return envelope.Counts, nil
}

func (c *Client) TicketAction(ctx context.Context, action string, payload any) (json.RawMessage, error) {
	endpoint := "/api/v1/tickets/admin?action=" + url.QueryEscape(action)
	return c.doJSON(ctx, http.MethodPost, endpoint, payload)
}
