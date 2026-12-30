// Package tray 系统托盘 + 开机自启。
//
// 本文件为平台中立部分：Callbacks 定义被 windows 实现与 !windows 桩共同引用，
// 因此不能放在带 build tag 的文件里（否则另一平台编译时类型缺失）。
package tray

// Callbacks 托盘菜单回调（由 main 注入，避免反向依赖 server）。
type Callbacks struct {
	OpenControl      func()        // 打开浏览器控制页
	CopyAddress      func()        // 复制地址到剪贴板
	RefreshCode      func() string // 刷新验证码，返回新码
	RefreshQR        func()        // 刷新二维码（使控制页立即换新 token）
	ToggleAutostart  func()        // 切换开机自启
	AutostartEnabled func() bool   // 查询自启状态（菜单勾选）
	Quit             func()        // 退出程序
}
