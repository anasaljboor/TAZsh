module github.com/anasaljboor/tazsh/gui

go 1.26.6

toolchain go1.26.11

require github.com/wailsapp/wails/v3 v3.0.0

require (
	github.com/adrg/xdg v0.5.3 // indirect
	github.com/coder/websocket v1.8.14 // indirect
	github.com/go-ole/go-ole v1.3.0 // indirect
	github.com/godbus/dbus/v5 v5.2.2 // indirect
	github.com/mattn/go-colorable v0.1.14 // indirect
	github.com/mattn/go-isatty v0.0.24 // indirect
	golang.org/x/sys v0.50.0 // indirect
)

// The desktop app is its own module: Wails needs cgo (WebKitGTK, WebKit) on Linux and macOS, and the core's
// `make test lint sec` stays cgo-free. It builds against the core in this repository, never a published copy.
replace github.com/anasaljboor/tazsh => ../
