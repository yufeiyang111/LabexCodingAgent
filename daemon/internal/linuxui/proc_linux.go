//go:build linux

package linuxui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

const maxStderrCaptureBytes = 16 * 1024

type cappedBuffer struct {
	mu    sync.Mutex
	limit int
	buf   bytes.Buffer
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.buf.Len() < b.limit {
		remain := b.limit - b.buf.Len()
		if len(p) > remain {
			_, _ = b.buf.Write(p[:remain])
		} else {
			_, _ = b.buf.Write(p)
		}
	}
	return len(p), nil
}

func (b *cappedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// CreatePrivateProfileDir 创建仅当前用户可读写的临时 Chromium user-data-dir（0700）。
func CreatePrivateProfileDir() (string, error) {
	dir, err := os.MkdirTemp("", "labex-ui-profile-")
	if err != nil {
		return "", fmt.Errorf("create private browser profile dir: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		_ = os.RemoveAll(dir)
		return "", fmt.Errorf("secure private browser profile dir: %w", err)
	}
	return dir, nil
}

type linuxBrowserSession struct {
	profileDir string
	cmd        *exec.Cmd
	pgid       int
	stderr     *cappedBuffer
	cdp        CDPConn
	done       chan struct{}
	waitErr    error
	killOnce   sync.Once
	cleanOnce  sync.Once
	cleanErr   error
}

func startPlatformBrowser(ctx context.Context) (BrowserSession, error) {
	cand, err := InspectEnvironment()
	if err != nil {
		return nil, err
	}
	profileDir, err := CreatePrivateProfileDir()
	if err != nil {
		return nil, err
	}
	cleanupDir := func() { _ = os.RemoveAll(profileDir) }

	stderr := &cappedBuffer{limit: maxStderrCaptureBytes}
	cmd := exec.Command(cand.Path, BuildBrowserArgs(profileDir)...)
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	if err := cmd.Start(); err != nil {
		cleanupDir()
		return nil, ClassifyLaunchFailure(err, stderr.String())
	}

	sess := &linuxBrowserSession{
		profileDir: profileDir,
		cmd:        cmd,
		pgid:       cmd.Process.Pid,
		stderr:     stderr,
		done:       make(chan struct{}),
	}
	go func() {
		defer close(sess.done)
		sess.waitErr = cmd.Wait()
	}()

	port, wsPath, err := WaitForDevToolsActivePort(ctx, profileDir, sess.done)
	if err != nil {
		_ = sess.KillAndWait(defaultKillGrace)
		<-sess.Done()
		cleanupDir()
		if errors.Is(err, errBrowserExitedEarly) {
			return nil, ClassifyLaunchFailure(sess.waitErr, stderr.String())
		}
		return nil, err
	}

	cdp, err := DialCDP(ctx, port, wsPath)
	if err != nil {
		_ = sess.KillAndWait(defaultKillGrace)
		<-sess.Done()
		cleanupDir()
		return nil, &PreflightError{
			Code:    ErrCodeBrowserLaunchFailed,
			Message: fmt.Sprintf("连接系统浏览器 CDP 端口失败：%v", err),
			Cause:   err,
		}
	}
	sess.cdp = cdp
	return sess, nil
}

func (s *linuxBrowserSession) CDP() CDPConn          { return s.cdp }
func (s *linuxBrowserSession) Wait() error           { <-s.done; return s.waitErr }
func (s *linuxBrowserSession) Done() <-chan struct{} { return s.done }
func (s *linuxBrowserSession) Stderr() string        { return s.stderr.String() }

func (s *linuxBrowserSession) KillAndWait(grace time.Duration) error {
	s.killOnce.Do(func() {
		if grace <= 0 {
			grace = defaultKillGrace
		}
		select {
		case <-s.done:
			return
		default:
		}
		if s.cdp != nil {
			closeCtx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
			_ = s.cdp.Call(closeCtx, "", "Browser.close", nil, nil)
			cancel()
		}
		timer := time.NewTimer(grace / 2)
		select {
		case <-s.done:
			timer.Stop()
			return
		case <-timer.C:
		}
		if s.pgid > 0 {
			_ = syscall.Kill(-s.pgid, syscall.SIGTERM)
		}
		termTimer := time.NewTimer(grace)
		select {
		case <-s.done:
			termTimer.Stop()
			return
		case <-termTimer.C:
		}
		if s.pgid > 0 {
			_ = syscall.Kill(-s.pgid, syscall.SIGKILL)
		}
		<-s.done
	})
	<-s.done
	return nil
}

func (s *linuxBrowserSession) CleanupProfile() error {
	<-s.done
	s.cleanOnce.Do(func() {
		if s.profileDir != "" {
			s.cleanErr = os.RemoveAll(s.profileDir)
		}
	})
	return s.cleanErr
}
