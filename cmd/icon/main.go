// 喵递图标生成器（像素风）：纯代码逐像素绘制小猫抱信封，整数倍放大保证像素锐利。
//
// 产出：
//
//	internal/webfs/web/icons/icon-512.png / icon-192.png   (PWA，索引色 PNG，极小)
//	internal/tray/icon.ico                                 (托盘，多尺寸 BMP/PNG 混合)
//	dist/icon-preview.png                                  (各尺寸预览合成图)
//
// 之后用 akavel/rsrc 把 icon.ico 嵌入 rsrc.syso。
// 运行：go run ./cmd/icon
package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
)

// 调色板：复古奶油橘猫 + 红围巾铃铛 + 深蓝夜空底
var (
	cBG     = color.RGBA{0x23, 0x29, 0x46, 0xFF} // 深靛蓝底
	cBorder = color.RGBA{0x5C, 0x6B, 0xC0, 0xFF} // 像素边框蓝紫
	cK      = color.RGBA{0x33, 0x24, 0x2B, 0xFF} // 深可可描边
	cW      = color.RGBA{0xFF, 0xF6, 0xE5, 0xFF} // 奶油白毛
	cO      = color.RGBA{0xF4, 0xA2, 0x61, 0xFF} // 橘猫斑纹
	cP      = color.RGBA{0xF2, 0x84, 0x82, 0xFF} // 耳朵粉/腮红
	cR      = color.RGBA{0xE6, 0x39, 0x46, 0xFF} // 围巾红/火漆印
	cY      = color.RGBA{0xFF, 0xD1, 0x66, 0xFF} // 铃铛金
	cE      = color.RGBA{0xFF, 0xFF, 0xFF, 0xFF} // 信封亮白
	cS      = color.RGBA{0xC9, 0xD6, 0xE8, 0xFF} // 信封折线灰蓝
)

type canvas struct {
	img *image.RGBA
}

func newCanvas(n int) *canvas {
	c := &canvas{img: image.NewRGBA(image.Rect(0, 0, n, n))}
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			c.img.SetRGBA(x, y, cBG)
		}
	}
	return c
}

func (c *canvas) px(x, y int, col color.RGBA) {
	if x >= 0 && x < c.img.Bounds().Dx() && y >= 0 && y < c.img.Bounds().Dy() {
		c.img.SetRGBA(x, y, col)
	}
}

// rect 绘制闭区间矩形 [x0,x1]×[y0,y1]
func (c *canvas) rect(x0, y0, x1, y1 int, col color.RGBA) {
	for y := y0; y <= y1; y++ {
		for x := x0; x <= x1; x++ {
			c.px(x, y, col)
		}
	}
}

// outlineRect 绘制矩形外描边
func (c *canvas) outlineRect(x0, y0, x1, y1 int, col color.RGBA) {
	for x := x0; x <= x1; x++ {
		c.px(x, y0, col)
		c.px(x, y1, col)
	}
	for y := y0; y <= y1; y++ {
		c.px(x0, y, col)
		c.px(x1, y, col)
	}
}

// ellipse 以 (cx,cy) 为中心、rx/ry 为半径画实心椭圆（可选 1 像素描边）
func (c *canvas) ellipse(cx, cy, rx, ry int, fill, outline color.RGBA, hasOutline bool) {
	for y := cy - ry - 1; y <= cy+ry+1; y++ {
		for x := cx - rx - 1; x <= cx+rx+1; x++ {
			dx := float64(x-cx) / float64(rx)
			dy := float64(y-cy) / float64(ry)
			d := dx*dx + dy*dy
			if hasOutline {
				innerX := float64(x-cx) / float64(rx-1)
				innerY := float64(y-cy) / float64(ry-1)
				if d <= 1.0 && (innerX*innerX+innerY*innerY > 1.0 || rx <= 1 || ry <= 1) {
					c.px(x, y, outline)
				} else if innerX*innerX+innerY*innerY <= 1.0 {
					c.px(x, y, fill)
				}
			} else if d <= 1.0 {
				c.px(x, y, fill)
			}
		}
	}
}

// tri 画实心三角形（用于耳朵）
func (c *canvas) tri(x0, y0, x1, y1, x2, y2 int, col color.RGBA) {
	minX, maxX := min3(x0, x1, x2), max3(x0, x1, x2)
	minY, maxY := min3(y0, y1, y2), max3(y0, y1, y2)
	area := func(ax, ay, bx, by, cx2, cy2 int) int {
		return (bx-ax)*(cy2-ay) - (by-ay)*(cx2-ax)
	}
	for y := minY; y <= maxY; y++ {
		for x := minX; x <= maxX; x++ {
			a1 := area(x0, y0, x1, y1, x, y)
			a2 := area(x1, y1, x2, y2, x, y)
			a3 := area(x2, y2, x0, y0, x, y)
			if (a1 >= 0 && a2 >= 0 && a3 >= 0) || (a1 <= 0 && a2 <= 0 && a3 <= 0) {
				c.px(x, y, col)
			}
		}
	}
}

func min3(a, b, c int) int {
	if a < b {
		if a < c {
			return a
		}
		return c
	}
	if b < c {
		return b
	}
	return c
}

func max3(a, b, c int) int {
	if a > b {
		if a > c {
			return a
		}
		return c
	}
	if b > c {
		return b
	}
	return c
}

// line Bresenham 画线
func (c *canvas) line(x0, y0, x1, y1 int, col color.RGBA) {
	dx := abs(x1 - x0)
	sx := -1
	if x0 < x1 {
		sx = 1
	}
	dy := -abs(y1 - y0)
	sy := -1
	if y0 < y1 {
		sy = 1
	}
	err := dx + dy
	for {
		c.px(x0, y0, col)
		if x0 == x1 && y0 == y1 {
			break
		}
		e2 := 2 * err
		if e2 >= dy {
			err += dy
			x0 += sx
		}
		if e2 <= dx {
			err += dx
			y0 += sy
		}
	}
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// pixelBorder 外圈 1px 亮蓝紫像素框线
func (c *canvas) pixelBorder(n int) {
	c.outlineRect(0, 0, n-1, n-1, cBorder)
}

// render32 32×32 像素主形象：奶油猫戴红围巾金铃铛，抱一封火漆信封
func render32() *image.RGBA {
	c := newCanvas(32)
	c.pixelBorder(32)

	// 1. 身体
	c.ellipse(16, 28, 9, 5, cW, cK, true)

	// 2. 耳朵（先画在底层，耳尖足够高，不会被头盖住）
	c.tri(8, 1, 2, 12, 13, 11, cK)
	c.tri(23, 1, 18, 11, 29, 12, cK)
	c.tri(8, 3, 4, 10, 11, 9, cW)
	c.tri(23, 3, 20, 9, 27, 10, cW)
	c.tri(8, 5, 6, 9, 9, 9, cP)
	c.tri(23, 5, 22, 9, 25, 9, cP)

	// 3. 圆头（中心下移，给耳朵留出空间）
	c.ellipse(16, 14, 11, 8, cW, cK, true)

	// 4. 橘色刘海斑（额头左侧一小块，不遮耳尖）
	c.rect(11, 7, 14, 8, cO)
	c.px(11, 9, cO)
	c.px(13, 9, cO)

	// 5. 眼睛：2×2 豆豆眼
	c.rect(10, 13, 11, 14, cK)
	c.rect(20, 13, 21, 14, cK)
	// 腮红
	c.rect(7, 16, 9, 17, cP)
	c.rect(22, 16, 24, 17, cP)
	// 小鼻子 + ω 嘴
	c.px(15, 15, cP)
	c.px(16, 15, cP)
	c.px(14, 16, cK)
	c.px(17, 16, cK)

	// 6. 红围巾
	c.rect(7, 22, 24, 24, cK)
	c.rect(8, 23, 23, 23, cR)
	c.rect(20, 24, 23, 26, cR)

	// 7. 信封（抱在胸前）
	c.rect(9, 24, 22, 30, cE)
	c.outlineRect(9, 24, 22, 30, cK)
	c.line(10, 25, 16, 29, cS)
	c.line(21, 25, 15, 29, cS)
	c.rect(15, 26, 17, 28, cR)
	c.px(16, 27, cP)

	// 8. 两只小爪子扶在信封两侧
	c.ellipse(9, 28, 2, 2, cW, cK, true)
	c.ellipse(22, 28, 2, 2, cW, cK, true)

	return c.img
}

// render16 16×16 简化版：小尺寸托盘图标保留耳朵、豆眼、红围巾、信封，缩小后依然清楚
func render16() *image.RGBA {
	c := newCanvas(16)
	c.outlineRect(0, 0, 15, 15, cBorder)
	// 耳朵
	c.tri(4, 2, 2, 6, 6, 5, cK)
	c.tri(11, 2, 9, 5, 13, 6, cK)
	c.px(4, 3, cW)
	c.px(11, 3, cW)
	// 对称圆角像素头（x=2..13, y=3..12）
	c.rect(3, 3, 12, 12, cW)
	c.rect(2, 4, 13, 11, cW)
	for x := 4; x <= 11; x++ {
		c.px(x, 3, cK)
		c.px(x, 12, cK)
	}
	for y := 5; y <= 10; y++ {
		c.px(2, y, cK)
		c.px(13, y, cK)
	}
	c.px(3, 3, cK)
	c.px(12, 3, cK)
	c.px(2, 4, cK)
	c.px(13, 4, cK)
	c.px(2, 11, cK)
	c.px(13, 11, cK)
	// 橘刘海
	c.rect(5, 3, 7, 3, cO)
	// 眼睛 + 腮红
	c.px(5, 6, cK)
	c.px(10, 6, cK)
	c.px(4, 7, cP)
	c.px(11, 7, cP)
	// 围巾 + 信封
	c.rect(4, 10, 11, 11, cR)
	c.rect(4, 11, 11, 14, cE)
	c.outlineRect(4, 11, 11, 14, cK)
	c.line(5, 12, 7, 13, cS)
	c.line(10, 12, 8, 13, cS)
	c.px(7, 12, cR)
	c.px(8, 12, cR)
	return c.img
}

// scaleNearest 整数倍最近邻放大（像素不糊）
func scaleNearest(src *image.RGBA, scale int) *image.RGBA {
	b := src.Bounds()
	w, h := b.Dx()*scale, b.Dy()*scale
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			dst.SetRGBA(x, y, src.At(b.Min.X+x/scale, b.Min.Y+y/scale).(color.RGBA))
		}
	}
	return dst
}

// toPaletted 把有限颜色图无损转为调色板 PNG 输入（体积极小）
func toPaletted(src *image.RGBA) *image.Paletted {
	pal := color.Palette{}
	idxMap := map[color.RGBA]uint8{}
	for y := 0; y < src.Bounds().Dy(); y++ {
		for x := 0; x < src.Bounds().Dx(); x++ {
			rgba := src.RGBAAt(x, y)
			if _, ok := idxMap[rgba]; !ok {
				pal = append(pal, rgba)
				idxMap[rgba] = uint8(len(pal) - 1)
			}
		}
	}
	out := image.NewPaletted(src.Bounds(), pal)
	for y := 0; y < src.Bounds().Dy(); y++ {
		for x := 0; x < src.Bounds().Dx(); x++ {
			rgba := src.RGBAAt(x, y)
			out.SetColorIndex(x, y, idxMap[rgba])
		}
	}
	return out
}

func pngBytes(m image.Image) []byte {
	var buf bytes.Buffer
	_ = png.Encode(&buf, m)
	return buf.Bytes()
}

// bmpDIB32 生成 32bpp BGRA 位图 DIB（含双高信息头与全零 AND 掩码，供 ICO 小尺寸使用）
func bmpDIB32(img *image.RGBA) []byte {
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	andStride := ((w + 31) / 32) * 4
	pixelBytes := w * h * 4
	andBytes := andStride * h
	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.LittleEndian, uint32(40))
	_ = binary.Write(&buf, binary.LittleEndian, int32(w))
	_ = binary.Write(&buf, binary.LittleEndian, int32(h*2))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(32))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(pixelBytes+andBytes))
	_ = binary.Write(&buf, binary.LittleEndian, int32(0))
	_ = binary.Write(&buf, binary.LittleEndian, int32(0))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0))
	// BGRA 自底向上
	for y := h - 1; y >= 0; y-- {
		for x := 0; x < w; x++ {
			c := img.RGBAAt(x, y)
			buf.WriteByte(c.B)
			buf.WriteByte(c.G)
			buf.WriteByte(c.R)
			buf.WriteByte(c.A)
		}
	}
	buf.Write(make([]byte, andBytes))
	return buf.Bytes()
}

// writeICO 16/32/48/64 用 BMP DIB（兼容所有 ICO 加载器），256 用 PNG（省空间）
func writeICO(path string, imgs map[int]*image.RGBA, sizes []int) error {
	type entry struct {
		size int
		data []byte
	}
	var entries []entry
	for _, s := range sizes {
		img, ok := imgs[s]
		if !ok {
			continue
		}
		data := bmpDIB32(img)
		if s >= 256 {
			data = pngBytes(toPaletted(img))
		}
		entries = append(entries, entry{size: s, data: data})
	}

	out := bytes.NewBuffer(nil)
	_ = binary.Write(out, binary.LittleEndian, uint16(0))
	_ = binary.Write(out, binary.LittleEndian, uint16(1))
	_ = binary.Write(out, binary.LittleEndian, uint16(len(entries)))

	offset := uint32(6 + len(entries)*16)
	for _, e := range entries {
		w := byte(e.size)
		if e.size >= 256 {
			w = 0
		}
		out.WriteByte(w)
		out.WriteByte(w)
		out.WriteByte(0)
		out.WriteByte(0)
		_ = binary.Write(out, binary.LittleEndian, uint16(1))
		_ = binary.Write(out, binary.LittleEndian, uint16(32))
		_ = binary.Write(out, binary.LittleEndian, uint32(len(e.data)))
		_ = binary.Write(out, binary.LittleEndian, offset)
		offset += uint32(len(e.data))
	}
	for _, e := range entries {
		out.Write(e.data)
	}
	return os.WriteFile(path, out.Bytes(), 0644)
}

func main() {
	root, err := os.Getwd()
	if err != nil {
		panic("无法获取工作目录: " + err.Error())
	}
	iconsDir := filepath.Join(root, "internal", "webfs", "web", "icons")

	s16, s32 := render16(), render32()

	// 全部尺寸采用整数倍放大（48 用 16 的 3 倍，其余由 32 放大），像素永远方正锐利
	imgs := map[int]*image.RGBA{
		16:  scaleNearest(s16, 1),
		32:  scaleNearest(s32, 1),
		48:  scaleNearest(s16, 3),
		64:  scaleNearest(s32, 2),
		128: scaleNearest(s32, 4),
		192: scaleNearest(s32, 6),
		256: scaleNearest(s32, 8),
		512: scaleNearest(s32, 16),
	}

	for _, s := range []int{192, 512} {
		p := filepath.Join(iconsDir, fmt.Sprintf("icon-%d.png", s))
		f, err := os.Create(p)
		if err != nil {
			panic(err)
		}
		if err := png.Encode(f, toPaletted(imgs[s])); err != nil {
			f.Close()
			panic(err)
		}
		f.Close()
		fmt.Printf("  icon-%d.png\n", s)
	}

	icoPath := filepath.Join(root, "internal", "tray", "icon.ico")
	if err := writeICO(icoPath, imgs, []int{16, 32, 48, 64, 256}); err != nil {
		panic(err)
	}
	fmt.Println("  icon.ico (5 sizes, BMP+PNG)")

	// 合成一张预览图（横向并排 16/32/48/64/128/256），方便一眼检查
	prevSizes := []int{16, 32, 48, 64, 128, 256}
	w := 40
	for _, s := range prevSizes {
		w += s*2 + 20
	}
	prev := image.NewRGBA(image.Rect(0, 0, w, 600))
	for y := 0; y < 600; y++ {
		for x := 0; x < w; x++ {
			prev.SetRGBA(x, y, color.RGBA{0xF5, 0xF1, 0xE8, 0xFF})
		}
	}
	x := 20
	for _, s := range prevSizes {
		src := scaleNearest(imgs[s], 2)
		for yy := 0; yy < src.Bounds().Dy(); yy++ {
			for xx := 0; xx < src.Bounds().Dx(); xx++ {
				prev.SetRGBA(x+xx, 40+yy, src.RGBAAt(xx, yy))
			}
		}
		x += src.Bounds().Dx() + 20
	}
	pf, err := os.Create(filepath.Join(root, "dist", "icon-preview.png"))
	if err != nil {
		panic(err)
	}
	_ = png.Encode(pf, toPaletted(prev))
	pf.Close()
	fmt.Println("  icon-preview.png 已生成")
}
