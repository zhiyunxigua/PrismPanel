package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"PrismPanel/internal/store"
)

type playerProfileView struct {
	UUID string `json:"uuid"`
	Name string `json:"name"`
}

func (s *Server) handlePlayerBindings(writer http.ResponseWriter, request *http.Request) {
	user := currentSession(request).User
	switch request.Method {
	case http.MethodGet:
		s.getPlayerBinding(writer, request, user)
	case http.MethodPut:
		s.putPlayerBinding(writer, request, user)
	case http.MethodDelete:
		s.deletePlayerBinding(writer, request, user)
	default:
		methodNotAllowed(writer, "GET, PUT, DELETE")
	}
}

func (s *Server) getPlayerBinding(writer http.ResponseWriter, request *http.Request, user store.User) {
	query := request.URL.Query()
	userID := strings.TrimSpace(query.Get("user_id"))
	playerUUID := strings.ToLower(strings.TrimSpace(query.Get("player_uuid")))
	if userID != "" && playerUUID != "" {
		writeRequestError(writer, apiError("INVALID_REQUEST", "user_id 和 player_uuid 只能提供一个"))
		return
	}
	if userID == "" && playerUUID == "" {
		if !user.IsSuperAdmin() {
			writeRequestError(writer, apiError("FORBIDDEN", "仅超级管理员可以查看全部绑定"))
			return
		}
		bindings, err := s.store.ListPlayerBindings(request.Context())
		if err != nil {
			writeRequestError(writer, err)
			return
		}
		writeSuccess(writer, map[string]any{"bindings": bindings})
		return
	}
	if userID != "" {
		if userID != user.ID {
			if err := s.authorize(request, "user.view"); err != nil {
				writeRequestError(writer, err)
				return
			}
		}
		binding, err := s.store.GetPlayerBindingByUser(request.Context(), userID)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				writeSuccess(writer, map[string]any{"binding": nil})
				return
			}
			writeRequestError(writer, err)
			return
		}
		writeSuccess(writer, map[string]any{"binding": binding})
		return
	}
	if err := s.authorizeAny(request, "player.view", "user.update"); err != nil {
		writeRequestError(writer, err)
		return
	}
	binding, err := s.store.GetPlayerBindingByPlayer(request.Context(), playerUUID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeSuccess(writer, map[string]any{"binding": nil})
			return
		}
		writeRequestError(writer, err)
		return
	}
	writeSuccess(writer, map[string]any{"binding": binding})
}

func (s *Server) putPlayerBinding(writer http.ResponseWriter, request *http.Request, user store.User) {
	if err := s.authorize(request, "user.update"); err != nil {
		writeRequestError(writer, err)
		return
	}
	var input struct {
		UserID     string `json:"user_id"`
		PlayerUUID string `json:"player_uuid"`
	}
	body, err := readBody(request)
	if err == nil {
		err = json.Unmarshal(body, &input)
	}
	input.UserID = strings.TrimSpace(input.UserID)
	input.PlayerUUID = strings.ToLower(strings.TrimSpace(input.PlayerUUID))
	if err == nil && (input.UserID == "" || input.PlayerUUID == "") {
		err = apiError("INVALID_REQUEST", "user_id 和 player_uuid 都不能为空")
	}
	if err == nil && !mailUUIDPattern.MatchString(input.PlayerUUID) {
		err = apiError("INVALID_REQUEST", "玩家 UUID 格式无效")
	}
	var target store.User
	if err == nil {
		target, err = s.manageableUser(request, input.UserID)
	}
	if err != nil {
		writeRequestError(writer, publicError(err))
		return
	}
	var profile playerProfileView
	if s.playerData == nil {
		writeRequestError(writer, apiError("PLAYERDATA_UNAVAILABLE", "PlayerData 服务当前不可用"))
		return
	}
	data, err := s.playerData.Profile(request.Context(), "uuid", input.PlayerUUID)
	if err != nil {
		writeRequestError(writer, playerDataProxyError(err))
		return
	}
	if len(data) > 0 {
		if decodeErr := json.Unmarshal(data, &profile); decodeErr != nil {
			writeRequestError(writer, apiError("PLAYERDATA_ERROR", "PlayerData 玩家资料格式无效"))
			return
		}
	}
	if profile.UUID == "" {
		profile.UUID = input.PlayerUUID
	}
	profile.UUID = strings.ToLower(strings.TrimSpace(profile.UUID))
	profile.Name = strings.TrimSpace(profile.Name)
	binding, err := s.store.BindUserPlayer(request.Context(), target.ID, profile.UUID, profile.Name, user.ID)
	if err != nil {
		if errors.Is(err, store.ErrPlayerAlreadyBound) {
			writeRequestError(writer, apiError("CONFLICT", "该玩家已经绑定了其他面板用户"))
			return
		}
		writeRequestError(writer, publicError(err))
		return
	}
	s.record(request, "player.binding.update", target.ID, map[string]any{
		"player_uuid": binding.PlayerUUID, "player_name": binding.PlayerName,
	}, nil)
	writeSuccess(writer, map[string]any{"binding": binding})
}

func (s *Server) deletePlayerBinding(writer http.ResponseWriter, request *http.Request, user store.User) {
	if err := s.authorize(request, "user.update"); err != nil {
		writeRequestError(writer, err)
		return
	}
	query := request.URL.Query()
	userID := strings.TrimSpace(query.Get("user_id"))
	playerUUID := strings.ToLower(strings.TrimSpace(query.Get("player_uuid")))
	if userID == "" && playerUUID == "" {
		writeRequestError(writer, apiError("INVALID_REQUEST", "user_id 和 player_uuid 至少提供一个"))
		return
	}
	if userID != "" {
		target, err := s.manageableUser(request, userID)
		if err != nil {
			writeRequestError(writer, publicError(err))
			return
		}
		if err := s.store.UnbindUserPlayer(request.Context(), target.ID); err != nil {
			writeRequestError(writer, err)
			return
		}
		s.record(request, "player.binding.delete", target.ID, nil, nil)
		writeSuccess(writer, map[string]any{})
		return
	}
	binding, err := s.store.GetPlayerBindingByPlayer(request.Context(), playerUUID)
	if err == nil {
		if _, manageErr := s.manageableUser(request, binding.UserID); manageErr != nil {
			writeRequestError(writer, publicError(manageErr))
			return
		}
	} else if !errors.Is(err, store.ErrNotFound) {
		writeRequestError(writer, err)
		return
	}
	if err := s.store.UnbindPlayer(request.Context(), playerUUID); err != nil {
		writeRequestError(writer, err)
		return
	}
	s.record(request, "player.binding.delete", playerUUID, nil, nil)
	writeSuccess(writer, map[string]any{})
}

func (s *Server) attachUserBindings(request *http.Request, users []store.User) {
	if len(users) == 0 {
		return
	}
	bindings, err := s.store.ListPlayerBindings(request.Context())
	if err != nil {
		return
	}
	byUser := make(map[string]store.PlayerBinding, len(bindings))
	for _, binding := range bindings {
		byUser[binding.UserID] = binding
	}
	for index := range users {
		if binding, ok := byUser[users[index].ID]; ok {
			copy := binding
			users[index].PlayerBinding = &copy
		}
	}
}

func (s *Server) attachUserBinding(request *http.Request, user *store.User) {
	binding, err := s.store.GetPlayerBindingByUser(request.Context(), user.ID)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			s.logger.Warn("load player binding", "user_id", user.ID, "error", err)
		}
		return
	}
	user.PlayerBinding = &binding
}
