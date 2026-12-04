---
id: 005
title: Connect over SSH (jump chains, host keys, interactive shell)
status: done
depends_on: [004]
approved_dependencies:
  - golang.org/x/crypto        # ssh, ssh/agent, ssh/knownhosts
  - golang.org/x/term          # raw mode, terminal size, passphrase prompt
  - github.com/gliderlabs/ssh  # tests only: in-process SSH servers
  - github.com/creack/pty      # tests only: run connect inside a pseudo-terminal
---

# 005 — Connect over SSH

## Goal

`tazsh connect db-1` opens an interactive shell on the host, going through every jump host
from `core.Resolve`, checking host keys properly, and leaving the local terminal exactly as it found it.
After this spec TAZsh is usable every day.

This is the first code that reads key files and talks to the network. The security rules in CLAUDE.md apply in full.
**Any change to host-key handling is a stop-and-ask item.**

## Part 1 — Host keys (`internal/sshx/hostkeys.go`)

- **Two files:**
  - read-only: the user's `~/.ssh/known_hosts` (path injectable; tests never use the real one)
  - read-write: `$TAZSH_HOME/known_hosts` (same directory as the database, file `0600`)
  TAZsh **never writes to `~/.ssh`**.
- Build the `HostKeyCallback` with `x/crypto/ssh/knownhosts` over both files.
- **Known and matching** → continue silently.
- **Unknown host** (`KeyError` with empty `Want`):
  - interactive: print host, key type and `SHA256:` fingerprint, ask `Trust this host key? Type "yes" to continue:`.
    Only the exact answer `yes` continues. Then append the line (`knownhosts.Line` with the normalized address, `[host]:port` for non-22) to TAZsh's file.
  - non-interactive (stdin not a terminal): fail, telling the user to connect once interactively.
- **Mismatch** (`KeyError` with non-empty `Want`): fail with a loud message naming the host, the offered fingerprint,
  and the file and line of the known key. **No flag, prompt or env var overrides this.** The user fixes it by editing the file.
- **Revoked** (`RevokedError`): fail.
- Set `HostKeyAlgorithms` from the key types already known for that host, so a server offering a different key type
  than the one recorded is not reported as a mismatch (known `x/crypto` pitfall). Unknown host → library defaults.
- Every hop in a jump chain is checked the same way, with its own address.
- A host's address is letters, digits and `- . _ : %` only (`core.CheckAddress`, enforced by `core.Validate`, the importer
  and the callback itself). In a known_hosts line `,` `*` `?` `!` `@` and spaces are patterns and markers: trusting
  `db,*` would record the key for every port-22 host (security audit run-2, decided 2026-12-04).
- No `ssh.InsecureIgnoreHostKey()` anywhere, tests included (already a CLAUDE.md rule; `make lint` or a test should grep for it).

## Part 2 — Auth (`internal/sshx/auth.go`)

Per hop, using that hop's resolved user and identity:

1. **ssh-agent** if `SSH_AUTH_SOCK` is set: offer the agent's keys. If the hop has an identity whose public key
   (`KEYREF.pub`) can be read, offer only the agent key that matches it, like OpenSSH's `IdentitiesOnly`: other
   agent keys would use up the server's `MaxAuthTries` before the key file is tried (decided 2026-12-04).
2. **Identity key file** (`KeyRef`, `~` expanded at connect time): read only when the server asks for public-key auth
   and the agent could not satisfy it. Encrypted key → prompt `Passphrase for <keyref>:` (no echo, `x/term`).
   Missing file → clear error naming the identity and path.
3. **keyboard-interactive and password** as the last resort, prompting with no echo, only when interactive.
   Keyboard-interactive text comes from the server: every line is prefixed `(user@host) ` with the hop's names and
   control characters are shown escaped, so a jump host can neither drive the terminal nor pass its question off as
   the target's (like OpenSSH 8.4+). The name and instruction are shown, never answered (decided 2026-12-04).

Rules:
- Key bytes, passphrases and passwords live only in memory, only during auth. Zero the byte slices after use (best effort). Never log them, never put them in errors.
- Prompts go through an injectable `Prompter` interface so tests can answer them and non-interactive runs can refuse.
- At most 3 passphrase/password attempts per hop.
- No agent forwarding (`ponytail:` upgrade path is a per-host opt-in setting, its own spec).

## Part 3 — Dialing the chain (`internal/sshx/dial.go`)

```go
func Dial(ctx context.Context, cfg core.EffectiveConfig, opt Options) (*Client, error)
```

- Connect to the first entry of `JumpChain` over TCP, then each next hop through the previous client's `Dial("tcp", …)`
  wrapped with `ssh.NewClientConn`, ending at the target. No `ProxyCommand`, no external `ssh` binary.
- Timeout per hop: 10 s for TCP + handshake (configurable in `Options`). `ctx` cancels the whole chain.
- Errors name the hop: `jump 1/2 (acme / bastion, 10.0.0.1:22): handshake: …`.
- Keepalive: `keepalive@openssh.com` every 30 s on the target connection; 3 missed replies → close with an error.
- Closing the `Client` closes every hop in reverse order. No goroutine leaks (check with a test that counts goroutines or uses `goleak`-style comparison without the dependency).

## Part 4 — Session and CLI (`internal/sshx/session.go`, `cmd/tazsh/connect.go`)

```
tazsh connect HOSTREF [--dry-run] [-t] [-- COMMAND [ARGS...]]
```

- **Interactive shell** (no COMMAND): request a PTY with local `TERM` (default `xterm-256color`) and the local window size,
  put the local terminal in raw mode, pipe stdin/stdout/stderr, forward `SIGWINCH` as window-change.
  **Restore the terminal on every exit path:** normal exit, remote close, error, `SIGINT`/`SIGTERM`, panic in the session goroutines.
- **Remote command** (`-- COMMAND`): run it without a PTY unless `-t` is given; stdout/stderr stay separate.
- **Exit code:** see the table in [005b](005b-connect-fixes.md#2-exit-codes-and-messages) (remote status; 255 for a
  signal-killed command or a lost session; 1 before a session started; 128+N on SIGTERM/SIGHUP; 2 for bad usage).
- `--dry-run`: print the resolved chain (`you → acme / bastion (deploy@10.0.0.1:22) → db-1 (deploy@10.0.0.5:22)`)
  and the auth that would be tried, without touching the network or any key file.
- Before connecting, print one line to stderr: `connecting to acme / prod / db-1 (PROD) via acme / bastion`.
  For prod hosts print `PROD` in uppercase (and red when stderr is a terminal and `NO_COLOR` is not set).
- `ls` and `host show` unchanged.

## Part 5 — E2E (`e2e/`, `make e2e`)

- `e2e/docker-compose.yml` with `linuxserver/openssh-server` containers:
  - `bastion` on networks `public` and `private`, `target` on `private` only (unreachable from the host directly)
  - fixed test keys generated in `e2e/testdata/` at test start (never committed private keys from real hosts)
- Tests behind the `e2e` build tag; `make e2e` runs `docker compose up -d --wait`, `go test -tags e2e ./e2e/...`, then `down -v`.
  They build a catalog with the spec 004 CLI (`group add`, `host add`, `identity add`) in a temp `TAZSH_HOME`.
- CI: run `make e2e` on `ubuntu-latest` only (macOS runners have no Docker).
- Remove the `ponytail:` stub comment on the `e2e` Makefile target.

## Tests that must pass

Unit (in-process `gliderlabs/ssh` servers, temp dirs, fake keys generated in the test):
- direct connect with an unencrypted key file → shell command output and exit code
- encrypted key: correct passphrase via test `Prompter` → ok; three wrong → error, no key bytes in the error text
- agent: keys from an in-test `agent.NewKeyring` served on a temp unix socket → ok without reading the key file
- identity's public key in the agent → only that key is offered (server logs attempt order); not in the agent → no
  agent key is offered, the key file logs in
- password fallback via `Prompter` → ok; non-interactive → refused, no prompt
- jump chain of two in-process servers (with `direct-tcpip` enabled) → reaches the target; each hop uses its own user
- error on hop 2 → message names hop 2
- unknown host, answer `yes` → line written to TAZsh `known_hosts` (`0600`), second connect silent
- unknown host, answer `y` or `no` → aborted, nothing written
- unknown host, non-interactive → error, nothing written
- mismatch against TAZsh file and against the "user" known_hosts fixture → error with fingerprint and file:line, no prompt
- host recorded with ed25519 while the server also offers RSA → no false mismatch
- the user known_hosts fixture is byte-identical after every test
- `ctx` cancel during dial → returns promptly, all hops closed
- no goroutines left after `Client.Close`
- repo has no `InsecureIgnoreHostKey` outside this test's own grep

CLI:
- `connect --dry-run` prints the chain and opens no connection (server counts zero accepts)
- `connect h -- sh -c 'exit 3'` → tazsh exits 3
- `connect` unknown host ref → exit 1 with lookup error
- inside a `creack/pty` pseudo-terminal: after an interactive session ends (normally, and by the server closing), the pty's
  termios state equals the state before connecting

E2E:
- connect through `bastion` to `target`, run `echo ok` → `ok`
- direct connect to `target` from the host fails (proves the network isolation works)
- first connect trusts the key (`yes` piped through the test prompter), second is silent
- remote exit code propagates

## Out of scope

Port forwarding, SFTP, agent forwarding, multiple tabs, the TUI, the vault, `ProxyCommand`, `ControlMaster`-style connection reuse.

## Done when

- `make test lint sec` passes locally and in CI; `make e2e` passes locally (Colima/Docker) and on ubuntu CI
- coverage of `internal/sshx` ≥ 80%
- `/ponytail-review` run and its notes handled
- `security-audit` skill run once on `internal/sshx` (it is a milestone that changes host-key handling, per CLAUDE.md);
  confirmed findings fixed or filed as issues before merge
- stacked PRs: Part 1, Part 2, Part 3, Part 4, Part 5; `status` set to `done` in the last one
