//go:build linux

package main

import (
	"context"
	"errors"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/linuxui"
)

func runDesktopUI(args []string) error {
	for _, arg := range args {
		if arg == "--no-sandbox" {
			return errors.New("出于浏览器沙盒安全策略，desktop-ui 禁止传入 --no-sandbox")
		}
		return errors.New("desktop-ui 是由 desktop-service 调起的内部 Linux 窗口宿主，不接受外部参数")
	}

	ctrlIn := os.Stdin
	ctrlOut := os.Stdout
	// 防止任何内部日志误写 stdout 污染定长控制帧。
	os.Stdout = os.Stderr
	log.SetOutput(os.Stderr)

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	return linuxui.RunHost(ctx, linuxui.RunOptions{
		CtrlIn:  ctrlIn,
		CtrlOut: ctrlOut,
	})
}
