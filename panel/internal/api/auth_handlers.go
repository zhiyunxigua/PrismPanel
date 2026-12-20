package api

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"PrismPanel/internal/auth"
	"PrismPanel/internal/store"
)

func (s *Server) handleAuthStatus(writer http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodGet {
		methodNotAllowed(writer, "GET")
		return
	}
	initialized, err := s.store.HasUsers(request.Context())
	if err != nil {
		s.logger.Error("read initialization status", "error", err)
		writeRequestError(writer, err)
		return
	}
	writeSuccess(writer, map[string]bool{"initialized": initialized})
}

func (s *Server) handleLogin(writer http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodPost {
		methodNotAllowed(writer, "POST")
		return
	}
	var input struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	body, err := readBody(request)
	if err == nil {
		err = json.Unmarshal(body, &input)
	}
	if err != nil {
		writeRequestError(writer, apiError("INVALID_REQUEST", "用户名和密码格式无效"))
		return
	}
	user, token, initialized, err := s.auth.LoginOrInitialize(
		request.Context(), input.Username, input.Password, s.sourceIP(request), request.UserAgent(),
	)
	if err != nil {
		s.writeLoginFailureAudit(request, input.Username, err)
		writeRequestError(writer, publicError(err))
		return
	}
	s.setSessionCookie(writer, token)
	if initialized {
		s.writeAudit(store.AuditLog{
			RequestID: requestID(request), ActorUserID: user.ID, ActorUsername: user.Username,
			ActorDisplayName: user.DisplayName, AuthMethod: "password",
			Client:   clientKind(request, "password"),
			SourceIP: s.sourceIP(request), UserAgent: request.UserAgent(),
			Action: "system.initialize", ResourceType: "user", ResourceID: user.ID,
			ResourceName: user.Username, RiskLevel: "critical", Success: true,
		})
	}
	s.writeAudit(store.AuditLog{
		RequestID: requestID(request), ActorUserID: user.ID, ActorUsername: user.Username,
		ActorDisplayName: user.DisplayName, AuthMethod: "password",
		Client:   clientKind(request, "password"),
		SourceIP: s.sourceIP(request), UserAgent: request.UserAgent(),
		Action: "auth.login", ResourceType: "session", ResourceID: user.ID,
		ResourceName: user.Username, RiskLevel: "normal", Success: true,
	})
	writeSuccess(writer, map[string]any{"user": user, "initialized": initialized})
}

// writeLoginFailureAudit records failed, throttled and frozen login attempts.
// The distinction matters: a plain wrong password is noise, while entering a
// cooldown or freezing an account has to show up on the overview as an alert.
func (s *Server) writeLoginFailureAudit(request *http.Request, username string, err error) {
	entry := store.AuditLog{
		RequestID: requestID(request), ActorUsername: "anonymous", ActorDisplayName: "匿名用户",
		AuthMethod: "anonymous", Client: clientKind(request, "anonymous"),
		SourceIP: s.sourceIP(request), UserAgent: request.UserAgent(),
		ResourceType: "session", ResourceName: strings.ToLower(strings.TrimSpace(username)),
		Success: false,
	}
	var blocked *auth.LoginBlockedError
	if errors.As(err, &blocked) {
		entry.Detail = map[string]any{"stage": blocked.Stage, "source": blocked.Source}
		switch {
		case blocked.Source == "ip":
			entry.Action, entry.RiskLevel = "auth.login.throttled", "high"
		case blocked.JustTriggered && blocked.Stage >= store.LoginStageFrozen:
			entry.Action, entry.RiskLevel = "auth.login.frozen", "critical"
		case blocked.JustTriggered:
			entry.Action, entry.RiskLevel = "auth.login.cooldown", "high"
		default:
			entry.Action, entry.RiskLevel = "auth.login.blocked", "high"
		}
		if blocked.Permanent {
			entry.RiskLevel = "critical"
		}
	} else {
		entry.Action, entry.RiskLevel = "auth.login", "normal"
		entry.ErrorCode = errorCode(publicError(err))
	}
	s.writeAudit(entry)
}

func (s *Server) handleSession(writer http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodGet {
		methodNotAllowed(writer, "GET")
		return
	}
	session := currentSession(request)
	writeSuccess(writer, map[string]any{
		"user": session.User, "expires_at": session.ExpiresAt,
		"idle_expires_at": session.IdleExpiresAt,
	})
}

func (s *Server) handleClientIP(writer http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodGet {
		methodNotAllowed(writer, "GET")
		return
	}
	ip, ok := s.directAccessSourceIP(request)
	if !ok {
		writeRequestError(writer, apiError("CLIENT_IP_UNAVAILABLE", "无法安全确定客户端 IP，请检查面板可信代理配置"))
		return
	}
	writeSuccess(writer, map[string]string{"ip": ip})
}

func (s *Server) handleLogout(writer http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodPost {
		methodNotAllowed(writer, "POST")
		return
	}
	sessionID := ""
	if tokenHash := currentSession(request).TokenHash; len(tokenHash) > 0 {
		sessionID = hex.EncodeToString(tokenHash)
	}
	cookie, _ := request.Cookie(s.config.Auth.CookieName)
	if cookie != nil {
		if err := s.auth.Logout(request.Context(), cookie.Value); err != nil {
			s.logger.Error("revoke session", "error", err)
		}
	}
	if sessionID != "" {
		go s.revokeSessionDirectAccess(sessionID)
	}
	s.clearSessionCookie(writer)
	s.record(request, "auth.logout", currentSession(request).User.ID, nil, nil)
	writeSuccess(writer, map[string]any{})
}

func (s *Server) revokeSessionDirectAccess(sessionID string) {
	for _, nodeID := range s.connections.NodeIDs() {
		nodeID := nodeID
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := s.connections.Call(ctx, nodeID, "firewall.grants.revoke_session", map[string]string{
				"session_id": sessionID,
			}, nil); err != nil {
				s.logger.Debug("revoke direct-access grants after logout", "node_id", nodeID, "error", err)
			}
		}()
	}
}

func (s *Server) handlePassword(writer http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodPut {
		methodNotAllowed(writer, "PUT")
		return
	}
	var input struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	body, err := readBody(request)
	if err == nil {
		err = json.Unmarshal(body, &input)
	}
	if err == nil {
		err = s.auth.ChangePassword(
			request.Context(), currentSession(request), input.CurrentPassword, input.NewPassword,
		)
	}
	s.record(request, "auth.password.change", currentSession(request).User.ID, nil, publicError(err))
	if err != nil {
		writeRequestError(writer, publicError(err))
		return
	}
	writeSuccess(writer, map[string]any{})
}

func (s *Server) setSessionCookie(writer http.ResponseWriter, token string) {
	lifetime, _ := s.config.SessionLifetime()
	http.SetCookie(writer, &http.Cookie{
		Name: s.config.Auth.CookieName, Value: token, Path: "/",
		HttpOnly: true, Secure: s.config.Auth.CookieSecure, SameSite: s.config.Auth.CookieSameSiteMode(),
		MaxAge: int(lifetime.Seconds()),
	})
}

func (s *Server) clearSessionCookie(writer http.ResponseWriter) {
	http.SetCookie(writer, &http.Cookie{
		Name: s.config.Auth.CookieName, Value: "", Path: "/",
		HttpOnly: true, Secure: s.config.Auth.CookieSecure, SameSite: s.config.Auth.CookieSameSiteMode(),
		MaxAge: -1,
	})
}

func clientIP(request *http.Request) string {
	host, _, err := net.SplitHostPort(request.RemoteAddr)
	if err == nil {
		return host
	}
	return request.RemoteAddr
}

// sourceIP returns the effective client address used both for auditing and for
// login throttling. X-Forwarded-For is honoured only when the direct peer is a
// configured trusted proxy; otherwise the raw peer address wins. Both callers
// must agree on this value, otherwise a reverse proxy collapses every client
// into a single throttle bucket and all users get locked out together.
func (s *Server) sourceIP(request *http.Request) string {
	if address, ok := s.directAccessSourceIP(request); ok {
		return address
	}
	return clientIP(request)
}

func (s *Server) directAccessSourceIP(request *http.Request) (string, bool) {
	remote, ok := requestAddressIP(request.RemoteAddr)
	if !ok {
		return "", false
	}
	forwarded := strings.TrimSpace(request.Header.Get("X-Forwarded-For"))
	if forwarded == "" {
		return remote.String(), true
	}
	if !s.config.Security.IsTrustedProxy(remote) {
		return "", false
	}
	forwardedAddresses := strings.Split(forwarded, ",")
	for index := len(forwardedAddresses) - 1; index >= 0; index-- {
		candidate, valid := parseAddressIP(forwardedAddresses[index])
		if !valid {
			return "", false
		}
		if !s.config.Security.IsTrustedProxy(candidate) {
			return candidate.String(), true
		}
	}
	return "", false
}

func requestAddressIP(remoteAddress string) (netip.Addr, bool) {
	host, _, err := net.SplitHostPort(remoteAddress)
	if err != nil {
		return netip.Addr{}, false
	}
	return parseAddressIP(host)
}

func parseAddressIP(value string) (netip.Addr, bool) {
	address, err := netip.ParseAddr(strings.TrimSpace(value))
	if err != nil || !address.IsValid() {
		return netip.Addr{}, false
	}
	return address.Unmap(), true
}

func methodNotAllowed(writer http.ResponseWriter, allow string) {
	writer.Header().Set("Allow", allow)
	writeJSON(writer, http.StatusMethodNotAllowed, response{
		Success: false, Error: apiError("METHOD_NOT_ALLOWED", "请求方法不受支持"),
	})
}

func errorCode(err error) string {
	if err == nil {
		return ""
	}
	var panelError *APIError
	if errors.As(err, &panelError) {
		return panelError.Code
	}
	return "INTERNAL"
}

func (s *Server) writeAudit(entry store.AuditLog) {
	if err := s.store.CreateAudit(context.Background(), entry); err != nil {
		s.logger.Error("write audit log", "error", err)
	}
}
