// The layout model (spec 009 Part 1): no DOM, every change a (state, action) → state function.
import { expect, test } from "vitest";
import { empty, label, live, MAX_SESSIONS, panes, reduce, type Layout, type Pane } from "./layout";

const run = (...actions: Parameters<typeof reduce>[1][]) => actions.reduce(reduce, empty);
const pane = (l: Layout, i: number) => l.tabs[i].root as Pane;

test("opening a host opens a new tab with one connecting pane, and activates it", () => {
  const l = run({ type: "open", hostId: "h2" });
  expect(l.tabs).toHaveLength(1);
  expect(l.active).toBe(l.tabs[0].id);
  expect(pane(l, 0)).toMatchObject({ kind: "pane", hostId: "h2", copy: 1, state: "connecting" });
  expect(l.tabs[0].focus).toBe(pane(l, 0).id);
});

test("the same host again is another tab, numbered for its label; a freed number is reused", () => {
  let l = run({ type: "open", hostId: "h2" }, { type: "open", hostId: "h4" }, { type: "open", hostId: "h2" });
  expect(l.tabs.map((t) => label(t.root as Pane, "db-1"))).toEqual(["db-1", "db-1", "db-1 (2)"]);
  expect(new Set(l.tabs.map((t) => t.id)).size).toBe(3);
  l = reduce(l, { type: "close", pane: pane(l, 0).id });
  l = reduce(l, { type: "open", hostId: "h2" });
  expect(l.tabs.map((t) => (t.root as Pane).copy)).toEqual([1, 2, 1]);
});

test("closing the active tab activates its right neighbour, then the left, then Hosts", () => {
  let l = run({ type: "open", hostId: "a" }, { type: "open", hostId: "b" }, { type: "open", hostId: "c" });
  const [a, b, c] = l.tabs.map((t) => t.id);
  l = reduce(l, { type: "activate", tab: b });
  l = reduce(l, { type: "close", pane: pane(l, 1).id });
  expect(l.active).toBe(c);
  l = reduce(l, { type: "close", pane: pane(l, 1).id });
  expect(l.active).toBe(a);
  l = reduce(l, { type: "activate", tab: null });
  l = reduce(l, { type: "close", pane: pane(l, 0).id });
  expect(l).toMatchObject({ tabs: [], active: null });
});

test("closing a background tab keeps the active one", () => {
  let l = run({ type: "open", hostId: "a" }, { type: "open", hostId: "b" });
  l = reduce(l, { type: "close", pane: pane(l, 0).id });
  expect(l.active).toBe(l.tabs[0].id);
});

test("cycling goes through Hosts and every tab, both ways, and wraps", () => {
  let l = run({ type: "open", hostId: "a" }, { type: "open", hostId: "b" });
  const [a, b] = l.tabs.map((t) => t.id);
  const seen = [];
  for (let i = 0; i < 3; i++) seen.push((l = reduce(l, { type: "cycle", by: 1 })).active);
  expect(seen).toEqual([null, a, b]);
  expect(reduce(l, { type: "cycle", by: -1 }).active).toBe(a);
  expect(reduce(empty, { type: "cycle", by: 1 }).active).toBeNull();
});

test("moving a tab reorders it, clamped to the ends; Hosts is not among them", () => {
  let l = run({ type: "open", hostId: "a" }, { type: "open", hostId: "b" }, { type: "open", hostId: "c" });
  const [a, b, c] = l.tabs.map((t) => t.id);
  l = reduce(l, { type: "move", tab: a, to: 2 });
  expect(l.tabs.map((t) => t.id)).toEqual([b, c, a]);
  l = reduce(l, { type: "move", tab: a, to: 9 });
  expect(l.tabs.map((t) => t.id)).toEqual([b, c, a]);
  l = reduce(l, { type: "move", tab: a, to: -1 });
  expect(l.tabs.map((t) => t.id)).toEqual([a, b, c]);
  expect(l.active).toBe(c); // moving does not change which tab is active
});

test("a pane's session state is set by id", () => {
  let l = run({ type: "open", hostId: "a" }, { type: "open", hostId: "b" });
  l = reduce(l, { type: "set", pane: pane(l, 0).id, to: { state: "open", sessionId: "s1" } });
  l = reduce(l, { type: "set", pane: pane(l, 1).id, to: { state: "ended", ended: "Session closed.", ok: true } });
  expect(pane(l, 0)).toMatchObject({ state: "open", sessionId: "s1" });
  expect(pane(l, 1)).toMatchObject({ state: "ended", ended: "Session closed.", ok: true });
  expect(live(l)).toBe(1);
});

test(`at most ${MAX_SESSIONS} live sessions: the next open changes nothing; an ended one does not count`, () => {
  let l = empty;
  for (let i = 0; i < MAX_SESSIONS; i++) l = reduce(l, { type: "open", hostId: `h${i}` });
  expect(live(l)).toBe(MAX_SESSIONS);
  expect(reduce(l, { type: "open", hostId: "one-more" })).toBe(l);
  l = reduce(l, { type: "set", pane: pane(l, 0).id, to: { state: "ended" } });
  expect(reduce(l, { type: "open", hostId: "one-more" }).tabs).toHaveLength(MAX_SESSIONS + 1);
});

test("unknown ids change nothing", () => {
  const l = run({ type: "open", hostId: "a" });
  for (const a of [{ type: "close", pane: "nope" }, { type: "activate", tab: "nope" }, { type: "move", tab: "nope", to: 0 },
    { type: "set", pane: "nope", to: { state: "ended" } }] as const) expect(reduce(l, a)).toBe(l);
});

test("the layout is plain JSON: it survives a round trip unchanged", () => {
  let l = run({ type: "open", hostId: "a" }, { type: "open", hostId: "a" });
  l = reduce(l, { type: "set", pane: pane(l, 0).id, to: { state: "open", sessionId: "s1" } });
  expect(JSON.parse(JSON.stringify(l))).toEqual(l);
  expect(panes(l.tabs[1].root).map((p) => p.hostId)).toEqual(["a"]);
});
