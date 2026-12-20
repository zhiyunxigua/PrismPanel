package supervisor

import (
	"testing"

	"PrismPanel-daemon/internal/apperr"
	"PrismPanel-daemon/internal/config"
	"PrismPanel-daemon/internal/eventbus"
	"PrismPanel-daemon/internal/model"
)

func newInactiveTestManager(t *testing.T, server model.ServerConfig) *Manager {
	t.Helper()
	manager, err := NewManager(config.Default(), &eventbus.Bus{}, []model.ServerConfig{server})
	if err != nil {
		t.Fatal(err)
	}
	return manager
}

func standaloneTestServer(workspace string) model.ServerConfig {
	return model.ServerConfig{
		SchemaVersion: model.SchemaVersion, Type: "standalone", ServerID: "test", Name: "Test",
		Workspace: workspace, Port: 25565,
		Process: model.ProcessConfig{StartCommand: "server", StopCommand: "stop", StopTimeoutSeconds: 30},
		Console: model.ConsoleConfig{Encoding: "utf-8"},
	}
}

func TestRemoveServerAllowsFailedInstance(t *testing.T) {
	manager := newInactiveTestManager(t, standaloneTestServer(t.TempDir()))
	current, err := manager.lookup("test")
	if err != nil {
		t.Fatal(err)
	}
	current.mu.Lock()
	current.state = StateFailed
	current.lastError = "process exited unexpectedly"
	current.mu.Unlock()

	if err := manager.RemoveServer("test"); err != nil {
		t.Fatalf("failed instance should not block server removal: %v", err)
	}
	manager.mu.RLock()
	_, exists := manager.instances["test"]
	manager.mu.RUnlock()
	if exists {
		t.Fatal("failed instance was not removed from the manager")
	}
}

func TestRemoveServerKeepsUnverifiedRunningInstance(t *testing.T) {
	manager := newInactiveTestManager(t, standaloneTestServer(t.TempDir()))
	current, err := manager.lookup("test")
	if err != nil {
		t.Fatal(err)
	}
	current.mu.Lock()
	current.state = StateRunning
	current.mu.Unlock()

	err = manager.RemoveServer("test")
	if err == nil || apperr.From(err).Code != "INSTANCE_BUSY" {
		t.Fatalf("running instance removal returned %v", err)
	}
	manager.mu.RLock()
	_, exists := manager.instances["test"]
	manager.mu.RUnlock()
	if !exists {
		t.Fatal("running instance was removed from the manager")
	}
}
