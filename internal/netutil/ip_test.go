package netutil

import (
	"net"
	"testing"
)

func TestIsPrivate(t *testing.T) {
	cases := map[string]bool{
		"192.168.1.10":  true,
		"10.0.0.5":      true,
		"172.16.3.4":    true,
		"172.31.255.1":  true,
		"172.15.0.1":    false, // 172.15 不在 16-31 区间
		"172.32.0.1":    false,
		"8.8.8.8":       false,
		"127.0.0.1":     false,
		"169.254.10.20": false,
	}
	for ip, want := range cases {
		if got := isPrivate(net.ParseIP(ip)); got != want {
			t.Errorf("isPrivate(%s) = %v，期望 %v", ip, got, want)
		}
	}
}

func TestIsLinkLocal(t *testing.T) {
	if !isLinkLocal(net.ParseIP("169.254.1.1")) {
		t.Error("169.254.1.1 应判定为链路本地")
	}
	if isLinkLocal(net.ParseIP("192.168.1.1")) {
		t.Error("192.168.1.1 不应判定为链路本地")
	}
}

// 打分必须保证：真实私网 < 虚拟网卡 < 链路本地。
func TestScoreIPOrdering(t *testing.T) {
	real := scoreIP(net.ParseIP("192.168.1.10"), "Wi-Fi")
	virtual := scoreIP(net.ParseIP("192.168.56.1"), "VMware Network Adapter VMnet8")
	linkLocal := scoreIP(net.ParseIP("169.254.1.1"), "Ethernet")

	if !(real < virtual) {
		t.Errorf("真实网卡(%d)应优于虚拟网卡(%d)", real, virtual)
	}
	if !(virtual < linkLocal) {
		t.Errorf("虚拟网卡(%d)应优于链路本地(%d)", virtual, linkLocal)
	}
}

func TestScoreIPVirtualHints(t *testing.T) {
	names := []string{
		"VMware Network Adapter VMnet8",
		"VirtualBox Host-Only Network",
		"vEthernet (WSL)",
		"Tailscale",
		"WireGuard Tunnel",
		"docker0",
	}
	real := scoreIP(net.ParseIP("192.168.1.10"), "Wi-Fi")
	for _, n := range names {
		if got := scoreIP(net.ParseIP("192.168.1.10"), n); got <= real {
			t.Errorf("接口 %q 应被判为虚拟网卡（得分 %d 应 > %d）", n, got, real)
		}
	}
}

// LocalIPs 绝不能返回回环地址（手机访问不到）。
func TestLocalIPsExcludesLoopback(t *testing.T) {
	for _, ip := range LocalIPs() {
		parsed := net.ParseIP(ip)
		if parsed == nil {
			t.Errorf("返回了非法 IP: %q", ip)
			continue
		}
		if parsed.IsLoopback() {
			t.Errorf("不应返回回环地址: %q", ip)
		}
	}
}

// 无可用地址时 LocalIP 必须返回空串，而不是 127.0.0.1。
// （本机通常有网络，此处只校验"有地址时不含回环"这一半，空值分支由代码审查保证。）
func TestLocalIPNotLoopback(t *testing.T) {
	ip := LocalIP()
	if ip == "127.0.0.1" {
		t.Fatal("LocalIP 不应回落到 127.0.0.1")
	}
	if ip != "" && net.ParseIP(ip) == nil {
		t.Fatalf("LocalIP 返回非法地址: %q", ip)
	}
}
