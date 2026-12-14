// 唯一职责：工作台路径移动（POST /api/workspace/move）。
//
// 路径安全完全复用 resolveWorkspaceTarget（SafeRelPath + ResolveTarget），
// 源与目标父目录、目标完整路径均经过校验；目标已存在返回 409 不覆盖；
// 优先 os.Rename，仅在跨卷失败时回退为流式复制 + 删除并明确错误码。
package tray

import (
	"errors"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// WorkspaceMoveRequest 是移动请求体；To 是目标父目录，空串表示工作区根目录。
type WorkspaceMoveRequest struct {
	ProjectID int    `json:"projectId"`
	From      string `json:"from"`
	To        string `json:"to"`
}

const windowsErrNotSameDevice syscall.Errno = 17

// serveWorkspaceMove 处理 POST /api/workspace/move。
func serveWorkspaceMove(w http.ResponseWriter, r *http.Request, hub *StateHub, opts UIServerOptions) {
	var req WorkspaceMoveRequest
	if !requireAuthorizedJSONActionAs(w, r, opts.Sessions, CapabilityWorkspaceWrite, &req, nil) {
		return
	}
	fromRel, fromTarget, fromInfo, toParentRel, destRel, destTarget, actionErr := prepareWorkspaceMove(hub, req)
	if actionErr != nil {
		writeWorkspaceError(w, actionErr)
		return
	}
	_ = toParentRel
	_ = fromRel

	if actionErr := movePathBetweenTargets(fromTarget, destTarget, fromInfo.IsDir(), os.Rename); actionErr != nil {
		writeWorkspaceError(w, actionErr)
		return
	}
	writeJSONResponse(w, http.StatusOK, WorkspacePathResult{Path: destRel}, false, false)
}

func prepareWorkspaceMove(hub *StateHub, req WorkspaceMoveRequest) (
	fromRel, fromTarget string,
	fromInfo os.FileInfo,
	toParentRel, destRel, destTarget string,
	actionErr *ActionError,
) {
	fromRel, fromTarget, actionErr = resolveWorkspaceTarget(hub, req.ProjectID, req.From)
	if actionErr != nil {
		return
	}
	toParentTarget := ""
	if req.To == "" {
		root, rootErr := workspaceRoot(hub, req.ProjectID)
		if rootErr != nil {
			actionErr = rootErr
			return
		}
		toParentRel = ""
		toParentTarget = root
	} else {
		toParentRel, toParentTarget, actionErr = resolveWorkspaceTarget(hub, req.ProjectID, req.To)
		if actionErr != nil {
			return
		}
	}

	fromInfo, actionErr = statWorkspaceTarget(fromTarget)
	if actionErr != nil {
		return
	}
	if fromInfo.Mode()&os.ModeSymlink != 0 {
		actionErr = &ActionError{StatusCode: http.StatusBadRequest, Code: "unsafe_path", Message: "拒绝移动符号链接"}
		return
	}

	parentInfo, actionErr := statWorkspaceTarget(toParentTarget)
	if actionErr != nil {
		if actionErr.Code == "not_found" {
			actionErr = &ActionError{StatusCode: http.StatusNotFound, Code: "not_found", Message: "目标目录不存在"}
		}
		return
	}
	if parentInfo.Mode()&os.ModeSymlink != 0 {
		actionErr = &ActionError{StatusCode: http.StatusBadRequest, Code: "unsafe_path", Message: "目标目录不能是符号链接"}
		return
	}
	if !parentInfo.IsDir() {
		actionErr = &ActionError{StatusCode: http.StatusBadRequest, Code: "invalid_request", Message: "目标路径不是目录"}
		return
	}

	if fromInfo.IsDir() && (toParentRel == fromRel || strings.HasPrefix(toParentRel, fromRel+"/")) {
		actionErr = &ActionError{StatusCode: http.StatusBadRequest, Code: "invalid_request", Message: "不能把目录移动到自身或子目录下"}
		return
	}

	baseName := filepath.Base(fromTarget)
	rawDestRel := baseName
	if toParentRel != "" {
		rawDestRel = toParentRel + "/" + baseName
	}
	destRel, destTarget, actionErr = resolveWorkspaceTarget(hub, req.ProjectID, rawDestRel)
	if actionErr != nil {
		return
	}
	if destRel == fromRel {
		actionErr = &ActionError{StatusCode: http.StatusBadRequest, Code: "invalid_request", Message: "目标位置与原位置相同"}
		return
	}

	if _, statErr := statWorkspaceTarget(destTarget); statErr == nil {
		actionErr = &ActionError{StatusCode: http.StatusConflict, Code: "already_exists", Message: "目标路径已存在"}
		return
	} else if statErr.Code != "not_found" {
		actionErr = statErr
		return
	}
	return
}

func movePathBetweenTargets(fromTarget, destTarget string, isDir bool, renameFn func(string, string) error) *ActionError {
	err := renameFn(fromTarget, destTarget)
	if err == nil {
		return nil
	}
	if !isCrossDeviceError(err) {
		return &ActionError{StatusCode: http.StatusBadRequest, Code: "move_failed", Message: "移动失败：" + err.Error()}
	}
	return crossDeviceMove(fromTarget, destTarget, isDir)
}

func isCrossDeviceError(err error) bool {
	if errors.Is(err, syscall.EXDEV) {
		return true
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return errno == syscall.EXDEV || errno == windowsErrNotSameDevice
	}
	return false
}

func crossDeviceMove(fromTarget, destTarget string, isDir bool) *ActionError {
	if !isDir {
		info, statErr := os.Lstat(fromTarget)
		if statErr != nil {
			return &ActionError{StatusCode: http.StatusInternalServerError, Code: "cross_device_copy_failed", Message: "跨卷复制读取源文件失败"}
		}
		if copyErr := copyRegularFile(fromTarget, destTarget, info.Mode().Perm()); copyErr != nil {
			_ = os.Remove(destTarget)
			log.Printf("[workspace] 跨卷复制文件失败：%v", copyErr)
			return &ActionError{StatusCode: http.StatusInternalServerError, Code: "cross_device_copy_failed", Message: "跨卷复制文件失败"}
		}
		if rmErr := os.Remove(fromTarget); rmErr != nil {
			log.Printf("[workspace] 跨卷移动清理源文件失败：%v", rmErr)
			return &ActionError{StatusCode: http.StatusInternalServerError, Code: "cross_device_cleanup_failed", Message: "文件已复制到目标，但删除源文件失败"}
		}
		return nil
	}

	if actionErr := copyDirTreeSafe(fromTarget, destTarget); actionErr != nil {
		_ = os.RemoveAll(destTarget)
		return actionErr
	}
	if rmErr := os.RemoveAll(fromTarget); rmErr != nil {
		log.Printf("[workspace] 跨卷移动清理源目录失败：%v", rmErr)
		return &ActionError{StatusCode: http.StatusInternalServerError, Code: "cross_device_cleanup_failed", Message: "目录已复制到目标，但删除源目录失败"}
	}
	return nil
}

func copyDirTreeSafe(srcRoot, dstRoot string) *ActionError {
	var symlinkHit bool
	walkErr := filepath.WalkDir(srcRoot, func(srcPath string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&os.ModeSymlink != 0 {
			symlinkHit = true
			return errors.New("symlink rejected")
		}
		rel, relErr := filepath.Rel(srcRoot, srcPath)
		if relErr != nil {
			return relErr
		}
		dstPath := dstRoot
		if rel != "." {
			dstPath = filepath.Join(dstRoot, rel)
		}
		info, infoErr := d.Info()
		if infoErr != nil {
			return infoErr
		}
		if d.IsDir() {
			return os.MkdirAll(dstPath, info.Mode().Perm())
		}
		return copyRegularFile(srcPath, dstPath, info.Mode().Perm())
	})
	if symlinkHit {
		return &ActionError{StatusCode: http.StatusBadRequest, Code: "unsafe_path", Message: "目录包含符号链接，拒绝跨卷移动"}
	}
	if walkErr != nil {
		log.Printf("[workspace] 跨卷复制目录失败：%v", walkErr)
		return &ActionError{StatusCode: http.StatusInternalServerError, Code: "cross_device_copy_failed", Message: "跨卷复制目录失败"}
	}
	return nil
}

func copyRegularFile(srcPath, dstPath string, mode fs.FileMode) error {
	src, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer src.Close()

	dst, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close()
		return err
	}
	if err := dst.Sync(); err != nil {
		_ = dst.Close()
		return err
	}
	return dst.Close()
}
