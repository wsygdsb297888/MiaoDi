//go:build windows

package input

import (
	"os"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf16"
	"unsafe"
)

func TestNameToVK(t *testing.T) {
	cases := map[string]uint16{
		"f1": 0x70, "F9": 0x78, "f12": 0x7B,
		"a": 0x41, "Z": 0x5A, "0": 0x30, "9": 0x39,
		"": 0, "f0": 0, "f13": 0, "shift": 0, "ab": 0,
	}
	for in, want := range cases {
		if got := nameToVK(in); got != want {
			t.Errorf("nameToVK(%q) = %#x, want %#x", in, got, want)
		}
	}
}

func TestBuildBackspaceInputs(t *testing.T) {
	for _, zero := range []int{0, -5} {
		if got := buildBackspaceInputs(zero); len(got) != 0 {
			t.Fatalf("count=%d 应返回空，实际 %d", zero, len(got))
		}
	}
	in := buildBackspaceInputs(10)
	if len(in) != 20 {
		t.Fatalf("10 次退格应有 20 个 INPUT 事件，实际 %d", len(in))
	}
	for i := 0; i < 10; i++ {
		down, up := in[i*2], in[i*2+1]
		if down.Ki.Wvk != vkBack || down.Ki.Dwflags != keyEventfKeyDown {
			t.Fatalf("第 %d 组 down 事件不正确: %+v", i, down)
		}
		if up.Ki.Wvk != vkBack || up.Ki.Dwflags != keyEventfKeyUp {
			t.Fatalf("第 %d 组 up 事件不正确: %+v", i, up)
		}
		if down.Ki.Extra != miaoDiExtraInfo || up.Ki.Extra != miaoDiExtraInfo {
			t.Fatalf("第 %d 组缺少 ExtraInfo 标记: down=%#x up=%#x", i, down.Ki.Extra, up.Ki.Extra)
		}
	}
}

func TestBuildUnicodeInputsAndChord(t *testing.T) {
	s := "猫🐱a中" // 猫(1)+🐱(2 surrogate)+a(1)+中(1) = 5 个 UTF-16 code unit -> 10 个 INPUT
	units := utf16.Encode([]rune(s))
	ins := buildUnicodeInputs(units)
	if len(ins) != len(units)*2 {
		t.Fatalf("INPUT 数量 = %d, 期望 %d", len(ins), len(units)*2)
	}
	for i, u := range units {
		down, up := ins[i*2], ins[i*2+1]
		if down.Ki.Wscan != u || down.Ki.Dwflags != keyEventfUnicode || down.Ki.Extra != miaoDiExtraInfo {
			t.Fatalf("Unicode down 事件 %d 不正确: %+v", i, down.Ki)
		}
		if up.Ki.Wscan != u || up.Ki.Dwflags != (keyEventfUnicode|keyEventfKeyUp) || up.Ki.Extra != miaoDiExtraInfo {
			t.Fatalf("Unicode up 事件 %d 不正确: %+v", i, up.Ki)
		}
	}
	if got := buildUnicodeInputs(nil); len(got) != 0 {
		t.Fatalf("空 units 应返回空，实际 %d", len(got))
	}

	chord := buildChordInputs(vkControl, vkV)
	wantFlags := []uint32{keyEventfKeyDown, keyEventfKeyDown, keyEventfKeyUp, keyEventfKeyUp}
	wantVK := []uint16{vkControl, vkV, vkV, vkControl}
	if len(chord) != 4 {
		t.Fatalf("组合键应有 4 个事件，实际 %d", len(chord))
	}
	for i := range chord {
		if chord[i].Ki.Wvk != wantVK[i] || chord[i].Ki.Dwflags != wantFlags[i] || chord[i].Ki.Extra != miaoDiExtraInfo {
			t.Fatalf("组合键第 %d 个事件不正确: %+v", i, chord[i].Ki)
		}
	}
}

func TestIsComputerKeyDownOracle(t *testing.T) {
	typingInProgress.Store(false)
	defer typingInProgress.Store(false)

	cases := []struct {
		name string
		s    *kbdLLHOOKSTRUCT
		want bool
	}{
		{"带标记F15(模拟自家SendInput)", &kbdLLHOOKSTRUCT{VkCode: 0x7E, ExtraInfo: miaoDiExtraInfo}, false},
		{"不带标记F15(模拟真人按键)", &kbdLLHOOKSTRUCT{VkCode: 0x7E, ExtraInfo: 0}, true},
		{"不带标记普通字母A", &kbdLLHOOKSTRUCT{VkCode: 0x41, ExtraInfo: 0}, true},
		{"忽略键F9", &kbdLLHOOKSTRUCT{VkCode: 0x78, ExtraInfo: 0}, false},
		{"忽略键左Shift", &kbdLLHOOKSTRUCT{VkCode: 0xA0, ExtraInfo: 0}, false},
		{"空指针", nil, false},
	}
	for _, c := range cases {
		if got := isComputerKeyDown(c.s); got != c.want {
			t.Errorf("%s: isComputerKeyDown = %v, want %v", c.name, got, c.want)
		}
	}
	typingInProgress.Store(true)
	if isComputerKeyDown(&kbdLLHOOKSTRUCT{VkCode: 0x41, ExtraInfo: 0}) {
		t.Fatal("IsTyping=true 时不应判为电脑介入")
	}
	typingInProgress.Store(false)

	// 变异体自检：删掉 ExtraInfo 过滤后，带标记事件在 typingInProgress=false 时会被误判为真人按键
	mutantNoExtra := func(s *kbdLLHOOKSTRUCT) bool {
		vk := uint16(s.VkCode)
		return !ignoredVKs[vk] && !IsTyping()
	}
	if mutantNoExtra(&kbdLLHOOKSTRUCT{VkCode: 0x7E, ExtraInfo: miaoDiExtraInfo}) == false {
		t.Fatal("变异体未被正向反例触发，oracle 对漏判不敏感")
	}
}

// TestLiveHookIgnoresTaggedInput 真实 OS 全局钩子集成测试（默认跳过，防止日常 go test 装全局钩子）。
// 运行前须设 MIAODI_TEST_LIVE_HOOK=1，并暂停其他正在运行的喵递实例避免全局钩子互相干扰。
// 全程只注入 F15 保留键（无字符产生、不影响前台输入内容），不注入任何可见字符或 F9。
func TestLiveHookIgnoresTaggedInput(t *testing.T) {
	if os.Getenv("MIAODI_TEST_LIVE_HOOK") != "1" {
		t.Skip("设置 MIAODI_TEST_LIVE_HOOK=1 才执行真实全局钩子集成测试")
	}
	var compCount atomic.Int32
	var hotCount atomic.Int32
	typingInProgress.Store(false)
	setupHotkeyWin("f9", HookDeps{
		OnHotkey:        func() { hotCount.Add(1) },
		OnComputerInput: func() { compCount.Add(1) },
		DetectEnabled:   func() bool { return true },
	})
	defer func() {
		if h := kbdHookHandle.Load(); h != 0 {
			procUnhookWindowsHookEx.Call(h)
		}
		if h := mouseHookHandle.Load(); h != 0 {
			procUnhookWindowsHookEx.Call(h)
		}
	}()
	time.Sleep(200 * time.Millisecond)
	// 把热键临时设为 F15（0x7E）：OnHotkey 在钩子回调里同步调用（不另起 goroutine），无异步计数滞后；
	// F15 是保留键，前台应用与终端都不会响应。
	hotkeyVK.Store(0x7E)
	defer hotkeyVK.Store(0x78)

	sendF15 := func(extra uintptr, count int) {
		for i := 0; i < count; i++ {
			ins := [2]inputINPUT{
				{Type: inputKeyboard, Ki: keybdInput{Wvk: 0x7E, Dwflags: keyEventfKeyDown, Extra: extra}},
				{Type: inputKeyboard, Ki: keybdInput{Wvk: 0x7E, Dwflags: keyEventfKeyUp, Extra: extra}},
			}
			procSendInput.Call(2, uintptr(unsafe.Pointer(&ins[0])), unsafe.Sizeof(ins[0]))
		}
	}

	// 1) 同步热键见证（正向对照）：10 次未带标记的 F15 down，必须同步触发恰好 10 次 OnHotkey
	sendF15(0, 10)
	time.Sleep(300 * time.Millisecond)
	if got := hotCount.Load(); got != 10 {
		t.Fatalf("正向对照失败：未带标记注入 10 次 F15，同步热键回调触发 %d 次（期望 10）", got)
	}

	// 2) 候选路径：带 miaoDiExtraInfo 标记注入 200 次 F15 down，同步热键计数必须保持 10 不变
	sendF15(miaoDiExtraInfo, 200)
	time.Sleep(400 * time.Millisecond)
	if got := hotCount.Load(); got != 10 {
		t.Fatalf("带 ExtraInfo 标记的注入触发了额外热键回调：hotCount=%d，期望 10", got)
	}

	// 3) 电脑介入路径（isComputerKeyDown）：把热键码清空，分别测未标记 vs 带标记 F15
	hotkeyVK.Store(0)
	compCount.Store(0)
	sendF15(0, 20)
	time.Sleep(600 * time.Millisecond) // 充分排空异步 go OnComputerInput 协程
	positive := compCount.Load()
	compCount.Store(0)
	time.Sleep(100 * time.Millisecond) // 确保清零后没有迟到协程再写入
	sendF15(miaoDiExtraInfo, 200)
	time.Sleep(500 * time.Millisecond)
	leaked := compCount.Load()
	t.Logf("OS 钩子实测: 未标记 20 次捕获=%d 次；带标记 200 次电脑介入回调=%d 次 (typingInProgress 全程 false)", positive, leaked)
	if positive < 20 {
		t.Fatalf("电脑介入正向对照失败：未标记注入 20 次仅捕获 %d 次", positive)
	}
	if leaked != 0 {
		t.Fatalf("带 ExtraInfo 标记的注入触发了 %d 次电脑介入回调，期望 0", leaked)
	}
}
