//go:build !windows

package main

// 非 Windows 不做单实例限制。
func acquireSingleInstance() (release func(), already bool) { return func() {}, false }

func findRunningControlURL(startPort, maxTries int) string { return "" }
