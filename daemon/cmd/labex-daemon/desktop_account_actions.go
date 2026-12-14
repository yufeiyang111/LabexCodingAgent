package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strings"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/account"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/desktop"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/tray"
)

func (s *desktopService) verifyAccountOnStartup(ctx context.Context) {
	if s == nil || s.account == nil {
		return
	}
	verifyCtx, cancel := context.WithTimeout(ctx, tray.DefaultAccountActionTimeout)
	defer cancel()
	_, _ = s.account.EnsureVerified(verifyCtx)
}

func (s *desktopService) accountHandlers() *tray.AccountHandlers {
	return &tray.AccountHandlers{
		State:           s.uiAccountState,
		Login:           s.uiAccountLogin,
		Register:        s.uiAccountRegister,
		Logout:          s.uiAccountLogout,
		Captcha:         s.uiAccountCaptcha,
		AuthConfig:      s.uiAccountAuthConfig,
		ResolveServer:   s.resolveAccountServerURL,
		CompleteOAuth:   s.uiAccountCompleteOAuth,
		Projects:        s.uiAccountProjects,
		TransferProject: s.uiAccountProjectTransfer,
	}
}

func (s *desktopService) uiAccountState(ctx context.Context) (tray.AccountStateResult, *tray.ActionError) {
	if !s.trackWorkAllowed() {
		return tray.AccountStateResult{}, stoppingAccountError()
	}
	if s.account == nil {
		return tray.AccountStateResult{}, unavailableAccountError()
	}
	verifyCtx, cancel := context.WithTimeout(ctx, tray.DefaultAccountActionTimeout)
	defer cancel()
	st, _ := s.account.EnsureVerified(verifyCtx)
	return s.toAccountStateResult(st), nil
}

func (s *desktopService) uiAccountLogin(ctx context.Context, req tray.AccountLoginRequest) (tray.AccountStateResult, *tray.ActionError) {
	if !s.trackWorkAllowed() {
		return tray.AccountStateResult{}, stoppingAccountError()
	}
	if s.account == nil {
		return tray.AccountStateResult{}, unavailableAccountError()
	}
	actionCtx, cancel := context.WithTimeout(ctx, tray.DefaultAccountActionTimeout)
	defer cancel()
	st, err := s.account.Login(actionCtx, s.resolveAccountServerURL(req.ServerURL), account.LoginInput{
		Username:    req.Username,
		Password:    req.Password,
		CaptchaID:   req.CaptchaID,
		CaptchaCode: req.CaptchaCode,
	})
	if err != nil {
		return tray.AccountStateResult{}, mapAccountActionError(err, "登录失败，请稍后重试")
	}
	return s.toAccountStateResult(st), nil
}

func (s *desktopService) uiAccountRegister(ctx context.Context, req tray.AccountRegisterRequest) (tray.AccountStateResult, *tray.ActionError) {
	if !s.trackWorkAllowed() {
		return tray.AccountStateResult{}, stoppingAccountError()
	}
	if s.account == nil {
		return tray.AccountStateResult{}, unavailableAccountError()
	}
	actionCtx, cancel := context.WithTimeout(ctx, tray.DefaultAccountActionTimeout)
	defer cancel()
	st, err := s.account.Register(actionCtx, s.resolveAccountServerURL(req.ServerURL), account.RegisterInput{
		Username:    req.Username,
		Email:       req.Email,
		DisplayName: req.DisplayName,
		Password:    req.Password,
		InviteCode:  req.InviteCode,
		CaptchaID:   req.CaptchaID,
		CaptchaCode: req.CaptchaCode,
	})
	if err != nil {
		return tray.AccountStateResult{}, mapAccountActionError(err, "注册失败，请稍后重试")
	}
	return s.toAccountStateResult(st), nil
}

func (s *desktopService) uiAccountLogout(context.Context) (tray.AccountStateResult, *tray.ActionError) {
	if !s.trackWorkAllowed() {
		return tray.AccountStateResult{}, stoppingAccountError()
	}
	if s.account == nil {
		return tray.AccountStateResult{}, unavailableAccountError()
	}
	st, err := s.account.Logout()
	if err != nil {
		return tray.AccountStateResult{}, mapAccountActionError(err, "退出登录失败")
	}
	return s.toAccountStateResult(st), nil
}

func (s *desktopService) uiAccountCaptcha(ctx context.Context, req tray.AccountCaptchaRequest) (tray.AccountCaptchaChallenge, *tray.ActionError) {
	if !s.trackWorkAllowed() {
		return tray.AccountCaptchaChallenge{}, stoppingAccountError()
	}
	if s.account == nil {
		return tray.AccountCaptchaChallenge{}, unavailableAccountError()
	}
	actionCtx, cancel := context.WithTimeout(ctx, tray.DefaultAccountActionTimeout)
	defer cancel()
	ch, err := s.account.Captcha(actionCtx, s.resolveAccountServerURL(req.ServerURL), req.Scene)
	if err != nil {
		return tray.AccountCaptchaChallenge{}, mapAccountActionError(err, "获取验证码失败")
	}
	return tray.AccountCaptchaChallenge{
		CaptchaID:        ch.CaptchaID,
		ImageDataURL:     ch.ImageDataURL,
		ExpiresInSeconds: ch.ExpiresInSeconds,
	}, nil
}

func (s *desktopService) uiAccountAuthConfig(ctx context.Context, serverURL string) (tray.AccountAuthConfig, *tray.ActionError) {
	if !s.trackWorkAllowed() {
		return tray.AccountAuthConfig{}, stoppingAccountError()
	}
	if s.account == nil {
		return tray.AccountAuthConfig{}, unavailableAccountError()
	}
	actionCtx, cancel := context.WithTimeout(ctx, tray.DefaultAccountActionTimeout)
	defer cancel()
	cfg, err := s.account.AuthConfig(actionCtx, s.resolveAccountServerURL(serverURL))
	if err != nil {
		return tray.AccountAuthConfig{}, mapAccountActionError(err, "获取认证配置失败")
	}
	return tray.AccountAuthConfig{
		InviteCodeEnabled:     cfg.InviteCodeEnabled,
		OAuthProviders:        cfg.OAuthProviders,
		DesktopOAuthSupported: cfg.DesktopOAuthSupported,
	}, nil
}

func (s *desktopService) uiAccountCompleteOAuth(ctx context.Context, serverURL, oauthCode string) (tray.AccountStateResult, *tray.ActionError) {
	if !s.trackWorkAllowed() {
		return tray.AccountStateResult{}, stoppingAccountError()
	}
	if s.account == nil {
		return tray.AccountStateResult{}, unavailableAccountError()
	}
	actionCtx, cancel := context.WithTimeout(ctx, tray.DefaultAccountActionTimeout)
	defer cancel()
	st, err := s.account.CompleteOAuth(actionCtx, s.resolveAccountServerURL(serverURL), oauthCode)
	if err != nil {
		return tray.AccountStateResult{}, mapAccountActionError(err, "完成第三方登录失败")
	}
	return s.toAccountStateResult(st), nil
}

func (s *desktopService) uiAccountProjects(ctx context.Context) (tray.CloudProjectsResponse, *tray.ActionError) {
	if !s.trackWorkAllowed() {
		return tray.CloudProjectsResponse{}, stoppingAccountError()
	}
	if s.projects == nil {
		return tray.CloudProjectsResponse{}, unavailableAccountError()
	}
	actionCtx, cancel := context.WithTimeout(ctx, tray.DefaultAccountActionTimeout)
	defer cancel()
	return s.projects.List(actionCtx)
}

func (s *desktopService) uiAccountProjectTransfer(ctx context.Context, req tray.CloudProjectTransferRequest) (tray.CloudProjectTransferResult, *tray.ActionError) {
	if !s.trackWorkAllowed() {
		return tray.CloudProjectTransferResult{}, stoppingAccountError()
	}
	if s.projects == nil {
		return tray.CloudProjectTransferResult{}, unavailableAccountError()
	}
	actionCtx, cancel := context.WithTimeout(ctx, tray.DefaultCloudProjectTimeout)
	defer cancel()
	return s.projects.Transfer(actionCtx, req.ProjectID)
}

func (s *desktopService) resolveAccountServerURL(raw string) string {
	if trimmed := strings.TrimSpace(raw); trimmed != "" {
		return trimmed
	}
	if s.store != nil {
		if creds, err := s.store.Load(); err == nil && strings.TrimSpace(creds.ServerURL) != "" {
			return creds.ServerURL
		}
	}
	if s.account != nil {
		if st := s.account.State(); strings.TrimSpace(st.ServerURL) != "" {
			return st.ServerURL
		}
	}
	if envURL := strings.TrimSpace(os.Getenv(account.ServerURLEnv)); envURL != "" {
		return envURL
	}
	return account.DefaultCloudServerURL
}

func (s *desktopService) toAccountStateResult(st account.State) tray.AccountStateResult {
	return tray.AccountStateResult{
		LoggedIn:         st.LoggedIn,
		UserID:           st.UserID,
		Username:         st.Username,
		DisplayName:      st.DisplayName,
		ServerURL:        st.ServerURL,
		DefaultServerURL: s.resolveAccountServerURL(""),
		ExpiresAt:        st.ExpiresAt,
		LastVerifyError:  st.LastVerifyError,
	}
}

func stoppingAccountError() *tray.ActionError {
	return &tray.ActionError{
		StatusCode: http.StatusServiceUnavailable,
		Code:       string(desktop.CodeServiceStopping),
		Message:    "desktop-service 正在退出，不再接受账号操作请求",
	}
}

func unavailableAccountError() *tray.ActionError {
	return &tray.ActionError{
		StatusCode: http.StatusServiceUnavailable,
		Code:       "account_unavailable",
		Message:    "当前运行模式未启用账号管理",
	}
}

func mapAccountActionError(err error, fallbackMsg string) *tray.ActionError {
	var authErr *account.AuthError
	if errors.As(err, &authErr) {
		status := authErr.StatusCode
		if status == 0 || status == http.StatusUnauthorized {
			status = http.StatusBadRequest
		}
		return &tray.ActionError{
			StatusCode: status,
			Code:       authErr.Code,
			Message:    authErr.Message,
		}
	}
	if errors.Is(err, account.ErrCredentialStoreUnavailable) {
		return &tray.ActionError{
			StatusCode: http.StatusServiceUnavailable,
			Code:       desktop.StatusErrorCredentialStore,
			Message:    "系统凭据库不可用，无法读写登录凭据",
		}
	}
	logStatusError("本机账号认证失败", err)
	return &tray.ActionError{
		StatusCode: http.StatusInternalServerError,
		Code:       "account_failed",
		Message:    fallbackMsg,
	}
}
