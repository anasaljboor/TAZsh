// A fake back end for the built app: it answers Wails' runtime calls (POST /wails/runtime) the way gui/bind
// does, and sends events as Go would. The app runs unchanged; nothing in it knows it is being tested.
import { create, fromBinary, toBinary, type DescMessage, type MessageInitShape } from "@bufbuild/protobuf";
import type { Page } from "@playwright/test";
import { fromBase64, toBase64 } from "../src/bridge";
import {
  GetCatalogResponseSchema, ResolveHostRequestSchema, ResolveHostResponseSchema, type GetCatalogResponse,
} from "../src/gen/tazsh/v1/catalog_pb";
import { ErrorSchema, type Error as AppError } from "../src/gen/tazsh/v1/error_pb";
import {
  EventSchema, PromptAnswerSchema, PromptAskSchema, SessionCloseRequestSchema, SessionInputRequestSchema, SessionOpenRequestSchema,
  SessionOpenResponseSchema, SessionResizeRequestSchema,
} from "../src/gen/tazsh/v1/session_pb";
import { fixture } from "../src/fixture";

export type Seen = { method: string; request: unknown };

export async function fake(page: Page, opts: {
  fail?: Record<string, MessageInitShape<typeof ErrorSchema>>;
  // session.open sends the notice, then asks these in turn, each waiting for its answer, as app/ does
  ask?: MessageInitShape<typeof PromptAskSchema> | MessageInitShape<typeof PromptAskSchema>[];
  notice?: string;
  catalog?: GetCatalogResponse;
} = {}) {
  const catalog = opts.catalog ?? fixture;
  const seen: Seen[] = [];
  const acks: number[] = [];
  const answers: { promptId: string; answer: MessageInitShape<typeof PromptAnswerSchema> }[] = [];
  let answered = () => {};
  const emit = (event: MessageInitShape<typeof EventSchema>) =>
    page.evaluate((data) => {
      (window as unknown as { _wails: { dispatchWailsEvent(e: object): void } })._wails.dispatchWailsEvent({ name: "tazsh:event", data });
    }, toBase64(toBinary(EventSchema, create(EventSchema, event))));
  let next = 1;
  const requests: Record<string, DescMessage> = {
    "session.open": SessionOpenRequestSchema,
    "session.input": SessionInputRequestSchema,
    "session.resize": SessionResizeRequestSchema,
    "session.close": SessionCloseRequestSchema,
    "host.resolve": ResolveHostRequestSchema,
  };
  await page.route("**/wails/runtime*", async (route) => {
    const body = route.request().postDataJSON() as { args?: { methodName?: string; args?: unknown[] } };
    const name = body.args?.methodName ?? "";
    const args = body.args?.args ?? [];
    const ok = (result: unknown) => route.fulfill({ contentType: "application/json", body: JSON.stringify(result) });
    if (name.endsWith(".Ack")) {
      acks.push(args[1] as number);
      return ok(null);
    }
    if (name.endsWith(".Respond")) {
      answers.push({ promptId: args[0] as string, answer: fromBinary(PromptAnswerSchema, fromBase64(args[1] as string)) });
      answered();
      return ok(null);
    }
    if (!name.endsWith(".Call")) return ok(null); // the runtime's own calls (wails:runtime:ready)
    const method = args[0] as string;
    const schema = requests[method];
    seen.push({ method, request: schema ? fromBinary(schema, fromBase64(args[1] as string)) : undefined });
    const err = opts.fail?.[method];
    if (err) {
      const e: AppError = create(ErrorSchema, err);
      return route.fulfill({
        status: 500, contentType: "application/json",
        body: JSON.stringify({ kind: "RuntimeError", message: e.message, cause: { error: toBase64(toBinary(ErrorSchema, e)) } }),
      });
    }
    switch (method) {
      case "catalog.get":
        return ok(toBase64(toBinary(GetCatalogResponseSchema, catalog)));
      case "host.resolve": {
        const ref = (seen.at(-1)!.request as { hostRef: string }).hostRef;
        const config = catalog.resolutions.find((r) => r.hostId === ref)?.config;
        return ok(toBase64(toBinary(ResolveHostResponseSchema, create(ResolveHostResponseSchema, { config }))));
      }
      case "session.open": {
        const { openRef } = seen.at(-1)!.request as { openRef: string };
        const sessionId = `s${next}`;
        if (opts.notice) await emit({ event: { case: "notice", value: { sessionId, openRef, message: opts.notice } } });
        for (const [i, ask] of [opts.ask ?? []].flat().entries()) {
          const wait = new Promise<void>((done) => (answered = done));
          await emit({ event: { case: "promptAsk", value: { promptId: `p${i + 1}`, sessionId, openRef, ...ask } } });
          await wait;
        }
        return ok(toBase64(toBinary(SessionOpenResponseSchema, create(SessionOpenResponseSchema, { sessionId: `s${next++}` }))));
      }
      default:
        return ok(""); // an empty response message
    }
  });
  return {
    seen,
    acks,
    answers,
    calls: (method: string) => seen.filter((s) => s.method === method).map((s) => s.request),
    emit,
  };
}
