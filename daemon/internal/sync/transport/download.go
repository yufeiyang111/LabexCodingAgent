// download.go 是 HTTP 数据面的客户端：按 Range 分段下载，断点续传，整包校验。
//
// 为什么大载荷不走 WSS 而走独立 HTTP（design D-03）：`Range` 是 HTTP 原生能力，
// 断点续传不必自己实现；而 WSS 分片超过十几片之后，重组缓冲和按片重传的成本
// 都高于新建一条 HTTPS 连接。
//
// 本文件只管"把一个包完整拿到本地"，不判定冲突、不写工作目录——
// 拿到的包交给 applier_batch，和其它来源的 change-set 走同一条写入路径。
package transport

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// 下载失败的原因。区分它们是因为后续动作不同：
// 过期要重新申请票据，416 要丢掉已下载内容重来，哈希不符要整包重下。
var (
	// ErrTicketRejected 票据过期或已被使用：重新申请，不重试原 URL。
	ErrTicketRejected = errors.New("download ticket rejected")
	// ErrRangeNotSatisfiable 已下载长度超出服务端给出的包长：丢弃已下载内容从 0 重来。
	ErrRangeNotSatisfiable = errors.New("range not satisfiable")
	// ErrPackageHashMismatch 整包哈希不符：丢弃重下。
	ErrPackageHashMismatch = errors.New("download package hash mismatch")
	// ErrDownloadIncomplete 传输提前结束，已保留部分内容以便续传。
	ErrDownloadIncomplete = errors.New("download incomplete")
)

// DownloadTicket 是云端 sync.batch 信封里的 ticket 字段（协议 §4.5）。
//
// 字段名是 **camelCase**：票据由后端的 Java record 直接序列化，
// 协议文档 §4.5 的示例也是 camelCase（`packageHash`、`sizeBytes`、`expiresAt`）。
// 与同一封信封里的 snake_case 字段（`workspace_id`、`package_hash`）不同——
// 信封是本端手写的 map，票据是服务端对象。两者混用看着别扭，但改服务端
// 会同时打断协议文档与实际输出。
//
// ExpiresAt 保留原始字符串而不是解析成 time.Time：它是给人看的展示值，
// 真正的过期判定由服务端做（返回 401/403），客户端提前解析只会引入
// 时区与时钟偏差两个不必要的失败面。
type DownloadTicket struct {
	URL         string `json:"url"`
	ExpiresAt   string `json:"expiresAt"`
	PackageHash string `json:"packageHash"`
	SizeBytes   int64  `json:"sizeBytes"`
}

// DownloadResult 是成功拿到整包后的结果。
type DownloadResult struct {
	// Bytes 是最终文件字节数，必等于 ticket.SizeBytes。
	Bytes int64
	// Resumed 表示这次是否从已有部分续传（而不是从头下载）。
	Resumed bool
	// Attempts 是实际发出的 HTTP 请求次数（含续传与重试）。
	Attempts int
	// HashAttempts 是整包校验次数；>1 表示第一次哈希不符后重下过。
	HashAttempts int
	// Elapsed 是总耗时。
	Elapsed time.Duration
}

// Downloader 用标准 HTTP 客户端下载签名 URL 指向的包。
type Downloader struct {
	// Client 为空时使用带超时的默认客户端。
	Client *http.Client
	// DeviceID 会以 X-Labex-Device-Id 头发送。
	//
	// 票据绑定设备，所以这个头不是可选的：漏发会让每一次请求都被判
	// DEVICE_MISMATCH 并返回 401——而这个失败看起来像"票据过期"，
	// 排障时会先去查票据。
	DeviceID string
	// MaxAttempts 是**单次哈希轮**内的网络重试上限（含首次）。
	// 默认 3：design §3.3 规定网络中断最多续传 3 次。
	MaxAttempts int
	// MaxHashAttempts 是哈希不符后的整包重下上限。默认 2。
	MaxHashAttempts int
	// Progress 在每次成功写入一段后被调用，可为 nil。参数是已落盘字节数。
	Progress func(written int64)
}

func (d *Downloader) maxAttempts() int {
	if d.MaxAttempts > 0 {
		return d.MaxAttempts
	}
	return 3
}

func (d *Downloader) maxHashAttempts() int {
	if d.MaxHashAttempts > 0 {
		return d.MaxHashAttempts
	}
	return 2
}

func (d *Downloader) client() *http.Client {
	if d.Client != nil {
		return d.Client
	}
	return &http.Client{Timeout: 0} // 超时由 ctx 控制：整包下载可能长达数分钟
}

// Fetch 把票据指向的包下载到 destPath。
//
// destPath 已存在时按它的长度续传；不存在时从头下载。成功后文件内容即完整包。
// 失败时**保留**已下载的部分（除非错误明确指出内容不可信），下次调用可继续。
func (d *Downloader) Fetch(ctx context.Context, ticket DownloadTicket, destPath string) (DownloadResult, error) {
	if ctx == nil {
		// 空 context 会在 http.NewRequestWithContext 里立刻 panic（nil 接口）。
		// 生产调用方都带 ctx，但"忘记传"是一个编译器看不出来的错误，
		// 而它的表现是进程崩溃而不是"下载失败"——崩溃会连带丢掉未落盘的同步进度。
		ctx = context.Background()
	}
	if ticket.URL == "" {
		return DownloadResult{}, errors.New("ticket url is required")
	}
	if ticket.PackageHash == "" {
		return DownloadResult{}, errors.New("ticket package hash is required")
	}
	start := time.Now()
	result := DownloadResult{}

	for hashRound := 0; hashRound < d.maxHashAttempts(); hashRound++ {
		result.HashAttempts = hashRound + 1
		if err := d.downloadOnce(ctx, ticket, destPath, &result); err != nil {
			return result, err
		}
		result.Elapsed = time.Since(start)
		actual, err := fileHash(destPath)
		if err != nil {
			return result, err
		}
		if strings.EqualFold(actual, ticket.PackageHash) {
			result.Bytes = existingSize(destPath)
			result.Elapsed = time.Since(start)
			return result, nil
		}
		// 哈希不符说明这份内容整体不可用，续传没有意义：删掉重来。
		if err := os.Remove(destPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return result, fmt.Errorf("discard corrupt package: %w", err)
		}
		result.Resumed = false
	}
	return result, fmt.Errorf("%w: %d rounds, expected %s", ErrPackageHashMismatch,
		result.HashAttempts, ticket.PackageHash)
}

// downloadOnce 在单轮哈希校验内完成"下载到长度等于 SizeBytes"。
func (d *Downloader) downloadOnce(ctx context.Context, ticket DownloadTicket, destPath string, result *DownloadResult) error {
	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return fmt.Errorf("create download dir: %w", err)
	}
	if d.DeviceID == "" {
		return errors.New("downloader requires DeviceID: tickets are bound to a device")
	}
	var lastErr error
	for attempt := 0; attempt < d.maxAttempts(); attempt++ {
		offset := existingSize(destPath)
		if ticket.SizeBytes > 0 && offset > ticket.SizeBytes {
			// 本地这份比云端说的还长，只可能是上一次下载被换成了别的包。
			if err := os.Remove(destPath); err != nil && !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("discard oversized partial: %w", err)
			}
			offset = 0
		}
		if ticket.SizeBytes > 0 && offset == ticket.SizeBytes {
			return nil // 已完整，直接进哈希校验
		}
		result.Attempts++
		result.Resumed = offset > 0
		written, err := d.fetchFrom(ctx, ticket.URL, destPath, offset, ticket.SizeBytes, d.Progress)
		if err == nil {
			if ticket.SizeBytes > 0 && written != ticket.SizeBytes {
				lastErr = fmt.Errorf("%w: got %d of %d bytes", ErrDownloadIncomplete, written, ticket.SizeBytes)
				continue // 继续下一轮，从新的 offset 续传
			}
			return nil
		}
		lastErr = err
		switch {
		case errors.Is(err, ErrTicketRejected):
			// 票据类错误重试原 URL 一定还是同样的结果。
			return err
		case errors.Is(err, ErrRangeNotSatisfiable):
			if removeErr := os.Remove(destPath); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
				return fmt.Errorf("discard partial after 416: %w", removeErr)
			}
			continue
		case ctx.Err() != nil:
			return ctx.Err()
		}
	}
	return lastErr
}

// fetchFrom 发一次带 Range 的 GET，把响应体追加到 destPath。
// 返回写入后的文件总长度。
func (d *Downloader) fetchFrom(ctx context.Context, url, destPath string, offset, total int64, progress func(int64)) (int64, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return offset, fmt.Errorf("build download request: %w", err)
	}
	request.Header.Set("X-Labex-Device-Id", d.DeviceID)
	if offset > 0 {
		request.Header.Set("Range", "bytes="+strconv.FormatInt(offset, 10)+"-")
	}
	response, err := d.client().Do(request)
	if err != nil {
		return offset, fmt.Errorf("%w: %v", ErrDownloadIncomplete, err)
	}
	defer response.Body.Close()

	switch response.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return offset, fmt.Errorf("%w: http %d", ErrTicketRejected, response.StatusCode)
	case http.StatusRequestedRangeNotSatisfiable:
		return offset, fmt.Errorf("%w: http 416 at offset %d", ErrRangeNotSatisfiable, offset)
	case http.StatusOK:
		// 服务端忽略了 Range（或我们本来就没带），只能整体重写。
		offset = 0
		if truncateErr := os.Truncate(destPath, 0); truncateErr != nil && !errors.Is(truncateErr, os.ErrNotExist) {
			return offset, fmt.Errorf("truncate partial: %w", truncateErr)
		}
	case http.StatusPartialContent:
		// 正常续传。校验服务端确实从我们要的位置开始：
		// 起始位置不符会把两段内容拼成一份"长度对、内容错"的文件，
		// 最后只能靠整包哈希发现，代价是整包重下。
		start, startErr := contentRangeStart(response.Header.Get("Content-Range"))
		if startErr != nil {
			return offset, startErr
		}
		if start != offset {
			return offset, fmt.Errorf("%w: server resumed at %d, expected %d", ErrDownloadIncomplete, start, offset)
		}
	default:
		return offset, fmt.Errorf("%w: unexpected http %d", ErrDownloadIncomplete, response.StatusCode)
	}

	file, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return offset, fmt.Errorf("open partial: %w", err)
	}
	if _, err := file.Seek(offset, io.SeekStart); err != nil {
		file.Close()
		return offset, fmt.Errorf("seek partial: %w", err)
	}
	written := offset
	buffer := make([]byte, 256*1024)
	for {
		read, readErr := response.Body.Read(buffer)
		if read > 0 {
			if _, writeErr := file.Write(buffer[:read]); writeErr != nil {
				file.Close()
				return written, fmt.Errorf("write partial: %w", writeErr)
			}
			written += int64(read)
			if total > 0 && written > total {
				file.Close()
				return written, fmt.Errorf("%w: server sent more than %d bytes", ErrDownloadIncomplete, total)
			}
			if progress != nil {
				progress(written)
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			file.Close()
			return written, fmt.Errorf("%w: %v", ErrDownloadIncomplete, readErr)
		}
	}
	if err := file.Close(); err != nil {
		return written, fmt.Errorf("close partial: %w", err)
	}
	return written, nil
}

// contentRangeStart 从 `bytes 1024-2047/4096` 里取出起始偏移。
func contentRangeStart(header string) (int64, error) {
	value := strings.TrimSpace(header)
	if !strings.HasPrefix(value, "bytes ") {
		return 0, fmt.Errorf("%w: bad Content-Range %q", ErrDownloadIncomplete, header)
	}
	value = strings.TrimPrefix(value, "bytes ")
	rangePart, _, found := strings.Cut(value, "/")
	if !found {
		return 0, fmt.Errorf("%w: bad Content-Range %q", ErrDownloadIncomplete, header)
	}
	startText, _, found := strings.Cut(rangePart, "-")
	if !found {
		return 0, fmt.Errorf("%w: bad Content-Range %q", ErrDownloadIncomplete, header)
	}
	start, err := strconv.ParseInt(strings.TrimSpace(startText), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%w: bad Content-Range %q", ErrDownloadIncomplete, header)
	}
	return start, nil
}

// ParseDownloadTicket 解析票据 JSON。
//
// 单独一个函数而不是让调用方 cmd/json.Unmarshal：票据是跨端契约，
// 任何字段缺失都必须在解析处明确失败，而不是让零值流进下载流程
// （SizeBytes=0 会被当成"未知长度"，于是永远不知道什么时候算下完）。
func ParseDownloadTicket(body []byte) (DownloadTicket, error) {
	var ticket DownloadTicket
	if err := json.Unmarshal(body, &ticket); err != nil {
		return DownloadTicket{}, fmt.Errorf("parse download ticket: %w", err)
	}
	if ticket.URL == "" {
		return DownloadTicket{}, errors.New("download ticket missing url")
	}
	if ticket.PackageHash == "" {
		return DownloadTicket{}, errors.New("download ticket missing packageHash")
	}
	if ticket.SizeBytes <= 0 {
		return DownloadTicket{}, fmt.Errorf("download ticket has non-positive sizeBytes %d", ticket.SizeBytes)
	}
	return ticket, nil
}

// existingSize 返回文件长度；不存在或不是普通文件时为 0。
//
// 0 在这里是安全默认值：它让下载从头开始，而不是从一个猜测的偏移续传。
func existingSize(path string) int64 {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return 0
	}
	return info.Size()
}

func fileHash(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("hash package: %w", err)
	}
	defer file.Close()
	digest := sha256.New()
	if _, err := io.Copy(digest, file); err != nil {
		return "", fmt.Errorf("hash package: %w", err)
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}
