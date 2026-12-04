---
id: 003
title: Import OpenSSH Tag as TAZsh tags
status: draft
depends_on: [002]
approved_dependencies: []
---

# 003 — Import OpenSSH `Tag` as TAZsh tags

Draft, needs review before it is `ready`. Asked for on 2026-12-04.

## Goal

OpenSSH 9.4+ has a `Tag` keyword. Today the importer skips it with a warning, so tags have to be
added again by hand in TAZsh. Import them.

## Open questions (decide before `ready`)

1. `Tag prod` → host tag `prod` only, or also `Env = prod` when the value is `dev`, `staging` or `prod`?
2. `Tag` accepts one value; is a comma or space list in the wild worth supporting?
3. Re-import: the file may add tags, but never remove tags the user added in TAZsh (spec 002 rule).
   Should a tag removed from the file be removed from the host if the file had added it?
   That needs to remember which tags came from the file.

## Out of scope

`Match tagged`, comments as tags (`# env: prod`).
