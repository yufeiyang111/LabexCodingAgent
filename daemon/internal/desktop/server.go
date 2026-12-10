package desktop

import (
	"errors"
	"fmt"
	"log"
	"net"
	"strings"
	"sync"
	"sync/atomic"
)

// Handlers 是 service 侧的命令处理入口。
//
// G1 没有窗口 host：OpenWindow 为 nil 时服务端必须返回稳定的
// window_host_unavailable 错误，不假报成功，也不回退到系统浏览器。
type Handlers struct {
	// OpenWindow 请求打开或激活窗口。nil 表示当前没有可用 host。
	OpenWindow func() error
	// StopAccepting 在写出 Shutdown 成功响应前同步调用一次，用于立即禁止
	// 新的后台同步工作与只读 UI 请求，同时不提前关闭 IPC。可为 nil。
	StopAccepting func()
	// Shutdown 请求拥有者开始优雅退出。
	//
	// 正常情况下 Server 在完整写回 Shutdown 成功响应后触发该回调（最多一次）；
	// 若响应未完整写到客户端，不得视为成功回复（Server 会关闭该失效连接），
	// 但因 StopAccepting 已生效，仍会触发该回调走完有序关机流程，避免服务
	// 卡在「拒绝新请求、却不退出」。Server 不会在后台提前关闭 listener 或活动
	// 连接；拥有者应在完成排空与其他服务关闭后，显式调用 Close() 与 Wait()。
	// 若为 nil，Server 自行关闭。
	Shutdown func()
	// Status 返回脱敏的 service 状态。
	Status func() ServiceStatus
}

// Server 是本机 IPC 服务端。
//
// 它只负责 IPC 生命周期：监听、逐连接读写帧、命令分发与连接清理。
// 设备通道、同步、HTTP UI 与窗口 host 都不在这里，由调用方注入 handler。
type Server struct {
	endpoint string
	handlers Handlers
	listener net.Listener

	closeOnce         sync.Once
	stopAcceptingOnce sync.Once
	// shutdownOnce 让重复/并发 Shutdown 只触发一次退出 handler。
	shutdownOnce sync.Once
	stopping     atomic.Bool
	closing      chan struct{}
	done         chan struct{}

	connMu sync.Mutex
	conns  map[net.Conn]struct{}
	connWg sync.WaitGroup
	active atomic.Int64
}

// NewServer 在 endpoint 上创建 listener。端点已被存活 service 占用时失败。
func NewServer(endpoint string, handlers Handlers) (*Server, error) {
	listener, err := Listen(endpoint)
	if err != nil {
		return nil, err
	}
	return NewServerWithListener(endpoint, listener, handlers)
}

// NewServerWithListener 使用调用方提供的 listener 创建 IPC 服务端。
//
// 生产路径通过 NewServer 创建真实端点；注入 listener 仅供需要可控
// Accept 故障或连接屏障的测试使用。
func NewServerWithListener(endpoint string, listener net.Listener, handlers Handlers) (*Server, error) {
	if listener == nil {
		return nil, errors.New("IPC listener 不能为空")
	}
	return &Server{
		endpoint: endpoint,
		handlers: handlers,
		listener: listener,
		closing:  make(chan struct{}),
		done:     make(chan struct{}),
		conns:    make(map[net.Conn]struct{}),
	}, nil
}

// Endpoint 返回服务监听的本机端点。
func (s *Server) Endpoint() string { return s.endpoint }

// ActiveConnections 返回当前仍未结束的连接数，用于验证断开后的资源清理。
func (s *Server) ActiveConnections() int { return int(s.active.Load()) }

// IsStopping 报告服务端是否已进入退出阶段（拒绝新工作启动）。
func (s *Server) IsStopping() bool { return s.stopping.Load() }

// StopAccepting 标记服务端进入退出阶段并同步触发一次 StopAccepting 回调。
//
// 它不关闭 listener 与在途连接，只禁止后续 IPC 请求启动新的工作；可重复调用。
func (s *Server) StopAccepting() {
	s.stopping.Store(true)
	s.stopAcceptingOnce.Do(func() {
		if s.handlers.StopAccepting != nil {
			s.handlers.StopAccepting()
		}
	})
}

// Serve 阻塞接受连接，直到 Close 被调用或 listener 返回错误。
func (s *Server) Serve() error {
	defer close(s.done)
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			select {
			case <-s.closing:
				return nil
			default:
			}
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			return fmt.Errorf("IPC Accept 失败：%w", err)
		}
		if !s.trackConn(conn, true) {
			_ = conn.Close()
			return nil
		}
		go s.serveConn(conn)
	}
}

// Close 停止监听并主动关闭全部在途连接；可重复调用。
func (s *Server) Close() error {
	var err error
	s.closeOnce.Do(func() {
		s.StopAccepting()
		s.connMu.Lock()
		close(s.closing)
		conns := make([]net.Conn, 0, len(s.conns))
		for conn := range s.conns {
			conns = append(conns, conn)
		}
		s.connMu.Unlock()
		err = s.listener.Close()
		for _, conn := range conns {
			_ = conn.Close()
		}
	})
	return err
}

// Done 在 Serve 退出后关闭。
func (s *Server) Done() <-chan struct{} { return s.done }

// Wait 等待 Serve 循环退出及全部已接受连接的处理 goroutine 结束。
//
// 必须与 Serve + Close 配对使用；Serve 从未启动时不得调用。
func (s *Server) Wait() {
	<-s.done
	s.connWg.Wait()
}

func (s *Server) trackConn(conn net.Conn, add bool) bool {
	s.connMu.Lock()
	defer s.connMu.Unlock()
	if add {
		select {
		case <-s.closing:
			return false
		default:
		}
		s.conns[conn] = struct{}{}
		s.active.Add(1)
		s.connWg.Add(1)
		return true
	}
	delete(s.conns, conn)
	s.active.Add(-1)
	return true
}

func (s *Server) serveConn(conn net.Conn) {
	defer func() {
		_ = conn.Close()
		s.trackConn(conn, false)
		s.connWg.Done()
	}()

	for {
		select {
		case <-s.closing:
			return
		default:
		}

		req, err := ReadFrame(conn)
		if err != nil {
			// 对端正常关闭或帧结构已无法同步：无法再回错误帧，直接清理连接。
			if errors.Is(err, ErrFrameTooLarge) {
				// 帧头已读、超限 body 未读，连接仍同步，可以回一个稳定错误再关闭。
				_ = WriteFrame(conn, NewErrorResponse("", "", err))
			}
			return
		}
		resp, fatal, isShutdown := s.processRequest(req)
		writeErr := WriteFrame(conn, resp)
		if writeErr != nil {
			if isShutdown {
				// 关机成功回复未完整写到客户端：不得将其当成成功回复，
				// 但 StopAccepting 已将服务置为拒绝新请求状态，仍须触发
				// 有序关机并关闭该失效连接，避免卡在「拒绝新请求却不退出」。
				log.Printf("[desktop] 写回 shutdown 响应失败：%v", writeErr)
				s.triggerShutdown()
			}
			return
		}
		// 必须在完整响应写出之后才通知拥有者进入退出流程：否则空服务可能
		// 在客户端读到响应前就完成排空并调用 Close 截断响应。
		if isShutdown {
			s.triggerShutdown()
		}
		if fatal {
			return
		}
	}
}

// dispatch 执行一条请求并生成响应，仅供包内测试直接并发验证命令分发。
func (s *Server) dispatch(req Envelope) (Envelope, bool) {
	resp, fatal, isShutdown := s.processRequest(req)
	if isShutdown {
		s.triggerShutdown()
	}
	return resp, fatal
}

// processRequest 校验并执行请求；isShutdown 为 true 表示调用方在写回响应后
// 应触发一次 Shutdown 通知。
func (s *Server) processRequest(req Envelope) (Envelope, bool, bool) {
	if err := ValidateRequest(req); err != nil {
		return NewErrorResponse(req.ID, req.Command, err), false, false
	}
	switch req.Command {
	case CommandServiceStatus:
		status := ServiceStatus{}
		if s.handlers.Status != nil {
			status = s.handlers.Status()
		}
		return NewOKResponse(req.ID, req.Command, status), false, false
	case CommandOpenWindow:
		if s.stopping.Load() {
			return NewErrorResponse(req.ID, req.Command, ErrServiceStopping), false, false
		}
		if s.handlers.OpenWindow == nil {
			return NewErrorResponse(req.ID, req.Command, ErrWindowHostUnavailable), false, false
		}
		if err := s.handlers.OpenWindow(); err != nil {
			if errors.Is(err, ErrServiceStopping) {
				return NewErrorResponse(req.ID, req.Command, ErrServiceStopping), false, false
			}
			msg := strings.TrimSpace(err.Error())
			if len(msg) > 2048 {
				msg = strings.ToValidUTF8(msg[:2048], "") + "…"
			}
			if msg == "" {
				msg = ErrWindowHostUnavailable.Message
			}
			return NewErrorResponse(req.ID, req.Command, &ProtocolError{
				Code:    CodeWindowHostUnavailable,
				Message: msg,
			}), false, false
		}
		return NewOKResponse(req.ID, req.Command, nil), false, false
	case CommandShutdown:
		// 在写回响应前同步停止接收新工作，但绝不在此处关闭 listener 或连接。
		s.StopAccepting()
		return NewOKResponse(req.ID, req.Command, nil), false, true
	default:
		return NewErrorResponse(req.ID, req.Command, ErrUnknownCommand), false, false
	}
}

// triggerShutdown 保证 Shutdown handler 在整个 Server 生命周期内最多触发一次。
//
// 若调用方未注入 Shutdown handler（单测或最小 stub），由 Server 在响应写出后
// 自行关闭；否则交由拥有者在排空在途工作与其他服务后显式调用 Close/Wait。
func (s *Server) triggerShutdown() {
	s.shutdownOnce.Do(func() {
		if s.handlers.Shutdown != nil {
			go s.handlers.Shutdown()
			return
		}
		go func() { _ = s.Close() }()
	})
}
