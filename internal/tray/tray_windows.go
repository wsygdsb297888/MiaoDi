//go:build windows

package tray

import (
	"fmt"
	"sync"

	"fyne.io/systray"
)

// Callbacks 见 callbacks.go（平台中立定义）。

var (
	cbMu  sync.Mutex
	cbs   Callbacks
	ready bool
)

// SetCallbacks 注入回调。
func SetCallbacks(c Callbacks) {
	cbMu.Lock()
	cbs = c
	cbMu.Unlock()
}

// Start 启动托盘（阻塞调用方 goroutine；请在独立 goroutine 调用）。
func Start() {
	cbMu.Lock()
	ready = true
	cbMu.Unlock()
	systray.Run(onReady, onExit)
}

// Quit 停止托盘。
func Quit() { systray.Quit() }

func onReady() {
	systray.SetIcon(iconICO)
	systray.SetTitle("喵递")
	systray.SetTooltip("喵递 - 话，让猫叼过去")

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
				cbMu.Lock()
				fn := cbs.OpenControl
				cbMu.Unlock()
				if fn != nil {
					fn()
				}
			case <-mCopy.ClickedCh:
				cbMu.Lock()
				fn := cbs.CopyAddress
				cbMu.Unlock()
				if fn != nil {
					fn()
				}
			case <-mCode.ClickedCh:
				cbMu.Lock()
				fn := cbs.RefreshCode
				cbMu.Unlock()
				if fn != nil {
					fn()
				}
			case <-mQR.ClickedCh:
				cbMu.Lock()
				fn := cbs.RefreshQR
				cbMu.Unlock()
				if fn != nil {
					fn()
				}
			case <-mAuto.ClickedCh:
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
			case <-mQuit.ClickedCh:
				cbMu.Lock()
				fn := cbs.Quit
				cbMu.Unlock()
				if fn != nil {
					fn()
				}
				return
			}
		}
	}()
}

func onExit() {
	fmt.Println("👋 喵递休息了")
}
