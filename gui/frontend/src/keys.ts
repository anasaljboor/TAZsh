// The app's own keys (spec 009, Keyboard). macOS uses ⌘; Linux and Windows use Ctrl+Shift, Ctrl+Tab and
// Alt+digit, never plain Ctrl+letter, which the shell needs. The terminal sends none of these to the session.

/** What a key does: a tab number (0 is Hosts), or a named command. */
export type Command = number | "new" | "close" | "next" | "prev" | "left" | "right" | "pane";

const pick = (m: Record<string, Command>, k: string): Command | undefined => m[k];

export function command(e: KeyboardEvent, mac: boolean): Command | undefined {
  if (e.key === "F6") return "pane";
  const digit = /^Digit(\d)$/.exec(e.code)?.[1];
  if (mac) {
    if (!e.metaKey || e.ctrlKey || e.altKey) return;
    if (e.shiftKey) return pick({ BracketRight: "next", BracketLeft: "prev", ArrowLeft: "left", ArrowRight: "right" }, e.code);
    return digit ? Number(digit) : pick({ t: "new", w: "close" }, e.key.toLowerCase());
  }
  if (e.altKey) return !e.ctrlKey && !e.shiftKey && !e.metaKey && digit ? Number(digit) : undefined;
  if (!e.ctrlKey || e.metaKey) return;
  if (e.key === "Tab") return e.shiftKey ? "prev" : "next";
  if (e.shiftKey) return pick({ t: "new", w: "close", pageup: "left", pagedown: "right" }, e.key.toLowerCase());
}
