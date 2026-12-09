// @vitest-environment jsdom
// Many sessions at once (spec 009 Part 1): each open asks its own questions under its own host and tab,
// a question from a background tab brings that tab forward first, and a closed pane's open asks nothing.
import { create, type DescMessage, type MessageInitShape } from "@bufbuild/protobuf";
import { flushSync, mount, tick, unmount } from "svelte";
import { afterEach, beforeAll, expect, test, vi } from "vitest";
import App from "./App.svelte";
import type { Bridge } from "./bridge";
import { fixture } from "./fixture";
import { ResolveHostResponseSchema } from "./gen/tazsh/v1/catalog_pb";
import { CloseReason, PromptKind, type Event, type SessionOpenRequest } from "./gen/tazsh/v1/session_pb";

beforeAll(() => {
  // What xterm.js needs that jsdom lacks.
  window.matchMedia ??= ((q: string) => ({ matches: false, media: q, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {} })) as never;
  Element.prototype.setPointerCapture ??= () => {};
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as never;
});

let app: ReturnType<typeof mount> | undefined;
afterEach(() => {
  if (app) unmount(app);
  app = undefined;
  document.body.replaceChildren();
});

type Open = { req: SessionOpenRequest; resolve: (id: string) => void };

function render() {
  const opens: Open[] = [];
  const closed: string[] = [];
  let handler: (e: Event) => void | Promise<void> = () => {};
  const respond = vi.fn(async () => {});
  const bridge: Bridge = {
    async call<I extends DescMessage>(method: string, [schema, req]: [I, MessageInitShape<I>], resp: DescMessage) {
      const r = create(schema, req) as never as Record<string, unknown>;
      if (method === "catalog.get") return fixture as never;
      if (method === "host.resolve") {
        const config = fixture.resolutions.find((x) => x.hostId === r.hostRef)?.config;
        return create(ResolveHostResponseSchema, { config }) as never;
      }
      if (method === "session.open") {
        return new Promise((done) => {
          opens.push({ req: r as never, resolve: (sessionId) => done(create(resp, { sessionId } as never) as never) });
        });
      }
      if (method === "session.close") closed.push(r.sessionId as string);
      return create(resp) as never;
    },
    respond,
    onEvent(h) {
      handler = h;
      return () => {};
    },
  };
  app = mount(App, { target: document.body, props: { bridge } });
  flushSync();
  const settle = async () => {
    for (let i = 0; i < 5; i++) await tick();
    flushSync();
  };
  const el = (sel: string) => document.querySelector<HTMLElement>(sel)!;
  const button = (text: string) => [...document.querySelectorAll("button")].find((b) => b.textContent === text)!;
  const dialog = () => document.querySelector<HTMLElement>("[aria-modal=true]");
  const tabs = () => [...document.querySelectorAll<HTMLElement>("[role=tab]")];
  const selected = () => tabs().find((t) => t.getAttribute("aria-selected") === "true")?.textContent?.trim();
  const connect = async (...ids: string[]) => {
    for (const id of ids) {
      if (id.startsWith("g")) el(`#${id}`).click();
      else el(`#${id}`).dispatchEvent(new MouseEvent("dblclick", { bubbles: true }));
      await settle();
    }
  };
  const emit = async (event: Event["event"]) => {
    await handler({ event } as Event);
    await settle();
  };
  return { opens, closed, respond, el, button, dialog, emit, settle, tabs, selected, connect };
}

const password = (promptId: string, open: Open, message = "Password: ") => ({
  case: "promptAsk", value: { promptId, sessionId: "", openRef: open.req.openRef, kind: PromptKind.PASSWORD, message, secret: true },
}) as Event["event"];

test("two tabs connecting at once: each asks its own question, under its own host and tab", async () => {
  const { opens, respond, button, dialog, emit, settle, tabs, connect } = render();
  await settle();
  await connect("g-g4", "h-h4", "g-g1", "g-g3", "h-h3"); // homelab / pi, then acme / staging / web-1
  expect(opens.map((o) => o.req.hostRef)).toEqual(["h4", "h3"]);
  expect(new Set(opens.map((o) => o.req.openRef)).size).toBe(2);
  expect(tabs().map((t) => t.textContent?.replace(/\s+/g, " ").trim())).toEqual(["Hosts", "pi dev connecting…", "web-1 staging connecting…"]);

  await emit(password("p1", opens[0]));
  expect(dialog()?.textContent).toContain("homelab / pi");
  expect(dialog()?.textContent).toContain("tab pi");
  (dialog()!.querySelector("input") as HTMLInputElement).value = "x";
  button("Cancel").click();
  await settle();
  await emit(password("p2", opens[1]));
  expect(dialog()?.textContent).toContain("acme / staging / web-1");
  expect(respond).toHaveBeenCalledExactlyOnceWith("p1", { cancel: true }); // the user's own Cancel: nothing refused unseen
});

test("a question from a background tab brings its tab forward before the dialog shows; questions wait in line", async () => {
  const { opens, button, dialog, emit, settle, selected, connect } = render();
  await settle();
  await connect("g-g4", "h-h4", "g-g1", "g-g3", "h-h3");
  expect(selected()).toContain("web-1");
  await emit(password("p1", opens[0]));
  expect(selected()).toContain("pi");
  expect(dialog()?.textContent).toContain("homelab / pi");

  await emit(password("p2", opens[1])); // waits behind pi's: pi stays in front
  expect(selected()).toContain("pi");
  button("Cancel").click();
  await settle();
  expect(selected()).toContain("web-1");
  expect(dialog()?.textContent).toContain("acme / staging / web-1");
});

test("a tab shows ? while its question waits", async () => {
  const { opens, emit, settle, tabs, connect } = render();
  await settle();
  await connect("g-g4", "h-h4", "g-g1", "g-g3", "h-h3");
  await emit(password("p1", opens[0]));
  await emit(password("p2", opens[1]));
  expect(tabs()[2].textContent).toContain("?");
});

test("closing a pane while it connects: its questions are refused unseen, its notices dropped, its session closed", async () => {
  const { opens, closed, respond, dialog, emit, settle, tabs, connect } = render();
  await settle();
  await connect("g-g4", "h-h4");
  document.querySelector<HTMLElement>("[aria-label='Close pi']")!.click();
  await settle();
  expect(tabs()).toHaveLength(1); // Hosts
  await emit({ case: "notice", value: { sessionId: "", openRef: opens[0].req.openRef, message: "(root@pi) Welcome" } as never });
  await emit(password("p1", opens[0]));
  expect(dialog()).toBeNull();
  expect(respond).toHaveBeenCalledExactlyOnceWith("p1", { cancel: true });
  expect(document.body.textContent).not.toContain("Welcome");
  opens[0].resolve("s1");
  await settle();
  expect(closed).toEqual(["s1"]);
});

test("the same host twice: two tabs, two sessions, labelled pi and pi (2); output goes to its own pane", async () => {
  const { opens, emit, settle, tabs, connect } = render();
  await settle();
  await connect("g-g4", "h-h4", "h-h4");
  expect(tabs().slice(1).map((t) => t.querySelector(".label")?.textContent)).toEqual(["pi", "pi (2)"]);
  opens[0].resolve("s1");
  opens[1].resolve("s2");
  await settle();
  expect(tabs().slice(1).map((t) => t.textContent)).not.toContain("connecting…");
  await emit({ case: "sessionClosed", value: { sessionId: "s1", reason: CloseReason.EXITED, exitCode: 0 } as never });
  expect(tabs()[1].textContent).toContain("ended");
  expect(tabs()[2].textContent).not.toContain("ended");
});

test(`the 33rd session is refused with a clear message; nothing is opened`, async () => {
  const { opens, el, settle, connect } = render();
  await settle();
  await connect("g-g4");
  for (let i = 0; i < 32; i++) await connect("h-h4");
  expect(opens).toHaveLength(32);
  await connect("h-h4");
  expect(opens).toHaveLength(32);
  expect(el("footer").textContent).toContain("32 sessions are open");
});
