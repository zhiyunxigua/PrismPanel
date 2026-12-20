package store

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"time"

	"PrismPanel/internal/config"
	_ "github.com/go-sql-driver/mysql"
)

type Store struct {
	db *database
}

func Open(ctx context.Context, cfg config.DatabaseConfig) (*Store, error) {
	raw, err := sql.Open("mysql", cfg.DSN())
	if err != nil {
		return nil, fmt.Errorf("open mysql: %w", err)
	}
	raw.SetMaxOpenConns(cfg.MaxOpenConns)
	raw.SetMaxIdleConns(cfg.MaxIdleConns)
	raw.SetConnMaxLifetime(30 * time.Minute)
	if err := raw.PingContext(ctx); err != nil {
		raw.Close()
		return nil, fmt.Errorf("connect mysql: %w", err)
	}
	store := &Store{db: &database{DB: raw, prefix: cfg.TablePrefix}}
	if err := store.initializeSchema(ctx); err != nil {
		raw.Close()
		return nil, err
	}
	return store, nil
}

var logicalTablePattern = regexp.MustCompile(
	`\b(schema_migrations|login_guards|login_ip_attempts|audit_alerts|api_keys|instance_admins|user_permission_overrides|group_permissions|user_preferences|user_groups|user_player_bindings|ticket_grants|sessions|users|nodes|audit_logs|file_operations|operator_state|operators|scheduled_task_targets|scheduled_tasks|task_run_targets|task_runs|plugin_artifacts_v2|plugin_artifacts|proxy_sync_owners|proxy_sync_rules|plugin_deploy_preferences|net_game_observations|net_game_collection_runs|net_games)\b`,
)

type database struct {
	*sql.DB
	prefix string
}

type transaction struct {
	*sql.Tx
	prefix string
}

func (d *database) statement(query string) string {
	return prefixStatement(query, d.prefix)
}

func (d *database) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return d.DB.ExecContext(ctx, d.statement(query), args...)
}

func (d *database) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return d.DB.QueryContext(ctx, d.statement(query), args...)
}

func (d *database) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	return d.DB.QueryRowContext(ctx, d.statement(query), args...)
}

func (d *database) BeginTx(ctx context.Context, options *sql.TxOptions) (*transaction, error) {
	tx, err := d.DB.BeginTx(ctx, options)
	if err != nil {
		return nil, err
	}
	return &transaction{Tx: tx, prefix: d.prefix}, nil
}

func (t *transaction) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return t.Tx.ExecContext(ctx, prefixStatement(query, t.prefix), args...)
}

func (t *transaction) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return t.Tx.QueryContext(ctx, prefixStatement(query, t.prefix), args...)
}

func (t *transaction) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	return t.Tx.QueryRowContext(ctx, prefixStatement(query, t.prefix), args...)
}

func prefixStatement(query, prefix string) string {
	return logicalTablePattern.ReplaceAllStringFunc(query, func(table string) string {
		return "`" + prefix + table + "`"
	})
}

func (s *Store) Close() error {
	return s.db.Close()
}

func (s *Store) initializeSchema(ctx context.Context) error {
	statements := []string{
		`CREATE TABLE IF NOT EXISTS user_groups (
			code VARCHAR(32) CHARACTER SET ascii NOT NULL PRIMARY KEY,
			name VARCHAR(100) NOT NULL,
			description VARCHAR(500) NOT NULL DEFAULT '',
			sort_order INT NOT NULL DEFAULT 100,
			built_in BOOLEAN NOT NULL DEFAULT FALSE,
			created_at DATETIME(6) NOT NULL,
			updated_at DATETIME(6) NOT NULL,
			UNIQUE KEY uq_user_groups_name (name)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,
		`INSERT IGNORE INTO user_groups
			(code, name, description, sort_order, built_in, created_at, updated_at) VALUES
			('super_admin', '超级管理员', '拥有全部系统权限，权限不可裁剪', 10, TRUE, CURRENT_TIMESTAMP(6), CURRENT_TIMESTAMP(6)),
			('admin', '管理员', '负责面板配置、节点和用户日常管理', 20, TRUE, CURRENT_TIMESTAMP(6), CURRENT_TIMESTAMP(6)),
			('operator', '运维人员', '负责实例、控制台、文件、部署和玩家操作', 30, TRUE, CURRENT_TIMESTAMP(6), CURRENT_TIMESTAMP(6)),
			('observer', '观察者', '只读查看运行状态和业务信息', 40, TRUE, CURRENT_TIMESTAMP(6), CURRENT_TIMESTAMP(6))`,
		`CREATE TABLE IF NOT EXISTS users (
			id CHAR(32) CHARACTER SET ascii NOT NULL PRIMARY KEY,
			username VARCHAR(64) NOT NULL,
			display_name VARCHAR(100) NOT NULL,
			password_hash VARCHAR(255) CHARACTER SET ascii NOT NULL,
			group_code VARCHAR(32) CHARACTER SET ascii NOT NULL,
			status VARCHAR(16) CHARACTER SET ascii NOT NULL,
			created_at DATETIME(6) NOT NULL,
			updated_at DATETIME(6) NOT NULL,
			last_login_at DATETIME(6) NULL,
			deleted_at DATETIME(6) NULL,
			UNIQUE KEY uq_users_username (username),
			KEY idx_users_status_group (status, group_code),
			CONSTRAINT fk_users_group FOREIGN KEY (group_code) REFERENCES user_groups(code)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,
		`CREATE TABLE IF NOT EXISTS sessions (
			token_hash BINARY(32) NOT NULL PRIMARY KEY,
			user_id CHAR(32) CHARACTER SET ascii NOT NULL,
			created_at DATETIME(6) NOT NULL,
			last_seen_at DATETIME(6) NOT NULL,
			expires_at DATETIME(6) NOT NULL,
			idle_expires_at DATETIME(6) NOT NULL,
			revoked_at DATETIME(6) NULL,
			source_ip VARCHAR(45) CHARACTER SET ascii NOT NULL,
			user_agent VARCHAR(255) NOT NULL,
			CONSTRAINT fk_sessions_user FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE,
			KEY idx_sessions_user_active (user_id, revoked_at),
			KEY idx_sessions_expiry (expires_at, idle_expires_at)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,
		`CREATE TABLE IF NOT EXISTS login_guards (
			username VARCHAR(64) NOT NULL PRIMARY KEY,
			user_id CHAR(32) CHARACTER SET ascii NULL,
			failed_attempts INT NOT NULL DEFAULT 0,
			stage TINYINT NOT NULL DEFAULT 0,
			last_failed_at DATETIME(6) NULL,
			cooldown_until DATETIME(6) NULL,
			frozen_until DATETIME(6) NULL,
			frozen_at DATETIME(6) NULL,
			frozen_reason VARCHAR(200) NOT NULL DEFAULT '',
			unfrozen_at DATETIME(6) NULL,
			unfrozen_by VARCHAR(64) NOT NULL DEFAULT '',
			updated_at DATETIME(6) NOT NULL,
			KEY idx_login_guards_stage (stage, updated_at),
			CONSTRAINT fk_login_guards_user FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,
		`CREATE TABLE IF NOT EXISTS login_ip_attempts (
			ip VARCHAR(45) CHARACTER SET ascii NOT NULL PRIMARY KEY,
			window_started_at DATETIME(6) NOT NULL,
			failures INT NOT NULL DEFAULT 0,
			blocked_until DATETIME(6) NULL,
			updated_at DATETIME(6) NOT NULL,
			KEY idx_login_ip_attempts_updated (updated_at)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,
		`CREATE TABLE IF NOT EXISTS api_keys (
			id CHAR(32) CHARACTER SET ascii NOT NULL PRIMARY KEY,
			user_id CHAR(32) CHARACTER SET ascii NOT NULL,
			token_hash BINARY(32) NOT NULL,
			prefix VARCHAR(24) CHARACTER SET ascii NOT NULL,
			created_at DATETIME(6) NOT NULL,
			last_used_at DATETIME(6) NULL,
			revoked_at DATETIME(6) NULL,
			UNIQUE KEY uq_api_keys_user (user_id),
			UNIQUE KEY uq_api_keys_token_hash (token_hash),
			KEY idx_api_keys_active (revoked_at),
			CONSTRAINT fk_api_keys_user FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,
		`CREATE TABLE IF NOT EXISTS group_permissions (
			group_code VARCHAR(32) CHARACTER SET ascii NOT NULL,
			permission_code VARCHAR(64) CHARACTER SET ascii NOT NULL,
			PRIMARY KEY (group_code, permission_code),
			CONSTRAINT fk_group_permissions_group FOREIGN KEY (group_code) REFERENCES user_groups(code) ON DELETE CASCADE
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,
		`INSERT IGNORE INTO group_permissions (group_code, permission_code) VALUES
			('admin','dashboard.view'),
			('admin','node.view'),('admin','node.create'),('admin','node.update'),('admin','node.delete'),('admin','node.terminal'),
			('admin','server.view'),('admin','server.create'),('admin','server.configure'),('admin','server.deploy'),('admin','server.delete'),
			('admin','instance.start'),('admin','instance.stop'),('admin','instance.restart'),('admin','instance.kill'),
			('admin','console.read'),('admin','console.command'),('admin','file.read'),('admin','file.write'),('admin','file.delete'),
			('admin','player.view'),('admin','player.kick'),('admin','player.message'),('admin','player.transfer'),('admin','player.whitelist.manage'),('admin','playerdata.ship'),
			('admin','mail.send'),
			('admin','plugin.view'),('admin','plugin.upload'),('admin','plugin.deploy'),('admin','plugin.remove'),
			('admin','firewall.view'),('admin','firewall.manage'),('admin','task.view'),('admin','task.cancel'),('admin','task.retry'),
			('admin','resourcepack.view'),('admin','resourcepack.manage'),
			('admin','schedule.view'),('admin','schedule.manage'),
			('admin','alert.view'),('admin','alert.acknowledge'),('admin','audit.view'),
			('admin','user.view'),('admin','user.create'),('admin','user.update'),('admin','user.delete'),('admin','user.password.reset'),('admin','user.sessions.revoke'),
			('operator','dashboard.view'),('operator','node.view'),('operator','server.view'),('operator','server.deploy'),
			('operator','instance.start'),('operator','instance.stop'),('operator','instance.restart'),('operator','instance.kill'),
			('operator','console.read'),('operator','console.command'),('operator','file.read'),('operator','file.write'),('operator','file.delete'),
			('operator','player.view'),('operator','player.kick'),('operator','player.message'),('operator','player.transfer'),('operator','player.whitelist.manage'),('operator','playerdata.ship'),
			('operator','plugin.view'),('operator','plugin.deploy'),('operator','task.view'),('operator','alert.view'),
			('operator','schedule.view'),('operator','schedule.manage'),
			('operator','resourcepack.view'),
			('observer','dashboard.view'),('observer','node.view'),('observer','server.view'),('observer','console.read'),('observer','file.read'),
			('observer','player.view'),('observer','plugin.view'),('observer','firewall.view'),('observer','task.view'),('observer','schedule.view'),('observer','alert.view'),
			('observer','resourcepack.view')`,
		`CREATE TABLE IF NOT EXISTS user_permission_overrides (
			user_id CHAR(32) CHARACTER SET ascii NOT NULL,
			permission_code VARCHAR(64) CHARACTER SET ascii NOT NULL,
			allowed BOOLEAN NOT NULL,
			created_at DATETIME(6) NOT NULL,
			updated_at DATETIME(6) NOT NULL,
			PRIMARY KEY (user_id, permission_code),
			CONSTRAINT fk_user_permission_overrides_user FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,
		`CREATE TABLE IF NOT EXISTS instance_admins (
			node_id CHAR(32) CHARACTER SET ascii NOT NULL,
			instance_id VARCHAR(64) CHARACTER SET ascii NOT NULL,
			user_id CHAR(32) CHARACTER SET ascii NOT NULL,
			assigned_at DATETIME(6) NOT NULL,
			PRIMARY KEY (node_id, instance_id, user_id),
			KEY idx_instance_admins_user (user_id, node_id),
			CONSTRAINT fk_instance_admins_user FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,
		`CREATE TABLE IF NOT EXISTS nodes (
			id CHAR(32) CHARACTER SET ascii NOT NULL PRIMARY KEY,
			daemon_id VARCHAR(64) CHARACTER SET ascii NOT NULL DEFAULT '',
			name VARCHAR(100) NOT NULL,
			base_url VARCHAR(512) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
			public_url VARCHAR(512) CHARACTER SET ascii NOT NULL DEFAULT '',
			token_ciphertext BLOB NOT NULL,
			enabled BOOLEAN NOT NULL DEFAULT TRUE,
			daemon_version VARCHAR(64) CHARACTER SET ascii NOT NULL DEFAULT '',
			protocol_version VARCHAR(32) CHARACTER SET ascii NOT NULL DEFAULT '',
			capabilities JSON NULL,
			last_connected_at DATETIME(6) NULL,
			last_error VARCHAR(500) NOT NULL DEFAULT '',
			created_at DATETIME(6) NOT NULL,
			updated_at DATETIME(6) NOT NULL,
			UNIQUE KEY uq_nodes_base_url (base_url)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,
		`CREATE TABLE IF NOT EXISTS audit_logs (
			id CHAR(32) CHARACTER SET ascii NOT NULL PRIMARY KEY,
			request_id CHAR(32) CHARACTER SET ascii NOT NULL,
			created_at DATETIME(6) NOT NULL,
			actor_user_id CHAR(32) CHARACTER SET ascii NULL,
			session_id CHAR(64) CHARACTER SET ascii NOT NULL DEFAULT '',
			actor_username VARCHAR(64) NOT NULL,
			actor_display_name VARCHAR(100) NOT NULL,
			auth_method VARCHAR(16) CHARACTER SET ascii NOT NULL DEFAULT '',
			credential_id CHAR(32) CHARACTER SET ascii NOT NULL DEFAULT '',
			client VARCHAR(16) CHARACTER SET ascii NOT NULL DEFAULT '',
			source_ip VARCHAR(45) CHARACTER SET ascii NOT NULL,
			user_agent VARCHAR(255) NOT NULL,
			action VARCHAR(96) CHARACTER SET ascii NOT NULL,
			resource_type VARCHAR(32) CHARACTER SET ascii NOT NULL,
			resource_id CHAR(32) CHARACTER SET ascii NOT NULL DEFAULT '',
			resource_name VARCHAR(100) NOT NULL DEFAULT '',
			risk_level VARCHAR(16) CHARACTER SET ascii NOT NULL,
			alert TINYINT(1) NOT NULL DEFAULT 0,
			alert_severity VARCHAR(16) CHARACTER SET ascii NOT NULL DEFAULT '',
			success BOOLEAN NOT NULL,
			error_code VARCHAR(64) CHARACTER SET ascii NOT NULL DEFAULT '',
			detail JSON NULL,
			KEY idx_audit_created (created_at),
			KEY idx_audit_actor (actor_user_id, created_at),
			KEY idx_audit_resource (resource_type, resource_id, created_at),
			KEY idx_audit_action (action, created_at),
			KEY idx_audit_alert (alert, created_at),
			KEY idx_audit_auth (auth_method, created_at)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,
		`CREATE TABLE IF NOT EXISTS audit_alerts (
			id CHAR(32) CHARACTER SET ascii NOT NULL PRIMARY KEY,
			audit_id CHAR(32) CHARACTER SET ascii NOT NULL,
			severity VARCHAR(16) CHARACTER SET ascii NOT NULL,
			action VARCHAR(96) CHARACTER SET ascii NOT NULL,
			actor_user_id CHAR(32) CHARACTER SET ascii NULL,
			actor_username VARCHAR(64) NOT NULL,
			actor_display_name VARCHAR(100) NOT NULL,
			auth_method VARCHAR(16) CHARACTER SET ascii NOT NULL DEFAULT '',
			client VARCHAR(16) CHARACTER SET ascii NOT NULL DEFAULT '',
			source_ip VARCHAR(45) CHARACTER SET ascii NOT NULL,
			resource_type VARCHAR(32) CHARACTER SET ascii NOT NULL DEFAULT '',
			resource_id CHAR(32) CHARACTER SET ascii NOT NULL DEFAULT '',
			resource_name VARCHAR(100) NOT NULL DEFAULT '',
			detail JSON NULL,
			occurrence_count INT NOT NULL DEFAULT 1,
			created_at DATETIME(6) NOT NULL,
			last_seen_at DATETIME(6) NOT NULL,
			acked_by_user_id CHAR(32) CHARACTER SET ascii NULL,
			acked_by_username VARCHAR(64) NOT NULL DEFAULT '',
			acked_at DATETIME(6) NULL,
			ack_note VARCHAR(500) NOT NULL DEFAULT '',
			KEY idx_audit_alerts_open (acked_at, created_at),
			KEY idx_audit_alerts_actor (actor_username, created_at)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,
		`CREATE TABLE IF NOT EXISTS operator_state (
			id TINYINT UNSIGNED NOT NULL PRIMARY KEY,
			panel_id CHAR(32) CHARACTER SET ascii NOT NULL,
			revision BIGINT UNSIGNED NOT NULL DEFAULT 0,
			initialized BOOLEAN NOT NULL DEFAULT FALSE,
			updated_at DATETIME(6) NOT NULL,
			UNIQUE KEY uq_operator_state_panel_id (panel_id),
			CONSTRAINT chk_operator_state_singleton CHECK (id = 1)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,
		`INSERT IGNORE INTO operator_state (id, panel_id, revision, initialized, updated_at)
			VALUES (1, LOWER(REPLACE(UUID(), '-', '')), 0, FALSE, CURRENT_TIMESTAMP(6))`,
		`CREATE TABLE IF NOT EXISTS operators (
			uuid CHAR(36) CHARACTER SET ascii NOT NULL PRIMARY KEY,
			name VARCHAR(64) NOT NULL DEFAULT '',
			created_by_user_id CHAR(32) CHARACTER SET ascii NOT NULL,
			created_by_username VARCHAR(64) NOT NULL,
			created_at DATETIME(6) NOT NULL,
			updated_at DATETIME(6) NOT NULL,
			KEY idx_operators_name (name)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,
		`CREATE TABLE IF NOT EXISTS file_operations (
			id CHAR(32) CHARACTER SET ascii NOT NULL PRIMARY KEY,
			request_id CHAR(32) CHARACTER SET ascii NOT NULL,
			created_at DATETIME(6) NOT NULL,
			expires_at DATETIME(6) NOT NULL,
			completed_at DATETIME(6) NULL,
			actor_user_id CHAR(32) CHARACTER SET ascii NULL,
			session_id CHAR(64) CHARACTER SET ascii NOT NULL DEFAULT '',
			actor_username VARCHAR(64) NOT NULL,
			actor_display_name VARCHAR(100) NOT NULL,
			auth_method VARCHAR(16) CHARACTER SET ascii NOT NULL DEFAULT '',
			credential_id CHAR(32) CHARACTER SET ascii NOT NULL DEFAULT '',
			source_ip VARCHAR(45) CHARACTER SET ascii NOT NULL,
			user_agent VARCHAR(255) NOT NULL,
			action VARCHAR(96) CHARACTER SET ascii NOT NULL,
			node_id CHAR(32) CHARACTER SET ascii NOT NULL,
			resource_type VARCHAR(16) CHARACTER SET ascii NOT NULL,
			resource_id VARCHAR(64) CHARACTER SET ascii NOT NULL,
			status VARCHAR(16) CHARACTER SET ascii NOT NULL,
			error_code VARCHAR(64) CHARACTER SET ascii NOT NULL DEFAULT '',
			detail JSON NULL,
			KEY idx_file_operations_status (status, expires_at),
			KEY idx_file_operations_actor (actor_user_id, created_at)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,
		`CREATE TABLE IF NOT EXISTS scheduled_tasks (
			id CHAR(32) CHARACTER SET ascii NOT NULL PRIMARY KEY,
			name VARCHAR(100) NOT NULL,
			enabled BOOLEAN NOT NULL,
			schedule_type VARCHAR(16) CHARACTER SET ascii NOT NULL,
			schedule_config JSON NOT NULL,
			timezone VARCHAR(64) CHARACTER SET ascii NOT NULL,
			action_type VARCHAR(16) CHARACTER SET ascii NOT NULL,
			action_payload TEXT NOT NULL,
			next_run_at DATETIME(6) NULL,
			last_run_at DATETIME(6) NULL,
			created_by_user_id CHAR(32) CHARACTER SET ascii NOT NULL,
			created_by_username VARCHAR(64) NOT NULL,
			created_by_display_name VARCHAR(100) NOT NULL,
			created_at DATETIME(6) NOT NULL,
			updated_at DATETIME(6) NOT NULL,
			UNIQUE KEY uq_scheduled_tasks_name (name),
			KEY idx_scheduled_tasks_due (enabled, next_run_at),
			KEY idx_scheduled_tasks_updated (updated_at)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,
		`CREATE TABLE IF NOT EXISTS scheduled_task_targets (
			task_id CHAR(32) CHARACTER SET ascii NOT NULL,
			node_id CHAR(32) CHARACTER SET ascii NOT NULL,
			node_name VARCHAR(100) NOT NULL,
			server_id VARCHAR(64) CHARACTER SET ascii NOT NULL,
			instance_id VARCHAR(64) CHARACTER SET ascii NOT NULL,
			instance_name VARCHAR(100) NOT NULL,
			PRIMARY KEY (task_id, node_id, instance_id),
			KEY idx_scheduled_task_targets_node (node_id, instance_id),
			CONSTRAINT fk_scheduled_task_targets_task FOREIGN KEY (task_id) REFERENCES scheduled_tasks(id) ON DELETE CASCADE
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,
		`CREATE TABLE IF NOT EXISTS task_runs (
			id CHAR(32) CHARACTER SET ascii NOT NULL PRIMARY KEY,
			scheduled_task_id CHAR(32) CHARACTER SET ascii NOT NULL,
			task_name VARCHAR(100) NOT NULL,
			trigger_type VARCHAR(16) CHARACTER SET ascii NOT NULL,
			status VARCHAR(32) CHARACTER SET ascii NOT NULL,
			action_type VARCHAR(16) CHARACTER SET ascii NOT NULL,
			action_payload TEXT NOT NULL,
			scheduled_for DATETIME(6) NULL,
			created_at DATETIME(6) NOT NULL,
			started_at DATETIME(6) NULL,
			finished_at DATETIME(6) NULL,
			total_targets INT UNSIGNED NOT NULL,
			success_targets INT UNSIGNED NOT NULL DEFAULT 0,
			failed_targets INT UNSIGNED NOT NULL DEFAULT 0,
			actor_user_id CHAR(32) CHARACTER SET ascii NOT NULL DEFAULT '',
			actor_username VARCHAR(64) NOT NULL DEFAULT '',
			actor_display_name VARCHAR(100) NOT NULL DEFAULT '',
			KEY idx_task_runs_created (created_at, id),
			KEY idx_task_runs_schedule (scheduled_task_id, created_at),
			KEY idx_task_runs_status (status, created_at)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,
		`CREATE TABLE IF NOT EXISTS task_run_targets (
			run_id CHAR(32) CHARACTER SET ascii NOT NULL,
			node_id CHAR(32) CHARACTER SET ascii NOT NULL,
			node_name VARCHAR(100) NOT NULL,
			instance_id VARCHAR(64) CHARACTER SET ascii NOT NULL,
			instance_name VARCHAR(100) NOT NULL,
			status VARCHAR(16) CHARACTER SET ascii NOT NULL,
			started_at DATETIME(6) NULL,
			finished_at DATETIME(6) NULL,
			error_code VARCHAR(64) CHARACTER SET ascii NOT NULL DEFAULT '',
			error_message VARCHAR(500) NOT NULL DEFAULT '',
			PRIMARY KEY (run_id, node_id, instance_id),
			KEY idx_task_run_targets_status (status, started_at),
			CONSTRAINT fk_task_run_targets_run FOREIGN KEY (run_id) REFERENCES task_runs(id) ON DELETE CASCADE
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,
		`CREATE TABLE IF NOT EXISTS plugin_artifacts_v2 (
			plugin_type VARCHAR(16) CHARACTER SET ascii NOT NULL,
			plugin_id VARCHAR(64) CHARACTER SET ascii NOT NULL,
			artifact_id BIGINT UNSIGNED NOT NULL,
			plugin_name VARCHAR(100) NOT NULL,
			version VARCHAR(100) NOT NULL,
			main_class VARCHAR(512) CHARACTER SET ascii NOT NULL DEFAULT '',
			jar_sha256 CHAR(64) CHARACTER SET ascii NOT NULL,
			config_sha256 CHAR(64) CHARACTER SET ascii NOT NULL DEFAULT '',
			current_artifact BOOLEAN NOT NULL DEFAULT FALSE,
			manifest JSON NOT NULL,
			uploaded_at DATETIME(6) NOT NULL,
			PRIMARY KEY (plugin_type, plugin_id, artifact_id),
			KEY idx_plugin_artifacts_type (plugin_type, current_artifact),
			KEY idx_plugin_artifacts_name (plugin_name),
			KEY idx_plugin_artifacts_version (version),
			KEY idx_plugin_artifacts_sha256 (jar_sha256),
			KEY idx_plugin_artifacts_current (current_artifact, plugin_name)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,
		`CREATE TABLE IF NOT EXISTS proxy_sync_owners (
			proxy_node_id CHAR(32) CHARACTER SET ascii NOT NULL,
			proxy_server_id VARCHAR(64) CHARACTER SET ascii NOT NULL,
			updated_at DATETIME(6) NOT NULL,
			PRIMARY KEY (proxy_node_id, proxy_server_id)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,
		`CREATE TABLE IF NOT EXISTS proxy_sync_rules (
			proxy_node_id CHAR(32) CHARACTER SET ascii NOT NULL,
			proxy_server_id VARCHAR(64) CHARACTER SET ascii NOT NULL,
			target_node_id CHAR(32) CHARACTER SET ascii NOT NULL,
			target_server_id VARCHAR(64) CHARACTER SET ascii NOT NULL DEFAULT '',
			enabled BOOLEAN NOT NULL,
			updated_at DATETIME(6) NOT NULL,
			PRIMARY KEY (proxy_node_id, proxy_server_id, target_node_id, target_server_id),
			KEY idx_proxy_sync_target (target_node_id, target_server_id)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,
		`CREATE TABLE IF NOT EXISTS plugin_deploy_preferences (
			plugin_type VARCHAR(16) CHARACTER SET ascii NOT NULL,
			plugin_id VARCHAR(64) CHARACTER SET ascii NOT NULL,
			target_node_id CHAR(32) CHARACTER SET ascii NOT NULL,
			target_server_id VARCHAR(64) CHARACTER SET ascii NOT NULL DEFAULT '',
			enabled BOOLEAN NOT NULL,
			updated_at DATETIME(6) NOT NULL,
			PRIMARY KEY (plugin_type, plugin_id, target_node_id, target_server_id),
			KEY idx_plugin_deploy_target (target_node_id, target_server_id)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,
		`CREATE TABLE IF NOT EXISTS user_preferences (
			user_id CHAR(32) CHARACTER SET ascii NOT NULL,
			namespace VARCHAR(32) CHARACTER SET ascii NOT NULL,
			schema_version SMALLINT UNSIGNED NOT NULL,
			settings JSON NOT NULL,
			created_at DATETIME(6) NOT NULL,
			updated_at DATETIME(6) NOT NULL,
			PRIMARY KEY (user_id, namespace),
			KEY idx_user_preferences_updated (updated_at),
			CONSTRAINT fk_user_preferences_user FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,
		`CREATE TABLE IF NOT EXISTS net_games (
			id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
			game_id VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
			name VARCHAR(255) NOT NULL DEFAULT '',
			summary TEXT NOT NULL,
			author VARCHAR(255) NOT NULL DEFAULT '',
			versions JSON NULL,
			ip VARCHAR(255) CHARACTER SET ascii NOT NULL DEFAULT '',
			port SMALLINT UNSIGNED NULL,
			address VARCHAR(512) NOT NULL DEFAULT '',
			publish_time BIGINT NULL,
			images JSON NULL,
			description MEDIUMTEXT NOT NULL,
			first_seen_at DATETIME(6) NOT NULL,
			last_seen_at DATETIME(6) NOT NULL,
			details_status VARCHAR(16) CHARACTER SET ascii NOT NULL DEFAULT 'pending',
			details_attempted_at DATETIME(6) NULL,
			details_updated_at DATETIME(6) NULL,
			details_error_code VARCHAR(64) CHARACTER SET ascii NOT NULL DEFAULT '',
			details_error_message VARCHAR(500) NOT NULL DEFAULT '',
			created_at DATETIME(6) NOT NULL,
			updated_at DATETIME(6) NOT NULL,
			UNIQUE KEY uq_net_games_game_id (game_id),
			KEY idx_net_games_last_seen (last_seen_at),
			KEY idx_net_games_details (details_status, details_updated_at)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,
		`CREATE TABLE IF NOT EXISTS net_game_collection_runs (
			id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
			trigger_type VARCHAR(24) CHARACTER SET ascii NOT NULL,
			status VARCHAR(16) CHARACTER SET ascii NOT NULL,
			started_at DATETIME(6) NOT NULL,
			finished_at DATETIME(6) NULL,
			pages_fetched INT UNSIGNED NOT NULL DEFAULT 0,
			total_games INT UNSIGNED NOT NULL DEFAULT 0,
			error_code VARCHAR(64) CHARACTER SET ascii NOT NULL DEFAULT '',
			error_message VARCHAR(500) NOT NULL DEFAULT '',
			remote_request_id VARCHAR(128) CHARACTER SET ascii NOT NULL DEFAULT '',
			KEY idx_net_game_runs_status_started (status, started_at),
			KEY idx_net_game_runs_started (started_at)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,
		`CREATE TABLE IF NOT EXISTS net_game_observations (
			run_id BIGINT UNSIGNED NOT NULL,
			game_key BIGINT UNSIGNED NOT NULL,
			online_count INT UNSIGNED NOT NULL,
			PRIMARY KEY (run_id, game_key),
			KEY idx_net_game_observations_history (game_key, run_id, online_count),
			CONSTRAINT fk_net_game_observations_run FOREIGN KEY (run_id) REFERENCES net_game_collection_runs(id) ON DELETE CASCADE,
			CONSTRAINT fk_net_game_observations_game FOREIGN KEY (game_key) REFERENCES net_games(id) ON DELETE RESTRICT
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,
		`CREATE TABLE IF NOT EXISTS user_player_bindings (
			user_id CHAR(32) CHARACTER SET ascii NOT NULL,
			player_uuid CHAR(36) CHARACTER SET ascii NOT NULL,
			player_name VARCHAR(100) NOT NULL DEFAULT '',
			bound_by_user_id CHAR(32) CHARACTER SET ascii NOT NULL DEFAULT '',
			created_at DATETIME(6) NOT NULL,
			updated_at DATETIME(6) NOT NULL,
			PRIMARY KEY (user_id),
			UNIQUE KEY uq_user_player_bindings_player (player_uuid),
			KEY idx_user_player_bindings_bound_by (bound_by_user_id),
			CONSTRAINT fk_user_player_bindings_user FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,
		`CREATE TABLE IF NOT EXISTS ticket_grants (
			user_id CHAR(32) CHARACTER SET ascii NOT NULL,
			ticket_type VARCHAR(32) CHARACTER SET ascii NOT NULL DEFAULT '*',
			player_uuid CHAR(36) CHARACTER SET ascii NOT NULL DEFAULT '',
			created_by_user_id CHAR(32) CHARACTER SET ascii NOT NULL DEFAULT '',
			created_at DATETIME(6) NOT NULL,
			PRIMARY KEY (user_id, ticket_type, player_uuid),
			CONSTRAINT fk_ticket_grants_user FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,
	}
	for _, statement := range statements {
		if _, err := s.db.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("initialize schema: %w", err)
		}
	}
	return s.applyMigrations(ctx)
}
