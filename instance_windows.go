//go:build windows

package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"golang.org/x/sys/windows"
)

// singleInstanceMutexName 单实例互斥量名（Local 命名空间：同一登录会话内唯一）。
const singleInstanceMutexName = `Local\MiaoDi_SingleInstance`

// acquireSingleInstance 尝试获得单实例所有权。
// already=true 表示已有喵递在运行（此时不要重复起服务/托盘，否则会出现
// 第二个托盘图标和 5001 这类递增端口，控制页与托盘菜单操作的也不是同一实例）。
// 无法创建互斥量时不阻止启动（尽力而为）。
func acquireSingleInstance() (release func(), already bool) {
	name, err := windows.UTF16PtrFromString(singleInstanceMutexName)
	if err != nil {
		return func() {}, false
	}
	h, err := windows.CreateMutex(nil, false, name)
	if err == windows.ERROR_ALREADY_EXISTS {
		if h != 0 {
			_ = windows.CloseHandle(h)
		}
		return func() {}, true
	}
	if err != nil || h == 0 {
		return func() {}, false
	}
	return func() { _ = windows.CloseHandle(h) }, false
}

// findRunningControlURL 探测已运行实例的控制页地址。
// 从起始端口起连续探测若干端口（实例会从配置端口向后自动+1 避让占用），
// 用 /__status 的 JSON 特征确认是喵递而不是本机其它服务。找不到返回 ""。
func findRunningControlURL(startPort, maxTries int) string {
	if startPort < 1 || startPort > 65535 {
		return ""
	}
	client := &http.Client{Timeout: 400 * time.Millisecond}
	for i := 0; i < maxTries; i++ {
		p := startPort + i
		if p > 65535 {
			break
		}
		resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/__status", p))
		if err != nil {
			continue
		}
		var data map[string]any
		err = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&data)
		_ = resp.Body.Close()
		if err != nil {
			continue
		}
		portNum, okPort := data["port"].(float64)
		_, okAuth := data["auth_enabled"]
		_, okClients := data["clients"]
		if okPort && int(portNum) == p && okAuth && okClients {
			return fmt.Sprintf("http://127.0.0.1:%d/__page", p)
		}
	}
	return ""
}
