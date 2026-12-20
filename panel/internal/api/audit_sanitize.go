package api

import (
	"regexp"
	"strings"
)

// Audit detail handling. Operation logs must stay useful for investigation
// without becoming a credential store: console commands may contain passwords
// (`/login hunter2`), mail and ticket payloads contain bodies, and the net game
// account flow carries e-mail addresses. Everything is redacted at write time so
// the raw secret never reaches the database.
const (
	maxAuditStringRunes = 2048
	maxAuditDepth       = 5
)

var sensitiveDetailKeys = map[string]struct{}{
	"password": {}, "passwd": {}, "newpassword": {}, "currentpassword": {},
	"secret": {}, "token": {}, "apikey": {}, "credential": {}, "authorization": {},
	"cookie": {}, "privatekey": {}, "masterkey": {},
}

var (
	// Slash commands that take a credential as their first argument. The
	// command name is kept so the audit still shows what was attempted.
	consoleCredentialCommand = regexp.MustCompile(
		`(?i)^(\s*/(?:login|register|reg|l|changepassword|changepass|passwd|auth)\s+)(\S+)(.*)$`)
	emailPattern = regexp.MustCompile(`^([^@\s]{1,2})[^@\s]*(@[^@\s]+)$`)
)

func sanitizeAuditDetail(detail map[string]any) map[string]any {
	if detail == nil {
		return nil
	}
	result := sanitizeAuditMap(detail, 0)
	if len(result) == 0 {
		return nil
	}
	return result
}

func sanitizeAuditMap(source map[string]any, depth int) map[string]any {
	result := make(map[string]any, len(source))
	for key, value := range source {
		normalizedKey := normalizeDetailKey(key)
		if _, sensitive := sensitiveDetailKeys[normalizedKey]; sensitive {
			result[key] = "[redacted]"
			continue
		}
		result[key] = sanitizeAuditValue(key, value, depth)
	}
	return result
}

func sanitizeAuditValue(key string, value any, depth int) any {
	switch typed := value.(type) {
	case string:
		return sanitizeAuditString(key, typed)
	case map[string]any:
		if depth >= maxAuditDepth {
			return "[truncated]"
		}
		return sanitizeAuditMap(typed, depth+1)
	case []any:
		if depth >= maxAuditDepth {
			return "[truncated]"
		}
		result := make([]any, 0, len(typed))
		for _, item := range typed {
			result = append(result, sanitizeAuditValue(key, item, depth+1))
		}
		return result
	case []string:
		result := make([]any, 0, len(typed))
		for _, item := range typed {
			result = append(result, sanitizeAuditString(key, item))
		}
		return result
	default:
		return value
	}
}

func sanitizeAuditString(key, value string) string {
	normalizedKey := normalizeDetailKey(key)
	switch normalizedKey {
	case "command", "cmd", "console", "consolecommand":
		value = redactConsoleCommand(value)
	case "email", "mail", "username_email", "accountemail":
		if matches := emailPattern.FindStringSubmatch(value); matches != nil {
			value = matches[1] + "***" + matches[2]
		}
	}
	return truncateAuditString(value)
}

func redactConsoleCommand(command string) string {
	if strings.Contains(command, "\n") {
		// Multi-line console payloads are rare and can hide a credential in a
		// later line; keep only the first line, redacted.
		command = strings.SplitN(command, "\n", 2)[0]
	}
	if matches := consoleCredentialCommand.FindStringSubmatch(command); matches != nil {
		return matches[1] + "***" + matches[3]
	}
	return command
}

func truncateAuditString(value string) string {
	runes := []rune(value)
	if len(runes) <= maxAuditStringRunes {
		return value
	}
	return string(runes[:maxAuditStringRunes]) + "…[truncated]"
}

func normalizeDetailKey(key string) string {
	key = strings.ToLower(key)
	key = strings.ReplaceAll(key, "_", "")
	key = strings.ReplaceAll(key, "-", "")
	return key
}
