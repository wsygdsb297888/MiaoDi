// 喵递 MiaoDi - Go 版入口
// 把手机浏览器变成电脑键盘：局域网 WebSocket 实时输入同步。
//
// 启动流程：配置加载 → 端口探测 → HTTP/WS 服务 → 认证信息打印 + 二维码 →
// 键鼠钩子（F9 清空 / 电脑介入检测）→ 系统托盘 → 阻塞至退出。
package main

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"runtime/debug"
	"time"

	"doumao/internal/auth"
	"doumao/internal/config"
	"doumao/internal/input"
	"doumao/internal/netutil"
	"doumao/internal/rebase"
	"doumao/internal/server"
	"doumao/internal/tray"
)

var version = "1.1.0"

func main() {
	// 后台常驻内存优化：32MB 软堆上限（远大于本程序正常几 MB 的堆），
	// 促使 runtime 空闲时更积极归还内存给操作系统，又不至于频繁触发 GC 影响性能。
	debug.SetMemoryLimit(32 << 20)

	logf := func(format string, args ...any) { fmt.Printf(format+"\n", args...) }

	cfg := config.Load()
	for _, w := range cfg.Warnings {
		logf("⚠️  配置警告: %s", w)
	}
	authMgr := auth.New(func(key string) (string, bool) {
		switch key {
		case "auth_enabled":
			return fmt.Sprintf("%t", cfg.AuthEnabled), true
		case "auth_code":
			return cfg.AuthCode, true
		case "code_length":
			return fmt.Sprintf("%d", cfg.CodeLength), true
		case "max_attempts":
			return fmt.Sprintf("%d", cfg.MaxAttempts), true
		case "lock_seconds":
			return fmt.Sprintf("%d", cfg.LockSeconds), true
		case "token_ttl":
			return fmt.Sprintf("%d", cfg.TokenTTL), true
		case "ws_token_ttl":
			return fmt.Sprintf("%d", cfg.WSTokenTTL), true
		case "session_ttl":
			return fmt.Sprintf("%d", cfg.SessionTTL), true
		}
		return "", false
	})

	deps := server.NewDeps(cfg, authMgr)
	cfgRef = cfg

	// 引擎层日志钩子：默认 no-op，不注入则"去除句首标点"等提示永远不会输出。
	rebase.Println = func(args ...any) { logf("%s", fmt.Sprint(args...)) }

	// ---- 端口绑定：被占则递增（同一 Listen 原子探测，无 TOCTOU 窗口） ----
	//
	// 端口 0 与负数必须归一化：net.Listen(":0") 会让内核分配随机端口，而循环
	// 变量 port 仍是 0，后续日志/二维码/托盘复制的地址都会是 :0（手机扫不通）。
	// 因此只接受 1-65535 的配置值，越界一律回落到默认端口。
	startPort := cfg.Port
	if startPort < 1 || startPort > 65535 {
		startPort = config.DefaultPort
		logf("⚠️  端口配置 %d 无效，已改用默认端口 %d", cfg.Port, startPort)
	}

	// ---- 单实例保护 ----
	// 托盘常驻程序重复双击启动会产生两个托盘图标、第二个实例自动换到 5001 端口，
	// 用户看到的控制页属于旧实例时，点新实例托盘里的“刷新二维码”自然毫无反应。
	// 已有实例时直接把已运行实例的控制页拉到前台，然后退出本次启动。
	if shouldStartTray(os.Getenv) {
		releaseInstance, alreadyRunning := acquireSingleInstance()
		if alreadyRunning {
			if u := findRunningControlURL(startPort, 16); u != "" {
				if err := openBrowser(u); err != nil {
					logf("⚠️ 打开已运行实例的控制页失败: %v", err)
				}
			} else {
				logf("ℹ️ 喵递已在运行，未重复启动（可左键点击系统托盘图标打开控制页）")
			}
			return
		}
		defer releaseInstance()
	}

	var ln net.Listener
	port := startPort
	for port <= 65535 {
		l, err := net.Listen("tcp", fmt.Sprintf("0.0.0.0:%d", port))
		if err == nil {
			ln = l
			break
		}
		port++
	}
	if ln == nil {
		logf("❌ 无可用端口（%d-65535 全被占用）", startPort)
		exit(1)
		return
	}
	if port != cfg.Port {
		logf("⚠️  端口 %d 不可用，已自动切换到空闲端口 %d", cfg.Port, port)
	}
	cfg.Port = port

	mux := http.NewServeMux()
	httpSrv := &http.Server{
		Addr:              fmt.Sprintf("0.0.0.0:%d", port),
		Handler:           server.NewHandler(mux, deps), // 含 HostGuard（防 DNS rebinding）
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		if err := httpSrv.Serve(ln); err != nil && err != http.ErrServerClosed {
			logf("❌ HTTP 服务异常退出: %v", err)
			exit(1)
		}
	}()

	// ---- 启动信息 ----
	ips := netutil.LocalIPs()
	line := "===================================================="
	fmt.Println(line)
	logf("🚀 喵递服务已启动 (v%s)", version)
	logf("🐱 话，让猫叼过去")
	if len(ips) == 0 {
		logf("⚠️  未检测到局域网地址（网卡未连接？）手机无法访问，请检查网络后重启")
	} else {
		logf("📱 手机访问: %s", accessAddrFromIPs(ips, port))
		// 多网卡时把其它候选地址一并列出，方便用户挑手机能通的那个
		for _, ip := range ips[1:] {
			logf("   （备选）http://%s:%d", ip, port)
		}
	}
	if cfg.AuthEnabled {
		logf("🔑 连接验证码: %s  (网页内输入后连接)", authMgr.Code())
	} else {
		logf("🔓 认证已关闭（CATDB_AUTH_ENABLED=false）")
	}

	// 键鼠钩子：F9 清空 + 电脑介入检测
	input.SetLogger(logf)
	// 输入链路自诊断（剪贴板/SendInput/钩子），失败项会打 ⚠️ 提示
	for _, r := range input.Diagnose() {
		if !r.OK {
			logf("⚠️  输入诊断失败 [%s]: %s", r.Name, r.Info)
		}
	}
	input.SetupHotkey(cfg.Hotkey, input.HookDeps{
		DetectEnabled:   deps.DetectKeyboardAny,
		OnComputerInput: deps.NotifyComputerInput,
		OnHotkey: func() {
			logf("🧹 热键清空")
			go deps.ResetAndBroadcast()
		},
	})

	// ---- 托盘（尽力而为） ----
	tray.SetCallbacks(tray.Callbacks{
		OpenControl: func() {
			if err := openBrowser(controlURL()); err != nil {
				logf("⚠️ 打开控制页失败: %v", err)
			}
		},
		CopyAddress: func() {
			// 动态读取当前网卡地址：启动后再连 Wi-Fi、切换网络或启动时未联网，
			// 复制到的都应是最新地址，而不是启动瞬间缓存的旧值。
			// LocalIPs 自带 30s 缓存，这里必须先失效缓存，否则刚换网络会复制到旧 IP。
			netutil.InvalidateCache()
			addr := accessAddrFromIPs(netutil.LocalIPs(), cfgRef.Port)
			if addr == "" {
				logf("⚠️ 无可用局域网地址，请先连接网络")
				return
			}
			copyToClipboard(addr)
		},
		RefreshCode: func() string {
			code := authMgr.RefreshCode(cfg.CodeLength)
			// 仅作废 Token 不够：已建立的 WS 仍能打字。主动断开现有连接，
			// 手机自动重连时会被要求重新验证口令。
			deps.CloseAllConnections()
			logf("🔑 新验证码: %s（旧会话/可信 IP 已作废，已断开旧连接）", code)
			deps.InvalidateQR() // 控制页二维码立即换新并吊销旧码
			return code
		},
		RefreshQR: func() {
			deps.InvalidateQR()
			logf("🔳 控制页二维码已刷新（5 分钟内有效）")
		},
		ToggleAutostart: func() {
			exe, err := os.Executable()
			if err != nil {
				logf("⚠️ 获取 exe 路径失败: %v", err)
				return
			}
			enable := !tray.AutostartEnabled()
			if err := tray.SetAutostart(exe, enable); err != nil {
				logf("⚠️ 设置开机自启失败: %v", err)
				return
			}
			if enable {
				logf("⚡ 开机自启: 已开启")
			} else {
				logf("⚡ 开机自启: 已关闭")
			}
		},
		AutostartEnabled: func() bool { return tray.AutostartEnabled() },
		Quit: func() {
			// 先走 systray 退出流程：销毁隐藏窗口、删除托盘图标，避免留下幽灵图标；
			// exit(0) 兜底确保进程退出。
			tray.Quit()
			exit(0)
		},
	})
	if shouldStartTray(os.Getenv) {
		go tray.Start()
	} else {
		logf("🚫 CATDB_NO_TRAY=1：不挂托盘图标（调试/无头模式）")
	}

	fmt.Println(line)

	// 启动即打开控制页（首个实例时）
	if os.Getenv("CATDB_NO_BROWSER") == "" {
		go func() {
			time.Sleep(500 * time.Millisecond)
			if err := openBrowser(controlURL()); err != nil {
				logf("⚠️ 打开控制页失败: %v", err)
			}
		}()
	}

	// 阻塞至退出（Ctrl+C 或托盘退出）
	waitExit(func() {
		logf("\n🐱 喵递休息了")
		_ = httpSrv.Close()
		// 不调用 deps.Close()：它会等待输入队列排空，而长退格可能耗时数十秒，
		// 会拖住退出。进程即将 os.Exit，worker goroutine 随之终止即可。
	})
}

// shouldStartTray 是否启动托盘图标。README 约定 CATDB_NO_TRAY=1 用于无头测试不挂托盘。
func shouldStartTray(getenv func(string) string) bool {
	return getenv("CATDB_NO_TRAY") == ""
}

// accessAddrFromIPs 由候选 IP 列表与端口拼出首个访问地址；无地址返回空串。
func accessAddrFromIPs(ips []string, port int) string {
	if len(ips) == 0 {
		return ""
	}
	return fmt.Sprintf("http://%s:%d", ips[0], port)
}

// cfg 运行配置引用（controlURL 需要读取实际端口）。
var cfgRef *config.Config

// controlURL 控制页地址。控制页含验证码/二维码（localOnly 保护），
// 本机浏览器必须走回环地址——本机访问局域网 IP 时源地址也是局域网 IP，
// 会被 localOnly 误拦。手机端只用 /（首页），不受影响。
// 注意：/__status 是 JSON 数据接口，/__page 才是浏览器控制页。
func controlURL() string {
	port := cfgRef.Port
	return fmt.Sprintf("http://127.0.0.1:%d/__page", port)
}

// copyToClipboard 复制文本到剪贴板（托盘菜单用，走 Win32 剪贴板，不闪黑框）。
func copyToClipboard(text string) {
	input.CopyText(text)
	fmt.Printf("📋 已复制连接地址: %s\n", text)
}

// exit 兜底强退（托盘/钩子线程可能阻止正常退出，直接 os.Exit）。
// 先等 300ms 让广播与日志刷出，再退出；无需额外 goroutine。
func exit(code int) {
	time.Sleep(300 * time.Millisecond)
	os.Exit(code)
}

// waitExit 阻塞等待退出信号。
func waitExit(cleanup func()) {
	sig := make(chan os.Signal, 1)
	signalNotify(sig)
	<-sig
	cleanup()
	exit(0)
}
