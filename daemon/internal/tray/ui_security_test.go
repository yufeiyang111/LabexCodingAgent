package tray

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// TestSecurityHeadersKeepScriptsLockedAndAllowMonacoStyles 钉死本机 UI 的响应头契约。
//
// 脚本必须继续锁在 'self'：没有 script-src 放宽、没有 eval、没有外联主机。
// style-src 放行 'unsafe-inline' 是 Monaco 的硬要求：它的主题服务在运行时创建
// <style> 元素写入 token 颜色（standaloneThemeService 用 style.textContent），
// CSP 拦掉它就没有语法高亮——实机验证过。
func TestSecurityHeadersKeepScriptsLockedAndAllowMonacoStyles(t *testing.T) {
	rec := httptest.NewRecorder()
	applySecurityHeaders(rec)

	csp := rec.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "default-src 'self'") {
		t.Fatalf("CSP 必须保留 default-src 'self'：%q", csp)
	}
	if !strings.Contains(csp, "style-src 'self' 'unsafe-inline'") {
		t.Fatalf("CSP 必须放行 Monaco 运行时注入的主题样式：%q", csp)
	}
	for _, forbidden := range []string{"script-src", "unsafe-eval", "http://", "https://", "*", "data:"} {
		if strings.Contains(csp, forbidden) {
			t.Fatalf("CSP 不得出现 %q：%q", forbidden, csp)
		}
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("缺少 Cache-Control: no-store：%v", rec.Header())
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("缺少 X-Content-Type-Options: nosniff：%v", rec.Header())
	}
}
