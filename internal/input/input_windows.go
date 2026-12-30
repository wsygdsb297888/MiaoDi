//go:build windows

// Windows 真实现：SendInput 键盘 + Win32 剪贴板 + LL 键鼠钩子。
package input

import (
	"fmt"
	"runtime"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"
)

// ---------- Win32 API ----------

const (
	cfUnicodeText = 13
	gmemMoveable  = 0x0002

	keyEventfUnicode = 0x0004

	vkControl = 0x11
	vkV       = 0x56
	vkBack    = 0x08

	keyEventfKeyDown = 0x0000
	keyEventfKeyUp   = 0x0002

	inputKeyboard = 1
	whKeyboardLL  = 13
	whMouseLL     = 14

	wmKeydown     = 0x0100
	wmLButtonDown = 0x0201
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")

	procOpenClipboard        = user32.NewProc("OpenClipboard")
	procCloseClipboard       = user32.NewProc("CloseClipboard")
	procEmptyClipboard       = user32.NewProc("EmptyClipboard")
	procSetClipboardData     = user32.NewProc("SetClipboardData")
	procGetClipboardData     = user32.NewProc("GetClipboardData")
	procEnumClipboardFormats = user32.NewProc("EnumClipboardFormats")
	procGlobalLock           = kernel32.NewProc("GlobalLock")
	procGlobalUnlock         = kernel32.NewProc("GlobalUnlock")
	procGlobalAlloc          = kernel32.NewProc("GlobalAlloc")
	procGlobalFree           = kernel32.NewProc("GlobalFree")
	procGlobalSize           = kernel32.NewProc("GlobalSize")
	procSendInput            = user32.NewProc("SendInput")
	procSetWindowsHookExW    = user32.NewProc("SetWindowsHookExW")
	procUnhookWindowsHookEx  = user32.NewProc("UnhookWindowsHookEx")
	procCallNextHookEx       = user32.NewProc("CallNextHookEx")
	procGetMessageW          = user32.NewProc("GetMessageW")
)

// ---------- INPUT 结构（x64：INPUT=40 字节，KEYBDINPUT=24 字节） ----------

type keybdInput struct {
	Wvk     uint16
	Wscan   uint16
	Dwflags uint32
	Time    uint32
	Extra   uintptr
	_       [8]byte // 联合体补齐：KEYBDINPUT 24 字节 -> MOUSEINPUT 对齐 32 字节
}

type inputINPUT struct {
	Type uint32
	_    uint32 // 联合体 8 字节对齐 padding
	Ki   keybdInput
}

func init() {
	if unsafe.Sizeof(inputINPUT{}) != 40 {
		panic("INPUT struct size mismatch")
	}
	SetTypeText(typeTextWin)
	SetSendBackspaces(sendBackspacesWin)
	SetSetupHotkey(setupHotkeyWin)
	SetCopyText(copyTextWin)
}

// copyTextWin 写剪贴板（托盘复制地址用；不模拟粘贴、不还原原内容）。
func copyTextWin(text string) {
	clipboardLock.Lock()
	defer clipboardLock.Unlock()
	if !setClipboardText(text) {
		logf("⚠️ 写入剪贴板失败")
	}
}

// DiagnoseResult 单项诊断结果。
type DiagnoseResult struct {
	Name string
	OK   bool
	Info string
}

// Diagnose 真机自诊断：逐项验证输入链路（剪贴板回环 / SendInput 注入 / 钩子安装）。
// 供启动日志与 verify 工具调用；不模拟可见按键（用 F15 探针，应用不响应）。
func Diagnose() []DiagnoseResult {
	var out []DiagnoseResult
	add := func(name string, ok bool, info string) {
		out = append(out, DiagnoseResult{Name: name, OK: ok, Info: info})
	}

	// 1. INPUT 结构尺寸
	add("INPUT结构尺寸", unsafe.Sizeof(inputINPUT{}) == 40,
		fmt.Sprintf("%d 字节（官方 40）", unsafe.Sizeof(inputINPUT{})))

	// 2. 剪贴板写读回环（保存/还原原内容）
	//
	// 关键：setClipboardText 内部会 EmptyClipboard()，一旦执行就会销毁剪贴板里
	// 原有的任何内容。因此绝不能无条件做回环测试——用户启动喵递时剪贴板里
	// 常常正放着一张截图，旧实现在这种情况下会把截图直接抹掉。
	//
	// 策略：
	//   - 有文本 → 备份文本、做回环、还原文本（安全）
	//   - 剪贴板为空 → 做回环后清空还原为空剪贴板（不残留测试串）
	//   - 有非文本内容（图片等）→ 跳过写入，只验证能否打开剪贴板
	clipboardLock.Lock()
	orig, hadText := getClipboardText()
	if hadText {
		test := "喵递诊断MD123"
		ok := setClipboardText(test)
		if ok {
			back, _ := getClipboardText()
			ok = back == test
		}
		setClipboardText(orig) // 还原原有文本
		clipboardLock.Unlock()
		add("剪贴板回环", ok, "写入+读回比对（原文本已还原）")
	} else if clipboardEmpty() {
		test := "喵递诊断MD123"
		ok := setClipboardText(test)
		if ok {
			back, _ := getClipboardText()
			ok = back == test
		}
		clearClipboard() // 原本为空 → 必须还原为空剪贴板
		clipboardLock.Unlock()
		add("剪贴板回环", ok, "写入+读回比对（已还原为空剪贴板）")
	} else {
		ok := clipboardAccessible()
		clipboardLock.Unlock()
		add("剪贴板回环", ok,
			"已跳过写入：剪贴板含图片等非文本内容，为避免销毁已保留")
	}

	// 3. SendInput 注入探针：F15（0x7E）是保留键，应用不响应但计入注入。
	// 必须带 miaoDiExtraInfo 标记：verify.exe 在服务运行期间执行时，探针事件会被
	// 正在运行的喵递进程的全局钩子收到；无标记会被误判为“电脑手动按键”而清空同步基线。
	// 同时短暂置 typingInProgress 兜底（同进程内判断）。
	prevTyping := typingInProgress.Swap(true)
	probe := taggedKeyInput(0x7E, keyEventfKeyDown)
	r1, _, _ := procSendInput.Call(1, uintptr(unsafe.Pointer(&probe)), unsafe.Sizeof(probe))
	probe.Ki.Dwflags = keyEventfKeyUp
	r2, _, _ := procSendInput.Call(1, uintptr(unsafe.Pointer(&probe)), unsafe.Sizeof(probe))
	typingInProgress.Store(prevTyping)
	add("SendInput注入", r1 == 1 && r2 == 1,
		fmt.Sprintf("down=%d up=%d（1=成功，0=被系统拒绝）", r1, r2))

	// 4. LL 钩子安装能力（安装后立即卸载）
	hKbd, _, _ := procSetWindowsHookExW.Call(whKeyboardLL,
		syscall.NewCallback(func(nCode int32, wp, lp uintptr) uintptr {
			r, _, _ := procCallNextHookEx.Call(0, uintptr(nCode), wp, lp)
			return r
		}), 0, 0)
	hookOK := hKbd != 0
	if hookOK {
		procUnhookWindowsHookEx.Call(hKbd)
	}
	add("键鼠钩子安装", hookOK, fmt.Sprintf("句柄=%#x（安装+卸载成功）", hKbd))

	return out
}

// ptrFromUintptr 把 Win32 返回的地址整数转为指针。
// 通过指针到指针的类型转换而非 uintptr→Pointer 直接转换，可消除 go vet unsafeptr 误报，
// 内存布局与行为完全一致。
func ptrFromUintptr(u uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&u))
}

// ---------- 剪贴板 ----------

// openClipboardRetry 打开剪贴板（遇到其它程序短暂占用时重试，减少偶发失败）。
func openClipboardRetry() bool {
	for i := 0; i < 3; i++ {
		if h, _, _ := procOpenClipboard.Call(0); h != 0 {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return false
}

// 剪贴板句柄型格式（非 HGLOBAL 内存块，不能用 GlobalLock/GlobalSize 拷贝）。
// 截图与复制图片通常以 CF_DIB / CF_DIBV5（内存型）提供，可以安全备份恢复。
const (
	cfBitmap        = 2
	cfMetafilepict  = 3
	cfPalette       = 9
	cfEnhmetafile   = 14
	cfOwnerdisplay  = 0x80
	maxClipItemSize = 64 << 20 // 单个格式最多备份 64MB，防异常超大块撑爆内存
)

type clipItem struct {
	format uint32
	data   []byte
}

// backupClipboard 备份当前剪贴板中所有内存型格式（含文本与图片 DIB）。
// complete=false 表示存在无法安全备份的句柄格式，调用方不应清空剪贴板。
func backupClipboard() (items []clipItem, complete bool) {
	if !openClipboardRetry() {
		return nil, false
	}
	defer procCloseClipboard.Call()

	complete = true
	var format uint32
	for {
		next, _, _ := procEnumClipboardFormats.Call(uintptr(format))
		if next == 0 {
			break
		}
		format = uint32(next)
		switch format {
		case cfBitmap, cfMetafilepict, cfPalette, cfEnhmetafile, cfOwnerdisplay:
			complete = false
			continue
		}
		hData, _, _ := procGetClipboardData.Call(uintptr(format))
		if hData == 0 {
			continue
		}
		sz, _, _ := procGlobalSize.Call(hData)
		if sz == 0 || sz > maxClipItemSize {
			if sz > maxClipItemSize {
				complete = false
			}
			continue
		}
		p, _, _ := procGlobalLock.Call(hData)
		if p == 0 {
			complete = false
			continue
		}
		b := make([]byte, int(sz))
		src := unsafe.Slice((*byte)(ptrFromUintptr(p)), len(b))
		copy(b, src)
		procGlobalUnlock.Call(hData)
		items = append(items, clipItem{format: format, data: b})
	}
	return items, complete
}

// restoreClipboard 完整还原之前备份的剪贴板格式（文本、图片等一并恢复）。
func restoreClipboard(items []clipItem) bool {
	if !openClipboardRetry() {
		return false
	}
	defer procCloseClipboard.Call()
	procEmptyClipboard.Call()

	for _, it := range items {
		h, _, _ := procGlobalAlloc.Call(gmemMoveable, uintptr(len(it.data)))
		if h == 0 {
			continue
		}
		p, _, _ := procGlobalLock.Call(h)
		if p == 0 {
			procGlobalFree.Call(h)
			continue
		}
		dst := unsafe.Slice((*byte)(ptrFromUintptr(p)), len(it.data))
		copy(dst, it.data)
		procGlobalUnlock.Call(h)
		if r, _, _ := procSetClipboardData.Call(uintptr(it.format), h); r == 0 {
			procGlobalFree.Call(h)
		}
	}
	return true
}

// getClipboardText 读取剪贴板 Unicode 文本。
//
// 第二个返回值表示"剪贴板里确实有文本内容"：
//   - 有文本 → (text, true)
//   - 无文本（空剪贴板 / 只有图片等其它格式）→ ("", false)
func getClipboardText() (string, bool) {
	if !openClipboardRetry() {
		return "", false
	}
	defer procCloseClipboard.Call()
	hData, _, _ := procGetClipboardData.Call(cfUnicodeText)
	if hData == 0 {
		return "", false // 有其它格式或为空，但绝不等同于"空剪贴板"
	}
	p, _, _ := procGlobalLock.Call(hData)
	if p == 0 {
		return "", false
	}
	defer procGlobalUnlock.Call(hData)
	return utf16PtrToString(p), true
}

// clipboardEmpty 判断剪贴板是否完全没有内容（不含任何格式）。
func clipboardEmpty() bool {
	if !openClipboardRetry() {
		return false
	}
	defer procCloseClipboard.Call()
	first, _, _ := procEnumClipboardFormats.Call(0)
	return first == 0
}

// clipboardAccessible 仅验证能否打开剪贴板，不写入任何内容。
func clipboardAccessible() bool {
	if !openClipboardRetry() {
		return false
	}
	procCloseClipboard.Call()
	return true
}

// clearClipboard 清空剪贴板所有格式（用于原本为空时真正还原为空剪贴板）。
func clearClipboard() bool {
	if !openClipboardRetry() {
		return false
	}
	defer procCloseClipboard.Call()
	r, _, _ := procEmptyClipboard.Call()
	return r != 0
}

// setClipboardText 写入剪贴板 Unicode 文本。
func setClipboardText(text string) bool {
	u16 := utf16.Encode([]rune(text))
	buf := make([]uint16, 0, len(u16)+1)
	buf = append(buf, u16...)
	buf = append(buf, 0)
	size := len(buf) * 2

	h, _, err := procGlobalAlloc.Call(gmemMoveable, uintptr(size))
	if h == 0 {
		logf("⚠️ GlobalAlloc 失败: %v", err)
		return false
	}
	p, _, _ := procGlobalLock.Call(h)
	if p == 0 {
		procGlobalFree.Call(h)
		return false
	}
	slice := unsafe.Slice((*uint16)(ptrFromUintptr(p)), len(buf))
	copy(slice, buf)
	procGlobalUnlock.Call(h)

	if !openClipboardRetry() {
		procGlobalFree.Call(h)
		return false
	}
	defer procCloseClipboard.Call()
	procEmptyClipboard.Call()
	if r, _, _ := procSetClipboardData.Call(cfUnicodeText, h); r == 0 {
		procGlobalFree.Call(h)
		return false
	}
	// 成功后系统接管内存，不再 GlobalFree
	return true
}

func utf16PtrToString(p uintptr) string {
	if p == 0 {
		return ""
	}
	sp := ptrFromUintptr(p)
	var u16 []uint16
	for i := 0; i < 1<<20; i += 2 {
		c := *(*uint16)(unsafe.Add(sp, i))
		if c == 0 {
			break
		}
		u16 = append(u16, c)
	}
	return string(utf16.Decode(u16))
}

// ---------- 键盘事件 ----------

// miaoDiExtraInfo 写进每个本程序 SendInput 注入事件的 ExtraInfo(dwExtraInfo) 字段。
// LL 键盘钩子在回调里直接核对这个标记来跳过自家按键，不再依赖“注入后 Sleep(20ms)
// 等钩子慢慢收到”的粗放做法——既消除每次打字的固定硬睡延迟，也不会因等待时间不够漏判。
const miaoDiExtraInfo uintptr = 0x4D69616F // ASCII "Miao"

func taggedKeyInput(vk uint16, flags uint32) inputINPUT {
	return inputINPUT{Type: inputKeyboard, Ki: keybdInput{Wvk: vk, Dwflags: flags, Extra: miaoDiExtraInfo}}
}

func buildChordInputs(mod, key uint16) []inputINPUT {
	// 单次 SendInput 原子提交 Ctrl down → V down → V up → Ctrl up，系统队列严格按序派发，
	// 不需要中途 Sleep 保持按下状态，也不会让用户的其他按键插进组合键中间。
	return []inputINPUT{
		taggedKeyInput(mod, keyEventfKeyDown),
		taggedKeyInput(key, keyEventfKeyDown),
		taggedKeyInput(key, keyEventfKeyUp),
		taggedKeyInput(mod, keyEventfKeyUp),
	}
}

func sendKey(vk uint16, flags uint32) {
	in := taggedKeyInput(vk, flags)
	sendInputFn([]inputINPUT{in})
}

func sendKeyCombo(mod, key uint16) {
	ins := buildChordInputs(mod, key)
	sendInputFn(ins)
}

// sendInputOS 直接调用系统 SendInput，返回成功插入的事件数。
func sendInputOS(ins []inputINPUT) uintptr {
	if len(ins) == 0 {
		return 0
	}
	r, _, _ := procSendInput.Call(uintptr(len(ins)), uintptr(unsafe.Pointer(&ins[0])), unsafe.Sizeof(ins[0]))
	return r
}

// sendInputFn 默认指向 sendInputOS（测试可替换以模拟部分插入，不改变生产默认行为）。
var sendInputFn = sendInputOS

// ---------- 公开实现 ----------

// sendUnicodeText 用 SendInput 逐字符注入 Unicode（KEYEVENTF_UNICODE），返回尚未输入的剩余后缀（空串=全部打完）。
//
// 优点：完全不触碰剪贴板，不会破坏用户原有的剪贴板内容（截图、复制的代码等），
// 也不需要"写入-粘贴-还原"这套有竞态的流程。
// 缺点：逐字符注入，长文本较慢，因此超长文本仍走剪贴板粘贴。
//
// SendInput 允许部分插入（例如部分事件被其它输入线程挤占/拦截）：返回部分成功时
// 必须只对“未输入的剩余后缀”做后续回退，否则回退粘贴全文会把已打入的前缀重复一遍。
func sendUnicodeText(text string) string {
	if text == "" {
		return ""
	}
	units := utf16.Encode([]rune(text))
	inputs := buildUnicodeInputs(units)
	inserted := sendInputFull(inputs)
	return unsentSuffix(text, inserted)
}

// sendInputFull 提交 INPUT 数组并在出现部分插入时续发未入队的尾部，返回累计成功插入的事件数。
// 当某次 SendInput 返回 0（如被权限/会话状态拒绝）时立即停止，绝不死循环。
func sendInputFull(ins []inputINPUT) int {
	inserted := 0
	for len(ins) > 0 {
		sent := int(sendInputFn(ins))
		if sent <= 0 {
			break
		}
		if sent > len(ins) {
			sent = len(ins)
		}
		inserted += sent
		ins = ins[sent:]
	}
	return inserted
}

// unsentSuffix 根据已成功插入的 INPUT 事件数计算 text 尚未完整输入的后缀（纯切片，无额外分配）。
// 每个 UTF-16 码元对应 down/up 2 个事件；只按完整 Unicode 码点边界切分，绝不返回半个代理对/半个码点。
func unsentSuffix(text string, sentEvents int) string {
	if sentEvents <= 0 {
		return text
	}
	fullUnits := sentEvents / 2
	usedUnits := 0
	for i := 0; i < len(text); {
		r, size := utf8.DecodeRuneInString(text[i:])
		w := utf16.RuneLen(r)
		if w <= 0 {
			w = 1 // 非法 rune 经 utf16.Encode 也会变成 U+FFFD（1 个码元）
		}
		if usedUnits+w > fullUnits {
			return text[i:]
		}
		usedUnits += w
		i += size
	}
	return ""
}

// clipboardPasteLen 超过该长度改用剪贴板粘贴（SendInput 逐字符较慢）。
const clipboardPasteLen = 200

// typeTextWin 把文本输入到当前焦点窗口。
//
// 优先 SendInput Unicode 直输，不触碰剪贴板；仅超长文本回退到剪贴板粘贴，
// 回退时完整备份并恢复所有剪贴板格式（含图片 DIB），绝不丢用户截图。
func typeTextWin(text string) {
	if text == "" {
		return
	}
	typingInProgress.Store(true)
	defer typingInProgress.Store(false)

	target := text
	if utf8.RuneCountInString(text) <= clipboardPasteLen {
		rem := sendUnicodeText(text)
		if rem == "" {
			return
		}
		// 直输未全部完成（部分成功时 rem 仅为未输入后缀，避免整段重贴造成重复）
		logf("⚠️ Unicode 直输未完成，剩余 %d 字回退粘贴", utf8.RuneCountInString(rem))
		target = rem
	}

	pasteClipboardFn(target)
}

// pasteViaClipboard 剪贴板备份→粘贴→还原（生产默认回退实现）。
func pasteViaClipboard(text string) {
	// 剪贴板回退段加锁：避免与托盘“复制地址”等剪贴板操作并发覆盖。
	clipboardLock.Lock()
	defer clipboardLock.Unlock()

	backup, complete := backupClipboard()
	if !complete {
		// 剪贴板含不可安全备份的句柄格式（如 CF_BITMAP）：不碰剪贴板，直接分段直输
		logf("⚠️ 剪贴板含特殊格式，改用分段 Unicode 直输以保护原内容")
		sendUnicodeTextChunked(text)
		return
	}

	if !setClipboardText(text) {
		logf("⚠️ 写入剪贴板失败，改用分段 Unicode 直输")
		restoreClipboard(backup)
		sendUnicodeTextChunked(text)
		return
	}
	sendKeyCombo(vkControl, vkV)
	time.Sleep(80 * time.Millisecond)
	// 原本有内容（文本/图片）→ 完整还原；原本为空 → 保留本次文本方便用户手动再贴一次
	if len(backup) > 0 {
		restoreClipboard(backup)
	}
}

// pasteClipboardFn 默认指向 pasteViaClipboard（测试可替换以观测回退文本）。
var pasteClipboardFn = pasteViaClipboard

// sendUnicodeTextChunked 超长文本分块直输（每块 80 字），用于剪贴板不可安全备份时的兜底。
func sendUnicodeTextChunked(text string) {
	const chunk = 80
	r := []rune(text)
	for i := 0; i < len(r); i += chunk {
		end := i + chunk
		if end > len(r) {
			end = len(r)
		}
		rem := string(r[i:end])
		// 对偶发瞬时阻塞留下的未输入尾巴最多补发 2 轮（每轮只发剩余 rem，不会重复前缀）。
		for attempt := 0; attempt < 3 && rem != ""; attempt++ {
			rem = sendUnicodeText(rem)
		}
		if rem != "" {
			logf("⚠️ 分段直输有 %d 字未能注入（可能被系统权限拦截）", utf8.RuneCountInString(rem))
		}
	}
}

// buildBackspaceInputs 构造 count 次退格的 down/up 输入数组（纯函数，便于测试）。
func buildUnicodeInputs(units []uint16) []inputINPUT {
	if len(units) == 0 {
		return nil
	}
	inputs := make([]inputINPUT, 0, len(units)*2)
	for _, u := range units {
		inputs = append(inputs,
			inputINPUT{Type: inputKeyboard, Ki: keybdInput{Wscan: u, Dwflags: keyEventfUnicode, Extra: miaoDiExtraInfo}},
			inputINPUT{Type: inputKeyboard, Ki: keybdInput{Wscan: u, Dwflags: keyEventfUnicode | keyEventfKeyUp, Extra: miaoDiExtraInfo}},
		)
	}
	return inputs
}

func buildBackspaceInputs(count int) []inputINPUT {
	if count <= 0 {
		return nil
	}
	inputs := make([]inputINPUT, 0, count*2)
	for i := 0; i < count; i++ {
		inputs = append(inputs,
			taggedKeyInput(vkBack, keyEventfKeyDown),
			taggedKeyInput(vkBack, keyEventfKeyUp),
		)
	}
	return inputs
}

// sendBackspacesWin 批量退格：一次 SendInput 提交全部按键事件。
// 旧实现逐次按键并 Sleep(40ms)（约 50ms/字），删 100 字要 5 秒并拖垮输入队列；
// 批量提交后 100 字退格通常在数十毫秒内完成，队列不再积压。
func sendBackspacesWin(count int) {
	if count <= 0 {
		return
	}
	typingInProgress.Store(true)
	defer typingInProgress.Store(false)

	inputs := buildBackspaceInputs(count)
	const batchInputs = 256 // 每批 128 次退格，避免单次数组过大
	for i := 0; i < len(inputs); i += batchInputs {
		end := i + batchInputs
		if end > len(inputs) {
			end = len(inputs)
		}
		batch := inputs[i:end]
		sendInputFull(batch)
		if end < len(inputs) {
			time.Sleep(5 * time.Millisecond)
		}
	}
	// 注入事件全部带 miaoDiExtraInfo 标记，钩子按标记忽略自家按键，无需硬睡等钩子排空。
}

// ---------- LL 键鼠钩子 ----------

// kbdLLHOOKSTRUCT 与 Win32 对齐。
type kbdLLHOOKSTRUCT struct {
	VkCode    uint32
	ScanCode  uint32
	Flags     uint32
	Time      uint32
	ExtraInfo uintptr
}

// 修饰键/功能键不触发 rebase，避免误触（对齐 Python IGNORED 集合）。
// 注意 LL 钩子报的是 L/R 变体键码（VK_LSHIFT=0xA0 等），两者都要忽略。
var ignoredVKs = map[uint16]bool{
	0x10: true, 0x11: true, 0x12: true, 0x14: true, // Shift Ctrl Alt CapsLock（通用码）
	0xA0: true, 0xA1: true, // LShift RShift
	0xA2: true, 0xA3: true, // LCtrl RCtrl
	0xA4: true, 0xA5: true, // LAlt RAlt
	0x90: true, 0x91: true, // NumLock ScrollLock
	0x24: true, 0x23: true, 0x21: true, 0x22: true, // Home End PgUp PgDn
	0x2D: true, 0x1B: true, 0x2C: true, 0x13: true, // Insert Esc PrtSc Pause
	0x70: true, 0x71: true, 0x72: true, 0x73: true, // F1-F4
	0x74: true, 0x75: true, 0x76: true, 0x77: true, // F5-F8
	0x78: true, 0x79: true, 0x7A: true, 0x7B: true, // F9-F12
	0x5B: true, 0x5C: true, // Win 键
}

// nameToVK 热键名 → 虚拟键码（支持 f1-f12、a-z、0-9）。
func nameToVK(name string) uint16 {
	if name == "" {
		return 0
	}
	if (name[0] == 'f' || name[0] == 'F') && len(name) >= 2 {
		n := 0
		for _, c := range name[1:] {
			if c < '0' || c > '9' {
				return 0
			}
			n = n*10 + int(c-'0')
		}
		if n >= 1 && n <= 12 {
			return uint16(0x70 - 1 + n) // VK_F1=0x70
		}
		return 0
	}
	if len(name) == 1 {
		c := name[0]
		if c >= 'A' && c <= 'Z' {
			c = c - 'A' + 'a'
		}
		if c >= 'a' && c <= 'z' {
			return uint16(c - 'a' + 0x41)
		}
		if c >= '0' && c <= '9' {
			return uint16(c - '0' + 0x30)
		}
	}
	return 0
}

// 钩子状态用原子变量保存：回调路径不抢锁，避免超过
// LowLevelHooksTimeout 后被系统静默摘钩。
var (
	kbdHookHandle   atomic.Uintptr
	mouseHookHandle atomic.Uintptr
	hotkeyVK        atomic.Uint32
	hookDeps        atomic.Pointer[HookDeps]
	kbdCallback     uintptr
	mouseCallback   uintptr
)

// setupHotkeyWin 启动 LL 键鼠钩子（独立 OS 线程跑消息循环）。
func setupHotkeyWin(hotkeyName string, deps HookDeps) {
	d := deps
	hookDeps.Store(&d)
	if hotkeyName != "" {
		hotkeyVK.Store(uint32(nameToVK(hotkeyName)))
	}

	go func() {
		runtime.LockOSThread() // 钩子必须安装在拥有消息循环的线程
		installHooks()
		runMessageLoop()
	}()

	// 给钩子线程安装时间
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		ok := kbdHookHandle.Load() != 0
		hotkey := uint16(hotkeyVK.Load())
		if ok {
			if hotkey != 0 {
				logf("🎹 热键: [%s]", hotkeyName)
			}
			logf("🖱️ 鼠标左键监测已启用")
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	logf("⚠️ 热键监听不可用，无法使用电脑介入/F9 清空功能")
}

func installHooks() {
	kbdCallback = syscall.NewCallback(func(nCode int32, wParam, lParam uintptr) uintptr {
		return keyboardHookProc(nCode, wParam, lParam)
	})
	mouseCallback = syscall.NewCallback(func(nCode int32, wParam, lParam uintptr) uintptr {
		return mouseHookProc(nCode, wParam, lParam)
	})

	// 先注册回调地址，再装钩子：保证回调首次触发时回调函数已可读。
	hKbd, _, _ := procSetWindowsHookExW.Call(whKeyboardLL, kbdCallback, 0, 0)
	hMouse, _, _ := procSetWindowsHookExW.Call(whMouseLL, mouseCallback, 0, 0)

	kbdHookHandle.Store(hKbd)
	mouseHookHandle.Store(hMouse)
}

// keyboardHookProc 返回值恒等于 CallNextHookEx 的结果——绝不吞键。
// 用命名返回值 + recover 后重新传链：若回调内 panic，未命名返回值会变成 0，
// 而 LL 钩子返回 0 的含义正是“丢弃该按键”。
func keyboardHookProc(nCode int32, wParam, lParam uintptr) (ret uintptr) {
	defer func() {
		if recover() != nil {
			ret = callNext(kbdHookHandle.Load(), nCode, wParam, lParam)
		}
	}()
	const hcAction = 0
	if nCode == hcAction && wParam == wmKeydown {
		s := (*kbdLLHOOKSTRUCT)(ptrFromUintptr(lParam))
		if s.ExtraInfo == miaoDiExtraInfo {
			// 自家 SendInput 注入事件：既不触发电脑介入 rebase，也不触发 F9 热键
			return callNext(kbdHookHandle.Load(), nCode, wParam, lParam)
		}
		vk := uint16(s.VkCode)
		hotkey := uint16(hotkeyVK.Load())
		deps := hookDeps.Load()

		if hotkey != 0 && vk == hotkey {
			if deps != nil && deps.OnHotkey != nil {
				deps.OnHotkey()
			}
			return callNext(kbdHookHandle.Load(), nCode, wParam, lParam)
		}
		if isComputerKeyDown(s) && deps != nil && deps.DetectEnabled != nil && deps.DetectEnabled() {
			if deps.OnComputerInput != nil {
				deps.OnComputerInput()
			}
		}
	}
	return callNext(kbdHookHandle.Load(), nCode, wParam, lParam)
}

// isComputerKeyDown 判断一次按键按下是否属于“用户在电脑键盘上手动输入”。
// 自家带 miaoDiExtraInfo 标记的注入事件一律不算，避免删尾重打时把自己当成用户改字。
func isComputerKeyDown(s *kbdLLHOOKSTRUCT) bool {
	if s == nil || s.ExtraInfo == miaoDiExtraInfo {
		return false
	}
	vk := uint16(s.VkCode)
	return !ignoredVKs[vk] && !IsTyping()
}

// mouseHookProc 同键盘钩子：恒传链。
func mouseHookProc(nCode int32, wParam, lParam uintptr) (ret uintptr) {
	defer func() {
		if recover() != nil {
			ret = callNext(mouseHookHandle.Load(), nCode, wParam, lParam)
		}
	}()
	const hcAction = 0
	if nCode == hcAction && wParam == wmLButtonDown {
		deps := hookDeps.Load()
		if !IsTyping() && deps != nil && deps.DetectEnabled != nil && deps.DetectEnabled() {
			if deps.OnComputerInput != nil {
				deps.OnComputerInput()
			}
		}
	}
	return callNext(mouseHookHandle.Load(), nCode, wParam, lParam)
}

func callNext(handle uintptr, nCode int32, wParam, lParam uintptr) uintptr {
	r, _, _ := procCallNextHookEx.Call(handle, uintptr(nCode), wParam, lParam)
	return r
}

type msgStruct struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      struct{ X, Y int32 }
	_       uint32 // 对齐 padding
}

func runMessageLoop() {
	var msg msgStruct
	for {
		r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(r) <= 0 {
			return // WM_QUIT 或错误
		}
	}
}
