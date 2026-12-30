// Package rebase 输出钩子：引擎层避免直接依赖 fmt，测试时可替换。
package rebase

// Println 由 main 注入的真实实现；测试默认 no-op。
var Println = func(args ...any) {}
