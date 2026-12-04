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
