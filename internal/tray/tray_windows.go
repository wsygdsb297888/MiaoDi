//go:build windows

package tray

import (
	"fmt"
	"runtime"
	"sync"

	"fyne.io/systray"
)

// Callbacks 见 callbacks.go（平台中立定义）。

var (
	cbMu   sync.Mutex
	cbs    Callbacks
	ready  bool
	autoMu sync.Mutex // 串行化开机自启切换，避免连点导致注册表/勾选状态错乱
)

// SetCallbacks 注入回调。
func SetCallbacks(c Callbacks) {
	cbMu.Lock()
	cbs = c
	cbMu.Unlock()
}

// Start 启动托盘（阻塞调用方 goroutine；请在独立 goroutine 调用）。
func Start() {
	// Windows 的消息队列绑定在创建隐藏窗口的 OS 线程上。systray 包的 init()
	// 只锁定了 main goroutine，而这里是在独立的 goroutine 里跑消息循环；
	// 不显式 LockOSThread 时 Go 调度器可能在 GetMessage 循环期间把 goroutine
	// 迁到别的线程，导致托盘窗口收不到 Shell_NotifyIcon 回调消息——表现就是
	// 右键菜单偶发不弹、点了没反应、Explorer 重启后图标不回来。
	// 必须锁定整个消息循环生命周期（goroutine 退出前不解锁）。
	runtime.LockOSThread()

	cbMu.Lock()
	ready = true
	cbMu.Unlock()
	systray.Run(onReady, onExit)
}

// Quit 停止托盘。
func Quit() { systray.Quit() }

// invokeAsync 复制当前回调并在独立 goroutine 中执行。
//
// 不能直接在菜单点击循环里同步执行：fyne/systray 向 ClickedCh 发送是
// select{case ch<-...: default:} 非阻塞的，回调一旦稍慢（枚举网卡、写剪贴板、
// 启动浏览器、关闭连接等），期间用户的点击会被静默丢弃。
func invokeAsync(get func(*Callbacks) func()) {
	cbMu.Lock()
	fn := get(&cbs)
	cbMu.Unlock()
	if fn != nil {
		go fn()
	}
}

func onReady() {
	systray.SetIcon(iconICO)
	systray.SetTitle("喵递")
	systray.SetTooltip("喵递 - 话，让猫叼过去（左键打开控制页 / 右键菜单）")

	// 左键直接打开控制页（很多用户会左键点托盘图标期待弹出窗口）；
	// 右键仍弹出菜单。回调异步执行，避免阻塞消息线程。
	systray.SetOnTapped(func() {
		invokeAsync(func(c *Callbacks) func() { return c.OpenControl })
	})

	mOpen := systray.AddMenuItem("🐱 打开控制页", "在浏览器打开连接信息页")
	mCopy := systray.AddMenuItem("📋 复制连接地址", "复制手机访问地址")
	mCode := systray.AddMenuItem("🔑 刷新验证码", "重新生成验证码（旧凭证全部作废）")
	mQR := systray.AddMenuItem("🔳 刷新二维码", "控制页二维码立即换新（旧码失效）")
	mAuto := systray.AddMenuItem("⚡ 开机自启", "开机自动运行喵递")
	systray.AddSeparator()
	mQuit := systray.AddMenuItem("🚪 退出", "退出喵递")

	// 自启菜单初始勾选状态
	cbMu.Lock()
	enabled := cbs.AutostartEnabled != nil && cbs.AutostartEnabled()
	cbMu.Unlock()
	if enabled {
		mAuto.Check()
	}

	go func() {
		for {
			select {
			case <-mOpen.ClickedCh:
				invokeAsync(func(c *Callbacks) func() { return c.OpenControl })
			case <-mCopy.ClickedCh:
				invokeAsync(func(c *Callbacks) func() { return c.CopyAddress })
			case <-mCode.ClickedCh:
				cbMu.Lock()
				fn := cbs.RefreshCode
				cbMu.Unlock()
				if fn != nil {
					go func() { _ = fn() }()
				}
			case <-mQR.ClickedCh:
				invokeAsync(func(c *Callbacks) func() { return c.RefreshQR })
			case <-mAuto.ClickedCh:
				go func() {
					autoMu.Lock()
					defer autoMu.Unlock()
					cbMu.Lock()
					fn := cbs.ToggleAutostart
					cbMu.Unlock()
					if fn != nil {
						fn()
					}
					// 按切换后的实际状态更新勾选
					cbMu.Lock()
					nowOn := cbs.AutostartEnabled != nil && cbs.AutostartEnabled()
					cbMu.Unlock()
					if nowOn {
						mAuto.Check()
					} else {
						mAuto.Uncheck()
					}
				}()
			case <-mQuit.ClickedCh:
				cbMu.Lock()
				fn := cbs.Quit
				cbMu.Unlock()
				if fn != nil {
					go fn()
				}
				return
			}
		}
	}()
}

func onExit() {
	fmt.Println("👋 喵递休息了")
}
