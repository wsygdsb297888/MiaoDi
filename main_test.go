package main

import "testing"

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
