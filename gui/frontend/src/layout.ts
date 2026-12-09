// The window's tabs and their panes (spec 009): plain JSON of host IDs, session state and split ratios,
// changed only by reduce(state, action). No Svelte here, so it is tested without a DOM, and spec 012
// (workspaces) can save and restore it as it is.

export type Pane = {
  kind: "pane";
  id: string;
  hostId: string;
  copy: number; // 1 for the first pane of a host, 2 for the next: "db-1", "db-1 (2)"
  state: "connecting" | "open" | "ended";
  sessionId?: string;
  ended?: string; // how it ended, as a sentence
  ok?: boolean; // ended well (exit 0, closed by the user)
};
export type Split = { kind: "split"; dir: "right" | "down"; ratio: number; a: Node; b: Node };
export type Node = Pane | Split;
export type Tab = { id: string; root: Node; focus: string }; // focus: the id of its focused pane
/** active: the shown tab's id, or null for the fixed Hosts tab. */
export type Layout = { tabs: Tab[]; active: string | null; next: number };

export type Action =
  | { type: "open"; hostId: string } // a new tab, last, active
  | { type: "close"; pane: string } // its tab goes with its last pane
  | { type: "activate"; tab: string | null }
  | { type: "cycle"; by: 1 | -1 } // through Hosts and every tab, wrapping
  | { type: "move"; tab: string; to: number } // to an index among the tabs, clamped
  | { type: "set"; pane: string; to: Partial<Pick<Pane, "state" | "sessionId" | "ended" | "ok">> };

/** Decision 2: at most this many sessions (connecting or open) per window. */
export const MAX_SESSIONS = 32;

export const empty: Layout = { tabs: [], active: null, next: 1 };

export function panes(n: Node): Pane[] {
  return n.kind === "pane" ? [n] : [...panes(n.a), ...panes(n.b)];
}

export const live = (l: Layout) => l.tabs.flatMap((t) => panes(t.root)).filter((p) => p.state !== "ended").length;

export const label = (p: Pane, name: string) => (p.copy > 1 ? `${name} (${p.copy})` : name);

/** The tab holding a pane, and the pane. */
export function find(l: Layout, paneId: string): { tab: Tab; pane: Pane } | undefined {
  for (const tab of l.tabs) {
    const pane = panes(tab.root).find((p) => p.id === paneId);
    if (pane) return { tab, pane };
  }
}

export function reduce(l: Layout, a: Action): Layout {
  switch (a.type) {
    case "open": {
      if (live(l) >= MAX_SESSIONS) return l;
      const used = new Set(l.tabs.flatMap((t) => panes(t.root)).filter((p) => p.hostId === a.hostId).map((p) => p.copy));
      let copy = 1;
      while (used.has(copy)) copy++;
      const pane: Pane = { kind: "pane", id: `p${l.next}`, hostId: a.hostId, copy, state: "connecting" };
      const tab: Tab = { id: `t${l.next}`, root: pane, focus: pane.id };
      return { tabs: [...l.tabs, tab], active: tab.id, next: l.next + 1 };
    }
    case "close": {
      const at = find(l, a.pane);
      if (!at) return l;
      const root = remove(at.tab.root, a.pane);
      if (root) {
        const focus = at.tab.focus === a.pane ? panes(root)[0].id : at.tab.focus;
        return { ...l, tabs: l.tabs.map((t) => (t === at.tab ? { ...t, root, focus } : t)) };
      }
      const i = l.tabs.indexOf(at.tab);
      const tabs = l.tabs.filter((t) => t !== at.tab);
      const active = l.active !== at.tab.id ? l.active : (tabs[i] ?? tabs[i - 1])?.id ?? null;
      return { ...l, tabs, active };
    }
    case "activate":
      return a.tab === null || l.tabs.some((t) => t.id === a.tab) ? { ...l, active: a.tab } : l;
    case "cycle": {
      const ids = [null, ...l.tabs.map((t) => t.id)];
      const i = ids.indexOf(l.active);
      return { ...l, active: ids[(i + a.by + ids.length) % ids.length] };
    }
    case "move": {
      const tab = l.tabs.find((t) => t.id === a.tab);
      if (!tab) return l;
      const tabs = l.tabs.filter((t) => t !== tab);
      tabs.splice(Math.max(0, Math.min(a.to, tabs.length)), 0, tab);
      return { ...l, tabs };
    }
    case "set": {
      const at = find(l, a.pane);
      if (!at) return l;
      const set = (n: Node): Node =>
        n.kind === "pane" ? (n.id === a.pane ? { ...n, ...a.to } : n) : { ...n, a: set(n.a), b: set(n.b) };
      return { ...l, tabs: l.tabs.map((t) => (t === at.tab ? { ...t, root: set(t.root) } : t)) };
    }
  }
}

/** n without the pane id, or null when nothing is left; a split with one side left becomes that side. */
function remove(n: Node, id: string): Node | null {
  if (n.kind === "pane") return n.id === id ? null : n;
  const a = remove(n.a, id);
  const b = remove(n.b, id);
  return a && b ? { ...n, a, b } : (a ?? b);
}
