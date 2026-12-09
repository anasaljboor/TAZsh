// The frontend's side of the bridge (spec 008 part 3, gui/bind): app/ calls and events as protobuf
// messages over a Transport, which wails.ts provides. Kept free of Wails so it is tested in Node.
import { create, fromBinary, toBinary, type DescMessage, type MessageInitShape, type MessageShape } from "@bufbuild/protobuf";
import { ErrorCode, ErrorSchema, type Error as AppError } from "./gen/tazsh/v1/error_pb";
import { EventSchema, PromptAnswerSchema, type Event } from "./gen/tazsh/v1/session_pb";

/** How bytes cross Wails: Go []byte is base64 in JSON, both ways. */
export interface Transport {
  call(method: string, request: string): Promise<string>;
  respond(promptId: string, answer: string): Promise<void>;
  ack(sessionId: string, bytes: number): Promise<void>;
  onEvent(listener: (event: string) => void): () => void;
}

/** A failed call: `error.code` is what to branch on, never the message text. */
export class CallFailed extends Error {
  constructor(readonly error: AppError) {
    super(error.message);
  }
}

export interface Bridge {
  call<I extends DescMessage, O extends DescMessage>(
    method: string, request: [I, MessageInitShape<I>], response: O,
  ): Promise<MessageShape<O>>;
  respond(promptId: string, answer: MessageInitShape<typeof PromptAnswerSchema>): Promise<void>;
  /**
   * Every event, in order. For SessionData, the handler's promise resolves once the output is written
   * (xterm's write callback): only then is it acknowledged, so a slow terminal holds back the server.
   */
  onEvent(handler: (event: Event) => void | Promise<void>): () => void;
}

export function createBridge(t: Transport): Bridge {
  return {
    async call(method, [reqSchema, req], respSchema) {
      let resp: string;
      try {
        resp = await t.call(method, toBase64(toBinary(reqSchema, create(reqSchema, req))));
      } catch (e) {
        throw failed(e);
      }
      return fromBinary(respSchema, fromBase64(resp));
    },
    async respond(promptId, answer) {
      const bytes = toBinary(PromptAnswerSchema, create(PromptAnswerSchema, answer));
      const encoded = toBase64(bytes);
      bytes.fill(0); // the base64 string cannot be wiped; the bridge zeroes its copy in Go
      try {
        await t.respond(promptId, encoded);
      } catch (e) {
        throw failed(e);
      }
    },
    onEvent(handler) {
      return t.onEvent(async (raw) => {
        const event = fromBinary(EventSchema, fromBase64(raw));
        try {
          await handler(event);
        } finally {
          // Acknowledged even if the handler failed: unacknowledged output would stall the session for good.
          if (event.event.case === "sessionData") {
            const d = event.event.value;
            await t.ack(d.sessionId, d.data.length);
          }
        }
      });
    },
  };
}

/** The pb.Error a rejection carries (gui/bind Failure: cause = {error: base64}), or an INTERNAL one. */
function failed(e: unknown): CallFailed {
  const cause = (e as { cause?: { error?: unknown } } | null)?.cause;
  if (typeof cause?.error === "string") {
    try {
      return new CallFailed(fromBinary(ErrorSchema, fromBase64(cause.error)));
    } catch {
      // fall through: not our error
    }
  }
  return new CallFailed(create(ErrorSchema, { code: ErrorCode.INTERNAL, message: e instanceof Error ? e.message : String(e) }));
}

export function toBase64(b: Uint8Array): string {
  let s = "";
  for (let i = 0; i < b.length; i += 0x8000) s += String.fromCharCode(...b.subarray(i, i + 0x8000));
  return btoa(s);
}

export function fromBase64(s: string): Uint8Array {
  const bin = atob(s);
  const b = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) b[i] = bin.charCodeAt(i);
  return b;
}
