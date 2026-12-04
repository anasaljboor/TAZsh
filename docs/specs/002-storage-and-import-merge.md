---
id: 002
title: Storage, import merge and a minimal CLI
status: done
depends_on: [001]
approved_dependencies:
  - modernc.org/sqlite
---

# 002 — Storage, import merge and a minimal CLI

## Goal

Make the catalog from spec 001 survive restarts. Save and load it in SQLite, merge an ssh config
import into an existing catalog without duplicating hosts, and add two CLI commands so the user
can try it for real: `tazsh import` and `tazsh ls`.

No vault, no SSH connections, no TUI. Keys are still only referenced by path (`KeyRef`).

## Part 1 — Catalog validation and IDs (`internal/core`)

1. `func Validate(c *Catalog) error`: one function that checks the whole catalog, so storage and merge
   never save something `Resolve` would reject. It checks:
   - every `GroupID`, `ParentID`, `IdentityID`, `JumpHostID` points to something that exists
   - no group cycles, group depth ≤ 10
   - every host resolves (reuse `Resolve` with zero `Defaults`; do not duplicate the cycle/depth rules)
   - IDs in the maps match the `ID` field of their value
   - names are not empty; `Address` is not empty
   - `KeyRef` does not contain key material: reject anything containing `-----BEGIN` or longer than 4096 bytes
   Return all problems at once (use `errors.Join`), each naming the IDs involved.
2. `func NewID(kind string) string`: `kind` is `"h"`, `"g"` or `"i"`; returns e.g. `h_` + 26 chars
   from `crypto/rand` (base32, lowercase, no padding). Stable, opaque, never reused.
   Importer IDs like `host:alias` are temporary and must never reach storage (see Part 3).

## Part 2 — SQLite store (`internal/store`)

```go
func Open(path string) (*Store, error)
func (s *Store) Close() error
func (s *Store) Load(ctx context.Context) (*core.Catalog, core.Defaults, Revision, error)
func (s *Store) Save(ctx context.Context, c *core.Catalog, d core.Defaults, base Revision) (Revision, error)
func DefaultPath() (string, error)
```

- **Whole-catalog save.** `Save` validates with `core.Validate`, then replaces all rows in one transaction.
  Configs are tens to hundreds of hosts, so this is fast enough and much simpler than per-row updates.
  `ponytail:` comment naming the upgrade path (per-row writes) if it ever gets slow.
- **Optimistic concurrency.** `Revision` is a counter in a `meta` table. `Save` fails with `ErrConflict`
  if the stored revision is not `base`. The TUI and GUI may later run at the same time; this stops one
  silently overwriting the other.
- **Schema.**
  - tables: `groups`, `hosts`, `host_tags`, `identities`, `defaults`, `meta`
  - every `Settings` field is a nullable column (NULL = inherit), so nil vs. set round-trips exactly
  - foreign keys on (`PRAGMA foreign_keys = ON`)
  - `PRAGMA journal_mode = WAL` and `busy_timeout = 5000`
- **Migrations.** Embedded `.sql` files (`internal/store/migrations/0001_init.sql`, …) applied in order,
  version tracked with `PRAGMA user_version`. Forward only.
  Opening a database with a newer version than the code knows → `ErrNewerSchema`, do not touch it.
- **Location.** `DefaultPath()` = `$TAZSH_HOME/tazsh.db` if set, else `os.UserConfigDir()/tazsh/tazsh.db`. The directory must be private: `Open` refuses one owned by another user or writable by group or others, and a database path that is not a regular file you own (decision 2026-12-04, #17).
  Create the directory `0700` and the file `0600`. If the file exists with looser permissions, tighten them and log nothing secret.
- **No secrets.** The store only ever holds what `core` holds. No key bytes, no passwords. `Validate` enforces it.
- **Errors.** A corrupt or non-SQLite file → clear error naming the path; never delete or overwrite it.

## Part 3 — Merging an import (`internal/core`)

```go
type MergeOptions struct {
    GroupName string // target top-level group, e.g. "Imported"
    Update    bool   // overwrite changed hosts instead of skipping them
}

type MergeReport struct {
    Added, Updated, Unchanged, Skipped []string // host names
    IdentitiesAdded, IdentitiesReused  []string // KeyRefs
    Warnings []string
}

func MergeImport(base *Catalog, groups []Group, hosts []Host, ids []Identity, opt MergeOptions) (*Catalog, MergeReport, error)
```

Pure function: returns a new catalog, never mutates `base`. The CLI passes `importer.ImportResult` fields in.

Rules:
1. **Target group:** reuse an existing top-level group named `GroupName`; otherwise create it. Re-importing the same file lands in the same group.
2. **Hosts** are matched by `Name` **inside the target group only**.
   - no match → added with a new ID
   - "Same" and "update" cover only what an ssh config can carry: `Address`, `User`, `Port`,
     `IdentityID`, `JumpHostID`. `Env` and `Tags` exist only in TAZsh: never compared, never overwritten.
     (Decided 2026-12-04, so a re-import never drops a host's prod mark.)
   - match, same address and settings → unchanged
   - match, different → updated if `Update`, else skipped (reported, existing host untouched)
   - tags and the user's manual edits to a skipped host are never lost
   - `ponytail:` hosts the user moved to another group are not matched and get re-added; upgrade path is matching on an import fingerprint
3. **Identities** are matched by `KeyRef` across the whole catalog: same key path → reuse the existing identity.
4. **Every temporary importer ID** (`host:…`, importer group and identity IDs) is replaced with a `NewID`,
   and `JumpHostID` / `IdentityID` references are rewritten to match.
5. The result must pass `Validate`; if it does not, return the error and no catalog.

## Part 4 — Minimal CLI (`cmd/tazsh`)

Stdlib `flag` only, no CLI framework.

```
tazsh import [--group NAME] [--update] [--dry-run] FILE
tazsh ls
tazsh version
```

- `import`: parse FILE with `importer.ImportSSHConfig`, `MergeImport`, `Save`. Print the importer warnings
  (with line numbers) and the `MergeReport`. `--dry-run` prints the report and saves nothing. `--group` defaults to `Imported`.
  FILE is required; never default to `~/.ssh/config` silently. `-` reads stdin.
- `ls`: load and print the group tree. One line per host:
  `name  user@address:port  [env]  via jump1 > jump2  #tag #tag`, using `Resolve`. Mark prod hosts
  with `[PROD]` in uppercase so they stand out even without colour. Unresolvable hosts print the error instead of crashing.
- Exit codes: 0 ok, 1 error, 2 bad usage. Errors go to stderr.
- `Defaults`: `User` = current OS user, `Port` = 22, unless already stored.

## Tests that must pass

All tests use `t.TempDir()` for databases and `TAZSH_HOME`. Never the real config dir or `~/.ssh`.

Core:
- `Validate` reports a missing identity, a missing jump host and a group cycle in one call
- `Validate` rejects a `KeyRef` containing `-----BEGIN OPENSSH PRIVATE KEY-----`
- `NewID` returns 1000 unique IDs with the right prefix and length
- merge into an empty catalog → all added, IDs are not `host:…`
- merge the same file twice → second run all unchanged, no duplicates
- changed `HostName` with `Update=false` → skipped, existing host untouched; with `Update=true` → updated
- host in the import with `ProxyJump bastion` → after merge `JumpHostID` is the bastion's new ID and `Resolve` works
- `IdentityFile` already used by an existing identity → reused, not duplicated
- existing top-level group named `Imported` → reused
- `base` is unchanged after `MergeImport` (deep compare before/after)

Store:
- save → load round-trips a catalog with every `Settings` field both nil and set, nested groups, tags, jump hosts
- save with an invalid catalog → error, database unchanged
- two loads, two saves with the same base revision → second returns `ErrConflict`
- database file is `0600`, directory `0700`
- opening a file with `user_version` higher than known → `ErrNewerSchema`, file bytes unchanged
- opening a garbage file → error naming the path, file bytes unchanged
- migrations from version 0 apply cleanly on a fresh database

CLI (run `main` in-process or build the binary in the test):
- `import --dry-run` on a fixture → report printed, no database created
- `import` then `ls` → tree printed with `[PROD]` on prod hosts
- `import` with no FILE → exit code 2
- importer warnings appear on stderr with line numbers

## Out of scope

Vault and key storage, SSH connections, TUI, editing hosts from the CLI, export, sync.

## Done when

- `make test lint sec` passes locally and in CI
- coverage of `internal/core` ≥ 85%, `internal/store` ≥ 80%
- `/ponytail-review` run and its notes handled
- one PR per part (1, 2, 3, 4) on stacked feature branches
- this spec's `status` set to `done` in the last PR
