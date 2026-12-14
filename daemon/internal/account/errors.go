package account

import (
	"fmt"
	"net/http"
	"strings"
)

func mapEnvelopeError(httpStatus int, env apiEnvelope, isVerify bool) error {
	if httpStatus == http.StatusTooManyRequests || env.Code == backendCodeRateLimited {
		return &AuthError{
			StatusCode: http.StatusTooManyRequests,
			Code:       "account_rate_limited",
			Message:    safeUserMessage(env.Message, "操作过于频繁，请稍后再试"),
		}
	}
	if httpStatus == http.StatusServiceUnavailable || env.Code == backendCodeRedisUnavailable || httpStatus >= 500 {
		return &AuthError{
			StatusCode: http.StatusServiceUnavailable,
			Code:       "account_server_unavailable",
			Message:    safeUserMessage(env.Message, "云端认证服务暂不可用，请稍后重试"),
			cause:      ErrServerUnavailable,
		}
	}
	if httpStatus != http.StatusOK && env.Code == backendCodeOK {
		if isVerify && (httpStatus == http.StatusUnauthorized || httpStatus == http.StatusForbidden) {
			return &AuthError{
				StatusCode: http.StatusBadRequest,
				Code:       "account_session_expired",
				Message:    "登录已失效，请重新登录",
				cause:      ErrSessionExpired,
			}
		}
		return &AuthError{
			StatusCode: http.StatusBadGateway,
			Code:       "account_server_unavailable",
			Message:    fmt.Sprintf("云端认证返回异常状态（HTTP %d）", httpStatus),
			cause:      ErrServerUnavailable,
		}
	}
	if env.Code == backendCodeOK {
		return nil
	}

	switch env.Code {
	case backendCodeCaptchaRequired:
		return &AuthError{
			StatusCode:      http.StatusUnprocessableEntity,
			Code:            "account_captcha_required",
			Message:         safeUserMessage(env.Message, "请先完成图形验证码"),
			CaptchaRequired: true,
		}
	case backendCodeCaptchaInvalid:
		return &AuthError{
			StatusCode:      http.StatusUnprocessableEntity,
			Code:            "account_captcha_invalid",
			Message:         safeUserMessage(env.Message, "图形验证码无效或已过期"),
			CaptchaRequired: true,
		}
	case backendCodeInvalidCredentials:
		if isVerify {
			return &AuthError{
				StatusCode: http.StatusBadRequest,
				Code:       "account_session_expired",
				Message:    "登录已失效，请重新登录",
				cause:      ErrSessionExpired,
			}
		}
		return &AuthError{
			StatusCode: http.StatusBadRequest,
			Code:       "account_invalid_credentials",
			Message:    safeUserMessage(env.Message, "用户名或密码错误"),
		}
	case backendCodeUsernameExists:
		return &AuthError{
			StatusCode: http.StatusConflict,
			Code:       "account_username_exists",
			Message:    safeUserMessage(env.Message, "用户名已被注册"),
		}
	case backendCodeEmailExists:
		return &AuthError{
			StatusCode: http.StatusConflict,
			Code:       "account_email_exists",
			Message:    safeUserMessage(env.Message, "邮箱已被注册"),
		}
	case backendCodeRegistrationDisabled:
		return &AuthError{
			StatusCode: http.StatusForbidden,
			Code:       "account_registration_disabled",
			Message:    safeUserMessage(env.Message, "云端暂未开放直接注册"),
		}
	case backendCodeOAuthNotConfigured:
		return &AuthError{
			StatusCode: http.StatusBadRequest,
			Code:       "account_oauth_not_configured",
			Message:    safeUserMessage(env.Message, "该第三方登录方式暂未配置"),
		}
	case backendCodeOAuthStateInvalid:
		return &AuthError{
			StatusCode: http.StatusBadRequest,
			Code:       "account_oauth_state_invalid",
			Message:    safeUserMessage(env.Message, "第三方授权状态已过期，请重新发起"),
		}
	case backendCodeOAuthCodeInvalid:
		return &AuthError{
			StatusCode: http.StatusBadRequest,
			Code:       "account_oauth_code_invalid",
			Message:    safeUserMessage(env.Message, "第三方登录凭证无效或已过期，请重试"),
		}
	case backendCodeOAuthAccountNotBound:
		return &AuthError{
			StatusCode: http.StatusConflict,
			Code:       "account_oauth_not_bound",
			Message:    safeUserMessage(env.Message, "该第三方账号尚未绑定平台账号，请先用账密登录后在网页端绑定"),
		}
	case backendCodeInviteCodeInvalid, backendCodeValidationFailed:
		if isVerify && env.Code == backendCodeValidationFailed {
			return &AuthError{
				StatusCode: http.StatusBadRequest,
				Code:       "account_session_expired",
				Message:    "账号状态已失效，请重新登录",
				cause:      ErrSessionExpired,
			}
		}
		return &AuthError{
			StatusCode: http.StatusBadRequest,
			Code:       "account_validation_failed",
			Message:    safeUserMessage(env.Message, "请求参数无效，请检查输入"),
		}
	default:
		return &AuthError{
			StatusCode: http.StatusBadRequest,
			Code:       "account_auth_failed",
			Message:    safeUserMessage(env.Message, "认证请求失败"),
		}
	}
}

func safeUserMessage(raw, fallback string) string {
	clean := strings.TrimSpace(raw)
	clean = strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return -1
		}
		return r
	}, clean)
	if clean == "" {
		return fallback
	}
	runes := []rune(clean)
	if len(runes) > maxUserMessageRunes {
		return string(runes[:maxUserMessageRunes]) + "…"
	}
	return clean
}
