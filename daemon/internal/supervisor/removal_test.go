package supervisor

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"PrismPanel-daemon/internal/eventbus"
	"PrismPanel-daemon/internal/model"
)

func TestRemoveRunningGroupAfterDisconnect(t *testing.T) {
	cfg := startTestSessiond(t)
	server := standaloneTestServer("")
	server.Type = "mirror"
	server.RootPath = t.TempDir()
	server.InstanceCount = 2
	server.ImageDirectory = "image"
	server.Ports = []int{25565, 25566}
	server.Process.StartCommand = quotedPath(buildFakeJava(t)) + " --fake-server"
	server.Process.StopTimeoutSeconds = 3
	server.Process.AutoRestart = true
	m, err := NewManager(cfg, &eventbus.Bus{}, []model.ServerConfig{server})
	if err != nil {
		t.Fatal(err)
	}
	var pids []int
	for _, item := range m.List() {
		if err := os.MkdirAll(item.Workspace, 0750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(item.Workspace, "world.dat"), []byte("keep"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := m.Start(item.InstanceID); err != nil {
			t.Fatal(err)
		}
		defer m.Kill(item.InstanceID)
		snap, _ := m.Get(item.InstanceID)
		pids = append(pids, snap.PID)
	}
	current, _ := m.lookup("test_1")
	current.mu.RLock()
	client := current.session
	current.mu.RUnlock()
	_ = client.conn.Close()
	<-client.Done()
	m.waitSession(current, client)
	snap, _ := m.Get("test_1")
	if snap.State != StateRecovering || snap.PID != pids[0] {
		t.Fatalf("lost process ownership: %+v", snap)
	}
	committed := false
	err = m.RemoveServerWithCommit("test", func() error {
		for _, pid := range pids {
			if pidAlive(pid) {
				return errors.New("configuration removed before process exit")
			}
		}
		if err := m.Start("test_2"); err == nil {
			return errors.New("concurrent restart permitted")
		}
		committed = true
		return nil
	})
	if err != nil || !committed || len(m.List()) != 0 {
		t.Fatalf("commit=%t err=%v remaining=%v", committed, err, m.List())
	}
	for _, item := range server.Instances() {
		data, err := os.ReadFile(filepath.Join(item.Workspace, "world.dat"))
		if err != nil || string(data) != "keep" {
			t.Fatalf("workspace changed: %v", err)
		}
		if _, err := os.Stat(filepath.Join(item.Workspace, "clean-stop")); err != nil {
			t.Fatalf("server was not stopped gracefully: %v", err)
		}
	}
}

func TestRemoveWaitsForDeploymentAndRetainsConfigOnFailure(t *testing.T) {
	server := standaloneTestServer(t.TempDir())
	m := newInactiveTestManager(t, server)
	release, err := m.ReserveDeployment([]string{"test"})
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if _, err := m.ApplyServer(server); err == nil {
		t.Fatal("updated reserved instance")
	}
	done := make(chan error, 1)
	failure := errors.New("disk error")
	go func() { done <- m.RemoveServerWithCommit("test", func() error { return failure }) }()
	select {
	case <-done:
		t.Fatal("did not wait for deployment")
	case <-time.After(50 * time.Millisecond):
	}
	release()
	select {
	case err := <-done:
		if !errors.Is(err, failure) {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("deletion deadlocked")
	}
	if _, err := m.Get("test"); err != nil {
		t.Fatal("registration lost after failed commit")
	}
	if err := m.RemoveServer("test"); err != nil {
		t.Fatal(err)
	}
}

func TestReconnectAndRestart(t *testing.T) {
	cfg := startTestSessiond(t)
	server := standaloneTestServer(t.TempDir())
	server.Process.StartCommand = quotedPath(buildFakeJava(t)) + " --fake-server"
	server.Process.StopTimeoutSeconds = 3
	m, err := NewManager(cfg, &eventbus.Bus{}, []model.ServerConfig{server})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Start("test"); err != nil {
		t.Fatal(err)
	}
	defer m.Kill("test")
	current, _ := m.lookup("test")
	current.mu.RLock()
	client := current.session
	current.mu.RUnlock()
	_ = client.conn.Close()
	<-client.Done()
	deadline := time.Now().Add(5 * time.Second)
	for {
		current.mu.RLock()
		recovered := current.session != nil && current.session != client && current.pid == client.hello.PID && current.state == StateRunning
		current.mu.RUnlock()
		if recovered {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("session did not recover automatically")
		}
		time.Sleep(20 * time.Millisecond)
	}
	for i := 0; i < 4; i++ {
		before, _ := m.Get("test")
		if err := m.Restart("test"); err != nil {
			t.Fatal(err)
		}
		after, _ := m.Get("test")
		if after.State != StateRunning || after.SessionID == before.SessionID {
			t.Fatalf("restart failed: %+v", after)
		}
	}
}

func TestOrphanUsesGracefulShutdown(t *testing.T) {
	cfg := startTestSessiond(t)
	cfg.Process.SessionOrphanTimeoutSec = 1
	server := standaloneTestServer(t.TempDir())
	server.Process.StartCommand = quotedPath(buildFakeJava(t)) + " --fake-server"
	server.Process.StopTimeoutSeconds = 2
	m, err := NewManager(cfg, &eventbus.Bus{}, []model.ServerConfig{server})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Start("test"); err != nil {
		t.Fatal(err)
	}
	snap, _ := m.Get("test")
	if err := m.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(6 * time.Second)
	for pidAlive(snap.PID) && time.Now().Before(deadline) {
		time.Sleep(30 * time.Millisecond)
	}
	if pidAlive(snap.PID) {
		_ = KillProcessTreeByPID(snap.PID)
		t.Fatal("process not stopped")
	}
	if _, err := os.Stat(filepath.Join(server.Workspace, "clean-stop")); err != nil {
		t.Fatal("missing graceful shutdown marker", err)
	}
}

func TestRemoveUnresponsiveServerUsesStopTimeout(t *testing.T) {
	cfg := startTestSessiond(t)
	server := standaloneTestServer(t.TempDir())
	server.Process.StartCommand = quotedPath(buildFakeJava(t)) + " --fake-server"
	server.Process.StopCommand = "ignored"
	server.Process.StopTimeoutSeconds = 1
	m, err := NewManager(cfg, &eventbus.Bus{}, []model.ServerConfig{server})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Start("test"); err != nil {
		t.Fatal(err)
	}
	defer m.Kill("test")
	before, _ := m.Get("test")
	start := time.Now()
	if err := m.RemoveServer("test"); err != nil {
		t.Fatal(err)
	}
	if time.Since(start) < time.Second || pidAlive(before.PID) {
		t.Fatal("did not wait for stop timeout and process exit")
	}
}

func TestUnreachableManagerDoesNotDiscardLiveInstance(t *testing.T) {
	m := newInactiveTestManager(t, standaloneTestServer(t.TempDir()))
	m.config.Process.SessionTokenFile = filepath.Join(t.TempDir(), "missing")
	i, _ := m.lookup("test")
	i.mu.Lock()
	i.state = StateRecovering
	i.pid = os.Getpid()
	i.mu.Unlock()
	defer m.Shutdown(context.Background())
	if err := m.RemoveServer("test"); err == nil {
		t.Fatal("unverified process removed")
	}
	if snap, err := m.Get("test"); err != nil || snap.State == StateStopped || snap.PID != os.Getpid() {
		t.Fatalf("lost registration: %+v err=%v", snap, err)
	}
}

func TestDelayedSessionManagerRecoversAutoStart(t *testing.T) {
	cfg := startTestSessiond(t)
	realToken := cfg.Process.SessionTokenFile
	cfg.Process.SessionTokenFile = filepath.Join(t.TempDir(), "delayed-token")
	server := standaloneTestServer(t.TempDir())
	server.Process.AutoStart = true
	server.Process.StartCommand = quotedPath(buildFakeJava(t)) + " --fake-server"
	m, err := NewManager(cfg, &eventbus.Bus{}, []model.ServerConfig{server})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Shutdown(context.Background())
	m.RecoverSessions()
	m.StartAuto()
	if snap, _ := m.Get("test"); snap.State != StateRecovering {
		t.Fatalf("unexpected startup state %s", snap.State)
	}
	token, err := os.ReadFile(realToken)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg.Process.SessionTokenFile, token, 0600); err != nil {
		t.Fatal(err)
	}
	defer m.Kill("test")
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		snap, _ := m.Get("test")
		if snap.State == StateRunning && snap.PID > 0 {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("failed to recover after session manager became available")
}

func TestRemoveDuringStartSuppressesAutoRestart(t *testing.T) {
	cfg := startTestSessiond(t)
	server := standaloneTestServer(t.TempDir())
	server.Process.AutoRestart = true
	server.Process.StartCommand = quotedPath(buildFakeJava(t)) + " --fake-server"
	m, err := NewManager(cfg, &eventbus.Bus{}, []model.ServerConfig{server})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Kill("test")
	entered, release := make(chan struct{}), make(chan struct{})
	m.SetBeforeStart(func(string, string) error { close(entered); <-release; return nil })
	started, removed := make(chan error, 1), make(chan error, 1)
	go func() { started <- m.Start("test") }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("start not entered")
	}
	go func() { removed <- m.RemoveServer("test") }()
	select {
	case err := <-removed:
		close(release)
		t.Fatalf("removal should wait for start, got %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	if err := <-started; err != nil {
		t.Fatal(err)
	}
	if err := <-removed; err != nil {
		t.Fatal(err)
	}
	if _, err := m.inspectSession("test"); !errors.Is(err, errNoSession) {
		t.Fatalf("unexpected session after removal: %v", err)
	}
	if _, err := m.Get("test"); err == nil {
		t.Fatal("still registered")
	}
}
