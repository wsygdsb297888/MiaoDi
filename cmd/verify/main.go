// 真机输入链路验证工具：逐项打印自诊断结果。
// 运行：go run ./cmd/verify 或 dist\verify.exe
package main

import (
	"fmt"

	"doumao/internal/input"
)

func main() {
	fmt.Println("=== 喵递 MiaoDi · 输入链路真机诊断 ===")
	fmt.Println()
	results := input.Diagnose()
	allOK := true
	for _, r := range results {
		mark := "✅"
		if !r.OK {
			mark = "❌"
			allOK = false
		}
		fmt.Printf("%s %-14s %s\n", mark, r.Name, r.Info)
	}
	fmt.Println()
	if allOK {
		fmt.Println("结论：输入链路全部可用。手机打字应能出现在电脑当前焦点窗口。")
	} else {
		fmt.Println("结论：存在失败项，手机→电脑打字会不工作。请把上面的输出发给开发者。")
	}
	fmt.Println()
	fmt.Print("按回车退出...")
	fmt.Scanln()
}
