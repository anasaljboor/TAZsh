---
id: 007
title: app/ API and protobuf contract; CLI and TUI moved onto it
status: ready
depends_on: [006]
approved_dependencies:
  - google.golang.org/protobuf
  - github.com/bufbuild/buf            # tool only, run pinned via `go run`, like golangci-lint
  - google.golang.org/protobuf/cmd/protoc-gen-go   # tool only
---

# 007 — app/ API and protobuf contract

## Goal

Create the single API every front end will use (`docs/ARCHITECTURE.md`, "Layers" and "The app API"), define its data in
protobuf, and move the existing CLI and TUI onto it. **No visible change:** every existing CLI output, TUI golden file,
exit code and e2e test stays exactly the same. The desktop GUI (008) and mobile bridge (017) build on this.

Today `cmd/tazsh` and `internal/tui` import `internal/core`, `internal/store`, `internal/importer` and `internal/sshx` directly.
After this spec they import only `app/` and the generated types.

## Part 1 — Contract (`proto/`)

- Layout: `proto/tazsh/v1/*.proto`, package `tazsh.v1`; Go code generated into `gen/go/tazsh/v1/` and **committed**.
- `make proto` runs `buf generate` (pinned via `go run`, no global installs); `make lint` also runs `buf lint`;
  CI fails if `make proto` produces a diff.
- Messages (names indicative):
  - Catalog: `Host`, `Group`, `Identity`, `Settings` (every field `optional`, so "not set, inherit" is explicit), `Defaults`, `Catalog` (+ `revision`).
  - Resolution: `EffectiveConfig` with `sources` per field and the `jump_chain`.
  - Paths and lookups: display paths, `Ref` (ID, path or bare name).
  - Import: `ImportRequest` (file bytes, group, update, dry_run), `ImportReport` (warnings with line numbers, added/updated/unchanged/skipped, tags added, identities added/reused).
  - Edits: `HostPatch`, `GroupPatch`, `IdentityPatch` with `optional` fields **plus** an explicit `unset` list
    (maps 1:1 to the CLI's `--user … --unset user,port`), tag add/remove lists.
  - Sessions (Part 4): `SessionOpen` (host ref, command, pty, size, term), `SessionInput`, `SessionResize`, events `SessionData`, `SessionClosed` (exit code, reason), `PromptAsk` / `PromptAnswer`.
  - `Error` with a stable `ErrorCode` enum: `NOT_FOUND`, `AMBIGUOUS` (with candidates), `INVALID_ARGUMENT` (with field), `CONFLICT`,
    `IN_USE` (with dependants), `NEWER_SCHEMA`, `AUTH_FAILED`, `HOST_KEY_MISMATCH`, `HOST_KEY_UNKNOWN`, `CONNECTION_LOST`, `UNAVAILABLE`, `INTERNAL`.
- Rules: fields are only ever added; never renumber or reuse a number (reserve removed ones). No secrets in any message
  except `PromptAnswer` for passphrases/passwords, which is documented as such.

## Part 2 — `app/` package

```go
type App struct { /* store, defaults, host keys, platform services */ }
func New(opts Options) (*App, error)          // Options: Paths, Prompter, Clock, ... (interfaces per ARCHITECTURE.md)
func (a *App) Close() error

// Typed methods (used in-process by CLI and TUI)
func (a *App) GetCatalog(ctx, *pb.GetCatalogRequest) (*pb.GetCatalogResponse, error)
func (a *App) ResolveHost(ctx, *pb.ResolveHostRequest) (*pb.ResolveHostResponse, error)
// lookup, import, host/group/identity add-edit-move-remove, session plan, ...

// Message form (used by bridges later; same behaviour)
func (a *App) Call(ctx, method string, req []byte) ([]byte, error)
func (a *App) Subscribe(l Listener) (unsubscribe func())
func (a *App) Respond(promptID string, answer []byte) error
```

- Every typed method has exactly one `Call` method name (`catalog.get`, `host.resolve`, `host.lookup`, `catalog.import`,
  `host.add`, `host.edit`, `host.move`, `host.remove`, `group.*`, `identity.*`, `session.plan`, `session.open`, …),
  registered in one table. Unknown method → `INVALID_ARGUMENT` naming it.
- `app/` owns: validation (via `core.Validate`), optimistic concurrency (store revision → `CONFLICT`), safe removal
  (`IN_USE` with the dependants), path formatting, key-path warnings (missing file, `.pub`) returned as structured warnings.
- Errors from `app/` are always `*app.Error` carrying an `ErrorCode`; `Call` encodes them as `pb.Error`.
- No front-end concerns in `app/`: no flag parsing, no printing, no colours, no terminal handling.

## Part 3 — Move the CLI and TUI onto `app/`

- `cmd/tazsh` (all commands except `connect`, which moves in Part 4) and `internal/tui` call only `app/` and the generated types.
- Output formatting stays in the front ends and must stay **byte-identical**: all existing CLI tests and TUI golden files pass unchanged.
- Enforce the boundary with golangci-lint `depguard`: `cmd/...` and `internal/tui/...` may not import `internal/core`,
  `internal/store`, `internal/importer` or `internal/sshx` (tests may import `internal/sshx/sshxtest`).

## Part 4 — Sessions and prompts through `app/`

- `session.plan` returns the resolved route and auth plan (what `connect --dry-run` prints today).
- `session.open` starts a session and returns a session ID; output and closure arrive as `SessionData` / `SessionClosed` events
  on `Subscribe`; input and resize are calls. Output is delivered in order, batched (default every 5 ms or 32 KiB, whichever first).
- Prompts (host-key trust, passphrase, password, keyboard-interactive) become `PromptAsk` events answered with `Respond`;
  in-process front ends may instead pass a `Prompter` in `Options` (the CLI keeps its current terminal prompts this way).
  A host-key **mismatch** is never a prompt: it is a `HOST_KEY_MISMATCH` error with both fingerprints and the file:line.
- Exit-code and message mapping from spec 005b stays exactly as is; it moves into `app/` as `SessionClosed` reasons and error codes.
- `tazsh connect` moves onto `app/`: raw mode, signal handling and terminal restore stay in `cmd/tazsh` (front-end concerns);
  everything SSH goes through the session API. The TUI keeps launching `tazsh connect` as a child process.

## Tests that must pass

Contract and app:
- every registered method: typed call and `Call` with encoded bytes give identical results (table-driven over the registry)
- every `ErrorCode` is produced by at least one test and survives the `Call` round trip with its details (candidates, field, dependants)
- unknown method → `INVALID_ARGUMENT`
- two concurrent edits from the same base revision → one succeeds, one `CONFLICT`
- `HostPatch` with a field both set and in `unset` → `INVALID_ARGUMENT`
- `make proto` is clean (no diff); `buf lint` passes

Sessions (in-process servers from `sshxtest`):
- open, input, output order preserved across batches, resize, close → `SessionClosed` with the remote exit code
- unknown host key → `PromptAsk`; `Respond` "yes" continues, anything else aborts; non-interactive → `HOST_KEY_UNKNOWN`
- mismatch → `HOST_KEY_MISMATCH` error, no prompt event
- rejected key everywhere → `AUTH_FAILED` listing what was tried, no key material in the error
- server vanishes → `SessionClosed` with `CONNECTION_LOST`
- no goroutines left after `App.Close`

Unchanged behaviour:
- all existing `cmd/tazsh` and `internal/tui` tests and golden files pass **without edits** to their expected output
- `make e2e` passes unchanged
- `depguard` rule in place and passing

## Out of scope

The Wails adapter (008), the gomobile adapter (017), TypeScript/Kotlin/Swift code generation (added when those front ends start),
vault, sync, workspaces.

## Done when

- `make test lint sec e2e` passes locally and in CI
- coverage of `app/` ≥ 85%
- `/ponytail-review` run and notes handled; the security-audit skill run once on the session part (it moves host-key handling behind a new API)
- stacked PRs: Part 1, Part 2, Part 3, Part 4; `status` set to `done` in the last one
