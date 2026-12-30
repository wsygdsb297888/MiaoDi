package server

import (
	"bufio"
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
)

// 控制页 SSE 必须在 InvalidateQR 后立即收到 update 事件（托盘刷新二维码/验证码
// 不用再等 3 秒轮询）。
func TestStatusEventsPushOnInvalidateQR(t *testing.T) {
	srv, deps := newTestServer(t, true)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", srv.URL+"/__events", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/__events 状态码 = %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("/__events Content-Type = %q", ct)
	}

	lines := make(chan string, 32)
	go func() {
		defer close(lines)
		rd := bufio.NewReader(resp.Body)
		for {
			line, err := rd.ReadString('\n')
			if err != nil {
				return
			}
			lines <- strings.TrimRight(line, "\r\n")
		}
	}()

	waitLine := func(want string) {
		t.Helper()
		deadline := time.After(2 * time.Second)
		for {
			select {
			case line, ok := <-lines:
				if !ok {
					t.Fatalf("SSE 流提前结束，未等到 %q", want)
				}
				if line == want {
					return
				}
			case <-deadline:
				t.Fatalf("SSE 在 2s 内未收到 %q", want)
			}
		}
	}

	waitLine(": connected")
	go deps.InvalidateQR()
	waitLine("event: update")
}

// 刷新二维码必须让旧二维码 Token 失效，但不应踢掉已连接的手机。
func TestInvalidateQRRevokesUnusedTokens(t *testing.T) {
	_, deps := newTestServer(t, true)
	deps.InvalidateQR()

	oldTok := deps.Auth.IssueQRToken()
	// 控制页换一张：使刚签出的未使用 token 作废
	deps.InvalidateQR()
	if wsTok := deps.Auth.ConsumeQRToken(oldTok); wsTok != "" {
		t.Fatal("刷新二维码后旧二维码 token 仍可用，存在绕开刷新机制的风险")
	}
}

// CloseAllConnections 必须立即断开现有连接，让刷新验证码后旧设备无法继续打字。
func TestCloseAllConnections(t *testing.T) {
	srv, deps := newTestServer(t, false)
	ws, _ := dial(t, srv, "")
	defer ws.Close()
	recvUntil(t, ws, "baseline")

	deps.CloseAllConnections()

	_ = ws.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, _, err := ws.ReadMessage(); err == nil {
		t.Fatal("CloseAllConnections 后旧连接仍能正常收发")
	}

	deadline := time.Now().Add(1 * time.Second)
	for time.Now().Before(deadline) {
		deps.Mu.Lock()
		n := len(deps.Connected)
		deps.Mu.Unlock()
		if n == 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("连接关闭后未从 Connected 移除")
}

// 无变化 diff 不应往输入队列里塞空操作。
func TestNoopDiffDoesNotQueueInput(t *testing.T) {
	srv, _ := newTestServer(t, false)
	ws, _ := dial(t, srv, "")
	defer ws.Close()

	wsSend(t, ws, map[string]any{"type": "diff", "newText": ""})
	// 紧跟着发一条真实输入，若空 diff 占了队列位置，真实输入依然应只收到一次 ack
	wsSend(t, ws, map[string]any{"type": "diff", "newText": "喵"})
	recvUntil(t, ws, "synced")
}

// 安全头与静态资源 MIME：带 X-Content-Type-Options: nosniff，PNG 按 image/png 返回。
func TestStaticSecurityHeaders(t *testing.T) {
	srv, _ := newTestServer(t, false)
	client := srv.Client()

	resp, err := client.Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if got := resp.Header.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("首页缺少 nosniff 头，实际 %q", got)
	}

	resp, err = client.Get(srv.URL + "/icons/icon-192.png")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("icon-192.png 状态码 = %d", resp.StatusCode)
	}
	if got := resp.Header.Get("Content-Type"); got != "image/png" {
		t.Errorf("icon-192.png Content-Type = %q", got)
	}

	resp2, err := client.Get(srv.URL + "/sprites/cat-walk.png")
	if err != nil {
		t.Fatal(err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("cat-walk.png 状态码 = %d", resp2.StatusCode)
	}
	if got := resp2.Header.Get("Content-Type"); got != "image/png" {
		t.Errorf("cat-walk.png Content-Type = %q", got)
	}
}
