module doumao // 内部模块名保留 doumao，避免全链路重构；产品名 = 喵递 MiaoDi

go 1.27

require (
	fyne.io/systray v1.12.2
	github.com/gorilla/websocket v1.5.3
	golang.org/x/sys v0.30.0
)

require github.com/godbus/dbus/v5 v5.1.0 // indirect
