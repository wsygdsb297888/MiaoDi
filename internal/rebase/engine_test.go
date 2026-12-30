package rebase

import (
	"strings"
	"testing"
)

// ---------- ComputeDiff（对齐 test_core.py::test_diff_*） ----------

func TestDiffAppend(t *testing.T) {
	d, add := ComputeDiff("你好", "你好世界")
	if d != 0 || add != "世界" {
		t.Fatalf("got (%d, %q)", d, add)
	}
}

func TestDiffBackspace(t *testing.T) {
	d, add := ComputeDiff("你好世界", "你好")
	if d != 2 || add != "" {
		t.Fatalf("got (%d, %q)", d, add)
	}
}

func TestDiffReplaceMiddle(t *testing.T) {
	d, add := ComputeDiff("你好世界", "你好喵喵")
	if d != 2 || add != "喵喵" {
		t.Fatalf("got (%d, %q)", d, add)
	}
}

func TestDiffEdges(t *testing.T) {
	if d, add := ComputeDiff("", ""); d != 0 || add != "" {
		t.Fatalf("got (%d, %q)", d, add)
	}
	if d, add := ComputeDiff("abc", ""); d != 3 || add != "" {
		t.Fatalf("got (%d, %q)", d, add)
	}
	if d, add := ComputeDiff("", "abc"); d != 0 || add != "abc" {
		t.Fatalf("got (%d, %q)", d, add)
	}
}

// ---------- Engine 基本同步 ----------

func TestInitialAppend(t *testing.T) {
	e := New()
	d, add := e.ApplyDiff("今天天气不错")
	if d != 0 || add != "今天天气不错" {
		t.Fatalf("got (%d, %q)", d, add)
	}
	if e.Baseline() != "今天天气不错" {
		t.Fatalf("baseline %q", e.Baseline())
	}
}

func TestAppendWithoutBackspace(t *testing.T) {
	e := New()
	e.ApplyDiff("今天天气不错")
	d, add := e.ApplyDiff("今天天气不错，适合出门")
	if d != 0 || add != "，适合出门" {
		t.Fatalf("got (%d, %q)", d, add)
	}
}

func TestBackspaceAfterEdit(t *testing.T) {
	e := New()
	e.ApplyDiff("今天天气不错")
	d, add := e.ApplyDiff("今天天气") // 用户删了 2 字
	if d != 2 || add != "" {
		t.Fatalf("got (%d, %q)", d, add)
	}
}

func TestReplaceMiddle(t *testing.T) {
	e := New()
	e.ApplyDiff("今天天气不错")
	// 公共前缀为"今天"，其后内容整体回退重打（与原实现一致）
	d, add := e.ApplyDiff("今天阳光不错")
	if d != 4 || add != "阳光不错" {
		t.Fatalf("got (%d, %q)", d, add)
	}
}

// ---------- 标点剪除 ----------

func TestClearThenStripLeadingPunctuation(t *testing.T) {
	e := New()
	e.ApplyDiff("今天天气不错")
	e.Reset() // 清空
	// 清空后第一次输入以句首逗号开头（语音续写场景），应被剪除
	d, add := e.ApplyDiff("，今天想出门")
	if d != 0 || add != "今天想出门" {
		t.Fatalf("got (%d, %q)", d, add)
	}
	if e.Baseline() != "，今天想出门" {
		t.Fatalf("baseline %q (基线保留原文，与旧实现一致)", e.Baseline())
	}
}

func TestStripOnlyOnce(t *testing.T) {
	e := New()
	e.Reset()
	_, add := e.ApplyDiff("，第一段")
	if add != "第一段" {
		t.Fatalf("add %q (句首逗号应被剪除)", add)
	}
	// 第二次发送完整文本（前端每次发全文）：不再剪除
	_, add = e.ApplyDiff("，第一段，第二段")
	if add != "，第二段" {
		t.Fatalf("add %q", add)
	}
}

func TestNoStripWithoutReset(t *testing.T) {
	e := New()
	e.ApplyDiff("，直接开头")
	_, add := e.ApplyDiff("，直接开头，继续")
	if add != "，继续" {
		t.Fatalf("add %q (未清空/未介入，不剪标点)", add)
	}
}

func TestStripSkippedWhenBackspaceNeeded(t *testing.T) {
	e := New()
	e.ApplyDiff("你好世界喵")
	// 极端状态：基线非空但待剪标点标记未清（防御分支）
	e.pendingStripPunctuation = true
	d, add := e.ApplyDiff("，你好世界喵")
	if d != 5 || add != "，你好世界喵" {
		t.Fatalf("got (%d, %q) (需要退格时不剪标点)", d, add)
	}
	if !e.pendingStripPunctuation {
		t.Fatal("未进入剪除分支，标记应保留（与原实现一致）")
	}
}

// ---------- 电脑介入（Smart Rebase） ----------

func TestComputerIntervenedTrigger(t *testing.T) {
	e := New()
	e.ApplyDiff("手机输入内容")
	if !e.ComputerIntervened() {
		t.Fatal("应触发")
	}
	if e.Baseline() != "" {
		t.Fatalf("baseline %q", e.Baseline())
	}
}

func TestComputerIntervenedBlockedWhenTriggered(t *testing.T) {
	e := New()
	e.ApplyDiff("手机输入内容")
	e.ComputerIntervened()
	// 已触发过，等待手机输入，不允许重复触发
	if e.ComputerIntervened() {
		t.Fatal("不应重复触发")
	}
}

func TestComputerIntervenedNoTriggerWhenEmpty(t *testing.T) {
	e := New()
	if e.ComputerIntervened() {
		t.Fatal("基线为空不应触发")
	}
}

func TestRebaseAfterComputerEditAppendsNewParagraph(t *testing.T) {
	e := New()
	e.ApplyDiff("手机输入内容")
	e.ComputerIntervened() // 电脑介入：基线清空
	// 电脑改完后手机新输入：作为全新段落发送，绝不回退删改电脑内容
	d, add := e.ApplyDiff("电脑改完后的新内容")
	if d != 0 || add != "电脑改完后的新内容" {
		t.Fatalf("got (%d, %q)", d, add)
	}
	// 且该次输入会剪除句首标点
	e.ApplyDiff("A")
	e.Reset()
	e.ComputerIntervened()
	d, add = e.ApplyDiff("，续写")
	if d != 0 || add != "续写" {
		t.Fatalf("got (%d, %q)", d, add)
	}
}

func TestPhoneInputResetsRebaseFlag(t *testing.T) {
	e := New()
	e.ApplyDiff("A")
	e.ComputerIntervened()
	if !e.rebaseTriggered {
		t.Fatal("介入后应置位")
	}
	e.ApplyDiff("B") // 手机端新输入
	if e.rebaseTriggered {
		t.Fatal("手机新输入应复位")
	}
}

// ---------- Undo ----------

func TestUndoTail(t *testing.T) {
	e := New()
	e.ApplyDiff("撤回这段文本")
	if !e.Undo("撤回这段文本") {
		t.Fatal("末尾块应返回 true")
	}
	if e.Baseline() != "" {
		t.Fatalf("baseline %q", e.Baseline())
	}
}

func TestUndoMiddleBlock(t *testing.T) {
	e := New()
	e.ApplyDiff("甲乙丙")
	e.ApplyDiff("甲乙丙丁戊")
	// 撤回中间块"甲乙丙"（不在基线末尾）→ 只扣基线
	if e.Undo("甲乙丙") {
		t.Fatal("非末尾块应返回 false")
	}
	if e.Baseline() != "丁戊" {
		t.Fatalf("baseline %q", e.Baseline())
	}
}

func TestRuneLen(t *testing.T) {
	if RuneLen("撤回这段文本") != 6 {
		t.Fatalf("RuneLen %d", RuneLen("撤回这段文本"))
	}
	if RuneLen("abc") != 3 {
		t.Fatalf("RuneLen %d", RuneLen("abc"))
	}
}

// referenceDiff 旧版按 []rune 比较的参考实现，用于差分验证。
func referenceDiff(oldTxt, newTxt string) (int, string) {
	o, n := []rune(oldTxt), []rune(newTxt)
	common := 0
	for i := 0; i < len(o) && i < len(n); i++ {
		if o[i] == n[i] {
			common++
		} else {
			break
		}
	}
	return len(o) - common, string(n[common:])
}

// TestComputeDiffMatchesReference 差分验证新的字节前缀实现与旧版 []rune 语义完全一致，
// 覆盖空串、前缀/后缀、共享首字节的不同多字节字符（中/世）、emoji、ASCII 混合与随机串。
func TestComputeDiffMatchesReference(t *testing.T) {
	cases := [][2]string{
		{"", ""}, {"", "a"}, {"a", ""}, {"abc", "abc"},
		{"中", "世"}, {"世", "中"}, {"中国", "世界"}, {"你好世界", "你好喵喵"},
		{"喵", "喵喵"}, {"喵喵", "喵"}, {"a中b", "a世b"}, {"a中b", "a中c"},
		{"😀", "😁"}, {"😀a", "😀b"}, {"🎉🎊", "🎉😀"}, {"ab", "abc"}, {"abc", "ab"},
		{"\uFFFD", "\uFFFE"}, {"e\u0301", "e"}, {"e", "e\u0301"},
	}
	// 确定性伪随机生成大量混合串对
	alphabet := []string{"a", "b", "喵", "中", "世", "😀", "😁", "，", " ", "\n"}
	seed := uint64(12345)
	next := func() uint64 {
		seed ^= seed << 13
		seed ^= seed >> 7
		seed ^= seed << 17
		return seed
	}
	mix := func() string {
		n := int(next() % 12)
		var sb strings.Builder
		for i := 0; i < n; i++ {
			sb.WriteString(alphabet[next()%uint64(len(alphabet))])
		}
		return sb.String()
	}
	for i := 0; i < 5000; i++ {
		a, b := mix(), mix()
		// 让一部分样本共享前缀，覆盖追加/替换/退格路径
		if i%3 == 0 {
			b = a + mix()
		} else if i%3 == 1 && len(a) > 0 {
			ra := []rune(a) // 按码点切分，保证生成的都是合法 UTF-8（生产输入来自 JSON 解码必为合法 UTF-8）
			b = string(ra[:len(ra)/2]) + mix()
		}
		cases = append(cases, [2]string{a, b})
	}
	for _, c := range cases {
		gotD, gotAdd := ComputeDiff(c[0], c[1])
		wantD, wantAdd := referenceDiff(c[0], c[1])
		if gotD != wantD || gotAdd != wantAdd {
			t.Fatalf("ComputeDiff(%q, %q) = (%d, %q), want (%d, %q)",
				c[0], c[1], gotD, gotAdd, wantD, wantAdd)
		}
	}
}

func TestTruncateRunes(t *testing.T) {
	if got := TruncateRunes("你好世界abc", 4); got != "你好世界" {
		t.Fatalf("got %q", got)
	}
	if got := TruncateRunes("你好", 5); got != "你好" {
		t.Fatalf("got %q", got)
	}
	if got := TruncateRunes("abc", 0); got != "" {
		t.Fatalf("got %q", got)
	}
	if got := TruncateRunes("😀😁😂", 2); got != "😀😁" {
		t.Fatalf("got %q", got)
	}
}

var _ = strings.HasSuffix
