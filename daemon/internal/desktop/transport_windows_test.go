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

// TestNamedPipeDACLGrantsOnlyCurrentUser 验证管道的 DACL 恰好只有一条 ACE，
// 且只授予当前用户；没有任何 Everyone / Users / Network / Authenticated Users 条目。
//
// 跨用户实际拒绝仍需第二个本地标准用户或干净 VM 验收（G0 未完成项），
// 这里只验证 ACL 结构本身没有开口子。
func TestNamedPipeDACLGrantsOnlyCurrentUser(t *testing.T) {
	endpoint := Endpoint(t.TempDir())
	listener, err := Listen(endpoint)
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer func() { _ = listener.Close() }()
	// 没有实例进入监听态时，任何按名打开管道的调用都会得到 ERROR_PIPE_BUSY。
	acceptInBackground(t, listener)

	sd, err := windows.GetNamedSecurityInfo(endpoint, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatalf("读取管道 DACL 失败：%v", err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatalf("管道没有 DACL：%v", err)
	}
	if dacl.AceCount != 1 {
		t.Fatalf("管道 DACL 必须恰好 1 条 ACE，实际 %d", dacl.AceCount)
	}

	var ace *windows.ACCESS_ALLOWED_ACE
	if err := windows.GetAce(dacl, 0, &ace); err != nil {
		t.Fatalf("GetAce: %v", err)
	}
	if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
		t.Fatalf("ACE 类型必须是 ACCESS_ALLOWED，实际 %d", ace.Header.AceType)
	}
	// GA（GENERIC_ALL）在管道对象上被展开成 FILE_ALL_ACCESS(0x1F01FF) 后存储，
	// 因此这里断言展开后的具体掩码，而不是 GENERIC_ALL 常量本身。
	const fileAllAccess = 0x1F01FF
	if ace.Mask != fileAllAccess {
		t.Fatalf("ACE 掩码必须是 FILE_ALL_ACCESS(0x%x)，实际 0x%x", fileAllAccess, ace.Mask)
	}

	allowedSID := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
	currentUser, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatalf("读取当前用户 SID 失败：%v", err)
	}
	if !windows.EqualSid(allowedSID, currentUser.User.Sid) {
		t.Fatalf("唯一 ACE 必须授予当前用户，实际授予 %s，当前用户 %s",
			allowedSID.String(), currentUser.User.Sid.String())
	}

	for _, broad := range []string{
		"S-1-1-0",     // Everyone
		"S-1-5-11",    // Authenticated Users
		"S-1-5-32-545", // Users
		"S-1-5-2",     // Network
		"S-1-5-32-546", // Guests
	} {
		sid, err := windows.StringToSid(broad)
		if err != nil {
			t.Fatalf("StringToSid(%s): %v", broad, err)
		}
		if windows.EqualSid(allowedSID, sid) {
			t.Fatalf("管道不得授权给宽泛主体 %s", broad)
		}
	}
}

// TestNamedPipeDACLIsProtectedWithoutInheritance 验证 D:P：没有继承来的额外 ACE。
func TestNamedPipeDACLIsProtectedWithoutInheritance(t *testing.T) {
	endpoint := Endpoint(t.TempDir())
	listener, err := Listen(endpoint)
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer func() { _ = listener.Close() }()
	acceptInBackground(t, listener)

	sd, err := windows.GetNamedSecurityInfo(endpoint, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatalf("读取管道 DACL 失败：%v", err)
	}
	sddl := sd.String()
	if !strings.Contains(sddl, "D:P") {
		t.Fatalf("管道 DACL 必须受保护且不带继承（D:P），实际 SDDL：%s", sddl)
	}
	if strings.Contains(sddl, "D:PAI") || strings.Contains(sddl, "D:(A") {
		t.Fatalf("管道 DACL 不得带继承标志，实际 SDDL：%s", sddl)
	}
}

// TestCurrentUserSDDLShapeIsExactlyOneAllowACEForCurrentUser 按结构断言 SDDL，
// 不用子串匹配（S-1-5-2 会误命中 S-1-5-21-… 形式的真实用户 SID）。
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
	// 精确形状已经排除了其他 ACE；这里只额外确认宽泛主体的 SID 字符串没有以
	// 独立 ACE 出现。S-1-5-2（Network）是 S-1-5-21-… 的前缀，不能用裸子串匹配，
	// 所以只检查以 ";;;" 结尾的 ACE 尾部。
	aceSuffix := ";;;" + currentUser.User.Sid.String() + ")"
	if strings.Count(sddl, aceSuffix) != 1 || strings.Count(sddl, ";;;") != 1 {
		t.Fatalf("SDDL 必须恰好一条 ACE：%s", sddl)
	}
	for _, broad := range []string{"S-1-1-0", "S-1-5-11", "S-1-5-32-545", "S-1-5-2", "S-1-5-32-546"} {
		sid, err := windows.StringToSid(broad)
		if err != nil {
			t.Fatalf("StringToSid(%s): %v", broad, err)
		}
		if strings.Contains(sddl, ";;;"+sid.String()+")") {
			t.Fatalf("SDDL 不得包含宽泛主体 %s：%s", broad, sddl)
		}
	}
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

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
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
