// The app's keys (spec 009, Keyboard): ⌘ on macOS; elsewhere Ctrl+Shift, Ctrl+Tab and Alt+digit, never plain Ctrl+letter.
import { expect, test } from "vitest";
import { command } from "./keys";

type K = Partial<Pick<KeyboardEvent, "key" | "code" | "metaKey" | "ctrlKey" | "shiftKey" | "altKey">>;
const ev = (k: K) => ({ key: "", code: "", metaKey: false, ctrlKey: false, shiftKey: false, altKey: false, ...k }) as KeyboardEvent;

test.each([
  [true, { key: "t", metaKey: true }, "new"],
  [true, { key: "w", metaKey: true }, "close"],
  [true, { key: "}", code: "BracketRight", metaKey: true, shiftKey: true }, "next"],
  [true, { key: "{", code: "BracketLeft", metaKey: true, shiftKey: true }, "prev"],
  [true, { key: "3", code: "Digit3", metaKey: true }, 3],
  [true, { key: "0", code: "Digit0", metaKey: true }, 0],
  [true, { key: "ArrowLeft", code: "ArrowLeft", metaKey: true, shiftKey: true }, "left"],
  [true, { key: "ArrowRight", code: "ArrowRight", metaKey: true, shiftKey: true }, "right"],
  [true, { key: "F6" }, "pane"],
  [false, { key: "T", ctrlKey: true, shiftKey: true }, "new"],
  [false, { key: "W", ctrlKey: true, shiftKey: true }, "close"],
  [false, { key: "Tab", ctrlKey: true }, "next"],
  [false, { key: "Tab", ctrlKey: true, shiftKey: true }, "prev"],
  [false, { key: "¡", code: "Digit1", altKey: true }, 1],
  [false, { key: "0", code: "Digit0", altKey: true }, 0],
  [false, { key: "PageUp", ctrlKey: true, shiftKey: true }, "left"],
  [false, { key: "PageDown", ctrlKey: true, shiftKey: true }, "right"],
  [false, { key: "F6" }, "pane"],
])("mac=%s %o → %s", (mac, k, want) => {
  expect(command(ev(k), mac)).toBe(want);
});

test.each([
  [true, { key: "w", ctrlKey: true }], // ^W: the shell's delete-word
  [true, { key: "t", ctrlKey: true, shiftKey: true }],
  [false, { key: "w", ctrlKey: true }],
  [false, { key: "t", ctrlKey: true }],
  [false, { key: "w", metaKey: true }],
  [false, { key: "Tab" }],
  [false, { key: "1", code: "Digit1", ctrlKey: true }],
  [true, { key: "a" }],
  [false, { key: "PageUp", shiftKey: true }], // scrolls the terminal
])("mac=%s %o is the shell's", (mac, k) => {
  expect(command(ev(k), mac)).toBeUndefined();
});
