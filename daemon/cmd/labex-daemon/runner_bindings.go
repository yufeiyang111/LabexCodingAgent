package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	stdsync "sync"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/dirlock"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/transport"
)

type stringSliceFlag []string

func (s *stringSliceFlag) String() string {
	return strings.Join(*s, ",")
}

func (s *stringSliceFlag) Set(value string) error {
	*s = append(*s, value)
	return nil
}

// syncRunner 把 sync.Client 适配成 device.SyncRunner。
//
// 适配层存在的原因：sync.Client 的 HandleMessage 带 context，而通道回调没有；
// 让 sync 包反向依赖 device 的接口会把两个包绑在一起，加一个 context 参数
// 就足够解耦。
type syncRunner struct {
	mu      stdsync.Mutex
	client  *sync.Client
	sender  device.SyncSender
	onError func(workspaceID string, err error)
	// trackWork 在每条 sync.* 消息开始处理时登记，结束时释放。
	// service 用它把「在途同步」纳入 shutdown 的等待范围。
	trackWork func() (func(), bool)
	// handleOverride 仅供包内确定性测试替换消息处理，生产路径恒为 nil。
	handleOverride func(messageType string, payload json.RawMessage) error
}

func (s *syncRunner) Attach(sender device.SyncSender) {
	s.mu.Lock()
	s.sender = sender
	s.mu.Unlock()
	s.client.Attach(sender)
}

func (s *syncRunner) Detach() {
	s.mu.Lock()
	s.sender = nil
	s.mu.Unlock()
	s.client.Detach()
	// Channel.Run 在停止读循环后调用 Detach；等待最后一个旧消息处理退出，
	// 重连后的 Attach 与新 Pull 才可能开始。
	_ = s.client.WaitIdle(context.Background(), "")
}

// hasSender 报告当前是否仍持有可发送的连接；Detach 之后必须为 false。
func (s *syncRunner) hasSender() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sender != nil
}

func (s *syncRunner) Handle(messageType string, payload json.RawMessage) error {
	// 每条 sync.* 消息都是一段「在途同步工作」：shutdown 必须等它结束
	// 才能释放目录锁，否则另一个进程会在文件仍被写时拿到同一目录。
	if s.trackWork != nil {
		release, ok := s.trackWork()
		if !ok {
			// service 已在退出：拒绝新的同步工作，而不是默默继续写盘。
			return errServiceStopping
		}
		defer release()
	}

	if override := s.handleOverride; override != nil {
		return override(messageType, payload)
	}

	ctx, cancel := context.WithTimeout(context.Background(), sync.Timeout)
	defer cancel()
	err := s.client.HandleMessage(ctx, messageType, payload)
	if err != nil {
		if s.onError != nil {
			s.onError(extractWorkspaceID(payload), err)
		}
		s.mu.Lock()
		sender := s.sender
		s.mu.Unlock()
		if !errors.Is(err, transport.ErrPackageHashMismatch) && sender != nil {
			reportSyncFailure(sender, payload, err)
		}
	}
	return err
}

func extractWorkspaceID(payload json.RawMessage) string {
	var envelope struct {
		WorkspaceID string `json:"workspace_id"`
	}
	if json.Unmarshal(payload, &envelope) != nil {
		return ""
	}
	return envelope.WorkspaceID
}

func reportSyncFailure(sender device.SyncSender, payload json.RawMessage, err error) {
	var envelope struct {
		WorkspaceID string `json:"workspace_id"`
		Trigger     string `json:"trigger"`
	}
	if json.Unmarshal(payload, &envelope) != nil || envelope.WorkspaceID == "" {
		return
	}
	body := map[string]any{
		"workspace_id": envelope.WorkspaceID,
		"reason":       err.Error(),
	}
	if envelope.Trigger != "" {
		body["trigger"] = envelope.Trigger
	}
	_ = sender.Send("sync.failed", body)
}

// resolveBindings 合并配置文件与命令行绑定，并在启动同步前拒绝指向同一目录的重复绑定（FR-T-08）。
//
// 命令行优先：它用于"这次临时指到另一个目录"（排障、演示），
// 不该被写进配置，也不该在下次启动后还生效。
func resolveBindings(config device.Config, cliValues []string) ([]sync.Binding, error) {
	byProject := make(map[int]sync.Binding, len(config.Bindings))
	for _, binding := range config.Bindings {
		byProject[binding.ProjectID] = sync.Binding{
			ProjectID: binding.ProjectID,
			LocalPath: binding.LocalPath,
		}
	}
	for _, cliValue := range cliValues {
		if strings.TrimSpace(cliValue) == "" {
			continue
		}
		projectID, localPath, err := parseBinding(cliValue)
		if err != nil {
			return nil, err
		}
		byProject[projectID] = sync.Binding{ProjectID: projectID, LocalPath: localPath}
	}
	bindings := make([]sync.Binding, 0, len(byProject))
	for _, binding := range byProject {
		bindings = append(bindings, binding)
	}
	if err := dirlock.DetectDuplicates(toBindingRefs(bindings)); err != nil {
		return nil, err
	}
	return bindings, nil
}

func toBindingRefs(bindings []sync.Binding) []dirlock.BindingRef {
	refs := make([]dirlock.BindingRef, 0, len(bindings))
	for _, b := range bindings {
		refs = append(refs, dirlock.BindingRef{ProjectID: b.ProjectID, LocalPath: b.LocalPath})
	}
	return refs
}

// parseBinding 解析 "42=D:\work\proj"。
//
// 按第一个 '=' 切：Windows 路径里可能有 '='，而项目 id 一定在等号左边。
func parseBinding(value string) (int, string, error) {
	left, right, found := strings.Cut(value, "=")
	if !found {
		return 0, "", fmt.Errorf("绑定格式应为 <projectId>=<本地目录>，收到 %q", value)
	}
	projectID, err := strconv.Atoi(strings.TrimSpace(left))
	if err != nil || projectID <= 0 {
		return 0, "", fmt.Errorf("绑定里的 projectId 不合法：%q", left)
	}
	localPath := strings.TrimSpace(right)
	if localPath == "" {
		return 0, "", fmt.Errorf("绑定里缺少本地目录")
	}
	return projectID, localPath, nil
}

// reconcilePending 仅针对服务端 hello_ack 声明的待办项目兜底对账。
// 关闭 L2 且无手动排队时 pending_counts=0，不再无差别重拉已被取消的自动变更。
func reconcilePending(ctx context.Context, client *sync.Client, bindings []sync.Binding, pendingCount int, pendingWorkspaceIDs []string) {
	if pendingCount <= 0 && len(pendingWorkspaceIDs) == 0 {
		return
	}
	// 让服务端 flush() 发来的带 trigger 通知优先抵达，避免主动兜底掩盖手动/自动标记。
	if !sleepWithContext(ctx, 250*time.Millisecond) {
		return
	}

	allowed := make(map[string]struct{}, len(pendingWorkspaceIDs))
	for _, wsID := range pendingWorkspaceIDs {
		allowed[wsID] = struct{}{}
	}
	step := 0
	for _, binding := range bindings {
		if ctx.Err() != nil {
			return
		}
		wsID := fmt.Sprint(binding.ProjectID)
		if len(allowed) > 0 {
			if _, ok := allowed[wsID]; !ok {
				continue
			}
		}
		if step > 0 && !sleepWithContext(ctx, 500*time.Millisecond) {
			return
		}
		step++
		if err := client.Pull(ctx, wsID); err != nil && ctx.Err() == nil {
			fmt.Fprintf(os.Stderr, "[sync] workspace %d 拉取失败：%v\n", binding.ProjectID, err)
		}
	}
}

func sleepWithContext(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// daemonStateDir 是 journal 与下载缓存的根目录。
//
// override 非空时直接采用它（安装器把用户选定的存储位置传给 desktop-service）；
// 空串走默认位置。
func daemonStateDir(override string) (string, error) {
	base := strings.TrimSpace(override)
	if base == "" {
		base = device.DefaultStateDir()
	}
	if err := os.MkdirAll(base, 0o700); err != nil {
		return "", fmt.Errorf("create state dir: %w", err)
	}
	return base, nil
}
