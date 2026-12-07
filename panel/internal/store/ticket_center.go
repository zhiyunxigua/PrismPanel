package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/go-sql-driver/mysql"
)

// ErrPlayerAlreadyBound 表示该玩家已经绑定到另一个面板用户。
var ErrPlayerAlreadyBound = errors.New("player is already bound to another panel user")

type PlayerBinding struct {
	UserID        string    `json:"user_id"`
	Username      string    `json:"username,omitempty"`
	DisplayName   string    `json:"display_name,omitempty"`
	PlayerUUID    string    `json:"player_uuid"`
	PlayerName    string    `json:"player_name,omitempty"`
	BoundByUserID string    `json:"bound_by_user_id,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

type TicketGrantInput struct {
	TicketType string `json:"ticket_type"`
	PlayerUUID string `json:"player_uuid"`
}

type TicketGrant struct {
	UserID      string    `json:"user_id"`
	Username    string    `json:"username,omitempty"`
	DisplayName string    `json:"display_name,omitempty"`
	TicketType  string    `json:"ticket_type"`
	PlayerUUID  string    `json:"player_uuid"`
	CreatedAt   time.Time `json:"created_at"`
}

const playerBindingColumns = `b.user_id, u.username, u.display_name, b.player_uuid,
	b.player_name, b.bound_by_user_id, b.created_at, b.updated_at`

func (s *Store) GetPlayerBindingByUser(ctx context.Context, userID string) (PlayerBinding, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+playerBindingColumns+`
FROM user_player_bindings b JOIN users u ON u.id = b.user_id
WHERE b.user_id = ? AND u.deleted_at IS NULL`, userID)
	return scanPlayerBinding(row)
}

func (s *Store) GetPlayerBindingByPlayer(ctx context.Context, playerUUID string) (PlayerBinding, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+playerBindingColumns+`
FROM user_player_bindings b JOIN users u ON u.id = b.user_id
WHERE b.player_uuid = ? AND u.deleted_at IS NULL`, playerUUID)
	return scanPlayerBinding(row)
}

func (s *Store) ListPlayerBindings(ctx context.Context) ([]PlayerBinding, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+playerBindingColumns+`
FROM user_player_bindings b JOIN users u ON u.id = b.user_id
WHERE u.deleted_at IS NULL
ORDER BY u.display_name, u.username`)
	if err != nil {
		return nil, fmt.Errorf("list player bindings: %w", err)
	}
	defer rows.Close()
	result := make([]PlayerBinding, 0)
	for rows.Next() {
		binding, err := scanPlayerBinding(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, binding)
	}
	return result, rows.Err()
}

func scanPlayerBinding(row interface{ Scan(...any) error }) (PlayerBinding, error) {
	var binding PlayerBinding
	err := row.Scan(&binding.UserID, &binding.Username, &binding.DisplayName, &binding.PlayerUUID,
		&binding.PlayerName, &binding.BoundByUserID, &binding.CreatedAt, &binding.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return PlayerBinding{}, ErrNotFound
	}
	if err != nil {
		return PlayerBinding{}, fmt.Errorf("scan player binding: %w", err)
	}
	return binding, nil
}

// BindUserPlayer 建立面板用户和玩家的 1:1 绑定。一个玩家只能绑定一个面板用户。
func (s *Store) BindUserPlayer(ctx context.Context, userID, playerUUID, playerName, actorID string) (PlayerBinding, error) {
	transaction, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return PlayerBinding{}, err
	}
	defer transaction.Rollback()

	var exists int
	if err := transaction.QueryRowContext(ctx,
		`SELECT 1 FROM users WHERE id = ? AND deleted_at IS NULL`, userID).Scan(&exists); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return PlayerBinding{}, ErrNotFound
		}
		return PlayerBinding{}, fmt.Errorf("load binding user: %w", err)
	}
	if _, err := transaction.ExecContext(ctx,
		`DELETE FROM user_player_bindings WHERE user_id = ?`, userID); err != nil {
		return PlayerBinding{}, fmt.Errorf("clear previous player binding: %w", err)
	}
	now := time.Now().UTC()
	if _, err := transaction.ExecContext(ctx, `INSERT INTO user_player_bindings
	(user_id, player_uuid, player_name, bound_by_user_id, created_at, updated_at)
	VALUES (?, ?, ?, ?, ?, ?)`, userID, playerUUID, playerName, actorID, now, now); err != nil {
		var mysqlError *mysql.MySQLError
		if errors.As(err, &mysqlError) && mysqlError.Number == 1062 {
			return PlayerBinding{}, ErrPlayerAlreadyBound
		}
		return PlayerBinding{}, fmt.Errorf("insert player binding: %w", err)
	}
	if err := transaction.Commit(); err != nil {
		return PlayerBinding{}, err
	}
	return s.GetPlayerBindingByUser(ctx, userID)
}

func (s *Store) UnbindUserPlayer(ctx context.Context, userID string) error {
	if _, err := s.db.ExecContext(ctx,
		`DELETE FROM user_player_bindings WHERE user_id = ?`, userID); err != nil {
		return fmt.Errorf("delete player binding: %w", err)
	}
	return nil
}

func (s *Store) UnbindPlayer(ctx context.Context, playerUUID string) error {
	if _, err := s.db.ExecContext(ctx,
		`DELETE FROM user_player_bindings WHERE player_uuid = ?`, playerUUID); err != nil {
		return fmt.Errorf("delete player binding: %w", err)
	}
	return nil
}

func (s *Store) ListActiveUsers(ctx context.Context) ([]User, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+userColumns+`
FROM users WHERE deleted_at IS NULL AND status = ? ORDER BY display_name, username`, UserActive)
	if err != nil {
		return nil, fmt.Errorf("list active users: %w", err)
	}
	defer rows.Close()
	result := make([]User, 0)
	for rows.Next() {
		user, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, user)
	}
	return result, rows.Err()
}

func (s *Store) ListTicketGrants(ctx context.Context, userID string) ([]TicketGrant, error) {
	query := `SELECT g.user_id, u.username, u.display_name, g.ticket_type, g.player_uuid, g.created_at
FROM ticket_grants g JOIN users u ON u.id = g.user_id
WHERE u.deleted_at IS NULL`
	args := make([]any, 0, 1)
	if userID != "" {
		query += ` AND g.user_id = ?`
		args = append(args, userID)
	}
	query += ` ORDER BY u.display_name, u.username, g.ticket_type, g.player_uuid`
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list ticket grants: %w", err)
	}
	defer rows.Close()
	result := make([]TicketGrant, 0)
	for rows.Next() {
		var grant TicketGrant
		if err := rows.Scan(&grant.UserID, &grant.Username, &grant.DisplayName,
			&grant.TicketType, &grant.PlayerUUID, &grant.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan ticket grant: %w", err)
		}
		result = append(result, grant)
	}
	return result, rows.Err()
}

func (s *Store) ReplaceTicketGrants(ctx context.Context, userID string, grants []TicketGrantInput, actorID string) ([]TicketGrant, error) {
	transaction, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer transaction.Rollback()
	var exists int
	if err := transaction.QueryRowContext(ctx,
		`SELECT 1 FROM users WHERE id = ? AND deleted_at IS NULL`, userID).Scan(&exists); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("load grant user: %w", err)
	}
	if _, err := transaction.ExecContext(ctx,
		`DELETE FROM ticket_grants WHERE user_id = ?`, userID); err != nil {
		return nil, fmt.Errorf("clear ticket grants: %w", err)
	}
	now := time.Now().UTC()
	seen := make(map[string]struct{}, len(grants))
	for _, grant := range grants {
		key := grant.TicketType + "\x00" + grant.PlayerUUID
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		if _, err := transaction.ExecContext(ctx, `INSERT INTO ticket_grants
	(user_id, ticket_type, player_uuid, created_by_user_id, created_at)
	VALUES (?, ?, ?, ?, ?)`, userID, grant.TicketType, grant.PlayerUUID, actorID, now); err != nil {
			return nil, fmt.Errorf("insert ticket grant: %w", err)
		}
	}
	if err := transaction.Commit(); err != nil {
		return nil, err
	}
	return s.ListTicketGrants(ctx, userID)
}
