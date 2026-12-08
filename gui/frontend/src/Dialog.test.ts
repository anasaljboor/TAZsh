// @vitest-environment jsdom
import { create } from "@bufbuild/protobuf";
import { flushSync, mount, unmount } from "svelte";
import { afterEach, expect, test, vi } from "vitest";
import Dialog, { type Ask } from "./Dialog.svelte";
import { ErrorCode, ErrorSchema } from "./gen/tazsh/v1/error_pb";
import { PromptAskSchema, PromptKind } from "./gen/tazsh/v1/session_pb";

let app: ReturnType<typeof mount> | undefined;
afterEach(() => {
  if (app) unmount(app);
  app = undefined;
  document.body.replaceChildren();
});

function render(q: Ask) {
  app = mount(Dialog, { target: document.body, props: { q } });
  flushSync();
  const dialog = document.querySelector<HTMLElement>("[aria-modal=true]")!;
  const name = document.getElementById(dialog.getAttribute("aria-labelledby")!)!.textContent;
  const buttons = () => [...dialog.querySelectorAll("button")].map((b) => b.textContent);
  const button = (text: string) => [...dialog.querySelectorAll("button")].find((b) => b.textContent === text)!;
  const press = (key: string, shiftKey = false) => {
    (document.activeElement as HTMLElement).dispatchEvent(new KeyboardEvent("keydown", { key, shiftKey, bubbles: true }));
    flushSync();
  };
  return { dialog, name, buttons, button, press };
}

const prompt = (kind: PromptKind, more: object = {}) =>
  create(PromptAskSchema, { promptId: "p1", sessionId: "s1", kind, ...more });

test("Connect to PROD: Cancel has focus, so a reflex Enter cancels; Escape cancels; Tab stays inside", () => {
  const done = vi.fn();
  const { dialog, name, buttons, button, press } = render({ kind: "prod", path: "acme / prod / db-1", route: ["acme / bastion"], done });
  expect(dialog.getAttribute("role")).toBe("alertdialog");
  expect(name).toBe("Connect to PROD?");
  expect(dialog.textContent).toContain("acme / prod / db-1");
  expect(dialog.textContent).toContain("PROD");
  expect(dialog.textContent).toContain("via acme / bastion");
  expect(buttons()).toEqual(["Cancel", "Connect to PROD"]);
  expect(document.activeElement).toBe(button("Cancel")); // a button's Enter is its click: Cancel

  press("Tab");
  expect(document.activeElement).toBe(button("Connect to PROD"));
  press("Tab"); // wraps: focus never leaves the dialog
  expect(document.activeElement).toBe(button("Cancel"));
  press("Tab", true);
  expect(document.activeElement).toBe(button("Connect to PROD"));

  press("Escape");
  expect(done).toHaveBeenCalledExactlyOnceWith(false);
  button("Connect to PROD").click();
  expect(done).toHaveBeenLastCalledWith(true);
});

test("unknown host key: the whole fingerprint, no text field; trusting sends exactly the fingerprint shown", () => {
  const done = vi.fn(async () => {});
  const fp = "SHA256:47DEQpj8HBSa+/TImW+5JCeuQeRkm5NMpJWZG3hSuFU";
  const { dialog, name, button, press } = render({
    kind: "prompt", path: "acme / bastion", done,
    ask: prompt(PromptKind.HOST_KEY, { message: 'Type "yes"', hostKey: { host: "[192.0.2.10]:22", type: "ssh-ed25519", fingerprint: fp } }),
  });
  expect(name).toBe("Trust this host key?");
  expect(dialog.querySelector(".mono")!.textContent).toBe(fp);
  expect(dialog.querySelector("input")).toBeNull();
  expect(document.activeElement).toBe(button("Cancel"));
  press("Escape");
  expect(done).toHaveBeenLastCalledWith({ cancel: true });
  button("Trust this key").click();
  expect(done).toHaveBeenLastCalledWith({ confirmFingerprint: fp });
});

test("password: a hidden field with focus; the answer is sent, then its bytes are zeroed and the field emptied", async () => {
  let sent: Uint8Array | undefined;
  let copy = "";
  const done = vi.fn(async (a: { answer?: Uint8Array }) => {
    sent = a.answer;
    copy = new TextDecoder().decode(a.answer);
  });
  const { dialog, name } = render({
    kind: "prompt", path: "homelab / pi", done, ask: prompt(PromptKind.PASSWORD, { message: "Password for me@pi.example.test: ", secret: true }),
  });
  const input = dialog.querySelector("input")!;
  expect(name).toBe("Password");
  expect(document.activeElement).toBe(input);
  expect(input.type).toBe("password");
  expect(input.autocomplete).toBe("off");
  expect(dialog.textContent).toContain("Password for me@pi.example.test");

  input.value = "hunter2";
  input.dispatchEvent(new Event("input", { bubbles: true }));
  dialog.querySelector("form")!.dispatchEvent(new Event("submit", { bubbles: true, cancelable: true }));
  await vi.waitFor(() => expect(done).toHaveBeenCalled());
  expect(copy).toBe("hunter2");
  expect(input.value).toBe("");
  await vi.waitFor(() => expect([...sent!].every((b) => b === 0)).toBe(true));
});

test("keyboard-interactive: the server's text above the question; a question that may echo is a text field", () => {
  const { dialog } = render({
    kind: "prompt", path: "homelab / pi", notice: "(me@pi) Use your token.", done: vi.fn(async () => {}),
    ask: prompt(PromptKind.KEYBOARD_INTERACTIVE, { message: "(me@pi) Token: ", secret: false }),
  });
  expect(dialog.querySelector("pre")!.textContent).toBe("(me@pi) Use your token.");
  expect(dialog.querySelector("input")!.type).toBe("text");
});

test("a host-key mismatch is a panel: offered and recorded keys with file and line, and no way to continue", () => {
  const done = vi.fn();
  const error = create(ErrorSchema, {
    code: ErrorCode.HOST_KEY_MISMATCH, message: "HOST KEY MISMATCH",
    hostKeyMismatch: { host: "[10.0.0.5]:22", type: "ssh-ed25519", fingerprint: "SHA256:new",
      known: [{ file: "/home/me/.tazsh/known_hosts", line: 3, type: "ssh-ed25519", fingerprint: "SHA256:old" }] },
  });
  const { dialog, name, buttons, press } = render({ kind: "error", path: "acme / prod / db-1", error, done });
  expect(name).toBe("Host key mismatch");
  expect(dialog.textContent).toContain("ssh-ed25519 SHA256:new");
  expect(dialog.textContent).toContain("/home/me/.tazsh/known_hosts:3");
  expect(dialog.textContent).toContain("remove that line");
  expect(buttons()).toEqual(["Close"]);
  press("Escape");
  expect(done).toHaveBeenCalledWith(false);
});

test("key and auth errors: the identity and path, try again for a wrong passphrase, and what was tried", () => {
  const keyFile = { identity: "deploy", path: "/home/me/.ssh/id_deploy" };
  let d = render({ kind: "error", path: "p", done: vi.fn(), error: create(ErrorSchema, { code: ErrorCode.KEY_FILE_UNREADABLE, message: "m", keyFile }) });
  expect(d.dialog.textContent).toContain("deploy");
  expect(d.dialog.textContent).toContain("/home/me/.ssh/id_deploy");
  unmount(app!);

  const retry = vi.fn();
  d = render({ kind: "error", path: "p", done: retry, error: create(ErrorSchema, { code: ErrorCode.KEY_PASSPHRASE_WRONG, message: "m", keyFile }) });
  expect(d.buttons()).toEqual(["Close", "Try again"]);
  d.button("Try again").click();
  expect(retry).toHaveBeenCalledWith(true);
  unmount(app!);

  d = render({ kind: "error", path: "p", done: vi.fn(), error: create(ErrorSchema, { code: ErrorCode.AUTH_FAILED, message: "m", tried: ["ssh-agent", "password"] }) });
  expect([...d.dialog.querySelectorAll("li")].map((l) => l.textContent)).toEqual(["ssh-agent", "password"]);
  app = undefined;
});

test("a held Enter does not submit the question: only a fresh press does (audit run-5, hardening 10)", () => {
  const { dialog } = render({
    kind: "prompt", path: "homelab / pi", done: vi.fn(async () => {}), ask: prompt(PromptKind.PASSWORD, { message: "Password: ", secret: true }),
  });
  const input = dialog.querySelector("input")!;
  const enter = (repeat: boolean) => {
    const e = new KeyboardEvent("keydown", { key: "Enter", repeat, bubbles: true, cancelable: true });
    input.dispatchEvent(e);
    return e.defaultPrevented; // a cancelled Enter keydown does not submit the form
  };
  expect(enter(true)).toBe(true);
  expect(enter(false)).toBe(false);
});
