# CGO for the desktop app only

- Date: 2026-12-07
- Status: approved by the owner
- Spec: 008 (desktop slice), part 2

## Decision

`gui/`, the Wails desktop app, may use cgo. Nothing else in the repository may: not `cmd/tazsh`, `app/`,
`internal/`, `gen/`, nor any dependency they pull in.

## Why

The desktop app shows its UI in the operating system's own WebView instead of shipping a browser engine:
WebKit on macOS, WebKitGTK on Linux, WebView2 on Windows. Wails reaches WebKit and WebKitGTK through their
C and Objective-C APIs, which Go can only call through cgo. On Windows it calls WebView2 without cgo.
There is no pure-Go way to embed a native WebView on macOS or Linux, and the alternative (bundling Chromium,
as Electron does) means a far larger app and a second browser engine to keep patched.

## Scope

- Only the Go module in `gui/` (`github.com/anasaljboor/tazsh/gui`). It is a module of its own, so the core's
  build, tests and tools never need a C compiler or the WebKit headers.
- `gui/` is built with `CGO_ENABLED=1` on each platform's own runner (no cross-compiling with cgo). Linux CI installs
  the GTK 4 and WebKitGTK 6.0 development packages that Wails v3 builds against.
- The terminal app (`tazsh`) stays a static, cgo-free binary on every platform: SQLite is `modernc.org/sqlite`
  (pure Go), and nothing in the core links C.

## What keeps the core cgo-free

`make nocgo`, run by the `check` CI job on Linux, macOS and Windows:

1. `go list -deps -test` over the root module (e2e tests included) must find no non-standard-library package with
   cgo files. This catches a `import "C"` in our code and a dependency that needs cgo. A cgo-off build alone would
   not: Go leaves files that import `"C"` out of the build when cgo is off, and the build passes without them.
2. `CGO_ENABLED=0` builds the whole root module and tests `cmd/`, `app/`, `internal/` and `gen/`.

depguard cannot express this rule: `"C"` is not a real package, and with cgo off the files that import it are
not even loaded. The standard library's own optional cgo (`net`, `os/user`) is allowed: it has pure-Go fallbacks,
and step 2 proves they suffice.

## Revisit when

- A core feature seems to need C (for example, a hardware key or OS keychain library): that is a new decision record,
  not an exception added quietly.
- Wails or another shell offers a pure-Go WebView on macOS and Linux.
