// Package rebase Smart Rebase 核心状态机（纯逻辑，无 IO）。
// 移植自 Python 版 app/rebase.py，行为一一对应；所有字符串操作按 rune（码点）处理，
// 与 Python 的字符语义对齐（退格计数 = 码点数）。
package rebase

import (
	"strings"
	"sync"
	"unicode/utf8"
)

// LeadingPunctuations 需要剪除的句首标点（与 Python 版 LEADING_PUNCTUATIONS 一致）。
const LeadingPunctuations = "，。、；：？！“”‘’·…—～,.;:?!'\""

// Engine 同步状态机（并发安全）。
type Engine struct {
	mu                      sync.Mutex
	syncedText              string // 当前已同步到电脑的文本基线
	rebaseTriggered         bool   // 电脑介入后标记，等待手机下一次输入才复位
	pendingStripPunctuation bool   // 清空/电脑介入后，下一次输入去除句首标点
}

// New 创建状态机。
func New() *Engine { return &Engine{} }

// ApplyDiff 处理手机端发来的新文本，返回 (退格数, 新增文本)。
// 与电脑基线比较得出差异；若处于"增量模式"且无需退格，则剪除句首标点。
func (e *Engine) ApplyDiff(newTxt string) (delCnt int, addTxt string) {
	e.mu.Lock()
	defer e.mu.Unlock()

	delCnt, addTxt = ComputeDiff(e.syncedText, newTxt)
	addTxt = e.trimLeadingPunctuation(delCnt, addTxt)

	e.rebaseTriggered = false // 手机端有新输入，重置增量触发标志
	e.syncedText = newTxt
	return delCnt, addTxt
}

// trimLeadingPunctuation 清空/电脑介入后的下一次纯新增输入，剪除句首标点（只处理一次）。
// 需要退格或无需剪除时保持原文不变。调用方须持有 e.mu。
func (e *Engine) trimLeadingPunctuation(delCnt int, addTxt string) string {
	if e.pendingStripPunctuation && delCnt == 0 && addTxt != "" {
		r, size := utf8.DecodeRuneInString(addTxt)
		if strings.ContainsRune(LeadingPunctuations, r) {
			addTxt = addTxt[size:] // 只剪除发送内容的标点
			Println("✂️ 去除开头标点")
		}
		e.pendingStripPunctuation = false // 只处理一次
	}
	return addTxt
}

// Reset 手机端点击清空 / 电脑按 F9 清空。
func (e *Engine) Reset() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.syncedText = ""
	e.pendingStripPunctuation = true // 清空后下次输入需检查标点
}

// ComputerIntervened 检测到电脑端输入时调用。
// 返回 true 表示本次触发了增量模式（需要广播 rebase 给手机端）。
func (e *Engine) ComputerIntervened() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.rebaseTriggered {
		return false // 已触发过增量模式，等待手机端新输入后再允许触发
	}
	if e.syncedText == "" {
		return false
	}
	e.syncedText = ""
	e.rebaseTriggered = true
	e.pendingStripPunctuation = true
	return true
}

// Baseline 返回当前基线（连接建立时下发给手机端对齐）。
func (e *Engine) Baseline() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.syncedText
}

// SetBaseline 直接覆盖基线（测试用）。
func (e *Engine) SetBaseline(s string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.syncedText = s
}

// Undo 撤回：从基线中移除 t。
// 返回 true 表示 t 位于基线末尾（调用方应在电脑端精准退格 RuneLen(t) 个字符）；
// 返回 false 表示 t 在基线中间（只扣减基线，调用方应回 undo_partial，由用户手动删除电脑端内容）。
func (e *Engine) Undo(t string) (wasTail bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	base := e.syncedText
	if strings.HasSuffix(base, t) {
		// UTF-8 自同步特性保证字节后缀匹配即码点后缀匹配，不会有"半个字符"误配
		e.syncedText = strings.TrimSuffix(base, t)
		return true
	}
	// 对齐 Python base.replace(t, '', 1)
	if idx := strings.Index(base, t); idx >= 0 {
		e.syncedText = base[:idx] + base[idx+len(t):]
	} else {
		e.syncedText = base
	}
	return false
}

// ComputeDiff 计算两个文本的差异，返回 (需要退格删除的字符数, 需要新增的文本)。
// 策略：找最长公共前缀，前缀之前的部分删掉，剩余部分追加。
// 按 rune 比较，保证中文等多字节字符语义与 Python 版一致。
//
// 性能：直接按字节比较公共前缀并定位到 UTF-8 码点边界，
// 不再把整段文本转成 []rune，热路径零分配（长文本输入时避免每次按键都
// 分配数倍于文本大小的临时切片）。
func ComputeDiff(oldTxt, newTxt string) (delCnt int, addTxt string) {
	limit := len(oldTxt)
	if len(newTxt) < limit {
		limit = len(newTxt)
	}
	common := 0
	// 先用 256 字节块做字符串相等比较（编译器内联为 runtime.memequal，底层走 AVX2/SSE
	// 向量化指令且零分配），把长公共前缀按块跳过；最后在首个不一致块内逐字节定位。
	// 长段落（数万字节）每次按键追加时，不再从头逐字节扫几十 KB。
	const commonBlockBytes = 256
	for common+commonBlockBytes <= limit {
		if oldTxt[common:common+commonBlockBytes] != newTxt[common:common+commonBlockBytes] {
			break
		}
		common += commonBlockBytes
	}
	for common < limit && oldTxt[common] == newTxt[common] {
		common++
	}
	if common < limit {
		// 两个不同的多字节字符可能共享起始字节（如“中”与“世”首两字节相同），
		// 公共字节前缀可能停在字符中间；回退到该字符起点才是公共码点前缀。
		for common > 0 && !utf8.RuneStart(oldTxt[common]) {
			common--
		}
	}
	return utf8.RuneCountInString(oldTxt[common:]), newTxt[common:]
}

// RuneLen 返回字符串的码点数（退格计数用）。
func RuneLen(s string) int { return utf8.RuneCountInString(s) }

// TruncateRunes 按码点截断字符串到最多 max 个字符，不分配中间切片。
func TruncateRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	n := 0
	for i := range s {
		if n == max {
			return s[:i]
		}
		n++
	}
	return s
}
