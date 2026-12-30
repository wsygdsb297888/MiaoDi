//go:build !windows

// Package tray 非 Windows 桩：无托盘、无注册表自启，但保持 API 一致，
// 使 main 与测试可在其他平台编译通过（服务/认证/网页功能不受影响）。
package tray

// SetCallbacks 非 Windows：无托盘。
func SetCallbacks(c Callbacks) {}

// Start 非 Windows：无托盘，直接返回。
func Start() {}

// Quit 非 Windows：无操作。
func Quit() {}

// AutostartEnabled 非 Windows：无注册表，恒为未开启。
func AutostartEnabled() bool { return false }

// SetAutostart 非 Windows：开机自启不支持，静默忽略。
func SetAutostart(exePath string, enabled bool) error { return nil }
