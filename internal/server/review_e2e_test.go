package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"doumao/internal/auth"
	"doumao/internal/input"
)

// TestReviewFrontendE2E 真实浏览器 + 真实服务端 + 内存模拟电脑文本的最终回归测试。
// 默认跳过（避免日常 go test 拉起浏览器）；设 MIAODI_FE_E2E=1 显式执行。
// 环境变量 MIAODI_E2E_NODE / MIAODI_E2E_EDGE 可覆盖可执行文件路径。
func TestReviewFrontendE2E(t *testing.T) {
	if os.Getenv("MIAODI_FE_E2E") != "1" {
		t.Skip("设置 MIAODI_FE_E2E=1 才运行浏览器端到端回归测试")
	}
	node := os.Getenv("MIAODI_E2E_NODE")
	if node == "" {
		node = `C:\Users\abc\AppData\Local\Doubao\User Data\sandbox_runtime\bases\443d029cf52a32ab98529bf54f395ce1\node\node.exe`
	}
	edge := os.Getenv("MIAODI_E2E_EDGE")
	if edge == "" {
		edge = `C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`
	}
	if _, err := os.Stat(node); err != nil {
		t.Fatalf("找不到 node: %v", err)
	}
	if _, err := os.Stat(edge); err != nil {
		t.Fatalf("找不到 edge: %v", err)
	}

	// 构造虚拟电脑光标缓冲：TypeText 追加文本，SendBackspaces 删除末尾 rune。
	// 额外退格记到 overrunBackspaces（正常路径应为 0）。
	var mu sync.Mutex
	var simPC []rune
	slowText := ""
	slowDur := time.Duration(0)
	slowBusy := false

	deps := NewDeps(makeCfg(false), auth.NewFromMap(map[string]string{
		"auth_enabled": "false", "auth_code": "1234",
	}))

	input.SetTypeText(func(text string) {
		mu.Lock()
		sd := time.Duration(0)
		isSlow := false
		if text == slowText && slowDur > 0 {
			sd = slowDur
			slowBusy = true
			isSlow = true
		}
		mu.Unlock()

		if isSlow {
			time.Sleep(sd) // 仅测试桩模拟慢输入队列
			mu.Lock()
			slowBusy = false
			mu.Unlock()
		}

		mu.Lock()
		simPC = append(simPC, []rune(text)...)
		mu.Unlock()
	})
	input.SetSendBackspaces(func(count int) {
		mu.Lock()
		defer mu.Unlock()
		for i := 0; i < count; i++ {
			if len(simPC) > 0 {
				simPC = simPC[:len(simPC)-1]
			}
		}
	})
	t.Cleanup(func() { resetInputRecorder() })

	mux := http.NewServeMux()
	mux.HandleFunc("GET /__review/state", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		pc, busy := string(simPC), slowBusy
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"pc": pc, "baseline": deps.Engine.Baseline(), "slowBusy": busy,
		})
	})
	mux.HandleFunc("POST /__review/intervene", func(w http.ResponseWriter, r *http.Request) {
		// 等价于用户在电脑上单击鼠标定位光标（mouseHookProc 触发电脑介入，PC 文本不变化）
		deps.NotifyComputerInput()
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("POST /__review/reset", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		simPC = nil
		slowText = ""
		slowDur = 0
		mu.Unlock()
		deps.inputMu.Lock()
		deps.Engine.Reset()
		deps.inputMu.Unlock()
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("POST /__review/slow", func(w http.ResponseWriter, r *http.Request) {
		txt := r.URL.Query().Get("text")
		ms := 350
		mu.Lock()
		slowText = txt
		slowDur = time.Duration(ms) * time.Millisecond
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	})
	srv := httptest.NewServer(NewHandler(mux, deps))
	t.Cleanup(srv.Close)
	t.Cleanup(deps.Close)

	script, _ := filepath.Abs(filepath.Join("testdata", "review_frontend_e2e.mjs"))
	workDir := filepath.Join(os.TempDir(), "miaodi-review-e2e-profile")
	_ = os.RemoveAll(workDir)
	defer os.RemoveAll(workDir)

	cmd := exec.Command(node, script, srv.URL, edge, workDir)
	cmd.Env = append(os.Environ(), "GOEXPERIMENT=nojsonv2")
	// 同步流式输出到 go test 日志与 stdout，保证即使测试进程异常也能看到各子场景结果
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	err := cmd.Run()
	if err != nil {
		t.Fatalf("前端 E2E 回归未通过（包含真实 JS 运行结果）: %v", err)
	}
}
