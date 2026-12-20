package api

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"PrismPanel/internal/store"
)

type sessionContextKey struct{}
type requestIDContextKey struct{}
type auditRecorderContextKey struct{}

// auditRecorder flags whether a request produced an explicit business audit
// entry. The authenticated middleware uses it to add a safety net entry for any
// mutating request whose handler forgot to record itself.
type auditRecorder struct {
	recorded bool
}

func markAuditRecorded(request *http.Request) {
	if recorder, ok := request.Context().Value(auditRecorderContextKey{}).(*auditRecorder); ok {
		recorder.recorded = true
	}
}

func auditRecorded(request *http.Request) bool {
	recorder, ok := request.Context().Value(auditRecorderContextKey{}).(*auditRecorder)
	return ok && recorder.recorded
}

// statusWriter remembers the response status without dropping the optional
// interfaces (Hijacker, Flusher) some handlers rely on.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hijacker, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("underlying response writer does not support hijacking")
	}
	return hijacker.Hijack()
}

func (w *statusWriter) Flush() {
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (w *statusWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (s *Server) withRequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		raw := make([]byte, 16)
		if _, err := rand.Read(raw); err != nil {
			writeJSON(writer, http.StatusInternalServerError, response{Success: false, Error: apiError("INTERNAL", "无法生成请求标识")})
			return
		}
		id := hex.EncodeToString(raw)
		writer.Header().Set("X-Request-ID", id)
		ctx := context.WithValue(request.Context(), requestIDContextKey{}, id)
		next.ServeHTTP(writer, request.WithContext(ctx))
	})
}

func (s *Server) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(writer http.ResponseWriter, request *http.Request) {
		cookie, err := request.Cookie(s.config.Auth.CookieName)
		var session store.Session
		if err == nil && cookie.Value != "" {
			session, err = s.auth.Authenticate(request.Context(), cookie.Value)
			if err != nil {
				s.clearSessionCookie(writer)
				writeRequestError(writer, publicError(err))
				return
			}
		} else {
			apiKey := strings.TrimSpace(request.Header.Get("X-API-Key"))
			if apiKey == "" {
				writeRequestError(writer, apiError("UNAUTHENTICATED", "请先登录或提供 API Key"))
				return
			}
			session, err = s.auth.AuthenticateAPIKey(request.Context(), apiKey)
			if err != nil {
				writeRequestError(writer, publicError(err))
				return
			}
		}
		ctx := context.WithValue(request.Context(), sessionContextKey{}, session)
		ctx = context.WithValue(ctx, auditRecorderContextKey{}, &auditRecorder{})
		request = request.WithContext(ctx)
		if strings.HasPrefix(request.URL.Path, "/api/v1/ws/") {
			// WebSocket upgrades need the raw writer; those endpoints record
			// their own audit entries anyway.
			next(writer, request)
			return
		}
		tracker := &statusWriter{ResponseWriter: writer, status: http.StatusOK}
		next(tracker, request)
		s.recordUnclassified(request, tracker.status)
	}
}

// recordUnclassified is the audit safety net: any mutating authenticated
// request that produced no explicit business entry is still written to the log,
// so a new endpoint can not silently bypass auditing.
func (s *Server) recordUnclassified(request *http.Request, status int) {
	if auditRecorded(request) || excludedFromUnclassifiedAudit(request.URL.Path) {
		return
	}
	switch request.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return
	}
	detail := map[string]any{
		"method": request.Method, "path": request.URL.Path, "status": status, "unclassified": true,
	}
	entry := s.buildAuditEntry(request, "api.mutation", "", "", detail, nil)
	if status >= http.StatusBadRequest {
		entry.Success = false
		entry.ErrorCode = "HTTP_" + strconv.Itoa(status)
	}
	entry.RiskLevel = "normal"
	s.writeAudit(entry)
}

// excludedFromUnclassifiedAudit lists streaming or chunked endpoints that carry
// their own audit records (file operations) or would otherwise emit one entry
// per chunk.
func excludedFromUnclassifiedAudit(path string) bool {
	for _, prefix := range []string{"/api/v1/ws/", "/api/v1/files/proxy/"} {
		if strings.HasPrefix(path, prefix) {
			return true
		}
	}
	return false
}

func (s *Server) requireSuperAdmin(next http.HandlerFunc) http.HandlerFunc {
	return s.requireAuth(func(writer http.ResponseWriter, request *http.Request) {
		if !currentSession(request).User.IsSuperAdmin() {
			writeRequestError(writer, apiError("FORBIDDEN", "仅超级管理员可以执行此操作"))
			return
		}
		next(writer, request)
	})
}

func (s *Server) requirePermission(permission string, next http.HandlerFunc) http.HandlerFunc {
	return s.requireAuth(func(writer http.ResponseWriter, request *http.Request) {
		if err := s.authorize(request, permission); err != nil {
			writeRequestError(writer, err)
			return
		}
		next(writer, request)
	})
}

func (s *Server) authorize(request *http.Request, permission string) error {
	allowed, err := s.store.Can(request.Context(), currentSession(request).User, permission)
	if err != nil {
		s.logger.Error("check permission", "permission", permission, "error", err)
		return err
	}
	if !allowed {
		return apiError("FORBIDDEN", "无权执行此操作")
	}
	return nil
}

func (s *Server) authorizeAny(request *http.Request, permissions ...string) error {
	for _, permission := range permissions {
		allowed, err := s.store.Can(request.Context(), currentSession(request).User, permission)
		if err != nil {
			return err
		}
		if allowed {
			return nil
		}
	}
	return apiError("FORBIDDEN", "无权执行此操作")
}

func currentSession(request *http.Request) store.Session {
	session, _ := request.Context().Value(sessionContextKey{}).(store.Session)
	return session
}

func actor(request *http.Request) string {
	session := currentSession(request)
	if session.User.ID == "" {
		return "anonymous"
	}
	return session.User.Username + " (" + session.User.ID + ")"
}

func requestID(request *http.Request) string {
	value, _ := request.Context().Value(requestIDContextKey{}).(string)
	return value
}

func (s *Server) checkOrigin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method == http.MethodGet || request.Method == http.MethodHead ||
			request.Method == http.MethodOptions {
			next.ServeHTTP(writer, request)
			return
		}
		origin := request.Header.Get("Origin")
		if origin == "" {
			next.ServeHTTP(writer, request)
			return
		}
		parsed, err := url.Parse(origin)
		if err != nil || !strings.EqualFold(parsed.Host, request.Host) {
			writeRequestError(writer, apiError("FORBIDDEN", "请求来源无效"))
			return
		}
		next.ServeHTTP(writer, request)
	})
}
