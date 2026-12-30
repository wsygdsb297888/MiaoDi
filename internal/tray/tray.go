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
	"os"
	"strings"

	"golang.org/x/sys/windows/registry"
)

//go:embed icon.ico
var iconICO []byte

// runKey 开机自启注册表路径。
const runKey = `Software\Microsoft\Windows\CurrentVersion\Run`
const valueName = `CatDB`

// normalizeRunPath 去掉命令行首尾空白与包裹引号，统一斜杠/大小写比较。
func normalizeRunPath(s string) string {
	s = strings.TrimSpace(s)
	s = strings.Trim(s, `"`)
	return strings.ToLower(strings.ReplaceAll(s, "/", `\`))
}

// AutostartEnabled 查询开机自启是否已开启。
// 不仅要看注册表值是否存在，还要核对它指向当前正在运行的可执行文件：
// 否则软件换过目录后会残留旧路径，菜单却一直显示已勾选，实际开机启动的是旧程序
// 甚至什么都不启动。
func AutostartEnabled() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	v, _, err := k.GetStringValue(valueName)
	if err != nil || strings.TrimSpace(v) == "" {
		return false
	}
	exe, err := os.Executable()
	if err != nil || exe == "" {
		return true // 拿不到自身路径时退回“非空即开启”，避免误报关闭
	}
	return normalizeRunPath(v) == normalizeRunPath(exe)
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
