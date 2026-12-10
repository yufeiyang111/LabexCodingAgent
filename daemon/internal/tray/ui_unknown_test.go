package tray

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
)

// TestUIShowsUnknownInsteadOfUnpairedWhenNeverRead 验证只读页面在
// 「暂时无法确认」时显示 unknown，而不是把空的 deviceId 显示成「未配对」。
func TestUIShowsUnknownInsteadOfUnpairedWhenNeverRead(t *testing.T) {
	hub := NewStateHub(AuthoritativeSources{
		DaemonVersion: "v-test",
		ReadIdentity: func() IdentitySnapshot {
			return IdentitySnapshot{
				Paired:          false,
				PairedKnown:     false,
				NeverRead:       true,
				CredentialError: "Linux Secret Service is unavailable",
			}
		},
		ReadBindings: func() ([]BindingStatus, error) { return nil, nil },
	})
	hub.RefreshFromSources()

	snap := hub.Snapshot()
	if snap.ConnectionState != ConnectionStateUnknown {
		t.Fatalf("必须投影为 unknown，实际 %q", snap.ConnectionState)
	}
	if snap.PairedKnown {
		t.Fatal("未知状态不得声称配对状态已知")
	}
	if snap.Paired {
		t.Fatal("未知状态不得声称已配对")
	}
	if snap.ConnectionLabel != "状态未知" {
		t.Fatalf("unknown 文案必须是「状态未知」，实际 %q", snap.ConnectionLabel)
	}
	if snap.ConnectionDetail == "" {
		t.Fatal("unknown 必须有可读说明")
	}

	// 页面代码必须依据 pairedKnown 区分「未知」与「未配对」。
	// 产物由 Vite 压缩过，字符串字面量保留但变量名可能被改短，
	// 所以断言文案而不是标识符。
	script := string(mustReadBuiltAsset(t, ".js"))
	if !strings.Contains(script, "pairedKnown") {
		t.Fatal("只读页面必须使用 pairedKnown 区分未知与未配对")
	}
	if !strings.Contains(script, "状态未知") {
		t.Fatal("只读页面必须有 unknown 的显示文案")
	}

	// unknown 必须有可用的状态色，不能落到未定义的 class。
	css := string(mustReadBuiltAsset(t, ".css"))
	if !strings.Contains(css, ".status-pill.is-unknown") {
		t.Fatal("样式必须定义 is-unknown 状态")
	}
}

// TestUIShowsUnpairedOnlyWhenConfirmed 验证只有确认无凭据时才显示「未配对」。
func TestUIShowsUnpairedOnlyWhenConfirmed(t *testing.T) {
	hub := NewStateHub(AuthoritativeSources{
		DaemonVersion: "v-test",
		ReadIdentity: func() IdentitySnapshot {
			return IdentitySnapshot{Paired: false, PairedKnown: true}
		},
		ReadBindings: func() ([]BindingStatus, error) { return nil, nil },
	})
	hub.RefreshFromSources()

	snap := hub.Snapshot()
	if snap.ConnectionState != ConnectionStateUnpaired {
		t.Fatalf("确认无凭据时必须投影为 unpaired，实际 %q", snap.ConnectionState)
	}
	if !snap.PairedKnown {
		t.Fatal("确认无凭据时 PairedKnown 必须为 true")
	}
}

// TestStatusEndpointStopsAcceptingDuringCleanup 验证 cleanup 期间只读状态接口
// 与静态页面全部返回 503，正常期间均返回 200。
func TestStatusEndpointStopsAcceptingDuringCleanup(t *testing.T) {
	hub := NewStateHub(AuthoritativeSources{DaemonVersion: "v-test"})
	hub.RefreshFromSources()
	srv, err := StartUIServer(hub)
	if err != nil {
		t.Fatalf("StartUIServer: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}()

	// 产物文件名带内容 hash，先解析 index.html 拿到实际的 css 路径。
	cssPath := extractAssetPath(string(mustReadEmbedded(t, "ui/dist/index.html")), ".css")
	if cssPath == "" {
		t.Fatal("index.html 未引用任何样式文件")
	}
	paths := []string{"api/status", "", cssPath}
	for _, p := range paths {
		resp, err := http.Get(srv.URL() + p)
		if err != nil {
			t.Fatalf("正常期间请求 %q：%v", p, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("正常期间请求 %q 必须返回 200，实际 %d", p, resp.StatusCode)
		}
	}

	hub.SetAcceptingRequests(false)
	for _, p := range paths {
		resp, err := http.Get(srv.URL() + p)
		if err != nil {
			t.Fatalf("cleanup 期间请求 %q：%v", p, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("cleanup 期间请求 %q 必须返回 503，实际 %d", p, resp.StatusCode)
		}
	}
}

// mustReadEmbedded 读取内嵌 UI 文件，供静态断言使用。
func mustReadEmbedded(t *testing.T, name string) []byte {
	t.Helper()
	content, err := embeddedUI.ReadFile(name)
	if err != nil {
		t.Fatalf("读取内嵌资源 %s：%v", name, err)
	}
	return content
}

// mustReadBuiltAsset 读取 Vite 产物里指定扩展名的那个文件。
//
// 产物文件名带内容 hash，所以从 index.html 解析出实际路径再读。
func mustReadBuiltAsset(t *testing.T, ext string) []byte {
	t.Helper()
	index := string(mustReadEmbedded(t, "ui/dist/index.html"))
	path := extractAssetPath(index, ext)
	if path == "" {
		t.Fatalf("index.html 未引用 %s 产物：%s", ext, index)
	}
	return mustReadEmbedded(t, "ui/dist/"+path)
}
