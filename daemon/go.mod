module github.com/yufeiyang111/LabexCodingAgent/daemon

go 1.24

require (
	github.com/Microsoft/go-winio v0.6.2
	github.com/godbus/dbus/v5 v5.2.2
	github.com/gorilla/websocket v1.5.3
	github.com/jchv/go-webview2 v0.0.0-20260205173254-56598839c808
	github.com/zalando/go-keyring v0.2.8
	golang.org/x/sys v0.27.0
)

require (
	github.com/danieljoos/wincred v1.2.3 // indirect
	github.com/jchv/go-winloader v0.0.0-20250406163304-c1995be93bd1 // indirect
)

replace github.com/jchv/go-webview2 => ./third_party/go-webview2
