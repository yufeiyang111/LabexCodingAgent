package tray

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

func doJSONGet(t *testing.T, endpoint, origin string, cookies ...*http.Cookie) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	for _, c := range cookies {
		if c != nil {
			req.AddCookie(c)
		}
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("Do GET %s: %v", endpoint, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp, string(raw)
}

func sessionCookieWithCaps(t *testing.T, srv *UIServer, origin string, caps ...SessionCapability) *http.Cookie {
	t.Helper()
	grant, err := srv.Sessions().IssueBootstrap("", caps...)
	if err != nil {
		t.Fatalf("IssueBootstrap: %v", err)
	}
	return exchangeSessionViaHTTP(t, srv.URL(), origin, grant.BootstrapToken)
}

func TestPairEndpointRequiresPairCapabilityAndDelegates(t *testing.T) {
	var seen PairRequest
	srv, _, origin := startActionTestUIServer(t, nil, UIServerOptions{
		OnPair: func(_ context.Context, req PairRequest) (PairResult, *ActionError) {
			seen = req
			return PairResult{Paired: true, DeviceID: "dev-1", DeviceName: "PC", ServerURL: req.ServerURL}, nil
		},
	})

	syncOnly := sessionCookieWithCaps(t, srv, origin, CapabilitySync)
	resp, body := doJSONPost(t, srv.URL()+"api/pair", "", origin, "application/json",
		`{"serverUrl":"https://labex.example.com","code":"ABCD-1234"}`, syncOnly)
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(body, "insufficient_capability") {
		t.Fatalf("缺少 pair 权限必须 403：%d %s", resp.StatusCode, body)
	}

	paired := sessionCookieWithCaps(t, srv, origin, CapabilityPair)
	resp, body = doJSONPost(t, srv.URL()+"api/pair", "", origin, "application/json",
		`{"serverUrl":"https://labex.example.com","code":"ABCD-1234"}`, paired)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("pair 必须 200：%d %s", resp.StatusCode, body)
	}
	// 配对码原样交给 PairingClient：UI 与 handler 都不得再实现一遍规范化。
	if seen.ServerURL != "https://labex.example.com" || seen.Code != "ABCD-1234" {
		t.Fatalf("请求必须原样透传：%+v", seen)
	}
	var result PairResult
	if err := json.Unmarshal([]byte(body), &result); err != nil {
		t.Fatalf("decode pair result: %v", err)
	}
	if !result.Paired || result.DeviceID != "dev-1" {
		t.Fatalf("pair 响应不对：%+v", result)
	}
	if strings.Contains(strings.ToLower(body), "refreshtoken") || strings.Contains(body, "ABCD-1234") {
		t.Fatalf("pair 响应不得回显凭据或配对码：%s", body)
	}
}

func TestPairEndpointMapsStableErrorsAndRejectsBadRequests(t *testing.T) {
	srv, _, origin := startActionTestUIServer(t, nil, UIServerOptions{
		OnPair: func(context.Context, PairRequest) (PairResult, *ActionError) {
			return PairResult{}, &ActionError{StatusCode: http.StatusConflict, Code: "already_paired", Message: "本机已配对"}
		},
	})
	cookie := sessionCookieWithCaps(t, srv, origin, CapabilityPair)

	resp, body := doJSONPost(t, srv.URL()+"api/pair", "", origin, "application/json",
		`{"serverUrl":"https://labex.example.com","code":"ABCD-1234"}`, cookie)
	if resp.StatusCode != http.StatusConflict || !strings.Contains(body, "already_paired") {
		t.Fatalf("已配对必须 409 already_paired：%d %s", resp.StatusCode, body)
	}

	for _, bad := range []string{
		`{"serverUrl":"","code":"ABCD-1234"}`,
		`{"serverUrl":"https://labex.example.com","code":""}`,
		`{"serverUrl":"ftp://labex.example.com","code":"ABCD-1234"}`,
		`{"serverUrl":"https://labex.example.com","code":"ABCD-1234","extra":1}`,
		`not-json`,
	} {
		resp, body = doJSONPost(t, srv.URL()+"api/pair", "", origin, "application/json", bad, cookie)
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, "invalid_request") {
			t.Fatalf("非法请求必须 400 invalid_request：%q -> %d %s", bad, resp.StatusCode, body)
		}
	}

	resp, body = doJSONPost(t, srv.URL()+"api/pair", "", "", "application/json",
		`{"serverUrl":"https://labex.example.com","code":"ABCD-1234"}`, cookie)
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(body, "forbidden_origin") {
		t.Fatalf("缺 Origin 必须 403：%d %s", resp.StatusCode, body)
	}
}

func TestUnpairEndpointRequiresPairCapability(t *testing.T) {
	var calls atomic.Int32
	srv, _, origin := startActionTestUIServer(t, nil, UIServerOptions{
		OnUnpair: func(context.Context) (UnpairResult, *ActionError) {
			calls.Add(1)
			return UnpairResult{Paired: false}, nil
		},
	})

	noCap := sessionCookieWithCaps(t, srv, origin, CapabilitySync)
	resp, _ := doJSONPost(t, srv.URL()+"api/unpair", "", origin, "application/json", `{}`, noCap)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("缺少 pair 权限必须 403：%d", resp.StatusCode)
	}
	if calls.Load() != 0 {
		t.Fatal("无权限时不得调用 unpair")
	}

	cookie := sessionCookieWithCaps(t, srv, origin, CapabilityPair)
	resp, body := doJSONPost(t, srv.URL()+"api/unpair", "", origin, "application/json", `{}`, cookie)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `"paired":false`) {
		t.Fatalf("unpair 必须 200：%d %s", resp.StatusCode, body)
	}
	if calls.Load() != 1 {
		t.Fatalf("unpair 必须只调用一次，实际 %d", calls.Load())
	}
}

func TestSettingsEndpointsRequireSettingsCapability(t *testing.T) {
	stateDir := newStateDirWithUsage(t)
	useFakeSettingsRegistry(t, &fakeSettingsRegistry{})
	srv, _, origin := startActionTestUIServer(t, nil, UIServerOptions{
		OnReadSettings: func(context.Context) (SettingsSnapshot, *ActionError) {
			snapshot, err := ReadSettings(stateDir)
			if err != nil {
				return SettingsSnapshot{}, err.(*ActionError)
			}
			return snapshot, nil
		},
		OnWriteSettings: func(_ context.Context, update SettingsUpdate) (SettingsUpdateResult, *ActionError) {
			result, err := ApplySettings(stateDir, update)
			if err != nil {
				return SettingsUpdateResult{}, err.(*ActionError)
			}
			return result, nil
		},
	})

	syncOnly := sessionCookieWithCaps(t, srv, origin, CapabilitySync)
	resp, _ := doJSONGet(t, srv.URL()+"api/settings", origin, syncOnly)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("缺少 settings 权限必须 403：%d", resp.StatusCode)
	}

	cookie := sessionCookieWithCaps(t, srv, origin, CapabilitySettings)
	resp, body := doJSONGet(t, srv.URL()+"api/settings", origin, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/settings 必须 200：%d %s", resp.StatusCode, body)
	}
	var snapshot SettingsSnapshot
	if err := json.Unmarshal([]byte(body), &snapshot); err != nil {
		t.Fatalf("decode settings: %v", err)
	}
	if snapshot.StateDir != stateDir || snapshot.Usage.Journal.Files != 2 {
		t.Fatalf("设置快照不对：%+v", snapshot)
	}

	// 匿名访问必须 401。
	anonResp, _ := doJSONGet(t, srv.URL()+"api/settings", origin)
	if anonResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("匿名 GET /api/settings 必须 401：%d", anonResp.StatusCode)
	}

	// 写设置：相对路径必须 400，且不得写注册表。
	resp, body = doJSONPost(t, srv.URL()+"api/settings", "", origin, "application/json",
		`{"stateDir":"relative\\path"}`, cookie)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, "invalid_request") {
		t.Fatalf("相对路径必须 400 invalid_request：%d %s", resp.StatusCode, body)
	}

	// 空更新必须 400。
	resp, body = doJSONPost(t, srv.URL()+"api/settings", "", origin, "application/json", `{}`, cookie)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, "invalid_request") {
		t.Fatalf("空更新必须 400：%d %s", resp.StatusCode, body)
	}
}

func TestStorageCleanEndpointMapsActionErrors(t *testing.T) {
	srv, _, origin := startActionTestUIServer(t, nil, UIServerOptions{
		OnCleanStorage: func(_ context.Context, req StorageCleanRequest) (StorageCleanResult, *ActionError) {
			if req.Target == cleanTargetUICache {
				return StorageCleanResult{}, &ActionError{StatusCode: http.StatusConflict, Code: "ui_cache_busy", Message: "请先关闭所有窗口"}
			}
			return StorageCleanResult{Target: req.Target, Scope: req.Scope, RemovedRows: 3}, nil
		},
	})
	cookie := sessionCookieWithCaps(t, srv, origin, CapabilitySettings)

	resp, body := doJSONPost(t, srv.URL()+"api/storage/clean", "", origin, "application/json",
		`{"target":"stats","scope":"all"}`, cookie)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `"removedRows":3`) {
		t.Fatalf("清理统计必须 200：%d %s", resp.StatusCode, body)
	}

	resp, body = doJSONPost(t, srv.URL()+"api/storage/clean", "", origin, "application/json",
		`{"target":"ui-cache"}`, cookie)
	if resp.StatusCode != http.StatusConflict || !strings.Contains(body, "ui_cache_busy") {
		t.Fatalf("窗口占用必须 409 ui_cache_busy：%d %s", resp.StatusCode, body)
	}
}

func TestNewEndpointsReturn401AfterSessionRevoked(t *testing.T) {
	srv, _, origin := startActionTestUIServer(t, nil, UIServerOptions{
		OnPair: func(context.Context, PairRequest) (PairResult, *ActionError) {
			return PairResult{}, nil
		},
		OnUnpair: func(context.Context) (UnpairResult, *ActionError) {
			return UnpairResult{}, nil
		},
		OnReadSettings: func(context.Context) (SettingsSnapshot, *ActionError) {
			return SettingsSnapshot{}, nil
		},
		OnWriteSettings: func(context.Context, SettingsUpdate) (SettingsUpdateResult, *ActionError) {
			return SettingsUpdateResult{}, nil
		},
		OnCleanStorage: func(context.Context, StorageCleanRequest) (StorageCleanResult, *ActionError) {
			return StorageCleanResult{}, nil
		},
	})
	cookie := sessionCookieWithCaps(t, srv, origin, CapabilityPair, CapabilitySettings)
	srv.Sessions().RevokeAll()

	for _, endpoint := range []string{"api/pair", "api/unpair", "api/storage/clean"} {
		resp, body := doJSONPost(t, srv.URL()+endpoint, "", origin, "application/json", `{}`, cookie)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%s 撤销后必须 401：%d %s", endpoint, resp.StatusCode, body)
		}
	}
	resp, body := doJSONGet(t, srv.URL()+"api/settings", origin, cookie)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("GET /api/settings 撤销后必须 401：%d %s", resp.StatusCode, body)
	}
	resp, body = doJSONPost(t, srv.URL()+"api/settings", "", origin, "application/json", `{"autoStart":true}`, cookie)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("POST /api/settings 撤销后必须 401：%d %s", resp.StatusCode, body)
	}
}

func TestNewEndpointsReturn503WhenNotWired(t *testing.T) {
	srv, _, origin := startActionTestUIServer(t, nil, UIServerOptions{})
	cookie := sessionCookieWithCaps(t, srv, origin, CapabilityPair, CapabilitySettings)

	for _, endpoint := range []string{"api/pair", "api/unpair", "api/storage/clean"} {
		resp, _ := doJSONPost(t, srv.URL()+endpoint, "", origin, "application/json", `{}`, cookie)
		if resp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("%s 未接线必须 503：%d", endpoint, resp.StatusCode)
		}
	}
	resp, _ := doJSONGet(t, srv.URL()+"api/settings", origin, cookie)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("GET /api/settings 未接线必须 503：%d", resp.StatusCode)
	}
}

func TestUIActionBodyLimitCoversWorkspaceWrites(t *testing.T) {
	// 写文件接口要传整份内容，JSON 编码还会让引号、换行、非 ASCII 字符膨胀，
	// 所以请求体上限必须高于单文件上限：否则「能打开但存不回去」。
	if MaxUIActionBodyBytes <= workspaceMaxFileBytes {
		t.Fatalf("请求体上限必须高于单文件上限：body=%d file=%d",
			MaxUIActionBodyBytes, workspaceMaxFileBytes)
	}
	// 单文件上限必须高于 Monaco 的降级阈值（20 MB / 30 万行），
	// 否则「大文件能打开但不着色」这一档不存在，用户只会看到 413。
	if workspaceMaxFileBytes <= 20<<20 {
		t.Fatalf("单文件上限必须高于 Monaco 的 20 MB 降级阈值：%d", workspaceMaxFileBytes)
	}

	var seenLen int
	srv, _, origin := startActionTestUIServer(t, nil, UIServerOptions{
		OnPair: func(_ context.Context, req PairRequest) (PairResult, *ActionError) {
			seenLen = len(req.Code)
			return PairResult{Paired: true}, nil
		},
	})
	cookie := sessionCookieWithCaps(t, srv, origin, CapabilityPair)

	// 4 MB 请求体必须能读到 handler。
	bigCode := strings.Repeat("A", 4*1024*1024)
	payload, err := json.Marshal(PairRequest{ServerURL: "https://labex.example.com", Code: bigCode})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	resp, body := doJSONPost(t, srv.URL()+"api/pair", "", origin, "application/json", string(payload), cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("4 MB 请求体必须被接受：%d %s", resp.StatusCode, body)
	}
	if seenLen != len(bigCode) {
		t.Fatalf("请求体必须完整送达 handler：%d", seenLen)
	}
}
