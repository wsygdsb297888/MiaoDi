package main

import (
	"os"
	"os/signal"
	"syscall"
)

// signalNotify 注册退出信号（Ctrl+C / 服务停止）。
func signalNotify(ch chan os.Signal) {
	signal.Notify(ch, os.Interrupt, syscall.SIGTERM)
}
