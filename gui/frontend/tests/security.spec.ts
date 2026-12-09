// Spec 008, Part 6: the WebView rules, tested on the built app (its CSP is in the built index.html).
import { create } from "@bufbuild/protobuf";
import { expect, test, type Page } from "@playwright/test";
import { Env, GetCatalogResponseSchema } from "../src/gen/tazsh/v1/catalog_pb";
import { ErrorCode } from "../src/gen/tazsh/v1/error_pb";
import { CloseReason, PromptKind } from "../src/gen/tazsh/v1/session_pb";
import { fake } from "./fake";

// HTML that would run or embed something if it were ever parsed, and the hostile terminal text of app/clean_test.go.
const html = `<img src=x onerror="window.__pwned=1">`;
const payloads = [
  html,
  `<script>window.__pwned=1</script>`,
  `<iframe src="/"></iframe><object data="/"></object><embed src="/">`,
  "\x1b[2J\x1b]0;owned\x07\x1b]52;c;ZXZpbA==\x07\x07",
  "abc‮def",
];
const all = payloads.join(" ");

const hostile = create(GetCatalogResponseSchema, {
  catalog: {
    groups: [{ id: "g1", name: all, path: all, settings: { env: Env.PROD } }],
    hosts: [
      { id: "h1", name: html, address: all, groupId: "g1", path: `${html} / ${html}`, tags: payloads },
      { id: "h2", name: "bad " + html, address: "192.0.2.1", groupId: "g1", path: "bad " + html },
    ],
  },
  resolutions: [
    { hostId: "h1", config: { env: Env.PROD, path: html, jumpChain: [{ hostId: "h2", path: all }] } },
    { hostId: "h2", error: { code: ErrorCode.INVALID_ARGUMENT, message: all } },
  ],
});

async function load(page: Page) {
  await page.goto("/");
  await expect(page.getByRole("treeitem").first()).toBeVisible();
}

// Nothing the payloads carry became an element or ran: the only script is the bundle's.
async function inert(page: Page) {
  expect(await page.evaluate(() => (window as { __pwned?: number }).__pwned)).toBeUndefined();
  expect(await page.locator("img, iframe, frame, object, embed").count()).toBe(0);
  expect(await page.locator("script").count()).toBe(1);
  await expect(page).toHaveTitle("TAZsh");
}

test("hostile text in every surface stays text: sidebar, search, tab, dialogs, notice, status, session end", async ({ page }) => {
  const app = await fake(page, {
    catalog: hostile,
    ask: { kind: PromptKind.HOST_KEY, message: all, hostKey: { host: all, type: html, fingerprint: all } },
  });
  await load(page);
  await page.keyboard.press("ArrowRight"); // open the group: both hosts
  await expect(page.getByRole("treeitem")).toHaveCount(3);
  await expect(page.getByRole("tree")).toContainText(html);
  await inert(page);

  await page.keyboard.press("<"); // search: the results show whole paths
  await expect(page.getByRole("treeitem").first()).toContainText(`${html} / ${html}`);
  await page.keyboard.press("Escape");

  await page.keyboard.press("ArrowRight"); // into the group, on the first host
  await page.keyboard.press("Enter");
  const prod = page.getByRole("alertdialog", { name: "Connect to PROD?" });
  await expect(prod).toContainText(html);
  await inert(page);
  await page.keyboard.press("Tab");
  await page.keyboard.press("Enter");

  const key = page.getByRole("dialog", { name: "Trust this host key?" });
  await expect(key).toContainText(html);
  await inert(page);
  await key.getByRole("button", { name: "Trust this key" }).click();
  await expect(page.getByLabel("Session", { exact: true })).toContainText(html);

  await app.emit({ event: { case: "notice", value: { sessionId: "s1", message: all } } });
  await app.emit({ event: { case: "promptAsk", value: { promptId: "p2", sessionId: "s1", kind: PromptKind.KEYBOARD_INTERACTIVE, message: all } } });
  const ki = page.getByRole("dialog", { name: "The server asks" });
  await expect(ki.locator("pre")).toContainText(html);
  await expect(page.getByRole("contentinfo")).toContainText(html);
  await inert(page);
  await page.keyboard.press("Escape");

  await app.emit({ event: { case: "sessionData", value: { sessionId: "s1", data: new TextEncoder().encode(all) } } });
  await app.emit({ event: { case: "sessionClosed", value: { sessionId: "s1", reason: CloseReason.CONNECTION_LOST, error: { message: all } } } });
  await expect(page.getByText("Session connection lost")).toContainText(html);
  await inert(page);
});

test("hostile text in connect errors stays text: auth failures and the host-key mismatch panel", async ({ page }) => {
  for (const error of [
    { code: ErrorCode.AUTH_FAILED, message: all, tried: payloads },
    { code: ErrorCode.HOST_KEY_MISMATCH, message: all,
      hostKeyMismatch: { host: all, type: html, fingerprint: all, known: [{ file: all, line: 1, type: html, fingerprint: all }] } },
    { code: ErrorCode.KEY_FILE_UNREADABLE, message: all, keyFile: { identity: html, path: all } },
  ]) {
    await fake(page, { fail: { "session.open": error } });
    await load(page);
    await page.keyboard.press("ArrowRight");
    await page.keyboard.press("ArrowDown");
    await page.keyboard.press("ArrowDown");
    await page.keyboard.press("ArrowDown"); // acme / bastion: no env, no PROD question
    await page.keyboard.press("Enter");
    await expect(page.getByRole("alertdialog")).toContainText(html);
    await inert(page);
    await page.unrouteAll();
  }
});

test("the CSP refuses remote scripts, fonts and connections, inline scripts, eval and frames", async ({ page }) => {
  const remote: string[] = [];
  await page.route("https://example.test/**", (r) => (remote.push(r.request().url()), r.abort()));
  await fake(page);
  await page.goto("/");
  await expect(page.locator('meta[http-equiv="Content-Security-Policy"]')).toHaveCount(1);
  const refused = await page.evaluate(async () => {
    const seen: string[] = [];
    document.addEventListener("securitypolicyviolation", (e) => seen.push(e.effectiveDirective));
    const script = document.createElement("script");
    script.src = "https://example.test/x.js";
    document.head.append(script);
    const inline = document.createElement("script");
    inline.textContent = "window.__pwned = 1";
    document.head.append(inline);
    const frame = document.createElement("iframe");
    frame.src = "/";
    document.body.append(frame);
    await new FontFace("Remote", "url(https://example.test/x.woff2)").load().catch(() => {});
    await fetch("https://example.test/data").catch(() => {});
    // Code the page itself evaluates (here a string timer); Playwright's own evaluate is exempt from the CSP.
    setTimeout("window.__pwned = 2" as unknown as () => void, 0);
    await new Promise((r) => setTimeout(r, 200));
    return seen;
  });
  expect(new Set(refused)).toEqual(new Set(["script-src-elem", "frame-src", "font-src", "connect-src", "script-src"]));
  expect(await page.evaluate(() => (window as { __pwned?: number }).__pwned)).toBeUndefined();
  expect(remote).toEqual([]);
});

test("terminal output cannot set the title, write the clipboard or open a link", async ({ page, context }) => {
  await page.addInitScript(() => {
    const w = window as unknown as { __clipboard: string[] };
    w.__clipboard = [];
    navigator.clipboard.writeText = async (t: string) => void w.__clipboard.push(t);
  });
  const remote: string[] = [];
  await page.route("https://example.test/**", (r) => (remote.push(r.request().url()), r.abort()));
  const popups: string[] = [];
  context.on("page", (p) => popups.push(p.url()));
  const app = await fake(page);
  await load(page);
  for (const k of ["ArrowDown", "ArrowRight", "ArrowDown", "Enter"]) await page.keyboard.press(k); // homelab / pi
  await expect(page.getByRole("contentinfo")).toContainText("Connected to homelab / pi");

  const osc = "\x1b]0;owned\x07\x1b]2;owned\x1b\\\x1b]52;c;ZXZpbA==\x07\x1b]8;;https://example.test/\x07LINK\x1b]8;;\x07 pi$ ";
  await app.emit({ event: { case: "sessionData", value: { sessionId: "s1", data: new TextEncoder().encode(osc) } } });
  await expect(page.locator(".xterm-rows")).toContainText("LINK pi$");
  await page.locator(".xterm-screen").click({ position: { x: 20, y: 12 }, modifiers: ["ControlOrMeta"] }); // on LINK
  await page.locator(".xterm-screen").click({ position: { x: 20, y: 12 } });
  await page.waitForTimeout(300);

  await expect(page).toHaveTitle("TAZsh");
  expect(await page.evaluate(() => (window as unknown as { __clipboard: string[] }).__clipboard)).toEqual([]);
  expect(popups).toEqual([]);
  expect(remote).toEqual([]);
  expect(page.url()).toBe("http://127.0.0.1:9246/");
});
