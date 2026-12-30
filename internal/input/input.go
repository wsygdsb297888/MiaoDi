// Package input Windows 输入模拟：剪贴板粘贴 / 退格 / 全局键鼠钩子 + F9 热键。
// 移植自 Python 版 app/input_simulator.py：
//   - type_text       → TypeText（剪贴板 + Ctrl+V，粘贴后还原剪贴板）
//   - send_backspaces → SendBackspaces（VK_BACK 逐次按键）
//   - pynput 监听     → SetWindowsHookEx 低级钩子（专属 OS 线程跑消息循环）
//
// TypeText / SendBackspaces / SetupHotkey / CopyText 是可替换的钩子：默认实现
// 按平台在 init() 中通过 Set* 注入（Windows 真实现，其他平台桩），测试时用
// Set* 覆盖。它们由多个 goroutine 并发读取，因此内部用 RWMutex 保护。
package input

import (
	"sync"
	"sync/atomic"
)

// clipboardLock 剪贴板操作锁，防止多客户端并发写剪贴板互相覆盖。
var clipboardLock sync.Mutex

// typingInProgress 是否正处于"模拟输入"过程中（此时电脑端的监听不应触发 rebase）。
//
// 用 atomic.Bool 而非互斥锁：IsTyping 在 LL 键鼠钩子回调里被调用，
// 钩子回调中任何阻塞都可能超过 LowLevelHooksTimeout 导致钩子被系统摘除。
var typingInProgress atomic.Bool

// IsTyping 当前是否正在由程序模拟输入。
func IsTyping() bool { return typingInProgress.Load() }

// 函数钩子的读写保护。
//
// 这些钩子由 init()/main 在启动时注入，之后被输入 worker、钩子回调、
// 测试等多个 goroutine 读取。直接读写裸变量在 -race 下会报数据竞争，
// 因此统一走带锁的访问器。调用语法与原来的函数变量一致（TypeText(x)）。
var hookMu sync.RWMutex

var (
	typeTextFn      func(string)
	sendBackspaceFn func(int)
	copyTextFn      func(string)
	logFn           = func(format string, args ...any) {}
)

// logf 输出函数（main 注入，避免包直接依赖 log）。
func logf(format string, args ...any) {
	hookMu.RLock()
	f := logFn
	hookMu.RUnlock()
	f(format, args...)
}

// SetLogger 注入日志函数。
func SetLogger(f func(format string, args ...any)) {
	hookMu.Lock()
	logFn = f
	hookMu.Unlock()
}

// SetTypeText 注入文本输入实现。
func SetTypeText(f func(text string)) {
	hookMu.Lock()
	typeTextFn = f
	hookMu.Unlock()
}

// TypeText 把 text 模拟键入到电脑当前焦点文本框（默认：剪贴板粘贴方案，兼容中文）。
func TypeText(text string) {
	hookMu.RLock()
	f := typeTextFn
	hookMu.RUnlock()
	if f != nil {
		f(text)
	}
}

// SetSendBackspaces 注入退格实现。
func SetSendBackspaces(f func(count int)) {
	hookMu.Lock()
	sendBackspaceFn = f
	hookMu.Unlock()
}

// SendBackspaces 按 count 次退格，删除电脑端多余的字符。
func SendBackspaces(count int) {
	hookMu.RLock()
	f := sendBackspaceFn
	hookMu.RUnlock()
	if f != nil {
		f(count)
	}
}

// HookDeps 全局键鼠钩子回调依赖。
type HookDeps struct {
	// DetectEnabled 返回手机端是否开启"检测电脑键盘"。
	DetectEnabled func() bool
	// OnComputerInput 电脑端有真实输入时回调（触发 Smart Rebase）。
	OnComputerInput func()
	// OnHotkey 热键按下回调（F9 清空广播）。
	OnHotkey func()
}

var setupHotkeyFn func(hotkeyName string, deps HookDeps)

// SetSetupHotkey 注入全局键鼠监听实现。
func SetSetupHotkey(f func(hotkeyName string, deps HookDeps)) {
	hookMu.Lock()
	setupHotkeyFn = f
	hookMu.Unlock()
}

// SetupHotkey 启动键盘/鼠标全局监听（各平台在 init 后的变量/实现中注入）。
//   - 按热键（可配置）：广播清空
//   - 其他按键 / 鼠标左键：若手机端开启了"检测电脑键盘"，触发 Smart Rebase
func SetupHotkey(hotkeyName string, deps HookDeps) {
	hookMu.RLock()
	f := setupHotkeyFn
	hookMu.RUnlock()
	if f != nil {
		f(hotkeyName, deps)
	}
}

// SetCopyText 注入剪贴板复制实现。
func SetCopyText(f func(text string)) {
	hookMu.Lock()
	copyTextFn = f
	hookMu.Unlock()
}

// CopyText 复制文本到剪贴板（托盘"复制地址"用；不模拟按键、不动 typing 状态）。
func CopyText(text string) {
	hookMu.RLock()
	f := copyTextFn
	hookMu.RUnlock()
	if f != nil {
		f(text)
	}
}
