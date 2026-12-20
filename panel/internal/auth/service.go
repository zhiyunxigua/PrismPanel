package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"PrismPanel/internal/store"
)

var (
	ErrInvalidCredentials = errors.New("用户名或密码错误")
	ErrLoginLimited       = errors.New("登录尝试过于频繁，请稍后再试")
	ErrUnauthenticated    = errors.New("登录状态已失效")
	ErrForbidden          = errors.New("无权执行此操作")
	ErrInvalidInput       = errors.New("输入内容无效")
)

// Login throttle ladder. The ladder escalates and never resets on its own
// except for a successful login, a deliberate one step decay after a long idle
// period, or a super administrator unfreeze.
const (
	loginFailureThreshold = 3
	loginCooldownDuration = 60 * time.Second
	loginFreezeDuration   = 5 * time.Minute
	loginDecayAfter       = 24 * time.Hour
	loginIPWindow         = 10 * time.Minute
	loginIPFailureLimit   = 20
	loginIPBlockDuration  = 10 * time.Minute
)

// LoginBlockedError reports a rejected login that did not fail the password
// check: the account (or its source address) is in a cooldown or frozen state.
// RetryAfter is zero for a permanent lock, which only a super administrator can
// clear.
type LoginBlockedError struct {
	Stage         int
	Frozen        bool
	Permanent     bool
	RetryAfter    time.Duration
	JustTriggered bool
	Source        string
}

func (e *LoginBlockedError) Error() string {
	switch {
	case e.Source == "ip":
		return "登录尝试过于频繁，请稍后再试"
	case e.Permanent:
		return "账号已冻结，请联系超级管理员解冻"
	case e.Frozen:
		return "账号已临时冻结，请稍后再试"
	default:
		return "登录尝试过于频繁，请稍后再试"
	}
}

var usernamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{2,31}$`)

type Options struct {
	SessionLifetime time.Duration
	IdleTimeout     time.Duration
}

type Service struct {
	store           *store.Store
	sessionLifetime time.Duration
	idleTimeout     time.Duration
	dummyHash       string
}

func NewService(repository *store.Store, options Options) (*Service, error) {
	dummyHash, err := HashPassword("invalid-password-placeholder")
	if err != nil {
		return nil, err
	}
	return &Service{
		store: repository, sessionLifetime: options.SessionLifetime,
		idleTimeout: options.IdleTimeout, dummyHash: dummyHash,
	}, nil
}

func (s *Service) Login(
	ctx context.Context,
	username string,
	password string,
	sourceIP string,
	userAgent string,
) (store.User, string, error) {
	username = normalizeUsername(username)
	now := time.Now().UTC()
	if err := s.checkIPAttempt(ctx, sourceIP, now); err != nil {
		return store.User{}, "", err
	}
	user, lookupErr := s.store.FindUserByUsername(ctx, username)
	if lookupErr != nil && !errors.Is(lookupErr, store.ErrNotFound) {
		return store.User{}, "", lookupErr
	}
	exists := lookupErr == nil && user.DeletedAt == nil
	guard, err := s.loadGuard(ctx, username, user.ID, exists, now)
	if err != nil {
		return store.User{}, "", err
	}
	if blocked := blockedByGuard(guard, now); blocked != nil {
		return store.User{}, "", blocked
	}
	hash := s.dummyHash
	if exists {
		hash = user.PasswordHash
	}
	valid := VerifyPassword(hash, password)
	if !exists || !valid || user.Status != store.UserActive {
		s.recordIPFailure(ctx, sourceIP, now)
		return store.User{}, "", s.registerFailure(ctx, username, user.ID, exists, guard, now)
	}
	if err := s.store.DeleteLoginGuard(ctx, username); err != nil {
		return store.User{}, "", err
	}
	token, tokenHash, err := newSessionToken()
	if err != nil {
		return store.User{}, "", err
	}
	expiresAt := now.Add(s.sessionLifetime)
	idleExpiresAt := minTime(now.Add(s.idleTimeout), expiresAt)
	if err := s.store.CreateSession(
		ctx, tokenHash, user.ID, now, expiresAt, idleExpiresAt, sourceIP, truncate(userAgent, 255),
	); err != nil {
		return store.User{}, "", err
	}
	if err := s.store.MarkLogin(ctx, user.ID, now); err != nil {
		_ = s.store.RevokeSession(ctx, tokenHash)
		return store.User{}, "", err
	}
	user.LastLoginAt = &now
	user, err = s.store.DecorateUser(ctx, user)
	return user, token, err
}

// loadGuard reads the ladder state for an account name and applies the passive
// decay rule. A row is created lazily on the first failure.
func (s *Service) loadGuard(
	ctx context.Context,
	username string,
	userID string,
	exists bool,
	now time.Time,
) (store.LoginGuard, error) {
	guard, err := s.store.GetLoginGuard(ctx, username)
	if errors.Is(err, store.ErrNotFound) {
		return store.LoginGuard{Username: username, UserID: userID}, nil
	}
	if err != nil {
		return store.LoginGuard{}, err
	}
	changed := false
	if exists && guard.UserID != userID {
		guard.UserID = userID
		changed = true
	}
	if guard.Stage == store.LoginStageCooldown || guard.Stage == store.LoginStageFrozen {
		if guard.LastFailedAt != nil && now.Sub(*guard.LastFailedAt) >= loginDecayAfter {
			guard.Stage--
			guard.FailedAttempts = 0
			guard.CooldownUntil = nil
			guard.FrozenUntil = nil
			changed = true
		}
	}
	if changed {
		if err := s.store.SaveLoginGuard(ctx, guard, now); err != nil {
			return store.LoginGuard{}, err
		}
	}
	return guard, nil
}

func blockedByGuard(guard store.LoginGuard, now time.Time) *LoginBlockedError {
	switch guard.Stage {
	case store.LoginStageCooldown:
		if guard.CooldownUntil != nil && now.Before(*guard.CooldownUntil) {
			return &LoginBlockedError{
				Stage: guard.Stage, RetryAfter: guard.CooldownUntil.Sub(now), Source: "account",
			}
		}
	case store.LoginStageFrozen:
		if guard.FrozenUntil != nil && now.Before(*guard.FrozenUntil) {
			return &LoginBlockedError{
				Stage: guard.Stage, Frozen: true,
				RetryAfter: guard.FrozenUntil.Sub(now), Source: "account",
			}
		}
	case store.LoginStageLocked:
		return &LoginBlockedError{
			Stage: guard.Stage, Frozen: true, Permanent: true, Source: "account",
		}
	}
	return nil
}

// registerFailure advances the ladder. It returns the freshly triggered block
// (so the caller can tell "just locked" apart from "already locked") or plain
// invalid credentials while the account still has attempts left.
func (s *Service) registerFailure(
	ctx context.Context,
	username string,
	userID string,
	exists bool,
	guard store.LoginGuard,
	now time.Time,
) error {
	next, blocked := advanceGuard(guard, now)
	next.Username = username
	if exists {
		next.UserID = userID
	}
	if err := s.store.SaveLoginGuard(ctx, next, now); err != nil {
		return err
	}
	if blocked != nil {
		return blocked
	}
	return ErrInvalidCredentials
}

// advanceGuard is the pure state transition of the login ladder. It is kept
// free of I/O so the escalation rules can be unit tested.
func advanceGuard(guard store.LoginGuard, now time.Time) (store.LoginGuard, *LoginBlockedError) {
	next := guard
	next.LastFailedAt = &now
	next.FailedAttempts++
	switch guard.Stage {
	case store.LoginStageCooldown:
		until := now.Add(loginFreezeDuration)
		next.Stage = store.LoginStageFrozen
		next.CooldownUntil = nil
		next.FrozenUntil = &until
		next.FrozenAt = &now
		next.FrozenReason = "冷却结束后继续使用错误密码"
		return next, &LoginBlockedError{
			Stage: next.Stage, Frozen: true, RetryAfter: loginFreezeDuration,
			JustTriggered: true, Source: "account",
		}
	case store.LoginStageFrozen:
		next.Stage = store.LoginStageLocked
		next.FrozenUntil = nil
		next.FrozenAt = &now
		next.FrozenReason = "临时冻结结束后继续使用错误密码"
		return next, &LoginBlockedError{
			Stage: next.Stage, Frozen: true, Permanent: true,
			JustTriggered: true, Source: "account",
		}
	default:
		if next.FailedAttempts >= loginFailureThreshold {
			until := now.Add(loginCooldownDuration)
			next.Stage = store.LoginStageCooldown
			next.CooldownUntil = &until
			next.FrozenReason = "密码连续错误"
			return next, &LoginBlockedError{
				Stage: next.Stage, RetryAfter: loginCooldownDuration,
				JustTriggered: true, Source: "account",
			}
		}
		return next, nil
	}
}

func (s *Service) checkIPAttempt(ctx context.Context, ip string, now time.Time) error {
	if ip == "" {
		return nil
	}
	attempt, err := s.store.GetLoginIPAttempt(ctx, ip)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if attempt.BlockedUntil != nil && now.Before(*attempt.BlockedUntil) {
		return &LoginBlockedError{Source: "ip", RetryAfter: attempt.BlockedUntil.Sub(now)}
	}
	return nil
}

func (s *Service) recordIPFailure(ctx context.Context, ip string, now time.Time) {
	if ip == "" {
		return
	}
	attempt, err := s.store.GetLoginIPAttempt(ctx, ip)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return
	}
	if errors.Is(err, store.ErrNotFound) || now.Sub(attempt.WindowStartedAt) >= loginIPWindow {
		attempt = store.LoginIPAttempt{IP: ip, WindowStartedAt: now}
	}
	attempt.Failures++
	attempt.BlockedUntil = nil
	if attempt.Failures >= loginIPFailureLimit {
		until := now.Add(loginIPBlockDuration)
		attempt.BlockedUntil = &until
		attempt.Failures = 0
		attempt.WindowStartedAt = now
	}
	_ = s.store.SaveLoginIPAttempt(ctx, attempt, now)
}

// UnfreezeLogin clears the ladder for one account. It is used by super
// administrators and by the offline recovery command.
func (s *Service) UnfreezeLogin(ctx context.Context, username, by string) (bool, error) {
	return s.store.UnfreezeLoginGuard(ctx, normalizeUsername(username), by, time.Now().UTC())
}

func (s *Service) LoginOrInitialize(
	ctx context.Context,
	username string,
	password string,
	sourceIP string,
	userAgent string,
) (store.User, string, bool, error) {
	hasUsers, err := s.store.HasUsers(ctx)
	if err != nil {
		return store.User{}, "", false, err
	}
	created := false
	if !hasUsers {
		// A brand new deployment must not be blocked by a stale guard left over
		// from probing attempts against the name that is about to be created.
		_ = s.store.DeleteLoginGuard(ctx, normalizeUsername(username))
		_, err = s.CreateInitialAdmin(ctx, username, strings.TrimSpace(username), password)
		if err == nil {
			created = true
		} else if !errors.Is(err, store.ErrConflict) {
			return store.User{}, "", false, err
		}
	}
	user, token, err := s.Login(ctx, username, password, sourceIP, userAgent)
	return user, token, created, err
}

func (s *Service) Authenticate(ctx context.Context, token string) (store.Session, error) {
	tokenHash, err := sessionTokenHash(token)
	if err != nil {
		return store.Session{}, ErrUnauthenticated
	}
	now := time.Now().UTC()
	session, err := s.store.FindSession(ctx, tokenHash, now)
	if errors.Is(err, store.ErrNotFound) {
		return store.Session{}, ErrUnauthenticated
	}
	if err != nil {
		return store.Session{}, err
	}
	if now.Sub(session.LastSeenAt) >= 5*time.Minute {
		idleExpiresAt := minTime(now.Add(s.idleTimeout), session.ExpiresAt)
		if err := s.store.TouchSession(ctx, tokenHash, now, idleExpiresAt); err != nil {
			return store.Session{}, err
		}
		session.LastSeenAt = now
		session.IdleExpiresAt = idleExpiresAt
	}
	session.User, err = s.store.DecorateUser(ctx, session.User)
	if err != nil {
		return store.Session{}, err
	}
	session.AuthMethod = "password"
	return session, nil
}

func (s *Service) AuthenticateAPIKey(ctx context.Context, token string) (store.Session, error) {
	token = strings.TrimSpace(token)
	tokenHash, err := apiKeyTokenHash(token)
	if err != nil {
		return store.Session{}, ErrUnauthenticated
	}
	now := time.Now().UTC()
	key, user, err := s.store.FindAPIKey(ctx, tokenHash, now)
	if errors.Is(err, store.ErrNotFound) {
		return store.Session{}, ErrUnauthenticated
	}
	if err != nil {
		return store.Session{}, err
	}
	if err := s.store.TouchAPIKey(ctx, key.ID, now); err != nil {
		return store.Session{}, err
	}
	user, err = s.store.DecorateUser(ctx, user)
	if err != nil {
		return store.Session{}, err
	}
	return store.Session{
		User: user, AuthMethod: "api_key", CredentialID: key.ID,
	}, nil
}

func (s *Service) CreateAPIKey(ctx context.Context, userID string) (store.APIKey, string, error) {
	token, tokenHash, prefix, err := newAPIKeyToken()
	if err != nil {
		return store.APIKey{}, "", err
	}
	key, err := s.store.CreateAPIKey(ctx, userID, tokenHash, prefix, time.Now().UTC())
	return key, token, err
}

func (s *Service) RotateAPIKey(ctx context.Context, userID string) (store.APIKey, string, error) {
	token, tokenHash, prefix, err := newAPIKeyToken()
	if err != nil {
		return store.APIKey{}, "", err
	}
	key, err := s.store.RotateAPIKey(ctx, userID, tokenHash, prefix, time.Now().UTC())
	return key, token, err
}

func (s *Service) RevokeAPIKey(ctx context.Context, userID string) error {
	return s.store.RevokeAPIKey(ctx, userID)
}

func (s *Service) Logout(ctx context.Context, token string) error {
	tokenHash, err := sessionTokenHash(token)
	if err != nil {
		return nil
	}
	return s.store.RevokeSession(ctx, tokenHash)
}

func (s *Service) CreateInitialAdmin(
	ctx context.Context,
	username string,
	displayName string,
	password string,
) (store.User, error) {
	user, err := newUser(username, displayName, store.GroupSuperAdmin, password)
	if err != nil {
		return store.User{}, err
	}
	return s.store.CreateInitialAdmin(ctx, user)
}

func (s *Service) CreateUser(
	ctx context.Context,
	username string,
	displayName string,
	groupCode string,
	password string,
) (store.User, error) {
	groupCode = strings.TrimSpace(groupCode)
	exists, err := s.store.UserGroupExists(ctx, groupCode)
	if err != nil {
		return store.User{}, err
	}
	if !exists {
		return store.User{}, fmt.Errorf("%w: 用户组不存在", ErrInvalidInput)
	}
	user, err := newUser(username, displayName, groupCode, password)
	if err != nil {
		return store.User{}, err
	}
	return s.store.CreateUser(ctx, user)
}

func (s *Service) ChangePassword(
	ctx context.Context,
	session store.Session,
	currentPassword string,
	newPassword string,
) error {
	if !VerifyPassword(session.User.PasswordHash, currentPassword) {
		return ErrInvalidCredentials
	}
	hash, err := validatedPasswordHash(newPassword)
	if err != nil {
		return err
	}
	return s.store.SetPassword(ctx, session.User.ID, hash, session.TokenHash)
}

func (s *Service) ResetPassword(ctx context.Context, userID string, password string) error {
	hash, err := validatedPasswordHash(password)
	if err != nil {
		return err
	}
	return s.store.SetPassword(ctx, userID, hash, nil)
}

func newUser(username, displayName, groupCode, password string) (store.NewUser, error) {
	username = normalizeUsername(username)
	displayName = strings.TrimSpace(displayName)
	if !usernamePattern.MatchString(username) {
		return store.NewUser{}, fmt.Errorf("%w: 用户名需为 3-32 位小写字母、数字、点、下划线或连字符", ErrInvalidInput)
	}
	if displayName == "" || len([]rune(displayName)) > 100 {
		return store.NewUser{}, fmt.Errorf("%w: 显示名称不能为空且不能超过 100 个字符", ErrInvalidInput)
	}
	if strings.TrimSpace(groupCode) == "" {
		return store.NewUser{}, fmt.Errorf("%w: 用户组不能为空", ErrInvalidInput)
	}
	passwordHash, err := validatedPasswordHash(password)
	if err != nil {
		return store.NewUser{}, err
	}
	id, err := randomHex(16)
	if err != nil {
		return store.NewUser{}, err
	}
	return store.NewUser{
		ID: id, Username: username, DisplayName: displayName,
		GroupCode: groupCode, PasswordHash: passwordHash,
	}, nil
}

func ValidStatus(status string) bool {
	return status == store.UserActive || status == store.UserDisabled
}

func validatedPasswordHash(password string) (string, error) {
	if err := ValidatePassword(password); err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	return HashPassword(password)
}

func normalizeUsername(username string) string {
	return strings.ToLower(strings.TrimSpace(username))
}

func newSessionToken() (string, []byte, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", nil, err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	hash := sha256.Sum256([]byte(token))
	return token, hash[:], nil
}

func newAPIKeyToken() (string, []byte, string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", nil, "", err
	}
	token := "ppk_" + base64.RawURLEncoding.EncodeToString(raw)
	hash := sha256.Sum256([]byte(token))
	return token, hash[:], token[:12], nil
}

func apiKeyTokenHash(token string) ([]byte, error) {
	if !strings.HasPrefix(token, "ppk_") {
		return nil, errors.New("invalid api key")
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(token, "ppk_"))
	if err != nil || len(raw) != 32 {
		return nil, errors.New("invalid api key")
	}
	hash := sha256.Sum256([]byte(token))
	return hash[:], nil
}

func sessionTokenHash(token string) ([]byte, error) {
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(raw) != 32 {
		return nil, errors.New("invalid session token")
	}
	hash := sha256.Sum256([]byte(token))
	return hash[:], nil
}

func randomHex(size int) (string, error) {
	raw := make([]byte, size)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

func minTime(left, right time.Time) time.Time {
	if left.Before(right) {
		return left
	}
	return right
}

func truncate(value string, max int) string {
	runes := []rune(value)
	if len(runes) <= max {
		return value
	}
	return string(runes[:max])
}
