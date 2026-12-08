// 唯一职责：在 127.0.0.1 随机端口托管本地只读状态 UI 与 JSON 视图。
package tray

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"strings"
	"sync"
)

//go:embed ui/theme.css ui/index.html ui/app.js
var embeddedUI embed.FS

// UIServer 托管内嵌静态界面和只读 /api/status。
//
// 安全边界：仅绑定 127.0.0.1 随机端口，仅开放 GET/HEAD，校验 Host 防止 DNS Rebinding，
// 且状态 JSON 绝对不包含 refreshToken 或 sessionTicket。
type UIServer struct {
	listener     net.Listener
	server       *http.Server
	url          string
	done         chan struct{}
	shutdownOnce sync.Once
	shutdownErr  error
}

// StartUIServer 启动本地只读 HTTP UI。
func StartUIServer(hub *StateHub) (*UIServer, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("listen local ui: %w", err)
	}
	subFS, err := fs.Sub(embeddedUI, "ui")
	if err != nil {
		_ = listener.Close()
		return nil, fmt.Errorf("embed ui fs: %w", err)
	}
	addr := listener.Addr().String()
	baseURL := "http://" + addr + "/"

	mux := http.NewServeMux()
	mux.HandleFunc("/api/status", func(w http.ResponseWriter, r *http.Request) {
		snap := hub.Snapshot()
		encoded, encErr := json.Marshal(snap)
		if encErr != nil {
			http.Error(w, "encode status failed", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(encoded)
	})
	mux.Handle("/", http.FileServer(http.FS(subFS)))

	handler := withSecurityMiddleware(addr, hub, mux)
	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: DefaultHTTPReadHeaderTimeout,
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if serveErr := srv.Serve(listener); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			_ = serveErr
		}
	}()

	return &UIServer{
		listener: listener,
		server:   srv,
		url:      baseURL,
		done:     done,
	}, nil
}

// URL 返回本地状态 UI 根地址（形如 http://127.0.0.1:12345/）。
func (s *UIServer) URL() string {
	return s.url
}

// Shutdown 优雅关闭本地 HTTP 服务器，并等待 Serve 循环完全退出；可重复调用。
func (s *UIServer) Shutdown(ctx context.Context) error {
	if s == nil || s.server == nil {
		return nil
	}
	s.shutdownOnce.Do(func() {
		err := s.server.Shutdown(ctx)
		if err != nil {
			_ = s.server.Close()
		}
		if s.done != nil {
			<-s.done
		}
		s.shutdownErr = err
	})
	return s.shutdownErr
}

func withSecurityMiddleware(listenAddr string, hub *StateHub, next http.Handler) http.Handler {
	_, port, _ := net.SplitHostPort(listenAddr)
	allowedHosts := map[string]struct{}{
		"127.0.0.1:" + port: {},
		"localhost:" + port: {},
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		host := strings.ToLower(strings.TrimSpace(r.Host))
		if host != "" {
			if _, ok := allowedHosts[host]; !ok {
				http.Error(w, "forbidden host", http.StatusForbidden)
				return
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'self'")
		if hub != nil && !hub.AcceptingRequests() {
			http.Error(w, "service is shutting down", http.StatusServiceUnavailable)
			return
		}
		next.ServeHTTP(w, r)
	})
}
