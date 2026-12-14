// 唯一职责：本地账户头像的同源读写与清理（GET / POST /api/account/avatar、POST /api/account/avatar/clear）。
//
// 头像仅保存在本机状态目录下（cloud 无头像字段，不与云端同步）；
// 严格校验 PNG / JPEG / WebP 文件魔数与体积上限，禁止 SVG / HTML，
// 以同源 HTTP 二进制响应服务，严格遵循 CSP default-src 'self'（不用 data: URI）。
package tray

import (
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
)

// AccountAvatarResult 是头像上传或清除后的状态响应。
type AccountAvatarResult struct {
	HasAvatar     bool  `json:"hasAvatar"`
	AvatarVersion int64 `json:"avatarVersion,omitempty"`
}

func avatarStateDir(hub *StateHub) string {
	if hub != nil {
		if dir := strings.TrimSpace(hub.Snapshot().StateDir); dir != "" {
			return dir
		}
	}
	return device.DefaultStateDir()
}

func accountAvatarPath(hub *StateHub) string {
	return filepath.Join(avatarStateDir(hub), accountAvatarFileName)
}

func isAllowedAvatarMIME(mimeType string) bool {
	switch mimeType {
	case "image/png", "image/jpeg", "image/webp":
		return true
	default:
		return false
	}
}

func detectAvatarMIME(data []byte) (string, bool) {
	if len(data) == 0 {
		return "", false
	}
	mimeType := http.DetectContentType(data)
	return mimeType, isAllowedAvatarMIME(mimeType)
}

func fillAvatarInfo(hub *StateHub, st *AccountStateResult) {
	if st == nil {
		return
	}
	path := accountAvatarPath(hub)
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() <= 0 || info.Size() > accountAvatarMaxBytes {
		st.HasAvatar = false
		st.AvatarVersion = 0
		return
	}
	st.HasAvatar = true
	st.AvatarVersion = info.ModTime().UnixNano()
}

func serveAccountAvatarGet(w http.ResponseWriter, r *http.Request, hub *StateHub, opts UIServerOptions) {
	if !requireAuthorizedSession(w, r, opts.Sessions, CapabilitySettings) {
		return
	}
	path := accountAvatarPath(hub)
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeAPIError(w, http.StatusNotFound, "avatar_not_found", "尚未设置本地头像")
			return
		}
		log.Printf("[account] 读取本地头像失败：%v", err)
		writeAPIError(w, http.StatusInternalServerError, "avatar_read_failed", "读取本地头像失败")
		return
	}
	if int64(len(data)) > accountAvatarMaxBytes {
		writeAPIError(w, http.StatusNotFound, "avatar_not_found", "本地头像文件异常")
		return
	}
	mimeType, ok := detectAvatarMIME(data)
	if !ok {
		writeAPIError(w, http.StatusNotFound, "avatar_not_found", "本地头像格式无效")
		return
	}
	w.Header().Set("Content-Type", mimeType)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func serveAccountAvatarUpload(w http.ResponseWriter, r *http.Request, hub *StateHub, opts UIServerOptions, hasOrigin bool) {
	if !requirePostWithOrigin(w, r, hasOrigin) {
		return
	}
	if !authorizeSessionRequest(w, r, opts.Sessions, CapabilitySettings) {
		return
	}
	limited := io.LimitReader(r.Body, accountAvatarMaxBytes+1)
	raw, err := io.ReadAll(limited)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "读取头像图片数据失败")
		return
	}
	if len(raw) == 0 {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "头像文件内容不能为空")
		return
	}
	if int64(len(raw)) > accountAvatarMaxBytes {
		writeAPIError(w, http.StatusRequestEntityTooLarge, "avatar_too_large", "头像图片不能超过 2 MB")
		return
	}
	if _, ok := detectAvatarMIME(raw); !ok {
		writeAPIError(w, http.StatusUnsupportedMediaType, "invalid_avatar_type", "仅支持 PNG、JPEG 或 WebP 格式头像")
		return
	}

	target := accountAvatarPath(hub)
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		log.Printf("[account] 创建头像目录失败：%v", err)
		writeAPIError(w, http.StatusInternalServerError, "avatar_save_failed", "保存本地头像失败")
		return
	}
	tmp, err := os.CreateTemp(dir, ".avatar-*.tmp")
	if err != nil {
		log.Printf("[account] 创建头像临时文件失败：%v", err)
		writeAPIError(w, http.StatusInternalServerError, "avatar_save_failed", "保存本地头像失败")
		return
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if _, err := tmp.Write(raw); err != nil {
		cleanup()
		writeAPIError(w, http.StatusInternalServerError, "avatar_save_failed", "写入头像文件失败")
		return
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		writeAPIError(w, http.StatusInternalServerError, "avatar_save_failed", "刷盘头像文件失败")
		return
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		writeAPIError(w, http.StatusInternalServerError, "avatar_save_failed", "保存头像文件失败")
		return
	}
	if err := os.Rename(tmpName, target); err != nil {
		_ = os.Remove(tmpName)
		log.Printf("[account] 替换本地头像失败：%v", err)
		writeAPIError(w, http.StatusInternalServerError, "avatar_save_failed", "保存本地头像失败")
		return
	}

	var st AccountStateResult
	fillAvatarInfo(hub, &st)
	writeJSONResponse(w, http.StatusOK, AccountAvatarResult{
		HasAvatar:     st.HasAvatar,
		AvatarVersion: st.AvatarVersion,
	}, false, false)
}

func serveAccountAvatarClear(w http.ResponseWriter, r *http.Request, hub *StateHub, opts UIServerOptions) {
	if !requireAuthorizedEmptyJSONAction(w, r, opts.Sessions, CapabilitySettings) {
		return
	}
	path := accountAvatarPath(hub)
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("[account] 清除本地头像失败：%v", err)
		writeAPIError(w, http.StatusInternalServerError, "avatar_clear_failed", "清除本地头像失败")
		return
	}
	writeJSONResponse(w, http.StatusOK, AccountAvatarResult{HasAvatar: false, AvatarVersion: 0}, false, false)
}
