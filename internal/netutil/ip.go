// Package netutil 工具：局域网 IP 获取。
package netutil

import (
	"net"
	"sort"
	"strings"
	"sync"
	"time"
)

// 网卡枚举缓存。
//
// 实测 Windows 上 net.Interfaces() + 逐网卡 Addrs() 一次约 45-75ms、分配 85KB；
// 控制页每 3s 轮询 /__status 都会调用 LocalIPs()，不缓存会持续占用约 1.5% 单核
// 并制造大量垃圾。局域网地址变化频率极低，因此缓存 30s；无可用地址时只缓存 3s，
// 方便刚连上 Wi-Fi 后尽快识别出来。
const (
	ipCacheTTL      = 30 * time.Second
	ipEmptyCacheTTL = 3 * time.Second
)

var (
	ipCacheMu  sync.Mutex
	ipCacheAt  time.Time
	ipCacheVal []string
)

// InvalidateCache 使网卡地址缓存立即失效（手动刷新二维码时调用，尽快反映网络变化）。
func InvalidateCache() {
	ipCacheMu.Lock()
	ipCacheAt = time.Time{}
	ipCacheMu.Unlock()
}

// LocalIPs 返回本机所有可用于局域网访问的 IPv4 地址，按"最可能可用"排序。
//
// 为什么返回列表而不是单个地址：多网卡机器（有线 + Wi-Fi + 虚拟机网卡 + VPN）
// 只有一个地址真正对手机可达，猜错就扫不出码。控制页会全部展示，用户可自行选择。
//
// 排序规则：真实私网网段优先，其次是虚拟网卡（VMware/VirtualBox/Hyper-V/常见 VPN），
// 最后是其它地址。回环地址永不返回——手机访问不到 127.0.0.1。
//
// 结果带缓存（见 ipCacheTTL），返回副本，调用方可安全修改。
func LocalIPs() []string {
	ipCacheMu.Lock()
	defer ipCacheMu.Unlock()
	now := time.Now()
	if !ipCacheAt.IsZero() {
		ttl := ipCacheTTL
		if len(ipCacheVal) == 0 {
			ttl = ipEmptyCacheTTL
		}
		if now.Sub(ipCacheAt) < ttl {
			return append([]string(nil), ipCacheVal...)
		}
	}
	ips := enumerateLocalIPs()
	ipCacheVal = ips
	ipCacheAt = now
	return append([]string(nil), ips...)
}

// enumerateLocalIPs 实际枚举网卡地址（不做缓存）。
func enumerateLocalIPs() []string {
	type cand struct {
		ip    string
		score int // 越小越优先
	}
	var cands []cand

	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}

	seen := map[string]bool{}
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 {
			continue // 未启用的网卡（如断开的 VPN 适配器）
		}
		ifaceAddrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		for _, a := range ifaceAddrs {
			ipnet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip4 := ipnet.IP.To4()
			if ip4 == nil || ip4.IsLoopback() {
				continue
			}
			s := ip4.String()
			if seen[s] {
				continue
			}
			seen[s] = true
			cands = append(cands, cand{ip: s, score: scoreIP(ip4, ifc.Name)})
		}
	}

	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].score != cands[j].score {
			return cands[i].score < cands[j].score
		}
		return cands[i].ip < cands[j].ip
	})

	out := make([]string, 0, len(cands))
	for _, c := range cands {
		out = append(out, c.ip)
	}
	return out
}

// LocalIP 返回最可能可用的局域网 IPv4 地址。
// 无可用地址时返回空字符串——调用方必须处理，不能再回落 127.0.0.1
// （那会生成一个手机永远扫不通的二维码）。
func LocalIP() string {
	if ips := LocalIPs(); len(ips) > 0 {
		return ips[0]
	}
	return ""
}

// virtualHints 常见虚拟网卡/隧道接口名关键字（小写比较）。
// 这些地址通常只在本机内部可达，手机连不上，因此排到后面。
var virtualHints = []string{
	"vmware", "virtualbox", "vbox", "hyper-v", "vethernet",
	"tap", "tun", "wintun", "wireguard", "openvpn", "zerotier", "tailscale",
	"loopback", "docker", "br-", "veth",
}

// scoreIP 给地址打分（越小越优先）。
func scoreIP(ip net.IP, iface string) int {
	name := strings.ToLower(iface)
	isVirtual := false
	for _, h := range virtualHints {
		if strings.Contains(name, h) {
			isVirtual = true
			break
		}
	}
	switch {
	case isVirtual:
		return 3
	case isPrivate(ip):
		return 0 // 192.168 / 10 / 172.16-31：家用与办公网的标准网段
	case isLinkLocal(ip):
		return 4 // 169.254.x：通常是没拿到 DHCP，几乎肯定不可用
	default:
		return 2 // 公网地址或其它，可能是 NAT 后的非常规网段
	}
}

// isPrivate 判断 RFC1918 私网地址。
func isPrivate(ip net.IP) bool {
	v4 := ip.To4()
	if v4 == nil {
		return false
	}
	return v4[0] == 192 && v4[1] == 168 ||
		v4[0] == 10 ||
		(v4[0] == 172 && v4[1] >= 16 && v4[1] <= 31)
}

// isLinkLocal 判断 169.254.0.0/16 链路本地地址。
func isLinkLocal(ip net.IP) bool {
	v4 := ip.To4()
	return v4 != nil && v4[0] == 169 && v4[1] == 254
}
