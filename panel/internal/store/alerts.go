package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"
)

// AuditAlert is a critical event shown on the overview while pending.
// Alerts are stored separately from the
// append-only audit log so acknowledging never mutates history.
type AuditAlert struct {
	ID               string         `json:"id"`
	AuditID          string         `json:"audit_id"`
	Severity         string         `json:"severity"`
	Action           string         `json:"action"`
	ActorUserID      string         `json:"actor_user_id,omitempty"`
	ActorUsername    string         `json:"actor_username"`
	ActorDisplayName string         `json:"actor_display_name"`
	AuthMethod       string         `json:"auth_method,omitempty"`
	Client           string         `json:"client,omitempty"`
	SourceIP         string         `json:"source_ip"`
	ResourceType     string         `json:"resource_type"`
	ResourceID       string         `json:"resource_id"`
	ResourceName     string         `json:"resource_name"`
	Detail           map[string]any `json:"detail,omitempty"`
	OccurrenceCount  int            `json:"occurrence_count"`
	CreatedAt        time.Time      `json:"created_at"`
	LastSeenAt       time.Time      `json:"last_seen_at"`
	AckedByUserID    string         `json:"acked_by_user_id,omitempty"`
	AckedByUsername  string         `json:"acked_by_username,omitempty"`
	AckedAt          *time.Time     `json:"acked_at,omitempty"`
	AckNote          string         `json:"ack_note,omitempty"`
}

// alertAggregationWindow collapses repeated identical events (same actor,
// action and resource) into one row so a noisy actor can not flood the panel.
const alertAggregationWindow = 5 * time.Minute

// Older versions also queued warnings. Keep those rows out of aggregation,
// counts, lists and acknowledgements without rewriting their history.
const pendingAlertSQL = "severity = 'critical' AND acked_at IS NULL"

var criticalAlertActions = map[string]struct{}{
	"system.initialize":                {},
	"user.permission.update":           {},
	"user.delete":                      {},
	"user.password.reset":              {},
	"user.login.unfreeze":              {},
	"user_group.delete":                {},
	"api_key.create":                   {},
	"api_key.rotate":                   {},
	"api_key.revoke":                   {},
	"firewall.system.configure":        {},
	"operator.add":                     {},
	"operator.delete":                  {},
	"node.delete":                      {},
	"server.delete":                    {},
	"winapp.release.publish":           {},
	"auth.login.frozen":                {},
	"net_games.account.verify":         {},
	"net_games.account.delete":         {},
	"deployment.image_sync_back.start": {},
}

var highAlertActions = map[string]struct{}{
	"console.command":             {},
	"instance.kill":               {},
	"deployment.start":            {},
	"server.create":               {},
	"node.create":                 {},
	"node.update":                 {},
	"schedule.create":             {},
	"schedule.update":             {},
	"schedule.delete":             {},
	"schedule.run":                {},
	"mail.send":                   {},
	"player.transfer":             {},
	"player.binding.update":       {},
	"player.binding.delete":       {},
	"user.create":                 {},
	"user.update":                 {},
	"user_group.create":           {},
	"user_group.update":           {},
	"file.delete":                 {},
	"firewall.rule.create":        {},
	"firewall.rule.update":        {},
	"firewall.rule.delete":        {},
	"proxy.sync.configure":        {},
	"proxy.sync.target.configure": {},
}

var (
	sensitiveConsoleCommand = regexp.MustCompile(
		`(?i)^/(op|deop|ban|ban-ip|pardon|whitelist)\b`)
	sensitiveUserGroups = map[string]struct{}{
		GroupSuperAdmin: {}, GroupAdmin: {},
	}
)

// AuditAlertPolicy labels warnings and critical events in the user log.
// Only critical events need acknowledgement, independently of risk_level.
func AuditAlertPolicy(action string, detail map[string]any, riskLevel string) (bool, string) {
	if _, exists := criticalAlertActions[action]; exists {
		return true, "critical"
	}
	if _, exists := highAlertActions[action]; exists {
		switch action {
		case "user.create":
			if group, ok := detailString(detail, "group_code"); ok {
				if _, sensitive := sensitiveUserGroups[group]; sensitive {
					return true, "critical"
				}
			}
		case "console.command":
			if command, ok := detailString(detail, "command"); ok &&
				sensitiveConsoleCommand.MatchString(strings.TrimSpace(command)) {
				return true, "critical"
			}
		}
		return true, "high"
	}
	// Every plugin mutation is a warning: upload (repository or instance jar),
	// deploy/rollback, enable, disable, uninstall, rescan, auto install and
	// deployment preferences. They can all change what runs inside a server.
	if strings.HasPrefix(action, "plugin.") {
		return true, "high"
	}
	// Writing or deleting files inside a plugins directory is a plugin change
	// too, even when it goes through the generic file manager instead of the
	// plugin center.
	if pluginRelatedFileAction(action, detail) {
		return true, "high"
	}
	return false, ""
}

func pluginRelatedFileAction(action string, detail map[string]any) bool {
	switch action {
	case "file.write", "file.upload", "file.delete", "file.move", "file.copy",
		"file.import", "file.extract", "file.archive":
	default:
		return false
	}
	paths := append(detailStrings(detail, "path"), detailStrings(detail, "paths")...)
	for _, path := range paths {
		for _, segment := range strings.FieldsFunc(path, func(r rune) bool {
			return r == '/' || r == '\\'
		}) {
			if strings.EqualFold(segment, "plugins") {
				return true
			}
		}
	}
	return false
}

func detailStrings(detail map[string]any, key string) []string {
	if detail == nil {
		return nil
	}
	switch value := detail[key].(type) {
	case string:
		return []string{value}
	case []any:
		result := make([]string, 0, len(value))
		for _, item := range value {
			if text, ok := item.(string); ok {
				result = append(result, text)
			}
		}
		return result
	case []string:
		return value
	default:
		return nil
	}
}

func detailString(detail map[string]any, key string) (string, bool) {
	if detail == nil {
		return "", false
	}
	value, ok := detail[key].(string)
	return value, ok
}

func createAuditAlert(ctx context.Context, tx *transaction, entry AuditLog, auditID string, now time.Time) error {
	alertID, err := newID()
	if err != nil {
		return err
	}
	var actorID any
	if entry.ActorUserID != "" {
		actorID = entry.ActorUserID
	}
	detail, err := json.Marshal(entry.Detail)
	if err != nil {
		return err
	}
	var existing string
	err = tx.QueryRowContext(ctx, `SELECT id FROM audit_alerts
		WHERE `+pendingAlertSQL+` AND action = ? AND actor_username = ? AND resource_id = ?
		  AND created_at >= ?
		ORDER BY created_at DESC LIMIT 1 FOR UPDATE`,
		entry.Action, entry.ActorUsername, entry.ResourceID, now.Add(-alertAggregationWindow)).Scan(&existing)
	switch {
	case err == nil:
		_, err = tx.ExecContext(ctx, `UPDATE audit_alerts
			SET occurrence_count = occurrence_count + 1, last_seen_at = ?, audit_id = ?
			WHERE id = ?`, now, auditID, existing)
		return err
	case errors.Is(err, sql.ErrNoRows):
		_, err = tx.ExecContext(ctx, `INSERT INTO audit_alerts
			(id, audit_id, severity, action, actor_user_id, actor_username, actor_display_name,
			 auth_method, client, source_ip, resource_type, resource_id, resource_name, detail,
			 occurrence_count, created_at, last_seen_at, acked_by_user_id, acked_by_username,
			 acked_at, ack_note)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?, NULL, '', NULL, '')`,
			alertID, auditID, entry.AlertSeverity, entry.Action, actorID, entry.ActorUsername,
			entry.ActorDisplayName, entry.AuthMethod, entry.Client, entry.SourceIP,
			entry.ResourceType, entry.ResourceID, entry.ResourceName, detail, now, now)
		return err
	default:
		return err
	}
}

const auditAlertColumns = `id, audit_id, severity, action, actor_user_id, actor_username,
	actor_display_name, auth_method, client, source_ip, resource_type, resource_id,
	resource_name, detail, occurrence_count, created_at, last_seen_at, acked_by_user_id,
	acked_by_username, acked_at, ack_note`

func (s *Store) ListOpenAlerts(ctx context.Context, since time.Time, limit int) ([]AuditAlert, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx, "SELECT "+auditAlertColumns+` FROM audit_alerts
		WHERE `+pendingAlertSQL+` AND created_at >= ?
		ORDER BY created_at DESC LIMIT ?`, since, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	alerts := make([]AuditAlert, 0, limit)
	for rows.Next() {
		alert, err := scanAuditAlert(rows)
		if err != nil {
			return nil, err
		}
		alerts = append(alerts, alert)
	}
	return alerts, rows.Err()
}

func (s *Store) CountOpenAlerts(ctx context.Context, since time.Time) (int, error) {
	var count int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_alerts
		WHERE `+pendingAlertSQL+` AND created_at >= ?`, since).Scan(&count)
	return count, err
}

func (s *Store) AckAlert(
	ctx context.Context,
	alertID, userID, username, note string,
	now time.Time,
) (bool, error) {
	var actorID any
	if userID != "" {
		actorID = userID
	}
	result, err := s.db.ExecContext(ctx, `UPDATE audit_alerts
		SET acked_by_user_id = ?, acked_by_username = ?, acked_at = ?, ack_note = ?
		WHERE id = ? AND `+pendingAlertSQL, actorID, username, now, note, alertID)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	return affected > 0, nil
}

func scanAuditAlert(row rowScanner) (AuditAlert, error) {
	var alert AuditAlert
	var actorID, ackedByID sql.NullString
	var detail []byte
	var ackedAt sql.NullTime
	err := row.Scan(&alert.ID, &alert.AuditID, &alert.Severity, &alert.Action, &actorID,
		&alert.ActorUsername, &alert.ActorDisplayName, &alert.AuthMethod, &alert.Client,
		&alert.SourceIP, &alert.ResourceType, &alert.ResourceID, &alert.ResourceName,
		&detail, &alert.OccurrenceCount, &alert.CreatedAt, &alert.LastSeenAt,
		&ackedByID, &alert.AckedByUsername, &ackedAt, &alert.AckNote)
	if err != nil {
		return AuditAlert{}, err
	}
	if actorID.Valid {
		alert.ActorUserID = actorID.String
	}
	if ackedByID.Valid {
		alert.AckedByUserID = ackedByID.String
	}
	alert.AckedAt = timePointer(ackedAt)
	_ = json.Unmarshal(detail, &alert.Detail)
	return alert, nil
}
