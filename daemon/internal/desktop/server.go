package desktop

import (
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// Handlers 是 service 侧的命令处理入口。
//
// G1 没有窗口 host：OpenWindow 为 nil 时服务端必须返回稳定的
// window_host_unavailable 错误，不假报成功，也不回退到系统浏览器。
type Handlers struct {
	// OpenWindow 请求打开或激活窗口。nil 表示当前没有可用 host。
	OpenWindow func() error
	// Shutdown 请求 service 优雅退出。nil 时只关闭 IPC。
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

	closeOnce sync.Once
	closing   chan struct{}
	done      chan struct{}

	connMu   sync.Mutex
	conns    map[net.Conn]struct{}
	active   atomic.Int64
	serveErr error
}

// NewServer 在 endpoint 上创建 listener。端点已被存活 service 占用时失败。
func NewServer(endpoint string, handlers Handlers) (*Server, error) {
	listener, err := Listen(endpoint)
	if err != nil {
		return nil, err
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

// Serve 阻塞接受连接，直到 Close 被调用。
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
		s.trackConn(conn, true)
		go s.serveConn(conn)
	}
}

// Close 停止监听并主动关闭全部在途连接；可重复调用。
func (s *Server) Close() error {
	var err error
	s.closeOnce.Do(func() {
		close(s.closing)
		err = s.listener.Close()
		s.connMu.Lock()
		conns := make([]net.Conn, 0, len(s.conns))
		for conn := range s.conns {
			conns = append(conns, conn)
		}
		s.connMu.Unlock()
		for _, conn := range conns {
			_ = conn.Close()
		}
	})
	return err
}

// Done 在 Serve 退出后关闭。
func (s *Server) Done() <-chan struct{} { return s.done }

func (s *Server) trackConn(conn net.Conn, add bool) {
	s.connMu.Lock()
	if add {
		s.conns[conn] = struct{}{}
		s.active.Add(1)
	} else {
		delete(s.conns, conn)
		s.active.Add(-1)
	}
	s.connMu.Unlock()
}

func (s *Server) serveConn(conn net.Conn) {
	defer func() {
		_ = conn.Close()
		s.trackConn(conn, false)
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
		resp, fatal := s.dispatch(req)
		if err := WriteFrame(conn, resp); err != nil {
			return
		}
		if fatal {
			return
		}
	}
}

// dispatch 执行一条请求并生成响应。fatal 为 true 时调用方应关闭连接。
func (s *Server) dispatch(req Envelope) (Envelope, bool) {
	if err := ValidateRequest(req); err != nil {
		return NewErrorResponse(req.ID, req.Command, err), false
	}
	switch req.Command {
	case CommandServiceStatus:
		status := ServiceStatus{}
		if s.handlers.Status != nil {
			status = s.handlers.Status()
		}
		return NewOKResponse(req.ID, req.Command, status), false
	case CommandOpenWindow:
		if s.handlers.OpenWindow == nil {
			return NewErrorResponse(req.ID, req.Command, ErrWindowHostUnavailable), false
		}
		if err := s.handlers.OpenWindow(); err != nil {
			if errors.Is(err, ErrWindowHostUnavailable) {
				return NewErrorResponse(req.ID, req.Command, ErrWindowHostUnavailable), false
			}
			return NewErrorResponse(req.ID, req.Command, &ProtocolError{
				Code:    CodeWindowHostUnavailable,
				Message: "窗口宿主启动失败",
			}), false
		}
		return NewOKResponse(req.ID, req.Command, nil), false
	case CommandShutdown:
		// 先响应再触发退出，避免客户端在读到响应前连接被关掉。
		resp := NewOKResponse(req.ID, req.Command, nil)
		go s.beginShutdown()
		return resp, false
	default:
		return NewErrorResponse(req.ID, req.Command, ErrUnknownCommand), false
	}
}

// beginShutdown 在 Shutdown 响应写出后关闭监听与在途连接，并调用退出 handler。
//
// handler 由调用方决定如何收尾（等待写盘、释放目录锁与 runtime 锁）；
// 这里只负责让 IPC 端点不再可连接，避免 launcher 误判 service 仍在线。
func (s *Server) beginShutdown() {
	timer := time.NewTimer(shutdownGrace)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-s.closing:
		return
	}
	_ = s.Close()
	if s.handlers.Shutdown != nil {
		s.handlers.Shutdown()
	}
}

// shutdownGrace 是 Shutdown 响应写出到真正关闭连接之间的最短间隔。
const shutdownGrace = 50 * time.Millisecond
