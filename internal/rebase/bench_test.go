package rebase

import (
	"strings"
	"testing"
)

// BenchmarkComputeDiffAppend 模拟长文本末尾追加 1 个字（每次输入都会走一次）。
func BenchmarkComputeDiffAppend(b *testing.B) {
	base := strings.Repeat("你好世界abc", 500) // 3500 个码点
	next := base + "喵"
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ComputeDiff(base, next)
	}
}

// BenchmarkComputeDiffAppendASCII 模拟长英文文本末尾追加 1 个字符。
func BenchmarkComputeDiffAppendASCII(b *testing.B) {
	base := strings.Repeat("hello world ", 500) // 6000 个码点
	next := base + "x"
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ComputeDiff(base, next)
	}
}

// BenchmarkComputeDiffTyping 模拟连续敲入 2000 个字时每步计算的累计开销。
func BenchmarkComputeDiffTyping(b *testing.B) {
	texts := make([]string, 2000)
	var sb strings.Builder
	for i := 0; i < 2000; i++ {
		sb.WriteString("喵")
		texts[i] = sb.String()
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		prev := ""
		for _, cur := range texts {
			ComputeDiff(prev, cur)
			prev = cur
		}
	}
}
