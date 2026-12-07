package resourcepacks

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	settingsFileName = "settings.json"
	settingsAAD      = "resource-pack-settings"
	defaultBranch    = "main"
)

// Settings 是资源包模块的持久化配置。令牌和密码以密文形式整体落盘。
type Settings struct {
	GitHubRepository string    `json:"github_repository"`
	GitHubBranch     string    `json:"github_branch"`
	GitHubToken      string    `json:"github_token"`
	NetEaseEmail     string    `json:"netease_email"`
	NetEasePassword  string    `json:"netease_password"`
	ReviewItemID     string    `json:"review_item_id"`
	EncryptItemID    string    `json:"encrypt_item_id"`
	UpdatedAt        time.Time `json:"updated_at,omitempty"`
}

// SettingsView 是返回给前端的脱敏视图，明文密码和令牌永不回传。
type SettingsView struct {
	GitHubRepository   string `json:"github_repository"`
	GitHubBranch       string `json:"github_branch"`
	HasGitHubToken     bool   `json:"has_github_token"`
	NetEaseEmail       string `json:"netease_email"`
	HasNetEasePassword bool   `json:"has_netease_password"`
	ReviewItemID       string `json:"review_item_id"`
	EncryptItemID      string `json:"encrypt_item_id"`
	UpdatedAt          string `json:"updated_at,omitempty"`
}

// SettingsInput 是保存配置的入参。空字符串表示"保持不变"，避免前端回显密钥。
type SettingsInput struct {
	GitHubRepository string `json:"github_repository"`
	GitHubBranch     string `json:"github_branch"`
	GitHubToken      string `json:"github_token"`
	NetEaseEmail     string `json:"netease_email"`
	NetEasePassword  string `json:"netease_password"`
	ReviewItemID     string `json:"review_item_id"`
	EncryptItemID    string `json:"encrypt_item_id"`
}

func (s Settings) Normalize() Settings {
	s.GitHubRepository = normalizeRepository(s.GitHubRepository)
	s.GitHubBranch = strings.TrimSpace(s.GitHubBranch)
	if s.GitHubBranch == "" {
		s.GitHubBranch = defaultBranch
	}
	s.GitHubToken = strings.TrimSpace(s.GitHubToken)
	s.NetEaseEmail = strings.TrimSpace(s.NetEaseEmail)
	s.NetEasePassword = strings.TrimSpace(s.NetEasePassword)
	s.ReviewItemID = strings.TrimSpace(s.ReviewItemID)
	s.EncryptItemID = strings.TrimSpace(s.EncryptItemID)
	return s
}

func (s Settings) View() SettingsView {
	view := SettingsView{
		GitHubRepository:   s.GitHubRepository,
		GitHubBranch:       s.GitHubBranch,
		HasGitHubToken:     s.GitHubToken != "",
		NetEaseEmail:       s.NetEaseEmail,
		HasNetEasePassword: s.NetEasePassword != "",
		ReviewItemID:       s.ReviewItemID,
		EncryptItemID:      s.EncryptItemID,
	}
	if !s.UpdatedAt.IsZero() {
		view.UpdatedAt = s.UpdatedAt.UTC().Format(time.RFC3339)
	}
	return view
}

// normalizeRepository 接受 "owner/name" 或完整 GitHub 地址，统一成 "owner/name"。
func normalizeRepository(value string) string {
	trimmed := strings.TrimSpace(value)
	trimmed = strings.TrimSuffix(trimmed, ".git")
	trimmed = strings.TrimSuffix(trimmed, "/")
	for _, prefix := range []string{"https://", "http://", "git://", "ssh://"} {
		if strings.HasPrefix(strings.ToLower(trimmed), prefix) {
			trimmed = trimmed[len(prefix):]
		}
	}
	trimmed = strings.TrimPrefix(trimmed, "git@github.com:")
	trimmed = strings.TrimPrefix(trimmed, "github.com/")
	return strings.Trim(trimmed, "/")
}

func validRepository(value string) bool {
	parts := strings.Split(value, "/")
	if len(parts) != 2 {
		return false
	}
	for _, part := range parts {
		if part == "" || strings.ContainsAny(part, " \t\r\n?#") {
			return false
		}
	}
	return true
}

// settingsStore 用 AES-GCM 加密整个配置文件，密钥来自面板主密钥。
type settingsStore struct {
	mu   sync.Mutex
	path string
	aead cipher.AEAD
}

func newSettingsStore(directory string, masterKey []byte) (*settingsStore, error) {
	block, err := aes.NewCipher(masterKey)
	if err != nil {
		return nil, fmt.Errorf("create resource pack settings cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(directory, 0o750); err != nil {
		return nil, fmt.Errorf("create resource pack directory: %w", err)
	}
	return &settingsStore{path: filepath.Join(directory, settingsFileName), aead: aead}, nil
}

func (s *settingsStore) load() (Settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sealed, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return Settings{}.Normalize(), nil
	}
	if err != nil {
		return Settings{}, err
	}
	if len(sealed) < s.aead.NonceSize() {
		return Settings{}, errors.New("资源包配置已损坏")
	}
	nonce := sealed[:s.aead.NonceSize()]
	plain, err := s.aead.Open(nil, nonce, sealed[s.aead.NonceSize():], []byte(settingsAAD))
	if err != nil {
		return Settings{}, fmt.Errorf("解密资源包配置失败: %w", err)
	}
	var settings Settings
	if err := json.Unmarshal(plain, &settings); err != nil {
		return Settings{}, fmt.Errorf("解析资源包配置失败: %w", err)
	}
	return settings.Normalize(), nil
}

func (s *settingsStore) save(settings Settings) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	payload, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	nonce := make([]byte, s.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	sealed := s.aead.Seal(nonce, nonce, payload, []byte(settingsAAD))
	return atomicWriteFile(s.path, sealed, 0o600)
}

func atomicWriteFile(path string, data []byte, perm os.FileMode) error {
	directory := filepath.Dir(path)
	temporary, err := os.CreateTemp(directory, ".tmp-*")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if _, err := temporary.Write(data); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	if err := os.Chmod(temporaryPath, perm); err != nil {
		return err
	}
	return os.Rename(temporaryPath, path)
}
