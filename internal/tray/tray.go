//go:build windows

// 本文件：Windows 专属的注册表开机自启。
// Package tray 系统托盘 + 开机自启（Windows 注册表 Run 键）。
// 移植自 Python 版 app/tray.py 的核心功能：
//   - pystray 托盘菜单 → fyne.io/systray
//   - winreg 开机自启   → golang.org/x/sys/windows/registry
//   - tkinter 主窗口    → 改为浏览器控制页（/__status，含二维码 dataURL）
package tray

import (
	_ "embed"

	"golang.org/x/sys/windows/registry"
)

//go:embed icon.ico
var iconICO []byte

// runKey 开机自启注册表路径。
const runKey = `Software\Microsoft\Windows\CurrentVersion\Run`
const valueName = `CatDB`

// AutostartEnabled 查询开机自启是否已开启。
func AutostartEnabled() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	v, _, err := k.GetStringValue(valueName)
	return err == nil && v != ""
}

// SetAutostart 设置/取消开机自启。
func SetAutostart(exePath string, enabled bool) error {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if enabled {
		return k.SetStringValue(valueName, `"`+exePath+`"`)
	}
	err = k.DeleteValue(valueName)
	if err != nil && err != registry.ErrNotExist {
		return err
	}
	return nil
}
