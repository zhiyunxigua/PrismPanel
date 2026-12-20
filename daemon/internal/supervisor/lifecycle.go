package supervisor

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"time"

	"PrismPanel-daemon/internal/apperr"
	"PrismPanel-daemon/sessionproto"
)

func (m *Manager) Start(instanceID string) error {
	current, err := m.lookup(instanceID)
	if err != nil {
		return err
	}
	if !current.op.TryLock() {
		return apperr.New("INSTANCE_BUSY", "实例正在执行其他操作")
	}
	defer current.op.Unlock()
	if err := deploymentLockError(current); err != nil {
		return err
	}
	return m.startLocked(current)
}

func (m *Manager) startLocked(current *instance) error {
	if m.closing.Load() {
		return apperr.New("INVALID_STATE", "守护进程正在关闭")
	}
	current.mu.RLock()
	recovering := current.state == StateRecovering
	current.mu.RUnlock()
	if recovering {
		if err := m.recoverLocked(current); err != nil {
			return apperr.Wrap("INSTANCE_BUSY", "尚未确认原进程状态", err)
		}
	}
	current.mu.Lock()
	if current.deleting || !current.managed {
		current.mu.Unlock()
		return apperr.New("INSTANCE_BUSY", "服务器组正在移除")
	}
	if current.state == StateRunning {
		current.mu.Unlock()
		return nil
	}
	if current.state == StateStarting || current.state == StateStopping {
		current.mu.Unlock()
		return apperr.New("INSTANCE_BUSY", "实例正在切换状态")
	}
	instanceID := current.cfg.InstanceID
	workspace := current.cfg.Workspace
	current.mu.Unlock()
	m.beforeStartMu.RLock()
	beforeStart := m.beforeStart
	m.beforeStartMu.RUnlock()
	if beforeStart != nil {
		if err := beforeStart(instanceID, workspace); err != nil {
			m.markStartFailed(current, err)
			return apperr.Wrap("PLUGIN_OPERATION_FAILED", "pending plugin operation failed", err)
		}
	}
	current.mu.Lock()
	current.state = StateStarting
	current.lastError = ""
	current.mu.Unlock()
	m.publishState(current)

	bound, err := m.ensureSession(current)
	if err != nil {
		m.markStartFailed(current, err)
		if bound.uncertain {
			m.deferRecovery(current, err)
		}
		return apperr.Wrap("PROCESS_START_FAILED", "实例启动准备失败", err)
	}
	now := time.Now().UTC()
	if bound.created {
		current.resetConsole(bound.sessionID)
	}
	current.mu.Lock()
	current.session = bound.client
	current.pendingAutoStart = false
	current.expectedExit = false
	current.sessionID = bound.sessionID
	current.pid = bound.client.hello.PID
	current.runtimePort = copyInt(&current.cfg.Port)
	current.runtimeEncoding = current.cfg.Console.Encoding
	runtimeEncoding := current.runtimeEncoding
	current.pluginTokenHash = sha256.Sum256([]byte(bound.pluginToken))
	current.pluginTokenSet = true
	current.pluginGeneration++
	current.pluginConnected = false
	current.pluginLastSeen = nil
	current.pluginReport = PluginReport{}
	current.pluginCapabilities = nil
	current.pluginPendingRestart = false
	current.pluginRuntimeMismatch = false
	current.pluginFilesChanged = false
	current.cpuPercent = nil
	current.memoryBytes = nil
	current.startedAt = &now
	current.state = StateRunning
	current.mu.Unlock()
	current.addConsole("system", fmt.Sprintf("process started with pid %d", bound.client.hello.PID))
	m.publishState(current)

	go m.consumeSession(current, bound.client, runtimeEncoding)
	go m.sampleProcessMetrics(current, bound.client.hello.PID, bound.sessionID, bound.client.Done())
	go m.waitSession(current, bound.client)
	return nil
}

func randomSessionID() string {
	buffer := make([]byte, 16)
	if _, err := rand.Read(buffer); err != nil {
		return fmt.Sprintf("session-%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(buffer)
}

func randomPluginToken() (string, error) {
	buffer := make([]byte, 32)
	if _, err := rand.Read(buffer); err != nil {
		return "", err
	}
	return hex.EncodeToString(buffer), nil
}

func (m *Manager) pluginWebSocketURL() string {
	scheme := "ws"
	if m.config.SSL.Enabled {
		scheme = "wss"
	}
	return fmt.Sprintf("%s://127.0.0.1:%d/api/v1/ws/plugin", scheme, m.config.Server.Port)
}

func (m *Manager) waitSession(current *instance, client *sessionConn) {
	err := client.Wait()
	current.mu.Lock()
	if current.session != client || client.Detached() {
		current.mu.Unlock()
		return
	}
	expected := current.expectedExit
	current.session = nil
	confirmed := client.exitConfirmed()
	if confirmed {
		current.pid = 0
		current.runtimePort = nil
		current.runtimeEncoding = ""
	}
	current.cpuPercent = nil
	current.memoryBytes = nil
	current.pluginTokenHash = [32]byte{}
	current.pluginTokenSet = false
	pluginConnection := current.pluginConnection
	current.pluginConnection = nil
	current.pluginGeneration++
	current.pluginConnected = false
	current.pluginReport = PluginReport{}
	current.pluginCapabilities = nil
	if !confirmed {
		m.scheduleRecoveryLocked(current, fmt.Errorf("控制连接中断，正在重新接管: %v", err))
	} else if expected {
		current.state = StateStopped
		current.lastError = ""
	} else {
		current.state = StateFailed
		if err != nil {
			current.lastError = err.Error()
		} else {
			current.lastError = "process exited unexpectedly"
		}
	}
	shouldRestart := confirmed && !expected && current.managed && !current.deleting && current.cfg.Process.AutoRestart && m.allowAutoRestartLocked(current)
	current.mu.Unlock()
	if pluginConnection != nil {
		pluginConnection.Close()
	}
	if !confirmed {
		m.publishState(current)
		return
	}
	if err != nil {
		current.addConsole("system", fmt.Sprintf("process exited: %v", err))
	} else {
		current.addConsole("system", "process exited")
	}
	m.publishState(current)
	if shouldRestart {
		instanceID := current.snapshot().InstanceID
		time.AfterFunc(2*time.Second, func() {
			if !current.op.TryLock() {
				return
			}
			defer current.op.Unlock()
			current.mu.RLock()
			restart := current.managed && !current.deleting && !current.deploymentLocked && current.state == StateFailed && current.sessionID == client.hello.Session && current.cfg.InstanceID == instanceID
			current.mu.RUnlock()
			if !restart {
				return
			}
			if err := m.startLocked(current); err != nil {
				current.addConsole("system", fmt.Sprintf("automatic restart failed: %v", err))
			}
		})
	}
}

func (m *Manager) allowAutoRestartLocked(current *instance) bool {
	now := time.Now()
	cutoff := now.Add(-5 * time.Minute)
	filtered := current.restarts[:0]
	for _, item := range current.restarts {
		if item.After(cutoff) {
			filtered = append(filtered, item)
		}
	}
	current.restarts = filtered
	if len(current.restarts) >= 3 {
		current.lastError = "automatic restart limit reached"
		return false
	}
	current.restarts = append(current.restarts, now)
	return true
}

func (m *Manager) markStartFailed(current *instance, err error) {
	current.mu.Lock()
	current.state = StateFailed
	current.lastError = err.Error()
	current.mu.Unlock()
	current.addConsole("system", fmt.Sprintf("process start failed: %v", err))
	m.publishState(current)
}

func (m *Manager) Stop(instanceID string) error {
	current, err := m.lookup(instanceID)
	if err != nil {
		return err
	}
	if !current.op.TryLock() {
		return apperr.New("INSTANCE_BUSY", "实例正在执行其他操作")
	}
	defer current.op.Unlock()
	if err := deploymentLockError(current); err != nil {
		return err
	}
	return m.stopLocked(current)
}

func (m *Manager) stopLocked(current *instance) error {
	return m.stopProcessLocked(current, false)
}

// The transport closing is not proof of process exit. If it closes mid-stop,
// reconcile with sessiond and retry on the replacement connection.
func (m *Manager) stopProcessLocked(current *instance, force bool) error {
	current.mu.Lock()
	current.pendingAutoStart = false
	current.expectedExit = true
	timeout := time.Duration(current.cfg.Process.StopTimeoutSeconds) * time.Second
	current.mu.Unlock()
	deadline := time.Now().Add(timeout)
	if force {
		deadline = time.Now().Add(10 * time.Second)
	}
	for {
		current.mu.Lock()
		if current.session == nil && (current.state == StateRecovering || current.pid > 0) {
			current.mu.Unlock()
			if err := m.recoverLocked(current); err != nil {
				m.deferRecovery(current, err)
				return apperr.Wrap("PROCESS_STOP_FAILED", "无法核实游戏进程已退出，保留服务器配置", err)
			}
			current.mu.Lock()
		}
		client := current.session
		if client == nil {
			if !current.state.Inactive() || current.pid > 0 {
				current.mu.Unlock()
				return apperr.New("INSTANCE_BUSY", "无法确认游戏进程已停止")
			}
			current.state, current.lastError = StateStopped, ""
			current.mu.Unlock()
			m.publishState(current)
			return nil
		}
		current.state, current.expectedExit = StateStopping, true
		stopCommand, encoding := current.cfg.Process.StopCommand, current.runtimeEncoding
		current.mu.Unlock()
		m.publishState(current)

		if force {
			if !time.Now().Before(deadline) {
				return apperr.New("PROCESS_STOP_FAILED", "等待游戏进程退出超时，保留服务器配置")
			}
			// Use the independent manager connection even when the process
			// has stopped consuming stdin on the interactive connection.
			_, err := m.callSessionManager(sessionproto.Frame{Type: sessionproto.TypeSessionKill, Instance: client.hello.Instance, Session: client.hello.Session})
			if err != nil {
				_ = client.signal("kill")
			}
		} else {
			payload, err := encodeConsoleInput(encoding, stopCommand+"\n")
			if client.hello.InputUnavailable {
				err = client.signal("stop")
			} else if err == nil {
				err = client.writeStdin(payload)
			}
			if err != nil {
				current.addConsole("system", fmt.Sprintf("stop command failed: %v", err))
			}
		}
		timer := time.NewTimer(time.Until(deadline))
		select {
		case <-client.Done():
			timer.Stop()
			// The background waiter may not have updated the state yet.
			// Finalization checks the connection identity and is idempotent.
			m.waitSession(current, client)
			if client.Detached() {
				return apperr.New("PROCESS_STOP_FAILED", "控制连接已移交，未确认停服")
			}
			if client.exitConfirmed() {
				return nil
			}
		case <-timer.C:
			if force {
				return apperr.New("PROCESS_STOP_FAILED", "等待游戏进程退出超时，保留服务器配置")
			}
			current.addConsole("system", "stop timeout reached, killing process tree")
			force = true
			deadline = time.Now().Add(10 * time.Second)
		}
	}
}

func (m *Manager) Kill(instanceID string) error {
	current, err := m.lookup(instanceID)
	if err != nil {
		return err
	}
	if !current.op.TryLock() {
		return apperr.New("INSTANCE_BUSY", "实例正在执行其他操作")
	}
	defer current.op.Unlock()
	if err := deploymentLockError(current); err != nil {
		return err
	}
	return m.stopProcessLocked(current, true)
}

func (m *Manager) Restart(instanceID string) error {
	current, err := m.lookup(instanceID)
	if err != nil {
		return err
	}
	if !current.op.TryLock() {
		return apperr.New("INSTANCE_BUSY", "实例正在执行其他操作")
	}
	defer current.op.Unlock()
	if err := deploymentLockError(current); err != nil {
		return err
	}
	if err := m.stopLocked(current); err != nil {
		return err
	}
	return m.startLocked(current)
}

func (m *Manager) Command(instanceID, command string) error {
	if command == "" {
		return apperr.New("INVALID_COMMAND", "控制台命令不能为空")
	}
	if len(command) > 8192 || strings.ContainsAny(command, "\x00\r\n") {
		return apperr.New("INVALID_COMMAND", "控制台命令包含非法字符或超过长度限制")
	}
	current, err := m.lookup(instanceID)
	if err != nil {
		return err
	}
	current.mu.Lock()
	defer current.mu.Unlock()
	if current.deploymentLocked || current.deleting {
		return apperr.New("INSTANCE_BUSY", "实例正在部署或删除")
	}
	if current.session != nil && current.session.hello.InputUnavailable {
		return apperr.New("INVALID_STATE", "接管的进程没有可用的标准输入，请重启后再发送命令")
	}
	if current.state != StateRunning || current.session == nil {
		return apperr.New("INVALID_STATE", "实例当前未运行")
	}
	encoded, err := encodeConsoleInput(current.runtimeEncoding, command+"\n")
	if err != nil {
		return apperr.Wrap("PROCESS_INPUT_FAILED", "控制台命令写入失败", err)
	}
	if err := current.session.writeStdin(encoded); err != nil {
		return apperr.Wrap("PROCESS_INPUT_FAILED", "控制台命令写入失败", err)
	}
	return nil
}

func (m *Manager) StartAuto() {
	m.mu.RLock()
	ids := make([]string, 0)
	for id, current := range m.instances {
		current.mu.RLock()
		autoStart := current.cfg.Process.AutoStart
		current.mu.RUnlock()
		if autoStart {
			ids = append(ids, id)
		}
	}
	m.mu.RUnlock()
	sort.Strings(ids)
	for _, id := range ids {
		if err := m.Start(id); err != nil {
			if current, lookupErr := m.lookup(id); lookupErr == nil {
				current.mu.Lock()
				if current.state == StateRecovering && !current.deleting {
					current.pendingAutoStart = true
				}
				current.mu.Unlock()
				current.addConsole("system", fmt.Sprintf("automatic start failed: %v", err))
			}
		}
	}
}

func (m *Manager) Shutdown(ctx context.Context) error {
	_ = ctx
	m.DetachRunningSessions()
	return nil
}
