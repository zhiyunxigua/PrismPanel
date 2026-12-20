package api

import (
	"strings"
	"testing"
	"time"

	"PrismPanel/internal/auth"
)

func TestSanitizeAuditDetailRedactsSecrets(t *testing.T) {
	detail := sanitizeAuditDetail(map[string]any{
		"username": "alice",
		"password": "hunter2",
		"nested": map[string]any{
			"api_key": "ppk_secret",
			"note":    "keep me",
		},
	})
	if detail["password"] != "[redacted]" {
		t.Fatalf("password was not redacted: %#v", detail["password"])
	}
	nested, ok := detail["nested"].(map[string]any)
	if !ok {
		t.Fatalf("nested map was lost: %#v", detail["nested"])
	}
	if nested["api_key"] != "[redacted]" {
		t.Fatalf("nested api key was not redacted: %#v", nested["api_key"])
	}
	if nested["note"] != "keep me" {
		t.Fatalf("non sensitive value changed: %#v", nested["note"])
	}
	if detail["username"] != "alice" {
		t.Fatalf("username changed: %#v", detail["username"])
	}
}

func TestSanitizeAuditDetailRedactsConsoleCredentials(t *testing.T) {
	detail := sanitizeAuditDetail(map[string]any{
		"command": "/login hunter2",
	})
	if detail["command"] != "/login ***" {
		t.Fatalf("unexpected redacted command: %q", detail["command"])
	}

	detail = sanitizeAuditDetail(map[string]any{"command": "/say hello"})
	if detail["command"] != "/say hello" {
		t.Fatalf("ordinary command must be preserved: %q", detail["command"])
	}
}

func TestSanitizeAuditDetailMasksEmail(t *testing.T) {
	detail := sanitizeAuditDetail(map[string]any{"email": "alice@example.com"})
	if detail["email"] != "al***@example.com" {
		t.Fatalf("unexpected masked email: %q", detail["email"])
	}
}

func TestSanitizeAuditDetailTruncatesLongValues(t *testing.T) {
	long := strings.Repeat("a", maxAuditStringRunes+50)
	detail := sanitizeAuditDetail(map[string]any{"content": long})
	value, ok := detail["content"].(string)
	if !ok {
		t.Fatalf("content is not a string: %#v", detail["content"])
	}
	if !strings.HasSuffix(value, "…[truncated]") {
		t.Fatalf("long value was not truncated")
	}
}

func TestSanitizeAuditDetailEmpty(t *testing.T) {
	if detail := sanitizeAuditDetail(nil); detail != nil {
		t.Fatalf("nil detail must stay nil")
	}
	if detail := sanitizeAuditDetail(map[string]any{}); detail != nil {
		t.Fatalf("empty detail must stay nil")
	}
}

func TestLoginBlockedAPIErrorRetryHint(t *testing.T) {
	frozen := loginBlockedAPIError(&auth.LoginBlockedError{Frozen: true, RetryAfter: 5 * time.Minute})
	if frozen.Code != "LOGIN_FROZEN" || frozen.RetryAfterSeconds != 300 || !frozen.Frozen {
		t.Fatalf("unexpected frozen error: %#v", frozen)
	}

	cooldown := loginBlockedAPIError(&auth.LoginBlockedError{RetryAfter: 59 * time.Second})
	if cooldown.Code != "LOGIN_COOLDOWN" || cooldown.RetryAfterSeconds != 59 || cooldown.Frozen {
		t.Fatalf("unexpected cooldown error: %#v", cooldown)
	}

	throttled := loginBlockedAPIError(&auth.LoginBlockedError{Source: "ip", RetryAfter: 90 * time.Second})
	if throttled.Code != "LOGIN_THROTTLED" || throttled.RetryAfterSeconds != 90 {
		t.Fatalf("unexpected throttle error: %#v", throttled)
	}

	permanent := loginBlockedAPIError(&auth.LoginBlockedError{Frozen: true, Permanent: true})
	if permanent.Code != "LOGIN_FROZEN" || permanent.RetryAfterSeconds != 0 || !permanent.Frozen {
		t.Fatalf("unexpected permanent error: %#v", permanent)
	}
}
