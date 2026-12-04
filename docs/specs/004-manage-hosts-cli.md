---
id: 004
title: Manage hosts, groups and identities from the CLI
status: ready
depends_on: [002]
approved_dependencies: []
---

# 004 — Manage hosts, groups and identities from the CLI

## Goal

Let the user build their catalog by hand: add, edit, move and remove hosts, groups and identities,
and see exactly how a host's settings resolve and where each one comes from.
This is how real hosts get into TAZsh before the TUI exists. The connect spec (005) and its e2e tests use it too.

Still no SSH connections and no vault. Identities only reference a key path.

## Part 1 — Names and lookups (`internal/core`)

1. **New `Validate` rules:**
   - group and host names: 1–128 characters, no `/`, no control characters, not only whitespace
   - two groups with the same parent cannot share a name; two hosts in the same group cannot share a name
     (top level counts as one parent)
   - identity names are **not** forced unique by `Validate` (older imports may repeat them); the CLI refuses new duplicates instead
   Existing catalogs from specs 001–003 already pass these rules; add a test that proves it with the importer fixtures.
2. **Paths.** `func GroupPath(c *Catalog, groupID string) string` → `"acme / prod"` for display, and
   `func HostPath(c *Catalog, hostID string) string` → `"acme / prod / db-1"`.
3. **Lookups.** `LookupHost`, `LookupGroup`, `LookupIdentity`, each `(c *Catalog, ref string) (string, error)` returning an ID.
   `ref` may be:
   - an ID (`h_…`, `g_…`, `i_…`)
   - a path with `/` between names: `acme/prod/db-1` (spaces around `/` ignored)
   - a bare name, if it matches exactly one entity
   Errors: `ErrNotFound`, and `ErrAmbiguous` listing every matching path (or ID for identities) so the user can pick one.
   Name matching is exact and case-sensitive.

## Part 2 — CLI commands (`cmd/tazsh`)

Split `main.go` into one file per command group (`host.go`, `group.go`, `identity.go`); keep `run` as the single entry point.
Stdlib `flag` only.

Shared setting flags (on `add` and `edit` for hosts and groups):
`--user U  --port N  --identity REF  --jump HOSTREF  --env dev|staging|prod`
and on `edit` only: `--unset user,port,identity,jump,env` (clears the field, so it inherits again).
Setting and unsetting the same field in one command → usage error.

```
tazsh group add NAME [--parent GROUPREF] [settings]
tazsh group edit GROUPREF [--name N] [--parent GROUPREF | --top] [settings] [--unset …]
tazsh group rm GROUPREF
tazsh group ls

tazsh host add NAME --address ADDR [--group GROUPREF] [settings] [--tag T]...
tazsh host edit HOSTREF [--name N] [--address A] [settings] [--tag-add T]... [--tag-rm T]... [--unset …]
tazsh host mv HOSTREF (GROUPREF | --top)
tazsh host rm HOSTREF
tazsh host show HOSTREF

tazsh identity add NAME --key PATH [--user U]
tazsh identity edit IDREF [--name N] [--key PATH] [--user U] [--unset user]
tazsh identity rm IDREF
tazsh identity ls
```

Behaviour:
- Every changing command: load → apply the change to a copy → `Save` with the loaded revision. `Save` already validates.
  On `ErrConflict` print `catalog changed by another tazsh; run the command again` and exit 1. No retry loop.
- Print one line saying what changed, e.g. `added host acme / prod / db-1 (h_…)`.
- **Safe removal.** `rm` refuses, listing what still depends on it:
  - a group that still has hosts or child groups
  - a host that other hosts use as a jump host, or that a group uses as its jump host
  - an identity used by any host or group
  `ponytail:` no `--recursive`; upgrade path is a recursive remove with a confirmation prompt.
- **`--env`** accepts only `dev`, `staging`, `prod`. **`--port`** 1–65535. Bad values → usage error (exit 2) naming the flag.
- **`--top`** moves to top level. A group cannot be moved under itself or its own children (`Validate` catches cycles; give a clear message).
- **Tags:** `--tag`, `--tag-add`, `--tag-rm` follow the importer's tag rules (1–64 chars, no whitespace, no comma). Removing a tag the host does not have is a no-op, not an error.
- **Identities and keys:**
  - `--key PATH` is stored as written (`~` allowed, not expanded). Never read the key file.
  - The CLI may `os.Stat` the expanded path: if it does not exist, print a warning but still save.
  - If the path looks like a public key (`.pub`), warn: "this is the public key; use the private key path".
  - `identity add` and `identity edit --name` refuse a name another identity already uses.
- **`host show`** prints the resolved config and where each value comes from:
  ```
  acme / prod / db-1   (h_…)
    address   10.0.0.5
    user      deploy           from group acme / prod
    port      22               default
    identity  acme-key      from group acme
    env       PROD             from group acme
    via       acme / bastion
    tags      #db #eu
  ```
  `env` is uppercase for prod, lowercase otherwise. Unresolvable host → print the resolve error, exit 1.
- **`group ls`** prints the group tree with host counts. **`identity ls`** prints name, user, key path and how many hosts/groups use it.
- Update `usage` and `ls` output to use the same path format as `host show`.

## Tests that must pass

All CLI tests run `run(...)` in-process with `TAZSH_HOME=t.TempDir()`. Key paths point into `t.TempDir()`. Never the real config or `~/.ssh`.

Core:
- two groups with the same name under one parent → `Validate` error; same name under different parents → ok
- two hosts with the same name in one group → error; a name with `/` → error
- importer fixtures from specs 001 and 003 still pass `Validate` after `MergeImport`
- `LookupHost` by ID, by full path, by bare unique name; bare name in two groups → `ErrAmbiguous` listing both paths
- path with spaces around `/` resolves; wrong case → `ErrNotFound`
- `GroupPath` / `HostPath` for top level and three levels deep

CLI:
- build a small catalog only with commands: group `acme` with `--env prod --identity k`, subgroup `prod` with `--user deploy`,
  host `bastion` in `acme`, group `acme` edited to `--jump bastion`, host `db-1` in `acme/prod`;
  then `host show acme/prod/db-1` prints the expected lines and sources exactly
- `host show bastion` does not jump through itself (spec 001 rule) and shows no `via` line
- `host edit db-1 --port 2222` then `--unset port` → back to `default`
- `--port 0`, `--port 70000`, `--env live` → exit 2 naming the flag
- `--user x --unset user` in one command → exit 2
- `host rm bastion` while groups use it as jump → refused, lists `acme`
- `group rm acme` with hosts → refused; after moving/removing them → removed
- `identity rm k` in use → refused, lists users
- `identity add k2 --key <missing path>` → saved, warning on stderr; `--key x.pub` → warning about public key
- `identity add k` when `k` exists → error
- `group edit acme --parent acme/prod` → clear cycle error, catalog unchanged
- `host mv db-1 --top` → top level; `host show` reflects lost inheritance
- tags: `--tag a --tag a` stored once; `--tag-rm missing` is a no-op; `--tag "a b"` → error
- two `run` calls that both load before either saves (simulate by saving in between) → second gets the conflict message, exit 1
- ambiguous bare name → exit 1, stderr lists both paths

## Out of scope

Connecting, vault, TUI, recursive removal, bulk edit, export, shell completion.

## Done when

- `make test lint sec` passes locally and in CI
- coverage: `internal/core` ≥ 85%, `cmd/tazsh` ≥ 75%
- `/ponytail-review` run and its notes handled
- two PRs: Part 1, then Part 2 (stacked); `status` set to `done` in the last one
