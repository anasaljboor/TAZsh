# TAZsh design

Source of truth for how TAZsh looks. Read this before touching `internal/tui/`, `gui/` or `mobile/`.
How it is built (layers, app API, sync, vault) is in `docs/ARCHITECTURE.md`.
Two front ends, two references:

- **TUI:** the spec 006 layout (tree and details), kept as is; a quick launcher, not the main surface.
- **GUI (later):** inspired by **Termius**. Sidebar of groups, host cards, terminals in tabs.

Both share the palette, the environment colours and the vocabulary below.

## Shared rules

- **Environments are the loudest thing on screen.** Wherever a host appears, its resolved env is visible: colour **and** text, never colour alone.
- **One accent colour** (TAZsh teal) for focus, selection, titles and the brand. Nothing else uses it.
- **Never empty space for its own sake.** If a pane has room, show something useful (route, sources, last session).
- **Everything works without colour** (`NO_COLOR`, monochrome terminals): text labels, symbols and bold carry the meaning.
- **Local-first:** no sign-in screens, no account prompts, no cloud upsell. Sync is an opt-in setting, never a gate.
- **Never real company, client or person names** in examples, screenshots or golden files (see CLAUDE.md).

## Palette (tokens)

Dark is the primary theme; every token has a light-background variant (lipgloss adaptive colours).

| Token | Dark | Light | Use |
|---|---|---|---|
| `accent` | `#2DD4BF` | `#0F766E` | brand, focus border, selection marker, titles, active crumb |
| `fg` | `#E5E7EB` | `#1F2937` | normal text |
| `muted` | `#6B7280` | `#6B7280` | secondary text, inherited-from hints, column headers |
| `border` | `#374151` | `#D1D5DB` | unfocused pane borders |
| `selection.bg` | `#134E4A` | `#CCFBF1` | selected row background (accent-tinted, not grey) |
| `prod` | `#FFFFFF` on `#DC2626` | same | PROD badge; row strip `#DC2626` |
| `staging` | `#F59E0B` | `#B45309` | staging badge and strip |
| `dev` | `#22C55E` | `#15803D` | dev badge and strip |
| `error` | `#F87171` | `#B91C1C` | errors in status bar and details |
| `success` | `#34D399` | `#047857` | "session ended" and other good news |

## TUI

The TUI keeps the layout built in spec 006: group tree on the left, details on the right, status and key hints at the bottom,
sessions handed to `tazsh connect` in the full terminal. No redesign is planned; the GUI is the main product surface.

Rules for any small change to the TUI:
- Use the palette tokens above for colours; keep PROD as a white-on-red badge and keep text labels for every env.
- Keep it working with `NO_COLOR` and on 80x24.
- Embedded terminals stay out of the TUI; they belong to the GUI.

## GUI (Termius style, later)

Not built yet; recorded so the TUI and GUI stay one product.

- **Left sidebar:** groups as a collapsible tree with host counts; env colour dot per group; search at the top.
- **Main area:** host cards (name, address, user, env badge, tags), grid or list toggle; double-click connects.
- **Terminals in tabs** (xterm.js), tab label = host name + env colour underline; PROD tabs get a red top border
  that stays visible while you work. Split panes later.
- **Right drawer:** the same Describe sections as the TUI (Connection with sources, Route, Tags, Last session).
- Same palette and tokens as above; Inter for UI text, JetBrains Mono (or the user's font) in terminals.
