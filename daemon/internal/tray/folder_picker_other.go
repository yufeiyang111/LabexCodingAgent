//go:build !windows

package tray

import "net/http"

// pickFolder 在非 Windows 平台没有实现：本轮只做 Windows 的原生目录选择器。
//
// 不返回错误以外的任何东西：前端据此隐藏「浏览…」按钮，保留手动输入路径的入口。
func pickFolder() (string, bool, *ActionError) {
	return "", false, &ActionError{
		StatusCode: http.StatusNotImplemented,
		Code:       "unsupported_platform",
		Message:    "当前平台暂不支持系统目录选择器，请手动输入路径",
	}
}
