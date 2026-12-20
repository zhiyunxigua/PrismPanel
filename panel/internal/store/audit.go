package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

func (s *Store) CreateAudit(ctx context.Context, entry AuditLog) error {
	if !entry.Alert {
		entry.Alert, entry.AlertSeverity = AuditAlertPolicy(entry.Action, entry.Detail, entry.RiskLevel)
	}
	id, err := newID()
	if err != nil {
		return err
	}
	detail, err := json.Marshal(entry.Detail)
	if err != nil {
		return fmt.Errorf("encode audit detail: %w", err)
	}
	var actorID any
	if entry.ActorUserID != "" {
		actorID = entry.ActorUserID
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UTC()
	_, err = tx.ExecContext(ctx, `INSERT INTO audit_logs
		(id, request_id, created_at, actor_user_id, session_id, actor_username, actor_display_name,
		 auth_method, credential_id, client, source_ip, user_agent, action, resource_type, resource_id,
		 resource_name, risk_level, alert, alert_severity, success, error_code, detail)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, entry.RequestID, now, actorID, entry.SessionID, entry.ActorUsername,
		entry.ActorDisplayName, entry.AuthMethod, entry.CredentialID, entry.Client,
		entry.SourceIP, entry.UserAgent, entry.Action, entry.ResourceType, entry.ResourceID,
		entry.ResourceName, entry.RiskLevel, entry.Alert, entry.AlertSeverity, entry.Success,
		entry.ErrorCode, detail)
	if err != nil {
		return err
	}
	if entry.Alert && entry.AlertSeverity == "critical" {
		if err := createAuditAlert(ctx, tx, entry, id, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) ListAudit(ctx context.Context, filter AuditFilter) (AuditList, error) {
	conditions := []string{"1 = 1"}
	args := make([]any, 0, 12)
	if filter.Search != "" {
		conditions = append(conditions,
			"(actor_username LIKE ? OR actor_display_name LIKE ? OR resource_name LIKE ? OR resource_id LIKE ?)")
		value := "%" + filter.Search + "%"
		args = append(args, value, value, value, value)
	}
	if filter.Action != "" {
		conditions = append(conditions, "action = ?")
		args = append(args, filter.Action)
	}
	if filter.Actor != "" {
		conditions = append(conditions, "(actor_username LIKE ? OR actor_display_name LIKE ?)")
		value := "%" + filter.Actor + "%"
		args = append(args, value, value)
	}
	if filter.RiskLevel != "" {
		conditions = append(conditions, "risk_level = ?")
		args = append(args, filter.RiskLevel)
	}
	if filter.AuthMethod != "" {
		conditions = append(conditions, "auth_method = ?")
		args = append(args, filter.AuthMethod)
	}
	if filter.Client != "" {
		conditions = append(conditions, "client = ?")
		args = append(args, filter.Client)
	}
	if filter.Success != nil {
		conditions = append(conditions, "success = ?")
		args = append(args, *filter.Success)
	}
	if filter.Alert != nil {
		conditions = append(conditions, "alert = ?")
		args = append(args, *filter.Alert)
	}
	if filter.From != nil {
		conditions = append(conditions, "created_at >= ?")
		args = append(args, filter.From.UTC())
	}
	if filter.To != nil {
		conditions = append(conditions, "created_at < ?")
		args = append(args, filter.To.UTC())
	}
	where := strings.Join(conditions, " AND ")
	var total int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM audit_logs WHERE "+where, args...).Scan(&total); err != nil {
		return AuditList{}, err
	}
	queryArgs := append(append([]any{}, args...), filter.PageSize, (filter.Page-1)*filter.PageSize)
	rows, err := s.db.QueryContext(ctx, `SELECT id, request_id, created_at, actor_user_id, session_id,
		actor_username, actor_display_name, auth_method, credential_id, client, source_ip, user_agent,
		action, resource_type, resource_id, resource_name, risk_level, alert, alert_severity,
		success, error_code, detail
		FROM audit_logs WHERE `+where+" ORDER BY created_at DESC, id DESC LIMIT ? OFFSET ?", queryArgs...)
	if err != nil {
		return AuditList{}, err
	}
	defer rows.Close()
	items := make([]AuditLog, 0)
	for rows.Next() {
		var item AuditLog
		var actorID sql.NullString
		var detail []byte
		if err := rows.Scan(&item.ID, &item.RequestID, &item.CreatedAt, &actorID, &item.SessionID,
			&item.ActorUsername, &item.ActorDisplayName, &item.AuthMethod, &item.CredentialID,
			&item.Client, &item.SourceIP, &item.UserAgent, &item.Action, &item.ResourceType,
			&item.ResourceID, &item.ResourceName, &item.RiskLevel, &item.Alert, &item.AlertSeverity,
			&item.Success, &item.ErrorCode, &detail); err != nil {
			return AuditList{}, err
		}
		if actorID.Valid {
			item.ActorUserID = actorID.String
		}
		_ = json.Unmarshal(detail, &item.Detail)
		items = append(items, item)
	}
	return AuditList{Items: items, Total: total, Page: filter.Page, PageSize: filter.PageSize}, rows.Err()
}

// AuditActions returns the distinct action codes that appear in the log so the
// UI can offer a real filter instead of a free text guess.
func (s *Store) AuditActions(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx,
		"SELECT DISTINCT action FROM audit_logs ORDER BY action")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	actions := make([]string, 0, 64)
	for rows.Next() {
		var action string
		if err := rows.Scan(&action); err != nil {
			return nil, err
		}
		actions = append(actions, action)
	}
	return actions, rows.Err()
}

// PurgeAudit deletes a batch of audit rows older than each cutoff. High risk
// rows are kept for the long retention window, everything else for the short
// one, so the table stays bounded without losing the interesting history.
func (s *Store) PurgeAudit(
	ctx context.Context,
	normalBefore time.Time,
	highRiskBefore time.Time,
	batch int,
) (int64, error) {
	if batch <= 0 {
		batch = 2000
	}
	// The separate alert queue contains a copy of the event details.
	// Apply the same long retention window even after acknowledgement.
	if _, err := s.db.ExecContext(ctx, `DELETE FROM audit_alerts
		WHERE created_at < ? AND last_seen_at < ? LIMIT ?`, highRiskBefore, highRiskBefore, batch); err != nil {
		return 0, err
	}
	result, err := s.db.ExecContext(ctx, `DELETE FROM audit_logs
		WHERE created_at < ?
		  AND (risk_level IN ('normal') OR (risk_level IN ('high', 'critical') AND created_at < ?))
		LIMIT ?`, normalBefore, highRiskBefore, batch)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}
