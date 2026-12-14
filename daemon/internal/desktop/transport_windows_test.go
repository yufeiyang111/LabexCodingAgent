//go:build windows

package desktop

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func contextWithShortTimeout() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 150*time.Millisecond)
}

// TestCurrentUserSDDLShapeIsExactlyOneAllowACEForCurrentUser 按结构断言
// Listen 实际使用的 SDDL：受保护 DACL、恰好一条 allow ACE、只授予当前用户。
//
// 不用裸子串匹配宽泛主体：S-1-5-2（Network）是真实用户 SID S-1-5-21-… 的前缀，
// 裸 Contains 会误命中。
func TestCurrentUserSDDLShapeIsExactlyOneAllowACEForCurrentUser(t *testing.T) {
	sddl, err := currentUserSDDL()
	if err != nil {
		t.Fatalf("currentUserSDDL: %v", err)
	}
	currentUser, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatalf("读取当前用户 SID 失败：%v", err)
	}

	want := "D:P(A;;GA;;;" + currentUser.User.Sid.String() + ")"
	if sddl != want {
		t.Fatalf("SDDL 形状必须精确为 %q，实际 %q", want, sddl)
	}
	// D:P = DACL 存在且受保护（不继承）；D:PAI / D:(A… 都表示带继承标志。
	if !strings.HasPrefix(sddl, "D:P(") {
		t.Fatalf("DACL 必须是受保护且无继承（D:P），实际：%s", sddl)
	}
	if strings.Count(sddl, ";;;") != 1 {
		t.Fatalf("SDDL 必须恰好一条 ACE：%s", sddl)
	}

	for _, broad := range []string{
		"S-1-1-0",      // Everyone
		"S-1-5-11",     // Authenticated Users
		"S-1-5-32-545", // Users
		"S-1-5-2",      // Network
		"S-1-5-32-546", // Guests
	} {
		sid, err := windows.StringToSid(broad)
		if err != nil {
			t.Fatalf("StringToSid(%s): %v", broad, err)
		}
		if strings.Contains(sddl, ";;;"+sid.String()+")") {
			t.Fatalf("SDDL 不得把权限授予宽泛主体 %s：%s", broad, sddl)
		}
	}
}

// TestCurrentUserSDDLIsAcceptedByWindowsSecurityDescriptor 验证该 SDDL 能被
// Windows 解析成合法安全描述符，并确实只含一条授予当前用户的 allow ACE。
//
// 这是本测试能在单元层做到的最强验证：go-winio 的 listenerRoutine 会让管道实例
// 持续处于 ConnectNamedPipe 等待态，因此无论按名（GetNamedSecurityInfo）还是自行
// CreateFile 按句柄读取已监听管道，都会得到 ERROR_PIPE_BUSY，读不到真实管道 ACL。
// 管道实际生效的 ACL 只能由 G6 的跨用户实机验收确认。
func TestCurrentUserSDDLIsAcceptedByWindowsSecurityDescriptor(t *testing.T) {
	sddl, err := currentUserSDDL()
	if err != nil {
		t.Fatalf("currentUserSDDL: %v", err)
	}
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		t.Fatalf("Windows 拒绝该 SDDL：%v", err)
	}
	if !sd.IsValid() {
		t.Fatal("生成的安全描述符必须有效")
	}

	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatalf("安全描述符没有 DACL：%v", err)
	}
	if dacl.AceCount != 1 {
		t.Fatalf("DACL 必须恰好 1 条 ACE，实际 %d 条", dacl.AceCount)
	}

	var ace *windows.ACCESS_ALLOWED_ACE
	if err := windows.GetAce(dacl, 0, &ace); err != nil {
		t.Fatalf("GetAce: %v", err)
	}
	if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
		t.Fatalf("ACE 类型必须是 ACCESS_ALLOWED，实际 %d", ace.Header.AceType)
	}
	// GA（GENERIC_ALL）在这个结构里以通用位保存；管道对象上会被展开成 FILE_ALL_ACCESS。
	if ace.Mask&windows.GENERIC_ALL == 0 {
		t.Fatalf("ACE 必须授予 GENERIC_ALL，实际掩码 0x%x", ace.Mask)
	}

	currentUser, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatalf("读取当前用户 SID 失败：%v", err)
	}
	// Windows 会把本机内置管理员 SID（RID -500）在 sd.String() 中缩写为 "LA"，
	// 因此这里直接比对解析出的 ACE 二进制 SID，而非字符串包含。
	aceSID := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
	if !aceSID.Equals(currentUser.User.Sid) {
		t.Fatalf("DACL 必须授予当前用户 %s，实际 ACE SID：%s（SDDL：%s）",
			currentUser.User.Sid.String(), aceSID.String(), sd.String())
	}
}

// TestListenSucceedsWithCurrentUserOnlySDDL 验证带该 SDDL 的管道能正常创建并服务连接，
// 即 SDDL 不会让 Listen 失败。
func TestListenSucceedsWithCurrentUserOnlySDDL(t *testing.T) {
	endpoint := Endpoint(t.TempDir())
	listener, err := Listen(endpoint)
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer func() { _ = listener.Close() }()

	served := serveOnceInBackground(t, listener)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	conn, err := Dial(ctx, endpoint)
	if err != nil {
		t.Fatalf("当前用户必须能连接自己的管道：%v", err)
	}
	<-served
	_ = conn.Close()
}

// TestDialReportsNotRespondingWhenPipeExistsButNobodyAccepts 验证端点存在但
// service 没有 Accept 时，launcher 得到「未响应」而不是「无 service」——
// 后者会让 launcher 另起第二个 service。
func TestDialReportsNotRespondingWhenPipeExistsButNobodyAccepts(t *testing.T) {
	endpoint := Endpoint(t.TempDir())
	listener, err := Listen(endpoint)
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer func() { _ = listener.Close() }()

	ctx, cancel := contextWithShortTimeout()
	defer cancel()
	_, err = Dial(ctx, endpoint)
	if err == nil {
		t.Fatal("未 Accept 的管道在超时后不得返回连接")
	}
	if !errors.Is(err, ErrServiceNotResponding) {
		t.Fatalf("端点存在但未响应时必须返回 ErrServiceNotResponding，实际：%v", err)
	}
	if errors.Is(err, ErrServiceUnavailable) {
		t.Fatalf("不得判定为「无 service」：%v", err)
	}
}
