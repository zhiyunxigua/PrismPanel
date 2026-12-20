package store

import (
	"context"
	"fmt"
	"time"
)

// migration is a single, ordered, idempotent schema change. Migrations only
// exist for alterations of tables that may already be present in an existing
// deployment; brand new tables are created by initializeSchema on every start.
//
// Every migration must be safe to run twice: helpers such as addColumn and
// addIndex check information_schema before touching the table, so a migration
// that has already been applied manually (or by a partially failed run) will
// simply succeed again.
type migration struct {
	Version int
	Name    string
	Apply   func(ctx context.Context, db *database) error
}

var schemaMigrations = []migration{
	{
		Version: 1,
		Name:    "audit_logs authentication source and alert columns",
		Apply: func(ctx context.Context, db *database) error {
			columns := []struct {
				name       string
				definition string
			}{
				{"auth_method", "VARCHAR(16) CHARACTER SET ascii NOT NULL DEFAULT '' AFTER actor_display_name"},
				{"credential_id", "CHAR(32) CHARACTER SET ascii NOT NULL DEFAULT '' AFTER auth_method"},
				{"client", "VARCHAR(16) CHARACTER SET ascii NOT NULL DEFAULT '' AFTER credential_id"},
				{"alert", "TINYINT(1) NOT NULL DEFAULT 0 AFTER risk_level"},
				{"alert_severity", "VARCHAR(16) CHARACTER SET ascii NOT NULL DEFAULT '' AFTER alert"},
			}
			for _, column := range columns {
				if err := db.addColumn(ctx, "audit_logs", column.name, column.definition); err != nil {
					return err
				}
			}
			indexes := []struct {
				name       string
				definition string
			}{
				{"idx_audit_alert", "(alert, created_at)"},
				{"idx_audit_auth", "(auth_method, created_at)"},
			}
			for _, index := range indexes {
				if err := db.addIndex(ctx, "audit_logs", index.name, index.definition); err != nil {
					return err
				}
			}
			return nil
		},
	},
	{
		Version: 2,
		Name:    "file_operations authentication source",
		Apply: func(ctx context.Context, db *database) error {
			columns := []struct {
				name       string
				definition string
			}{
				{"auth_method", "VARCHAR(16) CHARACTER SET ascii NOT NULL DEFAULT '' AFTER actor_display_name"},
				{"credential_id", "CHAR(32) CHARACTER SET ascii NOT NULL DEFAULT '' AFTER auth_method"},
			}
			for _, column := range columns {
				if err := db.addColumn(ctx, "file_operations", column.name, column.definition); err != nil {
					return err
				}
			}
			return nil
		},
	},
}

func (s *Store) applyMigrations(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version INT NOT NULL PRIMARY KEY,
		name VARCHAR(120) NOT NULL,
		applied_at DATETIME(6) NOT NULL
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`); err != nil {
		return fmt.Errorf("initialize migrations table: %w", err)
	}
	applied := make(map[int]struct{})
	rows, err := s.db.QueryContext(ctx, "SELECT version FROM schema_migrations")
	if err != nil {
		return fmt.Errorf("read applied migrations: %w", err)
	}
	for rows.Next() {
		var version int
		if err := rows.Scan(&version); err != nil {
			rows.Close()
			return err
		}
		applied[version] = struct{}{}
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, item := range schemaMigrations {
		if _, exists := applied[item.Version]; exists {
			continue
		}
		if err := item.Apply(ctx, s.db); err != nil {
			return fmt.Errorf("apply migration %d (%s): %w", item.Version, item.Name, err)
		}
		if _, err := s.db.ExecContext(ctx,
			"INSERT INTO schema_migrations (version, name, applied_at) VALUES (?, ?, ?)",
			item.Version, item.Name, time.Now().UTC()); err != nil {
			return fmt.Errorf("record migration %d: %w", item.Version, err)
		}
	}
	return nil
}

func (d *database) columnExists(ctx context.Context, table, column string) (bool, error) {
	var count int
	err := d.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM information_schema.columns
		WHERE table_schema = DATABASE() AND table_name = ? AND column_name = ?`,
		d.prefix+table, column).Scan(&count)
	return count > 0, err
}

func (d *database) indexExists(ctx context.Context, table, index string) (bool, error) {
	var count int
	err := d.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM information_schema.statistics
		WHERE table_schema = DATABASE() AND table_name = ? AND index_name = ?`,
		d.prefix+table, index).Scan(&count)
	return count > 0, err
}

func (d *database) addColumn(ctx context.Context, table, column, definition string) error {
	exists, err := d.columnExists(ctx, table, column)
	if err != nil {
		return fmt.Errorf("inspect column %s.%s: %w", table, column, err)
	}
	if exists {
		return nil
	}
	statement := "ALTER TABLE `" + d.prefix + table + "` ADD COLUMN `" + column + "` " + definition
	if _, err := d.DB.ExecContext(ctx, statement); err != nil {
		return fmt.Errorf("add column %s.%s: %w", table, column, err)
	}
	return nil
}

func (d *database) addIndex(ctx context.Context, table, index, definition string) error {
	exists, err := d.indexExists(ctx, table, index)
	if err != nil {
		return fmt.Errorf("inspect index %s.%s: %w", table, index, err)
	}
	if exists {
		return nil
	}
	statement := "ALTER TABLE `" + d.prefix + table + "` ADD KEY `" + index + "` " + definition
	if _, err := d.DB.ExecContext(ctx, statement); err != nil {
		return fmt.Errorf("add index %s.%s: %w", table, index, err)
	}
	return nil
}
