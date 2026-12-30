package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
)

func TestAccessAddrFromIPs(t *testing.T) {
	if got := accessAddrFromIPs(nil, 5000); got != "" {
		t.Fatalf("空列表应返回空串，实际 %q", got)
	}
	if got := accessAddrFromIPs([]string{}, 5000); got != "" {
		t.Fatalf("空切片应返回空串，实际 %q", got)
	}
	if got := accessAddrFromIPs([]string{"192.168.1.10", "10.0.0.5"}, 5199); got != "http://192.168.1.10:5199" {
		t.Fatalf("应取首个地址拼端口，实际 %q", got)
	}
}

func TestShouldStartTray(t *testing.T) {
	// 与 CATDB_NO_BROWSER 一致：变量非空即禁用（README 约定写 CATDB_NO_TRAY=1）
	m := map[string]string{"CATDB_NO_TRAY": "1"}
	getenv := func(k string) string { return m[k] }
	if shouldStartTray(getenv) {
		t.Fatal("CATDB_NO_TRAY=1 时不应启动托盘")
	}
	m["CATDB_NO_TRAY"] = ""
	if !shouldStartTray(getenv) {
		t.Fatal("未设置 CATDB_NO_TRAY（空串）时应正常启动托盘")
	}
	m["CATDB_NO_TRAY"] = "true"
	if shouldStartTray(getenv) {
		t.Fatal("CATDB_NO_TRAY 非空值时与 CATDB_NO_BROWSER 约定一致禁用托盘")
	}
}

// 第二次启动时按 /__status 的 JSON 特征找到已运行实例的控制页地址。
func TestFindRunningControlURL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/__status" {
			http.NotFound(w, r)
			return
		}
		u, _ := url.Parse("http://" + r.Host)
		p, _ := strconv.Atoi(u.Port())
		_ = json.NewEncoder(w).Encode(map[string]any{
			"port": p, "auth_enabled": true, "clients": 0, "address": "",
		})
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())

	got := findRunningControlURL(port, 3)
	want := fmt.Sprintf("http://127.0.0.1:%d/__page", port)
	if got != want {
		t.Fatalf("findRunningControlURL = %q，期望 %q", got, want)
	}

	// 非喵递响应（普通网页/JSON 缺字段）不能被误认
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"hello":"world"}`))
	}))
	defer other.Close()
	u2, _ := url.Parse(other.URL)
	port2, _ := strconv.Atoi(u2.Port())
	if got := findRunningControlURL(port2, 1); got != "" {
		t.Fatalf("非喵递服务被误认: %q", got)
	}
}
