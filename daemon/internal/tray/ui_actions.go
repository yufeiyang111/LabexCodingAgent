// 唯一职责：本地 UI 的只读统计接口与设置页接口 handler。
package tray

import (
	"log"
	"net/http"
	"net/url"
	"strings"
)

// PairRequest 是 POST /api/pair 的请求体。
//
// 配对码原样透传给 device.PairingClient.Pair：去连字符、转大写与 8 位校验都在那里，
// UI 与 handler 都不要再实现一遍。
type PairRequest struct {
	ServerURL string `json:"serverUrl"`
	Code      string `json:"code"`
}

// PairResult 是配对成功的脱敏结果（绝不含 refreshToken）。
type PairResult struct {
	Paired     bool   `json:"paired"`
	DeviceID   string `json:"deviceId,omitempty"`
	DeviceName string `json:"deviceName,omitempty"`
	ServerURL  string `json:"serverUrl,omitempty"`
}

// UnpairResult 是解除配对的结果。
type UnpairResult struct {
	Paired bool `json:"paired"`
}

// serveStats 返回累计统计与耗时分布。
//
// 匿名可读（与 /api/status 同级）：响应只有聚合数字，不含凭据、token 或任何路径。
// 统计库不可用时返回稳定错误码 stats_unavailable，而不是伪造全 0。
func serveStats(w http.ResponseWriter, r *http.Request, stats *StatsStore) {
	summary, err := stats.Summary()
	if err != nil {
		log.Printf("[stats] 读取累计统计失败：%v", err)
		writeAPIError(w, http.StatusServiceUnavailable, "stats_unavailable", "累计统计暂不可用")
		return
	}
	writeJSONResponse(w, http.StatusOK, summary, r.Method == http.MethodHead, false)
}

// servePairAction 处理 POST /api/pair。
func servePairAction(w http.ResponseWriter, r *http.Request, opts UIServerOptions) {
	var req PairRequest
	if !requireAuthorizedJSONAction(w, r, opts.Sessions, CapabilityPair, &req) {
		return
	}
	if opts.OnPair == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "pair_unavailable", "当前运行模式未启用配对入口")
		return
	}
	if actionErr := validatePairRequest(req); actionErr != nil {
		writeAPIError(w, actionErr.StatusCode, actionErr.Code, actionErr.Message)
		return
	}
	result, actionErr := opts.OnPair(r.Context(), req)
	if actionErr != nil {
		writeAPIError(w, actionErr.StatusCode, actionErr.Code, actionErr.Message)
		return
	}
	writeJSONResponse(w, http.StatusOK, result, false, false)
}

// validatePairRequest 只做形状校验：不规范化配对码，规范化归 PairingClient.Pair。
func validatePairRequest(req PairRequest) *ActionError {
	if strings.TrimSpace(req.ServerURL) == "" || strings.TrimSpace(req.Code) == "" {
		return &ActionError{StatusCode: http.StatusBadRequest, Code: "invalid_request", Message: "服务端地址与配对码都不能为空"}
	}
	parsed, err := url.Parse(req.ServerURL)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return &ActionError{StatusCode: http.StatusBadRequest, Code: "invalid_request", Message: "服务端地址必须是 http 或 https 地址"}
	}
	return nil
}

// serveUnpairAction 处理 POST /api/unpair。
func serveUnpairAction(w http.ResponseWriter, r *http.Request, opts UIServerOptions) {
	if !requireAuthorizedEmptyJSONAction(w, r, opts.Sessions, CapabilityPair) {
		return
	}
	if opts.OnUnpair == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "unpair_unavailable", "当前运行模式未启用解除配对入口")
		return
	}
	result, actionErr := opts.OnUnpair(r.Context())
	if actionErr != nil {
		writeAPIError(w, actionErr.StatusCode, actionErr.Code, actionErr.Message)
		return
	}
	writeJSONResponse(w, http.StatusOK, result, false, false)
}

// serveSettingsRead 处理 GET /api/settings。
func serveSettingsRead(w http.ResponseWriter, r *http.Request, opts UIServerOptions) {
	if !requireAuthorizedRead(w, r, opts.Sessions, CapabilitySettings) {
		return
	}
	if opts.OnReadSettings == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "settings_unavailable", "当前运行模式未启用设置读取")
		return
	}
	snapshot, actionErr := opts.OnReadSettings(r.Context())
	if actionErr != nil {
		writeAPIError(w, actionErr.StatusCode, actionErr.Code, actionErr.Message)
		return
	}
	writeJSONResponse(w, http.StatusOK, snapshot, false, false)
}

// serveSettingsUpdate 处理 POST /api/settings。
func serveSettingsUpdate(w http.ResponseWriter, r *http.Request, opts UIServerOptions) {
	var update SettingsUpdate
	if !requireAuthorizedJSONAction(w, r, opts.Sessions, CapabilitySettings, &update) {
		return
	}
	if opts.OnWriteSettings == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "settings_unavailable", "当前运行模式未启用设置写入")
		return
	}
	result, actionErr := opts.OnWriteSettings(r.Context(), update)
	if actionErr != nil {
		writeAPIError(w, actionErr.StatusCode, actionErr.Code, actionErr.Message)
		return
	}
	writeJSONResponse(w, http.StatusOK, result, false, false)
}

// serveStorageClean 处理 POST /api/storage/clean。
func serveStorageClean(w http.ResponseWriter, r *http.Request, opts UIServerOptions) {
	var req StorageCleanRequest
	if !requireAuthorizedJSONAction(w, r, opts.Sessions, CapabilitySettings, &req) {
		return
	}
	if opts.OnCleanStorage == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "storage_clean_unavailable", "当前运行模式未启用存储清理")
		return
	}
	result, actionErr := opts.OnCleanStorage(r.Context(), req)
	if actionErr != nil {
		writeAPIError(w, actionErr.StatusCode, actionErr.Code, actionErr.Message)
		return
	}
	writeJSONResponse(w, http.StatusOK, result, false, false)
}
