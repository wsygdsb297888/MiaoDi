package input

import (
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"
)

// restoreClipboardGuard 保存并还原用户真实剪贴板（含图片等所有可备份格式）。
func restoreClipboardGuard(t *testing.T) {
	t.Helper()
	clipboardLock.Lock()
	backup, _ := backupClipboard()
	clipboardLock.Unlock()
	t.Cleanup(func() {
		clipboardLock.Lock()
		defer clipboardLock.Unlock()
		restoreClipboard(backup)
	})
}

// TestReviewDiagnoseRestoresEmptyClipboard
// 契约：Diagnose 剪贴板段注释承诺“保存/还原原内容”。
// 修复前：剪贴板原本为空时写入“喵递诊断MD123”后未清空还原，启动软件会污染用户剪贴板。
func TestReviewDiagnoseRestoresEmptyClipboard(t *testing.T) {
	restoreClipboardGuard(t)

	clipboardLock.Lock()
	if !openClipboardRetry() {
		clipboardLock.Unlock()
		t.Fatal("无法打开剪贴板")
	}
	procEmptyClipboard.Call()
	procCloseClipboard.Call()
	wasEmpty := clipboardEmpty()
	clipboardLock.Unlock()
	if !wasEmpty {
		t.Fatal("前置清空剪贴板失败")
	}

	res := Diagnose()

	clipboardLock.Lock()
	stillEmpty := clipboardEmpty()
	leftText, _ := getClipboardText()
	clipboardLock.Unlock()
	if !stillEmpty {
		t.Fatalf("契约被破坏：Diagnose 后原本为空的剪贴板残留了内容（文本=%q），用户下次 Ctrl+V 会贴出测试串", leftText)
	}
	t.Logf("Diagnose 各项结果: %+v", res)
}

// appendDeliveredUnicodeInputs 模拟 OS 把 ins 中前 sent 个 INPUT 事件真正派发给前台窗口的效果。
// 每个 UTF-16 码元对应 down/up 两个事件（KEYEVENTF_UNICODE 设置时 Wvk==0，用 Wscan 存放码元）。
func appendDeliveredUnicodeInputs(buf []uint16, ins []inputINPUT, sent int) ([]uint16, []uint16) {
	pairs := 0
	for i := 0; i+1 < sent && i+1 < len(ins); i += 2 {
		pairs++
	}
	u16 := make([]uint16, 0, pairs)
	for i := 0; i < pairs*2; i += 2 {
		u16 = append(u16, ins[i].Ki.Wscan)
	}
	return append(buf, u16...), u16
}

// TestReviewPartialUnicodeFallbackNoDuplicate
// 契约：每个字符在电脑上只应输入一次（部分 SendInput 后回退剪贴板不能把已打入的前缀再贴一遍）。
// 本测试全部走内存桩，不触碰真实键盘与真实剪贴板。
func TestReviewPartialUnicodeFallbackNoDuplicate(t *testing.T) {
	origSend := sendInputFn
	origPaste := pasteClipboardFn
	t.Cleanup(func() { sendInputFn = origSend; pasteClipboardFn = origPaste })

	const want = "你好世界ABCD" // 8 个 BMP 字 → 8 个 UTF-16 码元 → 16 个 INPUT 事件

	var simUnits []uint16
	var pasteArgs []string

	calls := 0
	sendInputFn = func(ins []inputINPUT) uintptr {
		calls++
		// 模拟第一次 Unicode 批量提交被部分插入：只成功前 8 个事件（=“你好” 2 个字）
		if calls == 1 {
			sent := 8
			if sent > len(ins) {
				sent = len(ins)
			}
			simUnits, _ = appendDeliveredUnicodeInputs(simUnits, ins, sent)
			return uintptr(sent)
		}
		// 后续系统仍拒绝注入（模拟持续部分阻塞）
		return 0
	}
	pasteClipboardFn = func(s string) {
		// 模拟 Ctrl+V 把这段文本粘贴到电脑光标处
		pasteArgs = append(pasteArgs, s)
		simUnits = append(simUnits, utf16.Encode([]rune(s))...)
	}

	typeTextWin(want)

	got := string(utf16.Decode(simUnits))
	if got != want {
		t.Fatalf("部分 SendInput 后电脑出现重复/丢字：电脑实收 %q，期望 %q；回退粘贴参数=%q", got, want, pasteArgs)
	}
}

// TestReviewPartialUnicodeEmojiBoundary
// 文本含 emoji（代理对）时，部分插入在完整字符边界截断后，回退段也必须精确衔接（不重不丢）。
func TestReviewPartialUnicodeEmojiBoundary(t *testing.T) {
	origSend := sendInputFn
	origPaste := pasteClipboardFn
	t.Cleanup(func() { sendInputFn = origSend; pasteClipboardFn = origPaste })

	const want = "A😀B😀" // A(1单元)+😀(2单元)+B(1)+😀(2) = 6 码元 → 12 个 INPUT 事件
	var simUnits []uint16
	var pasteArgs []string

	calls := 0
	sendInputFn = func(ins []inputINPUT) uintptr {
		calls++
		if calls == 1 {
			// 前 6 个事件成功：刚好是完整的 "A😀"（3 个 UTF-16 码元）
			simUnits, _ = appendDeliveredUnicodeInputs(simUnits, ins, 6)
			return 6
		}
		return 0
	}
	pasteClipboardFn = func(s string) {
		pasteArgs = append(pasteArgs, s)
		simUnits = append(simUnits, utf16.Encode([]rune(s))...)
	}

	typeTextWin(want)

	got := string(utf16.Decode(simUnits))
	if got != want {
		t.Fatalf("含 emoji 的部分插入回退后字符串不符：电脑实收 %q，期望 %q；回退粘贴参数=%q", got, want, pasteArgs)
	}
}

// TestReviewChunkedUnicodeNoDropOnTransientPartial
// 契约：剪贴板不可安全备份走分段 Unicode 直输时，一次偶发部分成功不得丢失未发出的字符尾巴。
// 内存桩模拟：第一次提交丢最后 1 个字符（少 2 个 INPUT 事件），之后恢复正常。
func TestReviewChunkedUnicodeNoDropOnTransientPartial(t *testing.T) {
	origSend := sendInputFn
	origPaste := pasteClipboardFn
	t.Cleanup(func() { sendInputFn = origSend; pasteClipboardFn = origPaste })

	wantRunes := strings.Repeat("喵", 100)
	var simUnits []uint16
	call := 0

	sendInputFn = func(ins []inputINPUT) uintptr {
		call++
		sent := len(ins)
		if call == 1 {
			sent = len(ins) - 2 // 第一次提交丢最后一个码元的 down/up
		}
		simUnits, _ = appendDeliveredUnicodeInputs(simUnits, ins, sent)
		return uintptr(sent)
	}
	pasteClipboardFn = func(string) { t.Error("分段直输不应触碰剪贴板") }

	sendUnicodeTextChunked(wantRunes)

	got := string(utf16.Decode(simUnits))
	if got != wantRunes {
		t.Fatalf("分段直输发生部分发送后丢尾：实收 %d/%d 字", len([]rune(got)), len([]rune(wantRunes)))
	}
}

func TestReviewUnsentSuffixAndSendInputFull(t *testing.T) {
	cases := []struct {
		text string
		sent int
		want string
	}{
		{"你好AB", 0, "你好AB"},
		{"你好AB", -3, "你好AB"},
		{"你好AB", 3, "好AB"}, // 3 事件 → 1 个完整码元 “你”，剩余 “好AB”
		{"你好AB", 4, "AB"},  // 4 事件 → 2 个码元 “你好”
		{"A😀B", 6, "B"},    // 6 事件 → 3 码元 = A + 😀
		{"A😀B", 4, "😀B"},   // 4 事件 → 2 码元，半个 😀 不算完整 → 整个 😀B 未完整输入
		{"你好", 100, ""},    // 超出总事件数 → 全部完成
	}
	for _, c := range cases {
		got := unsentSuffix(c.text, c.sent)
		if got != c.want {
			t.Fatalf("unsentSuffix(%q, %d) = %q，期望 %q", c.text, c.sent, got, c.want)
		}
		if !strings.HasSuffix(c.text, got) || !utf8.ValidString(got) {
			t.Fatalf("返回后缀必须是合法 UTF-8 且为原文后缀: text=%q got=%q", c.text, got)
		}
	}

	orig := sendInputFn
	defer func() { sendInputFn = orig }()
	calls := 0
	sendInputFn = func(ins []inputINPUT) uintptr {
		calls++
		if calls == 1 {
			return 4
		}
		return 0
	}
	ins := make([]inputINPUT, 10)
	if got := sendInputFull(ins); got != 4 || calls != 2 {
		t.Fatalf("sendInputFull 遇 0 未停或计数错: inserted=%d calls=%d (期望 4, 2)", got, calls)
	}
}

// TestReviewLiveDiagnoseDoesNotTriggerComputerIntervention
// 真实 OS 全局钩子集成测试（MIAODI_TEST_LIVE_HOOK=1 才运行；运行前须停掉其他 MiaoDi 实例）。
// 契约：README 指引用户在服务运行时执行 dist/verify.exe 诊断输入链路；verify.exe 的 F15 探针
// 不得触发正在运行的喵递的“电脑介入”回调（否则会清空正在同步的基线）。
// 全程只用 F15 保留键（0x7E），绝不注入可见字符或 F9。
func TestReviewLiveDiagnoseDoesNotTriggerComputerIntervention(t *testing.T) {
	if os.Getenv("MIAODI_TEST_LIVE_HOOK") != "1" {
		t.Skip("设置 MIAODI_TEST_LIVE_HOOK=1 才执行真实全局钩子集成测试")
	}
	restoreClipboardGuard(t)

	var compCount atomic.Int32
	typingInProgress.Store(false)
	hotkeyVK.Store(0) // 确保 F15 不会撞上热键分支
	defer hotkeyVK.Store(0x78)

	setupHotkeyWin("", HookDeps{
		OnComputerInput: func() { compCount.Add(1) },
		DetectEnabled:   func() bool { return true },
	})
	defer func() {
		if h := kbdHookHandle.Load(); h != 0 {
			procUnhookWindowsHookEx.Call(h)
			kbdHookHandle.Store(0)
		}
		if h := mouseHookHandle.Load(); h != 0 {
			procUnhookWindowsHookEx.Call(h)
			mouseHookHandle.Store(0)
		}
	}()

	time.Sleep(250 * time.Millisecond)
	beforeQuiet := compCount.Load()
	if beforeQuiet != 0 {
		t.Skipf("测试期间检测到外部键盘活动（%d 次），为避免环境干扰跳过", beforeQuiet)
	}

	// 1) 候选路径：运行 Diagnose（与 verify.exe 同一入口），模拟“正在运行的喵递开着键盘检测”的钩子视角
	typingInProgress.Store(false) // Diagnose 若在别的进程里执行，本进程的 typingInProgress 一定为 false
	res := Diagnose()
	_ = res
	time.Sleep(600 * time.Millisecond) // 充分排空全局 LL 钩子消息队列（钩子回调同步递增计数）
	leaked := compCount.Load()

	// 2) 正向对照：手动注入未带标记的 F15，必须被同一钩子捕获（证明钩子此刻确实在监听电脑介入键）
	compCount.Store(0)
	ins := [2]inputINPUT{
		{Type: inputKeyboard, Ki: keybdInput{Wvk: 0x7E, Dwflags: keyEventfKeyDown}},
		{Type: inputKeyboard, Ki: keybdInput{Wvk: 0x7E, Dwflags: keyEventfKeyUp}},
	}
	procSendInput.Call(2, uintptr(unsafe.Pointer(&ins[0])), unsafe.Sizeof(ins[0]))
	time.Sleep(500 * time.Millisecond)
	positive := compCount.Load()

	t.Logf("真实 OS 钩子结果：Diagnose 触发电脑介入回调 %d 次（期望 0）；未标记 F15 对照触发 %d 次（期望 >=1）", leaked, positive)
	if positive < 1 {
		t.Fatalf("正向对照失败：钩子未捕获未标记 F15（%d 次），测试环境无效", positive)
	}
	if leaked != 0 {
		t.Fatalf("缺陷复现：Diagnose 的无标记 F15 探针触发了运行中服务 %d 次电脑介入回调（基线会被清空）", leaked)
	}
}
