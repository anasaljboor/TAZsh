---
id: 005b
title: Connect fixes from manual testing
status: ready
depends_on: [005]
approved_dependencies: []
---

# 005b — Connect fixes from manual testing

## Goal

Spec 005 passed manual testing against real OpenSSH containers (terminal restore on every exit path,
host-key mismatch, jump chains). Testing found a few rough edges. Fix them before the TUI (006) builds on `connect`.

Small spec: one PR. Bug fixes start with a failing test (CLAUDE.md).

## 1. Rejected key crashes auth (bug)

**Found:** the e2e key was regenerated while the containers kept the old `authorized_keys`. The bastion rejected the key and tazsh failed with
`handshake: ssh: handshake failed: ssh: unexpected message type 51 (expected 60)`.

**Expected:** a rejected key is normal (wrong key, not installed yet, rotated). tazsh must either try the next method
(key file after agent, then keyboard-interactive/password when interactive) or end with a clear error:

```
tazsh: connect lab / target: jump 1/1 (lab / bastion, 127.0.0.1:22220): authentication failed for tazsh (tried: ssh-agent, key /path/id_ed25519 (identity e2e))
```

- Find why a `publickey` failure reaches the library as a protocol error (look at the `ClientAuthCallback` stage order in `internal/sshx/auth.go` and what each stage returns after a rejection).
- Failing tests first, with an in-process server that **rejects every public key**:
  - agent offers a key → rejected → key file offered → rejected → non-interactive → clean "authentication failed" error listing what was tried
  - same with a `Prompter` that answers a password the server accepts → connects
  - the error text never contains key material
- Exit code for auth failure: 1.

## 2. Exit codes and messages

Decided (2026-12-04), so tazsh behaves like `ssh` where it matters for scripts:

| Situation | Exit code | Message |
|---|---|---|
| Remote command exits N | N | none |
| Remote command killed by a signal | 255 | `remote command killed by signal X` (unchanged) |
| Session lost mid-way (server or a jump host vanished, no exit status) | 255 | `connection to <host path> lost` (replaces "the remote side closed the session without an exit status") |
| Could not connect / auth failed / host-key refused (before a session started) | 1 | as today, naming the hop |
| tazsh got SIGTERM or SIGHUP | 128 + signal (143, 129) | `tazsh: interrupted (SIGTERM)` (replaces `session: context canceled`) |
| Bad usage | 2 | unchanged |

- Update the exit-code section of `docs/specs/005-connect.md` to point at this table.
- Terminal restore behaviour must not change. The existing pty tests must still pass, plus one for SIGTERM.
- CLI tests for each row (use the in-process servers; for "session lost", close the server's TCP connection mid-session).

## 3. E2E reliability

- **Wait for sshd, not just Docker.** The image's healthcheck reports healthy before `sshd` accepts connections with the current keys.
  Add a wait to `make e2e` (and to the e2e test setup) that polls `ssh-keyscan -T 2 -p 22220 127.0.0.1` until it returns a key, max 30 s.
- **Fresh containers for a fresh key.** `make e2e` regenerates `e2e/testdata/id_ed25519`, so it must always `down -v` before `up`,
  so the containers never keep an old `authorized_keys`.
- **Host-key mismatch e2e test:** connect and trust, recreate the containers (new host keys), connect again →
  non-zero exit, output contains `HOST KEY MISMATCH`, both fingerprints and `known_hosts:1`; no prompt; the user known_hosts fixture is unchanged.
- **Auth-rejected e2e test:** point the identity at a second, unauthorized key → clean "authentication failed" error, exit 1.
- Delete the untracked `e2e/check-hostkeys.sh` once the mismatch test covers it.

## 4. Import with nothing to import

`tazsh import` on a file that yields no hosts prints only `dry run: nothing saved` (or nothing useful without `--dry-run`).

- Always print a summary line first, e.g. `0 hosts found in ~/.ssh/config (1 warning)`, then the warnings, then the report.
- With 0 hosts and no `--dry-run`: do not create or touch the database; say `nothing to import`.
- Test: a config containing only an `Include` line.

## Out of scope

The TUI, port forwarding, any change to host-key policy.

## Done when

- `make test lint sec` and `make e2e` pass locally and in CI
- one PR; `status` set to `done` in it
