package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"PrismPanel/internal/playerdata"
)

// PlayerData 邮件接口（/api/v1/mail/send）的约束，见 PlayerData/internal/plugin/mail/model.go。
const (
	mailMaxTitleRunes     = 128
	mailMaxBodyRunes      = 8192
	mailMaxPageRunes      = 2048
	mailMaxPages          = 32
	mailMaxRecipients     = 1000
	mailMaxAttachments    = 16
	mailMaxSenderRunes    = 64
	mailMaxIconLength     = 128
	mailMaxCommandRunes   = 512
	mailMaxItemKeyLength  = 64
	mailMaxCurrencyLength = 64
	mailMaxDisplayRunes   = 128
)

var (
	mailRequestIDPattern = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)
	mailUUIDPattern      = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
)

type mailAttachmentInput struct {
	Kind           string `json:"kind"`
	DisplayName    string `json:"display_name,omitempty"`
	Icon           string `json:"icon,omitempty"`
	ItemKey        string `json:"item_key,omitempty"`
	ItemAmount     int64  `json:"item_amount,omitempty"`
	CurrencyID     string `json:"currency_id,omitempty"`
	CurrencyAmount int64  `json:"currency_amount,omitempty"`
	Command        string `json:"command,omitempty"`
}

type mailSendInput struct {
	ClientRequestID string                `json:"client_request_id"`
	Type            string                `json:"type"`
	Audience        string                `json:"audience"`
	SenderUUID      string                `json:"sender_uuid,omitempty"`
	SenderDisplay   string                `json:"sender_display,omitempty"`
	Icon            string                `json:"icon,omitempty"`
	Recipients      []string              `json:"recipients,omitempty"`
	Title           string                `json:"title"`
	Body            string                `json:"body"`
	ExpiresAt       *time.Time            `json:"expires_at,omitempty"`
	Attachments     []mailAttachmentInput `json:"attachments,omitempty"`
}

// mailSendPayload 与 PlayerData 的 sendMailRequest 一一对应，字段名不能再改。
type mailSendPayload struct {
	RequestID     string                `json:"request_id"`
	Type          string                `json:"type"`
	Audience      string                `json:"audience"`
	SenderUUID    *string               `json:"sender_uuid,omitempty"`
	SenderDisplay string                `json:"sender_display,omitempty"`
	Icon          string                `json:"icon,omitempty"`
	Title         string                `json:"title"`
	Pages         []string              `json:"pages"`
	Recipients    []string              `json:"recipients,omitempty"`
	Attachments   []mailAttachmentInput `json:"attachments,omitempty"`
	ExpiresAt     *time.Time            `json:"expires_at,omitempty"`
}

func (s *Server) handleFeatures(writer http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodGet {
		methodNotAllowed(writer, "GET")
		return
	}
	writeSuccess(writer, map[string]bool{"mail": s.config.Features.Mail})
}

func (s *Server) handleMailSend(writer http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodPost {
		methodNotAllowed(writer, "POST")
		return
	}
	if !s.config.Features.Mail {
		err := apiError("FEATURE_DISABLED", "邮件功能未启用")
		s.record(request, "mail.send", "", nil, err)
		writeRequestError(writer, err)
		return
	}
	var input mailSendInput
	body, err := readBody(request)
	if err == nil {
		if decodeErr := json.Unmarshal(body, &input); decodeErr != nil {
			err = apiError("INVALID_REQUEST", "请求体不是有效 JSON 或字段格式错误")
		}
	}
	if err == nil {
		err = validateMailSendInput(&input)
	}
	detail := map[string]any{
		"type": input.Type, "audience": input.Audience,
		"recipient_count": len(input.Recipients), "attachment_count": len(input.Attachments),
		"expires_at": input.ExpiresAt,
	}
	if err != nil {
		s.record(request, "mail.send", "", detail, err)
		writeRequestError(writer, publicError(err))
		return
	}
	var data json.RawMessage
	if s.playerData == nil {
		err = apiError("PLAYERDATA_UNAVAILABLE", "PlayerData 邮件服务当前不可用")
	} else {
		payload := buildMailSendPayload(input, requestID(request))
		ctx := playerdata.WithRequestID(request.Context(), requestID(request))
		data, err = s.playerData.Send(ctx, payload)
	}
	if err != nil {
		var remote *playerdata.Error
		if errors.As(err, &remote) {
			s.logger.Warn("playerdata mail send failed",
				"request_id", requestID(request),
				"upstream_request_id", remote.RequestID,
				"status", remote.StatusCode, "code", remote.Code,
				"message", remote.Message, "snippet", remote.Snippet)
			detail["upstream_status"] = remote.StatusCode
			if remote.Code != "" {
				detail["upstream_code"] = remote.Code
			}
			if remote.RequestID != "" {
				detail["upstream_request_id"] = remote.RequestID
			}
		}
		err = playerDataError(err)
	}
	s.record(request, "mail.send", input.Type, detail, err)
	if err != nil {
		writeRequestError(writer, err)
		return
	}
	var result any
	if len(data) > 0 && json.Unmarshal(data, &result) == nil {
		writeSuccess(writer, result)
		return
	}
	writeSuccess(writer, map[string]any{})
}

func validateMailSendInput(input *mailSendInput) error {
	input.Type = strings.ToLower(strings.TrimSpace(input.Type))
	input.Audience = strings.ToLower(strings.TrimSpace(input.Audience))
	input.Title = strings.TrimSpace(input.Title)
	input.Body = strings.TrimSpace(input.Body)
	input.SenderUUID = strings.ToLower(strings.TrimSpace(input.SenderUUID))
	input.SenderDisplay = strings.TrimSpace(input.SenderDisplay)
	input.Icon = strings.TrimSpace(input.Icon)
	input.ClientRequestID = strings.TrimSpace(input.ClientRequestID)

	if input.Type != "system" && input.Type != "admin" {
		return apiError("INVALID_REQUEST", "邮件类型必须是 system 或 admin")
	}
	switch input.Audience {
	case "explicit", "online", "all":
	default:
		return apiError("INVALID_REQUEST", "发送范围必须是 explicit、online 或 all")
	}
	if input.Type == "system" && input.SenderUUID != "" {
		return apiError("INVALID_REQUEST", "系统邮件不能填写发送者")
	}
	if input.Type == "admin" && input.SenderUUID == "" {
		return apiError("INVALID_REQUEST", "管理员邮件必须填写发送者 UUID")
	}
	if input.SenderUUID != "" && !mailUUIDPattern.MatchString(input.SenderUUID) {
		return apiError("INVALID_REQUEST", "发送者 UUID 格式无效")
	}
	if utf8.RuneCountInString(input.SenderDisplay) > mailMaxSenderRunes {
		return apiError("INVALID_REQUEST", fmt.Sprintf("发送者显示名不能超过 %d 个字符", mailMaxSenderRunes))
	}
	if len(input.Icon) > mailMaxIconLength {
		return apiError("INVALID_REQUEST", fmt.Sprintf("邮件图标不能超过 %d 个字节", mailMaxIconLength))
	}
	if input.Title == "" || utf8.RuneCountInString(input.Title) > mailMaxTitleRunes {
		return apiError("INVALID_REQUEST", fmt.Sprintf("邮件标题不能为空且不能超过 %d 个字符", mailMaxTitleRunes))
	}
	if input.Body == "" || utf8.RuneCountInString(input.Body) > mailMaxBodyRunes {
		return apiError("INVALID_REQUEST", fmt.Sprintf("邮件正文不能为空且不能超过 %d 个字符", mailMaxBodyRunes))
	}
	if input.ClientRequestID != "" && !mailRequestIDPattern.MatchString(input.ClientRequestID) {
		return apiError("INVALID_REQUEST", "请求标识只能包含字母、数字和 . _ : -，且不超过 128 个字符")
	}
	if len(input.Recipients) > mailMaxRecipients {
		return apiError("INVALID_REQUEST", fmt.Sprintf("收件人不能超过 %d 个", mailMaxRecipients))
	}
	if input.Audience == "explicit" {
		if len(input.Recipients) == 0 {
			return apiError("INVALID_REQUEST", "指定玩家邮件至少需要一个收件人")
		}
	} else if len(input.Recipients) > 0 {
		return apiError("INVALID_REQUEST", "在线或全服邮件不能同时填写收件人")
	}
	for index := range input.Recipients {
		input.Recipients[index] = strings.ToLower(strings.TrimSpace(input.Recipients[index]))
		if !mailUUIDPattern.MatchString(input.Recipients[index]) {
			return apiError("INVALID_REQUEST", fmt.Sprintf("第 %d 个收件人 UUID 格式无效", index+1))
		}
	}
	input.Recipients = dedupeMailRecipients(input.Recipients)
	if input.ExpiresAt != nil {
		if !input.ExpiresAt.After(time.Now()) {
			return apiError("INVALID_REQUEST", "过期时间必须晚于当前时间")
		}
		input.ExpiresAt = utcTime(input.ExpiresAt)
	} else if input.Audience != "explicit" {
		return apiError("INVALID_REQUEST", "在线或全服邮件必须设置过期时间")
	}
	if len(input.Attachments) > mailMaxAttachments {
		return apiError("INVALID_REQUEST", fmt.Sprintf("附件不能超过 %d 个", mailMaxAttachments))
	}
	for index := range input.Attachments {
		if err := normalizeMailAttachment(&input.Attachments[index], input.Type); err != nil {
			if apiErr, ok := err.(*APIError); ok {
				return apiError(apiErr.Code, fmt.Sprintf("第 %d 个附件：%s", index+1, apiErr.Message))
			}
			return err
		}
	}
	if len(splitMailPages(input.Body)) > mailMaxPages {
		return apiError("INVALID_REQUEST", fmt.Sprintf("邮件正文超过 %d 页", mailMaxPages))
	}
	return nil
}

func normalizeMailAttachment(input *mailAttachmentInput, mailType string) error {
	input.Kind = strings.ToLower(strings.TrimSpace(input.Kind))
	input.DisplayName = strings.TrimSpace(input.DisplayName)
	input.Icon = strings.TrimSpace(input.Icon)
	input.ItemKey = strings.ToLower(strings.TrimSpace(input.ItemKey))
	input.CurrencyID = strings.ToLower(strings.TrimSpace(input.CurrencyID))
	input.Command = strings.TrimSpace(input.Command)
	if utf8.RuneCountInString(input.DisplayName) > mailMaxDisplayRunes {
		return apiError("INVALID_REQUEST", fmt.Sprintf("显示名不能超过 %d 个字符", mailMaxDisplayRunes))
	}
	if len(input.Icon) > mailMaxIconLength {
		return apiError("INVALID_REQUEST", fmt.Sprintf("图标不能超过 %d 个字节", mailMaxIconLength))
	}
	switch input.Kind {
	case "item":
		if input.ItemKey == "" || len(input.ItemKey) > mailMaxItemKeyLength || input.ItemAmount <= 0 {
			return apiError("INVALID_REQUEST", "物品附件需要 item_key 和大于 0 的 item_amount")
		}
		input.CurrencyID, input.CurrencyAmount, input.Command = "", 0, ""
	case "currency":
		if input.CurrencyID == "" || len(input.CurrencyID) > mailMaxCurrencyLength || input.CurrencyAmount <= 0 {
			return apiError("INVALID_REQUEST", "货币附件需要 currency_id 和大于 0 的 currency_amount")
		}
		input.ItemKey, input.ItemAmount, input.Command = "", 0, ""
	case "command":
		if mailType != "system" {
			return apiError("INVALID_REQUEST", "命令附件仅系统邮件可用")
		}
		if input.Command == "" || len(input.Command) > mailMaxCommandRunes {
			return apiError("INVALID_REQUEST", fmt.Sprintf("命令附件需要 1 到 %d 个字符的 command", mailMaxCommandRunes))
		}
		input.ItemKey, input.ItemAmount, input.CurrencyID, input.CurrencyAmount = "", 0, "", 0
	default:
		return apiError("INVALID_REQUEST", "附件类型必须是 item、currency 或 command")
	}
	return nil
}

func buildMailSendPayload(input mailSendInput, fallbackRequestID string) mailSendPayload {
	requestID := input.ClientRequestID
	if requestID == "" {
		requestID = "panel-" + fallbackRequestID
	}
	payload := mailSendPayload{
		RequestID:     requestID,
		Type:          input.Type,
		Audience:      input.Audience,
		SenderDisplay: input.SenderDisplay,
		Icon:          input.Icon,
		Title:         input.Title,
		Pages:         splitMailPages(input.Body),
		Recipients:    input.Recipients,
		Attachments:   input.Attachments,
		ExpiresAt:     input.ExpiresAt,
	}
	if input.SenderUUID != "" {
		sender := input.SenderUUID
		payload.SenderUUID = &sender
	}
	if len(payload.Recipients) == 0 {
		payload.Recipients = nil
	}
	if len(payload.Attachments) == 0 {
		payload.Attachments = nil
	}
	return payload
}

// splitMailPages 把正文按 PlayerData 的 2048 字符/页 限制切分，优先保留换行。
func splitMailPages(body string) []string {
	body = strings.TrimSpace(body)
	if body == "" {
		return nil
	}
	pages := make([]string, 0, 4)
	current := make([]rune, 0, mailMaxPageRunes)
	appendPage := func(page []rune) {
		if value := strings.TrimSpace(string(page)); value != "" {
			pages = append(pages, value)
		}
	}
	flush := func() {
		if len(current) == 0 {
			return
		}
		appendPage(current)
		current = current[:0]
	}
	appendLine := func(line []rune) {
		for {
			if len(current) > 0 {
				if len(current)+1+len(line) <= mailMaxPageRunes {
					current = append(current, '\n')
					current = append(current, line...)
					return
				}
				flush()
				continue
			}
			if len(line) <= mailMaxPageRunes {
				current = append(current, line...)
				return
			}
			appendPage(line[:mailMaxPageRunes])
			line = line[mailMaxPageRunes:]
		}
	}
	for _, raw := range strings.Split(body, "\n") {
		appendLine([]rune(strings.TrimSuffix(raw, "\r")))
	}
	flush()
	return pages
}

func dedupeMailRecipients(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	return result
}

func utcTime(value *time.Time) *time.Time {
	utc := value.UTC()
	return &utc
}

func playerDataError(err error) error {
	var remote *playerdata.Error
	if errors.As(err, &remote) {
		if remote.StatusCode >= 400 && remote.StatusCode < 500 {
			return apiError("PLAYERDATA_ERROR", playerDataRejection(remote))
		}
		return apiError("PLAYERDATA_ERROR", playerDataServerFailure(remote))
	}
	return apiError("PLAYERDATA_UNAVAILABLE", "PlayerData 邮件服务当前不可用")
}

func playerDataServerFailure(remote *playerdata.Error) string {
	detail := fmt.Sprintf("HTTP %d", remote.StatusCode)
	if remote.Code != "" {
		detail += " " + remote.Code
	}
	message := "PlayerData 邮件服务返回错误（" + detail
	if remote.RequestID != "" {
		message += "，请求 ID " + remote.RequestID
	}
	return message + "），请查看 PlayerData 服务端日志"
}

func playerDataRejection(remote *playerdata.Error) string {
	switch remote.Code {
	case "UNAUTHORIZED":
		return "PlayerData 拒绝了邮件请求：面板 Token 无效或未授权"
	case "FORBIDDEN":
		return "PlayerData 拒绝了邮件请求：Token 缺少 mail:send 权限"
	case "NOT_FOUND":
		return "PlayerData 拒绝了邮件请求：服务端没有邮件接口，请确认 PlayerData 版本"
	case "INVALID_JSON":
		return "PlayerData 拒绝了邮件请求：请求字段与该版本 PlayerData 不匹配"
	case "INVALID_ARGUMENT":
		if message := strings.TrimSpace(remote.Message); message != "" {
			return "PlayerData 拒绝了邮件请求：" + message
		}
		return "PlayerData 拒绝了邮件请求：邮件参数不合法"
	case "MAIL_OPERATION_CONFLICT":
		return "PlayerData 判定该请求已提交且参数不同，请更换请求标识后重试"
	default:
		if message := strings.TrimSpace(remote.Message); message != "" {
			return "PlayerData 拒绝了邮件请求：" + message
		}
		if remote.Code != "" {
			return "PlayerData 拒绝了邮件请求（" + remote.Code + "）"
		}
		return "PlayerData 拒绝了邮件请求"
	}
}
