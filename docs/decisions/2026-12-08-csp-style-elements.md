# The desktop app's CSP allows inline `<style>` elements

- Date: 2026-12-08
- Status: approved by the owner
- Spec: 008 (desktop slice), part 6

## Decision

The WebView's Content Security Policy is strict everywhere except one directive:
`style-src-elem 'self' 'unsafe-inline'`. Inline `<style>` elements are allowed. Inline style attributes
(`style-src 'self'`), scripts, fonts, images, connections and frames keep the rules of spec 008:
only from the bundle, or none at all.

## Why

xterm.js writes its own `<style>` elements at run time: the cell size it measures from the font, the cursor,
the selection, and the 16 ANSI colours from the theme. It has no nonce option, and the CSS changes with the
font's measured size on each platform, so hashes cannot list it in advance. With a strict `style-src`,
coloured output and parts of the terminal's layout silently stop working. The screenshot tests did not
notice, because they show no colour.

## Why it is safe enough

- Injecting a `<style>` element needs HTML injection. That is already closed: every string from `app/` is
  rendered as text, and lint rules forbid `{@html}`, `innerHTML`, `outerHTML`, `insertAdjacentHTML` and
  `document.write` in `gui/frontend` (spec 008, part 6). A test puts hostile strings through every surface.
- CSS cannot send data off the machine: `img-src`, `font-src` and `connect-src` are `'self'`, so a `url()`
  pointing anywhere else is refused.
- Scripts stay strict: no `'unsafe-inline'`, no `'unsafe-eval'`.

## Revisit when

xterm.js accepts a nonce, or moves its styles to constructable stylesheets. Either one lets the policy drop
`'unsafe-inline'`.
