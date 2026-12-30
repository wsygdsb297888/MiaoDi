// Package webfs 前端静态资源内嵌（go:embed）。
// web/ 目录随二进制打包，exe 单文件分发。
package webfs

import (
	"embed"
	"io/fs"
)

//go:embed all:web
var content embed.FS

// ReadFile 读取内嵌文件（如 "web/index.html"）。
func ReadFile(name string) ([]byte, error) {
	return content.ReadFile(name)
}

// FS 返回内嵌 fs.FS。
func FS() fs.FS { return content }
