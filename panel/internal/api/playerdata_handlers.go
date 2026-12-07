package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"PrismPanel/internal/playerdata"
)

func (s *Server) handlePlayerDataProfile(writer http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodGet {
		methodNotAllowed(writer, "GET")
		return
	}
	by := strings.ToLower(strings.TrimSpace(request.URL.Query().Get("by")))
	value := strings.TrimSpace(request.URL.Query().Get("value"))
	if !validPlayerDataProfileLookup(by) || value == "" {
		writeRequestError(writer, apiError("INVALID_REQUEST", "by 必须是 uuid、uid、xuid 或 name，且 value 不能为空"))
		return
	}
	data, err := s.playerData.Profile(request.Context(), by, value)
	if err != nil {
		writeRequestError(writer, playerDataProxyError(err))
		return
	}
	writeRawPlayerDataSuccess(writer, data)
}

func (s *Server) handlePlayerDataPlayer(writer http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodGet {
		methodNotAllowed(writer, "GET")
		return
	}
	parts := strings.Split(strings.Trim(strings.TrimPrefix(request.URL.Path, "/api/v1/playerdata/players/"), "/"), "/")
	if len(parts) < 2 || len(parts) > 3 || parts[0] == "" {
		writeRequestError(writer, apiError("NOT_FOUND", "PlayerData 玩家接口不存在"))
		return
	}
	uuid, err := url.PathUnescape(parts[0])
	if err != nil || strings.TrimSpace(uuid) == "" {
		writeRequestError(writer, apiError("INVALID_REQUEST", "玩家 UUID 无效"))
		return
	}
	var data json.RawMessage
	switch {
	case parts[1] == "orders" && len(parts) == 3 && parts[2] == "pending":
		data, err = s.playerData.PendingOrders(request.Context(), uuid)
	case parts[1] == "orders" && len(parts) == 3 && parts[2] == "raw-pending":
		data, err = s.playerData.RawPendingOrders(request.Context(), uuid)
	case parts[1] == "identities" && len(parts) == 2:
		data, err = s.playerData.Identities(request.Context(), uuid)
	default:
		writeRequestError(writer, apiError("NOT_FOUND", "PlayerData 玩家接口不存在"))
		return
	}
	if err != nil {
		writeRequestError(writer, playerDataProxyError(err))
		return
	}
	writeRawPlayerDataSuccess(writer, data)
}

func (s *Server) handlePlayerDataPendingOrders(writer http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodGet {
		methodNotAllowed(writer, "GET")
		return
	}
	uuid := strings.TrimSpace(request.URL.Query().Get("uuid"))
	if uuid == "" {
		writeRequestError(writer, apiError("INVALID_REQUEST", "uuid 不能为空"))
		return
	}
	data, err := s.playerData.PendingOrders(request.Context(), uuid)
	if err != nil {
		writeRequestError(writer, playerDataProxyError(err))
		return
	}
	writeRawPlayerDataSuccess(writer, data)
}

func (s *Server) handlePlayerDataNotifyShip(writer http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodPost {
		methodNotAllowed(writer, "POST")
		return
	}
	var input struct {
		UUID           string `json:"uuid"`
		OrderID        string `json:"order_id"`
		OrderReference string `json:"order_reference"`
	}
	body, err := readBody(request)
	if err == nil {
		err = json.Unmarshal(body, &input)
	}
	input.UUID = strings.TrimSpace(input.UUID)
	input.OrderID = strings.TrimSpace(input.OrderID)
	input.OrderReference = strings.TrimSpace(input.OrderReference)
	if err == nil && (input.UUID == "" || (input.OrderID == "" && input.OrderReference == "")) {
		err = apiError("INVALID_REQUEST", "uuid 和 order_id 不能为空")
	}
	if err != nil {
		s.record(request, "playerdata.order.notify_ship", input.OrderID+input.OrderReference, nil, err)
		writeRequestError(writer, publicError(err))
		return
	}
	payload := map[string]string{"uuid": input.UUID}
	orderKey := input.OrderID
	if input.OrderID != "" {
		payload["order_id"] = input.OrderID
	} else {
		payload["order_reference"] = input.OrderReference
		orderKey = input.OrderReference
	}
	data, err := s.playerData.NotifyShip(request.Context(), payload)
	s.record(request, "playerdata.order.notify_ship", orderKey, map[string]any{
		"uuid": input.UUID, "order_id": input.OrderID,
	}, err)
	if err != nil {
		writeRequestError(writer, playerDataProxyError(err))
		return
	}
	writeRawPlayerDataSuccess(writer, data)
}

func validPlayerDataProfileLookup(by string) bool {
	switch by {
	case "uuid", "uid", "xuid", "name":
		return true
	default:
		return false
	}
}

func writeRawPlayerDataSuccess(writer http.ResponseWriter, data json.RawMessage) {
	if len(data) == 0 {
		data = json.RawMessage(`{}`)
	}
	writeSuccess(writer, data)
}

func playerDataProxyError(err error) error {
	var remote *playerdata.Error
	if errors.As(err, &remote) {
		if remote.StatusCode >= 400 && remote.StatusCode < 500 {
			if remote.Message != "" {
				return apiError("PLAYERDATA_ERROR", remote.Message)
			}
			return apiError("PLAYERDATA_ERROR", "PlayerData 拒绝了请求")
		}
		return apiError("PLAYERDATA_ERROR", "PlayerData 服务返回错误")
	}
	return apiError("PLAYERDATA_UNAVAILABLE", "PlayerData 服务当前不可用")
}
