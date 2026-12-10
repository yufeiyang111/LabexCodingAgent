package main

import (
	"errors"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/desktop"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/tray"
)

// onConnectionState 把 Channel 的权威连接态同步到 IPC 状态投影。
func (s *desktopService) onConnectionState(state, detail string) {
	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		return
	}
	s.status.ConnectionState = state
	// 连接层重试说明是网络/服务端问题，不是凭据库问题：
	// 只要通道还能重连，就不该把错误码留给状态页。
	s.status.ErrorCode = ""
	s.status.ErrorMessage = ""
	hub := s.hub
	s.mu.Unlock()

	// 连上之后刷新一次只读投影：materialize 时的刷新可能早于握手，
	// 那时投影尚未看到「已配对」的设备身份。
	if hub != nil && state == device.StateConnected {
		hub.RefreshFromSources()
	}
}

// onChannelFatal 处理 Channel 不可恢复退出（吊销 / 协议不兼容）。
//
// rt 是回调所属的运行时：只有它仍然是当前运行时，才允许改写状态与释放资源。
// 旧运行时的回调可能在 re-pair / unpair 之后迟到，必须被丢弃，否则会误清理
// 新运行时或把 unpaired 覆盖成 error。
//
// revoked 与 protocol 都是终态：同一份凭据不得再由 supervisor 重建 Channel。
// 只有凭据身份真的改变（CLI 重新配对）才允许再次尝试。
func (s *desktopService) onChannelFatal(rt *pairedRuntime, channelErr error) {
	statusErr := mapChannelFatal(channelErr)

	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		return
	}
	if rt == nil || s.runtime != rt {
		// 迟到的旧回调：属于已经被替换或已收尾的运行时，直接丢弃。
		s.mu.Unlock()
		return
	}
	s.runtime = nil
	s.fatalWg.Add(1)
	defer s.fatalWg.Done()
	firstOccurrence := s.lastErrorCode != statusErr.code
	hook := s.beforeFatalHook
	s.phase = servicePhaseTerminal
	s.terminalIdentity = identityOf(rt.credentials)
	s.lastErrorCode = statusErr.code
	s.status.ErrorCode = statusErr.code
	s.status.ErrorMessage = statusErr.userMessage()
	s.status.ConnectionState = tray.ConnectionStateError
	revoked := errors.Is(channelErr, device.ErrDeviceRevoked)
	if revoked {
		// 吊销是确定的终态事实：凭据确实不能再用。
		s.status.Paired = true
		s.status.PairedKnown = true
	}
	hub := s.hub
	credentials := rt.credentials
	s.mu.Unlock()

	if firstOccurrence {
		logStatusError("设备通道退出", channelErr)
	}
	if hook != nil {
		// 测试用 barrier：验证「callback 完成」确实早于目录锁释放。
		hook()
	}

	// Channel 已自行退出，这里不能等 channelDone（会自锁）：先标记收尾并等在途对账，
	// 再在 s.mu 锁下原子决定「正常运行时立刻放锁」还是「关机中留到 HTTP/IPC 关闭后释放」。
	rt.markClosing()
	rt.drainReconcile()
	s.releaseOrDeferRuntime(rt)

	if revoked {
		// 只清除「被吊销的那份凭据」。CLI 可能已经重新配对写入了新凭据，
		// 因此必须在凭据库锁内比较后删除，不能先 Load 再 Clear。
		s.clearRevokedCredentials(credentials)
	}

	if hub != nil {
		// 让只读页面立刻看到终态，而不是继续显示旧的 connected。
		hub.SetConnectionState(tray.ConnectionStateError, statusErr.userMessage(), 0, nil)
		hub.RefreshFromSources()
	}
}

// clearRevokedCredentials 清除被吊销的凭据，并在失败时如实投影。
func (s *desktopService) clearRevokedCredentials(revoked device.Credentials) {
	cleared, err := s.store.ClearIfMatches(revoked)
	if err == nil {
		if !cleared {
			// 清理期间 CLI 已写入新凭据：不要碰它，让下一轮 supervisor 采用。
			return
		}
		s.mu.Lock()
		s.status.Paired = false
		s.status.PairedKnown = true
		s.mu.Unlock()
		return
	}

	// keyring 清除失败：既不能说「已配对」可用，也不能说成「未配对」。
	// 保持准确事实并显示终态错误。
	logStatusError("清除被吊销的凭据失败", err)
	s.mu.Lock()
	s.status.Paired = true
	s.status.PairedKnown = true
	s.status.ErrorCode = desktop.StatusErrorCredentialStore
	s.status.ErrorMessage = "设备已被吊销，但清除本地凭据失败，请检查系统凭据库"
	s.mu.Unlock()
}

// dropToUnpaired 回到未配对态：先收尾运行时（等在途写盘），再改投影。
//
// 不能用「phase 已经是 unpaired」作为提前返回条件：初始 phase 的零值就是
// unpaired，但那时的投影还是 unknown（还没成功读过凭据）。提前返回会让
// PairedKnown 永远停在 false，把「已确认未配对」错误地报成「状态未知」。
func (s *desktopService) dropToUnpaired() {
	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		return
	}
	if s.keepRevokedTerminalLocked() {
		s.mu.Unlock()
		return
	}
	alreadyUnpaired := s.phase == servicePhaseUnpaired && s.runtime == nil &&
		s.status.ErrorCode == "" && s.status.PairedKnown && !s.status.Paired
	s.mu.Unlock()
	if alreadyUnpaired {
		return
	}

	s.closeRuntime()

	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		return
	}
	if s.keepRevokedTerminalLocked() {
		s.mu.Unlock()
		return
	}
	s.phase = servicePhaseUnpaired
	s.terminalIdentity = credentialIdentity{}
	s.lastErrorCode = ""
	s.status.Paired = false
	// 这是明确读到「没有凭据」，所以配对状态是已知的。
	s.status.PairedKnown = true
	s.status.CredentialRefreshFailed = false
	s.status.ConnectionState = tray.ConnectionStateUnpaired
	s.status.ErrorCode = ""
	s.status.ErrorMessage = ""
	hub := s.hub
	s.mu.Unlock()

	if hub != nil {
		hub.RefreshFromSources()
	}
}

// keepRevokedTerminalLocked 在被吊销凭据已由服务自动清除、尚未重配对新身份或
// 重启时保持吊销终态提示，避免下一轮读到 ErrNoCredentials 时抹掉错误说明。
// 调用方必须持有 s.mu。
func (s *desktopService) keepRevokedTerminalLocked() bool {
	if s.phase != servicePhaseTerminal ||
		s.terminalIdentity == (credentialIdentity{}) ||
		s.status.ErrorCode != desktop.StatusErrorRevoked {
		return false
	}
	s.status.Paired = false
	s.status.PairedKnown = true
	s.status.CredentialRefreshFailed = false
	return true
}

// setError 记录一个可恢复错误，保持 IPC 与状态可用。
//
// Paired 反映「凭据是否可读」，不能因为一次读取失败就抹掉已确认的事实：
//   - 已经确认过配对（PairedKnown）时，沿用最近已知的 Paired；
//   - 从未成功读过凭据时，Paired=false 且 PairedKnown=false 表示「未知」，
//     不是「未配对」。
func (s *desktopService) setError(statusErr *serviceStatusError) {
	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		return
	}
	firstOccurrence := s.lastErrorCode != statusErr.code
	s.phase = servicePhaseError
	s.terminalIdentity = credentialIdentity{}
	s.status.ErrorCode = statusErr.code
	s.status.ErrorMessage = statusErr.userMessage()
	s.status.ConnectionState = tray.ConnectionStateError
	if statusErr.code == desktop.StatusErrorCredentialStore {
		// 凭据库不可用：Paired 保持最近已知值，并标记本轮刷新失败。
		s.status.CredentialRefreshFailed = true
	} else {
		// 其余错误都发生在已成功读到凭据之后，配对事实是确定的。
		s.status.Paired = true
		s.status.PairedKnown = true
		s.status.CredentialRefreshFailed = false
	}
	s.lastErrorCode = statusErr.code
	hub := s.hub
	message := statusErr.userMessage()
	s.mu.Unlock()

	// 同一错误持续存在时只记一次日志，避免每轮轮询刷屏。
	if firstOccurrence {
		logStatusError("service 进入可恢复错误态", statusErr)
	}
	if hub != nil {
		hub.SetConnectionState(tray.ConnectionStateError, message, 0, nil)
	}
}

// closeRuntime 收尾并清空当前运行时；可重复调用。
//
// 正常运行时在 Channel 与对账收尾后立刻释放目录锁；若在收尾途中进入关机流程，
// 目录锁保留到 HTTP/IPC 关闭后的 releaseLocks 统一释放。
func (s *desktopService) closeRuntime() {
	s.mu.Lock()
	rt := s.runtime
	s.runtime = nil
	s.mu.Unlock()
	if rt == nil {
		return
	}
	rt.markClosing()
	rt.stopChannel()
	s.releaseOrDeferRuntime(rt)
}

// deferRuntimeLocked 把待关机统一放锁的运行时加入 drainedRuntimes（调用方须持 s.mu）。
func (s *desktopService) deferRuntimeLocked(rt *pairedRuntime) {
	if rt == nil {
		return
	}
	for _, existing := range s.drainedRuntimes {
		if existing == rt {
			return
		}
	}
	s.drainedRuntimes = append(s.drainedRuntimes, rt)
}

// releaseOrDeferRuntime 在 s.mu 保护下决定工作区锁的释放时机：
// 未进入关机时立刻释放（保证取消配对或 fatal 后及时放锁）；一旦 s.stopping
// 已置位，则转交 drainedRuntimes，留到 HTTP/IPC 关闭后的 releaseLocks 释放。
func (s *desktopService) releaseOrDeferRuntime(rt *pairedRuntime) {
	if rt == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping {
		s.deferRuntimeLocked(rt)
		return
	}
	rt.unlockDirs()
}

// stopAccepting 同步禁止新的同步工作、新的只读 UI 请求并取消 supervisor。
//
// 它不等待后台 goroutine、不关闭 HTTP/IPC、也不释放目录锁，因此可在写回
// IPC Shutdown 响应前调用而不会截断连接。可安全重复调用。
func (s *desktopService) stopAccepting() {
	_ = s.tryStopAccepting()
}

func (s *desktopService) tryStopAccepting() bool {
	s.mu.Lock()
	first := !s.stopping
	s.stopping = true
	cancel := s.supervisorCancel
	hub := s.hub
	sessions := s.sessions
	s.mu.Unlock()
	if !first {
		return false
	}
	if cancel != nil {
		cancel()
	}
	// 拒绝新的只读 UI 请求并立即撤销所有已颁发 bootstrap 与 session。
	if hub != nil {
		hub.SetAcceptingRequests(false)
	}
	if sessions != nil {
		sessions.Close()
	}
	return true
}

// drain 按 §5.1 顺序排空运行时，但不释放目录锁：
// 停止接纳新工作 → join supervisor → 取消并等待 Channel（含消息处理、
// SyncRunner.Detach、在途 fatal 回调与对账）→ 等在途同步/写盘收尾。
//
// HTTP/IPC 的关闭与目录锁释放由调用方在 drain 返回之后按序执行。
// 重复与并发调用安全，且后续调用会等到第一次排空真正完成才返回。
func (s *desktopService) drain() {
	s.stopAccepting()

	s.drainOnce.Do(func() {
		defer close(s.drainDone)

		// 取消之后仍要 join：已开始的轮次不受 ctx 取消影响，必须等它跑完。
		<-s.superviseDone

		s.mu.Lock()
		rt := s.runtime
		s.runtime = nil
		if rt != nil {
			s.deferRuntimeLocked(rt)
		}
		s.mu.Unlock()

		if rt != nil {
			rt.markClosing()
			rt.stopChannel()
		}
		s.fatalWg.Wait()
		s.workWg.Wait()
	})
	<-s.drainDone
}

// releaseLocks 在 drain 与 HTTP/IPC 关闭完成后释放 workspace 目录锁。
//
// 可安全重复调用；若此前尚未 drain 会先完成 drain，避免先放锁再等写盘。
func (s *desktopService) releaseLocks() {
	s.drain()
	s.releaseOnce.Do(func() {
		s.mu.Lock()
		rts := s.drainedRuntimes
		s.drainedRuntimes = nil
		s.mu.Unlock()
		for _, rt := range rts {
			rt.releaseDirLocks()
		}
	})
}

// trackWork 登记一段在途同步工作；service 正在退出时拒绝登记。
func (s *desktopService) trackWork() (func(), bool) {
	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		return nil, false
	}
	s.workWg.Add(1)
	s.mu.Unlock()
	return func() { s.workWg.Done() }, true
}

// trackWorkAllowed 报告当前是否仍接受新的同步工作。
func (s *desktopService) trackWorkAllowed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.stopping
}

// currentPID 返回当前进程 ID，供状态投影使用。
func currentPID() int { return osGetpid() }
