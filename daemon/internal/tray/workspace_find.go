// 唯一职责：工作区路径与文件内容搜索（GET /api/workspace/find）。
//
// 安全边界完全复用既有原语：applier.SafeRelPath / ResolveTarget 拒绝越界与符号链接，
// workspaceIgnoredDirs 与文件树共用忽略目录清单，hasBinaryNul（探测前 8000 字节）复用
// workspace_file.go 的二进制判定，单文件上限与读写共用 workspaceMaxFileBytes。
package tray

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/applier"
)

// WorkspaceFindMatch 是单条文件名或内容命中记录。
type WorkspaceFindMatch struct {
	Path  string `json:"path"`
	Line  int    `json:"line,omitempty"`
	Text  string `json:"text,omitempty"`
	IsDir bool   `json:"isDir,omitempty"`
}

// WorkspaceFindResult 是 GET /api/workspace/find 的响应。
type WorkspaceFindResult struct {
	Matches      []WorkspaceFindMatch `json:"matches"`
	NextOffset   int                  `json:"nextOffset"`
	Truncated    bool                 `json:"truncated"`
	ScannedFiles int                  `json:"scannedFiles"`
}

type workspaceFindQuery struct {
	query         string
	queryLower    string
	mode          string
	limit         int
	offset        int
	caseSensitive bool
	includes      []string
}

// serveWorkspaceFind 处理 GET /api/workspace/find。
//
// 工作台只读接口通过 query 传 projectId / q / mode 等参数，因此复用允许 query 的
// requireAuthorizedSession（与 serveWorkspaceTree / serveWorkspaceFile 同一鉴权入口）。
func serveWorkspaceFind(w http.ResponseWriter, r *http.Request, hub *StateHub, opts UIServerOptions) {
	if !requireAuthorizedSession(w, r, opts.Sessions, CapabilityWorkspaceRead) {
		return
	}
	params, root, actionErr := parseWorkspaceFindRequest(r, hub)
	if actionErr != nil {
		writeWorkspaceError(w, actionErr)
		return
	}

	result, actionErr := walkWorkspaceFind(root, params)
	if actionErr != nil {
		writeWorkspaceError(w, actionErr)
		return
	}
	writeJSONResponse(w, http.StatusOK, result, false, false)
}

func parseWorkspaceFindRequest(r *http.Request, hub *StateHub) (workspaceFindQuery, string, *ActionError) {
	qValues := r.URL.Query()
	projectID, actionErr := parseWorkspaceProjectID(qValues.Get("projectId"))
	if actionErr != nil {
		return workspaceFindQuery{}, "", actionErr
	}
	root, actionErr := workspaceRoot(hub, projectID)
	if actionErr != nil {
		return workspaceFindQuery{}, "", actionErr
	}
	rootInfo, statErr := os.Stat(root)
	if statErr != nil {
		return workspaceFindQuery{}, "", &ActionError{StatusCode: http.StatusNotFound, Code: "not_found", Message: "工作区目录不存在"}
	}
	if !rootInfo.IsDir() {
		return workspaceFindQuery{}, "", &ActionError{StatusCode: http.StatusBadRequest, Code: "invalid_request", Message: "工作区根路径不是目录"}
	}

	q := qValues.Get("q")
	if strings.TrimSpace(q) == "" {
		return workspaceFindQuery{}, "", &ActionError{StatusCode: http.StatusBadRequest, Code: "invalid_request", Message: "搜索关键词 q 不能为空"}
	}
	mode := strings.TrimSpace(qValues.Get("mode"))
	if mode == "" {
		mode = "content"
	}
	if mode != "name" && mode != "content" {
		return workspaceFindQuery{}, "", &ActionError{StatusCode: http.StatusBadRequest, Code: "invalid_request", Message: "mode 必须是 name 或 content"}
	}

	limit := parseNonNegativeInt(qValues.Get("limit"), workspaceFindDefaultLimit)
	if limit <= 0 || limit > workspaceFindMaxLimit {
		limit = workspaceFindMaxLimit
	}
	offset := parseNonNegativeInt(qValues.Get("offset"), 0)

	rawCase := strings.TrimSpace(strings.ToLower(qValues.Get("caseSensitive")))
	caseSensitive := rawCase == "true" || rawCase == "1"

	var includes []string
	if mode == "content" {
		var incErr *ActionError
		includes, incErr = parseIncludePatterns(qValues.Get("include"))
		if incErr != nil {
			return workspaceFindQuery{}, "", incErr
		}
	}

	queryLower := q
	if !caseSensitive {
		queryLower = strings.ToLower(q)
	}
	return workspaceFindQuery{
		query:         q,
		queryLower:    queryLower,
		mode:          mode,
		limit:         limit,
		offset:        offset,
		caseSensitive: caseSensitive,
		includes:      includes,
	}, root, nil
}

func parseIncludePatterns(raw string) ([]string, *ActionError) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	parts := strings.Split(trimmed, ",")
	patterns := make([]string, 0, len(parts))
	for _, part := range parts {
		p := strings.TrimSpace(filepath.ToSlash(part))
		if p == "" {
			continue
		}
		if _, err := filepath.Match(strings.ToLower(p), "sample"); err != nil {
			return nil, &ActionError{StatusCode: http.StatusBadRequest, Code: "invalid_request", Message: "include 文件过滤表达式语法错误"}
		}
		patterns = append(patterns, strings.ToLower(p))
	}
	return patterns, nil
}

func matchesIncludePatterns(relSlash, baseName string, patterns []string) bool {
	if len(patterns) == 0 {
		return true
	}
	relLower := strings.ToLower(relSlash)
	baseLower := strings.ToLower(baseName)
	for _, pat := range patterns {
		target := baseLower
		if strings.ContainsRune(pat, '/') {
			target = relLower
		}
		if matched, err := filepath.Match(pat, target); err == nil && matched {
			return true
		}
	}
	return false
}

func walkWorkspaceFind(root string, params workspaceFindQuery) (WorkspaceFindResult, *ActionError) {
	result := WorkspaceFindResult{Matches: make([]WorkspaceFindMatch, 0)}
	deadline := time.Now().Add(workspaceFindMaxDuration)
	seenMatches := 0

	appendMatch := func(match WorkspaceFindMatch) error {
		seenMatches++
		if seenMatches <= params.offset {
			return nil
		}
		if len(result.Matches) >= params.limit {
			result.Truncated = true
			return filepath.SkipAll
		}
		result.Matches = append(result.Matches, match)
		return nil
	}

	walkErr := filepath.WalkDir(root, func(fullPath string, d fs.DirEntry, err error) error {
		if err != nil {
			if fullPath == root {
				return err
			}
			return nil
		}
		if time.Now().After(deadline) {
			result.Truncated = true
			return filepath.SkipAll
		}
		rel, relErr := filepath.Rel(root, fullPath)
		if relErr != nil || rel == "." {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		if d.Type()&fs.ModeSymlink != 0 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if _, ignored := workspaceIgnoredDirs[d.Name()]; ignored {
				return filepath.SkipDir
			}
		}
		resolved, safeErr := resolveWalkTarget(root, relSlash)
		if safeErr != nil {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}

		if params.mode == "name" {
			result.ScannedFiles++
			if result.ScannedFiles > workspaceFindMaxScannedFiles {
				result.ScannedFiles--
				result.Truncated = true
				return filepath.SkipAll
			}
			if matchesText(relSlash, params.query, params.queryLower, params.caseSensitive) {
				if stepErr := appendMatch(WorkspaceFindMatch{Path: relSlash, IsDir: d.IsDir()}); stepErr != nil {
					return stepErr
				}
			}
			return nil
		}

		if d.IsDir() {
			return nil
		}
		result.ScannedFiles++
		if result.ScannedFiles > workspaceFindMaxScannedFiles {
			result.ScannedFiles--
			result.Truncated = true
			return filepath.SkipAll
		}
		if !matchesIncludePatterns(relSlash, d.Name(), params.includes) {
			return nil
		}
		info, infoErr := d.Info()
		if infoErr != nil || info.Size() > workspaceMaxFileBytes {
			return nil
		}
		return scanFileContent(resolved, relSlash, params, deadline, &result.Truncated, appendMatch)
	})

	if walkErr != nil && !errors.Is(walkErr, filepath.SkipAll) {
		return WorkspaceFindResult{}, &ActionError{StatusCode: http.StatusInternalServerError, Code: "search_failed", Message: "搜索工作区失败"}
	}
	result.NextOffset = params.offset + len(result.Matches)
	return result, nil
}

func resolveWalkTarget(root, relSlash string) (string, error) {
	clean, err := applier.SafeRelPath(relSlash)
	if err != nil {
		return "", err
	}
	return applier.ResolveTarget(root, clean)
}

func scanFileContent(
	resolvedPath, relSlash string,
	params workspaceFindQuery,
	deadline time.Time,
	truncated *bool,
	appendMatch func(WorkspaceFindMatch) error,
) error {
	f, err := os.Open(resolvedPath)
	if err != nil {
		return nil
	}
	defer f.Close()

	probe := make([]byte, workspaceBinaryProbeBytes)
	n, readErr := io.ReadFull(f, probe)
	if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
		return nil
	}
	probe = probe[:n]
	if hasBinaryNul(probe) {
		return nil
	}

	reader := bufio.NewReaderSize(io.MultiReader(bytes.NewReader(probe), f), 32*1024)
	lineNum := 0
	for {
		lineNum++
		if lineNum&255 == 0 && time.Now().After(deadline) {
			*truncated = true
			return filepath.SkipAll
		}
		rawLine, lineErr := reader.ReadString('\n')
		if rawLine != "" {
			cleanLine := strings.TrimRight(rawLine, "\r\n")
			if matchesText(cleanLine, params.query, params.queryLower, params.caseSensitive) {
				text := truncateFindLine(cleanLine, params.query, params.queryLower, params.caseSensitive, workspaceFindLineMaxRunes)
				if stepErr := appendMatch(WorkspaceFindMatch{
					Path: relSlash,
					Line: lineNum,
					Text: text,
				}); stepErr != nil {
					return stepErr
				}
			}
		}
		if lineErr != nil {
			break
		}
	}
	return nil
}

func matchesText(text, query, queryLower string, caseSensitive bool) bool {
	if caseSensitive {
		return strings.Contains(text, query)
	}
	return strings.Contains(strings.ToLower(text), queryLower)
}

// truncateFindLine 按字符数截断命中行；命中靠后时以命中位置附近居中截取，避免截掉关键词本身。
func truncateFindLine(line, query, queryLower string, caseSensitive bool, maxRunes int) string {
	trimmed := strings.TrimSpace(line)
	if utf8.RuneCountInString(trimmed) <= maxRunes {
		return trimmed
	}
	runes := []rune(trimmed)
	byteIdx := -1
	if caseSensitive {
		byteIdx = strings.Index(trimmed, query)
	} else {
		byteIdx = strings.Index(strings.ToLower(trimmed), queryLower)
	}
	if byteIdx <= 0 {
		return string(runes[:maxRunes]) + "…"
	}
	hitRune := utf8.RuneCountInString(trimmed[:byteIdx])
	if hitRune < maxRunes-20 {
		return string(runes[:maxRunes]) + "…"
	}
	start := hitRune - maxRunes/4
	if start < 0 {
		start = 0
	}
	end := start + maxRunes
	if end > len(runes) {
		end = len(runes)
		start = end - maxRunes
		if start < 0 {
			start = 0
		}
	}
	out := string(runes[start:end])
	if start > 0 {
		out = "…" + out
	}
	if end < len(runes) {
		out += "…"
	}
	return out
}
