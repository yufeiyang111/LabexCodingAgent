//go:build windows

package desktop

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

const (
	pipeNamePrefix  = `\\.\pipe\labex-agent-desktop-`
	pipeDialTimeout = 2 * time.Second
	pipeBufferBytes = 16 * 1024
)

// platformEndpoint 把 state directory 映射成命名管道路径。
func platformEndpoint(_ string, key string) string {
	return pipeNamePrefix + key
}

// currentUserSDDL 返回只允许当前交互用户访问的 SDDL。
//
// D:P 表示 DACL 存在且不被继承；唯一一条 ACE 授予当前用户 GENERIC_ALL。
// 不含 Everyone / Users / Network，因此其他本地用户既不能连接也不能枚举。
func currentUserSDDL() (string, error) {
	token := windows.GetCurrentProcessToken()
	user, err := token.GetTokenUser()
	if err != nil {
		return "", fmt.Errorf("读取当前用户 SID 失败：%w", err)
	}
	if user.User.Sid == nil {
		return "", errors.New("当前进程令牌没有用户 SID")
	}
	return "D:P(A;;GA;;;" + user.User.Sid.String() + ")", nil
}

// platformListen 创建命名管道 listener。
//
// 命名管道没有「残留文件」可回收：第一个实例用 FILE_CREATE 创建，第二个实例
// 创建同名管道必然失败，因此这里的任何错误都直接上报，不做接管尝试。
func platformListen(endpoint string) (net.Listener, error) {
	sddl, err := currentUserSDDL()
	if err != nil {
		return nil, err
	}
	listener, err := winio.ListenPipe(endpoint, &winio.PipeConfig{
		SecurityDescriptor: sddl,
		InputBufferSize:    pipeBufferBytes,
		OutputBufferSize:   pipeBufferBytes,
	})
	if err != nil {
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_FILE_EXISTS) ||
			errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
			return nil, fmt.Errorf("IPC 端点 %s 已被运行中的 desktop-service 占用", endpoint)
		}
		return nil, fmt.Errorf("监听 IPC 端点 %s 失败：%w", endpoint, err)
	}
	return listener, nil
}

func platformDial(ctx context.Context, endpoint string) (net.Conn, error) {
	dialCtx, cancel := context.WithTimeout(ctx, pipeDialTimeout)
	defer cancel()

	conn, err := winio.DialPipeContext(dialCtx, endpoint)
	if err == nil {
		return conn, nil
	}
	// 端点存在但一直 ERROR_PIPE_BUSY 时 tryDialPipe 会重试到超时，
	// 此时不能判定为「无 service」，否则 launcher 会另起第二个实例。
	if notResponding := endpointNotResponding(err); notResponding != nil {
		return nil, notResponding
	}
	switch {
	case errors.Is(err, windows.ERROR_FILE_NOT_FOUND), errors.Is(err, windows.ERROR_PATH_NOT_FOUND):
		return nil, ErrServiceUnavailable
	case errors.Is(err, windows.ERROR_ACCESS_DENIED):
		return nil, ErrServiceAccessDenied
	default:
		// 无法归类的失败不能算「无 service」：那样 launcher 会在端点已有
		// 未知状态对象时另起一个实例。
		return nil, fmt.Errorf("%w：连接 %s 失败：%v", ErrConnectFailed, endpoint, err)
	}
}
