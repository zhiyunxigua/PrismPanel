package store

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"
)

// Use a migrated test database with the default prism_ prefix and parseTime=true.
// All writes target connection-local copies of the two audit tables.
func TestCriticalAlertQueueMySQL(t *testing.T) {
	dsn := os.Getenv("PRISM_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("set PRISM_TEST_MYSQL_DSN to run MySQL integration tests")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	prefix, err := newID()
	if err != nil {
		t.Fatal(err)
	}
	s := &Store{db: &database{DB: db, prefix: "test_" + prefix + "_"}}
	for _, table := range []string{"audit_logs", "audit_alerts"} {
		if _, err := s.db.ExecContext(ctx, "CREATE TEMPORARY TABLE "+table+" LIKE prism_"+table); err != nil {
			t.Fatal(err)
		}
	}
	since := time.Now().UTC().Add(-time.Hour)
	write := func(command string) {
		t.Helper()
		if err := s.CreateAudit(ctx, AuditLog{Action: "console.command", ActorUsername: "tester",
			ResourceID: "server", Detail: map[string]any{"command": command}}); err != nil {
			t.Fatal(err)
		}
	}
	write("/say hello")
	var rows int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM audit_alerts").Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("warning created a pending row: rows=%d err=%v", rows, err)
	}
	// Simulate an old warning with the same aggregation key as the next critical event.
	_, err = s.db.ExecContext(ctx, `INSERT INTO audit_alerts
		(id, audit_id, severity, action, actor_username, actor_display_name, source_ip, resource_id, created_at, last_seen_at)
		SELECT 'legacy', id, alert_severity, action, actor_username, actor_display_name, source_ip, resource_id, created_at, created_at
		FROM audit_logs`)
	if err != nil {
		t.Fatal(err)
	}
	write("/op Alex")
	write("/op Alex")
	items, err := s.ListOpenAlerts(ctx, since, 5)
	if err != nil || len(items) != 1 || items[0].Severity != "critical" || items[0].OccurrenceCount != 2 {
		t.Fatalf("unexpected pending alerts: %+v err=%v", items, err)
	}
	if count, err := s.CountOpenAlerts(ctx, since); err != nil || count != 1 {
		t.Fatalf("count=%d err=%v", count, err)
	}
	for _, check := range []struct {
		id   string
		want bool
	}{{"legacy", false}, {items[0].ID, true}, {items[0].ID, false}} {
		changed, err := s.AckAlert(ctx, check.id, "", "tester", "", time.Now().UTC())
		if err != nil || changed != check.want {
			t.Fatalf("ack %s: changed=%t want=%t err=%v", check.id, changed, check.want, err)
		}
	}
	if count, err := s.CountOpenAlerts(ctx, since); err != nil || count != 0 {
		t.Fatalf("after acknowledgement: count=%d err=%v", count, err)
	}
	onlyAlerts := true
	logs, err := s.ListAudit(ctx, AuditFilter{Alert: &onlyAlerts, Page: 1, PageSize: 10})
	if err != nil {
		t.Fatal(err)
	}
	levels := map[string]int{}
	for _, item := range logs.Items {
		levels[item.AlertSeverity]++
	}
	if logs.Total != 3 || levels["high"] != 1 || levels["critical"] != 2 {
		t.Fatalf("unexpected audit labels: %v", levels)
	}
	old := since.Add(-730 * 24 * time.Hour)
	if _, err := s.db.ExecContext(ctx, "UPDATE audit_alerts SET created_at = ?, last_seen_at = ? WHERE id = 'legacy'", old, old); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PurgeAudit(ctx, since, since.Add(-720*24*time.Hour), 10); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM audit_alerts").Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("retained alerts=%d err=%v", rows, err)
	}
}
