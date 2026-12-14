// Package account 是 LabexAgent 桌面端登录态与账号凭据的唯一所有者。
//
// 所有账号凭据（JWT token、服务端地址、用户基本信息）仅保存在系统凭据库，
// 服务名与设备凭据保持一致，条目名为 user-session；绝不写入 config.json、
// journal、日志文件或任何面向前端的 HTTP 响应与错误消息。
package account

import (
	"errors"
	"fmt"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
)

const (
	// DefaultServiceName 沿用现有系统凭据库服务名。
	DefaultServiceName = device.DefaultCredentialService
	// DefaultAccountEntry 是账号凭据在系统凭据库中的独立条目名。
	DefaultAccountEntry = "user-session"
	// DefaultCloudServerURL 桌面端默认连接的 LabexAgent 云端服务地址。
	DefaultCloudServerURL = "https://labexagent.123845.xyz"
	// ServerURLEnv 允许开发或私有化环境覆盖默认云端服务地址。
	ServerURLEnv = "LABEX_AGENT_SERVER_URL"

	// DefaultHTTPTimeout 云端认证接口的单次 HTTP 超时。
	DefaultHTTPTimeout = 15 * time.Second
	// maxAuthResponseBytes 限制单次认证响应读取体积，防止异常响应占满内存。
	maxAuthResponseBytes = 2 << 20
	// maxUserMessageRunes 限制回传给界面的后端提示长度，避免异常长文本透传。
	maxUserMessageRunes = 200
)

// 与后端 com.labex.auth.AuthErrorCode 对齐的稳定业务码。
const (
	backendCodeOK                   = 0
	backendCodeInvalidCredentials   = -1001
	backendCodeCaptchaRequired      = -1002
	backendCodeCaptchaInvalid       = -1003
	backendCodeRateLimited          = -1004
	backendCodeUsernameExists       = -1005
	backendCodeEmailExists          = -1006
	backendCodeValidationFailed     = -1007
	backendCodeOAuthNotConfigured   = -1008
	backendCodeOAuthStateInvalid    = -1009
	backendCodeOAuthCodeInvalid     = -1010
	backendCodeRedisUnavailable     = -1013
	backendCodeOAuthAccountNotBound = -1014
	backendCodeRegistrationDisabled = -1020
	backendCodeInviteCodeInvalid    = -1021
)

var (
	// ErrNotLoggedIn 表示系统凭据库中不存在已保存的账号会话。
	ErrNotLoggedIn = errors.New("account not logged in")
	// ErrSessionExpired 表示云端拒绝了已存 token（401 或认证失效），本地凭据已清理。
	ErrSessionExpired = errors.New("account session expired")
	// ErrCredentialStoreUnavailable 表示系统凭据库不可读写。
	ErrCredentialStoreUnavailable = errors.New("system credential store unavailable for account")
	// ErrServerUnavailable 表示云端认证服务不可达或返回服务端异常。
	ErrServerUnavailable = errors.New("account server unavailable")
)

// Session 是写入系统凭据库 user-session 条目的完整登录态。
type Session struct {
	Token       string `json:"token"`
	ServerURL   string `json:"serverUrl"`
	UserID      int64  `json:"userId"`
	Username    string `json:"username"`
	DisplayName string `json:"displayName"`
}

// String 与 GoString 对 Token 脱敏，防止日志或 panic 打印泄露登录凭证。
func (s Session) String() string {
	return fmt.Sprintf("Session{ServerURL:%q, UserID:%d, Username:%q, DisplayName:%q, Token:[REDACTED]}",
		s.ServerURL, s.UserID, s.Username, s.DisplayName)
}

// GoString 与 String 保持同一脱敏实现。
func (s Session) GoString() string { return s.String() }

// UserInfo 对应后端 AuthService.publicUser 返回的脱敏用户信息。
type UserInfo struct {
	UserID      int64  `json:"userId"`
	Username    string `json:"username"`
	DisplayName string `json:"displayName"`
	Email       string `json:"email,omitempty"`
	Role        string `json:"role,omitempty"`
}

// State 是返回给本机 UI 的脱敏账号状态投影（绝不含 Token）。
type State struct {
	LoggedIn        bool   `json:"loggedIn"`
	UserID          int64  `json:"userId,omitempty"`
	Username        string `json:"username,omitempty"`
	DisplayName     string `json:"displayName,omitempty"`
	ServerURL       string `json:"serverUrl,omitempty"`
	ExpiresAt       string `json:"expiresAt,omitempty"`
	LastVerifyError string `json:"lastVerifyError,omitempty"`
}

// LoginInput 对应后端 POST /api/auth/login 的入参。
type LoginInput struct {
	Username    string
	Password    string
	CaptchaID   string
	CaptchaCode string
}

// RegisterInput 对应后端 POST /api/auth/register 与 /api/auth/invite-register 的入参。
type RegisterInput struct {
	Username    string
	Email       string
	DisplayName string
	Password    string
	InviteCode  string
	CaptchaID   string
	CaptchaCode string
}

// AuthConfig 对应后端 GET /api/auth/config 返回的认证能力开关。
type AuthConfig struct {
	InviteCodeEnabled     bool     `json:"inviteCodeEnabled"`
	OAuthProviders        []string `json:"oauthProviders"`
	DesktopOAuthSupported bool     `json:"desktopOAuthSupported"`
}

// CaptchaChallenge 是 GET /api/auth/captcha 返回的图形验证码挑战。
type CaptchaChallenge struct {
	CaptchaID        string `json:"captchaId"`
	ImageDataURL     string `json:"image"`
	ExpiresInSeconds int    `json:"expiresInSeconds"`
}

// AuthError 表示面向 UI 的可归因认证错误；其中 Http StatusCode 避开 401，
// 防止与本机 UI 会话 cookie 失效混淆。
type AuthError struct {
	StatusCode      int
	Code            string
	Message         string
	CaptchaRequired bool
	cause           error
}

// Error 返回已脱敏的面向用户的错误说明。
func (e *AuthError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

// Unwrap 支持 errors.Is 匹配底层哨兵错误。
func (e *AuthError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.cause
}
