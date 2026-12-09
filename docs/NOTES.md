# Agent notes

When the agent stops and needs a decision, it writes the entry here (see CLAUDE.md, "Keep going vs. stop and ask").
Newest at the top. Format: date, spec, what was tried, what is blocking, options.

## 2026-12-04 — spec 005: stricter host addresses can lock out an existing catalog

Not blocking; a heads-up for anyone with a catalog from before this change.
`core.Validate` now allows only letters, digits and `- . _ : %` in a host address (security audit run-2, lead 1).
Before, an alias like `Host b,c` could be imported or added. Every command validates the catalog when it loads it,
so one such host makes every command fail, `host edit` included.

Check once, read only (default path; `$TAZSH_HOME/tazsh.db` if set):

```
sqlite3 "$HOME/Library/Application Support/tazsh/tazsh.db" "SELECT name, address FROM hosts"
```

On Linux the default is `~/.config/tazsh/tazsh.db`. Fix a bad row with an UPDATE, or delete the catalog: nothing
has been released, so no migration is planned. Options if this ever ships with real users: validate addresses only on
Save (the host-key callback still refuses pattern hostnames), or let `host edit` load a catalog that fails only this check.

## 2026-12-03 — spec 001 part 3: `kevinburke/ssh_config` does not fit

Parts 0 and 1+2 are done on `feat/001-part0-bootstrap` and `feat/001-core-resolve` (green, core coverage 100%).
Part 3 is blocked: the approved parser conflicts with the spec and with the security rules.

What I found (ssh_config v1.6.0, from its source and a scratch run on fake input):
1. **`Include` reads the disk.** `Decode` resolves `Include` on the spot: it globs `~/.ssh/<path>` (or an absolute path) and parses
   what it finds. A user's config almost always has `Include`, so importing it would read the real `~/.ssh`. That breaks
   "never read the real ~/.ssh" in tests and "do not read the file" in the spec. There is no option to turn it off.
2. **`Match` fails the whole file.** `Match User …`, `Match Exec …` and every criterion except `all`/`Host` make `Decode` return an error.
   The spec says Match → warning, rest of file still imported.
3. **No line number for a `Host` line.** `Host` has no position; only its key/value lines do. `Host *` with no body cannot be warned about "naming its line".

Options:
- **A. Drop the dependency and write a small line parser in `importer`** (~80 lines, stdlib): keyword `[=]` args, quotes, comments,
  `Host`/`Match` block starts, line numbers. It cannot touch the filesystem. Recommended: fewer dependencies, all three problems gone.
- **B. Keep ssh_config behind a pre-scanner** that blanks `Include` lines and `Match` blocks (keeping line numbers) and records `Host` lines.
  The pre-scanner is already most of option A, and a bug in it lets `Include` reach the disk.
- **C. Patch or fork ssh_config.** More upkeep than A.

**Decision (2026-12-03): A.** Own parser in `internal/importer`; spec and CLAUDE.md updated.
Later: an e2e test that compares our parse with OpenSSH's `ssh -G -F <fixture> <alias>` output.

Original question: A, B or C. If A, remove `kevinburke/ssh_config` from the spec's `approved_dependencies` and from CLAUDE.md's stack list.

## 2026-12-05 — spec 007: parts 1 and 2 done, stopped before part 3

Done on stacked branches, `make test lint sec` green on each:
- `feat/007-proto` (part 1): `proto/tazsh/v1`, generated `gen/go`, `make proto`, `buf lint` in `make lint`, CI drift check.
  gosec now runs with `-exclude-generated`: protoc-gen-go's output uses `unsafe` by design (G103 x20).
- `feat/007-app` (part 2): `app/` with every catalog method, the `Call` registry, `*app.Error`; coverage 94%.
  Small domain changes: `core.AmbiguousError` (candidates as data, same text), `store.ErrInvalid` (same text).

Why I stopped:
1. **Part 3 rewrites more than ~200 lines of existing code.** About 100 call sites into core/store/importer across
   `cmd/tazsh` (host, group, identity, flags, main) and `internal/tui` (model, view) move onto `app/`.
2. **Part 4 touches host-key verification** (prompts and mismatch move behind the session API): needs review either way.

One behaviour difference part 3 would bring, invisible to the current tests:
- `identity add/edit` print the key-path warnings *before* saving today, so they also appear when the save then fails
  (e.g. the name is taken). From `app/` the warnings come with a successful change only. Options: accept it (a failed
  command no longer warns about a key it did not save), or return the warnings on the error too.

Contract choices made inside "names indicative" (say if any should change):
- Enum values carry their type prefix (`ERROR_CODE_NOT_FOUND`) and a zero `_UNSPECIFIED`, as `buf lint` requires.
- Refs are plain strings (`host_ref`), not a one-field `Ref` message.
- `Paths` is an interface (`Database`, `Home`); `Clock` and `Prompter` are left out until something uses them (part 4).
- Not enforced yet: `buf breaking` in CI (needs main's history in the CI checkout); the rule is written in the protos.

### 2026-12-05 — spec 007 part 3 done on `feat/007-frontends`

The CLI (all commands but `connect`) and the TUI now call only `app/`; depguard enforces it (`connect.go` exempt until part 4).
All CLI and TUI tests and goldens pass without edits to expected output; `make e2e` and the spec 006 manual check pass.
`core.Details` moved to `tui.Details` (shared by `host show` and the TUI). Key-path warnings now also come back on errors (`Error.warnings`).

Differences no test sees, all on failure paths:
- `import` that fails after parsing (database unreadable, lost race, save refused) prints only the error, not the summary and report first.
- With both a bad flag value and an unknown reference (`host edit nope --port 0`), the bad flag is reported (exit 2), not the reference;
  a usage error no longer creates the database as a side effect.
- `ls` on a database that exists but was never saved to prints the "no hosts yet" hint instead of nothing.
- `import` refuses files over 16 MiB (the file now crosses the API as bytes).
- `importError` in the CLI tells database errors from import errors by their "... database:" prefix; a field on app.Error would be cleaner if it grows.

### 2026-12-05 — spec 007 part 4 on `feat/007-sessions` (4a) and `feat/007-connect` (4b)

Sessions and prompts go through `app/`; `tazsh connect` uses them, and depguard has no exemptions left.
All CLI and TUI tests pass without edits to expected output; `make e2e` and the spec 006 manual check pass.

Host-key changes in 4a (`internal/sshx/hostkeys.go`) were accepted by the owner with the merge of PR #6.
Spec 007 is `status: done` with part 4b.

Security audit run-3 (quick, scoped to part 4, source-only; report outside the repo): 0 confirmed, 1 needs_validation.
That one is fixed on `feat/007-sessions`: an address with one colon ("10.0.0.9:2222" on port 22) was recorded in
known_hosts as `[10.0.0.9]:2222`, trusting the key for another endpoint; `CheckAddress` now allows ':' only in IPv6.
A stored catalog holding such an address now fails to load until the address is fixed.
The three run-2 keyboard-interactive leads are fixed. Hardening notes worth a later pass: escape the exit-signal
name before a GUI shows `SessionClosed` alone; wipe a buffered prompt answer when the session ends at the same time.

Choices made inside the spec:
- `session.open` returns once connected: prompts on the way are events (or the in-process Prompter), and a
  failed connect is its error (HOST_KEY_MISMATCH, HOST_KEY_UNKNOWN, AUTH_FAILED, UNAVAILABLE).
- `session.input` gained `eof` (piped input must reach the remote as end of file).
- Key-file errors (missing file, wrong passphrase) are UNAVAILABLE, not AUTH_FAILED: typing them would change
  their text. Marked `shortcut:` in app/session.go.

### 2026-12-06 — spec 008 drafted and decided

`docs/specs/008-desktop-slice.md` is `status: ready` after the owner's decisions: Wails v3 (CLAUDE.md corrected), Windows
in 008 with the core fixes it needs (private-file ACLs, the OpenSSH agent named pipe, CLI resize polling, LF line endings),
a "Connect to PROD?" dialog with Cancel as the default, and TypeScript types generated from `proto/` (protobuf-es).
Frontend dependencies, go-winio and npm registry access are approved by merging the spec PR.
Spotted while reading: `ARCHITECTURE.md` titles the vault section "spec 010" but its roadmap lists the vault as 011. Resolved 2026-12-06 in this PR: the roadmap table was right; ARCHITECTURE.md headings fixed to vault 011, sync 014–015, workspace 012.

### 2026-12-06 — spec 007b on `feat/007b-sanitise`, `-hostkey-confirm`, `-key-errors`, `-proto-check` (stacked)

Choices made inside the spec:
- Part 1: `cleanRemote` also drops Unicode format characters (Cf, e.g. U+202E), like sshx's `escape` already did.
  sshx keeps showing keyboard-interactive escapes as visible `\x1b` (defence in depth, CLI unchanged); x/crypto quotes
  a server's channel-reject reason. Both are inert text, so tests check for control characters, not for the text.
  The SSH exit *message* never leaves sshx (an exit status with a message is just the status), so nothing to clean there.
- Part 2: `sshx.Prompter` gained `ConfirmHostKey(q) (bool, error)`; `app.Prompter.Prompt` returns a `*pb.PromptAnswer`,
  so the CLI and events share one fingerprint check. A misplaced `confirm_fingerprint` is INVALID_ARGUMENT and the prompt
  keeps waiting (a correct answer can follow). An answer buffered as the session ends is now wiped (run-3 note).
- Part 2: `CheckAddress` is ASCII only. A stored catalog with a non-ASCII address (e.g. `bücher.example`) now fails to
  load until the address is changed to punycode.
- Part 3: "encrypted key, no terminal to ask" and a cancelled passphrase prompt stay UNAVAILABLE: the spec lists neither.
  TAZsh does not check key file permissions today, so "bad permissions" only covers an unreadable file.
- Part 4: a PR checkout has no local `main`, which `.git#branch=main` needs; CI creates it from `origin/main` first.
  Checked by hand in a scratch clone: renumbering `PromptAnswer.cancel` (committed) and retyping `HostKey.fingerprint`
  both fail `make proto-check` with exit 100.

### 2026-12-06 — security audit run-4 (spec 007b parts 1–2)

Quick, scoped to `main..feat/007b-hostkey-confirm` in `app/` and `internal/sshx` (plus `CheckAddress` and the CLI prompter),
source-only (no sandbox that can cap memory and processes on this host). Report outside the repo. 0 confirmed, 0 needs_validation;
13 units covered. run-3's lead (known_hosts line for another endpoint via a one-colon address) is closed.

Hardening notes 1–4 are fixed on `feat/007b-hostkey-confirm`, each with a test that failed first except the race:
1. `ConfirmHostKey` takes the expected fingerprint before the front end holds the PromptAsk. Before, a listener that
   rewrote the message and confirmed its own value got the (real) key recorded.
2. `Respond` sends the answer under `a.mu`, so an answer racing the end of its session is always drained and wiped.
   No deterministic test: the window is between two lock holds.
3. A nil `PromptAnswer` is a cancel. Before, it was an empty password, tried three times.
4. `pausedPrompter` re-arms the handshake timer only if it was running, so a trust prompt on a later key exchange
   no longer closes a working connection 10 s after the answer.

Hardening notes 5–7 are fixed too:
5. `cleanRemote` treats U+2028/U+2029 like a newline (a space in single-line fields), on `feat/007b-sanitise`.
6. Every line of a keyboard-interactive notice carries `(user@host)`, on `feat/007b-sanitise`. Visible in the CLI:
   a multi-line server instruction now shows the label on each line.
7. `CheckName`, `CheckText`, `CheckTag` and `CheckKeyRef` reject bidi controls (U+061C, U+200E/F, U+202A–202E,
   U+2066–2069), on `feat/007b-hostkey-confirm`. Other format characters (the joiner in emoji) stay allowed.
   A stored catalog holding one now fails to load until it is removed.

### 2026-12-07 — spec 008 part 1 (Windows core) on `feat/008-windows-core`

Choices made inside the spec:
- TAZsh's own `known_hosts` is now checked before it is read or written, **on unix too**: a file another user owns
  (or, on Windows, that another account can access) is refused, even for a key it already holds.
- Windows: an existing `%AppData%\tazsh` or database that `Users` can read is refused with an `icacls` command, never
  re-permissioned. Nothing has been released for Windows, so no existing install should hit this.
- `SSH_AUTH_SOCK` unset on Windows means the OpenSSH agent pipe; `tazsh connect --dry-run` lists `ssh-agent` there,
  and a stopped agent service is skipped like a dead socket. There is no way yet to turn the agent off on Windows.
- `tazsh connect` reads the console size from stdout when stdin has none (Windows only reads it from an output handle).
- Not checked: whether a plain Windows console (conhost, not Windows Terminal) renders the remote's escape sequences;
  that needs `ENABLE_VIRTUAL_TERMINAL_PROCESSING` on stdout, which the spec does not mention. The manual check on
  Windows will show it.
- Tests that set `HOME` now also set `USERPROFILE`, so on Windows they never read the real `~\.ssh`.

### 2026-12-07 — spec 008 part 2 (skeleton and build) on `feat/008-gui-skeleton`, stacked on part 1

Choices made inside the spec:
- **`gui/` is its own Go module** (`github.com/anasaljboor/tazsh/gui`, `replace` to `../`). Wails needs cgo and
  GTK 4 / WebKitGTK 6.0 headers on Linux, WebKit on macOS; one module would make the core's `make test lint sec` need
  them on every runner. The gui module is linted, gosec'd and govulncheck'd by `make gui-lint gui-sec` in the `gui` job.
  Its Go packages are listed by name, not `./...`: `gui/frontend/node_modules` contains Go files.
  CGO for `gui/` only was approved on 2026-12-07: `docs/decisions/2026-12-07-cgo-for-gui.md`; `make nocgo` (CI, three
  platforms) keeps the core cgo-free.
- **Wails v3.0.0**, the latest v3.0.x as the spec says; v3.1.0 is out too. Moving to it is a one-line change, later.
- **TypeScript 6.0.3**, not 7: typescript-eslint (`<6.1`) and svelte-check (`^5 || ^6`) do not support 7 yet.
- **Playwright runs in the installed Chrome** (`channel: "chrome"`; all three runners have it). Its own browsers come
  from a CDN, which `approved_network` does not cover. The app's real engines (WebKit, WebKitGTK, WebView2) are covered
  by the manual check.
- **No `gui/bind` yet**: it would be an empty package. Part 3 adds it, with `make test lint sec` running its tests.
- **`@wailsio/runtime` is not added yet**: nothing calls Go until the bridge (part 3), which pins it to the Go module's version.
- `make proto` now needs `gui/frontend/node_modules` (the protobuf-es plugin); the Makefile runs `npm ci` when the
  lock file changes, and the `check` job installs Node.
- macOS builds set the deployment target to 13.0 (what Go 1.26 targets), so the linker does not warn on every cgo object.
- CI e2e once hung in `docker compose up --wait` (both services pulled the same image at once; no container started):
  `make e2e` now pulls the image once first, bounds `up` (60 s, then logs and `down -v`) and `go test` (5 min), and every CI job has `timeout-minutes`.

Open question for part 4 (not blocking part 2): Vitest component tests for the sidebar and dialogs need a DOM.
`jsdom` or `happy-dom` (dev only), or Vitest browser mode (`@vitest/browser-playwright`, in the installed Chrome).
None is in `approved_dependencies`. I will ask before part 4.
Resolved 2026-12-08 in part 4 (`feat/008-screens`): the owner chose `jsdom`; added to the spec's approved list.

### 2026-12-07 — spec 008 part 3 (the bridge) on `feat/008-bridge`

Choices made inside the spec:
- **Back-pressure is by acknowledgement.** Wails' event emit never blocks (it queues into the WebView), so "the
  frontend catching up" is only visible if the frontend says so: after xterm has written a `SessionData`, the frontend
  calls `Ack(session, bytes)`. At most 256 KiB of a session's output is in flight; beyond that the bridge's listener
  blocks, `app/`'s batcher blocks, and the session stops reading from the server (its output waits in the SSH window).
  Nothing is dropped. One session holding back does not slow another.
- **The `app/` hook** is `SessionDone(id)`, plus a clarified `Subscribe` contract: a listener may block on
  `SessionData`, and must stop when `SessionDone` closes. Without it, closing a session whose output is held hangs:
  x/crypto's `Session.Wait` waits for the stdout copy, which is blocked in the listener.
- **Errors:** a failed call rejects in the frontend with `cause = {"error": base64 pb.Error}` (Wails' default error
  marshaller, no custom option). `src/bridge.ts` turns it into `CallFailed`, whose `error.code` is what screens branch on.
- **Close:** the bridge's `close` is not a method (the frontend cannot call it); `main` runs it when the window closes
  and on shutdown. It ends the sessions this window opened, releases held output first, and closes at once a session
  whose `session.open` finishes after the window closed.
- **Prompt answers:** the bridge zeroes its `[]byte` copy, and `app/` zeroes the decoded one. Not zeroable: the JSON
  request Wails parsed and the JavaScript base64 string (both immutable strings); part 5's dialog clears its field.
- **Wails names are tested:** `gui/main_test.go` reads the method path and event name from `frontend/src/wails.ts`
  and calls Wails' real bindings with them (base64 arguments, the error's wire shape). Breaking the path in
  `wails.ts` makes it fail. It needs cgo, so it runs in `make gui-test`; `gui/bind`'s own tests need none and run in
  `make test`.
- `osUser()` moved from `cmd/tazsh` to `app.OSPaths{}.User()`, so the CLI and the desktop app share it.
- Not checked: that Wails fires `WindowClosing` on all three platforms (the manual check will show it), and the bridge
  in a real window: nothing calls it until part 4's screens.

### 2026-12-08 — spec 008 part 4 (screens) on `feat/008-screens`

Choices made inside the spec:
- **No prompts yet:** `session.open` goes with `interactive: false` until part 5's dialogs, so an unknown host key
  fails with the app's "connect once from a terminal" error; a `PromptAsk` that still arrives is cancelled.
  Resolved 2026-12-08 in part 5 (`feat/008-dialogs`): sessions open with `interactive: true`; prompts are dialogs.
- **Search** is a substring match of every term on path, address and tags, not the TUI's fuzzy ranking (a `shortcut:`
  in `src/catalog.ts`). If both front ends must rank the same way, search moves into `app/`.
- **Group env** is the group's own setting, as the TUI shows it: a coloured dot plus the env word (colour and text).
- **Keys:** arrows, Right/Left to open and close, typing starts the search, Enter connects, F6 switches between hosts
  and terminal, Cmd+W (macOS) or Ctrl+Shift+W (elsewhere; Ctrl+W is the shell's delete-word) closes the session,
  `?` in the hosts lists the keys.
- **Another host while one is open:** a bar asks "Close X and connect to Y?", Cancel focused, Escape cancels.
- **Playwright mocks the bindings at Wails' HTTP endpoint** (`tests/fake.ts` answers `POST /wails/runtime` and sends
  events through `_wails.dispatchWailsEvent`), so the built app runs unchanged, with no test hook in it.
- **Goldens are macOS only** (dark and light): system fonts differ per OS. Linux and Windows goldens come once fonts
  are bundled.
- Fonts: Inter and JetBrains Mono are approved as files, but the only approved network is the npm registry.
  Options: `@fontsource/inter` and `@fontsource/jetbrains-mono` from npm (a package each), or the owner commits
  the files. System fonts until then (a `shortcut:` in `src/theme.css`).
  Resolved 2026-12-08 in #18: the owner chose `@fontsource/inter` and `@fontsource/jetbrains-mono` (5.3.1, OFL,
  no dependencies), weights 400/600/700 and 400/700, bundled; `main.ts` waits for the mono font before xterm opens.
- The catalog loads once at start; a host added from the CLI shows after a restart (010 brings editing in the GUI).

### 2026-12-08 — spec 008 part 5 (dialogs) on `feat/008-dialogs`

Choices made inside the spec:
- **One question per keyboard-interactive dialog:** `app/` sends each server question as its own `PromptAsk`, after a
  `Notice` with the server's text. The dialog shows the latest notice of this connect above its one field.
- **Errors with their own dialog:** `HOST_KEY_MISMATCH`, `KEY_FILE_UNREADABLE`, `KEY_PASSPHRASE_WRONG` (with Try
  again) and `AUTH_FAILED` (with what was tried). Every other connect error stays in the tab bar and status line.
- **PROD is checked with `host.resolve` at connect time,** not from the catalog loaded at start, so a change made
  from the CLI is seen. On "close the open session and connect another", PROD is asked before the open one closes.
- **Focus:** the window is `inert` while a dialog is open (nothing behind it takes keys or clicks), Tab wraps inside
  the dialog, and focus goes back to where it was when the last dialog closes. Chrome drops focus inside a subtree
  that becomes inert, so the App records it before the first dialog opens.
- **Questions of a session that ended are dropped** (an answer could no longer be used).
- **Secrets:** the answer's bytes are zeroed after `Respond`, and the field is emptied on submit and on close.
  The JS string a password field holds cannot be wiped (as part 3 noted for the base64 copy).
- Not checked: the dialogs in WebKit, WebKitGTK and WebView2 (`inert` needs Safari 15.5+; macOS 13 has 16), and the
  manual check through the e2e bastion.

### 2026-12-08 — spec 008 part 6 (WebView security) on `feat/008-webview-security`

Choices made inside the spec:
- **CSP** is a `<meta>` tag the Vite build adds to `index.html` (the dev server is left without one: its HMR
  client is inline). Everything is `'self'`. Frames, workers, objects, `<base>` and form posts are `'none'`.
  Fonts are never inlined as `data:` URLs.
  - One exception, approved by the owner: `style-src-elem 'self' 'unsafe-inline'`, because xterm.js writes
    `<style>` elements for cell size and colours. See `docs/decisions/2026-12-08-csp-style-elements.md`.
- **Navigation:** Wails v3.0.0 has no hook that can refuse a navigation or a new window. So the page itself:
  - turns `window.open` into a no-op;
  - stops file and URL drops (a drop would navigate the WebView);
  - stops clicks on links;
  - gives xterm a link handler that does nothing, so OSC 8 links from the server are not clickable.
- **Lint rules** in `gui/frontend/src`:
  - `{@html}`, `innerHTML`/`outerHTML`, `insertAdjacentHTML`, `createContextualFragment`, `DOMParser`,
    `document.write`;
  - `<iframe>`, `<frame>`, `<object>` and `<embed>`, in markup and through `createElement` (`<script>` too);
  - `eval`, `new Function`, and `console` (a log could carry a secret).
- **Dev tools** are off in release builds through Wails' `production` build tag, which `make gui` sets, on all
  three platforms.
- **Tests:** hostile strings (HTML payloads, and the terminal escapes from `app/clean_test.go`) go through the
  sidebar, search, tab, every dialog, the notice, the status line and the session's end. Rendering one host name
  with `{@html}` makes that test fail.
  - The CSP test checks that remote scripts, inline scripts, remote fonts, remote connections, frames and string
    evaluation are refused, and that no request leaves the page.
  - Terminal output with OSC 0/2/52/8 leaves the title, the clipboard and the page unchanged.
  - Playwright's own `evaluate` is exempt from the CSP, so eval is tested with a string `setTimeout`.
- Not checked: the CSP in WebKit, WebKitGTK and WebView2. Wails sends events by running script in the page
  natively, which a CSP does not govern on any of the three. The manual check will show whether events still
  arrive. Also not checked: navigation by drag-and-drop in the real engines.

### 2026-12-08 — security audit run-5 (the desktop app and its bridge)

Quick profile, scoped to `gui/` and the `app/` behaviour it relies on, at 3c9d5fc. Source review only: target code
was not run. Output is outside the repo (`~/security-audit-skill/TAZsh/run-5`). Result: 0 confirmed, 1
needs_validation, 10 hardening notes.
- **needs_validation:** a password or keyboard-interactive question from a host replaced while still connecting
  was shown under the new host's name, and the answer went to the old server. App labelled every PromptAsk with
  the tab on screen and ignored which session asked. A replaced session that was still connecting kept running
  until its own 10 s handshake timer ran out. Resolved 2026-12-08 on `feat/008-prompt-binding` (next entry).
- Found sound: server and catalog text always rendered as text; terminal escapes have no effect outside the
  terminal; the CSP and navigation guards; the PROD confirmation on every connect path; host-key trust bound to
  the shown fingerprint; no session outlives the window; no dev tools in release builds.
- Hardening notes 1, 2, 5 and 10 are fixed on `feat/008-prompt-binding`. Still open:
  - 3: the base64 answer string and JS strings cannot be zeroed (inherent to the JSON bridge).
  - 4: only the Makefile makes sure releases are built with `-tags production`.
  - 6: a pasted `ESC[201~` is not stripped, and multi-line pastes to PROD are not confirmed.
  - 7: server notices replace the status line, with nothing marking them as server text.
  - 8: `envName` throws on an Env value it does not know.
  - 9: the tab's env badge uses the catalog from startup.
  - The PROD confirmation exists only in the frontend; app/ does not enforce it.
- Needs a person: the CSP, events and `inert` in WebKit, WebKitGTK and WebView2 (the manual check before merge).

### 2026-12-08 — audit run-5 fixes on `feat/008-prompt-binding`, stacked on part 6

- **Which open asks.** Questions and notices come before session.open returns, so the session id cannot tie
  them to a tab. New proto fields: `SessionOpenRequest.open_ref` (the front end's name for the open, at most 64
  bytes), echoed on `PromptAsk.open_ref` and `Notice.open_ref`. Only fields were added; `buf breaking` passes.
  - Why not have app/ send the session id first: it would take a new event, and a front end would still have
    to match that event to its pending call. The ref ties events to the call directly.
  - App keeps each open in flight by its ref. A new open makes the others stale:
    - their questions are answered `{cancel: true}` at once and never shown, including one already waiting
      behind "Connect to PROD?";
    - their notices are dropped;
    - they are closed as soon as their session.open returns, as before.
  - Every dialog names the host of the open that asks: prompts and host keys through the ref, errors through the
    open that failed.
  - The current open's own questions still show while it connects: `src/App.test.ts` covers both cases.
  - The Playwright fake now echoes the ref, and the hostile-text test sends its keyboard-interactive question
    during the open, as app/ does.
- **Bridge.Call allowlist:** only the six methods the window uses (catalog.get, host.resolve, session.open,
  input, resize, close). Any other is INVALID_ARGUMENT on `method` and never reaches app/.
- **Respond:** an answer that fails to decode part-way has the decoded part wiped (`decodeAnswer`).
- **Ack:** output is acknowledged even if the event handler throws, so a session cannot stall for good; the
  error still propagates.
- **Held Enter:** a repeated Enter in a question's field is ignored, so a key held from the terminal cannot send
  an empty answer; a fresh press still submits.

### 2026-12-09 — `/ponytail-review` of spec 008 (gui/, gui/bind, internal/private, app/) on `fix/008-review`

Reviewed main at 62699df, parts 1–6 plus the audit fixes. Expected load: one person, one window, a catalog of
hundreds of hosts. Four bugs found, all fixed with a test that failed first:
- **⌘W quit the app on macOS.** Wails installs its default menu, whose File → Close Window takes ⌘W; a menu key
  comes before the page, so the session's key closed the window and ended every session. The same menu had
  View → Reload on ⌘R: the frontend would forget the sessions it opened, while they stayed open in Go with their
  output held and their questions unseen. Its Help → Learn More loaded https://wails.io into the window that holds
  the bridge.
  - Fix: `gui/main.go` sets its own menu: App, Edit and Window, without File, View and Help (`TestMenu`).
  - Manual check (macOS): ⌘W closes the session, ⌘Q quits, ⌘C/⌘V work in the dialogs' fields.
- **The server was told 80×24 on the first connect.** The terminal is hidden until there is a tab, so
  `term.size()` read xterm's default size; resizes while connecting are not sent. The pty stayed at 80×24 under
  a larger terminal. Fix: once session.open returns, App sends the terminal's size if it changed (Playwright
  test "the server learns the terminal's real size").
- **Windows default user was `DOMAIN\name`.** `user.Current().Username` carries the domain there, and that was
  the login name sent to servers that had no user set. Fix: `loginName` keeps the name after the backslash.
  Hosts and identities that set a user are unchanged (`TestLoginName`).
- Checked and left as is: `internal/private` on both platforms (an existing file or directory is never loosened
  silently; Check runs after every create); the bridge's hold, Ack and close paths; event order across `opening`;
  `log.Fatal` in `gui/main.go` (app.New fails only without Paths, so a user never sees it).
- Still open from audit run-5: hardening notes 3, 4, 6, 7, 8 and 9 (entry above).

### 2026-12-09 — GUI polish from the macOS manual check, on `fix/008-polish`

- **End text:** when a session ends, the banner and the status line show one sentence ("Session exited with code
  3."). Before, the status line still said "Connected to …".
- **Connect errors with a dialog** (host key mismatch, key file, passphrase, auth): the dialog keeps the full
  text. The banner and status line show a summary ("Host key mismatch — connection refused."). Errors without a
  dialog still show their full message, since nothing else shows it.
- **One period:** a message that already ends with "." gets no second one ("…again.." before).
- **Startup without a usable home folder:** with HOME pointing at a deleted folder, or empty, the WebView loaded
  nothing and the window stayed blank. The frontend never ran, so it cannot report this.
  - `gui/main.go` checks the home folder first (`homeProblem`). If there is a problem, it opens no window and shows
    a native error dialog naming the folder, with a Quit button.
  - When the home folder is fine but the catalog cannot be read (a database owned by another user, an unusable
    data folder), the window shows "TAZsh cannot read its hosts", the reason, and Try again. Before, it showed
    only the status line.
  - Not checked: the native dialog itself on screen. This session cannot inspect or capture windows, so it is a
    manual check on macOS (`env -u TAZSH_HOME HOME=/nonexistent ./bin/tazsh-gui`), and on Windows with
    USERPROFILE unset.

### 2026-12-09 — spec 009 Part 1 (tabs) on `feat/009-tabs`

- Spec 009 set to `status: ready` in this PR, built to its five decisions as written. Merging it approves them.
- `gui/frontend/src/layout.ts`: the tabs and their panes as plain JSON, changed only by `reduce`. The split tree
  type is there, but no action splits yet (Part 2). `keys.ts`: the key table for both platforms.
- Every connect opens a new tab. The 008 "close the open session and connect?" bar is gone. Each pane has its own
  xterm, status and opens; hidden tabs keep writing and acknowledging output.
- Open in this part, on purpose:
  - Decision 4's question when closing the window with 2 or more sessions. It needs a Go hook on WindowClosing and
    ⌘Q (ShouldQuit) and a way for the frontend to answer. It comes with Part 2, together with the tab-with-2-panes
    question. Until then, closing the window closes every session without asking, as in 008.
  - The macOS **Shell** menu. It comes once all of its items exist; until then the keys work without it.
  - Audit run-5 note 9: tab badges now come from the current catalog, not the one at startup. Nothing in the GUI
    reloads the catalog yet; editing (010) brings the reload.
