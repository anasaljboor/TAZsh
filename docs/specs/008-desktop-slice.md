---
id: 008
title: Desktop slice — Wails window on macOS, Linux and Windows, group sidebar, one terminal tab, prompts as dialogs
status: done # manual check: macOS only (2026-12-09); Linux and Windows open
depends_on: [007b]
# Approved by the owner by merging the PR that sets status: ready. Versions are pinned exactly when added.
approved_dependencies:
  - github.com/wailsapp/wails/v3        # desktop shell (Go side)
  - "@wailsio/runtime"                  # its frontend runtime, same version as the Go module
  - svelte
  - typescript
  - vite
  - "@sveltejs/vite-plugin-svelte"
  - "@xterm/xterm"
  - "@xterm/addon-fit"
  - "@bufbuild/protobuf"
  - "@bufbuild/protoc-gen-es"           # tool only, run by buf generate
  - vitest                              # dev only
  - jsdom                               # dev only, the DOM for Vitest component tests (owner, 2026-12-08)
  - "@playwright/test"                  # dev only
  - eslint + eslint-plugin-svelte + typescript-eslint   # dev only, for the no-HTML rule
  - github.com/Microsoft/go-winio        # Windows only: the OpenSSH agent named pipe, with deadlines
  - golang.org/x/sys                     # already indirect; becomes direct for Windows ACLs
  - Inter, JetBrains Mono               # font files (OFL), bundled: @fontsource/inter, @fontsource/jetbrains-mono (owner, 2026-12-08)
approved_network:
  - npm registry, for `npm ci` in gui/frontend only
---

# 008 — Desktop slice

## Goal

The first desktop build, on **macOS, Linux and Windows**: thin, but end to end. Open the catalog, pick a host in a group
sidebar, and get one working terminal through its jump chain, with every prompt as a dialog. It proves the Wails bridge
to `app/`, the event path for terminal output, the WebView security rules and the Windows port of the core before 009
adds tabs, splits, host cards and the details drawer.
Follows `docs/ARCHITECTURE.md` ("Front ends", "Layers", "Untrusted input and prompts", "Platform bridges", "Shipping")
and `docs/DESIGN.md` ("GUI"). **No change to the protobuf contract** except compatible additions this spec names.

Done looks like: on each of the three platforms, launch the app, the sidebar shows the user's groups and hosts with their
env, Enter on `acme / prod / db-1` asks "Connect to PROD?", then asks to trust the bastion's and the target's host keys
in dialogs, then a shell opens in the tab, resizes with the window, and the tab says PROD in text and colour the whole time.

## Decisions (owner, 2026-12-06)

1. **Wails v3** (stable since v3.0.0): the latest v3.0.x, pinned to that exact version for the Go module and
   `@wailsio/runtime` together. `CLAUDE.md` is corrected to v3 in the PR that adds this spec.
2. **Windows ships in 008**, with the core fixes it needs (Part 1). CI builds and tests all three platforms on every PR.
   Nothing is signed or notarised yet (packaging stays "later").
3. **PROD needs a confirmation** before a session opens (Part 5).
4. **TypeScript types come from `proto/`** (protobuf-es), so one contract serves Go and the frontend and `make proto`
   regenerates both. The bridge carries protobuf bytes.

## Part 1 — Windows: what the core needs (own PR, before any GUI code)

Today the core assumes unix in four places. Each is fixed with a test that runs on `windows-latest`.

- **Private files.** On Windows the mode bits in `os.MkdirAll(dir, 0o700)` and `OpenFile(..., 0o600)` do nothing and
  a new file inherits its folder's ACL. One small package, `internal/private`, used by `internal/store` (directory and
  database) and `internal/sshx` (TAZsh's own `known_hosts`):
  - `MkdirAll` and `Create`: unix keeps today's modes; Windows sets a protected DACL (inheritance off) granting full
    control to the current user, `SYSTEM` and `Administrators` only — the rule OpenSSH for Windows applies to key files.
  - `Check(path)`: unix keeps today's owner check (`owner_unix.go` moves here, message unchanged); Windows refuses a file
    whose owner is not the current user (or `SYSTEM`/`Administrators`), or whose DACL grants any access to another
    principal (e.g. `Users`, `Everyone`, `Authenticated Users`). The error names the path and gives the `icacls` command
    that fixes it, as the unix error gives the `chown` command. Removes the `owner_other.go` shortcut.
  - Existing files are checked, never silently re-permissioned.
- **ssh-agent.** Windows OpenSSH's agent listens on the named pipe `\\.\pipe\openssh-ssh-agent`. `sshx` dials the agent
  through one function: unix sockets as today; on Windows a path starting with `\\.\pipe\` is dialled with go-winio,
  which supports the deadlines the stalled-agent protection relies on. The app's default agent path on Windows is that
  pipe when `SSH_AUTH_SOCK` is unset. Pageant is out of scope.
- **CLI window size.** `tazsh connect` on Windows polls the console size (250 ms) while a pty session runs and sends
  `session.resize` on change. Removes the `resize_other.go` shortcut.
- **Line endings.** `.gitattributes` sets `* text=auto eol=lf`, so golden files, fixtures and generated code compare
  byte for byte on Windows checkouts.
- **Paths.** `~/` and `~\` in a KeyRef both expand to the home directory; the database stays in `%AppData%\tazsh`
  (`os.UserConfigDir`), and `%USERPROFILE%\.ssh\known_hosts` is read, never written, as on unix.
- **Tests on Windows.** `go test -race ./...` passes on `windows-latest`. Tests that need a unix-only feature carry a
  build tag or `t.Skip` with the reason; the in-process test server's `sh -c` uses the runner's Git Bash. `make e2e` stays
  Linux-only (it needs Linux containers).

## Part 2 — Skeleton and build

- `gui/`: the Wails v3 app. `gui/bind/`: the adapter (Go). `gui/frontend/`: Svelte + TypeScript, built with Vite.
- `make gui` builds the app, `make gui-dev` runs it with hot reload, `make gui-test` runs Vitest and Playwright,
  `make gui-lint` runs ESLint and `svelte-check`. `make test lint sec` keep covering the Go side, including `gui/bind`.
- `npm ci` only, with `package-lock.json` committed; every frontend dependency pinned to an exact version.
- depguard: `gui/` imports only `app/` and `gen/go` (like `cmd/tazsh` and `internal/tui`).
- CI: a `gui` job on `macos-latest`, `ubuntu-latest` (WebKitGTK installed in the job) and `windows-latest` (WebView2
  is part of the image); the existing `check` job gains `windows-latest`.
- `make proto` also generates `gui/frontend/src/gen/` (protobuf-es); CI fails if it changes anything, as for `gen/go`.

## Part 3 — The bridge (`gui/bind`)

No logic beyond conversion and threading (`ARCHITECTURE.md`, "Adapters").

- **Calls:** one bound method `Call(method string, request []byte) ([]byte, error)` forwarding to `app.Call`.
  A failed call returns the encoded `pb.Error`, so the frontend branches on `ErrorCode`, never on message text.
- **Events:** one `Subscribe` per window; each `pb.Event` goes out as one Wails event (`tazsh:event`, encoded bytes).
  `SessionData` is already batched in `app/` (5 ms / 32 KiB); the bridge adds no second buffer.
- **Back-pressure:** output is never dropped. The bridge's event queue is bounded per session; when it is full, that
  session's output stops being read until the frontend catches up (`app/` gains the small hook this needs, as a
  compatible addition). A test shows a slow frontend neither loses bytes nor grows memory without bound.
- **Prompts:** `Respond(promptID string, answer []byte)` decodes a `pb.PromptAnswer`, calls `app.Respond`, and zeroes its
  copy of the bytes. `Respond` is a typed method, not in `Call`'s registry; the bridge calls it directly.
- **Close:** closing the window ends its sessions (`session.close`) and unsubscribes.

## Part 4 — Screens

Follows `docs/DESIGN.md`: palette tokens, one accent, environments loudest (colour **and** text), works without colour,
light and dark themes following the system.

- **Window:** sidebar on the left, one terminal area on the right, a status line at the bottom (connection state, errors).
- **Sidebar:** groups as a collapsible tree with host counts and an env colour dot per group; hosts under their group
  with name and env badge (`PROD` white on red, `staging`, `dev`). Search at the top filters by name, address and tag.
  An empty catalog shows how to add or import hosts (CLI commands until 010 adds editing).
- **One terminal tab:** label = host path + env underline; a PROD tab has the red top border from `DESIGN.md`.
  Connecting another host while one is open asks whether to close the current session (tabs are 009).
- **Session end:** the tab shows how it ended (exit code, signal, connection lost) from `SessionClosed`, and offers reconnect.

## Part 5 — Dialogs

One modal at a time, queued in order, each naming the session's host path. Focus is trapped in the dialog and returns
to where it was when the dialog closes; every dialog has an accessible name and works with the keyboard alone.

- **Connect to PROD** (before `session.open`, and again on reconnect): shown when the host's resolved env
  (`host.resolve`) is `prod`. Title "Connect to PROD?", the host path with the PROD badge, and the route
  (`via acme / bastion`). Buttons: **Cancel** (default focus, Escape) and **Connect to PROD**. Enter on the default
  button cancels, so a reflex Enter never opens a PROD session. No "don't ask again" in 008: a per-host or per-group
  `confirm_prod` setting (shared with the TUI) is its own spec.
- **Host key (unknown):** host, key type and fingerprint (monospace, never truncated). Buttons: **Cancel** (default
  focus, Escape) and **Trust this key**, which sends `confirm_fingerprint` = the fingerprint the dialog showed. No text field.
- **Host-key mismatch:** never a prompt. An error panel with the offered and recorded keys (file and line) and how to fix
  it; no "continue" button anywhere.
- **Passphrase and password:** a password field (no echo, `autocomplete="off"`, no copy). The submitted value is zeroed
  in the bridge after `Respond`; the field is cleared when the dialog closes, whatever the outcome.
- **Keyboard-interactive:** the notice text above, then one field per question (secret or not, as `PromptAsk.secret` says).
- **Errors** with their own codes get their own action: `KEY_FILE_UNREADABLE` names the identity and path,
  `KEY_PASSPHRASE_WRONG` offers to try again, `AUTH_FAILED` lists what was tried.

## Part 6 — WebView security

The GUI runs server-controlled text inside a browser engine. These rules are tested, not just stated.

- **Text only.** Every string from `app/` is rendered as text (Svelte text interpolation, `textContent`). `{@html}`,
  `innerHTML`, `outerHTML` and `insertAdjacentHTML` are forbidden by a lint rule in `gui/frontend`.
- **No embedded content.** `<iframe>`, `<frame>`, `<object>` and `<embed>` are forbidden by a lint rule in `gui/frontend`.
- **Content Security Policy:** `default-src 'self'`; `frame-src 'none'` and `child-src 'none'`; no remote origins; scripts, styles and fonts only from the bundle;
  no `eval` (`'unsafe-eval'` never allowed).
- **No network from the WebView:** nothing but the bridge; navigation away from the app and new windows are blocked;
  links in terminal output are not clickable in 008.
- **xterm.js:** only the fit addon. No clipboard addon (OSC 52 writes from the server stay ignored), no web-links,
  no image addon; the window title is never set from terminal output (OSC 0/2); copy and paste only by the user's own
  key or menu action.
- **Secrets:** never stored in the frontend beyond the open dialog; never logged; dev tools are off in release builds.

## Keyboard

Every action works without the mouse (`CLAUDE.md`, GUI): arrows and type-to-search in the sidebar, Enter connects,
one key moves focus between sidebar and terminal, Escape cancels a dialog, the platform's close-tab key closes the session.
Bindings follow each platform (Cmd on macOS, Ctrl elsewhere), are listed in the PR and shown in a help overlay
(`?` when the sidebar has focus).

## Testing

- **Windows core (Part 1):** on `windows-latest`, files TAZsh creates get exactly the user/SYSTEM/Administrators DACL;
  a database or `known_hosts` readable by `Users` is refused with the `icacls` hint; the agent dialler reaches a test
  named pipe and times out on a stalled one; CLI resize polling sends one resize per change.
- **`gui/bind`:** Go tests against a fake app: calls round-trip, errors keep their code, events arrive in order,
  back-pressure holds without loss, Respond zeroes its copy, window close ends sessions.
- **Frontend:** Vitest for the sidebar (tree, counts, env badges, search, empty state) and each dialog (default focus,
  Escape, Enter on Cancel, focus trap and return); Playwright with mocked bindings for the connect flow, including the
  PROD dialog, and golden screenshots in dark and light (fake names only: acme, homelab, example.test).
- **Security:** a test feeds the hostile strings from `app/clean_test.go` and an HTML payload (`<img src=x onerror=…>`)
  through every text surface and asserts no element or script is created; a CSP test asserts a remote font or script is
  refused, and another that an iframe is refused; an xterm test asserts OSC 52 and OSC 0 have no effect.
- **Manual check before merge** (recorded in the PR, on each platform): through the e2e bastion, see the PROD dialog,
  trust both keys, resize, run `exit 3`, see the exit shown; a mismatch shows the panel with no way to continue.

## PRs

One part per PR, stacked: 1 (Windows core), 2 (skeleton, CI), 3 (bridge), 4 (screens), 5 (dialogs), 6 (WebView security).
Part 1 touches host-key file writing in `internal/sshx`: it is reviewed line by line, like 007b part 2.

## Out of scope

Tabs and splits, host cards, details drawer (009); editing hosts, groups and identities, command palette (010); vault (011);
workspaces and tmux resume (012); Pageant; signing, notarisation, installers, auto-update; mobile.

## Debt from the ledger

- `internal/store/owner_other.go` (no owner check on Windows): fixed in Part 1.
- `cmd/tazsh/resize_other.go` (no resize off unix): fixed in Part 1. The GUI itself needs no polling: xterm.js reports its size.
- `internal/tui/model.go:381` (no PROD confirmation): the GUI gets one in Part 5; the TUI and a shared `confirm_prod` setting are a later spec.
- `app/edit.go` recursive remove: not needed until 010 adds editing.

## Done when

- `make test lint sec gui-test gui-lint` pass locally and in CI on macOS, Linux and Windows; `make e2e` passes on Linux.
- The manual check is recorded in the PR for all three platforms.
- `/ponytail-review` and the security-audit skill (scoped to `gui/`, the bridge and `internal/private`) have run; findings fixed or filed.
