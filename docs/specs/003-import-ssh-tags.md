---
id: 003
title: Import OpenSSH Tag as TAZsh tags
status: ready
depends_on: [002]
approved_dependencies: []
---

# 003 — Import OpenSSH `Tag` as TAZsh tags

## Goal

OpenSSH 9.4+ has a `Tag` keyword. Today the importer skips it with a warning, so tags have to be
added again by hand in TAZsh. Import them, without ever removing or changing anything the user set in TAZsh.

## Decisions (2026-12-04)

1. **Tag only, no Env.** `Tag prod` becomes the host tag `prod`. It never sets `Env`, even for
   `dev`, `staging` or `prod`. Env stays TAZsh-only, as in spec 002. `ponytail:` upgrade path is an
   opt-in `--env-from-tag` flag if users ask for it.
2. **One value.** OpenSSH's `Tag` takes one value. Take exactly one argument.
   More than one argument, or a value with a comma → warning naming the line, no tag imported for that line.
   No list parsing.
3. **Additive only.** Import only ever adds tags. It never removes a tag, even one an earlier import added.
   `ponytail:` upgrade path is remembering which tags came from the file, so a tag removed from the file can be removed from the host.

## Part 1 — Importer (`internal/importer`)

- `Tag <value>` inside a single-alias `Host` block → value appended to that host's `Tags`.
- Several `Tag` lines in one block → all kept, in file order, duplicates dropped.
- Tag value rules: trimmed, 1–64 characters, no whitespace, no comma. Case is kept as written.
  Invalid value → warning with the line number, rest of the host still imported.
- `Tag` in a skipped block (`Host *`, multi-pattern `Host`, `Match`) is skipped with that block; no extra warning.
- `Tag` is removed from the "unknown keyword" warnings.

## Part 2 — Merge (`internal/core.MergeImport`)

Extends spec 002, rule 2:

- **Added host:** gets the imported tags.
- **Matched host, `Update=true`:** tags become the union of its current tags and the imported ones
  (current order first, new ones appended). Counts as updated only if this or another field changed.
- **Matched host, `Update=false`, otherwise unchanged but the file has new tags:** reported as skipped,
  host untouched. Skipped still means untouched.
- **Tags are never compared to decide "unchanged"** except for the new-tags case above:
  a host whose only difference is tags the user added in TAZsh is unchanged.
- `MergeReport` gets `TagsAdded map[string][]string` (host name → tags added).

## Part 3 — CLI

- `tazsh import` prints added tags per host in the report, e.g. `+tags web-1: #prod #eu`.
- `tazsh ls` already prints tags; no change needed. Check it with a fixture.

## Tests that must pass

Importer:
- `Tag prod` in a host block → host tag `prod`
- two `Tag` lines → both, file order; the same tag twice → once
- `Tag a b` and `Tag a,b` → warning with line number, no tag, host still imported
- empty `Tag`, and a 65-character value → warning, host still imported
- `Tag` inside `Host *` → no tag, no extra warning beyond the block's own
- `Tag` no longer appears in unknown-keyword warnings

Merge:
- new host with tags → added with tags
- re-import of the same file → unchanged, tags not duplicated
- file adds a tag, `Update=true` → tag appended after the user's existing tags; `TagsAdded` lists it
- file adds a tag, `Update=false` → host skipped and untouched
- file drops a tag it added earlier → tag stays on the host
- user added a tag in TAZsh, file unchanged → unchanged, user tag kept
- `Tag prod` never changes `Env` (host with `Env` unset stays unset; host with `Env dev` stays `dev`)

CLI:
- `import` on a fixture with tags prints the `+tags` lines
- `import` then `ls` shows the tags

All fixtures use fake hosts only, as before.

## Out of scope

`Match tagged`, comments as tags (`# env: prod`), Env from tags, removing tags on re-import.

## Done when

- `make test lint sec` passes locally and in CI
- coverage of `internal/importer` and `internal/core` stays ≥ 85%
- `/ponytail-review` run and its notes handled
- one PR for Parts 1–3 (small spec), `status` set to `done` in it
