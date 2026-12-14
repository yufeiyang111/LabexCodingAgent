package tray

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func startAvatarTestServer(t *testing.T) (*UIServer, string, *http.Cookie, *http.Cookie) {
	t.Helper()
	stateDir := t.TempDir()
	sessions := NewUISessionManager(UISessionConfig{BootstrapTTL: 30 * time.Second, SessionTTL: time.Hour})
	hub := NewStateHub(AuthoritativeSources{StateDir: stateDir})

	srv, err := StartUIServerWithOptions(hub, UIServerOptions{
		Sessions: sessions,
		Account: &AccountHandlers{
			State: func(context.Context) (AccountStateResult, *ActionError) {
				return AccountStateResult{LoggedIn: true, UserID: 7, Username: "stu7", DefaultServerURL: "https://labexagent.123845.xyz"}, nil
			},
		},
	})
	if err != nil {
		t.Fatalf("StartUIServerWithOptions: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	})
	origin := strings.TrimSuffix(srv.URL(), "/")
	roGrant, _ := sessions.IssueBootstrap("ro", CapabilityWorkspaceRead)
	setGrant, _ := sessions.IssueBootstrap("set", CapabilitySettings)
	return srv, origin, exchangeSessionViaHTTP(t, srv.URL(), origin, roGrant.BootstrapToken), exchangeSessionViaHTTP(t, srv.URL(), origin, setGrant.BootstrapToken)
}

func TestAccountAvatarUploadGetClearAndValidation(t *testing.T) {
	srv, origin, noCapCookie, capCookie := startAvatarTestServer(t)
	avatarURL := srv.URL() + "api/account/avatar"
	clearURL := srv.URL() + "api/account/avatar/clear"
	stateURL := srv.URL() + "api/account/state"
	pngBytes := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x02\x00\x00\x00\x90wS\xde")

	// 1. 初始无头像 -> GET 404，state.hasAvatar=false
	req, _ := http.NewRequest(http.MethodGet, stateURL, nil)
	req.AddCookie(capCookie)
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		t.Fatalf("GET state: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || strings.Contains(string(body), `"hasAvatar":true`) {
		t.Fatalf("初始状态不应含头像：%d %s", resp.StatusCode, body)
	}

	reqGet, _ := http.NewRequest(http.MethodGet, avatarURL, nil)
	reqGet.AddCookie(capCookie)
	resp, _ = (&http.Client{Timeout: 5 * time.Second}).Do(reqGet)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("无头像时 GET 必须 404，实际 %d", resp.StatusCode)
	}

	// 2. 权限与 Origin 校验
	reqPostNoCap, _ := http.NewRequest(http.MethodPost, avatarURL, bytes.NewReader(pngBytes))
	reqPostNoCap.Header.Set("Origin", origin)
	reqPostNoCap.AddCookie(noCapCookie)
	resp, _ = (&http.Client{Timeout: 5 * time.Second}).Do(reqPostNoCap)
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("缺少 settings 权限必须 403，实际 %d", resp.StatusCode)
	}

	reqPostNoOrigin, _ := http.NewRequest(http.MethodPost, avatarURL, bytes.NewReader(pngBytes))
	reqPostNoOrigin.AddCookie(capCookie)
	resp, _ = (&http.Client{Timeout: 5 * time.Second}).Do(reqPostNoOrigin)
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("缺 Origin 必须 403，实际 %d", resp.StatusCode)
	}

	// 3. 拒绝 SVG / 脚本伪装与超限文件
	svgPayload := []byte("<svg onload=alert(1)></svg>")
	reqSVG, _ := http.NewRequest(http.MethodPost, avatarURL, bytes.NewReader(svgPayload))
	reqSVG.Header.Set("Origin", origin)
	reqSVG.AddCookie(capCookie)
	resp, body = doRawRequest(t, reqSVG)
	if resp.StatusCode != http.StatusUnsupportedMediaType || !strings.Contains(string(body), "invalid_avatar_type") {
		t.Fatalf("SVG 必须 415 invalid_avatar_type，实际 %d %s", resp.StatusCode, body)
	}

	tooLarge := append(bytes.Clone(pngBytes), make([]byte, accountAvatarMaxBytes)...)
	reqBig, _ := http.NewRequest(http.MethodPost, avatarURL, bytes.NewReader(tooLarge))
	reqBig.Header.Set("Origin", origin)
	reqBig.AddCookie(capCookie)
	resp, body = doRawRequest(t, reqBig)
	if resp.StatusCode != http.StatusRequestEntityTooLarge || !strings.Contains(string(body), "avatar_too_large") {
		t.Fatalf("超 2MB 必须 413 avatar_too_large，实际 %d %s", resp.StatusCode, body)
	}

	// 4. 上传合法 PNG -> 返回 hasAvatar=true，GET 可读出原字节，state 同步反映
	reqUpload, _ := http.NewRequest(http.MethodPost, avatarURL, bytes.NewReader(pngBytes))
	reqUpload.Header.Set("Origin", origin)
	reqUpload.AddCookie(capCookie)
	resp, body = doRawRequest(t, reqUpload)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("上传合法 PNG 失败：%d %s", resp.StatusCode, body)
	}
	var avRes AccountAvatarResult
	if err := json.Unmarshal(body, &avRes); err != nil || !avRes.HasAvatar || avRes.AvatarVersion == 0 {
		t.Fatalf("上传响应异常：%s %v", body, err)
	}

	reqRead, _ := http.NewRequest(http.MethodGet, avatarURL, nil)
	reqRead.AddCookie(capCookie)
	resp, gotImg := doRawRequest(t, reqRead)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "image/png" || !bytes.Equal(gotImg, pngBytes) {
		t.Fatalf("读取头像失败：%d ct=%s len=%d", resp.StatusCode, resp.Header.Get("Content-Type"), len(gotImg))
	}

	// 5. 清除头像后再次 GET -> 404
	resp, bodyStr := doJSONPost(t, clearURL, "", origin, "application/json", "{}", capCookie)
	if resp.StatusCode != http.StatusOK || !strings.Contains(bodyStr, `"hasAvatar":false`) {
		t.Fatalf("清除头像失败：%d %s", resp.StatusCode, bodyStr)
	}
	reqReadAfter, _ := http.NewRequest(http.MethodGet, avatarURL, nil)
	reqReadAfter.AddCookie(capCookie)
	resp, _ = doRawRequest(t, reqReadAfter)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("清除后 GET 必须 404，实际 %d", resp.StatusCode)
	}
}

func doRawRequest(t *testing.T, req *http.Request) (*http.Response, []byte) {
	t.Helper()
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		t.Fatalf("Do request: %v", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	return resp, raw
}
