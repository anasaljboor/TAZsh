// @vitest-environment jsdom
// Which open a question belongs to (audit run-5): a replaced open still connecting must not ask the
// user under the new host's name; the current open's own questions, which come before session.open
// returns, must still be asked.
import { create, type DescMessage, type MessageInitShape } from "@bufbuild/protobuf";
import { flushSync, mount, tick, unmount } from "svelte";
import { afterEach, beforeAll, expect, test, vi } from "vitest";
import App from "./App.svelte";
import type { Bridge } from "./bridge";
import { fixture } from "./fixture";
import { ResolveHostResponseSchema } from "./gen/tazsh/v1/catalog_pb";
import { PromptKind, type Event, type SessionOpenRequest } from "./gen/tazsh/v1/session_pb";

beforeAll(() => {
  // What xterm.js needs that jsdom lacks.
  window.matchMedia ??= ((q: string) => ({ matches: false, media: q, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {} })) as never;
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
  const emit = async (event: Event["event"]) => {
    await handler({ event } as Event);
    await settle();
  };
  return { opens, closed, respond, el, button, dialog, emit, settle };
}

test("a replaced open's questions are cancelled unseen; the current open's own are asked, under its host", async () => {
  const { opens, closed, respond, el, button, dialog, emit, settle } = render();
  await settle();
  el("#g-g4").click(); // homelab
  flushSync();
  el("#h-h4").dispatchEvent(new MouseEvent("dblclick", { bubbles: true })); // A: homelab / pi, never connects
  await settle();
  expect(opens).toHaveLength(1);

  el("#g-g1").click(); // acme
  flushSync();
  el("#g-g2").click(); // acme / prod
  flushSync();
  el("#h-h2").dispatchEvent(new MouseEvent("dblclick", { bubbles: true })); // B: acme / prod / db-1
  await settle();
  button("Close and connect").click();
  await settle();
  // A asks while "Connect to PROD?" is up: A is still the tab, so its question waits in line, named by A.
  const a = opens[0];
  await emit({ case: "promptAsk", value: {
    promptId: "pA1", sessionId: "s1", openRef: a.req.openRef, kind: PromptKind.PASSWORD, message: "Password for root@10.0.0.6: ", secret: true,
  } as never });
  button("Connect to PROD").click();
  await settle();
  expect(respond).toHaveBeenCalledExactlyOnceWith("pA1", { cancel: true }); // B replaced A: refused, never shown
  respond.mockClear();
  expect(opens).toHaveLength(2);
  const b = opens[1];
  expect(a.req.openRef).not.toBe("");
  expect(b.req.openRef).not.toBe(a.req.openRef);

  // A's server asks for a password, and sends a banner: neither reaches the user.
  await emit({ case: "notice", value: { sessionId: "s1", openRef: a.req.openRef, message: "(root@10.0.0.5) Welcome" } as never });
  await emit({ case: "promptAsk", value: {
    promptId: "pA", sessionId: "s1", openRef: a.req.openRef, kind: PromptKind.PASSWORD, message: "Password for root@10.0.0.5: ", secret: true,
  } as never });
  expect(dialog()).toBeNull();
  expect(respond).toHaveBeenCalledExactlyOnceWith("pA", { cancel: true });
  expect(document.body.textContent).not.toContain("Welcome");

  // B's own password question, before its session.open returns: asked, and named by B's host.
  await emit({ case: "promptAsk", value: {
    promptId: "pB", sessionId: "s2", openRef: b.req.openRef, kind: PromptKind.PASSWORD, message: "Password for deploy@10.0.0.5: ", secret: true,
  } as never });
  expect(dialog()?.textContent).toContain("acme / prod / db-1");

  // A connects after all: closed at once.
  a.resolve("s1");
  await settle();
  expect(closed).toEqual(["s1"]);
});

test("a question names the host of the open that asks, not the tab on screen", async () => {
  const { opens, el, dialog, emit, settle } = render();
  await settle();
  el("#g-g4").click();
  flushSync();
  el("#h-h4").dispatchEvent(new MouseEvent("dblclick", { bubbles: true }));
  await settle();
  await emit({ case: "promptAsk", value: {
    promptId: "p1", sessionId: "s1", openRef: opens[0].req.openRef, kind: PromptKind.HOST_KEY,
    hostKey: { host: "pi.example.test:22", type: "ssh-ed25519", fingerprint: "SHA256:x" },
  } as never });
  expect(dialog()?.textContent).toContain("homelab / pi");
});
