module github.com/anasaljboor/tazsh/gui

go 1.26.6

toolchain go1.26.11

require (
	github.com/wailsapp/wails/v3 v3.0.0
	google.golang.org/protobuf v1.36.12
)

require (
	github.com/Microsoft/go-winio v0.6.4 // indirect
	github.com/dustin/go-humanize v1.1.0 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/ncruces/go-strftime v1.1.0 // indirect
	github.com/remyoudompheng/bigfft v0.0.0-20230129092748-24d4a6f8daec // indirect
	golang.org/x/crypto v0.59.0 // indirect
	modernc.org/libc v1.80.1 // indirect
	modernc.org/mathutil v1.7.1 // indirect
	modernc.org/memory v1.12.1 // indirect
	modernc.org/sqlite v1.64.0 // indirect
)

require (
	github.com/adrg/xdg v0.5.3 // indirect
	github.com/anasaljboor/tazsh v0.0.0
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
