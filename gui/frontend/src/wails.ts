// The Transport over Wails: gui/bind.Bridge's bound methods and its one event.
import { Call, Events } from "@wailsio/runtime";
import type { Transport } from "./bridge";

const bridge = "github.com/anasaljboor/tazsh/gui/bind.Bridge."; // Wails' name: package path, type, method

export const wails: Transport = {
  call: (method, request) => Call.ByName(bridge + "Call", method, request),
  respond: (promptId, answer) => Call.ByName(bridge + "Respond", promptId, answer),
  ack: (sessionId, bytes) => Call.ByName(bridge + "Ack", sessionId, bytes),
  onEvent: (listener) => Events.On("tazsh:event", (e) => listener(e.data as string)),
};
