// 唯一职责：实施本地 UI HTTP 服务的 Host/Origin/方法/内容校验、会话cookie鉴权与统一 JSON 响应编码。
package tray

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
)

type apiErrorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func applySecurityHeaders(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	// 脚本仍然锁死在 'self'：没有内联脚本、没有 eval、没有外联脚本。
	// style-src 额外放行 'unsafe-inline'：Monaco 的主题服务在运行时创建 <style> 元素
	// 写入 token 颜色（standaloneThemeService 用 style.textContent），CSP 拦掉它就没有语法高亮。
	// 页面不拼 innerHTML / v-html，没有可注入标记的路径，放行内联样式的实际风险有限。
	w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'")
}

func validHostHeader(r *http.Request, expectedHost string) bool {
	if expectedHost == "" || len(r.Header.Values("Host")) > 1 {
		return false
	}
	return strings.ToLower(strings.TrimSpace(r.Host)) == expectedHost
}

func validOptionalOriginAndFetchSite(r *http.Request, expectedOrigin string) (bool, bool) {
	origins := r.Header.Values("Origin")
	if len(origins) > 1 {
		return false, false
	}
	hasOrigin := len(origins) == 1
	if hasOrigin && origins[0] != expectedOrigin {
		return false, false
	}

	isReadMethod := r.Method == http.MethodGet || r.Method == http.MethodHead
	secFetchSites := r.Header.Values("Sec-Fetch-Site")
	if len(secFetchSites) > 1 {
		return false, false
	}
	if len(secFetchSites) == 1 {
		val := strings.ToLower(strings.TrimSpace(secFetchSites[0]))
		if isReadMethod {
			if val != "same-origin" && val != "none" {
				return false, false
			}
		} else if val != "same-origin" {
			return false, false
		}
	}
	return hasOrigin, true
}

func requirePostWithOrigin(w http.ResponseWriter, r *http.Request, hasOrigin bool) bool {
	if !requireHTTPMethod(w, r, http.MethodPost) {
		return false
	}
	if !hasOrigin {
		writeAPIError(w, http.StatusForbidden, "forbidden_origin", "状态变更请求必须携带精确的本机 Origin")
		return false
	}
	return true
}

func requireHTTPMethod(w http.ResponseWriter, r *http.Request, allowed ...string) bool {
	for _, method := range allowed {
		if r.Method == method {
			return true
		}
	}
	writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
	return false
}

func requireAuthorizedEmptyJSONAction(w http.ResponseWriter, r *http.Request, sessions *UISessionManager, capability SessionCapability) bool {
	bodyBytes, ok := readValidatedJSONPostBody(w, r)
	if !ok {
		return false
	}
	trimmed := bytes.TrimSpace(bodyBytes)
	if len(trimmed) > 0 {
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		var fields map[string]any
		if err := dec.Decode(&fields); err != nil || fields == nil || len(fields) != 0 || hasTrailingJSONToken(dec) {
			writeAPIError(w, http.StatusBadRequest, "invalid_arguments", "动作请求不接受业务参数，仅允许空请求体或 {}")
			return false
		}
	}
	return authorizeSessionRequest(w, r, sessions, capability)
}

// requireAuthorizedJSONAction 先鉴权再解析请求体：未授权的请求体不进入业务解析。
func requireAuthorizedJSONAction(w http.ResponseWriter, r *http.Request, sessions *UISessionManager, capability SessionCapability, payload any) bool {
	if !authorizeSessionRequest(w, r, sessions, capability) {
		return false
	}
	bodyBytes, ok := readValidatedJSONPostBody(w, r)
	if !ok {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(bodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(payload); err != nil || hasTrailingJSONToken(dec) {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "请求体必须是合法 JSON")
		return false
	}
	return true
}

// requireAuthorizedRead 校验只读接口的会话与权限；不接受 URL 查询参数。
func requireAuthorizedRead(w http.ResponseWriter, r *http.Request, sessions *UISessionManager, capability SessionCapability) bool {
	if r.URL.RawQuery != "" {
		writeAPIError(w, http.StatusBadRequest, "unexpected_query", "该接口不接受 URL 查询参数")
		return false
	}
	return authorizeSessionRequest(w, r, sessions, capability)
}

// requireAuthorizedSession 只校验会话与权限，不限制查询参数。
//
// 工作台接口靠查询参数传 projectId / path / offset / limit / mtime，
// 所以不能走 requireAuthorizedRead 那条「拒绝查询参数」的路径。
func requireAuthorizedSession(w http.ResponseWriter, r *http.Request, sessions *UISessionManager, capability SessionCapability) bool {
	return authorizeSessionRequest(w, r, sessions, capability)
}

// requireAuthorizedJSONActionAs 与 requireAuthorizedJSONAction 相同，但请求体超限时
// 由 onTooLarge 决定错误码：写文件接口需要把「请求体超限」如实报成 413 file_too_large。
func requireAuthorizedJSONActionAs(w http.ResponseWriter, r *http.Request, sessions *UISessionManager,
	capability SessionCapability, payload any, onTooLarge func()) bool {
	if !authorizeSessionRequest(w, r, sessions, capability) {
		return false
	}
	bodyBytes, ok := readValidatedJSONPostBodyAs(w, r, onTooLarge)
	if !ok {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(bodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(payload); err != nil || hasTrailingJSONToken(dec) {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "请求体必须是合法 JSON")
		return false
	}
	return true
}

// authorizeSessionRequest 校验 session cookie 与所需权限；失败时写出稳定错误码。
func authorizeSessionRequest(w http.ResponseWriter, r *http.Request, sessions *UISessionManager, capability SessionCapability) bool {
	if sessions == nil {
		writeAPIError(w, http.StatusUnauthorized, "unauthorized", ErrSessionUnauthorized.Error())
		return false
	}
	var matched []*http.Cookie
	for _, c := range r.Cookies() {
		if c.Name == SessionCookieName {
			matched = append(matched, c)
		}
	}
	if len(matched) != 1 || matched[0].Value == "" {
		writeAPIError(w, http.StatusUnauthorized, "unauthorized", ErrSessionUnauthorized.Error())
		return false
	}
	if _, err := sessions.Authorize(matched[0].Value, capability); err != nil {
		switch {
		case errors.Is(err, ErrInsufficientCapability):
			writeAPIError(w, http.StatusForbidden, "insufficient_capability", ErrInsufficientCapability.Error())
		case errors.Is(err, ErrSessionExpired):
			writeAPIError(w, http.StatusUnauthorized, "session_expired", ErrSessionExpired.Error())
		case errors.Is(err, ErrSessionRevoked):
			writeAPIError(w, http.StatusUnauthorized, "session_revoked", ErrSessionRevoked.Error())
		default:
			writeAPIError(w, http.StatusUnauthorized, "unauthorized", ErrSessionUnauthorized.Error())
		}
		return false
	}
	return true
}

func readValidatedJSONPostBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	return readValidatedJSONPostBodyAs(w, r, nil)
}

// readValidatedJSONPostBodyAs 读并校验 POST 请求体；超出 MaxUIActionBodyBytes 时
// 交给 onTooLarge 决定错误码（nil 时保持既有 400 invalid_request）。
func readValidatedJSONPostBodyAs(w http.ResponseWriter, r *http.Request, onTooLarge func()) ([]byte, bool) {
	if r.URL.RawQuery != "" {
		writeAPIError(w, http.StatusBadRequest, "unexpected_query", "动作接口不接受 URL 查询参数")
		return nil, false
	}
	ctValues := r.Header.Values("Content-Type")
	if len(ctValues) != 1 {
		writeAPIError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Content-Type 必须为 application/json")
		return nil, false
	}
	mediaType, _, err := mime.ParseMediaType(ctValues[0])
	if err != nil || mediaType != "application/json" {
		writeAPIError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Content-Type 必须为 application/json")
		return nil, false
	}
	limited := http.MaxBytesReader(w, r.Body, MaxUIActionBodyBytes)
	bodyBytes, err := io.ReadAll(limited)
	if err != nil {
		var maxErr *http.MaxBytesError
		if onTooLarge != nil && errors.As(err, &maxErr) {
			onTooLarge()
			return nil, false
		}
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "读取请求体失败或超出大小限制")
		return nil, false
	}
	return bodyBytes, true
}

func hasTrailingJSONToken(dec *json.Decoder) bool {
	var extra any
	return !errors.Is(dec.Decode(&extra), io.EOF)
}

func writeAPIError(w http.ResponseWriter, statusCode int, code, message string) {
	writeJSONResponse(w, statusCode, apiErrorBody{Code: code, Message: message}, false, false)
}

func writeJSONResponse(w http.ResponseWriter, statusCode int, payload any, headOnly, flush bool) {
	encoded, err := json.Marshal(payload)
	if err != nil {
		http.Error(w, "encode response failed", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(encoded)))
	w.WriteHeader(statusCode)
	if !headOnly {
		_, _ = w.Write(encoded)
	}
	if flush {
		_ = http.NewResponseController(w).Flush()
	}
}
