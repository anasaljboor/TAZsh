---
id: 009
title: Tabs, splits, group overview with host cards, details drawer, safe input across many sessions
status: ready
depends_on: [008]
# Approved by the owner by merging the PR that sets status: ready. Versions are pinned exactly when added.
approved_dependencies: [] # none: everything here is built with what 008 approved
approved_network:
  - npm registry, for `npm ci` in gui/frontend only
---

# 009 — Tabs, splits, cards, drawer

## Goal

Make the desktop app the Termius-style surface from `docs/DESIGN.md` ("GUI"): many sessions at once in **tabs** and
**split panes**, a **group overview** of **host cards**, and a **details drawer** that shows where every setting comes
from. 008 proved one session end to end; 009 is about many sessions **without ever typing into the wrong one**.
Follows `docs/ARCHITECTURE.md` ("Front ends", "Untrusted input and prompts") and `docs/DESIGN.md`.
**No change to the protobuf contract** except the compatible additions this spec names (Part 4 only).

Done looks like: open `acme / dev / web-1` and `acme / prod / db-1` in two tabs, split the PROD tab and open
`acme / prod / db-2` beside it, type into each pane and see the keys land only where the focus ring is; the PROD panes
stay red-bordered the whole time; a password prompt from a background tab brings that tab forward and names its host;
pasting three lines into a PROD pane asks first; the drawer shows that db-1's user comes from group `acme / prod`.

## Decisions (owner, pending — confirm in the PR that sets status: ready)

1. **Split limit:** at most **4 panes per tab** (any mix of left/right and top/bottom). Enough for real work, keeps the
   layout code and the "where am I typing" question small.
2. **Session cap:** at most **32 open sessions** per window. The 33rd connect is refused with a clear message.
3. **Last session** is recorded on this device only (Part 4): when, how it ended, exit code. Never output, commands or
   anything typed. Not synced (014+ must keep it local).
4. **Closing:** closing one pane or tab with a running session needs no confirmation (like a terminal app). Closing the
   window, or a tab with **2 or more** running sessions, asks once ("Close 3 sessions?"), Cancel default.
5. **No broadcast input** (typing into several panes at once). Out of scope; if it ever comes, it gets its own spec.

## Part 1 — Tabs (and many sessions underneath)

- **Layout model** in its own module, `gui/frontend/src/layout.ts`, pure TypeScript with no Svelte: a list of tabs, each a
  split tree whose leaves are panes; each pane holds a host ref and its session state (connecting, open, ended).
  Every change is a function `(state, action) → state`, so it is unit-tested without a DOM. The shape is plain JSON of
  host IDs and split ratios, so spec 012 (workspaces) can save and restore it without changes.
- **A fixed first tab, "Hosts",** shows the group overview (Part 3). It cannot be closed.
- **Opening a host** (sidebar Enter or double-click, card double-click) opens a **new tab**. Opening a host that is
  already open still opens a new tab; same-host tabs are labelled `db-1`, `db-1 (2)`.
- **Tab label:** host name, env badge (text), env colour underline; PROD tabs keep the red top border from 008.
  Ended tabs say `ended` (as now). A tab with a question waiting shows a `?` marker.
- **Reorder** by dragging with pointer events (not HTML5 drag and drop, so the 008 drop guards stay as they are) and by
  keyboard (see Keyboard).
- **Every session is independent:** its own xterm instance, its own output flow control (the bridge already holds and
  acks per session), its own status. A hidden tab keeps receiving output; nothing is dropped or paused.
- **Prompts with many sessions** (builds on the 008 `open_ref` fix):
  - Every open in flight is current for **its own pane**; a pane's open is stale only once that pane is closed or
    reconnected. Questions from a stale open are cancelled unseen, as in 008.
  - A question from a background tab **activates that tab and focuses its pane first**, then shows the dialog, so the
    terminal behind the dialog is the one asking. The dialog names the host path (as now) and the tab label.
  - Closing a pane cancels its waiting questions and closes its session.
  - Dialogs stay one at a time, queued in arrival order.
- **Status line** shows the focused pane's state. Catalog reload refreshes every tab's env badge (audit run-5 note 9).

## Part 2 — Splits

- **Split right / split down** the focused pane (keys below, and a button on the tab bar). The new pane opens a
  **host picker** (the sidebar's search, as an overlay, Esc cancels and removes the empty pane). "Same host" is the
  first choice in the picker.
- **Resize** by dragging the divider (pointer events) or by keyboard; ratios are kept in the layout model.
- **Focus:** exactly one focused pane in the window, marked with the accent border. PROD panes always have the red
  border in addition, focused or not. Clicking a pane focuses it; so do the keys below.
- **Closing** the last pane of a tab closes the tab.
- Each pane's xterm fits its own box; a resize of the window or a divider sends `session.resize` per pane (debounced).

## Part 3 — Group overview and host cards

- The **Hosts** tab shows the group selected in the sidebar (or all hosts at the top level): a breadcrumb, then
  subgroups as small tiles with host counts and env dot, then **host cards**.
- **Card:** name, address, resolved user and port, env badge (colour and text), tags, last session (Part 4).
  PROD cards get the red strip. A host whose resolution failed shows the error text on the card and cannot connect.
- **Grid / list** toggle, remembered per window (front-end state only).
- **Keyboard:** arrows move between cards, Enter connects, Space or `i` opens the drawer.
- **Search** in the sidebar filters the cards too.
- Must stay smooth with **1,000 hosts**: render only what is visible (a simple windowed list; no new dependency).

## Part 4 — Details drawer and last session

- **Drawer** on the right, toggled per window, shows the selected card or the focused pane's host, with the TUI's
  Describe sections:
  - **Connection:** address, user, port, identity, env, each with its **source** from `EffectiveConfig.sources`
    ("from group acme / prod", "set on host", "default"). Muted text for inherited values, as in the TUI.
  - **Route:** the jump chain, outermost first, each hop with its env.
  - **Tags.**
  - **Last session:** started, ended, how it ended.
  - Text only, like everything else (008 Part 6).
- **Last session (core, the only contract change):**
  - `app/` records, when a session ends, one row per host: start time, end time, `CloseReason`, exit code or signal.
    Nothing else: no output, no commands, no input, no error text. Stored in the catalog database in a new table via a
    store migration; a host's row is removed with the host.
  - Contract (compatible additions only): a `LastSession` message and `repeated LastSession last_sessions` on
    `GetCatalogResponse` (one per host that has one). `buf breaking` must pass.
  - The CLI (`tazsh ls --long` or similar) and TUI may show it later; not required here.

## Part 5 — Safe input

- **Keys go only to the focused pane.** No other pane, hidden or visible, ever receives input. A test types into each
  pane of a 4-pane tab and checks each session got only its own bytes.
- **Paste into a PROD pane** with more than one line asks first: "Paste 3 lines into acme / prod / db-1?", showing the
  first lines as text, Cancel default. Single-line pastes go straight through (audit run-5 note 6).
- **Bracketed paste:** pasted text has any `ESC[200~` and `ESC[201~` removed before it is sent, so pasted text cannot
  end bracketed-paste mode early (audit run-5 note 6).
- **Server notices** in the status line are marked as coming from the server (`db-1 says: …`), so they cannot pose as
  TAZsh's own text (audit run-5 note 7).
- **`envName`** returns "unknown env" for an `Env` value it does not know instead of throwing (audit run-5 note 8).
- **Window title** shows the focused pane's host path and env, e.g. `acme / prod / db-1 — PROD — TAZsh`.

## Keyboard

The app's keys never take a key a shell commonly needs. macOS uses ⌘; Linux and Windows use Ctrl+Shift (the terminal
convention), never plain Ctrl+letter.

| Action | macOS | Linux / Windows |
|---|---|---|
| New tab (focus sidebar search) | ⌘T | Ctrl+Shift+T |
| Close pane (then tab) | ⌘W | Ctrl+Shift+W |
| Next / previous tab | ⌘⇧] / ⌘⇧[ | Ctrl+Tab / Ctrl+Shift+Tab |
| Tab 1–9 | ⌘1…⌘9 | Alt+1…Alt+9 |
| Move tab left / right | ⌘⇧← / ⌘⇧→ | Ctrl+Shift+PageUp / PageDown |
| Split right / down | ⌘D / ⌘⇧D | Ctrl+Shift+D / Ctrl+Shift+E |
| Focus pane left/right/up/down | ⌘⌥ + arrow | Ctrl+Alt + arrow |
| Toggle drawer | ⌘I | Ctrl+Shift+I |
| Hosts tab | ⌘0 | Alt+0 |

F6 (switch pane group) and `?` (key help) stay as in 008; the help lists every key above for the current platform.
On macOS the app menu (008 review) gains a **Shell** menu with these items so they are discoverable; Linux and
Windows show no menu bar.

## Testing

- **Layout model:** Vitest, no DOM: open, close, split, 4-pane limit, reorder, focus moves, ratios, JSON round trip.
- **Components:** Vitest + jsdom for the tab bar (labels, markers, PROD border), cards (all fields, error card),
  drawer (sources wording for each `SourceKind`), paste confirmation (Cancel default, line count, first lines).
- **Multi-session behaviour** (Vitest with the fake bridge): two tabs open at once both see their own prompts; a
  background prompt activates its tab before the dialog shows; closing a pane cancels its prompts; input routing in a
  4-pane tab; the 33rd session is refused.
- **Playwright:** keyboard table above on the current platform; screenshots light and dark of the Hosts tab with
  cards, a 4-pane PROD tab, and the drawer.
- **Core:** Go tests for the last-session table (migration from an 008 database, one row per host, removed with the
  host, nothing but the listed fields stored); `buf breaking` passes.
- **Security:** the 008 hostile-string test also covers cards, drawer, tab labels, the host picker and the paste
  confirmation.
- **Manual check before merge** (recorded in the PR, macOS at least): through the e2e containers, two tabs plus a split
  PROD tab; keys land only in the focused pane; a background host-key prompt brings its tab forward; a 3-line paste
  into target (PROD) asks; drawer sources are right for target (user from identity, port and jump from group Private).

## PRs

One part per PR, in order. **Not stacked:** each part branches from `main` after the previous one is merged, so a
merged branch never closes the next PR. `status: done` is set in the last one.

## Out of scope

Editing hosts, groups and identities, command palette (010); vault (011); saving and restoring tab layouts,
workspaces, tmux resume (012); port forwards and SFTP (013); broadcast input; detaching a tab into its own window;
themes and user fonts.

## Debt carried

- Audit run-5 notes 3 (JS strings cannot be zeroed) and 4 (only the Makefile enforces `-tags production`) stay open.
- PROD confirmation still lives only in the frontend; `app/` does not enforce it (008 note).
- 008's manual check on Linux and Windows is still open.
