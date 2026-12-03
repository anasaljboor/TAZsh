---
id: 001
title: Groups, settings inheritance and ~/.ssh/config import
status: ready
depends_on: []
approved_dependencies: []
---

# 001 — Groups, settings inheritance and ~/.ssh/config import

## Goal

The core of TAZsh: a domain model for hosts, groups and identities, one function that works out
the effective settings of a host from its groups, and an importer that turns an ssh config file
into that model. Pure Go, no storage, no UI, no network.

## Part 0 — Repo bootstrap

Before any feature code:

- `Makefile` with `test`, `lint`, `sec`, `e2e`, `run` targets as described in CLAUDE.md.
  `e2e` may just print "no e2e tests yet" and exit 0 for now. `run` may be a stub until `cmd/tazsh` does something.
- `.golangci.yml`: enable at least `errcheck`, `govet`, `staticcheck`, `ineffassign`, `unused`, `gosec`, `errorlint`, `wrapcheck`.
- `.github/workflows/ci.yml`: on push and PR, run `make test lint sec` on ubuntu-latest and macos-latest with the Go version from `go.mod`.
- `cmd/tazsh/main.go` that prints the version and exits. That is all.

`make test lint sec` must pass before moving on.

## Part 1 — Domain model (`internal/core`)

```go
type Env string // "", "dev", "staging", "prod"

type Settings struct {        // every field optional; nil = "not set here, inherit"
    User       *string
    Port       *int
    IdentityID *string
    JumpHostID *string        // ID of another Host
    Env        *Env
}

type Group struct {
    ID       string
    Name     string
    ParentID *string          // nil = top-level
    Settings Settings
}

type Host struct {
    ID       string
    Name     string           // display name, e.g. "acme-prod-db-1"
    Address  string           // hostname or IP, required
    GroupID  *string
    Tags     []string         // NOT inherited
    Settings Settings
}

type Identity struct {
    ID       string
    Name     string
    Username *string
    KeyRef   string           // path or future vault reference. Never key bytes.
}

type Defaults struct {
    User string
    Port int                  // normally 22
}
```

A `Catalog` holds all of these with lookup by ID. Shape is up to you; keep it plain structs and maps.

## Part 2 — Resolution (`core.Resolve`)

```go
func Resolve(c *Catalog, hostID string, d Defaults) (EffectiveConfig, error)
```

`EffectiveConfig` has the final `Address`, `User`, `Port`, `Identity *Identity`, `Env`,
`JumpChain []EffectiveConfig` (outermost jump first), and for every inherited field
a `Source` saying where it came from: `"host"`, `"group:<GroupID>"`, `"identity"` or `"default"`.
The UI will show this as "inherited from acme / prod".

Rules:

1. **Lookup order** for `Port`, `IdentityID`, `JumpHostID`, `Env`: host → its group → parent group → … → defaults. First non-nil value wins.
2. **User** is special: nearest explicit `User` in the chain (host, then groups up) wins.
   If none is set anywhere, use the resolved identity's `Username`. If still none, `Defaults.User`.
3. **Env** has no default: if nothing sets it, it is `""`.
4. **Jump hosts** are resolved recursively with the same rules, building `JumpChain`.
   A jump host may itself have a jump host (bastion → inner bastion → target).
   A host ignores an **inherited** jump host that is itself (a bastion inside the group it serves);
   set directly on the host, a jump to itself is still a cycle error. (Decided 2026-12-03.)
5. **Errors** (wrapped, with the IDs involved):
   - unknown host, group, identity or jump host ID
   - group parent cycle (A → B → A) or group depth > 10
   - jump cycle (a host directly or indirectly jumping through itself) or jump depth > 5
   - empty `Address`
6. `Resolve` never mutates the catalog and never touches the filesystem or network.

## Part 3 — ssh config import (`internal/importer`)

```go
func ImportSSHConfig(r io.Reader, groupName string) (*ImportResult, error)
```

`ImportResult` contains the new `Groups`, `Hosts`, `Identities` and a list of `Warnings`
(each with the line number and a human-readable message). It does not merge into an existing catalog yet.

Mapping:

- All imported hosts go into one new group named `groupName` (e.g. "Imported").
- Each `Host` block with a **single, literal alias** becomes a Host:
  - alias → `Name`; `HostName` → `Address` (if missing, the alias itself)
  - `Port`, `User` → host `Settings`
  - `IdentityFile` → an `Identity` with `KeyRef` = the path as written (do not expand, do not read the file).
    Same path used by several hosts → one shared Identity.
  - `ProxyJump <alias>` where `<alias>` is another imported host → `JumpHostID`.
- Skip with a warning (do not fail):
  - blocks with wildcards or several patterns (`Host *`, `Host *.internal`, `Host a b`)
  - `Match` blocks and `Include` directives
  - `ProxyJump` with `user@host:port`, several hops, or an alias not in the file
  - `ProxyCommand`
  - any keyword not listed above (one warning per keyword per host is enough)
- Malformed config → return an error with the line number.

Parse with a small stdlib line parser in `importer` (not `kevinburke/ssh_config`: it reads `Include` files from disk and fails on most `Match` blocks; see docs/NOTES.md, 2026-12-03). Mark each deliberate skip with a `ponytail:` comment naming the upgrade path.

## Tests that must pass

All table-driven. Fixtures live in `internal/importer/testdata/` and use only fake hosts
(`*.example.test`, `10.0.0.x`, `/fake/keys/...`). Never read the real `~/.ssh`.

Resolve:
- host with nothing set → defaults (port 22, default user), all Sources `"default"`
- port set on grandparent group, overridden on parent group → parent wins, Source `group:<parent>`
- host-level port beats every group
- identity on group, no User anywhere → user comes from identity, Source `"identity"`
- identity on group, User on host → host user wins
- Env `prod` on top group → inherited by a host three levels down
- jump host set on group → every host in it gets the same `JumpChain`
- two-hop chain (target → inner bastion → outer bastion) → `JumpChain` in order outer, inner
- group cycle → error mentioning both IDs
- jump cycle → error
- jump depth 6 → error
- unknown identity ID → error
- `Resolve` called twice on the same catalog → identical results, catalog unchanged

Import:
- simple file with 3 hosts → 3 Hosts in one group, fields mapped
- two hosts sharing `IdentityFile` → one Identity
- `ProxyJump bastion` with `bastion` defined in the file → `JumpHostID` set, and `Resolve` on the imported result gives a correct `JumpChain`
- `Host *` block → skipped with a warning naming its line
- `Include` and `Match` → warnings, rest of file still imported
- `ProxyJump user@1.2.3.4:2222` → host imported without jump, warning
- missing `HostName` → `Address` = alias
- malformed file → error with line number

## Out of scope

Storage, vault, connecting over SSH, TUI, merging an import into an existing catalog, `Host *` defaults.
Each of these has its own spec later.

## Done when

- `make test lint sec` passes locally and in CI
- coverage of `internal/core` and `internal/importer` ≥ 85% (`go test -cover`)
- `/ponytail-review` run and its notes handled
- one PR per part (0, 1+2, 3) on feature branches
