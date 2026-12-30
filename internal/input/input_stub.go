//go:build !windows

// 非 Windows 平台桩实现：输入模拟不可用，但服务/认证/网页正常。
// 对齐 Python 版"无图形界面时懒加载失败，打印警告但服务可用"的行为。
package input

// DiagnoseResult 单项诊断结果（与 Windows 实现保持一致的类型）。
type DiagnoseResult struct {
	Name string
	OK   bool
	Info string
}

// Diagnose 非 Windows：输入模拟不可用，直接返回失败项。
func Diagnose() []DiagnoseResult {
	return []DiagnoseResult{{
		Name: "平台支持", OK: false,
		Info: "当前平台不支持输入模拟（仅 Windows 可用）",
	}}
}

func init() {
	SetTypeText(func(text string) {
		logf("⚠️ 当前平台不支持模拟输入（仅 Windows 可用）")
	})
	SetSendBackspaces(func(count int) {})
	SetSetupHotkey(func(hotkeyName string, deps HookDeps) {
		logf("⚠️ 当前平台不支持全局键鼠监听（仅 Windows 可用）")
	})
	SetCopyText(func(text string) {})
}
