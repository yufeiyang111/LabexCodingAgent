package account

import (
	"context"
	"errors"
	"sync"
)

// Service 协调系统凭据库中的 user-session 与云端认证状态投影。
//
// 所有变更动作（登录、注册、启动验证、退出登录）按 opMu 串行化，
// 内存投影通过 stateMu 独立读取，不会在网络等待期间阻塞状态快照查询。
type Service struct {
	store  *Store
	client *Client

	opMu      sync.Mutex
	stateMu   sync.RWMutex
	state     State
	verified  bool
	verifyErr error
}

// NewService 构造账号管理服务；nil store / client 将回落默认系统凭据库与 HTTP 客户端。
func NewService(store *Store, client *Client) *Service {
	if store == nil {
		store = &Store{}
	}
	if client == nil {
		client = &Client{}
	}
	return &Service{store: store, client: client}
}

// State 返回当前内存中的脱敏账号状态投影。
func (s *Service) State() State {
	if s == nil {
		return State{}
	}
	s.stateMu.RLock()
	defer s.stateMu.RUnlock()
	return s.state
}

// EnsureVerified 确保本进程周期至少做过一次凭据核验（供启动与 UI 首查共用）。
func (s *Service) EnsureVerified(ctx context.Context) (State, error) {
	if s == nil {
		return State{}, nil
	}
	s.stateMu.RLock()
	done := s.verified
	cur := s.state
	lastErr := s.verifyErr
	s.stateMu.RUnlock()
	if done {
		return cur, lastErr
	}
	return s.Verify(ctx)
}

// Verify 从系统凭据库加载会话并调用 /api/auth/userinfo 核验是否仍有效。
// 遇到 401 或明确凭证失效时自动清除本机凭据；遇到网络不可用时保留凭据并说明原因。
func (s *Service) Verify(ctx context.Context) (State, error) {
	if s == nil {
		return State{}, nil
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()

	sess, err := s.store.Load()
	if err != nil {
		var next State
		if errors.Is(err, ErrNotLoggedIn) {
			next = State{LoggedIn: false}
			s.setState(next, true, nil)
			return next, nil
		}
		next = State{LoggedIn: false, LastVerifyError: "系统凭据库暂不可用"}
		s.setState(next, true, err)
		return next, err
	}

	info, verifyErr := s.client.Verify(ctx, sess)
	if verifyErr == nil {
		if info.UserID > 0 {
			sess.UserID = info.UserID
		}
		if info.Username != "" {
			sess.Username = info.Username
		}
		if info.DisplayName != "" || sess.DisplayName == "" {
			sess.DisplayName = info.DisplayName
		}
		next := projectState(sess, "")
		s.setState(next, true, nil)
		return next, nil
	}

	if errors.Is(verifyErr, ErrSessionExpired) {
		_ = s.store.Clear()
		next := State{
			LoggedIn:        false,
			ServerURL:       sess.ServerURL,
			LastVerifyError: safeUserMessage(verifyErr.Error(), "登录已失效，请重新登录"),
		}
		s.setState(next, true, verifyErr)
		return next, verifyErr
	}

	// 网络或云端 5xx 暂不可达：保留系统凭据库里的 session，但不视作已核验登录态，
	// 并向界面展示明确原因。
	next := State{
		LoggedIn:        false,
		ServerURL:       sess.ServerURL,
		LastVerifyError: safeUserMessage(verifyErr.Error(), "无法连接云端验证登录状态"),
	}
	s.setState(next, true, verifyErr)
	return next, verifyErr
}

// Login 使用账号密码完成云端登录并安全保存凭据到系统凭据库。
func (s *Service) Login(ctx context.Context, serverURL string, in LoginInput) (State, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()

	sess, err := s.client.Login(ctx, serverURL, in)
	if err != nil {
		return s.State(), err
	}
	if err := s.store.Save(sess); err != nil {
		return s.State(), &AuthError{
			StatusCode: 503,
			Code:       "credential_store_unavailable",
			Message:    "登录成功但无法写入系统凭据库",
			cause:      err,
		}
	}
	next := projectState(sess, "")
	s.setState(next, true, nil)
	return next, nil
}

// Register 在云端注册新账号并立即保存凭据到本地系统凭据库。
func (s *Service) Register(ctx context.Context, serverURL string, in RegisterInput) (State, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()

	sess, err := s.client.Register(ctx, serverURL, in)
	if err != nil {
		return s.State(), err
	}
	if err := s.store.Save(sess); err != nil {
		return s.State(), &AuthError{
			StatusCode: 503,
			Code:       "credential_store_unavailable",
			Message:    "注册成功但无法写入系统凭据库",
			cause:      err,
		}
	}
	next := projectState(sess, "")
	s.setState(next, true, nil)
	return next, nil
}

// Captcha 向云端请求图形验证码。
func (s *Service) Captcha(ctx context.Context, serverURL, scene string) (CaptchaChallenge, error) {
	return s.client.Captcha(ctx, serverURL, scene)
}

// AuthConfig 读取云端认证能力（邀请码开关、已启用 OAuth 提供方与桌面回跳支持）。
func (s *Service) AuthConfig(ctx context.Context, serverURL string) (AuthConfig, error) {
	return s.client.AuthConfig(ctx, serverURL)
}

// CompleteOAuth 用一次性 oauthCode 换取登录态并写入系统凭据库。
func (s *Service) CompleteOAuth(ctx context.Context, serverURL, oauthCode string) (State, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()

	sess, err := s.client.ExchangeOAuthCode(ctx, serverURL, oauthCode)
	if err != nil {
		return s.State(), err
	}
	if err := s.store.Save(sess); err != nil {
		return s.State(), &AuthError{
			StatusCode: 503,
			Code:       "credential_store_unavailable",
			Message:    "授权成功但无法写入系统凭据库",
			cause:      err,
		}
	}
	next := projectState(sess, "")
	s.setState(next, true, nil)
	return next, nil
}

// Logout 只清理本机系统凭据，不向云端发起吊销请求。
func (s *Service) Logout() (State, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()

	if err := s.store.Clear(); err != nil {
		return s.State(), &AuthError{
			StatusCode: 503,
			Code:       "credential_store_unavailable",
			Message:    "清除本机登录凭据失败",
			cause:      err,
		}
	}
	next := State{LoggedIn: false}
	s.setState(next, true, nil)
	return next, nil
}

// ActiveSession 仅供 Go 进程内部代表当前已登录用户调用云端 API；绝不直接返回到前端。
func (s *Service) ActiveSession(ctx context.Context) (Session, error) {
	if s == nil {
		return Session{}, ErrNotLoggedIn
	}
	if _, err := s.EnsureVerified(ctx); err != nil {
		if errors.Is(err, ErrSessionExpired) {
			return Session{}, err
		}
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	sess, err := s.store.Load()
	if err != nil {
		return Session{}, err
	}
	return sess, nil
}

// InvalidateIfUnauthorized 供云端项目接口在遇到云端返回 401 时清掉过期会话。
func (s *Service) InvalidateIfUnauthorized() {
	if s == nil {
		return
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	_ = s.store.Clear()
	cur := s.State()
	next := State{
		LoggedIn:        false,
		ServerURL:       cur.ServerURL,
		LastVerifyError: "登录已失效，请重新登录",
	}
	s.setState(next, true, ErrSessionExpired)
}

func (s *Service) setState(next State, verified bool, err error) {
	s.stateMu.Lock()
	s.state = next
	s.verified = verified
	s.verifyErr = err
	s.stateMu.Unlock()
}
