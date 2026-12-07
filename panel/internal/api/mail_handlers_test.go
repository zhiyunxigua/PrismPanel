package api

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"PrismPanel/internal/playerdata"
)

func futureMailTime() *time.Time {
	value := time.Now().Add(time.Hour)
	return &value
}

func requireAPIErrorCode(t *testing.T, err error, code string) {
	t.Helper()
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("expected APIError, got %T: %v", err, err)
	}
	if apiErr.Code != code {
		t.Fatalf("expected code %q, got %q (%s)", code, apiErr.Code, apiErr.Message)
	}
}

func TestValidateMailSendInputNormalizesBroadcast(t *testing.T) {
	input := mailSendInput{
		Type:      " System ",
		Audience:  " ALL ",
		Title:     " 维护补偿 ",
		Body:      "第一行\n第二行",
		ExpiresAt: futureMailTime(),
		Attachments: []mailAttachmentInput{
			{Kind: "ITem", ItemKey: " Points ", ItemAmount: 100},
		},
	}
	if err := validateMailSendInput(&input); err != nil {
		t.Fatal(err)
	}
	if input.Type != "system" || input.Audience != "all" || input.Title != "维护补偿" {
		t.Fatalf("unexpected normalization: %#v", input)
	}
	if input.Attachments[0].Kind != "item" || input.Attachments[0].ItemKey != "points" {
		t.Fatalf("unexpected attachment normalization: %#v", input.Attachments[0])
	}
	if input.ExpiresAt == nil || input.ExpiresAt.Location() != time.UTC {
		t.Fatalf("expected UTC expiry, got %v", input.ExpiresAt)
	}
}

func TestValidateMailSendInputNormalizesExplicitRecipients(t *testing.T) {
	input := mailSendInput{
		Type:       "admin",
		Audience:   "explicit",
		SenderUUID: "00000000-0000-4000-8000-00000000ABCD",
		Recipients: []string{
			" 00000000-0000-4000-8000-000000000002 ",
			"00000000-0000-4000-8000-000000000002",
		},
		Title: "标题",
		Body:  "正文",
	}
	if err := validateMailSendInput(&input); err != nil {
		t.Fatal(err)
	}
	if input.SenderUUID != "00000000-0000-4000-8000-00000000abcd" {
		t.Fatalf("unexpected sender uuid: %q", input.SenderUUID)
	}
	if len(input.Recipients) != 1 || input.Recipients[0] != "00000000-0000-4000-8000-000000000002" {
		t.Fatalf("recipients were not normalized and deduped: %#v", input.Recipients)
	}
}

func TestValidateMailSendInputRejectsInvalidRequests(t *testing.T) {
	validRecipient := "00000000-0000-4000-8000-000000000002"
	cases := []struct {
		name  string
		input mailSendInput
		want  string
	}{
		{
			name:  "unknown audience",
			input: mailSendInput{Type: "system", Audience: "broadcast", Title: "t", Body: "b"},
			want:  "发送范围必须是",
		},
		{
			name:  "broadcast without expiry",
			input: mailSendInput{Type: "system", Audience: "all", Title: "t", Body: "b"},
			want:  "必须设置过期时间",
		},
		{
			name:  "broadcast with recipients",
			input: mailSendInput{Type: "system", Audience: "all", Recipients: []string{validRecipient}, Title: "t", Body: "b", ExpiresAt: futureMailTime()},
			want:  "不能同时填写收件人",
		},
		{
			name:  "explicit without recipients",
			input: mailSendInput{Type: "system", Audience: "explicit", Title: "t", Body: "b"},
			want:  "至少需要一个收件人",
		},
		{
			name:  "system with sender",
			input: mailSendInput{Type: "system", Audience: "all", SenderUUID: validRecipient, Title: "t", Body: "b", ExpiresAt: futureMailTime()},
			want:  "系统邮件不能填写发送者",
		},
		{
			name:  "admin without sender",
			input: mailSendInput{Type: "admin", Audience: "explicit", Recipients: []string{validRecipient}, Title: "t", Body: "b"},
			want:  "必须填写发送者",
		},
		{
			name:  "invalid recipient uuid",
			input: mailSendInput{Type: "system", Audience: "explicit", Recipients: []string{"not-a-uuid"}, Title: "t", Body: "b"},
			want:  "收件人 UUID 格式无效",
		},
		{
			name: "command attachment for admin",
			input: mailSendInput{
				Type: "admin", Audience: "explicit", SenderUUID: validRecipient,
				Recipients: []string{validRecipient}, Title: "t", Body: "b",
				Attachments: []mailAttachmentInput{{Kind: "command", Command: "say hi"}},
			},
			want: "命令附件仅系统邮件可用",
		},
		{
			name: "item attachment without amount",
			input: mailSendInput{
				Type: "system", Audience: "all", Title: "t", Body: "b", ExpiresAt: futureMailTime(),
				Attachments: []mailAttachmentInput{{Kind: "item", ItemKey: "points"}},
			},
			want: "item_amount",
		},
		{
			name:  "invalid request id",
			input: mailSendInput{Type: "system", Audience: "all", Title: "t", Body: "b", ExpiresAt: futureMailTime(), ClientRequestID: "带 空格"},
			want:  "请求标识",
		},
		{
			name:  "expiry in the past",
			input: mailSendInput{Type: "system", Audience: "all", Title: "t", Body: "b", ExpiresAt: func() *time.Time { value := time.Now().Add(-time.Hour); return &value }()},
			want:  "晚于当前时间",
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			err := validateMailSendInput(&testCase.input)
			if err == nil {
				t.Fatal("expected validation error")
			}
			requireAPIErrorCode(t, err, "INVALID_REQUEST")
			var apiErr *APIError
			errors.As(err, &apiErr)
			if !strings.Contains(apiErr.Message, testCase.want) {
				t.Fatalf("expected message to contain %q, got %q", testCase.want, apiErr.Message)
			}
		})
	}
}

func TestValidateMailSendInputRejectsBodyOverLimit(t *testing.T) {
	input := mailSendInput{
		Type: "system", Audience: "all", Title: "t",
		Body: strings.Repeat("字", mailMaxBodyRunes+1), ExpiresAt: futureMailTime(),
	}
	err := validateMailSendInput(&input)
	requireAPIErrorCode(t, err, "INVALID_REQUEST")
}

func TestBuildMailSendPayloadMatchesPlayerDataContract(t *testing.T) {
	input := mailSendInput{
		Type: "system", Audience: "all", Title: "标题", Body: "第一行\n第二行",
		ExpiresAt:   futureMailTime(),
		Attachments: []mailAttachmentInput{{Kind: "item", ItemKey: "points", ItemAmount: 100}},
	}
	payload := buildMailSendPayload(input, "req-123")
	if payload.RequestID != "panel-req-123" {
		t.Fatalf("unexpected request id: %q", payload.RequestID)
	}
	if len(payload.Pages) != 1 || payload.Pages[0] != "第一行\n第二行" {
		t.Fatalf("unexpected pages: %#v", payload.Pages)
	}

	encoded, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	var document map[string]any
	if err := json.Unmarshal(encoded, &document); err != nil {
		t.Fatal(err)
	}
	for _, legacy := range []string{"client_request_id", "subject", "body", "broadcast", "ticket_id"} {
		if _, exists := document[legacy]; exists {
			t.Fatalf("payload still contains legacy field %q: %s", legacy, encoded)
		}
	}
	for _, required := range []string{"request_id", "type", "audience", "title", "pages", "expires_at"} {
		if _, exists := document[required]; !exists {
			t.Fatalf("payload missing field %q: %s", required, encoded)
		}
	}
	attachments, ok := document["attachments"].([]any)
	if !ok || len(attachments) != 1 {
		t.Fatalf("unexpected attachments: %s", encoded)
	}
	attachment := attachments[0].(map[string]any)
	if attachment["item_amount"] != float64(100) {
		t.Fatalf("expected item_amount, got %s", encoded)
	}
	if _, exists := attachment["amount"]; exists {
		t.Fatalf("attachment still uses legacy amount field: %s", encoded)
	}
}

func TestBuildMailSendPayloadKeepsClientRequestID(t *testing.T) {
	input := mailSendInput{
		ClientRequestID: "playerdata-mail-42",
		Type:            "system", Audience: "all", Title: "t", Body: "b", ExpiresAt: futureMailTime(),
	}
	if payload := buildMailSendPayload(input, "ignored"); payload.RequestID != "playerdata-mail-42" {
		t.Fatalf("unexpected request id: %q", payload.RequestID)
	}
}

func TestSplitMailPagesHardSplitsLongContent(t *testing.T) {
	body := strings.Repeat("a", 5000)
	pages := splitMailPages(body)
	if len(pages) != 3 {
		t.Fatalf("expected 3 pages, got %d", len(pages))
	}
	for index, page := range pages {
		if utf8.RuneCountInString(page) > mailMaxPageRunes {
			t.Fatalf("page %d exceeds limit: %d", index, utf8.RuneCountInString(page))
		}
	}
	if joined := strings.Join(pages, ""); joined != body {
		t.Fatalf("pages lost content: %d != %d", len(joined), len(body))
	}
}

func TestSplitMailPagesPacksAtLineBoundaries(t *testing.T) {
	first := strings.Repeat("a", 2000)
	second := strings.Repeat("b", 100)
	pages := splitMailPages(first + "\n" + second)
	if len(pages) != 2 {
		t.Fatalf("expected 2 pages, got %d: %#v", len(pages), pages)
	}
	if pages[0] != first || pages[1] != second {
		t.Fatalf("unexpected page split: %#v", pages)
	}
}

func TestPlayerDataErrorExplainsRejection(t *testing.T) {
	cases := []struct {
		remote   *playerdata.Error
		expected string
	}{
		{&playerdata.Error{Code: "FORBIDDEN", StatusCode: 403}, "mail:send"},
		{&playerdata.Error{Code: "INVALID_JSON", StatusCode: 400}, "字段与该版本"},
		{&playerdata.Error{Code: "INVALID_ARGUMENT", Message: "title is invalid", StatusCode: 400}, "title is invalid"},
		{&playerdata.Error{Code: "UNAUTHORIZED", StatusCode: 401}, "Token 无效"},
		{&playerdata.Error{Code: "INTERNAL", StatusCode: 500}, "HTTP 500 INTERNAL"},
		{&playerdata.Error{Code: "INTERNAL", StatusCode: 500, RequestID: "pd-req-1"}, "请求 ID pd-req-1"},
	}
	for _, testCase := range cases {
		var apiErr *APIError
		if !errors.As(playerDataError(testCase.remote), &apiErr) {
			t.Fatal("expected APIError")
		}
		if apiErr.Code != "PLAYERDATA_ERROR" {
			t.Fatalf("unexpected code: %q", apiErr.Code)
		}
		if !strings.Contains(apiErr.Message, testCase.expected) {
			t.Fatalf("expected %q in %q", testCase.expected, apiErr.Message)
		}
	}
}
