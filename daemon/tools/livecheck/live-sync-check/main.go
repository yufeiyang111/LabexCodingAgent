// live-sync-check 用真实后端验证 S5 的网页触发链路（AC-T-01 / 03 / 05 / 07）。
//
// 它做的是"网页点一次同步"的完整替身：生成配对码 → 注册设备 → 确认 →
// 建立真实 WSS 连接 → HTTP 触发 → 收 sync.notify → 回 sync.pull →
// 收 sync.batch → 写盘 → 回 sync.applied → 轮询 status 直到 complete。
//
// 为什么必须打真实后端：D-08 的整条链路（HTTP 触发 → 内存队列 → WSS 投递 →
// 会话状态 → status）里没有一个环节能在单测里成立——单测的 sender 是假的，
// 而这里"设备不在线"和"设备在线"是两套完全不同的分支。
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	daemonsync "github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/applier"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/transport"
)

func main() {
	baseURL := flag.String("base", "http://127.0.0.1:8099", "后端根地址")
	token := flag.String("token", "", "用户 JWT")
	projectID := flag.Int("project", 0, "要同步的 project id")
	keep := flag.Bool("keep", false, "保留临时工作目录（排障用）")
	flag.Parse()
	if *token == "" || *projectID == 0 {
		fail("-token 与 -project 都是必需的")
	}

	workDir, err := os.MkdirTemp("", "labex-live-sync-")
	if err != nil {
		fail(err.Error())
	}
	if !*keep {
		defer os.RemoveAll(workDir)
	}
	stateDir := filepath.Join(workDir, "state")
	target := filepath.Join(workDir, "project")
	for _, dir := range []string{stateDir, target} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			fail(err.Error())
		}
	}
	fmt.Printf("工作目录：%s\n", workDir)

	api := &apiClient{base: *baseURL, token: *token}

	// 1. 配对码
	pairCode, err := api.pairCode()
	if err != nil {
		fail("生成配对码：" + err.Error())
	}
	fmt.Printf("1. 配对码 %s\n", pairCode)

	// 2. 注册 + 确认
	deviceID, refreshToken, err := api.register(pairCode)
	if err != nil {
		fail("注册：" + err.Error())
	}
	if err := api.confirm(deviceID); err != nil {
		fail("确认设备：" + err.Error())
	}
	fmt.Printf("2. 设备已确认：%s\n", deviceID)
	defer func() { _ = api.revoke(deviceID) }()

	// 3. 设备离线时触发 → 必须报告 queued=true
	outcome, err := api.trigger(*projectID)
	if err != nil {
		fail("离线触发：" + err.Error())
	}
	if !outcome.Queued {
		fail("设备离线时触发应返回 queued=true，实际 false")
	}
	fmt.Println("3. 离线触发已排队（queued=true）")

	// 4. 建立 WSS 长连接（与真实 daemon 同一条路径）
	conn, err := dial(wsBase(*baseURL), deviceID, refreshToken)
	if err != nil {
		fail("WSS 握手：" + err.Error())
	}
	defer conn.Close()
	messageReader := startReader(conn)
	fmt.Println("4. WSS 已认证（hello_ack 已收到）")

	// 5. 上线后队列里的通知应被补发
	notify, err := messageReader.waitFor("sync.notify", 10*time.Second)
	if err != nil {
		fail("等待排队中的 sync.notify：" + err.Error())
	}
	fmt.Printf("5. 收到补发的 sync.notify：latest_cursor=%v\n", notify.Body["latest_cursor"])

	// 6. 连点 5 次：会话在第 3 步已建立且尚未被消费，五次都必须被判为「进行中」
	//    且不产生新的 sync.notify（AC-T-07）。
	dropped := 0
	for i := 0; i < 5; i++ {
		outcome, triggerErr := api.trigger(*projectID)
		if triggerErr != nil {
			fail("连点触发：" + triggerErr.Error())
		}
		if outcome.InProgress {
			dropped++
		}
	}
	if dropped != 5 {
		fail(fmt.Sprintf("连同第 3 步的会话，5 次点击都应被判为进行中，实际 %d", dropped))
	}
	if err := messageReader.expectNoNotify(time.Second); err != nil {
		fail(err.Error())
	}
	fmt.Println("6. 连点 5 次全部合并到同一次同步，未产生新通知（AC-T-07）")

	// 7. 走完整同步：daemon 侧用真实 sync.Client
	client := daemonsync.NewClient(
		daemonsync.NewEngine(applier.DefaultLimits(), transport.DefaultTransportLimits()),
		stateDir,
		[]daemonsync.Binding{{ProjectID: *projectID, LocalPath: target}})
	sender := &wsSender{conn: conn}
	client.Attach(sender)
	client.Downloader = &transport.Downloader{DeviceID: deviceID}
	client.OnTimings = func(workspaceID string, timings daemonsync.PhaseTimings, total time.Duration, files int) {
		fmt.Printf("    %s\n", daemonsync.TimingsLine(workspaceID, files, timings, total))
	}

	if err := client.Pull(nil, fmt.Sprint(*projectID)); err != nil {
		fail("发出 sync.pull：" + err.Error())
	}
	// 同步进行中每 150ms 采样一次 status：这是网页在轮询时实际能拿到的东西。
	sampler := startStatusSampler(api, *projectID)
	syncStart := time.Now()
	// 同步是"收消息 → 写盘 → 发回报"的循环，直到不再有新消息。
	// 不能等服务器回 sync.applied —— 那条消息是**我们**发给服务器的。
	if err := pumpIdle(messageReader, client, 1500*time.Millisecond, 120*time.Second); err != nil {
		fail("处理同步消息：" + err.Error())
	}
	syncElapsed := time.Since(syncStart)
	samples := sampler.stop()
	sent := sender.snapshot()
	fmt.Printf("7. daemon 已回报：%s\n", sent.describe())
	progressSent := sent.counts["sync.progress"]
	fmt.Printf("    进度消息 %d 条 / %.2fs = %.1f 条/秒（上限 4）\n",
		progressSent, syncElapsed.Seconds(), float64(progressSent)/syncElapsed.Seconds())
	fmt.Printf("    网页侧采样 %d 次：首次有分母 %s，最大 %s，终态 %s\n",
		samples.count, samples.firstWithTotal, samples.maxApplied, samples.last)

	// 8. status 轮询到 complete
	status, err := api.waitComplete(*projectID, 20*time.Second)
	if err != nil {
		fail("轮询 status：" + err.Error())
	}
	fmt.Printf("8. status：phase=%v applied=%v latest=%v complete=%v\n",
		status["phase"], status["appliedCursor"], status["latestCursor"], status["complete"])

	// 9. 文件确实落盘
	files, err := countFiles(target)
	if err != nil {
		fail(err.Error())
	}
	if files == 0 {
		fail("同步完成但本地没有任何文件")
	}
	fmt.Printf("9. 本地已写入 %d 个文件\n", files)

	// 10. 同步完成后再触发一次：会话已终结，必须是新的一次
	again, err := api.trigger(*projectID)
	if err != nil {
		fail("完成后再次触发：" + err.Error())
	}
	if again.InProgress {
		fail("上一次同步已结束，新触发不应被判为进行中")
	}
	if _, err := messageReader.waitFor("sync.notify", 10*time.Second); err != nil {
		fail("同步结束后再次触发应重新投递通知：" + err.Error())
	}
	fmt.Println("10. 上一次同步结束后可再次触发（会话可替换）")

	fmt.Println("通过：触发 → 投递 → 拉取 → 写盘 → 回报 → 状态 全链路一致。")
}

// apiClient 只封装本检查用到的 REST 端点。
type apiClient struct {
	base  string
	token string
}

func (c *apiClient) do(method, path string, body any, out any) error {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(raw)
	}
	request, err := http.NewRequest(method, c.base+path, reader)
	if err != nil {
		return err
	}
	if c.token != "" {
		request.Header.Set("Authorization", "Bearer "+c.token)
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		return err
	}
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("http %d: %s", response.StatusCode, truncate(string(raw), 200))
	}
	var envelope struct {
		Code    int             `json:"code"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	if envelope.Code != 0 {
		return fmt.Errorf("code=%d message=%s", envelope.Code, envelope.Message)
	}
	if out != nil {
		return json.Unmarshal(envelope.Data, out)
	}
	return nil
}

func (c *apiClient) pairCode() (string, error) {
	var data struct {
		Code string `json:"code"`
	}
	err := c.do(http.MethodPost, "/api/devices/pair-code", map[string]any{}, &data)
	return data.Code, err
}

func (c *apiClient) register(pairCode string) (string, string, error) {
	var data struct {
		DeviceID     string `json:"deviceId"`
		RefreshToken string `json:"refreshToken"`
	}
	err := c.do(http.MethodPost, "/api/devices/register", map[string]any{
		"pairCode":          strings.ReplaceAll(pairCode, "-", ""),
		"pubkeyFingerprint": "live-sync-check",
		"os":                "windows",
		"hostname":          "live-sync-check",
		"daemonVersion":     "0.5.0-s5",
	}, &data)
	return data.DeviceID, data.RefreshToken, err
}

func (c *apiClient) confirm(deviceID string) error {
	return c.do(http.MethodPost, "/api/devices/"+deviceID+"/confirm", map[string]any{}, nil)
}

func (c *apiClient) revoke(deviceID string) error {
	return c.do(http.MethodDelete, "/api/devices/"+deviceID, map[string]any{"reason": "live-sync-check"}, nil)
}

// triggerOutcome 是 POST /sync/{ws}/pull 的响应里本检查用到的字段。
//
// queued 与 inProgress 是两件不同的事，脚本必须分开看：
// queued=true 表示"设备离线，已排队"；inProgress=true 表示"已有同步在跑，本次被合并"。
// 把它们混成一个布尔会让"连点幂等"和"离线排队"两条断言互相冒充。
type triggerOutcome struct {
	Queued     bool `json:"queued"`
	InProgress bool `json:"inProgress"`
}

func (c *apiClient) trigger(projectID int) (triggerOutcome, error) {
	var outcome triggerOutcome
	err := c.do(http.MethodPost, fmt.Sprintf("/api/sync/%d/pull", projectID), map[string]any{}, &outcome)
	return outcome, err
}

func (c *apiClient) waitComplete(projectID int, timeout time.Duration) (map[string]any, error) {
	deadline := time.Now().Add(timeout)
	var last map[string]any
	for time.Now().Before(deadline) {
		var data map[string]any
		if err := c.do(http.MethodGet, fmt.Sprintf("/api/sync/%d/status", projectID), nil, &data); err != nil {
			return nil, err
		}
		last = data
		if complete, _ := data["complete"].(bool); complete {
			return data, nil
		}
		_ = waitFor(200 * time.Millisecond)
	}
	return last, fmt.Errorf("15 秒内未追平：%v", last)
}

// wsSender 把 sync.Client 的发送接到真实 WebSocket 上，并记录发出去的消息
// （用于断言 daemon 确实回报了 sync.applied，而不是只看服务端日志）。
type wsSender struct {
	conn *websocket.Conn

	mu       sync.Mutex
	messages map[string]int
	last     map[string]map[string]any
}

func (s *wsSender) Send(messageType string, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	s.mu.Lock()
	if s.messages == nil {
		s.messages = map[string]int{}
		s.last = map[string]map[string]any{}
	}
	s.messages[messageType]++
	s.last[messageType] = body
	s.mu.Unlock()
	return s.conn.WriteJSON(map[string]any{
		"id":      fmt.Sprintf("live_%d", time.Now().UnixNano()),
		"type":    messageType,
		"ts":      time.Now().UnixMilli(),
		"payload": payload,
	})
}

type sendSummary struct {
	counts map[string]int
	last   map[string]map[string]any
}

func (s *wsSender) snapshot() sendSummary {
	s.mu.Lock()
	defer s.mu.Unlock()
	counts := make(map[string]int, len(s.messages))
	for key, value := range s.messages {
		counts[key] = value
	}
	last := make(map[string]map[string]any, len(s.last))
	for key, value := range s.last {
		last[key] = value
	}
	return sendSummary{counts: counts, last: last}
}

func (s sendSummary) describe() string {
	applied, ok := s.last["sync.applied"]
	if !ok {
		return fmt.Sprintf("未回报 sync.applied（已发 %v）", s.counts)
	}
	return fmt.Sprintf("sync.pull×%d，sync.applied×%d（applied_cursor=%v conflicts=%v skipped=%s）",
		s.counts["sync.pull"], s.counts["sync.applied"],
		applied["applied_cursor"], countOf(applied["conflicts"]), skipReasons(applied["skipped"]))
}

// skipReasons 按原因归类跳过项。
//
// 只看"写了几个文件"无法判断同步是否正确：301 个文件只写 40 个，
// 可能全是二进制（合理跳过），也可能是路径被判非法（真缺陷）。
// 把原因打出来，验收时才能分辨这两种情况。
func skipReasons(value any) string {
	list, ok := value.([]any)
	if !ok || len(list) == 0 {
		return "0"
	}
	counts := map[string]int{}
	for _, item := range list {
		entry, ok := item.(map[string]any)
		if !ok {
			continue
		}
		reason, _ := entry["Reason"].(string)
		if reason == "" {
			reason = "unknown"
		}
		counts[reason]++
	}
	parts := make([]string, 0, len(counts))
	for reason, count := range counts {
		parts = append(parts, fmt.Sprintf("%s=%d", reason, count))
	}
	sort.Strings(parts)
	return fmt.Sprintf("%d(%s)", len(list), strings.Join(parts, ","))
}

func dial(wsURL, deviceID, refreshToken string) (*websocket.Conn, error) {
	conn, _, err := websocket.DefaultDialer.Dial(wsURL+"/api/ws/device", nil)
	if err != nil {
		return nil, err
	}
	hello := map[string]any{
		"id":   "hello_1",
		"type": "auth.hello",
		"ts":   time.Now().UnixMilli(),
		"payload": map[string]any{
			"device_id":        deviceID,
			"refresh_token":    refreshToken,
			"protocol_version": 1,
			"os":               "windows",
			"hostname":         "live-sync-check",
			"daemon_version":   "0.5.0-s5",
			"capabilities":     []string{"sync"},
			"client_time":      time.Now().UnixMilli(),
		},
	}
	if err := conn.WriteJSON(hello); err != nil {
		conn.Close()
		return nil, err
	}
	_, raw, err := conn.ReadMessage()
	if err != nil {
		conn.Close()
		return nil, err
	}
	var envelope struct {
		Type    string          `json:"type"`
		Payload json.RawMessage `json:"payload"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		conn.Close()
		return nil, err
	}
	if envelope.Type != "auth.hello_ack" {
		conn.Close()
		return nil, fmt.Errorf("握手返回 %s 而不是 hello_ack：%s", envelope.Type, truncate(string(raw), 300))
	}
	return conn, nil
}

// statusSampler 在同步进行中按固定间隔采样 GET /sync/{ws}/status，
// 记录网页轮询实际能看到的进度快照。
type statusSampler struct {
	api      *apiClient
	project  int
	stopCh   chan struct{}
	doneCh   chan statusSamples
	count    int
	first    string
	maxSeen  int
	maxText  string
	lastText string
}

type statusSamples struct {
	count          int
	firstWithTotal string
	maxApplied     string
	last           string
}

func startStatusSampler(api *apiClient, projectID int) *statusSampler {
	s := &statusSampler{api: api, project: projectID, stopCh: make(chan struct{}), doneCh: make(chan statusSamples, 1)}
	go func() {
		ticker := time.NewTicker(150 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-s.stopCh:
				s.doneCh <- statusSamples{count: s.count, firstWithTotal: s.first, maxApplied: s.maxText, last: s.lastText}
				return
			case <-ticker.C:
				var data map[string]any
				if err := s.api.do(http.MethodGet, fmt.Sprintf("/api/sync/%d/status", s.project), nil, &data); err != nil {
					continue
				}
				s.count++
				text := fmt.Sprintf("%v/%v@%v", data["applied"], data["total"], data["progressPhase"])
				if s.first == "" {
					if total, _ := data["total"].(float64); total > 0 {
						s.first = text
					}
				}
				if applied, _ := data["applied"].(float64); int(applied) >= s.maxSeen {
					s.maxSeen = int(applied)
					s.maxText = text
				}
				s.lastText = text
			}
		}
	}()
	return s
}

func (s *statusSampler) stop() statusSamples {
	close(s.stopCh)
	return <-s.doneCh
}

// reader 持续读连接并把消息推进 channel。
//
// 为什么必须是独立 goroutine 而不是"按需读 + 读超时"：gorilla 的连接在
// SetReadDeadline 超时之后会**永久损坏**（后续每次读都返回同一个错误），
// 用它实现"这段时间没收到消息"会把连接自己弄死——本检查第一次跑就是这样
// 在第 6 步之后把所有后续消息丢光的。
type reader struct {
	messages chan inbound
	failure  chan error
}

type inbound struct {
	Type    string
	Payload json.RawMessage
	Body    map[string]any
}

func startReader(conn *websocket.Conn) *reader {
	r := &reader{messages: make(chan inbound, 64), failure: make(chan error, 1)}
	go func() {
		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				r.failure <- err
				close(r.messages)
				return
			}
			var envelope struct {
				Type    string          `json:"type"`
				Payload json.RawMessage `json:"payload"`
			}
			if err := json.Unmarshal(raw, &envelope); err != nil {
				continue
			}
			var body map[string]any
			_ = json.Unmarshal(envelope.Payload, &body)
			r.messages <- inbound{Type: envelope.Type, Payload: envelope.Payload, Body: body}
		}
	}()
	return r
}

// next 等一条消息，超时返回 (nil, nil)——超时不是错误。
func (r *reader) next(timeout time.Duration) (*inbound, error) {
	select {
	case message, ok := <-r.messages:
		if !ok {
			return nil, <-r.failure
		}
		return &message, nil
	case <-time.After(timeout):
		return nil, nil
	}
}

// expectNoNotify 在窗口期内不应收到 sync.notify（连点幂等）。
func (r *reader) expectNoNotify(window time.Duration) error {
	deadline := time.Now().Add(window)
	for time.Now().Before(deadline) {
		message, err := r.next(time.Until(deadline))
		if err != nil {
			return err
		}
		if message == nil {
			return nil
		}
		if message.Type == "sync.notify" {
			return fmt.Errorf("连点 5 次产生了额外的 sync.notify，单飞失效")
		}
	}
	return nil
}

// waitFor 等一条指定类型的消息。
func (r *reader) waitFor(messageType string, timeout time.Duration) (*inbound, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		message, err := r.next(time.Until(deadline))
		if err != nil {
			return nil, err
		}
		if message == nil {
			break
		}
		if message.Type == messageType {
			return message, nil
		}
	}
	return nil, fmt.Errorf("%s 超时未到达", messageType)
}

// pumpUntil 把消息喂给 sync.Client，直到出现指定的消息类型。
func pumpUntil(r *reader, client *daemonsync.Client, wantType string, timeout time.Duration) (map[string]any, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		message, err := r.next(time.Until(deadline))
		if err != nil {
			return nil, err
		}
		if message == nil {
			break
		}
		if message.Type == wantType {
			return message.Body, nil
		}
		if err := client.HandleMessage(nil, message.Type, message.Payload); err != nil {
			return nil, fmt.Errorf("%s：%w", message.Type, err)
		}
	}
	return nil, fmt.Errorf("%s 超时未到达", wantType)
}

// pumpIdle 持续喂消息，直到**连续空闲**超过 idleWindow。
//
// 为什么用"空闲"而不是"收到某个类型就停"：同步是收 → 写 → 回报的循环，
// 服务端不会回 sync.applied（那是客户端发的）。分片通道还会先来一堆
// sync.batch.chunk，只有全部收齐并写完才会停下。判断"做完了"只能靠
// "没有新消息进来"。
func pumpIdle(r *reader, client *daemonsync.Client, idleWindow, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		message, err := r.next(idleWindow)
		if err != nil {
			return err
		}
		if message == nil {
			return nil
		}
		if err := client.HandleMessage(nil, message.Type, message.Payload); err != nil {
			return fmt.Errorf("%s：%w", message.Type, err)
		}
	}
	return fmt.Errorf("同步在 %s 内未收敛", timeout)
}

func countFiles(root string) (int, error) {
	count := 0
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if !info.IsDir() {
			count++
		}
		return nil
	})
	return count, err
}

func countOf(value any) int {
	if list, ok := value.([]any); ok {
		return len(list)
	}
	return 0
}

func wsBase(raw string) string {
	trimmed := strings.TrimSuffix(raw, "/")
	if strings.HasPrefix(trimmed, "https://") {
		return "wss://" + strings.TrimPrefix(trimmed, "https://")
	}
	return "ws://" + strings.TrimPrefix(trimmed, "http://")
}

func waitFor(duration time.Duration) error {
	time.Sleep(duration)
	return nil
}

func truncate(value string, max int) string {
	if len(value) <= max {
		return value
	}
	return value[:max] + "…"
}

func fail(message string) {
	fmt.Fprintln(os.Stderr, "live-sync-check failed: "+message)
	os.Exit(1)
}
