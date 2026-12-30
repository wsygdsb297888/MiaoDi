package rebase

import (
	"strings"
	"testing"
)

// 模拟语音输入长段落后继续说话：已同步 1 万汉字（约 30KB），末尾追加一小段。
func BenchmarkComputeDiffLongParagraph(b *testing.B) {
	base := strings.Repeat("今天天气真不错，我们一起去公园散步吧。", 345) // 约 10350 字
	next := base + "嗯嗯"
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ComputeDiff(base, next)
	}
}

// 模拟手机输入法删改：已同步 1 万汉字，末尾删 4 字并替换 5 字。
func BenchmarkComputeDiffEditTail(b *testing.B) {
	base := strings.Repeat("今天天气真不错，我们一起去公园散步吧。", 345)
	next := base[:len(base)-12] + "改几个字测试"
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ComputeDiff(base, next)
	}
}
