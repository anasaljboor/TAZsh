---
id: 007b
title: Contract hardening before the GUI
status: ready
depends_on: [007]
approved_dependencies: []
---

# 007b — Contract hardening before the GUI

## Goal

Close the gaps found in the review of spec 007 before a GUI (a WebView, i.e. a bigger attack surface) starts using the API.
Follows `docs/ARCHITECTURE.md`, sections "Untrusted input and prompts" and "Contract compatibility".
**No visible change for CLI and TUI users** apart from what is listed under Part 4. One PR per part, stacked.

This spec touches host-key handling (Part 2). It is pre-approved as written; stop and ask for anything beyond it.

## Part 1 — Sanitise untrusted remote text (`app/`)

- One function in `app/` (e.g. `cleanRemote(s string, multiline bool) string`), used for **every** string that originates
  from a remote server before it goes into an event, error or response:
  - `SessionClosed` signal name and exit message
  - keyboard-interactive name, instruction and each question (`PromptAsk.message`)
  - `Notice` messages (server banners)
  - any server-provided text inside error messages (e.g. auth failure details)
- Rules: valid UTF-8 (invalid bytes replaced), C0/C1 control characters and ANSI/OSC escape sequences removed;
  newlines kept only where `multiline` is true; tabs become spaces; length capped (signal name 32, single-line 256, multi-line 4096 bytes) with a visible `…`.
- Text that TAZsh writes itself (host paths, fingerprints from known_hosts) does not go through it.

Tests: escape sequences (`\x1b[2J`, OSC 0 title set, OSC 52 clipboard write, bell) in a signal name, a keyboard-interactive
instruction and a banner never reach events or errors; overlong text is cut with `…`; normal text is unchanged.

## Part 2 — Fingerprint-bound host-key confirmation and random prompt IDs

- **Contract (compatible additions only):** `PromptAnswer` gets `string confirm_fingerprint`. For `PROMPT_KIND_HOST_KEY`:
  - trust only if `confirm_fingerprint` equals the fingerprint in the `PromptAsk` that the prompt ID belongs to (constant-time compare)
  - the `answer` bytes are ignored for host-key prompts; an empty or different fingerprint means "not trusted"
  - for other prompt kinds `confirm_fingerprint` must be empty, otherwise `INVALID_ARGUMENT`
- **In-process front ends:** the CLI's terminal prompter keeps asking for `yes` exactly as today and turns a `yes` into a confirmation
  of the fingerprint it showed. Output and behaviour unchanged.
- **`sshx`:** `trust()` takes a confirmation result rather than raw text; keep "anything but an exact confirmation means no, nothing recorded".
- **Prompt IDs:** 128 bits from `crypto/rand`, hex-encoded; no longer sequential and no longer sharing the session counter.
- **Guard:** `HostKeyMismatchError.Error()` must not panic when `Known` is empty (revoked or not).
- **Addresses:** `core.CheckAddress` accepts ASCII letters only (plus digits and `- . _ : %`), so look-alike Unicode hostnames
  cannot appear in a trust prompt; internationalised names are entered in punycode (`xn--…`). Error message says so.

Tests:
- host-key prompt answered with the right fingerprint → trusted and recorded; wrong fingerprint, empty, or only `answer: "yes"` bytes → not trusted, nothing recorded
- `confirm_fingerprint` on a password prompt → `INVALID_ARGUMENT`, answer bytes zeroed
- answering prompt A with the fingerprint shown in prompt B → not trusted
- 1000 prompt IDs are unique, 32 hex characters, not sequential
- `HostKeyMismatchError{Revoked: true}` with no `Known` → readable message, no panic
- `ехample.test` (Cyrillic) rejected; `xn--…` accepted
- all existing CLI host-key prompt tests and e2e pass unchanged

## Part 3 — Credential error codes

- New `ErrorCode` values (appended, never renumbered): `ERROR_CODE_KEY_FILE_UNREADABLE` (missing, unreadable, not a key, bad permissions)
  and `ERROR_CODE_KEY_PASSPHRASE_WRONG` (wrong passphrase after the allowed attempts).
- Detail fields: the identity name and key path (never key material).
- **Message text stays byte-identical** to today; only the code changes from `UNAVAILABLE`. Remove the `shortcut:` note in `app/session.go`.
- `AUTH_FAILED` keeps meaning "the server refused every method tried".

Tests: missing key file, a `.pub` file given as key, a directory as key, wrong passphrase three times → the new codes with
unchanged messages; server rejecting a valid key → `AUTH_FAILED`; existing CLI wording tests pass unchanged.

## Part 4 — Contract protection in CI

- `make proto-check`: `buf breaking --against '.git#branch=main'` (pinned via `go run` like the other tools).
- CI: run it on every PR; the checkout uses full history (`fetch-depth: 0`).
- `buf.yaml`: breaking rules at `FILE` level (catches renames, renumbering, type changes, removed fields and enum values).
- Verify it bites: a throwaway commit that renumbers a field must fail `make proto-check` (describe the check in the PR; do not merge that commit).
- `CLAUDE.md` and `ARCHITECTURE.md` already state the rule (incompatible change = `tazsh.v2`, stop and ask).

## Out of scope

The GUI (008), mobile bindings, vault, sync.

## Done when

- `make test lint sec proto-check e2e` passes locally and in CI
- coverage of `app/` stays ≥ 85%
- `/ponytail-review` run; it must not loosen sanitising or confirmation rules for brevity
- security-audit skill run once on Parts 1–2 (scoped to `app/` and `internal/sshx`), findings fixed or filed
- four stacked PRs; `status` set to `done` in the last one
