package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"PrismPanel/internal/store"
)

// alertOverviewWindow bounds how long an unacknowledged alert keeps showing on
// the overview. The audit log keeps the underlying event forever.
const alertOverviewWindow = 7 * 24 * time.Hour

func (s *Server) handleAlerts(writer http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodGet {
		methodNotAllowed(writer, "GET")
		return
	}
	if err := s.authorize(request, "alert.view"); err != nil {
		writeRequestError(writer, err)
		return
	}
	limit := queryInt(request, "limit", 20)
	if limit < 1 || limit > 100 {
		limit = 20
	}
	since := time.Now().UTC().Add(-alertOverviewWindow)
	items, err := s.store.ListOpenAlerts(request.Context(), since, limit)
	if err != nil {
		writeRequestError(writer, err)
		return
	}
	total, err := s.store.CountOpenAlerts(request.Context(), since)
	if err != nil {
		writeRequestError(writer, err)
		return
	}
	writeSuccess(writer, map[string]any{
		"items": items, "total": total, "window_hours": int(alertOverviewWindow.Hours()),
	})
}

func (s *Server) handleAlert(writer http.ResponseWriter, request *http.Request) {
	path := strings.Trim(strings.TrimPrefix(request.URL.Path, "/api/v1/alerts/"), "/")
	parts := strings.Split(path, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] != "ack" {
		http.NotFound(writer, request)
		return
	}
	if request.Method != http.MethodPost {
		methodNotAllowed(writer, "POST")
		return
	}
	if err := s.authorize(request, "alert.acknowledge"); err != nil {
		writeRequestError(writer, err)
		return
	}
	var input struct {
		Note string `json:"note"`
	}
	if body, err := readBody(request); err == nil && len(body) > 0 {
		_ = json.Unmarshal(body, &input)
	}
	note := strings.TrimSpace(input.Note)
	if len([]rune(note)) > 500 {
		note = string([]rune(note)[:500])
	}
	session := currentSession(request)
	changed, err := s.store.AckAlert(
		request.Context(), parts[0], session.User.ID, session.User.Username, note, time.Now().UTC(),
	)
	err = publicError(err)
	s.recordResource(request, "alert.acknowledge", parts[0], "", map[string]any{"note": note}, err)
	if err != nil {
		writeRequestError(writer, err)
		return
	}
	if !changed {
		writeRequestError(writer, apiError("NOT_FOUND", "告警不存在或已被确认"))
		return
	}
	writeSuccess(writer, map[string]any{"acknowledged": true})
}

// overviewAlerts returns the alert badge count and the newest entries. It is
// shared by the dashboard payload; callers without alert.view get an empty set.
func (s *Server) overviewAlerts(request *http.Request) (int, []store.AuditAlert) {
	if !s.allow(request, "alert.view") {
		return 0, []store.AuditAlert{}
	}
	since := time.Now().UTC().Add(-alertOverviewWindow)
	count, err := s.store.CountOpenAlerts(request.Context(), since)
	if err != nil {
		s.logger.Error("count open alerts", "error", err)
		count = 0
	}
	items, err := s.store.ListOpenAlerts(request.Context(), since, 5)
	if err != nil {
		s.logger.Error("list open alerts", "error", err)
		items = []store.AuditAlert{}
	}
	return count, items
}
