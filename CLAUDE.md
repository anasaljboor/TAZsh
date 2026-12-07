# CLAUDE.md

TAZsh is an open-source, local-first SSH client and terminal, in the spirit of Termius.
The point of the product is **host organization**: groups, inherited settings, identities, tags,
jump hosts and saved port forwards, on top of a solid terminal.

Build order: **TUI first (Bubble Tea), GUI later (Wails)**. Both sit on the same Go core.

Go module: `github.com/anasaljboor/tazsh`. Binary: `tazsh`.

## Stack

- Go (latest stable). No CGO, except in gui/ (Wails needs it on macOS and Linux); approved 2026-12-07, see docs/decisions/.
- SSH: `golang.org/x/crypto/ssh` (+ `x/crypto/ssh/agent`, `x/crypto/ssh/knownhosts`)
- SFTP: `github.com/pkg/sftp` (later)
- Local shell: `github.com/creack/pty`
- `~/.ssh/config` import: own stdlib parser in `internal/importer` (it must never read files; see docs/NOTES.md 2026-12-03)
- Storage: SQLite via `modernc.org/sqlite` (pure Go)
- Vault crypto: `filippo.io/age` or `x/crypto/nacl/secretbox` + `x/crypto/argon2`
- TUI: `charm.land/bubbletea/v2`, `charm.land/lipgloss/v2`; tests with `teatest/v2` (v2: v1 queries the terminal at init in every command, spec 006)
- GUI (spec 008): Wails v3 + Svelte (TypeScript) + xterm.js, on macOS, Linux and Windows

Do not add a dependency without saying why in the PR description. Prefer stdlib.

## Layout

```
cmd/tazsh/     entrypoint, flags, wiring only
internal/core/          domain: Host, Group, Identity, Tag, PortForward, settings inheritance
internal/store/         SQLite persistence, migrations
internal/vault/         encryption, master password, key material   (SECURITY-CRITICAL)
internal/sshx/          connect, ProxyJump chains, port forwards, known_hosts
internal/importer/      ~/.ssh/config import
internal/tui/           Bubble Tea UI, no business logic
app/                    the app API: use cases every front end calls, typed and via Call (spec 007)
proto/tazsh/v1/         protobuf contract of the app API (spec 007); fields only added, never renumbered
gen/go/                 code generated from proto/ by `make proto`, committed, never edited by hand
gui/                    Wails app (phase 2), calls internal/* only through a thin API
docs/                   specs/, DESIGN.md, decisions/
testdata/               fixtures, sample ssh configs (fake hosts only)
```

Rules:
- `core` imports nothing from `tui`, `gui`, `store` or `sshx`. UI layers never touch SQL or crypto directly.
- Settings inheritance lives in one place: `core.Resolve(host) -> EffectiveConfig`.
  Order: host overrides group, group overrides parent group, parent group overrides defaults.

## Commands

```
make test        # go test -race ./...
make lint        # golangci-lint run
make sec         # gosec ./... && govulncheck ./...
make e2e         # spins up openssh-server test containers, runs ./e2e/...
make run         # go run ./cmd/tazsh
make proto       # buf generate into gen/go (CI fails if it changes anything)
```

A task is done only when `make test lint sec` passes. Run `make e2e` for anything in `sshx/`.

## How to work

- One feature per branch/PR. Read the spec in `docs/specs/` first; if there is no spec, write a short one and stop for review.
- Write table-driven tests first for `core` and `importer`, then implement.
- Keep PRs small. If a change touches more than ~400 lines, split it.
- Wrap errors with context: `fmt.Errorf("resolve host %q: %w", name, err)`. No panics outside `main`.
- Never use real company, client or person names anywhere in the repo (code, tests, fixtures, docs, specs, commit messages, PR text). Use neutral names like acme, homelab, example.test, 10.0.0.x, 192.0.2.x.
- No global state. Pass dependencies explicitly.
- Use `codegraph_explore` to find symbols, callers and the impact of a change before grepping or reading whole files.
- If something is unclear, ask. Do not invent product behaviour.
- Follow `docs/ARCHITECTURE.md`: front ends (CLI, TUI, GUI, mobile) call only the `app/` API; no business logic in front ends or adapters.
- The protobuf contract changes only compatibly (add fields and enum values; never remove, rename, renumber or retype; `reserved` for removed numbers). An incompatible change needs a new package (`tazsh.v2`), and is a stop-and-ask item.
- Text from remote servers is untrusted: it goes through `app/`'s sanitiser before any front end shows it.
- Local-first: never add an account, telemetry, or a dependency on a TAZsh-run server. Sync stays optional, end-to-end encrypted, over transports the user chooses.

## Keep going vs. stop and ask

Default: keep going. Work through the current spec, then pick the next spec in `docs/specs/` marked `status: ready`.
Commit on a feature branch after each green step (`make test lint`). Never commit to `main` directly.

Stop and ask only when:
- a change touches `internal/vault/`, host-key verification, or the vault file format
- you want to add a new dependency
- a spec is ambiguous or contradicts this file or `docs/DESIGN.md`
- the same test still fails after two different fix attempts
- `make sec` reports something you cannot fix without weakening a rule below
- you would need network access other than Go modules and the e2e containers
- you are about to delete or rewrite more than ~200 lines of existing code

When you stop, leave a short note in `docs/NOTES.md`: what you tried, what is blocking, the options you see.

## Ponytail

Ponytail is active. Keep code minimal and mark every deferred shortcut with a `ponytail:` comment
naming the upgrade path. Run `/ponytail-review` before opening a PR and `/ponytail-debt` at the end of each milestone.

Ponytail does **not** apply to:
- `internal/vault/` and host-key verification in `internal/sshx/`: correctness and safety over brevity, no shortcuts.
- GUI visual design: follow `docs/DESIGN.md`, not the most minimal markup.

## Security rules (non-negotiable)

- Never disable host-key checking. No `ssh.InsecureIgnoreHostKey()` anywhere, including tests (tests use their own known_hosts fixture).
- Secrets (private keys, passwords, passphrases) exist in plaintext only in memory, only as long as needed. Never log them, never put them in error messages, never write them to disk unencrypted.
- The vault format is versioned. Any change to `internal/vault/` needs a decision record in `docs/decisions/` and is reviewed by a human line by line.
- Never read the real `~/.ssh`, the real vault, or connect to real hosts during development or tests. Use `testdata/` and the e2e containers only.
- No telemetry, no network calls except the SSH connections the user starts.

## Security audits

- The `security-audit` skill (Cloudflare) is installed for this project. Do not run it on every PR; it is a heavy multi-agent audit.
- Run it at the end of each milestone, and always before a release that changes `internal/vault/` or `internal/sshx/`.
- Output stays outside the repo (default `~/security-audit-skill/<repo>/`). Never commit audit output.
- Every `confirmed` finding becomes a GitHub issue plus a failing test before the fix. Re-check `needs_validation` findings by hand.

## Testing

- Unit: `core`, `importer`, `store` (in-memory SQLite).
- SSH: in-process server (`gliderlabs/ssh`) for unit tests; `linuxserver/openssh-server` containers for e2e (connect, ProxyJump through a bastion, local/remote forwards, known_hosts mismatch must fail).
- TUI: `teatest` golden-file tests for the main screens.
- Bug fix = failing test first.

## GUI (phase 2)

- Design source of truth is `docs/DESIGN.md`. Read it before touching `gui/`.
- Use the frontend-design / Impeccable skills for UI work. No default component-library look.
- Environments must be visually distinct (prod vs staging vs dev) everywhere a host appears.
- Keyboard-first: every action reachable without the mouse.

## Out of scope for now

Cloud sync, mobile, teams/sharing, AI features in the terminal. Do not build toward them unless a spec says so.
