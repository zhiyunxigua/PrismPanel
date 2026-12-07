package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"PrismPanel/internal/playerdata"
	"PrismPanel/internal/store"
)

const (
	ticketMaxReplyRunes = 8192
	ticketMaxGrants     = 64
)

var (
	ticketTypePattern = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)
	ticketProgresses  = map[string]bool{
		"pending": true, "processing": true, "waiting_player": true,
		"resolved": true, "rejected": true, "withdrawn": true,
	}
	ticketTerminalProgresses = map[string]bool{
		"resolved": true, "rejected": true, "withdrawn": true,
	}
	defaultTicketTypes = []string{"bug", "feedback", "report", "appeal", "other"}
)

type ticketUserRef struct {
	UserID      string `json:"user_id"`
	Username    string `json:"username,omitempty"`
	DisplayName string `json:"display_name,omitempty"`
	PlayerUUID  string `json:"player_uuid"`
	PlayerName  string `json:"player_name,omitempty"`
}

type ticketView struct {
	playerdata.Ticket
	AssigneeUser *ticketUserRef `json:"assignee_user,omitempty"`
	CanHandle    bool           `json:"can_handle"`
}

type ticketListView struct {
	Tickets   []ticketView   `json:"tickets"`
	Counts    map[string]int `json:"counts"`
	Types     []string       `json:"types"`
	MyPlayer  *ticketUserRef `json:"my_player,omitempty"`
	CanAssign bool           `json:"can_assign"`
	CanGrant  bool           `json:"can_grant"`
	CanReply  bool           `json:"can_reply"`
}

type ticketOperatorView struct {
	UserID      string              `json:"user_id"`
	Username    string              `json:"username"`
	DisplayName string              `json:"display_name"`
	Status      string              `json:"status"`
	PlayerUUID  string              `json:"player_uuid,omitempty"`
	PlayerName  string              `json:"player_name,omitempty"`
	Grants      []store.TicketGrant `json:"grants"`
}

func (s *Server) handleTickets(writer http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodGet {
		methodNotAllowed(writer, "GET")
		return
	}
	if s.playerData == nil {
		writeRequestError(writer, apiError("PLAYERDATA_UNAVAILABLE", "PlayerData 服务当前不可用"))
		return
	}
	user := currentSession(request).User
	bindings, binding, grants, err := s.loadTicketAccess(request, user.ID)
	if err != nil {
		writeRequestError(writer, err)
		return
	}
	query := request.URL.Query()
	typeFilter := strings.ToLower(strings.TrimSpace(query.Get("type")))
	if typeFilter != "" && typeFilter != "*" && !ticketTypePattern.MatchString(typeFilter) {
		writeRequestError(writer, apiError("INVALID_REQUEST", "工单分类无效"))
		return
	}
	progressFilter := strings.ToLower(strings.TrimSpace(query.Get("progress")))
	if progressFilter != "" && !ticketProgresses[progressFilter] {
		writeRequestError(writer, apiError("INVALID_REQUEST", "工单状态无效"))
		return
	}
	assigneeID := strings.TrimSpace(query.Get("assignee"))
	playerFilter := strings.ToLower(strings.TrimSpace(query.Get("player_uuid")))
	if playerFilter != "" && !mailUUIDPattern.MatchString(playerFilter) {
		writeRequestError(writer, apiError("INVALID_REQUEST", "玩家 UUID 格式无效"))
		return
	}
	search := strings.ToLower(strings.TrimSpace(query.Get("search")))

	counts := s.ticketCounts(request)
	ticketQuery := url.Values{}
	if typeFilter != "" && typeFilter != "*" {
		ticketQuery.Set("type", typeFilter)
	}
	if progressFilter != "" {
		ticketQuery.Set("progress", progressFilter)
	}
	var assigneePlayer string
	if assigneeID != "" {
		if !user.IsSuperAdmin() && assigneeID != user.ID {
			writeRequestError(writer, apiError("FORBIDDEN", "只能筛选分配给自己的工单"))
			return
		}
		target, exists := bindingByUser(bindings, assigneeID)
		if !exists {
			writeSuccess(writer, ticketListView{
				Tickets: []ticketView{}, Counts: counts, Types: ticketTypes(nil, grants),
				MyPlayer: ticketBindingRef(binding), CanAssign: user.IsSuperAdmin(),
				CanGrant: user.IsSuperAdmin(), CanReply: binding != nil,
			})
			return
		}
		assigneePlayer = target.PlayerUUID
		ticketQuery.Set("assignee", assigneePlayer)
	}
	tickets, err := s.playerData.AdminTickets(request.Context(), ticketQuery)
	if err != nil {
		writeRequestError(writer, playerDataProxyError(err))
		return
	}

	views := make([]ticketView, 0, len(tickets))
	for _, ticket := range tickets {
		if progressFilter != "" && ticket.Progress != progressFilter {
			continue
		}
		if progressFilter == "" && ticketTerminalProgresses[ticket.Progress] {
			continue
		}
		if typeFilter != "" && typeFilter != "*" && ticket.Type != typeFilter {
			continue
		}
		if playerFilter != "" && ticket.PlayerUUID != playerFilter {
			continue
		}
		if search != "" && !ticketMatchesSearch(ticket, search) {
			continue
		}
		allowed := canHandleTicket(user, binding, grants, ticket)
		if !user.IsSuperAdmin() && !allowed {
			continue
		}
		listTicket := ticket
		listTicket.Content = ""
		views = append(views, ticketView{
			Ticket:       listTicket,
			AssigneeUser: assigneeRef(bindings, ticket.AssignedAdmin),
			CanHandle:    allowed,
		})
	}

	writeSuccess(writer, ticketListView{
		Tickets: views, Counts: counts, Types: ticketTypes(tickets, grants),
		MyPlayer: ticketBindingRef(binding), CanAssign: user.IsSuperAdmin(),
		CanGrant: user.IsSuperAdmin(), CanReply: binding != nil,
	})
}

func (s *Server) handleTicket(writer http.ResponseWriter, request *http.Request) {
	path := strings.Trim(strings.TrimPrefix(request.URL.Path, "/api/v1/tickets/"), "/")
	parts := strings.Split(path, "/")
	if len(parts) < 1 || len(parts) > 2 || parts[0] == "" {
		http.NotFound(writer, request)
		return
	}
	ticketID, err := strconv.ParseUint(parts[0], 10, 64)
	if err != nil {
		writeRequestError(writer, apiError("INVALID_REQUEST", "工单 ID 无效"))
		return
	}
	if len(parts) == 1 {
		s.getTicketDetail(writer, request, ticketID)
		return
	}
	s.mutateTicket(writer, request, ticketID, parts[1])
}

func (s *Server) getTicketDetail(writer http.ResponseWriter, request *http.Request, ticketID uint64) {
	if request.Method != http.MethodGet {
		methodNotAllowed(writer, "GET")
		return
	}
	user := currentSession(request).User
	detail, err := s.playerData.TicketDetail(request.Context(), ticketID)
	if err != nil {
		writeRequestError(writer, playerDataProxyError(err))
		return
	}
	bindings, binding, grants, err := s.loadTicketAccess(request, user.ID)
	if err != nil {
		writeRequestError(writer, err)
		return
	}
	allowed := canHandleTicket(user, binding, grants, detail.Ticket)
	if !user.IsSuperAdmin() && !allowed {
		writeRequestError(writer, apiError("FORBIDDEN", "无权查看该工单"))
		return
	}
	writeSuccess(writer, map[string]any{
		"ticket": ticketView{
			Ticket:       detail.Ticket,
			AssigneeUser: assigneeRef(bindings, detail.AssignedAdmin),
			CanHandle:    allowed,
		},
		"messages": detail.Messages,
	})
}

func (s *Server) mutateTicket(writer http.ResponseWriter, request *http.Request, ticketID uint64, action string) {
	if request.Method != http.MethodPost {
		methodNotAllowed(writer, "POST")
		return
	}
	switch action {
	case "reply":
		s.replyTicket(writer, request, ticketID)
	case "progress":
		s.progressTicket(writer, request, ticketID)
	case "assign":
		s.assignTicket(writer, request, ticketID)
	default:
		http.NotFound(writer, request)
	}
}

func (s *Server) replyTicket(writer http.ResponseWriter, request *http.Request, ticketID uint64) {
	var input struct {
		Body string `json:"body"`
	}
	body, err := readBody(request)
	if err == nil {
		err = json.Unmarshal(body, &input)
	}
	input.Body = strings.TrimSpace(input.Body)
	if err == nil && (input.Body == "" || len([]rune(input.Body)) > ticketMaxReplyRunes) {
		err = apiError("INVALID_REQUEST", fmt.Sprintf("回复内容不能为空且不能超过 %d 个字符", ticketMaxReplyRunes))
	}
	if err != nil {
		writeRequestError(writer, err)
		return
	}
	user := currentSession(request).User
	detail, err := s.playerData.TicketDetail(request.Context(), ticketID)
	if err != nil {
		writeRequestError(writer, playerDataProxyError(err))
		return
	}
	_, binding, grants, err := s.loadTicketAccess(request, user.ID)
	if err != nil {
		writeRequestError(writer, err)
		return
	}
	if !user.IsSuperAdmin() && !canHandleTicket(user, binding, grants, detail.Ticket) {
		writeRequestError(writer, apiError("FORBIDDEN", "无权处理该工单"))
		return
	}
	if ticketTerminalProgresses[detail.Progress] {
		writeRequestError(writer, apiError("CONFLICT", "该工单已完成，不能继续回复"))
		return
	}
	if binding == nil {
		writeRequestError(writer, apiError("INVALID_REQUEST", "请先在用户管理中绑定玩家后再回复工单"))
		return
	}
	actor := binding.PlayerUUID
	data, err := s.playerData.TicketAction(request.Context(), "reply", map[string]any{
		"uuid": actor, "ticket_id": ticketID, "body": input.Body,
	})
	if err != nil {
		writeRequestError(writer, playerDataProxyError(err))
		return
	}
	detailView := map[string]any{"type": detail.Type, "progress": detail.Progress, "length": len([]rune(input.Body))}
	s.record(request, "ticket.reply", strconv.FormatUint(ticketID, 10), detailView, nil)
	writeTicketActionData(writer, data)
}

func (s *Server) progressTicket(writer http.ResponseWriter, request *http.Request, ticketID uint64) {
	var input struct {
		Progress string `json:"progress"`
	}
	body, err := readBody(request)
	if err == nil {
		err = json.Unmarshal(body, &input)
	}
	input.Progress = strings.ToLower(strings.TrimSpace(input.Progress))
	if err == nil && !ticketProgresses[input.Progress] {
		err = apiError("INVALID_REQUEST", "工单状态无效")
	}
	if err != nil {
		writeRequestError(writer, err)
		return
	}
	user := currentSession(request).User
	detail, err := s.playerData.TicketDetail(request.Context(), ticketID)
	if err != nil {
		writeRequestError(writer, playerDataProxyError(err))
		return
	}
	_, binding, grants, err := s.loadTicketAccess(request, user.ID)
	if err != nil {
		writeRequestError(writer, err)
		return
	}
	if !user.IsSuperAdmin() && !canHandleTicket(user, binding, grants, detail.Ticket) {
		writeRequestError(writer, apiError("FORBIDDEN", "无权处理该工单"))
		return
	}
	if ticketTerminalProgresses[detail.Progress] {
		writeRequestError(writer, apiError("CONFLICT", "该工单已完成，不能修改状态"))
		return
	}
	actor := ""
	if binding != nil {
		actor = binding.PlayerUUID
	}
	data, err := s.playerData.TicketAction(request.Context(), "progress", map[string]any{
		"uuid": actor, "ticket_id": ticketID, "progress": input.Progress,
	})
	if err != nil {
		writeRequestError(writer, playerDataProxyError(err))
		return
	}
	s.record(request, "ticket.progress", strconv.FormatUint(ticketID, 10), map[string]any{
		"from": detail.Progress, "to": input.Progress,
	}, nil)
	writeTicketActionData(writer, data)
}

func (s *Server) assignTicket(writer http.ResponseWriter, request *http.Request, ticketID uint64) {
	if !currentSession(request).User.IsSuperAdmin() {
		writeRequestError(writer, apiError("FORBIDDEN", "仅超级管理员可以分配工单"))
		return
	}
	var input struct {
		UserID string `json:"user_id"`
	}
	body, err := readBody(request)
	if err == nil {
		err = json.Unmarshal(body, &input)
	}
	if err != nil {
		writeRequestError(writer, apiError("INVALID_REQUEST", "请求体格式无效"))
		return
	}
	user := currentSession(request).User
	detail, err := s.playerData.TicketDetail(request.Context(), ticketID)
	if err != nil {
		writeRequestError(writer, playerDataProxyError(err))
		return
	}
	if ticketTerminalProgresses[detail.Progress] {
		writeRequestError(writer, apiError("CONFLICT", "该工单已完成，不能再分配"))
		return
	}
	operatorBinding, _ := s.store.GetPlayerBindingByUser(request.Context(), user.ID)
	actor := ""
	if operatorBinding.PlayerUUID != "" {
		actor = operatorBinding.PlayerUUID
	}
	assignee := ""
	targetUserID := strings.TrimSpace(input.UserID)
	if targetUserID != "" {
		binding, err := s.store.GetPlayerBindingByUser(request.Context(), targetUserID)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				writeRequestError(writer, apiError("INVALID_REQUEST", "该用户还没有绑定玩家，不能作为工单负责人"))
				return
			}
			writeRequestError(writer, err)
			return
		}
		assignee = binding.PlayerUUID
	}
	data, err := s.playerData.TicketAction(request.Context(), "assign", map[string]any{
		"uuid": actor, "ticket_id": ticketID, "assignee": assignee,
	})
	if err != nil {
		writeRequestError(writer, playerDataProxyError(err))
		return
	}
	s.record(request, "ticket.assign", strconv.FormatUint(ticketID, 10), map[string]any{
		"user_id": targetUserID, "assignee": assignee,
	}, nil)
	writeTicketActionData(writer, data)
}

func writeTicketActionData(writer http.ResponseWriter, data json.RawMessage) {
	if len(data) == 0 {
		writeSuccess(writer, map[string]any{})
		return
	}
	var value any
	if err := json.Unmarshal(data, &value); err != nil {
		writeSuccess(writer, map[string]any{})
		return
	}
	writeSuccess(writer, value)
}

func (s *Server) loadTicketAccess(request *http.Request, userID string) ([]store.PlayerBinding, *store.PlayerBinding, []store.TicketGrant, error) {
	bindings, err := s.store.ListPlayerBindings(request.Context())
	if err != nil {
		return nil, nil, nil, err
	}
	var binding *store.PlayerBinding
	if value, ok := bindingByUser(bindings, userID); ok {
		binding = &value
	}
	grants, err := s.store.ListTicketGrants(request.Context(), userID)
	if err != nil {
		return nil, nil, nil, err
	}
	return bindings, binding, grants, nil
}

func (s *Server) ticketCounts(request *http.Request) map[string]int {
	counts := map[string]int{
		"pending": 0, "processing": 0, "waiting_player": 0,
		"resolved": 0, "rejected": 0, "withdrawn": 0, "total": 0,
	}
	if s.playerData == nil {
		return counts
	}
	raw, err := s.playerData.TicketCounts(request.Context())
	if err != nil || len(raw) == 0 {
		tickets, listErr := s.playerData.AdminTickets(request.Context(), url.Values{})
		if listErr != nil {
			return counts
		}
		for _, ticket := range tickets {
			counts[ticket.Progress]++
		}
	} else {
		for progress, count := range raw {
			counts[progress] = count
		}
	}
	for progress, count := range counts {
		if progress != "total" {
			counts["total"] += count
		}
	}
	return counts
}

func canHandleTicket(user store.User, binding *store.PlayerBinding, grants []store.TicketGrant, ticket playerdata.Ticket) bool {
	if user.IsSuperAdmin() {
		return true
	}
	if binding != nil && ticket.AssignedAdmin != nil && *ticket.AssignedAdmin == binding.PlayerUUID {
		return true
	}
	for _, grant := range grants {
		if grant.TicketType != "*" && grant.TicketType != ticket.Type {
			continue
		}
		if grant.PlayerUUID != "" && grant.PlayerUUID != ticket.PlayerUUID {
			continue
		}
		return true
	}
	return false
}

func bindingByUser(bindings []store.PlayerBinding, userID string) (store.PlayerBinding, bool) {
	for _, binding := range bindings {
		if binding.UserID == userID {
			return binding, true
		}
	}
	return store.PlayerBinding{}, false
}

func bindingByPlayer(bindings []store.PlayerBinding, playerUUID string) (store.PlayerBinding, bool) {
	for _, binding := range bindings {
		if binding.PlayerUUID == playerUUID {
			return binding, true
		}
	}
	return store.PlayerBinding{}, false
}

func ticketBindingRef(binding *store.PlayerBinding) *ticketUserRef {
	if binding == nil {
		return nil
	}
	return &ticketUserRef{
		UserID: binding.UserID, Username: binding.Username, DisplayName: binding.DisplayName,
		PlayerUUID: binding.PlayerUUID, PlayerName: binding.PlayerName,
	}
}

func assigneeRef(bindings []store.PlayerBinding, assigned *string) *ticketUserRef {
	if assigned == nil || *assigned == "" {
		return nil
	}
	if binding, ok := bindingByPlayer(bindings, *assigned); ok {
		return ticketBindingRef(&binding)
	}
	return &ticketUserRef{PlayerUUID: *assigned}
}

func ticketMatchesSearch(ticket playerdata.Ticket, search string) bool {
	values := []string{ticket.Reference, ticket.Title, ticket.Content, ticket.PlayerUUID, ticket.Type}
	for _, value := range values {
		if strings.Contains(strings.ToLower(value), search) {
			return true
		}
	}
	return false
}

func ticketTypes(tickets []playerdata.Ticket, grants []store.TicketGrant) []string {
	set := make(map[string]struct{}, len(defaultTicketTypes)+len(tickets)+len(grants))
	for _, value := range defaultTicketTypes {
		set[value] = struct{}{}
	}
	for _, ticket := range tickets {
		if ticket.Type != "" {
			set[ticket.Type] = struct{}{}
		}
	}
	for _, grant := range grants {
		if grant.TicketType != "" && grant.TicketType != "*" {
			set[grant.TicketType] = struct{}{}
		}
	}
	result := make([]string, 0, len(set))
	for value := range set {
		result = append(result, value)
	}
	sort.Strings(result)
	return result
}

func normalizeTicketGrants(values []store.TicketGrantInput) ([]store.TicketGrantInput, error) {
	if len(values) > ticketMaxGrants {
		return nil, apiError("INVALID_REQUEST", fmt.Sprintf("授权项不能超过 %d 个", ticketMaxGrants))
	}
	result := make([]store.TicketGrantInput, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		ticketType := strings.ToLower(strings.TrimSpace(value.TicketType))
		if ticketType == "" || ticketType == "*" {
			ticketType = "*"
		} else if !ticketTypePattern.MatchString(ticketType) {
			return nil, apiError("INVALID_REQUEST", "工单分类只能包含小写字母、数字、下划线和短横线")
		}
		playerUUID := strings.ToLower(strings.TrimSpace(value.PlayerUUID))
		if playerUUID != "" && !mailUUIDPattern.MatchString(playerUUID) {
			return nil, apiError("INVALID_REQUEST", "授权玩家 UUID 格式无效")
		}
		key := ticketType + "\x00" + playerUUID
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		result = append(result, store.TicketGrantInput{TicketType: ticketType, PlayerUUID: playerUUID})
	}
	return result, nil
}

func (s *Server) handleTicketGrants(writer http.ResponseWriter, request *http.Request) {
	user := currentSession(request).User
	if !user.IsSuperAdmin() {
		writeRequestError(writer, apiError("FORBIDDEN", "仅超级管理员可以管理工单处理权限"))
		return
	}
	path := strings.Trim(strings.TrimPrefix(request.URL.Path, "/api/v1/ticket-grants"), "/")
	switch request.Method {
	case http.MethodGet:
		if path != "" {
			http.NotFound(writer, request)
			return
		}
		operators, err := s.ticketOperators(request)
		if err != nil {
			writeRequestError(writer, err)
			return
		}
		writeSuccess(writer, map[string]any{"operators": operators})
	case http.MethodPut:
		if path == "" {
			http.NotFound(writer, request)
			return
		}
		var input struct {
			Grants []store.TicketGrantInput `json:"grants"`
		}
		body, err := readBody(request)
		if err == nil {
			err = json.Unmarshal(body, &input)
		}
		var normalized []store.TicketGrantInput
		if err == nil {
			normalized, err = normalizeTicketGrants(input.Grants)
		}
		if err != nil {
			writeRequestError(writer, publicError(err))
			return
		}
		if _, err := s.store.GetUser(request.Context(), path); err != nil {
			writeRequestError(writer, publicError(err))
			return
		}
		if _, err := s.store.ReplaceTicketGrants(request.Context(), path, normalized, user.ID); err != nil {
			writeRequestError(writer, publicError(err))
			return
		}
		s.record(request, "ticket.grant.update", path, map[string]any{"grant_count": len(normalized)}, nil)
		operators, err := s.ticketOperators(request)
		if err != nil {
			writeRequestError(writer, err)
			return
		}
		writeSuccess(writer, map[string]any{"operators": operators})
	default:
		methodNotAllowed(writer, "GET, PUT")
	}
}

func (s *Server) ticketOperators(request *http.Request) ([]ticketOperatorView, error) {
	users, err := s.store.ListActiveUsers(request.Context())
	if err != nil {
		return nil, err
	}
	bindings, err := s.store.ListPlayerBindings(request.Context())
	if err != nil {
		return nil, err
	}
	grants, err := s.store.ListTicketGrants(request.Context(), "")
	if err != nil {
		return nil, err
	}
	grantsByUser := make(map[string][]store.TicketGrant, len(users))
	for _, grant := range grants {
		grantsByUser[grant.UserID] = append(grantsByUser[grant.UserID], grant)
	}
	result := make([]ticketOperatorView, 0, len(users))
	for _, user := range users {
		view := ticketOperatorView{
			UserID: user.ID, Username: user.Username, DisplayName: user.DisplayName,
			Status: user.Status, Grants: grantsByUser[user.ID],
		}
		if view.Grants == nil {
			view.Grants = []store.TicketGrant{}
		}
		if binding, ok := bindingByUser(bindings, user.ID); ok {
			view.PlayerUUID = binding.PlayerUUID
			view.PlayerName = binding.PlayerName
		}
		result = append(result, view)
	}
	return result, nil
}
