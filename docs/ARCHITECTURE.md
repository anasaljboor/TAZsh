# TAZsh architecture

How TAZsh is built and why. Every spec from 007 on follows this document; change it by PR, not in passing.
Visual rules live in `docs/DESIGN.md`; agent rules in `CLAUDE.md`.

## Product in one paragraph

TAZsh is an open-source SSH client in the spirit of Termius, built to be better on the things that matter to its users:
host organisation with visible inheritance, strict host-key safety, prod you cannot miss, and **no account and no TAZsh servers**.
It runs as a CLI, a TUI, a desktop app and (later) a phone app, all on one Go core. Data lives on the user's devices;
sync between them is optional, end-to-end encrypted and goes only through paths the user chooses.

## Principles (non-negotiable)

1. **Local-first.** Everything works offline on one machine. No sign-up, no telemetry, no TAZsh-run backend, ever.
2. **No TAZsh servers.** Sync, pairing and sessions never require infrastructure run by the project or the user.
   A third party may carry *encrypted* data only if the user picks it (their VPN, their cloud folder, a public relay).
3. **One core, many front ends.** All behaviour lives in Go behind one app API. Front ends draw screens and forward input; they hold no business logic.
4. **Security over convenience.** Host-key changes are refused, secrets stay in memory only as long as needed and are encrypted at rest, nothing secret crosses a boundary except during a prompt.
5. **No lock-in.** Open import and export formats; users can always leave with their data.
6. **No real names.** Examples, tests and docs use neutral names (acme, homelab, example.test).

## Front ends

| Front end | Tech | Role | Status |
|---|---|---|---|
| CLI | Go, stdlib `flag` | scripting, manage hosts, `connect` | done (specs 001–005b) |
| TUI | Bubble Tea v2, Lip Gloss v2 | quick launcher: tree, details, search, connect (hands the terminal to `tazsh connect`) | done (006); design kept as is |
| Desktop | Wails v3 + Svelte (TypeScript) + xterm.js | the main product: Termius-style sidebar, group overview, host cards, terminals in tabs and splits | next |
| Mobile | Compose Multiplatform (Android and iOS together) + native terminal views + Go core via gomobile | hosts, groups, workspaces, terminal, pairing | later |

Why these:
- **Desktop = Wails + xterm.js:** the Go core stays native; the UI runs in the system WebView (small app, no bundled browser);
  xterm.js is the most mature embeddable terminal and makes tabs/splits normal. Wails generates TypeScript types from Go,
  so the frontend breaks at compile time when the API changes. Pin an exact Wails version.
- **Mobile = Compose Multiplatform + native terminals:** one Kotlin UI for both platforms; the terminal stays native
  (SwiftTerm on iOS, the Termux terminal library on Android) because keyboard, extra-keys bar and selection decide mobile UX.
- **Rejected:** Fyne/Gio (weaker or self-written terminal, hard to make distinctive), Electron (size), React Native and
  WebView-only mobile (weakest mobile terminal), rewriting the core in Kotlin or Rust (two cores drifting, or throwing away tested Go).

## Layers

```
front ends   CLI   TUI   Desktop (Wails, TS)   Mobile (Compose MP)
               \    |          |                     |
adapters      cmd/tazsh    gui/bind (Wails)     bind/mobile (gomobile; C-library fallback)
                    \          |                     /
app API             app/   Call · Subscribe · Respond, protobuf messages
                           |
domain       internal/core   internal/store   internal/sshx   internal/importer
             internal/vault (011)   internal/sync (014+)   internal/workspace (012)
```

- **`internal/*` (domain):** pure logic, tested in isolation. Already exists for catalog, storage, SSH and import.
- **`app/` (the only API front ends use):** use cases, not screens: catalog (list, resolve, save, import, export),
  sessions (open, write, resize, close), prompts, vault (unlock, lock), workspaces, devices and sync.
- **Adapters:** translate the app API to each platform. They contain no logic beyond conversion and threading.
- The CLI and TUI move onto `app/` first (spec 007), so the API is proven by real users before the GUI depends on it.

## The app API (message-based)

Front ends talk to the core through a small, generic surface:

```
Call(method string, request []byte) ([]byte, error)   // "catalog.list", "host.resolve", "session.open", ...
Subscribe(listener)                                    // events: session.data, session.closed, prompt.ask, sync.status, ...
Respond(promptID string, answer []byte)                // answers to host-key / passphrase / password prompts
```

- Requests, responses and events are **Protocol Buffers messages** defined once in `proto/`; types are generated for Go, TypeScript, Kotlin and Swift.
- Why message-based: the bridge to each platform stays 3–5 functions, so the bridging technology can be swapped without touching features.
- Errors carry a stable code (`not_found`, `ambiguous`, `auth_failed`, `key_file_unreadable`, `key_passphrase_wrong`, `host_key_mismatch`, `conflict`, …) plus a human message.
- Versioning: fields are only added, never renumbered; old clients ignore what they do not know.
- Prompts are events with a random ID; the front end shows a dialog and answers with `Respond` (host-key prompts with a typed, fingerprint-bound confirmation, see "Untrusted input and prompts"). A host-key **mismatch** is never a prompt: it is a terminal error with no "continue".

## Untrusted input and prompts

- **Everything that comes from a remote server is untrusted text:** exit-signal names, exit messages, keyboard-interactive
  names, instructions and questions, notices and banners. `app/` sanitises it once, before it reaches any front end:
  control characters and escape sequences removed (newlines kept where a message is multi-line), length capped.
  Front ends still render it as text, never as HTML.
- **Host-key trust is a typed confirmation, not free text.** A host-key prompt is answered with a confirmation that names
  the fingerprint it approves; `app/` trusts the key only if that fingerprint equals the one asked about. Text answers are
  ignored for host-key prompts. A mismatch or revoked key is never a prompt.
- **Prompt IDs are random** (not sequential), so a prompt can only be answered by whoever received the question.
- **Errors say what to fix.** Local credential problems have their own codes (`KEY_FILE_UNREADABLE`, `KEY_PASSPHRASE_WRONG`),
  separate from the server refusing (`AUTH_FAILED`), so a GUI can offer "Choose key…" or "Try the passphrase again".
  Codes classify; message text stays stable.

## Contract compatibility

- The protobuf contract (`proto/tazsh/v1`) only changes compatibly: fields and enum values are added, never removed, renamed,
  renumbered or retyped; removed numbers are `reserved`.
- CI runs `buf breaking` against `main` on every PR (full git history in the checkout); `make proto-check` runs it locally.
- An incompatible change means a new package (`tazsh.v2`) served alongside v1, never an edit in place.

## Platform bridges

| Platform | Bridge | Notes |
|---|---|---|
| CLI / TUI | direct Go calls to `app/` | no serialisation needed in-process, same API shape |
| Desktop | Wails bindings + events | terminal output batched (a few ms) into events; input and resize as calls |
| Android / iOS | **gomobile** (`gomobile bind` → `.aar` / `.xcframework`) | callbacks arrive on Go threads; UI code switches to the main thread |
| Fallback for mobile | **C library**: `go build -buildmode=c-archive` (iOS) / `c-shared` (Android) exporting the same 3–5 functions; Swift calls C, Android via a small JNI file | used only if gomobile blocks us; no feature changes needed |

- Early **proof of concept** (before any mobile UI): open a catalog and resolve a host on both phones through the bridge.
- Pure-Go dependencies only in the core (e.g. `modernc.org/sqlite`), so cross-compiling for phones needs no C toolchain.

## Platform services (injected into the core)

Small Go interfaces each platform implements:

| Interface | Purpose | Desktop | Mobile |
|---|---|---|---|
| `Paths` | where the database, `known_hosts`, logs live | OS config dir / `$TAZSH_HOME` | app sandbox |
| `SecretStore` | remember the vault unlock, biometrics | macOS Keychain, Windows Credential Manager, Secret Service | iOS Keychain + Face/Touch ID, Android Keystore + biometrics |
| `Prompter` | ask the user (already in `sshx`) | dialogs | dialogs / sheets |
| `Clock`, `Network` | testability, reachability | real | real |

## Data

- **Catalog:** hosts, groups, identities, tags, settings with inheritance (`core.Resolve` shows where each value comes from). SQLite, pure Go, file `0600`.
- **Workspaces (saved sessions):** named sets of tabs and split layouts pointing at hosts; opened with one click. Synced like the catalog.
- **Host keys:** user's `~/.ssh/known_hosts` read-only + TAZsh's own `known_hosts`. Never write to `~/.ssh`.
- **Vault:** see below.
- **Import:** `~/.ssh/config` (done), later Termius, Tabby, PuTTY, Royal TSX exports.
- **Export:** documented open format (JSON or TOML) and plain ssh config.

## Vault (spec 011)

- Local, encrypted file holding private keys, passwords and passphrases. Optional: users can keep using ssh-agent,
  1Password/Bitwarden SSH agents and plain key files.
- Unlocked with a master password; the unlock can be remembered in the OS secret store (biometrics on phones).
- Versioned format; any change needs a decision record in `docs/decisions/` and a line-by-line human review (CLAUDE.md).
- The security-audit skill runs on every vault change before merge.

## Sync between devices (specs 014–015, optional)

- **Off by default.** One device works fully on its own.
- **Device identity:** each device has its own key pair. A new device joins by **scanning a QR code** on an existing one;
  the vault key reaches it encrypted to its public key. Devices can be revoked.
- **End-to-end encryption:** data is encrypted on the device before it leaves; carriers only see encrypted blobs.
- **Records:** small, per-item, versioned change records (the protobuf schema doubles as the record format),
  so edits to different items never collide; true conflicts become a visible conflict copy, never silent loss.
- **Transports, chosen by the user:**

  | Transport | Third party | Works |
  |---|---|---|
  | Direct on the local network (automatic discovery) | none | same Wi-Fi |
  | User's own VPN (Tailscale, WireGuard) | their VPN | anywhere |
  | A folder the user already syncs (iCloud Drive, Dropbox, Google Drive, Syncthing) | their cloud, sees ciphertext only | anywhere |
  | Public peer-to-peer relays (Iroh / libp2p style) | relay operator, sees ciphertext only | anywhere, no setup |

  Honest limit: devices on different networks need *something* in between (VPN, folder or relay); same-network sync needs nothing.

## Continuing sessions across devices

- A live SSH connection cannot move between devices without a server in the middle, and TAZsh has none.
- Instead the session lives **on the remote host** in tmux: with `resume: tmux` (a per-host/group setting, inherited),
  TAZsh runs `tmux new -A -s <name>` on connect, so any device lands in the same shell, commands and scrollback.
- Settings: session name (default `tazsh`, or named sessions), attach policy (default take over: `tmux attach -d`; or share).
- If tmux is missing, fall back to a normal shell with a note. The session survives disconnects and app restarts, not a server reboot or `exit`.
- Later: mosh support for roaming networks (needs `mosh-server` and UDP on the host).
- Mobile note: iOS suspends background apps and drops their connections; tmux resume makes reconnecting seamless.

## Repository layout (target)

```
cmd/tazsh/          CLI + TUI entrypoint
app/                app API (use cases), message dispatch
proto/              protobuf schema (API messages, events, sync records)
internal/           core, store, sshx, importer, vault, sync, workspace
gui/                Wails v3 desktop app (frontend/ in Svelte + TypeScript)
bind/mobile/        gomobile adapter (and C-library fallback)
mobile/             Compose Multiplatform project (androidApp, iosApp, shared UI)
e2e/                openssh containers, end-to-end tests
docs/               ARCHITECTURE.md, DESIGN.md, specs/, decisions/, NOTES.md
```

One repository for everything, so the core, the contract and every front end change together.

## Testing

- **Domain and app API:** Go unit tests; e2e against openssh containers (jump chains, host keys, auth, exit codes).
- **Contract:** tests that every app method round-trips through protobuf; adapters tested against a fake app.
- **Desktop:** Svelte component tests (Vitest) and Playwright against the dev server with mocked bindings; golden screenshots in light and dark.
- **Mobile:** bridge proof of concept on both platforms in CI; UI tests per platform later.
- **Security:** `gosec`, `govulncheck`, the security-audit skill at every milestone that touches sshx, vault or sync.

## Shipping

- **All three desktop platforms from the first GUI release:** CI builds and tests macOS (arm64, amd64), Linux and Windows on every PR; Linux needs WebKitGTK, Windows uses WebView2.
- macOS signing and notarisation; auto-update later.
- Go toolchain pinned in `go.mod` (`toolchain` line); Wails and frontend dependencies pinned exactly.

## Roadmap

| Spec | Scope |
|---|---|
| 001–006, 005b | done: catalog, inheritance, storage, import, CLI management, connect, TUI |
| 007 | `app/` API + protobuf contract; CLI and TUI moved onto it (no visible change) |
| 007b | Contract hardening: untrusted text, typed host-key confirmation, credential error codes, buf breaking in CI |
| 008 | Desktop slice: Wails window, group sidebar, one xterm.js tab through a jump host, prompts as dialogs |
| 009 | Tabs, splits, group overview and host cards, details drawer, PROD tab styling |
| 010 | Edit hosts, groups, identities in the GUI; command palette |
| 011 | Local encrypted vault |
| 012 | Workspaces (saved sessions) + tmux resume |
| 013 | Port forwards, then SFTP |
| 014 | Device pairing (QR) + local-network sync |
| 015 | Optional transports: own VPN, synced folder, P2P relay |
| 016 | Import from other apps + export |
| 017 | gomobile proof of concept (can run earlier, in parallel) |
| later | Mobile app, mosh, packaging and auto-update |

## Decisions log

| Date | Decision |
|---|---|
| 2026-12-05 | Desktop frontend: Svelte + TypeScript |
| 2026-12-05 | Desktop targets: macOS, Linux and Windows from the first GUI release |
| 2026-12-05 | Mobile: Android and iOS together via Compose Multiplatform |
| 2026-12-06 | Remote text sanitised in app/; fingerprint-bound host-key confirmation; random prompt IDs; local credential error codes |
| 2026-12-06 | Contract changes only compatibly; buf breaking in CI; incompatible changes go to tazsh.v2 |

## Open questions

1. License for the project.
2. Which sync transport to build first after local-network sync.
