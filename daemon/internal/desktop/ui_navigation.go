package desktop

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// UINavigationAction 表示本地 UI 宿主导航拦截判定结果。
type UINavigationAction uint8

const (
	UINavigationCancel UINavigationAction = iota
	UINavigationAllow
)

// UINewWindowAction 表示本地 UI 宿主新窗口（popup）请求处理方式。
type UINewWindowAction uint8

const (
	UINewWindowCancel UINewWindowAction = iota
	UINewWindowCurrent
	UINewWindowExternal
)

// ClassifyUINavigation 仅放行精确匹配的本机 UI Origin（及初始化阶段允许的 about:blank）。
func ClassifyUINavigation(rawURI, uiOrigin string, allowInitialBlank bool) UINavigationAction {
	if rawURI == "about:blank" && allowInitialBlank {
		return UINavigationAllow
	}
	origin, err := ParseLoopbackUIOrigin(uiOrigin)
	if err != nil {
		return UINavigationCancel
	}
	u, err := url.Parse(rawURI)
	if err != nil || u.User != nil || u.Opaque != "" || u.Scheme != "http" {
		return UINavigationCancel
	}
	if u.Host == "" || u.RawQuery != "" || strings.ContainsAny(rawURI, "\r\n\x00") {
		return UINavigationCancel
	}
	if CanonicalUIOrigin(u) != origin {
		return UINavigationCancel
	}
	return UINavigationAllow
}

// ClassifyUINewWindow 严格处理弹窗请求：仅用户显式点击的安全 HTTP(S) 外链交由系统浏览器打开，
// 同源链接留在当前窗口（同样需用户触发），其余一律拒绝并在 WebView 内标记已处理。
func ClassifyUINewWindow(rawURI, uiOrigin string, userInitiated bool) UINewWindowAction {
	if !userInitiated {
		return UINewWindowCancel
	}
	if ClassifyUINavigation(rawURI, uiOrigin, false) == UINavigationAllow {
		return UINewWindowCurrent
	}
	u, err := url.Parse(rawURI)
	if err != nil || u.User != nil || u.Opaque != "" || u.Hostname() == "" || strings.ContainsAny(rawURI, "\r\n\x00") {
		return UINewWindowCancel
	}
	if (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" {
		return UINewWindowExternal
	}
	return UINewWindowCancel
}

// ParseLoopbackUIOrigin 解析并规范化精确的本机 UI Origin（仅 http://127.0.0.1:<port>）。
func ParseLoopbackUIOrigin(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.User != nil || u.Hostname() != "127.0.0.1" || u.Port() == "" {
		return "", errors.New("invalid loopback UI origin")
	}
	if u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" || strings.ContainsAny(raw, "\r\n\x00") {
		return "", errors.New("invalid loopback UI origin")
	}
	return CanonicalUIOrigin(u), nil
}

// CanonicalUIOrigin 返回 scheme://host 形式的源字符串。
func CanonicalUIOrigin(u *url.URL) string {
	return u.Scheme + "://" + u.Host
}

// ValidateBootstrapTarget 校验 host 收到的 UI 目标 URL 与精确 origin 是否合法且一致。
func ValidateBootstrapTarget(rawURL, uiOrigin string) error {
	origin, err := ParseLoopbackUIOrigin(uiOrigin)
	if err != nil {
		return err
	}
	if ClassifyUINavigation(rawURL, origin, false) != UINavigationAllow {
		return errors.New("bootstrap UI URL does not match loopback origin")
	}
	return nil
}

// BuildBootstrapScript 构造先校验精确 location.origin 再注入一次性全局对象的 pre-document JS。
func BuildBootstrapScript(uiOrigin, token string) (string, error) {
	origin, err := ParseLoopbackUIOrigin(uiOrigin)
	if err != nil {
		return "", err
	}
	if token == "" || strings.ContainsAny(token, " \t\r\n\x00") {
		return "", errors.New("invalid bootstrap token")
	}
	originJSON, err := json.Marshal(origin)
	if err != nil {
		return "", err
	}
	tokenJSON, err := json.Marshal(token)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(`(function(){
  var expectedOrigin = %s;
  var token = %s;
  if (!window.location || window.location.origin !== expectedOrigin) {
    token = "";
    try { delete window.__LABEX_UI_BOOTSTRAP__; } catch (_) {}
    return;
  }
  window.__LABEX_UI_BOOTSTRAP__ = { origin: expectedOrigin, token: token };
  token = "";
})();`, string(originJSON), string(tokenJSON)), nil
}
