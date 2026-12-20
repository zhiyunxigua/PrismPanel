package api

import (
	"errors"
	"math"
	"net/http"
	"strconv"

	"PrismPanel/internal/auth"
	"PrismPanel/internal/daemon"
	"PrismPanel/internal/store"
)

type APIError struct {
	Code              string `json:"code"`
	Message           string `json:"message"`
	VerifyURL         string `json:"verify_url,omitempty"`
	RetryAfterSeconds int    `json:"retry_after_seconds,omitempty"`
	Frozen            bool   `json:"frozen,omitempty"`
}

func (e *APIError) Error() string {
	return e.Code + ": " + e.Message
}

func apiError(code, message string) *APIError {
	return &APIError{Code: code, Message: message}
}

func writeRequestError(writer http.ResponseWriter, err error) {
	status := http.StatusBadRequest
	var panelError *APIError
	var daemonError *daemon.APIError
	switch {
	case errors.As(err, &panelError):
		switch panelError.Code {
		case "UNAUTHENTICATED":
			status = http.StatusUnauthorized
		case "FORBIDDEN":
			status = http.StatusForbidden
		case "NOT_FOUND":
			status = http.StatusNotFound
		case "CONFLICT", "LAST_SUPER_ADMIN", "PROTECTED", "RESOURCE_IN_USE":
			status = http.StatusConflict
		case "RATE_LIMITED", "LOGIN_COOLDOWN", "LOGIN_FROZEN", "LOGIN_THROTTLED":
			status = http.StatusTooManyRequests
		case "NEEDS_VERIFICATION":
			status = http.StatusPreconditionRequired
		case "INTERNAL":
			status = http.StatusInternalServerError
		case "FEATURE_DISABLED":
			status = http.StatusNotFound
		case "PLAYERDATA_UNAVAILABLE":
			status = http.StatusServiceUnavailable
		case "PLAYERDATA_ERROR":
			status = http.StatusBadGateway
		case "UPSTREAM_ERROR":
			status = http.StatusBadGateway
		}
		writePanelError(writer, status, panelError)
		return
	case errors.Is(err, daemon.ErrDisconnected):
		status = http.StatusServiceUnavailable
		panelError = apiError("DAEMON_UNAVAILABLE", "守护进程当前不可用")
	case errors.As(err, &daemonError):
		switch daemonError.Code {
		case "SERVER_NOT_FOUND", "INSTANCE_NOT_FOUND", "FILE_NOT_FOUND":
			status = http.StatusNotFound
		case "INSTANCE_BUSY", "PORT_CONFLICT", "SERVER_ID_CONFLICT", "DEPLOYMENT_ALREADY_RUNNING",
			"FILE_EXISTS", "FILE_CHANGED", "PLUGIN_EXISTS", "PLUGIN_NAME_CONFLICT", "PLUGIN_FILE_CONFLICT",
			"FIREWALL_REVISION_CONFLICT", "FIREWALL_RULE_CONFLICT", "FIREWALL_DRIFT", "FIREWALL_LOCKOUT_RISK":
			status = http.StatusConflict
		case "FIREWALL_RULE_NOT_FOUND":
			status = http.StatusNotFound
		case "PERMISSION_DENIED", "PATH_ESCAPE":
			status = http.StatusForbidden
		case "FIREWALL_UNSUPPORTED":
			status = http.StatusUnprocessableEntity
		case "FIREWALL_APPLY_FAILED", "FIREWALL_INSPECT_FAILED":
			status = http.StatusBadGateway
		case "FILE_TOO_LARGE":
			status = http.StatusRequestEntityTooLarge
		case "TOO_MANY_REQUESTS":
			status = http.StatusTooManyRequests
		case "INTERNAL", "CONFIG_WRITE_FAILED":
			status = http.StatusInternalServerError
		}
		writeJSON(writer, status, response{Success: false, Error: daemonError})
		return
	default:
		status = http.StatusInternalServerError
		panelError = apiError("INTERNAL", "面板内部错误")
	}
	writePanelError(writer, status, panelError)
}

func writePanelError(writer http.ResponseWriter, status int, panelError *APIError) {
	if panelError.RetryAfterSeconds > 0 {
		writer.Header().Set("Retry-After", strconv.Itoa(panelError.RetryAfterSeconds))
	}
	writeJSON(writer, status, response{Success: false, Error: panelError})
}

func publicError(err error) error {
	var blocked *auth.LoginBlockedError
	if errors.As(err, &blocked) {
		return loginBlockedAPIError(blocked)
	}
	switch {
	case errors.Is(err, auth.ErrInvalidCredentials):
		return apiError("INVALID_CREDENTIALS", "用户名或密码错误")
	case errors.Is(err, auth.ErrLoginLimited):
		return apiError("RATE_LIMITED", "登录尝试过于频繁，请稍后再试")
	case errors.Is(err, auth.ErrUnauthenticated):
		return apiError("UNAUTHENTICATED", "登录状态已失效")
	case errors.Is(err, auth.ErrForbidden):
		return apiError("FORBIDDEN", "无权执行此操作")
	case errors.Is(err, auth.ErrInvalidInput):
		return apiError("INVALID_REQUEST", err.Error())
	case errors.Is(err, store.ErrNotFound):
		return apiError("NOT_FOUND", "目标不存在")
	case errors.Is(err, store.ErrConflict):
		return apiError("CONFLICT", "目标已存在或与现有配置冲突")
	case errors.Is(err, store.ErrLastSuperAdmin):
		return apiError("LAST_SUPER_ADMIN", "系统必须保留至少一个可登录的超级管理员")
	case errors.Is(err, store.ErrProtected):
		return apiError("PROTECTED", "该内置资源不允许执行此操作")
	case errors.Is(err, store.ErrInUse):
		return apiError("RESOURCE_IN_USE", "该用户组仍有用户，不能删除")
	default:
		return err
	}
}

func loginBlockedAPIError(blocked *auth.LoginBlockedError) *APIError {
	code := "LOGIN_COOLDOWN"
	message := "登录尝试过于频繁，请稍后再试"
	if blocked.Source == "ip" {
		code = "LOGIN_THROTTLED"
	}
	if blocked.Frozen || blocked.Permanent {
		code = "LOGIN_FROZEN"
		message = "账号已冻结，请联系超级管理员解冻"
		if !blocked.Permanent {
			message = "账号已临时冻结，请稍后再试"
		}
	} else if blocked.Source == "account" {
		message = "密码错误次数过多，请稍后再试"
	}
	retryAfter := 0
	if blocked.RetryAfter > 0 {
		retryAfter = int(math.Ceil(blocked.RetryAfter.Seconds()))
	}
	return &APIError{
		Code: code, Message: message, RetryAfterSeconds: retryAfter,
		Frozen: blocked.Frozen || blocked.Permanent,
	}
}
