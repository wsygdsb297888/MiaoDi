package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"doumao/internal/auth"
	"doumao/internal/config"
	"doumao/internal/input"

	"github.com/gorilla/websocket"
)

// 测试注入：不真正模拟输入，记录调用。
// 必须加锁：输入在 runInputWorker 的独立 goroutine 里执行，
// 而断言发生在测试 goroutine，无锁读写会触发 -race 告警。
var (
	inputRecMu     sync.Mutex
	typeTextCalls  []string
	backspaceCalls []int
)

// recorderTypeText 是底层的记录实现。必须单独保存：测试若写成
// `record := input.TypeText` 再 `SetTypeText(func(t){ record(t) })`，
// record 实际指向导出的包装函数 TypeText，SetTypeText 之后它会调到新函数，
// 形成无限递归（并让 worker 卡死、Close 永久阻塞）。
var recorderTypeText = func(text string) {
	inputRecMu.Lock()
	typeTextCalls = append(typeTextCalls, text)
	inputRecMu.Unlock()
}

func resetInputRecorder() {
	inputRecMu.Lock()
	typeTextCalls = nil
	backspaceCalls = nil
	inputRecMu.Unlock()
	input.SetTypeText(recorderTypeText)
	input.SetSendBackspaces(func(count int) {
		inputRecMu.Lock()
		backspaceCalls = append(backspaceCalls, count)
		inputRecMu.Unlock()
	})
}

// snapshotInput 取输入记录的副本（并发安全）。
func snapshotInput() (texts []string, backs []int) {
	inputRecMu.Lock()
	defer inputRecMu.Unlock()
	return append([]string(nil), typeTextCalls...), append([]int(nil), backspaceCalls...)
}

// waitInput 等待输入 worker 完成（队列异步执行，断言前需轮询）。
func waitInput(t *testing.T, timeout time.Duration, cond func(texts []string, backs []int) bool) ([]string, []int) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		texts, backs := snapshotInput()
		if cond(texts, backs) {
			return texts, backs
		}
		if time.Now().After(deadline) {
			return texts, backs
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func makeCfg(authOn bool) *config.Config {
	return &config.Config{
		Port:          0,
		AuthEnabled:   authOn,
		AuthCode:      "",
		CodeLength:    4,
		MaxAttempts:   3,
		LockSeconds:   30,
		TokenTTL:      300,
		WSTokenTTL:    120,
		WSIdleSeconds: 0, // 测试禁用空闲清理
		SessionTTL:    86400,
	}
}

func newTestServer(t *testing.T, authOn bool) (*httptest.Server, *Deps) {
	t.Helper()
	resetInputRecorder()
	deps := NewDeps(makeCfg(authOn), auth.NewFromMap(map[string]string{
		"auth_enabled": boolStr(authOn), "auth_code": "1234",
	}))
	mux := http.NewServeMux()
	srv := httptest.NewServer(NewHandler(mux, deps)) // 与生产一致：含 HostGuard
	t.Cleanup(srv.Close)
	t.Cleanup(deps.Close) // 停止输入 worker，避免 goroutine 泄漏与全局注入竞争
	return srv, deps
}

func boolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

// wsURL 转换 http 地址为 ws 地址。
func wsURL(httpURL, path string) string {
	return "ws" + strings.TrimPrefix(httpURL, "http") + path
}

// dial 建立测试连接。
func dial(t *testing.T, srv *httptest.Server, token string) (*websocket.Conn, *websocket.Conn) {
	t.Helper()
	u := wsURL(srv.URL, "/ws")
	if token != "" {
		u += "?token=" + token
	}
	ws, resp, err := websocket.DefaultDialer.Dial(u, nil)
	if err != nil {
		if resp != nil {
			t.Fatalf("dial 失败: %v (%d)", err, resp.StatusCode)
		}
		t.Fatalf("dial 失败: %v", err)
	}
	return ws, ws
}

// recvUntil 循环接收直到指定类型出现（跳过 baseline/session 等连接期消息）。
func recvUntil(t *testing.T, ws *websocket.Conn, msgType string) map[string]any {
	t.Helper()
	_ = ws.SetReadDeadline(time.Now().Add(3 * time.Second))
	for {
		_, raw, err := ws.ReadMessage()
		if err != nil {
			t.Fatalf("等待 %s 超时: %v", msgType, err)
		}
		var data map[string]any
		if err := json.Unmarshal(raw, &data); err != nil {
			continue
		}
		if data["type"] == msgType {
			return data
		}
	}
}

func wsSend(t *testing.T, ws *websocket.Conn, v any) {
	t.Helper()
	if err := ws.WriteJSON(v); err != nil {
		t.Fatalf("send: %v", err)
	}
}

// ---------- diff / synced ----------

func TestDiffReceivesSyncedAck(t *testing.T) {
	srv, _ := newTestServer(t, false)
	ws, _ := dial(t, srv, "")
	defer ws.Close()

	wsSend(t, ws, map[string]any{"type": "diff", "newText": "你好喵喵"})
	data := recvUntil(t, ws, "synced")
	if data["text"] != "你好喵喵" {
		t.Fatalf("synced text %v", data["text"])
	}
	texts, _ := waitInput(t, time.Second, func(tx []string, _ []int) bool { return len(tx) == 1 })
	if len(texts) != 1 || texts[0] != "你好喵喵" {
		t.Fatalf("typeTextCalls %v", texts)
	}
}

func TestInjectTypesText(t *testing.T) {
	srv, _ := newTestServer(t, false)
	ws, _ := dial(t, srv, "")
	defer ws.Close()

	wsSend(t, ws, map[string]any{"type": "inject", "text": "重新发送的这句话"})
	texts, _ := waitInput(t, time.Second, func(tx []string, _ []int) bool { return len(tx) == 1 })
	if len(texts) != 1 || texts[0] != "重新发送的这句话" {
		t.Fatalf("typeTextCalls %v", texts)
	}
}

// ---------- undo ----------

func TestUndoBackspacesTextLength(t *testing.T) {
	srv, _ := newTestServer(t, false)
	ws, _ := dial(t, srv, "")
	defer ws.Close()

	// 先建立基线（末尾块），撤回才允许退格
	wsSend(t, ws, map[string]any{"type": "diff", "newText": "撤回这段文本"})
	recvUntil(t, ws, "synced")
	wsSend(t, ws, map[string]any{"type": "undo", "text": "撤回这段文本"})
	_, backs := waitInput(t, time.Second, func(_ []string, b []int) bool { return len(b) == 1 })
	if len(backs) != 1 || backs[0] != 6 {
		t.Fatalf("backspaceCalls %v (应为码点数 6)", backs)
	}
}

func TestUndoMiddleBlockDoesNotBackspace(t *testing.T) {
	srv, deps := newTestServer(t, false)
	ws, _ := dial(t, srv, "")
	defer ws.Close()

	wsSend(t, ws, map[string]any{"type": "diff", "newText": "甲乙丙"})
	recvUntil(t, ws, "synced")
	wsSend(t, ws, map[string]any{"type": "diff", "newText": "甲乙丙丁戊"})
	recvUntil(t, ws, "synced")
	// 撤回中间块"甲乙丙"（不在基线末尾）→ 不退格
	wsSend(t, ws, map[string]any{"type": "undo", "text": "甲乙丙"})
	recvUntil(t, ws, "undo_partial")
	time.Sleep(50 * time.Millisecond)
	if _, backs := snapshotInput(); len(backs) != 0 {
		t.Fatalf("backspaceCalls %v (不应退格)", backs)
	}
	// 基线已扣减：下次手机编辑 diff 以扣减后的基线计算
	if deps.Engine.Baseline() != "丁戊" {
		t.Fatalf("baseline %q", deps.Engine.Baseline())
	}
}

func TestUndoUpdatesBaselineNoGhostBackspace(t *testing.T) {
	srv, deps := newTestServer(t, false)
	ws, _ := dial(t, srv, "")
	defer ws.Close()

	wsSend(t, ws, map[string]any{"type": "diff", "newText": "ABC"})
	recvUntil(t, ws, "synced")
	wsSend(t, ws, map[string]any{"type": "undo", "text": "ABC"})
	waitInput(t, time.Second, func(_ []string, b []int) bool { return len(b) == 1 })
	if deps.Engine.Baseline() != "" {
		t.Fatalf("baseline %q", deps.Engine.Baseline())
	}
	// 手机端同步删掉 ABC 后继续输入 "AB"：基线空 → 纯新增，无退格
	wsSend(t, ws, map[string]any{"type": "diff", "newText": "AB"})
	data := recvUntil(t, ws, "synced")
	if data["text"] != "AB" {
		t.Fatalf("synced %v", data["text"])
	}
	waitInput(t, time.Second, func(_ []string, b []int) bool { return len(b) == 1 })
	if _, backs := snapshotInput(); len(backs) != 1 || backs[0] != 3 {
		t.Fatalf("backspaceCalls %v (仅 undo 那一次)", backs)
	}
}

// ---------- 认证链 ----------

func TestSessionTokenAllowsReconnect(t *testing.T) {
	srv, deps := newTestServer(t, true)

	// 用验证码换一次性 ws_token
	resp, err := http.Post(srv.URL+"/api/auth/code", "application/json",
		strings.NewReader(`{"code":"1234"}`))
	if err != nil {
		t.Fatal(err)
	}
	var data map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&data)
	if data["ok"] != true {
		t.Fatalf("auth data %v", data)
	}
	wsToken := data["ws_token"].(string)

	// 第一次连接：ws_token 通过，服务端下发可复用 session token
	ws1, _ := dial(t, srv, wsToken)
	sd := recvUntil(t, ws1, "session")
	sessionToken := sd["token"].(string)
	// baseline 也应下发（基线同步机制）
	recvUntil(t, ws1, "baseline")
	ws1.Close()

	// 断开后用 session token 重连：应通过（不再要求认证）
	ws2, _ := dial(t, srv, sessionToken)
	sd2 := recvUntil(t, ws2, "session")
	if sd2["token"] == "" {
		t.Fatal("session token 应下发")
	}
	ws2.Close()

	// 一次性 ws_token 已消费。清除本测试期间产生的可信 IP 记忆，
	// 再验证重放被拒（不可信 IP + 无效 token → auth_required）
	deps.Auth.UntrustAllIPs()
	ws3, _ := dial(t, srv, wsToken)
	msg := recvUntil(t, ws3, "auth_required")
	_ = msg
	ws3.Close()
}

func TestTrustedIPConnectsWithoutToken(t *testing.T) {
	srv, _ := newTestServer(t, true)

	// 验证码认证成功 → 来源 IP 进入可信列表
	resp, _ := http.Post(srv.URL+"/api/auth/code", "application/json",
		strings.NewReader(`{"code":"1234"}`))
	var data map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&data)
	if data["ok"] != true {
		t.Fatalf("auth data %v", data)
	}
	// 不带任何 token 直连：凭可信 IP 应通过（不再回 auth_required）
	ws, _ := dial(t, srv, "")
	defer ws.Close()
	sd := recvUntil(t, ws, "session")
	if sd["token"] == "" {
		t.Fatal("session token 应下发")
	}
}

func TestUntrustedIPWithoutTokenRejected(t *testing.T) {
	srv, _ := newTestServer(t, true)

	// 未经认证，直接连：应被要求认证
	ws, _ := dial(t, srv, "")
	defer ws.Close()
	recvUntil(t, ws, "auth_required")
}

func TestBaselineSentOnConnect(t *testing.T) {
	srv, deps := newTestServer(t, false)
	deps.Engine.SetBaseline("已有基线内容")

	ws, _ := dial(t, srv, "")
	defer ws.Close()
	data := recvUntil(t, ws, "baseline")
	if data["text"] != "已有基线内容" {
		t.Fatalf("baseline %v", data["text"])
	}
}

func TestDiffAckNotSentWhenNothingNew(t *testing.T) {
	srv, _ := newTestServer(t, false)
	ws, _ := dial(t, srv, "")
	defer ws.Close()

	wsSend(t, ws, map[string]any{"type": "diff", "newText": ""})
	time.Sleep(100 * time.Millisecond)
	if texts, backs := snapshotInput(); len(texts) != 0 || len(backs) != 0 {
		t.Fatalf("不应有输入: type=%v backspace=%v", texts, backs)
	}
}

func TestWSIdleTimeoutDisconnects(t *testing.T) {
	srv, deps := newTestServer(t, false)
	deps.Config.WSIdleSeconds = 0.3 // 300ms 空闲超时

	ws, _ := dial(t, srv, "")
	defer ws.Close()
	recvUntil(t, ws, "baseline") // 吃掉连接期消息

	// 不发任何消息，等待超过空闲超时，服务端应主动断开
	_ = ws.SetReadDeadline(time.Now().Add(2 * time.Second))
	closed := false
	for i := 0; i < 40 && !closed; i++ {
		if _, _, err := ws.ReadMessage(); err != nil {
			closed = true
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !closed {
		t.Fatal("空闲超时后连接未被服务端关闭")
	}
	// 服务端断开后应从连接表移除，避免僵尸连接残留
	deadline := time.Now().Add(1 * time.Second)
	for time.Now().Before(deadline) {
		deps.Mu.Lock()
		n := len(deps.Connected)
		deps.Mu.Unlock()
		if n == 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("断开连接应从 Connected 移除")
}

// ---------- HTTP 认证接口 ----------

func TestAuthCodeWrongResponse(t *testing.T) {
	srv, _ := newTestServer(t, true)
	resp, _ := http.Post(srv.URL+"/api/auth/code", "application/json",
		strings.NewReader(`{"code":"9999"}`))
	var data map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&data)
	if data["ok"] != false || data["error"] != "wrong_code" {
		t.Fatalf("data %v", data)
	}
	if data["attempts_left"] != float64(2) {
		t.Fatalf("attempts_left %v", data["attempts_left"])
	}
}

func TestAuthTokenInvalid(t *testing.T) {
	srv, _ := newTestServer(t, true)
	resp, _ := http.Post(srv.URL+"/api/auth/token", "application/json",
		strings.NewReader(`{"token":"bogus"}`))
	var data map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&data)
	if data["ok"] != false || data["error"] != "token_invalid" {
		t.Fatalf("data %v", data)
	}
}

// ---------- 输入串行化 ----------

// 多连接并发 diff 时，输入必须按基线顺序串行执行，不能交错。
func TestConcurrentDiffsAreSerialized(t *testing.T) {
	srv, deps := newTestServer(t, false)

	// 让"输入"变慢，放大交错窗口：若未串行化，退格与粘贴必然交错。
	// 必须包装底层的 recorderTypeText，不能读 input.TypeText——
	// 后者是导出包装函数，会递归调用自身。
	input.SetTypeText(func(text string) {
		time.Sleep(5 * time.Millisecond)
		recorderTypeText(text)
	})

	// 两条连接各自追加不同内容
	var wg sync.WaitGroup
	for i, txt := range []string{"AAA", "BBB"} {
		wg.Add(1)
		go func(i int, txt string) {
			defer wg.Done()
			ws, _, err := websocket.DefaultDialer.Dial(wsURL(srv.URL, "/ws"), nil)
			if err != nil {
				return
			}
			defer ws.Close()
			_ = ws.WriteJSON(map[string]any{"type": "diff", "newText": txt})
			_ = ws.SetReadDeadline(time.Now().Add(2 * time.Second))
			for {
				if _, _, err := ws.ReadMessage(); err != nil {
					return
				}
			}
		}(i, txt)
	}
	wg.Wait()

	texts, _ := waitInput(t, 2*time.Second, func(tx []string, _ []int) bool { return len(tx) >= 2 })
	if len(texts) < 2 {
		t.Fatalf("应记录两次输入，实际 %v", texts)
	}
	// 关键：基线最终必须与"某一次完整输入"一致，不能是两者的碎片拼接
	base := deps.Engine.Baseline()
	if base != "AAA" && base != "BBB" {
		t.Fatalf("基线被交错污染: %q", base)
	}
}

// detectKeyboard 计数必须随连接开关与断开正确增减。
func TestDetectKeyboardCounter(t *testing.T) {
	srv, deps := newTestServer(t, false)
	if deps.DetectKeyboardAny() {
		t.Fatal("初始不应有任何连接开启检测")
	}

	ws, _ := dial(t, srv, "")
	recvUntil(t, ws, "baseline")

	wsSend(t, ws, map[string]any{"type": "config", "detectKeyboard": true})
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) && !deps.DetectKeyboardAny() {
		time.Sleep(5 * time.Millisecond)
	}
	if !deps.DetectKeyboardAny() {
		t.Fatal("开启后应检测到")
	}

	wsSend(t, ws, map[string]any{"type": "config", "detectKeyboard": false})
	deadline = time.Now().Add(time.Second)
	for time.Now().Before(deadline) && deps.DetectKeyboardAny() {
		time.Sleep(5 * time.Millisecond)
	}
	if deps.DetectKeyboardAny() {
		t.Fatal("关闭后应归零")
	}

	// 开着检测直接断开：计数也必须归零，否则钩子会一直认为有手机在监听
	wsSend(t, ws, map[string]any{"type": "config", "detectKeyboard": true})
	time.Sleep(50 * time.Millisecond)
	ws.Close()
	deadline = time.Now().Add(time.Second)
	for time.Now().Before(deadline) && deps.DetectKeyboardAny() {
		time.Sleep(5 * time.Millisecond)
	}
	if deps.DetectKeyboardAny() {
		t.Fatal("断开连接后计数应归零")
	}
}

// ---------- Host 校验（DNS rebinding 防护） ----------

func TestHostAllowed(t *testing.T) {
	allowed := []string{
		"127.0.0.1:5000", "localhost:5000", "LOCALHOST:5000",
		"192.168.1.10:5000", "10.0.0.5:5000", "172.16.3.4:5000",
		"[::1]:5000", "::1", "[::1]",
	}
	for _, h := range allowed {
		if !hostAllowed(h) {
			t.Errorf("应放行: %q", h)
		}
	}
	denied := []string{
		"", "evil.com", "evil.com:5000", "miaodi.attacker.net:5000",
		"localhost.evil.com", "127.0.0.1.nip.io:5000",
	}
	for _, h := range denied {
		if hostAllowed(h) {
			t.Errorf("应拒绝: %q", h)
		}
	}
}

// rebinding 场景：Host 是恶意域名但来源 IP 是回环——必须被 HostGuard 拦下。
func TestHostGuardBlocksRebinding(t *testing.T) {
	srv, _ := newTestServer(t, false)
	req, _ := http.NewRequest("GET", srv.URL+"/", nil)
	req.Host = "evil.example.com"
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("恶意 Host 应返回 403，实际 %d", resp.StatusCode)
	}
}

// 控制页接口在恶意 Host 下同样不可达（这是 rebinding 窃取验证码的入口）。
func TestHostGuardBlocksStatusLeak(t *testing.T) {
	srv, _ := newTestServer(t, false)
	req, _ := http.NewRequest("GET", srv.URL+"/__status", nil)
	req.Host = "evil.example.com"
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("恶意 Host 访问 /__status 应 403，实际 %d", resp.StatusCode)
	}
}

// ---------- /__status 并发安全 ----------

// 连接表增删与 /__status 读 clients 并发时，不能触发 concurrent map read/write。
// 该缺陷是 Go 运行时 fatal error（不可 recover），因此必须由 -race 与并发压测兜住。
func TestStatusConcurrentWithConnections(t *testing.T) {
	srv, _ := newTestServer(t, false)

	done := make(chan struct{})
	var wg sync.WaitGroup

	// 持续轮询 /__status（模拟控制页 3s 轮询，这里加速）
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-done:
				return
			default:
			}
			resp, err := http.Get(srv.URL + "/__status")
			if err == nil {
				resp.Body.Close()
			}
		}
	}()

	// 反复建立/断开连接，制造 map 写
	for i := 0; i < 20; i++ {
		ws, _, err := websocket.DefaultDialer.Dial(wsURL(srv.URL, "/ws"), nil)
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		ws.Close()
	}
	close(done)
	wg.Wait()
}

// ---------- 二维码缓存时长与 token TTL 联动 ----------

// 缓存时长不得超过 token 自身有效期，否则控制页会展示已失效的二维码。
func TestQRReuseTTLFollowsTokenTTL(t *testing.T) {
	deps := NewDeps(makeCfg(false), auth.NewFromMap(map[string]string{
		"auth_enabled": "false", "token_ttl": "60",
	}))
	deps.Config.TokenTTL = 60
	got := deps.qrReuseTTL()
	if got <= 0 || got > 60*time.Second {
		t.Fatalf("token_ttl=60 时缓存时长应 ≤60s，实际 %v", got)
	}

	// TTL 大于上限时被截断到 defaultQRReuseTTL
	deps.Config.TokenTTL = 3600
	if got := deps.qrReuseTTL(); got > defaultQRReuseTTL {
		t.Fatalf("应被截断到 %v，实际 %v", defaultQRReuseTTL, got)
	}
}

// 非正 TTL 不应产生负的缓存时长（否则二维码每次轮询都换新，扫码永远失效）。
func TestQRReuseTTLNonPositive(t *testing.T) {
	deps := NewDeps(makeCfg(false), auth.NewFromMap(map[string]string{"auth_enabled": "false"}))
	deps.Config.TokenTTL = 0
	if got := deps.qrReuseTTL(); got < 0 {
		t.Fatalf("缓存时长不应为负，实际 %v", got)
	}
}

// /__status 必须始终返回可解析的 JSON，且 clients 与连接表一致。
func TestStatusFieldsPresent(t *testing.T) {
	srv, deps := newTestServer(t, false)
	resp, err := http.Get(srv.URL + "/__status")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	var d map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&d); err != nil {
		t.Fatalf("响应不是合法 JSON: %v", err)
	}
	for _, k := range []string{"address", "addresses", "no_network", "auth_enabled", "code", "port", "clients"} {
		if _, ok := d[k]; !ok {
			t.Errorf("缺少字段 %q", k)
		}
	}
	if d["clients"] != float64(len(deps.snapshot())) {
		t.Errorf("clients=%v 与连接表 %d 不一致", d["clients"], len(deps.snapshot()))
	}
	// 有网络时应带二维码
	if d["no_network"] == false {
		if s, _ := d["qr_svg"].(string); !strings.HasPrefix(s, "data:image/svg+xml;base64,") {
			t.Errorf("qr_svg 格式不对: %.40q", s)
		}
	}
}

func TestIndexServed(t *testing.T) {
	srv, _ := newTestServer(t, false)
	resp, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
}

// ---------- 清空 / 重置的顺序保证 ----------

// reset 必须与 diff 共用 inputMu 串行：前端 clear 时先发 diff 再发 reset，
// 若 reset 抢在 diff 前执行，diff 会以空基线重算并把整段内容重新打一遍。
func TestResetSerializedWithDiff(t *testing.T) {
	srv, deps := newTestServer(t, false)
	ws, _ := dial(t, srv, "")
	defer ws.Close()

	// 先建立基线
	wsSend(t, ws, map[string]any{"type": "diff", "newText": "已经打好的内容"})
	recvUntil(t, ws, "synced")

	// 模拟前端 performClear：先 diff(空) 再 reset
	wsSend(t, ws, map[string]any{"type": "diff", "newText": ""})
	wsSend(t, ws, map[string]any{"type": "reset"})

	// 等待 worker 排空
	_, backs := waitInput(t, 2*time.Second, func(_ []string, bk []int) bool {
		return len(bk) > 0
	})
	if len(backs) == 0 {
		t.Fatal("清空应产生退格")
	}
	if got := deps.Engine.Baseline(); got != "" {
		t.Fatalf("reset 后基线应为空，实际 %q", got)
	}

	// 关键：清空之后再输入，不能把旧内容重打一遍
	wsSend(t, ws, map[string]any{"type": "diff", "newText": "新内容"})
	recvUntil(t, ws, "synced")
	if got := deps.Engine.Baseline(); got != "新内容" {
		t.Fatalf("基线应为 %q，实际 %q", "新内容", got)
	}
}

// ResetAndBroadcast 必须先复位基线、再广播：反过来手机端收到 clear 后
// 立刻发来的空 diff 会与复位交错，导致基线被旧文本覆盖。
func TestResetAndBroadcastResetsBaseline(t *testing.T) {
	srv, deps := newTestServer(t, false)
	ws, _ := dial(t, srv, "")
	defer ws.Close()

	wsSend(t, ws, map[string]any{"type": "diff", "newText": "旧内容"})
	recvUntil(t, ws, "synced")

	deps.ResetAndBroadcast()

	if got := deps.Engine.Baseline(); got != "" {
		t.Fatalf("复位后基线应为空，实际 %q", got)
	}
	// 广播应已发出
	recvUntil(t, ws, "clear_with_blur")
}

// 钩子回调只投递事件，实际复位与广播异步完成；基线必须清空并通知手机端。
func TestNotifyComputerInputTriggersRebase(t *testing.T) {
	srv, deps := newTestServer(t, false)
	ws, _ := dial(t, srv, "")
	defer ws.Close()

	wsSend(t, ws, map[string]any{"type": "diff", "newText": "电脑介入前的内容"})
	recvUntil(t, ws, "synced")

	deps.NotifyComputerInput()

	recvUntil(t, ws, "rebase")
	if got := deps.Engine.Baseline(); got != "" {
		t.Fatalf("电脑介入后基线应为空，实际 %q", got)
	}
}

// localOnly 必须接受所有回环形式，包括 IPv4-mapped IPv6。
// 双栈监听时浏览器连 127.0.0.1 的 RemoteAddr 可能是 "::ffff:127.0.0.1"，
// 旧实现用字符串精确比较会把它误判为非本机，导致本机控制页 403。
func TestIsLoopbackIP(t *testing.T) {
	allowed := []string{"127.0.0.1", "::1", "::ffff:127.0.0.1", "localhost", "127.0.0.2"}
	for _, h := range allowed {
		if !isLoopbackIP(h) {
			t.Errorf("%q 应判定为回环", h)
		}
	}
	denied := []string{"10.0.0.5", "192.168.1.10", "0.0.0.0", "", "evil.com", "::ffff:10.0.0.5"}
	for _, h := range denied {
		if isLoopbackIP(h) {
			t.Errorf("%q 不应判定为回环", h)
		}
	}
}
