package main

import (
	"errors"
	"sync"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/desktop"
)

type hostStage uint8

const (
	hostStageWaitBootstrap hostStage = iota
	hostStageNavigatingBlank
	hostStageRegisteringScript
	hostStageUI
	hostStageFailed
)

type hostController struct {
	navigate     func(target string)
	initOnce     func(script string, onReady func(error))
	openExternal func(target string) error
	destroy      func()
	reportError  func(code, message string)
}

type hostSessionState struct {
	mu            sync.Mutex
	ctrl          hostController
	stage         hostStage
	blankStarted  bool
	uiOrigin      string
	uiURL         string
	pendingScript string
}

func newHostSessionState(ctrl hostController) *hostSessionState {
	return &hostSessionState{ctrl: ctrl, stage: hostStageWaitBootstrap}
}

func (s *hostSessionState) startBootstrap(origin, uiURL, token string) error {
	if err := desktop.ValidateBootstrapTarget(uiURL, origin); err != nil {
		return err
	}
	script, err := desktop.BuildBootstrapScript(origin, token)
	if err != nil {
		return err
	}
	cleanOrigin, err := desktop.ParseLoopbackUIOrigin(origin)
	if err != nil {
		script = ""
		return err
	}

	s.mu.Lock()
	if s.stage != hostStageWaitBootstrap {
		s.mu.Unlock()
		script = ""
		return errors.New("bootstrap already consumed by this UI host")
	}
	s.uiOrigin = cleanOrigin
	s.uiURL = uiURL
	s.pendingScript = script
	s.stage = hostStageNavigatingBlank
	s.blankStarted = false
	navigate := s.ctrl.navigate
	s.mu.Unlock()

	script = ""
	if navigate != nil {
		navigate("about:blank")
	}
	return nil
}

func (s *hostSessionState) onNavigationStarting(rawURI string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stage == hostStageWaitBootstrap || s.stage == hostStageFailed {
		return false
	}
	allowBlank := s.stage == hostStageNavigatingBlank
	if desktop.ClassifyUINavigation(rawURI, s.uiOrigin, allowBlank) != desktop.UINavigationAllow {
		return false
	}
	if rawURI == "about:blank" && allowBlank {
		s.blankStarted = true
	}
	return true
}

func (s *hostSessionState) onNavigationCompleted(_ string, success bool) {
	s.mu.Lock()
	if s.stage != hostStageNavigatingBlank || !s.blankStarted {
		s.mu.Unlock()
		return
	}
	s.stage = hostStageRegisteringScript
	s.blankStarted = false
	script := s.pendingScript
	s.pendingScript = ""
	uiURL := s.uiURL
	ctrl := s.ctrl
	s.mu.Unlock()

	if !success {
		s.failAndDestroy(ctrl, "blank_navigation_failed", "WebView2 初始化空白页失败")
		script = ""
		return
	}
	if ctrl.initOnce == nil {
		s.failAndDestroy(ctrl, "bootstrap_script_failed", "InitOnce callback is not configured")
		script = ""
		return
	}
	ctrl.initOnce(script, func(regErr error) {
		if regErr != nil {
			s.failAndDestroy(ctrl, "bootstrap_script_failed", "注册一次性注入脚本失败："+regErr.Error())
			return
		}
		s.mu.Lock()
		if s.stage != hostStageRegisteringScript {
			s.mu.Unlock()
			return
		}
		s.stage = hostStageUI
		s.mu.Unlock()
		if ctrl.navigate != nil {
			ctrl.navigate(uiURL)
		}
	})
	script = ""
}

func (s *hostSessionState) failAndDestroy(ctrl hostController, code, message string) {
	s.mu.Lock()
	s.stage = hostStageFailed
	s.pendingScript = ""
	s.mu.Unlock()
	if ctrl.reportError != nil {
		ctrl.reportError(code, message)
	}
	if ctrl.destroy != nil {
		ctrl.destroy()
	}
}

func (s *hostSessionState) onNewWindowRequested(rawURI string, userInitiated bool) bool {
	s.mu.Lock()
	origin := s.uiOrigin
	stage := s.stage
	ctrl := s.ctrl
	s.mu.Unlock()

	if stage != hostStageUI {
		return true
	}
	switch desktop.ClassifyUINewWindow(rawURI, origin, userInitiated) {
	case desktop.UINewWindowExternal:
		if ctrl.openExternal != nil {
			_ = ctrl.openExternal(rawURI)
		}
	case desktop.UINewWindowCurrent:
		if ctrl.navigate != nil {
			ctrl.navigate(rawURI)
		}
	}
	// 始终返回 true 标记已处理，避免 WebView2 自行创建第二个未受控窗口。
	return true
}
