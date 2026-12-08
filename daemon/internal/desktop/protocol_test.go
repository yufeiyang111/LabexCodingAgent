package desktop

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
)

func encodeFrameForTest(t *testing.T, env Envelope) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := WriteFrame(&buf, env); err != nil {
		t.Fatalf("WriteFrame: %v", err)
	}
	return buf.Bytes()
}

func TestFrameRoundTripPreservesVersionIDAndCommand(t *testing.T) {
	original := Envelope{Version: ProtocolVersion, ID: "req-1", Command: CommandOpenWindow}
	reader := bytes.NewReader(encodeFrameForTest(t, original))

	got, err := ReadFrame(reader)
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	if got.Version != ProtocolVersion || got.ID != "req-1" || got.Command != CommandOpenWindow {
		t.Fatalf("往返后字段被改变：%+v", got)
	}
	if got.Error != nil {
		t.Fatalf("请求帧不应带 error：%+v", got.Error)
	}
}

func TestReadFrameRejectsLengthAboveLimitWithoutConsumingBody(t *testing.T) {
	var buf bytes.Buffer
	var header [frameHeaderBytes]byte
	binary.BigEndian.PutUint32(header[:], MaxFrameBytes+1)
	buf.Write(header[:])
	body := []byte(`{"v":1,"id":"req-1","cmd":"service_status"}`)
	buf.Write(body)

	reader := bytes.NewReader(buf.Bytes())
	_, err := ReadFrame(reader)
	if !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("超过帧上限必须返回 ErrFrameTooLarge，实际：%v", err)
	}
	rest, readErr := io.ReadAll(reader)
	if readErr != nil {
		t.Fatalf("读取剩余字节失败：%v", readErr)
	}
	if !bytes.Equal(rest, body) {
		t.Fatalf("超限帧不得读取 body（否则流失步），剩余字节：%q", rest)
	}
}

func TestReadFrameRejectsZeroLengthHeader(t *testing.T) {
	var header [frameHeaderBytes]byte
	_, err := ReadFrame(bytes.NewReader(header[:]))
	if !errors.Is(err, ErrBadFrame) {
		t.Fatalf("零长度帧必须返回 ErrBadFrame，实际：%v", err)
	}
}

func TestReadFrameReportsPeerClosedOnEOF(t *testing.T) {
	_, err := ReadFrame(bytes.NewReader(nil))
	if !errors.Is(err, ErrPeerClosed) {
		t.Fatalf("对端在帧头前断开必须返回 ErrPeerClosed，实际：%v", err)
	}
}

func TestReadFrameRejectsTruncatedBody(t *testing.T) {
	full := encodeFrameForTest(t, Envelope{Version: ProtocolVersion, ID: "req-1", Command: CommandServiceStatus})
	_, err := ReadFrame(bytes.NewReader(full[:len(full)-3]))
	if !errors.Is(err, ErrBadFrame) {
		t.Fatalf("截断的帧必须返回 ErrBadFrame，实际：%v", err)
	}
}

func TestReadFrameRejectsMalformedJSON(t *testing.T) {
	payload := []byte(`{"v":1,"id":`)
	var buf bytes.Buffer
	var header [frameHeaderBytes]byte
	binary.BigEndian.PutUint32(header[:], uint32(len(payload)))
	buf.Write(header[:])
	buf.Write(payload)

	_, err := ReadFrame(&buf)
	if !errors.Is(err, ErrBadFrame) {
		t.Fatalf("非法 JSON 必须返回 ErrBadFrame，实际：%v", err)
	}
}

func TestWriteFrameRejectsOversizedPayload(t *testing.T) {
	huge, err := json.Marshal(strings.Repeat("a", MaxFrameBytes))
	if err != nil {
		t.Fatalf("构造超大载荷失败：%v", err)
	}
	env := Envelope{Version: ProtocolVersion, ID: "req-1", Command: CommandServiceStatus, Payload: json.RawMessage(huge)}
	if err := WriteFrame(io.Discard, env); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("超过帧上限的响应必须拒绝写出，实际：%v", err)
	}
}

type shortWriter struct {
	wroteHeader bool
}

func (s *shortWriter) Write(p []byte) (int, error) {
	if !s.wroteHeader {
		s.wroteHeader = true
		return len(p), nil
	}
	if len(p) > 1 {
		return 1, nil
	}
	return 0, nil
}

func TestWriteFrameRejectsShortWrite(t *testing.T) {
	env := NewOKResponse("req-short", CommandShutdown, nil)
	if err := WriteFrame(&shortWriter{}, env); !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("短写未写全时 WriteFrame 必须返回 io.ErrShortWrite，实际：%v", err)
	}
}

func TestValidateRequestAcceptsEverySupportedCommand(t *testing.T) {
	for _, cmd := range []Command{CommandOpenWindow, CommandShutdown, CommandServiceStatus} {
		env := Envelope{Version: ProtocolVersion, ID: "req-1", Command: cmd}
		if err := ValidateRequest(env); err != nil {
			t.Fatalf("命令 %s 应被接受：%v", cmd, err)
		}
	}
}

func TestValidateRequestRejectsUnsupportedVersion(t *testing.T) {
	env := Envelope{Version: ProtocolVersion + 1, ID: "req-1", Command: CommandServiceStatus}
	err := ValidateRequest(env)
	if !errors.Is(err, ErrVersionMismatch) {
		t.Fatalf("未知协议版本必须返回 ErrVersionMismatch，实际：%v", err)
	}
	if ProtocolErrorCode(err) != CodeVersionMismatch {
		t.Fatalf("错误码必须是 %s，实际：%s", CodeVersionMismatch, ProtocolErrorCode(err))
	}
}

func TestValidateRequestRejectsMissingOrOversizedRequestID(t *testing.T) {
	cases := map[string]string{
		"空 ID":     "",
		"空白 ID":    "   ",
		"超长 ID":    strings.Repeat("x", MaxRequestIDBytes+1),
		"含控制字符 ID": "req\n1",
	}
	for name, id := range cases {
		env := Envelope{Version: ProtocolVersion, ID: id, Command: CommandServiceStatus}
		err := ValidateRequest(env)
		if !errors.Is(err, ErrInvalidRequestID) {
			t.Fatalf("%s 必须返回 ErrInvalidRequestID，实际：%v", name, err)
		}
	}
}

func TestValidateRequestRejectsUnknownCommand(t *testing.T) {
	for _, cmd := range []Command{"", "open_window ", "exec", "sync", "openurl"} {
		env := Envelope{Version: ProtocolVersion, ID: "req-1", Command: cmd}
		err := ValidateRequest(env)
		if !errors.Is(err, ErrUnknownCommand) {
			t.Fatalf("命令 %q 必须返回 ErrUnknownCommand，实际：%v", cmd, err)
		}
	}
}

func TestValidateRequestRejectsAnyBusinessPayload(t *testing.T) {
	payloads := []string{
		`{"url":"http://127.0.0.1:1/"}`,
		`{"token":"secret"}`,
		`{"command":"whoami"}`,
		`{"path":"C:\\work"}`,
		`{}`,
	}
	for _, payload := range payloads {
		env := Envelope{Version: ProtocolVersion, ID: "req-1", Command: CommandOpenWindow, Payload: json.RawMessage(payload)}
		err := ValidateRequest(env)
		if !errors.Is(err, ErrUnexpectedPayload) {
			t.Fatalf("请求携带业务参数 %s 必须被拒绝，实际：%v", payload, err)
		}
	}
}

func TestValidateRequestRejectsResponseShapedFrame(t *testing.T) {
	env := Envelope{
		Version: ProtocolVersion,
		ID:      "req-1",
		Command: CommandServiceStatus,
		Error:   &ProtocolError{Code: CodeInternalError, Message: "x"},
	}
	if err := ValidateRequest(env); !errors.Is(err, ErrUnexpectedPayload) {
		t.Fatalf("请求帧不得携带 error 字段，实际：%v", err)
	}
}

func TestNewErrorResponseEchoesRequestIDAndVersion(t *testing.T) {
	resp := NewErrorResponse("req-9", CommandOpenWindow, ErrWindowHostUnavailable)
	if resp.Version != ProtocolVersion || resp.ID != "req-9" || resp.Command != CommandOpenWindow {
		t.Fatalf("错误响应必须回显版本/请求 ID/命令：%+v", resp)
	}
	if resp.Error == nil || resp.Error.Code != CodeWindowHostUnavailable {
		t.Fatalf("host 不可用错误码必须是 %s：%+v", CodeWindowHostUnavailable, resp.Error)
	}
	if resp.Error.Message == "" {
		t.Fatal("错误消息必须是人类可读的非空文本")
	}
}

func TestNewErrorResponseDoesNotReflectIllegalRequestIDOrCommand(t *testing.T) {
	resp := NewErrorResponse("req\n1", Command("exec"), ErrUnknownCommand)
	if resp.ID != "" {
		t.Fatalf("非法请求 ID 不得被原样反射：%q", resp.ID)
	}
	if resp.Command != "" {
		t.Fatalf("未知命令不得被原样反射：%q", resp.Command)
	}
	if resp.Error == nil || resp.Error.Code != CodeUnknownCommand {
		t.Fatalf("错误码必须保持 %s：%+v", CodeUnknownCommand, resp.Error)
	}
}

func TestNewErrorResponseHidesNonProtocolErrors(t *testing.T) {
	resp := NewErrorResponse("req-1", CommandServiceStatus, errors.New("panic: /secret/path leaked"))
	if resp.Error == nil || resp.Error.Code != CodeInternalError {
		t.Fatalf("非协议错误必须退化为 %s：%+v", CodeInternalError, resp.Error)
	}
	if strings.Contains(resp.Error.Message, "/secret/path") {
		t.Fatalf("内部错误文本不得泄漏给对端：%q", resp.Error.Message)
	}
}

func TestNewOKResponseCarriesServiceStatusPayload(t *testing.T) {
	resp := NewOKResponse("req-2", CommandServiceStatus, ServiceStatus{
		DaemonVersion:       "v1.2.3",
		WindowHostAvailable: false,
	})
	if resp.Error != nil {
		t.Fatalf("成功响应不应带 error：%+v", resp.Error)
	}
	var status ServiceStatus
	if err := json.Unmarshal(resp.Payload, &status); err != nil {
		t.Fatalf("ServiceStatus 载荷解码失败：%v", err)
	}
	if status.DaemonVersion != "v1.2.3" || status.WindowHostAvailable {
		t.Fatalf("ServiceStatus 载荷被改变：%+v", status)
	}
}

func TestProtocolErrorCodesAreStableStrings(t *testing.T) {
	want := map[ErrorCode]string{
		CodeBadFrame:              "bad_frame",
		CodeFrameTooLarge:         "frame_too_large",
		CodeVersionMismatch:       "version_mismatch",
		CodeInvalidRequestID:      "invalid_request_id",
		CodeUnknownCommand:        "unknown_command",
		CodeUnexpectedPayload:     "unexpected_payload",
		CodeWindowHostUnavailable: "window_host_unavailable",
		CodeServiceStopping:       "service_stopping",
		CodeProtocolError:         "protocol_error",
		CodeServiceUnavailable:    "service_unavailable",
		CodeServiceAccessDenied:   "service_access_denied",
		CodeServiceNotResponding:  "service_not_responding",
		CodeConnectFailed:         "connect_failed",
		CodeInternalError:         "internal_error",
	}
	for code, literal := range want {
		if string(code) != literal {
			t.Fatalf("错误码 %q 必须稳定为 %q", code, literal)
		}
	}
}

// TestConnectOutcomesAreMutuallyExclusive 验证连接结果互不等价。
//
// launcher 只在「无 service」时启动新的 desktop-service；若 errors.Is 把
// 「未响应」或「无法归类」也当成「无 service」，就会在已有 service 旁边
// 起出第二个实例。
func TestConnectOutcomesAreMutuallyExclusive(t *testing.T) {
	outcomes := []error{ErrServiceUnavailable, ErrServiceAccessDenied, ErrServiceNotResponding, ErrConnectFailed}
	for i, a := range outcomes {
		for j, b := range outcomes {
			if i == j {
				continue
			}
			if errors.Is(a, b) {
				t.Fatalf("连接结果 %v 不得与 %v 等价", a, b)
			}
		}
	}
}

// TestConnectFailedIsNotTreatedAsNoService 验证「无法归类的连接失败」不会被
// launcher 当成「没有 service」。
func TestConnectFailedIsNotTreatedAsNoService(t *testing.T) {
	if errors.Is(ErrConnectFailed, ErrServiceUnavailable) {
		t.Fatal("connect_failed 不得等价于 service_unavailable")
	}
	// 反向也必须是 false：判定只认明确的 service_unavailable。
	if errors.Is(ErrServiceUnavailable, ErrConnectFailed) {
		t.Fatal("service_unavailable 不得等价于 connect_failed")
	}
}
