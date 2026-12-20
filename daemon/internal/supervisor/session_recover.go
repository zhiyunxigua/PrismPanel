package supervisor

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"PrismPanel-daemon/sessionproto"
)

func (m *Manager) RecoverSessions() {
	reply, err := m.callSessionManager(sessionproto.Frame{Type: sessionproto.TypeSessionList, RequestID: "recover-list"})
	if err != nil {
		slog.Warn("session manager unavailable; retrying recovery", "error", err)
	}
	states := make(map[string]sessionproto.State)
	for _, state := range reply.Sessions {
		states[state.InstanceID] = state
	}
	for _, snapshot := range m.List() {
		state, found := states[snapshot.InstanceID]
		if err == nil && !found {
			continue
		}
		current, lookupErr := m.lookup(snapshot.InstanceID)
		if lookupErr != nil {
			continue
		}
		current.op.Lock()
		current.mu.RLock()
		idle := current.session == nil && current.managed && !current.deleting
		current.mu.RUnlock()
		if idle && !m.closing.Load() {
			attachErr := err
			if attachErr == nil {
				attachErr = m.bindRecovered(current, state)
			}
			if attachErr != nil {
				m.deferRecovery(current, attachErr)
			}
		}
		current.op.Unlock()
	}
}

// Retry only while the same instance is still disconnected. Lifecycle calls
// can synchronously recover it without waiting for this timer.
func (m *Manager) deferRecovery(current *instance, cause error) {
	current.mu.Lock()
	if !current.managed || current.session != nil || current.state == StateDeploying || m.closing.Load() {
		current.mu.Unlock()
		return
	}
	m.scheduleRecoveryLocked(current, cause)
	current.mu.Unlock()
	m.publishState(current)
}

// The transport waiter does not hold current.op. Register the retry before
// releasing current.mu so a completed stop cannot be overwritten by it.
func (m *Manager) scheduleRecoveryLocked(current *instance, cause error) {
	current.state = StateRecovering
	current.lastError = cause.Error()
	if current.retryPending || m.closing.Load() {
		return
	}
	current.retryPending = true
	time.AfterFunc(time.Second, func() {
		current.op.Lock()
		defer current.op.Unlock()
		current.mu.Lock()
		current.retryPending = false
		retry := current.managed && current.state == StateRecovering && current.session == nil
		retryStart := current.pid == 0 && current.cfg.Process.AutoStart && current.pendingAutoStart
		retryRunning := current.pid > 0 && current.cfg.Process.AutoRestart
		resume := !current.deleting && !current.expectedExit && (retryStart || retryRunning)
		current.mu.Unlock()
		if retry && !m.closing.Load() {
			if err := m.recoverLocked(current); err != nil {
				m.deferRecovery(current, err)
			} else if resume {
				current.mu.Lock()
				current.pendingAutoStart = false
				restart := current.state == StateStopped && !current.deleting && m.allowAutoRestartLocked(current)
				current.mu.Unlock()
				if restart {
					_ = m.startLocked(current)
				}
			}
		}
	})
}

func (m *Manager) recoverLocked(current *instance) error {
	current.mu.RLock()
	id, pid := current.cfg.InstanceID, current.pid
	current.mu.RUnlock()
	state, err := m.inspectSession(id)
	if errors.Is(err, errNoSession) {
		if pid > 0 && pidAlive(pid) {
			return errors.New("原游戏进程仍在运行，等待重新接管")
		}
		current.mu.Lock()
		current.pid, current.runtimePort, current.runtimeEncoding = 0, nil, ""
		current.state, current.lastError = StateStopped, ""
		current.mu.Unlock()
		m.publishState(current)
		return nil
	}
	if err != nil {
		return err
	}
	if pid > 0 && state.PID != pid && pidAlive(pid) {
		return errors.New("原游戏进程尚未退出")
	}
	return m.bindRecovered(current, state)
}

func (m *Manager) bindRecovered(current *instance, state sessionproto.State) error {
	if state.Socket == "" {
		return errors.New("等待会话服务恢复控制连接")
	}
	client, err := m.attachExistingSession(state.InstanceID, state.Socket, state.Token)
	if err != nil {
		return err
	}
	if (state.SessionID != "" && client.hello.Session != state.SessionID) || client.hello.PID != state.PID {
		client.close()
		return errors.New("会话在接管期间已变化")
	}
	now := time.Now().UTC()
	if !client.hello.StartedAt.IsZero() {
		now = client.hello.StartedAt
	}
	pluginToken := firstNonEmpty(client.hello.PluginToken, state.PluginToken)
	current.mu.Lock()
	if m.closing.Load() {
		current.mu.Unlock()
		client.close()
		return errors.New("守护进程正在关闭")
	}
	current.session = client
	current.pendingAutoStart = false
	current.expectedExit = false
	current.sessionID = client.hello.Session
	current.pid = client.hello.PID
	current.runtimePort = copyInt(&current.cfg.Port)
	current.runtimeEncoding = current.cfg.Console.Encoding
	runtimeEncoding := current.runtimeEncoding
	if pluginToken != "" {
		current.pluginTokenHash = sha256.Sum256([]byte(pluginToken))
		current.pluginTokenSet = true
	}
	current.pluginGeneration++
	current.pluginConnected = false
	current.pluginLastSeen = nil
	current.pluginReport = PluginReport{}
	current.pluginCapabilities = nil
	current.startedAt = &now
	current.state = StateRunning
	current.lastError = ""
	if client.hello.InputUnavailable {
		current.lastError = "已接管进程，但原控制台输入不可用"
	}
	current.mu.Unlock()
	current.addConsole("system", fmt.Sprintf("reattached existing session pid %d", client.hello.PID))
	m.publishState(current)
	go m.consumeSession(current, client, runtimeEncoding)
	go m.sampleProcessMetrics(current, client.hello.PID, client.hello.Session, client.Done())
	go m.waitSession(current, client)
	return nil
}
