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
