import { create, toBinary } from "@bufbuild/protobuf";
import { describe, expect, test } from "vitest";
import { CallFailed, createBridge, fromBase64, toBase64, type Transport } from "./bridge";
import { CatalogSchema, GetCatalogRequestSchema, GetCatalogResponseSchema } from "./gen/tazsh/v1/catalog_pb";
import { ErrorCode, ErrorSchema } from "./gen/tazsh/v1/error_pb";
import { EventSchema, PromptAnswerSchema } from "./gen/tazsh/v1/session_pb";

// A Transport that records what the bridge sends; its replies stand in for gui/bind.
function fake(reply: (method: string, request: Uint8Array) => Promise<Uint8Array>) {
  const sent = { acks: [] as [string, number][], answers: [] as Uint8Array[] };
  let listener: (e: string) => void = () => {};
  const t: Transport = {
    call: async (m, r) => toBase64(await reply(m, fromBase64(r))),
    respond: async (_id, a) => void sent.answers.push(fromBase64(a)),
    ack: async (sid, n) => void sent.acks.push([sid, n]),
    onEvent: (l) => ((listener = l), () => {}),
  };
  const emit = (...events: Parameters<typeof create<typeof EventSchema>>[1][]) =>
    events.map((e) => listener(toBase64(toBinary(EventSchema, create(EventSchema, e)))) as unknown as Promise<void>);
  return { t, sent, emit };
}

// What Wails rejects with when gui/bind returns a Failure.
const rejection = (code: ErrorCode) =>
  Object.assign(new Error("call failed"), { cause: { error: toBase64(toBinary(ErrorSchema, create(ErrorSchema, { code, message: "m" }))) } });

describe("call", () => {
  test("encodes the request and decodes the response", async () => {
    const { t } = fake(async (method) => {
      expect(method).toBe("catalog.get");
      return toBinary(GetCatalogResponseSchema, create(GetCatalogResponseSchema, { catalog: create(CatalogSchema, {}) }));
    });
    const resp = await createBridge(t).call("catalog.get", [GetCatalogRequestSchema, {}], GetCatalogResponseSchema);
    expect(resp.catalog).toBeDefined();
  });

  test("a failure keeps its ErrorCode", async () => {
    const { t } = fake(() => Promise.reject(rejection(ErrorCode.HOST_KEY_MISMATCH)));
    const err = await createBridge(t).call("session.open", [GetCatalogRequestSchema, {}], GetCatalogResponseSchema).catch((e) => e);
    expect(err).toBeInstanceOf(CallFailed);
    expect((err as CallFailed).error.code).toBe(ErrorCode.HOST_KEY_MISMATCH);
  });

  test("any other rejection is INTERNAL", async () => {
    const { t } = fake(() => Promise.reject(new TypeError("wrong argument")));
    const err = await createBridge(t).call("x", [GetCatalogRequestSchema, {}], GetCatalogResponseSchema).catch((e) => e);
    expect((err as CallFailed).error.code).toBe(ErrorCode.INTERNAL);
  });
});

test("respond sends the encoded answer", async () => {
  const { t, sent } = fake(async () => new Uint8Array());
  await createBridge(t).respond("p1", { answer: new TextEncoder().encode("hunter2") });
  expect(sent.answers[0]).toEqual(toBinary(PromptAnswerSchema, create(PromptAnswerSchema, { answer: new TextEncoder().encode("hunter2") })));
});

test("events arrive in order; output is acknowledged only once written", async () => {
  const { t, sent, emit } = fake(async () => new Uint8Array());
  const seen: string[] = [];
  let written!: () => void;
  createBridge(t).onEvent((e) => {
    seen.push(e.event.case ?? "");
    if (e.event.case === "sessionData") return new Promise<void>((r) => (written = r));
  });
  emit({ event: { case: "notice", value: { sessionId: "s1", message: "hi" } } },
    { event: { case: "sessionData", value: { sessionId: "s1", data: new Uint8Array(5) } } });
  await Promise.resolve();
  expect(seen).toEqual(["notice", "sessionData"]);
  expect(sent.acks).toEqual([]); // the terminal has not written it yet
  written();
  await new Promise((r) => setTimeout(r));
  expect(sent.acks).toEqual([["s1", 5]]);
});

test("base64 round-trips every byte value", () => {
  const all = Uint8Array.from({ length: 256 * 300 }, (_, i) => i % 256);
  expect(fromBase64(toBase64(all))).toEqual(all);
});

test("output is acknowledged even when the handler fails: the session's output never stalls (audit run-5, hardening 5)", async () => {
  const { t, sent, emit } = fake(async () => new Uint8Array());
  createBridge(t).onEvent(() => {
    throw new Error("render failed");
  });
  const [done] = emit({ event: { case: "sessionData", value: { sessionId: "s1", data: new Uint8Array(3) } } });
  await expect(done).rejects.toThrow("render failed"); // still reported
  expect(sent.acks).toEqual([["s1", 3]]);
});
