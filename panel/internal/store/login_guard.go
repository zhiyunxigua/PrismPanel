package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// Login guard stages. The ladder only escalates: normal -> cooldown ->
// temporary freeze -> locked. Only a successful login or a super administrator
// unfreeze resets it; a locked account never unlocks on its own.
const (
	LoginStageNormal   = 0
	LoginStageCooldown = 1
	LoginStageFrozen   = 2
	LoginStageLocked   = 3
)

// LoginGuard tracks failed password attempts for one account name. Rows are
// keyed by the normalized username (not by user id) so that attempts against
// names that do not exist follow the exact same ladder; otherwise the response
// would reveal whether an account exists.
type LoginGuard struct {
	Username       string     `json:"username"`
	UserID         string     `json:"user_id,omitempty"`
	FailedAttempts int        `json:"failed_attempts"`
	Stage          int        `json:"stage"`
	LastFailedAt   *time.Time `json:"last_failed_at,omitempty"`
	CooldownUntil  *time.Time `json:"cooldown_until,omitempty"`
	FrozenUntil    *time.Time `json:"frozen_until,omitempty"`
	FrozenAt       *time.Time `json:"frozen_at,omitempty"`
	FrozenReason   string     `json:"frozen_reason,omitempty"`
	UnfrozenAt     *time.Time `json:"unfrozen_at,omitempty"`
	UnfrozenBy     string     `json:"unfrozen_by,omitempty"`
}

// Frozen reports whether the account currently requires a manual unfreeze.
func (g LoginGuard) Locked() bool {
	return g.Stage >= LoginStageLocked
}

// LoginIPAttempt is the per-source-address failure window. It only slows down
// password spraying across many account names; account level policy lives in
// login_guards.
type LoginIPAttempt struct {
	IP              string     `json:"ip"`
	WindowStartedAt time.Time  `json:"window_started_at"`
	Failures        int        `json:"failures"`
	BlockedUntil    *time.Time `json:"blocked_until,omitempty"`
}

const loginGuardColumns = `username, user_id, failed_attempts, stage, last_failed_at,
	cooldown_until, frozen_until, frozen_at, frozen_reason, unfrozen_at, unfrozen_by`

func (s *Store) GetLoginGuard(ctx context.Context, username string) (LoginGuard, error) {
	row := s.db.QueryRowContext(ctx,
		"SELECT "+loginGuardColumns+" FROM login_guards WHERE username = ? LIMIT 1", username)
	return scanLoginGuard(row)
}

// LoginGuardsForUsernames returns the guard rows for a batch of usernames so
// that user listings can show freeze state without an N+1 query.
func (s *Store) LoginGuardsForUsernames(ctx context.Context, usernames []string) (map[string]LoginGuard, error) {
	result := make(map[string]LoginGuard)
	if len(usernames) == 0 {
		return result, nil
	}
	placeholders := make([]string, 0, len(usernames))
	args := make([]any, 0, len(usernames))
	for _, username := range usernames {
		if username == "" {
			continue
		}
		placeholders = append(placeholders, "?")
		args = append(args, username)
	}
	if len(placeholders) == 0 {
		return result, nil
	}
	rows, err := s.db.QueryContext(ctx,
		"SELECT "+loginGuardColumns+" FROM login_guards WHERE username IN ("+
			strings.Join(placeholders, ",")+")", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		guard, err := scanLoginGuard(rows)
		if err != nil {
			return nil, err
		}
		result[guard.Username] = guard
	}
	return result, rows.Err()
}

func (s *Store) SaveLoginGuard(ctx context.Context, guard LoginGuard, now time.Time) error {
	var userID any
	if guard.UserID != "" {
		userID = guard.UserID
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO login_guards
		(username, user_id, failed_attempts, stage, last_failed_at, cooldown_until,
		 frozen_until, frozen_at, frozen_reason, unfrozen_at, unfrozen_by, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON DUPLICATE KEY UPDATE
			user_id = VALUES(user_id),
			failed_attempts = VALUES(failed_attempts),
			stage = VALUES(stage),
			last_failed_at = VALUES(last_failed_at),
			cooldown_until = VALUES(cooldown_until),
			frozen_until = VALUES(frozen_until),
			frozen_at = VALUES(frozen_at),
			frozen_reason = VALUES(frozen_reason),
			unfrozen_at = VALUES(unfrozen_at),
			unfrozen_by = VALUES(unfrozen_by),
			updated_at = VALUES(updated_at)`,
		guard.Username, userID, guard.FailedAttempts, guard.Stage, guard.LastFailedAt,
		guard.CooldownUntil, guard.FrozenUntil, guard.FrozenAt, guard.FrozenReason,
		guard.UnfrozenAt, guard.UnfrozenBy, now)
	return err
}

func (s *Store) DeleteLoginGuard(ctx context.Context, username string) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM login_guards WHERE username = ?", username)
	return err
}

// UnfreezeLoginGuard clears the ladder for one account and records who did it.
// It reports whether a guard row existed so callers can return 404.
func (s *Store) UnfreezeLoginGuard(ctx context.Context, username, by string, now time.Time) (bool, error) {
	result, err := s.db.ExecContext(ctx, `UPDATE login_guards
		SET stage = 0, failed_attempts = 0, cooldown_until = NULL, frozen_until = NULL,
			frozen_at = NULL, frozen_reason = '', unfrozen_at = ?, unfrozen_by = ?, updated_at = ?
		WHERE username = ?`, now, by, now, username)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	return affected > 0, nil
}

func (s *Store) GetLoginIPAttempt(ctx context.Context, ip string) (LoginIPAttempt, error) {
	row := s.db.QueryRowContext(ctx, `SELECT ip, window_started_at, failures, blocked_until
		FROM login_ip_attempts WHERE ip = ? LIMIT 1`, ip)
	var attempt LoginIPAttempt
	var blockedUntil sql.NullTime
	if err := row.Scan(&attempt.IP, &attempt.WindowStartedAt, &attempt.Failures, &blockedUntil); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return LoginIPAttempt{}, ErrNotFound
		}
		return LoginIPAttempt{}, err
	}
	if blockedUntil.Valid {
		value := blockedUntil.Time
		attempt.BlockedUntil = &value
	}
	return attempt, nil
}

func (s *Store) SaveLoginIPAttempt(ctx context.Context, attempt LoginIPAttempt, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO login_ip_attempts
		(ip, window_started_at, failures, blocked_until, updated_at)
		VALUES (?, ?, ?, ?, ?)
		ON DUPLICATE KEY UPDATE
			window_started_at = VALUES(window_started_at),
			failures = VALUES(failures),
			blocked_until = VALUES(blocked_until),
			updated_at = VALUES(updated_at)`,
		attempt.IP, attempt.WindowStartedAt, attempt.Failures, attempt.BlockedUntil, now)
	return err
}

// CleanupLoginSecurity drops expired throttle windows and guard rows for names
// that no longer exist, keeping the tables bounded under a guessing attack.
func (s *Store) CleanupLoginSecurity(ctx context.Context, now time.Time, idleBefore time.Time) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM login_ip_attempts
		WHERE updated_at < ? AND (blocked_until IS NULL OR blocked_until < ?)`, idleBefore, now); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM login_guards
		WHERE user_id IS NULL AND updated_at < ?`, idleBefore)
	return err
}

func scanLoginGuard(row rowScanner) (LoginGuard, error) {
	var guard LoginGuard
	var userID sql.NullString
	var lastFailedAt, cooldownUntil, frozenUntil, frozenAt, unfrozenAt sql.NullTime
	err := row.Scan(&guard.Username, &userID, &guard.FailedAttempts, &guard.Stage,
		&lastFailedAt, &cooldownUntil, &frozenUntil, &frozenAt, &guard.FrozenReason,
		&unfrozenAt, &guard.UnfrozenBy)
	if errors.Is(err, sql.ErrNoRows) {
		return LoginGuard{}, ErrNotFound
	}
	if err != nil {
		return LoginGuard{}, err
	}
	if userID.Valid {
		guard.UserID = userID.String
	}
	guard.LastFailedAt = timePointer(lastFailedAt)
	guard.CooldownUntil = timePointer(cooldownUntil)
	guard.FrozenUntil = timePointer(frozenUntil)
	guard.FrozenAt = timePointer(frozenAt)
	guard.UnfrozenAt = timePointer(unfrozenAt)
	return guard, nil
}

func timePointer(value sql.NullTime) *time.Time {
	if !value.Valid {
		return nil
	}
	result := value.Time
	return &result
}
