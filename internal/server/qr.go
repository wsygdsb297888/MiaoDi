package server

import (
	"encoding/base64"
	"fmt"
	"strings"
	"time"

	"doumao/internal/qrmini"
)

// pongInterval 服务端主动心跳间隔（前端 30s ping，这里 25s 顺带保活读写两端）。
const pongInterval = 25 * time.Second

// defaultQRReuseTTL 二维码缓存时长上限（与 Python 版 token_ttl=300s 对齐）。
// 实际缓存时长取 min(本值, CATDB_TOKEN_TTL)，见 Deps.qrReuseTTL。
const defaultQRReuseTTL = 5 * time.Minute

// httpAddr 拼接访问地址。
func httpAddr(ip string, port int) string {
	return fmt.Sprintf("http://%s:%d", ip, port)
}

// qrSVG 生成二维码 SVG 文本。
//
// 为什么用 SVG 而不是 PNG：PNG 编码会把 compress/flate、compress/zlib、image/png
// 整条压缩与图像依赖链进主程序（约 120 KB 机器码）；SVG 只是纯文本矢量，
// 浏览器 <img> 原生支持放大不失真，且体积更小、生成更快。
func qrSVG(content string) (string, error) {
	q, err := qrmini.New(content, qrmini.Medium)
	if err != nil {
		return "", err
	}
	bmp := q.Bitmap() // 已包含 4 格静区
	n := len(bmp)
	var sb strings.Builder
	// 预留：每个模块按 2 字节估算（实际游程合并后更小）
	sb.Grow(256 + n*n*2)
	fmt.Fprintf(&sb, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" shape-rendering="crispEdges"><rect width="%d" height="%d" fill="#fff"/><path fill="#000" d="`, n, n, n, n)
	for y := 0; y < n; y++ {
		row := bmp[y]
		for x := 0; x < len(row); {
			if !row[x] {
				x++
				continue
			}
			start := x
			for x < len(row) && row[x] {
				x++
			}
			// 水平游程合并成一条矩形指令
			fmt.Fprintf(&sb, "M%d %dh%dv1h-%dz", start, y, x-start, x-start)
		}
	}
	sb.WriteString(`"/></svg>`)
	return sb.String(), nil
}

// qrSVGDataURL 生成可直接放进 <img src> 的 SVG data URL。
func qrSVGDataURL(content string) (string, error) {
	svg, err := qrSVG(content)
	if err != nil {
		return "", err
	}
	return "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(svg)), nil
}
