package service

import (
	"bufio"
	"os"
	"os/exec"
	"testing"
	"time"

	"PrismPanel-daemon/sessionproto"
	"PrismPanel-sessiond/internal/config"
)

func TestSessionChild(t *testing.T) {
	if os.Getenv("PRISM_TEST_CHILD") != "1" {
		return
	}
	in := bufio.NewScanner(os.Stdin)
	for in.Scan() {
		if in.Text() == "stop" {
			return
		}
	}
}

func TestConcurrentStartReturnsSameSession(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	s := New(config.Config{StateDir: dir, OrphanTimeoutSeconds: 30})
	req := sessionproto.Frame{Instance: "test", Command: "\"" + exe + "\" -test.run=^TestSessionChild$", Workdir: dir, Env: map[string]string{"PRISM_TEST_CHILD": "1"}}
	type result struct {
		state sessionproto.State
		err   error
	}
	results := make(chan result, 8)
	for i := 0; i < cap(results); i++ {
		go func() { st, err := s.start(req); results <- result{st, err} }()
	}
	var session string
	for i := 0; i < cap(results); i++ {
		r := <-results
		if r.err != nil {
			t.Error(r.err)
			continue
		}
		if session != "" && session != r.state.SessionID {
			t.Error("started duplicate instance")
		}
		session = r.state.SessionID
	}
	s.mu.Lock()
	item := s.sessions["test"]
	s.mu.Unlock()
	if item == nil {
		t.Fatal("missing session")
	}
	if err := s.signal("test", "stale-session", true, ""); err == nil {
		t.Fatal("old session can kill its replacement")
	}
	if err := s.signal("test", session, false, "stop\n"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-item.Done():
	case <-time.After(5 * time.Second):
		item.Signal("kill")
		t.Fatal("stop failed")
	}
	if _, err := s.inspect("test"); err == nil {
		t.Fatal("returned exited session")
	}
}

func TestRestoreUsesSessionDirectoryAndRejectsReusedPID(t *testing.T) {
	dir := t.TempDir()
	s := New(config.Config{StateDir: dir, OrphanTimeoutSeconds: 60})
	child := exec.Command(os.Args[0], "-test.run=^TestSessionChild$")
	child.Env = append(os.Environ(), "PRISM_TEST_CHILD=1")
	stdin, err := child.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stdin.Close(); _ = child.Process.Kill(); _ = child.Wait() }()
	for _, id := range []string{"live", "stale"} {
		state := sessionproto.FreshState(id, id, sessionproto.SocketPath(dir, id), "test", "plugin", child.Process.Pid)
		if id == "stale" {
			state.ProcessBorn = 1
		}
		if err := sessionproto.WriteState(sessionproto.StatePath(dir, id), state); err != nil {
			t.Fatal(err)
		}
	}
	s.restore()
	states := s.List()
	if len(states) != 1 || states[0].InstanceID != "live" || states[0].Socket == "" {
		t.Fatalf("unexpected restored sessions: %d", len(states))
	}
	s.mu.Lock()
	item := s.sessions["live"]
	s.mu.Unlock()
	if err := item.WriteStdin("say hello\n"); err == nil {
		t.Fatal("restored stdin incorrectly reported as writable")
	}
	_ = stdin.Close()
	_ = child.Wait()
	select {
	case <-item.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("restored process exit was missed")
	}
}
