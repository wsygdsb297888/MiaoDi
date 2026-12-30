package server

import (
	"errors"
	"sync"
	"testing"
	"time"
)

// fakeConnWithBlockedWrite 构造一个 writeFn 测试连接：写到指定 msgType 时发出已进入信号并阻塞到 release。
func fakeConnWithBlockedWrite(t *testing.T, deps *Deps, msgType string) (entered <-chan struct{}, release func()) {
	t.Helper()
	enteredCh := make(chan struct{})
	releaseCh := make(chan struct{})
	var once sync.Once
	fc := &connState{
		writeFn: func(v any) error {
			if m, ok := v.(map[string]any); ok && m["type"] == msgType {
				once.Do(func() { close(enteredCh) })
				<-releaseCh
			}
			return nil
		},
	}
	deps.Mu.Lock()
	deps.Connected[fc] = struct{}{}
	deps.Mu.Unlock()

	var relOnce sync.Once
	releaseFn := func() { relOnce.Do(func() { close(releaseCh) }) }
	t.Cleanup(func() {
		releaseFn() // 保证任何失败路径都不死锁
		deps.Mu.Lock()
		delete(deps.Connected, fc)
		deps.Mu.Unlock()
	})
	return enteredCh, releaseFn
}

// TestReviewResetAndBroadcastBlocksConcurrentDiff
// 契约：复位基线与向手机送达 clear_with_blur 必须对新到达的 diff 保持原子有序，
// 否则手机还没收到 clear 就发来的新文字会在服务端落成基线，随后被迟到的 clear 抹掉对齐关系、再下一次退格误删电脑字。
func TestReviewResetAndBroadcastBlocksConcurrentDiff(t *testing.T) {
	srv, deps := newTestServer(t, false)
	_ = srv
	entered, release := fakeConnWithBlockedWrite(t, deps, "clear_with_blur")

	deps.Engine.SetBaseline("旧内容")
	resetDone := make(chan struct{})
	go func() { deps.ResetAndBroadcast(); close(resetDone) }()

	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("ResetAndBroadcast 未进入广播写入")
	}
	// 此刻服务端基线已被清空，而 clear_with_blur 尚未写到客户端 socket
	if got := deps.Engine.Baseline(); got != "" {
		t.Fatalf("广播阻塞期间基线非空: %q", got)
	}

	diffDone := make(chan struct{})
	go func() {
		handleDiff(deps, func(any) error { return nil }, "抢占新句")
		close(diffDone)
	}()

	var earlyFinished bool
	select {
	case <-diffDone:
		earlyFinished = true
	case <-time.After(150 * time.Millisecond):
	}
	earlyBaseline := deps.Engine.Baseline()

	release()
	select {
	case <-resetDone:
	case <-time.After(2 * time.Second):
		t.Fatal("ResetAndBroadcast 放行后未完成（疑似死锁）")
	}
	select {
	case <-diffDone:
	case <-time.After(2 * time.Second):
		t.Fatal("handleDiff 放行后未完成（疑似死锁）")
	}

	if earlyFinished || earlyBaseline != "" {
		t.Fatalf("明确缺陷复现：clear_with_blur 尚未送达手机，新 diff 已改写基线并打入电脑（基线=%q）。手机随后收到 clear 清空 lastSentText，下一次 diff 会把服务端基线退格删掉", earlyBaseline)
	}
	if got := deps.Engine.Baseline(); got != "抢占新句" {
		t.Fatalf("放行后新 diff 未正常生效，基线=%q，期望 %q", got, "抢占新句")
	}
}

// TestReviewNotifyComputerInputBlocksConcurrentDiff 同上，验证电脑介入 rebase 路径。
func TestReviewNotifyComputerInputBlocksConcurrentDiff(t *testing.T) {
	srv, deps := newTestServer(t, false)
	_ = srv
	entered, release := fakeConnWithBlockedWrite(t, deps, "rebase")

	deps.Engine.SetBaseline("手机原句")
	deps.NotifyComputerInput()

	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("NotifyComputerInput 未进入 rebase 广播")
	}
	if got := deps.Engine.Baseline(); got != "" {
		t.Fatalf("ComputerIntervened 后基线应已清空，实得 %q", got)
	}

	diffDone := make(chan struct{})
	go func() {
		handleDiff(deps, func(any) error { return nil }, "介入后插话")
		close(diffDone)
	}()

	var earlyFinished bool
	select {
	case <-diffDone:
		earlyFinished = true
	case <-time.After(150 * time.Millisecond):
	}
	earlyBaseline := deps.Engine.Baseline()

	release()
	select {
	case <-diffDone:
	case <-time.After(2 * time.Second):
		t.Fatal("handleDiff 放行后未完成（疑似死锁）")
	}

	if earlyFinished || earlyBaseline != "" {
		t.Fatalf("明确缺陷复现：rebase 尚未送达手机，新 diff 已写入基线（基线=%q）；手机后收到 rebase 把 ignoreLength 设为全文长导致后续误删电脑文字", earlyBaseline)
	}
	if got := deps.Engine.Baseline(); got != "介入后插话" {
		t.Fatalf("放行后基线=%q，期望 %q", got, "介入后插话")
	}
}

// TestReviewUndoNotFoundKeepsBaselineAndAcks 验证服务端撤回响应契约：
// - 不在基线中的文本：found=false、不改基线、回复带 found=false 的 undo_partial；
// - 尾部块：执行退格后通过队列 ack 回复 undo_done（保证排在先前 diff 的 synced 之后）。
func TestReviewUndoNotFoundKeepsBaselineAndAcks(t *testing.T) {
	srv, deps := newTestServer(t, false)
	ws, _ := dial(t, srv, "")
	defer ws.Close()

	wsSend(t, ws, map[string]any{"type": "diff", "newText": "新句"})
	recvUntil(t, ws, "synced")

	wsSend(t, ws, map[string]any{"type": "undo", "text": "旧段"})
	msg := recvUntil(t, ws, "undo_partial")
	if found, ok := msg["found"].(bool); !ok || found {
		t.Fatalf("不在基线中的撤回应回复 found=false，实得 %v", msg)
	}
	if deps.Engine.Baseline() != "新句" {
		t.Fatalf("基线不应改变，实得 %q", deps.Engine.Baseline())
	}
	if _, backs := snapshotInput(); len(backs) != 0 {
		t.Fatalf("不应产生退格，实得 %v", backs)
	}

	wsSend(t, ws, map[string]any{"type": "undo", "text": "新句"})
	doneMsg := recvUntil(t, ws, "undo_done")
	if found, _ := doneMsg["found"].(bool); !found || doneMsg["text"] != "" {
		t.Fatalf("尾部撤回确认消息字段不符: %v", doneMsg)
	}
}

// TestReviewBroadcastErrorStillUnlocks 对称清理验证：广播写连接失败返回错误时，
// inputMu 与 computerPending 都必须被正确释放，不能卡死后续输入或永久屏蔽电脑介入检测。
func TestReviewBroadcastErrorStillUnlocks(t *testing.T) {
	_, deps := newTestServer(t, false)
	errFake := errors.New("模拟断网写失败")
	enteredCh := make(chan struct{})
	fc := &connState{
		writeFn: func(v any) error {
			select {
			case <-enteredCh:
			default:
				close(enteredCh)
			}
			return errFake
		},
	}
	deps.Mu.Lock()
	deps.Connected[fc] = struct{}{}
	deps.Mu.Unlock()
	t.Cleanup(func() {
		deps.Mu.Lock()
		delete(deps.Connected, fc)
		deps.Mu.Unlock()
	})

	// 1) ResetAndBroadcast 内部对写失败是忽略的，但必须正常返回且放开 inputMu
	deps.ResetAndBroadcast()
	done := make(chan struct{})
	go func() {
		handleDiff(deps, func(any) error { return nil }, "恢复后输入")
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("ResetAndBroadcast 写失败后 inputMu 未释放，handleDiff 卡死")
	}

	// 2) NotifyComputerInput：先确保电脑介入 goroutine 已进入写失败分支
	deps.Engine.SetBaseline("介入基线")
	entered2 := make(chan struct{})
	fc2 := &connState{
		writeFn: func(v any) error {
			if m, ok := v.(map[string]any); ok && m["type"] == "rebase" {
				select {
				case <-entered2:
				default:
					close(entered2)
				}
			}
			return errFake
		},
	}
	deps.Mu.Lock()
	deps.Connected[fc2] = struct{}{}
	deps.Mu.Unlock()
	defer func() {
		deps.Mu.Lock()
		delete(deps.Connected, fc2)
		deps.Mu.Unlock()
	}()

	deps.NotifyComputerInput()
	select {
	case <-entered2:
	case <-time.After(2 * time.Second):
		t.Fatal("未进入 rebase 写失败分支")
	}
	// 等待 computerPending 复位（defer Store(false) 必须在广播结束后才执行到）
	deadline := time.Now().Add(2 * time.Second)
	for deps.computerPending.Load() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if deps.computerPending.Load() {
		t.Fatal("rebase 广播写失败后 computerPending 未复位（后续电脑介入将被永久忽略）")
	}
}
