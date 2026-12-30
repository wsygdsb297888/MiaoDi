// Package server HTTP 路由 + WebSocket 处理 + 广播。
// 移植自 Python 版 app/routes.py 与 app/websocket.py，协议语义一一对应。
package server

import (
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"doumao/internal/auth"
	"doumao/internal/config"
	"doumao/internal/input"
	"doumao/internal/netutil"
	"doumao/internal/rebase"
	"doumao/internal/webfs"

	"github.com/gorilla/websocket"
)

// Deps 共享运行时依赖（对齐 Python 版 deps 字典）。
type Deps struct {
	Config        *config.Config
	Auth          *auth.Manager
	Engine        *rebase.Engine
	Mu            sync.Mutex // 保护连接表
	Connected     map[*connState]struct{}
	NotifyClients func(count int) // 托盘回调，可为 nil
	StartedAt     time.Time

	// 二维码 token 缓存（5 分钟复用，避免轮询刷新导致扫码失效）
	qrMu      sync.Mutex
	qrURL     string
	qrAddr    string
	qrCode    string
	qrDataURL string
	qrExpire  time.Time

	// 控制页事件订阅（SSE）：托盘刷新二维码/验证码后立即推给已打开的
	// 控制页，不必等下一次 3 秒轮询。
	statusSubMu sync.Mutex
	statusSubs  map[chan struct{}]struct{}

	// inputCh 输入操作串行队列（见 runInputWorker）。
	inputCh    chan inputOp
	workerDone chan struct{} // worker 退出信号（Close 等待排空）
	hbStop     chan struct{} // 全局心跳 goroutine 停止信号
	hbDone     chan struct{} // 全局心跳 goroutine 退出信号
	closeOnce  sync.Once

	// inputMu 保证"改引擎状态 + 入队"整体有序。
	//
	// 仅靠 inputCh 不够：若 A 先 ApplyDiff 拿到结果但入队前被抢占，B 后
	// ApplyDiff 却先入队，实际输入顺序就会与基线顺序相反，文字错乱。
	inputMu sync.Mutex

	// detectCount 开启了"检测电脑键盘"的连接数。
	//
	// 必须是原子计数而非遍历 Connected 加锁：DetectKeyboardAny 由 LL 键鼠钩子
	// 回调调用（input_windows.go），在钩子回调里抢 mutex 一旦超过系统
	// LowLevelHooksTimeout（~300ms），Windows 会静默摘除钩子，此后 F9 与
	// 电脑介入检测全部失效且无任何日志。
	detectCount atomic.Int32

	// computerPending 合并连续按键产生的电脑介入事件，避免每个键都起 goroutine。
	computerPending atomic.Bool
}

// connState 连接级状态（对齐 Python client_configs[ws]）。
// 写锁必须放在这里：gorilla/websocket 不允许并发写，
// 广播（Broadcast*）与 handler 读循环、pong 心跳共用一把锁。
type connState struct {
	ws             *websocket.Conn
	writeMu        sync.Mutex
	detectKeyboard atomic.Bool // 由读循环写、钩子线程读，必须原子
	deps           *Deps       // 用于维护 detectCount，可为 nil（测试）
	// writeFn 非 nil 时替代底层 ws 写出（仅测试并发顺序用；生产为 nil）。
	writeFn func(any) error
}

// setDetectKeyboard 更新开关并同步 detectCount。
func (c *connState) setDetectKeyboard(on bool) {
	old := c.detectKeyboard.Swap(on)
	if old == on {
		return
	}
	if c.deps != nil {
		if on {
			c.deps.detectCount.Add(1)
		} else {
			c.deps.detectCount.Add(-1)
		}
	}
}

// release 连接退出时调用：若仍处于开启状态需从计数中扣除。
func (c *connState) release() {
	if c.detectKeyboard.Load() {
		c.setDetectKeyboard(false)
	}
}

// wsWriteTimeout 单次 WS 写的上限。
//
// 必须设置：手机断网但 TCP 未 RST（如锁屏后进电梯）时，WriteJSON 会阻塞并
// 一直持有 writeMu；而 Broadcast* 是串行遍历连接表的，一个僵尸连接就能拖住
// 所有手机的广播。超时后该连接被判定为坏连接并关闭。
const wsWriteTimeout = 10 * time.Second

// writeJSON 串行化的连接写入口（全项目唯一的 WS 写通道）。
func (c *connState) writeJSON(v any) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.writeFn != nil {
		return c.writeFn(v)
	}
	_ = c.ws.SetWriteDeadline(time.Now().Add(wsWriteTimeout))
	err := c.ws.WriteJSON(v)
	if err != nil {
		// 写失败/超时：主动关闭，让读循环立即退出并从连接表移除
		_ = c.ws.Close()
	}
	return err
}

var upgrader = websocket.Upgrader{
	ReadBufferSize:  1024, // 文本增量帧通常几百字节，小缓冲降低每连接常驻内存
	WriteBufferSize: 4096,
	CheckOrigin:     checkOrigin,
}

// HostGuard 校验 Host 头，阻断 DNS rebinding。
//
// 背景：checkOrigin 只比较 Origin 与 Host 是否相同，localOnly 只看来源 IP 是否回环。
// 攻击者让 evil.com 解析到 127.0.0.1 后，浏览器发出的请求 Origin 与 Host 都是
// evil.com、来源 IP 也是 127.0.0.1 —— 两道防线同时失效，攻击页面即可读取
// /__status 拿到验证码与二维码 token，再换取 ws_token 连上 /ws。
//
// 因此必须校验 Host 本身：只接受 IP 字面量（回环 / 私网 / 链路本地）与 localhost。
// 域名一律拒绝——rebinding 攻击的必要条件正是"用一个域名指向本机"。
func HostGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !hostAllowed(r.Host) {
			log.Printf("🚫 拒绝非法 Host: %q", r.Host)
			http.Error(w, "invalid host", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// hostAllowed 判断 Host（可含端口）是否可信。
func hostAllowed(hostport string) bool {
	if hostport == "" {
		return false
	}
	host := hostport
	// 拆端口：[::1]:5000 / 127.0.0.1:5000 / example.com:5000
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	} else if strings.HasPrefix(hostport, "[") && strings.HasSuffix(hostport, "]") {
		host = strings.Trim(hostport, "[]") // 裸 IPv6 无端口
	}
	// IPv6 字面量可能仍带方括号
	host = strings.Trim(host, "[]")

	if strings.EqualFold(host, "localhost") {
		return true
	}
	// 只接受 IP 字面量：rebinding 攻击的必要条件就是用域名指向本机，
	// 因此拒绝一切域名即可切断该链路（局域网直连 IP 的手机不受影响）。
	return net.ParseIP(host) != nil
}

// checkOrigin CSWSH 防护：浏览器发起的 WS 必带 Origin（应为本机地址），
// 恶意网页跨站发起的连接 Origin 不匹配；非浏览器客户端无 Origin 放行（仍需 token）。
func checkOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return true
	}
	return u.Host == r.Host
}

// noCacheHeaders 对齐 Python 版：手机浏览器可能长期缓存旧页面。
func noCacheHeaders(h http.Header) {
	h.Set("Cache-Control", "no-cache, no-store, must-revalidate")
	h.Set("Pragma", "no-cache")
	h.Set("X-Content-Type-Options", "nosniff")
}

// peerIP 提取客户端 IP（RemoteAddr 含端口，认证 key 只用 IP，对齐 Python request.remote）。
func peerIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// inputOp 一次待执行的输入操作。
type inputOp struct {
	delCnt int    // 先退格
	addTxt string // 再粘贴
	ack    func() // 完成后回调（回传 synced）
}

// NewDeps 构造 Deps 并启动输入 worker。
func NewDeps(cfg *config.Config, authMgr *auth.Manager) *Deps {
	d := &Deps{
		Config:     cfg,
		Auth:       authMgr,
		Engine:     rebase.New(),
		Connected:  map[*connState]struct{}{},
		StartedAt:  time.Now(),
		inputCh:    make(chan inputOp, 64),
		workerDone: make(chan struct{}),
		hbStop:     make(chan struct{}),
		hbDone:     make(chan struct{}),
		statusSubs: map[chan struct{}]struct{}{},
	}
	go d.runInputWorker()
	go d.runHeartbeat()
	return d
}

// Close 停止心跳与输入 worker，并等待队列中剩余操作执行完毕。
// 关闭后不应再提交输入（enqueueInput 会丢弃后续提交）。
// 测试必须调用，否则每个 Deps 都会泄漏一个常驻 goroutine。
func (d *Deps) Close() {
	d.closeOnce.Do(func() {
		close(d.hbStop)
		<-d.hbDone
		close(d.inputCh)
		<-d.workerDone
	})
}

// runHeartbeat 全局唯一的服务端心跳 goroutine（替代原先每连接一个 pong goroutine）。
// 空闲清理开启时定期发送 pong 探测半开连接；0 连接时几乎零开销。
func (d *Deps) runHeartbeat() {
	defer close(d.hbDone)
	t := time.NewTicker(pongInterval)
	defer t.Stop()
	for {
		select {
		case <-d.hbStop:
			return
		case <-t.C:
			if d.Config.WSIdleSeconds <= 0 {
				continue
			}
			targets := d.snapshot()
			if len(targets) == 0 {
				continue
			}
			for _, c := range targets {
				_ = c.writeJSON(map[string]any{"type": "pong"})
			}
		}
	}
}

// runInputWorker 串行执行所有模拟输入。
//
// 两个必须串行的原因：
//  1. 多台手机同时连接时，"算差异 → 退格 → 粘贴"若在各连接读循环里直接执行，
//     会交错成 退格A → 退格B → 粘贴B → 粘贴A，文字顺序错乱。
//  2. SendBackspaces 每字符 Sleep 40ms，清空长文本会阻塞读循环数十秒，
//     期间该连接收不到心跳/消息，表现为"假死"。
//
// 队列化后读循环只负责计算与入队，实际输入在单一 goroutine 内顺序执行。
func (d *Deps) runInputWorker() {
	defer close(d.workerDone)
	for op := range d.inputCh {
		if op.delCnt > 0 {
			input.SendBackspaces(op.delCnt)
		}
		if op.addTxt != "" {
			input.TypeText(op.addTxt)
		}
		if op.ack != nil {
			op.ack()
		}
	}
}

// enqueueInput 提交一次输入操作（非阻塞读循环）。
//
// 用 recover 兜住"Close 之后仍有连接在读循环里提交"的竞态：
// 向已关闭 channel 发送会 panic，而这类 panic 发生在 HTTP handler
// goroutine 里，会把整个进程带崩。关闭后提交直接丢弃即可。
func (d *Deps) enqueueInput(op inputOp) {
	defer func() { _ = recover() }()
	d.inputCh <- op
}

// ---------- HTTP 路由 ----------

// NewHandler 构造根 Handler：注册全部路由并套上 HostGuard（防 DNS rebinding）。
// 生产入口应当使用它；SetupRoutes 保留给需要自定义中间件的调用方。
func NewHandler(mux *http.ServeMux, deps *Deps) http.Handler {
	SetupRoutes(mux, deps)
	return HostGuard(mux)
}

// SetupRoutes 注册 HTTP 路由。
func SetupRoutes(mux *http.ServeMux, deps *Deps) {
	mux.HandleFunc("GET /", handleIndex(deps))
	mux.HandleFunc("POST /api/auth/code", handleAuthCode(deps))
	mux.HandleFunc("POST /api/auth/token", handleAuthToken(deps))
	mux.HandleFunc("GET /manifest.json", staticFile("manifest.json", "application/manifest+json"))
	mux.HandleFunc("GET /sw.js", staticFile("sw.js", "application/javascript"))
	mux.HandleFunc("GET /icons/", staticIcons())
	mux.HandleFunc("GET /sprites/", staticSprites())
	// 控制页三件套仅限本机访问：/__status 返回验证码 + 内嵌 token 的二维码，
	// 一旦泄露给局域网内其他设备即等于绕过验证码认证（扫码直连）。
	mux.Handle("GET /__status", localOnly(handleStatus(deps)))
	mux.Handle("GET /__status/", localOnly(handleStatus(deps)))
	mux.Handle("GET /__events", localOnly(handleStatusEvents(deps)))
	mux.Handle("GET /__page", localOnly(http.HandlerFunc(handleControlPage)))
	mux.Handle("POST /api/qr/refresh", localOnly(handleQRRefresh(deps)))
	mux.HandleFunc("GET /ws", handleWS(deps))
}

// localOnly 仅允许本机回环访问（PC 上的浏览器走 127.0.0.1/::1，体验不变；
// 局域网其他设备访问时返回 403，防止验证码/二维码泄露绕过认证）。
//
// 用 net.IP.IsLoopback 而非字符串比较：双栈监听（[::]）时，浏览器连
// 127.0.0.1 的 RemoteAddr 可能是 IPv4-mapped 形式 "::ffff:127.0.0.1"，
// 字符串比较会把它误判为非本机，导致本机控制页也被 403 拦掉。
func localOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip := peerIP(r)
		if !isLoopbackIP(ip) {
			log.Printf("🚫 拒绝非本机访问 %s（来源 %s）", r.URL.Path, ip)
			http.Error(w, "forbidden (local only)", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// isLoopbackIP 判断地址字符串是否为回环地址（含 IPv4-mapped IPv6 形式）。
func isLoopbackIP(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// handleIndex 首页（内嵌 HTML，无缓存）。
func handleIndex(deps *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// 非根路径交给 404（避免吞掉 /ws 等）
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		data, err := webfs.ReadFile("web/index.html")
		if err != nil {
			http.Error(w, "index missing", http.StatusInternalServerError)
			return
		}
		noCacheHeaders(w.Header())
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(data)
	}
}

// staticFile 内嵌单文件。
func staticFile(name, ctype string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		data, err := webfs.ReadFile("web/" + name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		noCacheHeaders(w.Header())
		w.Header().Set("Content-Type", ctype+"; charset=utf-8")
		_, _ = w.Write(data)
	}
}

// staticIcons 内嵌图标目录（直接读字节返回，避开 embed 子FS 路径问题）。
func staticIcons() http.HandlerFunc {
	return staticEmbeddedDir("/icons/", "web/icons/")
}

// staticSprites 内嵌像素猫精灵素材目录。
func staticSprites() http.HandlerFunc {
	return staticEmbeddedDir("/sprites/", "web/sprites/")
}

func staticEmbeddedDir(routePrefix, embedPrefix string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, routePrefix)
		if name == "" || strings.Contains(name, "..") || strings.ContainsAny(name, `/\`) {
			http.NotFound(w, r)
			return
		}
		data, err := webfs.ReadFile(embedPrefix + name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		ctype := "image/png"
		if strings.HasSuffix(strings.ToLower(name), ".svg") {
			ctype = "image/svg+xml"
		}
		w.Header().Set("Content-Type", ctype)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "public, max-age=86400")
		_, _ = w.Write(data)
	}
}

// handleStatus 本机控制页数据（地址/验证码/二维码 dataURL）。
// 二维码 token 会缓存复用（时长见 Deps.qrReuseTTL）：轮询每 3s 一次，
// 若每次都发新 token，手机扫码会因 token 被轮询刷新而一直失效。
func handleStatus(deps *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ips := netutil.LocalIPs()
		// 没有任何局域网地址时（网卡全断/只有回环），给出明确提示而不是
		// 生成一个 127.0.0.1 的二维码——手机永远扫不通，且用户看不出原因。
		noNetwork := len(ips) == 0
		addr, selectedIP, qrDataURL := "", "", ""
		if !noNetwork {
			// 多网卡支持：控制页可指定二维码编码候选列表内的哪个 IP（白名单校验）
			selectedIP = ips[0]
			if want := r.URL.Query().Get("ip"); want != "" {
				for _, cand := range ips {
					if cand == want {
						selectedIP = want
						break
					}
				}
			}
			addr = httpAddr(selectedIP, deps.Config.Port)

			deps.qrMu.Lock()
			// dataURL 一并缓存：控制页每 3s 轮询一次，旧实现每次都重算二维码与 PNG 编码。
			needNew := deps.qrURL == "" || deps.qrDataURL == "" || deps.qrAddr != addr ||
				time.Now().After(deps.qrExpire) || deps.qrCode != deps.Auth.Code()
			if !needNew {
				qrDataURL = deps.qrDataURL
			} else {
				qrURL := addr
				if deps.Config.AuthEnabled {
					qrURL += "?token=" + deps.Auth.IssueQRToken()
				}
				deps.qrURL = qrURL
				deps.qrAddr = addr
				deps.qrCode = deps.Auth.Code()
				deps.qrExpire = time.Now().Add(deps.qrReuseTTL())
				deps.qrDataURL = ""
			}
			cachedURL := deps.qrURL
			deps.qrMu.Unlock()

			if needNew {
				dataURL, err := qrSVGDataURL(cachedURL)
				if err != nil {
					http.Error(w, `{"error":"qr_failed"}`, http.StatusInternalServerError)
					return
				}
				qrDataURL = dataURL
				deps.qrMu.Lock()
				if deps.qrURL == cachedURL {
					deps.qrDataURL = qrDataURL
				}
				deps.qrMu.Unlock()
			}
		}

		// addresses 为全部候选地址（多网卡机器上手机可达的可能是其中一个），
		// address 保留首个作为默认值，兼容旧前端。
		addrs := make([]string, 0, len(ips))
		for _, ip := range ips {
			addrs = append(addrs, httpAddr(ip, deps.Config.Port))
		}

		resp := map[string]any{
			"address":      addr,
			"selected_ip":  selectedIP,
			"addresses":    addrs,
			"no_network":   noNetwork,
			"auth_enabled": deps.Config.AuthEnabled,
			"code":         deps.Auth.Code(),
			"port":         deps.Config.Port,
			// 必须走 snapshot() 取锁内副本：直接 len(deps.Connected) 与
			// handleWS 的增删并发时会触发 Go 运行时 fatal error（无法 recover）。
			"clients": len(deps.snapshot()),
		}
		if !noNetwork {
			resp["qr_svg"] = qrDataURL
		}
		writeJSON(w, http.StatusOK, resp)
	}
}

// handleQRRefresh 手动刷新控制页二维码（作废缓存 token，下次 /__status 换新）。
func handleQRRefresh(deps *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		deps.InvalidateQR()
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}
}

// handleStatusEvents 控制页事件流（SSE）。
//
// 托盘菜单/控制页按钮刷新二维码或验证码后，服务端通过这里立刻通知
// 已打开的控制页重新拉取 /__status；旧实现只能干等 3 秒轮询，用户感知就是
// “点了刷新要等一会儿才变”。仅本机可访问（与 /__status 同样受 localOnly 保护）。
func handleStatusEvents(deps *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming unsupported", http.StatusInternalServerError)
			return
		}
		h := w.Header()
		noCacheHeaders(h)
		h.Set("Content-Type", "text/event-stream; charset=utf-8")
		h.Set("Connection", "keep-alive")
		h.Set("X-Accel-Buffering", "no")

		ch := make(chan struct{}, 1)
		deps.subscribeStatus(ch)
		defer deps.unsubscribeStatus(ch)

		// 首包立即冲刷，浏览器立即确认连接建立
		if _, err := fmt.Fprint(w, ": connected\n\n"); err != nil {
			return
		}
		flusher.Flush()

		ticker := time.NewTicker(20 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-r.Context().Done():
				return
			case <-ch:
				if _, err := fmt.Fprint(w, "event: update\ndata: refresh\n\n"); err != nil {
					return
				}
				flusher.Flush()
			case <-ticker.C:
				// 心跳注释行，避免代理/防火墙空闲断开
				if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
					return
				}
				flusher.Flush()
			}
		}
	}
}

// subscribeStatus / unsubscribeStatus / notifyStatusChanged 维护控制页 SSE 订阅表。
func (d *Deps) subscribeStatus(ch chan struct{}) {
	d.statusSubMu.Lock()
	if d.statusSubs == nil {
		d.statusSubs = make(map[chan struct{}]struct{})
	}
	d.statusSubs[ch] = struct{}{}
	d.statusSubMu.Unlock()
}

func (d *Deps) unsubscribeStatus(ch chan struct{}) {
	d.statusSubMu.Lock()
	delete(d.statusSubs, ch)
	d.statusSubMu.Unlock()
}

// notifyStatusChanged 非阻塞唤醒全部已连接控制页；订阅者 channel 带 1 缓冲，
// 连续多次刷新会合并成一次 UI 重拉。
func (d *Deps) notifyStatusChanged() {
	d.statusSubMu.Lock()
	for ch := range d.statusSubs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	d.statusSubMu.Unlock()
}

// handleControlPage 控制页 HTML。
func handleControlPage(w http.ResponseWriter, r *http.Request) {
	data, err := webfs.ReadFile("web/status.html")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	noCacheHeaders(w.Header())
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(data)
}

// ---------- 认证接口 ----------

func handleAuthCode(deps *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Code string `json:"code"`
		}
		if !readJSONBody(w, r, &body) {
			return
		}
		res := deps.Auth.VerifyCode(peerIP(r), body.Code)
		if res.OK {
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "ws_token": res.WSToken})
			return
		}
		payload := map[string]any{"ok": false, "error": res.Error}
		if res.Error == "locked" {
			payload["remain"] = res.Remain
		} else {
			payload["attempts_left"] = res.AttemptsLeft
		}
		writeJSON(w, http.StatusOK, payload)
	}
}

func handleAuthToken(deps *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Token string `json:"token"`
		}
		if !readJSONBody(w, r, &body) {
			return
		}
		wsToken := deps.Auth.ConsumeQRToken(body.Token)
		if wsToken != "" {
			// 扫码成功同样记入 IP 级认证记忆（刷新页面免重新扫码）
			deps.Auth.TrustIP(peerIP(r))
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "ws_token": wsToken})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok": false, "error": "token_invalid", "message": "二维码已失效，请重新扫码"})
	}
}

// readJSONBody 解析 JSON 请求体，仅接受对象；非法时已写响应并返回 false。
func readJSONBody(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10))
	if err := dec.Decode(v); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "bad_request"})
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// ---------- WebSocket ----------

// wsMessage 客户端消息（字段全部宽松解析）。
type wsMessage struct {
	Type           string `json:"type"`
	NewText        string `json:"newText"`
	Text           string `json:"text"`
	DetectKeyboard *bool  `json:"detectKeyboard"`
}

func handleWS(deps *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ws, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return // upgrader 已写响应
		}
		defer ws.Close()

		state := &connState{ws: ws, deps: deps}
		defer state.release() // 连接退出时若仍开着检测开关，需从计数扣除

		// ---- 连接认证：一次性 ws_token / 会话凭证 / 可信 IP ----
		token := r.URL.Query().Get("token")
		authOn := deps.Config.AuthEnabled
		clientIP := peerIP(r)
		if authOn && !(deps.Auth.ValidateWSToken(token) ||
			deps.Auth.ValidateSessionToken(token) ||
			deps.Auth.IsIPTrusted(clientIP)) {
			_ = state.writeJSON(map[string]any{"type": "auth_required"})
			_ = ws.Close()
			return
		}

		deps.Mu.Lock()
		deps.Connected[state] = struct{}{}
		n := len(deps.Connected)
		notify := deps.NotifyClients
		deps.Mu.Unlock()
		if notify != nil {
			notify(n)
		}
		log.Printf("📱 手机已连接")
		defer func() {
			deps.Mu.Lock()
			delete(deps.Connected, state)
			n := len(deps.Connected)
			deps.Mu.Unlock()
			if notify != nil {
				notify(n)
			}
			log.Printf("📱 断开")
		}()

		// 认证开启时颁发会话凭证：断线重连/页面刷新可免重新输验证码
		if authOn {
			if st := deps.Auth.IssueSessionToken(); st != "" {
				_ = state.writeJSON(map[string]any{"type": "session", "token": st})
			}
			// 同时把来源 IP 记为可信：手机浏览器若不持久化 localStorage，
			// 刷新页面后凭证丢失，仍可凭 IP 免验证码直连
			deps.Auth.TrustIP(clientIP)
		}
		// 下发当前基线：手机端据此对齐 lastSentText，服务端重启/重连后不会整段重打
		_ = state.writeJSON(map[string]any{"type": "baseline", "text": deps.Engine.Baseline()})

		// 僵尸连接空闲超时清理（无消息超过 ws_idle_seconds 即断开）
		// 0/负数/非法值 = 禁用空闲清理
		idle := deps.Config.WSIdleSeconds
		if idle <= 0 {
			idle = 0
		}

		write := state.writeJSON

		ws.SetReadLimit(256 << 10) // 单次输入段落上限 256KB，足够日常使用且防大包占内存
		deadline := time.Duration(idle * float64(time.Second))
		for {
			if deadline > 0 {
				_ = ws.SetReadDeadline(time.Now().Add(deadline))
			}
			mt, raw, err := ws.ReadMessage()
			if err != nil {
				return // 超时/断开
			}
			if mt != websocket.TextMessage {
				continue
			}
			var msg wsMessage
			if err := json.Unmarshal(raw, &msg); err != nil {
				continue
			}

			switch msg.Type {
			case "ping":
				_ = write(map[string]any{"type": "pong"})
			case "config":
				state.setDetectKeyboard(msg.DetectKeyboard != nil && *msg.DetectKeyboard)
			case "diff":
				handleDiff(deps, write, msg.NewText)
			case "inject":
				// 重新发送历史记录 —— 直接输入文本，不参与 Smart Rebase 基线。
				// 同样走队列：否则会与 diff 的退格/粘贴交错。
				if msg.Text != "" {
					log.Printf("🔁 重新发送: %s", msg.Text)
					deps.inputMu.Lock()
					deps.enqueueInput(inputOp{addTxt: msg.Text})
					deps.inputMu.Unlock()
				}
			case "undo":
				handleUndo(deps, write, msg.Text)
			case "rebase":
				// 兼容保留：老版本前端会发该消息
				deps.inputMu.Lock()
				deps.Engine.Reset()
				deps.inputMu.Unlock()
			case "reset":
				// 必须与 handleDiff 共用 inputMu：前端 clear 时先发 diff 再发 reset，
				// 若 reset 抢在前面执行，随后的 diff 会以"空基线"重算并把内容重新打一遍。
				deps.inputMu.Lock()
				deps.Engine.Reset()
				deps.inputMu.Unlock()
				log.Printf("🔄 重置")
			}
		}
	}
}

// handleDiff 处理增量文本：状态机计算 → 入队模拟输入 → 回传 synced。
//
// 引擎更新与入队必须在 inputMu 内完成，保证输入顺序与基线顺序一致。
// maxSyncRunes 单次 diff 允许的最大字符数（rune），防止异常超大文本撑爆内存。
const maxSyncRunes = 50000

func handleDiff(deps *Deps, write func(any) error, newTxt string) {
	deps.inputMu.Lock()
	if len(newTxt) > maxSyncRunes { // 字节数不超过上限时码点数必然也不超过，跳过扫描
		newTxt = rebase.TruncateRunes(newTxt, maxSyncRunes)
	}
	delCnt, addTxt := deps.Engine.ApplyDiff(newTxt)
	if delCnt == 0 && addTxt == "" {
		deps.inputMu.Unlock()
		return // 无变化直接返回，不占输入队列
	}
	if addTxt != "" {
		log.Printf("⌨️ %s", addTxt)
	}
	op := inputOp{delCnt: delCnt, addTxt: addTxt}
	if addTxt != "" {
		// 把实际"打"上去的文本回传给发起者，用于记录发送历史
		op.ack = func() { _ = write(map[string]any{"type": "synced", "text": addTxt}) }
	}
	deps.enqueueInput(op)
	deps.inputMu.Unlock()
}

// handleUndo 撤回：末尾块精准退格并由队列 ack 回 undo_done（保证排在先前所有 diff 的 synced 之后）；
// 中间块只扣基线回 undo_partial；完全不在基线中的文本不动基线并回 found=false，避免前端盲改输入框错位。
func handleUndo(deps *Deps, write func(any) error, t string) {
	if t == "" {
		return
	}
	deps.inputMu.Lock()
	found := strings.Contains(deps.Engine.Baseline(), t)
	wasTail := deps.Engine.Undo(t)
	afterBase := deps.Engine.Baseline()
	if wasTail {
		n := rebase.RuneLen(t)
		log.Printf("↩️ 撤回 %d 字", n)
		deps.enqueueInput(inputOp{delCnt: n, ack: func() {
			_ = write(map[string]any{"type": "undo_done", "text": afterBase, "found": true})
		}})
		deps.inputMu.Unlock()
		return
	}
	deps.inputMu.Unlock()

	// 非末尾块：盲退格会误删电脑端其他内容，只扣减基线，电脑端由用户手动删除；
	// 不在基线中（found=false）：基线未变，前端不删文字也不动 ignoreLength。
	_ = write(map[string]any{"type": "undo_partial", "text": afterBase, "found": found})
}

// ---------- 广播 ----------

// BroadcastClearWithBlur 广播"清空 + 收起键盘"给所有手机端。
func (d *Deps) BroadcastClearWithBlur() {
	for _, c := range d.snapshot() {
		_ = c.writeJSON(map[string]any{"type": "clear_with_blur"})
	}
}

// ResetAndBroadcast 托盘/F9 清空：先复位基线再通知手机端。
//
// 顺序必须固定且与输入队列串行：若先广播后复位，手机端收到 clear 后立刻
// 发来的空 diff 可能与复位交错，导致基线被旧文本覆盖（电脑端重新打出内容）。
// 复位放在 inputMu 内，保证在它之前提交的 diff 已算完、之后提交的以新基线计算。
func (d *Deps) ResetAndBroadcast() {
	d.inputMu.Lock()
	defer d.inputMu.Unlock()
	d.Engine.Reset()
	// 持 inputMu 跨过 clear_with_blur 广播：保证“基线复位 + 通知已写入各连接”
	// 相对后续 handleDiff 原子有序。若先解锁再广播，手机尚未收到 clear 时发来的
	// 新 diff 会先落入已清空的基线并打上电脑，随后被迟到的 clear 打乱对齐。
	d.BroadcastClearWithBlur()
}

// BroadcastRebase 广播"电脑介入"给所有手机端。
func (d *Deps) BroadcastRebase() {
	for _, c := range d.snapshot() {
		_ = c.writeJSON(map[string]any{"type": "rebase"})
	}
}

// NotifyComputerInput 由 LL 钩子回调调用：必须无锁且快速返回。
//
// 回调里只做一次原子 CAS，实际的状态机变更放到后台 goroutine，并和
// handleDiff 共用 inputMu，保证"算差异 + 入队"与"电脑介入复位基线"不会
// 交错。钩子回调本身不碰 Engine 锁，避免超过 LowLevelHooksTimeout。
func (d *Deps) NotifyComputerInput() {
	if !d.computerPending.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer d.computerPending.Store(false)
		d.inputMu.Lock()
		defer d.inputMu.Unlock()
		triggered := d.Engine.ComputerIntervened()
		if triggered {
			log.Printf("🔄 电脑端输入，触发增量同步")
			// 与 ResetAndBroadcast 同理：rebase 送达连接之前不放开 inputMu，
			// 防止并发 diff 落在清空后的基线上而手机尚未收到 rebase 对齐。
			d.BroadcastRebase()
		}
	}()
}

// snapshot 取连接列表副本（调用方在锁外安全写）。
func (d *Deps) snapshot() []*connState {
	d.Mu.Lock()
	defer d.Mu.Unlock()
	targets := make([]*connState, 0, len(d.Connected))
	for c := range d.Connected {
		targets = append(targets, c)
	}
	return targets
}

// qrReuseTTL 控制页二维码的缓存时长。
//
// 必须不长于 token 自身的有效期（CATDB_TOKEN_TTL），否则用户把 TTL 调小后，
// 控制页仍展示一个已过期的二维码，扫码必然失败且没有任何提示。
// 留 1 秒余量，避免缓存与 token 同时到期时的临界抖动。
func (d *Deps) qrReuseTTL() time.Duration {
	ttl := time.Duration(d.Config.TokenTTL) * time.Second
	if ttl <= 0 {
		return 0 // 非正 TTL 视为"立即过期"，交由下次轮询刷新
	}
	if ttl > defaultQRReuseTTL {
		ttl = defaultQRReuseTTL
	}
	if ttl > time.Second {
		ttl -= time.Second
	}
	return ttl
}

// CloseAllConnections 主动关闭当前全部手机 WebSocket 连接（刷新验证码踢下线用）。
// 客户端断开后会自动重连，因旧会话凭证已被吊销而收到 auth_required 并弹出输口令界面。
func (d *Deps) CloseAllConnections() {
	for _, c := range d.snapshot() {
		_ = c.ws.Close()
	}
}

// InvalidateQR 使控制页缓存的二维码失效（下次 /__status 生成新 token），
// 同时吊销尚未使用的旧二维码 Token，确保菜单承诺的“旧码失效”真正成立。
func (d *Deps) InvalidateQR() {
	netutil.InvalidateCache() // 顺手刷新网卡地址缓存，网络刚切换时点刷新能立刻看到新 IP
	d.qrMu.Lock()
	d.qrURL = ""
	d.qrAddr = ""
	d.qrDataURL = ""
	d.qrExpire = time.Time{}
	d.qrMu.Unlock()
	if d.Auth != nil {
		d.Auth.RevokeQRTokens()
	}
	// 已打开的控制页立即重拉 /__status（SSE），不必等 3 秒轮询
	d.notifyStatusChanged()
}

// DetectKeyboardAny 任一连接开启"检测电脑键盘"。
//
// 无锁实现：本函数由 LL 键鼠钩子回调直接调用，任何阻塞（抢锁、遍历大 map）
// 都可能超过 LowLevelHooksTimeout 导致钩子被系统摘除。
func (d *Deps) DetectKeyboardAny() bool {
	return d.detectCount.Load() > 0
}
