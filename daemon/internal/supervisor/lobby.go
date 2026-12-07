package supervisor

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"

	"PrismPanel-daemon/internal/apperr"
	"PrismPanel-daemon/internal/atomicfile"
)

const maxLobbyInstances = 128

var lobbyInstancePattern = regexp.MustCompile(`^[a-z0-9_-]{1,64}$`)

// LobbyCatalog is the panel-provided list of lobby instance ids. It is cached
// locally so instances started before the next panel reconciliation still get
// the same environment variables.
type LobbyCatalog struct {
	Revision  int64    `json:"revision"`
	Instances []string `json:"instances"`
}

// ConfigureLobbyCatalog points the manager at the persisted lobby catalog and
// loads it when present. An unreadable or corrupt cache is not fatal.
func (m *Manager) ConfigureLobbyCatalog(path string) error {
	m.lobbyMu.Lock()
	m.lobbyPath = path
	m.lobbyMu.Unlock()
	if path == "" {
		return nil
	}
	contents, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read lobby catalog: %w", err)
	}
	var catalog LobbyCatalog
	if err := json.Unmarshal(contents, &catalog); err != nil {
		return fmt.Errorf("decode lobby catalog: %w", err)
	}
	normalized, err := normalizeLobbyCatalog(catalog)
	if err != nil {
		return fmt.Errorf("validate lobby catalog: %w", err)
	}
	m.lobbyMu.Lock()
	m.lobby = normalized
	m.lobbyMu.Unlock()
	return nil
}

// ReplaceLobbyCatalog stores the latest panel snapshot and persists it for the
// next daemon restart.
func (m *Manager) ReplaceLobbyCatalog(catalog LobbyCatalog) (LobbyCatalog, error) {
	normalized, err := normalizeLobbyCatalog(catalog)
	if err != nil {
		return LobbyCatalog{}, err
	}
	m.lobbyMu.Lock()
	defer m.lobbyMu.Unlock()
	if normalized.Revision < m.lobby.Revision {
		return LobbyCatalog{}, apperr.New("STALE_REVISION", "lobby catalog revision is stale")
	}
	m.lobby = normalized
	if m.lobbyPath != "" {
		contents, encodeErr := json.MarshalIndent(normalized, "", "  ")
		if encodeErr != nil {
			return LobbyCatalog{}, apperr.Wrap("CONFIG_WRITE_FAILED", "大厅列表编码失败", encodeErr)
		}
		contents = append(contents, '\n')
		if writeErr := atomicfile.WriteFile(m.lobbyPath, contents, 0o640); writeErr != nil {
			return LobbyCatalog{}, apperr.Wrap("CONFIG_WRITE_FAILED", "大厅列表保存失败", writeErr)
		}
	}
	return normalized, nil
}

func (m *Manager) LobbyCatalog() LobbyCatalog {
	m.lobbyMu.RLock()
	defer m.lobbyMu.RUnlock()
	return LobbyCatalog{
		Revision:  m.lobby.Revision,
		Instances: append([]string(nil), m.lobby.Instances...),
	}
}

func (m *Manager) lobbyEnvValue() string {
	m.lobbyMu.RLock()
	defer m.lobbyMu.RUnlock()
	return strings.Join(m.lobby.Instances, ",")
}

func normalizeLobbyCatalog(catalog LobbyCatalog) (LobbyCatalog, error) {
	if catalog.Revision < 0 {
		return LobbyCatalog{}, apperr.New("INVALID_REQUEST", "revision must not be negative")
	}
	if len(catalog.Instances) > maxLobbyInstances {
		return LobbyCatalog{}, apperr.New("INVALID_REQUEST", "lobby catalog is too large")
	}
	seen := make(map[string]struct{}, len(catalog.Instances))
	instances := make([]string, 0, len(catalog.Instances))
	for _, value := range catalog.Instances {
		instanceID := strings.TrimSpace(value)
		if !lobbyInstancePattern.MatchString(instanceID) {
			return LobbyCatalog{}, apperr.New("INVALID_REQUEST", "lobby instance id is invalid")
		}
		if _, exists := seen[instanceID]; exists {
			continue
		}
		seen[instanceID] = struct{}{}
		instances = append(instances, instanceID)
	}
	sort.Strings(instances)
	return LobbyCatalog{Revision: catalog.Revision, Instances: instances}, nil
}

func boolEnv(value bool) string {
	if value {
		return "true"
	}
	return "false"
}
