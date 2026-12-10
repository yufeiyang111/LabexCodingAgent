package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/desktop"
)

const uiHostKillWaitGrace = 2 * time.Second

type pipeUIHostConfig struct {
	executable string
	args       []string
	forceKill  func(*exec.Cmd)
}

func startPipeUIHostProcess(ctx context.Context, cfg pipeUIHostConfig) (uiHostProcess, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("open host stdin pipe: %w", err)
	}
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		return nil, fmt.Errorf("open host stdout pipe: %w", err)
	}

	cmd := exec.Command(cfg.executable, cfg.args...)
	cmd.Stdin = stdinR
	cmd.Stdout = stdoutW
	cmd.Stderr = os.Stderr
	desktop.DetachProcess(cmd)

	if err := cmd.Start(); err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		_ = stdoutR.Close()
		_ = stdoutW.Close()
		return nil, err
	}
	_ = stdinR.Close()
	_ = stdoutW.Close()

	p := &pipeUIHostProcess{
		cmd:       cmd,
		stdin:     stdinW,
		stdout:    stdoutR,
		readyCh:   make(chan error, 1),
		waitDone:  make(chan struct{}),
		forceKill: cfg.forceKill,
	}
	go p.waitLoop()
	go p.readLoop()
	return p, nil
}

type pipeUIHostProcess struct {
	cmd       *exec.Cmd
	stdin     *os.File
	stdout    *os.File
	readyCh   chan error
	waitDone  chan struct{}
	waitErr   error
	forceKill func(*exec.Cmd)

	writeMu     sync.Mutex
	stdinClosed bool
	stopOnce    sync.Once
}

func (p *pipeUIHostProcess) waitLoop() {
	p.waitErr = p.cmd.Wait()
	close(p.waitDone)
}

func (p *pipeUIHostProcess) readLoop() {
	defer func() { _ = p.stdout.Close() }()
	readySent := false
	resolveReady := func(err error) {
		if !readySent {
			readySent = true
			p.readyCh <- err
		}
	}

	for {
		msg, err := desktop.ReadHostFrame(p.stdout)
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, os.ErrClosed) {
				<-p.waitDone
				if p.waitErr != nil {
					resolveReady(fmt.Errorf("UI host exited before ready: %w", p.waitErr))
				} else {
					resolveReady(errors.New("UI host exited before ready"))
				}
				return
			}
			resolveReady(err)
			return
		}
		switch msg.Type {
		case desktop.HostEventReady:
			resolveReady(nil)
		case desktop.HostEventError:
			resolveReady(formatHostError(msg))
		default:
			resolveReady(fmt.Errorf("unexpected UI host startup message %q", msg.Type))
		}
	}
}

func formatHostError(msg desktop.HostMessage) error {
	switch {
	case msg.Code != "" && msg.Message != "":
		return fmt.Errorf("%s: %s", msg.Code, msg.Message)
	case msg.Message != "":
		return errors.New(msg.Message)
	case msg.Code != "":
		return errors.New(msg.Code)
	default:
		return errors.New("UI host reported an error")
	}
}

func (p *pipeUIHostProcess) Ready(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case err := <-p.readyCh:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (p *pipeUIHostProcess) Send(ctx context.Context, command uiHostCommand) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	if p.stdinClosed {
		return errors.New("UI host control pipe is closed")
	}
	return desktop.WriteHostFrame(p.stdin, command)
}

func (p *pipeUIHostProcess) Wait() error {
	<-p.waitDone
	return p.waitErr
}

func (p *pipeUIHostProcess) Stop(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	p.stopOnce.Do(func() {
		p.writeMu.Lock()
		if !p.stdinClosed {
			_ = desktop.WriteHostFrame(p.stdin, desktop.HostMessage{Type: desktop.HostCommandShutdown})
			p.stdinClosed = true
			_ = p.stdin.Close()
		}
		p.writeMu.Unlock()
	})

	select {
	case <-p.waitDone:
		return p.waitErr
	case <-ctx.Done():
		if p.forceKill != nil {
			p.forceKill(p.cmd)
		} else if p.cmd.Process != nil {
			_ = p.cmd.Process.Kill()
		}
		timer := time.NewTimer(uiHostKillWaitGrace)
		defer timer.Stop()
		select {
		case <-p.waitDone:
		case <-timer.C:
		}
		return ctx.Err()
	}
}
