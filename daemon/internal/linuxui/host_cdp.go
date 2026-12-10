package linuxui

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/desktop"
)

func (r *hostRuntime) initializeMainPage(ctx context.Context) error {
	initCtx, cancel := context.WithTimeout(ctx, defaultCallTimeout)
	defer cancel()

	_ = r.cdp.Call(initCtx, "", "Target.setDiscoverTargets", map[string]any{"discover": true}, nil)

	targetID, err := r.waitMainPageTarget(initCtx)
	if err != nil {
		return &PreflightError{Code: ErrCodeBrowserLaunchFailed, Message: err.Error(), Cause: err}
	}
	r.mainTargetID = targetID

	var attachResp struct {
		SessionID string `json:"sessionId"`
	}
	if err := r.cdp.Call(initCtx, "", "Target.attachToTarget", map[string]any{
		"targetId": targetID,
		"flatten":  true,
	}, &attachResp); err != nil || attachResp.SessionID == "" {
		return fmt.Errorf("attach main browser page: %w", err)
	}
	r.mainSessionID = attachResp.SessionID

	if err := r.cdp.Call(initCtx, r.mainSessionID, "Page.enable", nil, nil); err != nil {
		return fmt.Errorf("enable Page domain: %w", err)
	}
	if err := r.cdp.Call(initCtx, r.mainSessionID, "Fetch.enable", map[string]any{
		"patterns": []map[string]any{
			{"requestStage": "Request", "resourceType": "Document"},
		},
	}, nil); err != nil {
		return fmt.Errorf("enable Fetch Document interception: %w", err)
	}
	return nil
}

func (r *hostRuntime) waitMainPageTarget(ctx context.Context) (string, error) {
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()

	for {
		var out struct {
			TargetInfos []struct {
				TargetID string `json:"targetId"`
				Type     string `json:"type"`
			} `json:"targetInfos"`
		}
		if err := r.cdp.Call(ctx, "", "Target.getTargets", nil, &out); err == nil {
			for _, info := range out.TargetInfos {
				if info.Type == "page" && info.TargetID != "" {
					return info.TargetID, nil
				}
			}
		}
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("no Chromium app page target created: %w", ctx.Err())
		case <-r.sess.Done():
			return "", errBrowserExitedEarly
		case <-ticker.C:
		}
	}
}

func (r *hostRuntime) activateWindow(ctx context.Context) {
	callCtx, cancel := context.WithTimeout(ctx, defaultCallTimeout)
	defer cancel()

	var win struct {
		WindowID int `json:"windowId"`
		Bounds   struct {
			WindowState string `json:"windowState"`
		} `json:"bounds"`
	}
	if err := r.cdp.Call(callCtx, "", "Browser.getWindowForTarget", map[string]any{
		"targetId": r.mainTargetID,
	}, &win); err == nil && win.WindowID != 0 && win.Bounds.WindowState == "minimized" {
		_ = r.cdp.Call(callCtx, "", "Browser.setWindowBounds", map[string]any{
			"windowId": win.WindowID,
			"bounds":   map[string]any{"windowState": "normal"},
		}, nil)
	}
	if err := r.cdp.Call(callCtx, "", "Target.activateTarget", map[string]any{
		"targetId": r.mainTargetID,
	}, nil); err != nil {
		log.Printf("[linuxui] Target.activateTarget failed: %v", err)
	}
}

func (r *hostRuntime) handleCDPEvents(ctx context.Context) {
	for {
		select {
		case ev, ok := <-r.cdp.Events():
			if !ok {
				return
			}
			r.dispatchCDPEvent(ctx, ev)
		case <-r.cdp.Closed():
			return
		case <-ctx.Done():
			return
		}
	}
}

func (r *hostRuntime) dispatchCDPEvent(ctx context.Context, ev CDPEvent) {
	switch ev.Method {
	case "Fetch.requestPaused":
		var payload struct {
			RequestID string `json:"requestId"`
			Request   struct {
				URL string `json:"url"`
			} `json:"request"`
		}
		if json.Unmarshal(ev.Params, &payload) != nil || payload.RequestID == "" {
			return
		}
		action := r.classifyNav(payload.Request.URL)
		callCtx, cancel := context.WithTimeout(ctx, defaultCallTimeout)
		defer cancel()
		if action == desktop.UINavigationAllow {
			_ = r.cdp.Call(callCtx, ev.SessionID, "Fetch.continueRequest", map[string]any{
				"requestId": payload.RequestID,
			}, nil)
		} else {
			_ = r.cdp.Call(callCtx, ev.SessionID, "Fetch.failRequest", map[string]any{
				"requestId":   payload.RequestID,
				"errorReason": "BlockedByClient",
			}, nil)
		}
	case "Page.windowOpen":
		var payload struct {
			URL         string `json:"url"`
			UserGesture bool   `json:"userGesture"`
		}
		if json.Unmarshal(ev.Params, &payload) != nil {
			return
		}
		r.navMu.RLock()
		origin := r.uiOrigin
		r.navMu.RUnlock()
		switch desktop.ClassifyUINewWindow(payload.URL, origin, payload.UserGesture) {
		case desktop.UINewWindowExternal:
			if r.opts.OpenExternal != nil {
				_ = r.opts.OpenExternal(payload.URL)
			}
		case desktop.UINewWindowCurrent:
			callCtx, cancel := context.WithTimeout(ctx, defaultCallTimeout)
			_ = r.cdp.Call(callCtx, r.mainSessionID, "Page.navigate", map[string]any{"url": payload.URL}, nil)
			cancel()
		}
	case "Page.frameNavigated":
		var payload struct {
			Frame struct {
				ParentID string `json:"parentId"`
				URL      string `json:"url"`
			} `json:"frame"`
		}
		if json.Unmarshal(ev.Params, &payload) != nil || payload.Frame.URL == "" {
			return
		}
		if r.classifyNav(payload.Frame.URL) != desktop.UINavigationAllow {
			if payload.Frame.ParentID == "" {
				log.Printf("[linuxui] blocked unexpected non-network top navigation: %q", payload.Frame.URL)
				r.closeOnce.Do(func() { close(r.mainClosed) })
			}
		}
	case "Target.targetCreated":
		var payload struct {
			TargetInfo struct {
				TargetID string `json:"targetId"`
				Type     string `json:"type"`
			} `json:"targetInfo"`
		}
		if json.Unmarshal(ev.Params, &payload) != nil {
			return
		}
		info := payload.TargetInfo
		if info.Type == "page" && info.TargetID != "" && info.TargetID != r.mainTargetID {
			callCtx, cancel := context.WithTimeout(ctx, defaultCallTimeout)
			_ = r.cdp.Call(callCtx, "", "Target.closeTarget", map[string]any{"targetId": info.TargetID}, nil)
			cancel()
		}
	case "Target.targetDestroyed":
		var payload struct {
			TargetID string `json:"targetId"`
		}
		if json.Unmarshal(ev.Params, &payload) == nil && payload.TargetID == r.mainTargetID {
			r.closeOnce.Do(func() { close(r.mainClosed) })
		}
	}
}

func (r *hostRuntime) classifyNav(rawURL string) desktop.UINavigationAction {
	r.navMu.RLock()
	origin := r.uiOrigin
	allowBlank := r.allowBlank
	r.navMu.RUnlock()
	return desktop.ClassifyUINavigation(rawURL, origin, allowBlank)
}
