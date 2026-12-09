import { expect, test, type Page } from "@playwright/test";
import { ErrorCode } from "../src/gen/tazsh/v1/error_pb";
import { CloseReason, PromptKind } from "../src/gen/tazsh/v1/session_pb";
import { fake } from "./fake";

const rows = (page: Page) => page.locator(".xterm-rows");

// Keyboard only: open acme, then acme / prod, then Enter on db-1 (PROD: the dialog asks first).
async function pickDb1(page: Page) {
  await page.goto("/");
  await expect(page.getByRole("treeitem").first()).toContainText("acme");
  for (const k of ["ArrowRight", "ArrowRight", "ArrowRight", "ArrowDown", "Enter"]) await page.keyboard.press(k);
}

async function connectDb1(page: Page) {
  await pickDb1(page);
  await expect(page.getByRole("alertdialog", { name: "Connect to PROD?" })).toBeVisible();
  await page.keyboard.press("Tab");
  await page.keyboard.press("Enter"); // on "Connect to PROD"
}

test("connect a host: the tab names it with its env, output shows, keys go to the session, the end is shown", async ({ page }) => {
  const app = await fake(page);
  await connectDb1(page);

  await expect.poll(() => app.calls("session.open")).toHaveLength(1);
  expect(app.calls("session.open")[0]).toMatchObject({ hostRef: "h2", pty: true, interactive: true });
  const tab = page.getByRole("tab", { selected: true });
  await expect(tab).toContainText("db-1");
  await expect(tab).toContainText("PROD");
  await expect(page.getByRole("contentinfo")).toContainText("Connected to acme / prod / db-1");

  await app.emit({ event: { case: "sessionData", value: { sessionId: "s1", data: new TextEncoder().encode("db-1$ ") } } });
  await expect(rows(page)).toContainText("db-1$");
  await expect.poll(() => app.acks).toEqual([6]); // acknowledged once written

  await page.keyboard.type("ls\r");
  await expect.poll(() => app.calls("session.input").map((r) => new TextDecoder().decode((r as { data: Uint8Array }).data)).join(""))
    .toBe("ls\r");

  await app.emit({ event: { case: "sessionClosed", value: { sessionId: "s1", reason: CloseReason.EXITED, exitCode: 3 } } });
  await expect(page.getByRole("main").getByText("Session exited with code 3.")).toBeVisible();
  await expect(page.getByRole("contentinfo")).toContainText("Session exited with code 3.");
  await expect(page.getByRole("button", { name: "Reconnect" })).toBeFocused();
  await page.keyboard.press("Enter");
  await expect(page.getByRole("alertdialog", { name: "Connect to PROD?" })).toBeVisible(); // asked again on reconnect
  await page.keyboard.press("Tab");
  await page.keyboard.press("Enter");
  await expect.poll(() => app.calls("session.open")).toHaveLength(2);
});

test("Connect to PROD: a reflex Enter cancels, nothing opens, and focus goes back to the host", async ({ page }) => {
  const app = await fake(page);
  await pickDb1(page);
  const ask = page.getByRole("alertdialog", { name: "Connect to PROD?" });
  await expect(ask).toContainText("via acme / bastion");
  await page.keyboard.press("Enter");
  await expect(ask).toBeHidden();
  await expect(page.getByRole("tree")).toBeFocused();
  await expect(page.getByRole("tree")).toHaveAttribute("aria-activedescendant", "h-h2");
  await page.keyboard.press("Enter");
  await expect(ask).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(ask).toBeHidden();
  expect(app.calls("session.open")).toHaveLength(0);
});

test("an unknown host key is asked in a dialog while connecting; trusting answers with the fingerprint shown", async ({ page }) => {
  const fingerprint = "SHA256:47DEQpj8HBSa+/TImW+5JCeuQeRkm5NMpJWZG3hSuFU";
  const app = await fake(page, { ask: { kind: PromptKind.HOST_KEY, hostKey: { host: "[192.0.2.10]:22", type: "ssh-ed25519", fingerprint } } });
  await connectDb1(page);
  const ask = page.getByRole("dialog", { name: "Trust this host key?" });
  await expect(ask).toContainText(fingerprint);
  await expect(ask).toContainText("acme / prod / db-1");
  await expect(ask.getByRole("button", { name: "Cancel" })).toBeFocused();
  await ask.getByRole("button", { name: "Trust this key" }).click();
  await expect(page.getByRole("contentinfo")).toContainText("Connected to acme / prod / db-1");
  expect(app.answers).toEqual([{ promptId: "p1", answer: expect.objectContaining({ confirmFingerprint: fingerprint, cancel: false }) }]);
});

test("a host-key mismatch shows the panel with no way to continue", async ({ page }) => {
  await fake(page, { fail: { "session.open": { code: ErrorCode.HOST_KEY_MISMATCH, message: "HOST KEY MISMATCH",
    hostKeyMismatch: { host: "[10.0.0.5]:22", type: "ssh-ed25519", fingerprint: "SHA256:new",
      known: [{ file: "/home/me/.tazsh/known_hosts", line: 3, type: "ssh-ed25519", fingerprint: "SHA256:old" }] } } } });
  await connectDb1(page);
  const panel = page.getByRole("alertdialog", { name: "Host key mismatch" });
  await expect(panel).toContainText("/home/me/.tazsh/known_hosts:3");
  await expect(panel.getByRole("button")).toHaveText(["Close"]);
  await page.keyboard.press("Enter");
  await expect(panel).toBeHidden();
});

// Spec 009 Part 1: every connect is a new tab, and the keys of the table in the spec, on this platform.
test("tabs: each connect a new tab, keys switch, move and close them, the Hosts tab stays", async ({ page }) => {
  const app = await fake(page);
  const mac = await page.evaluate(() => navigator.userAgent.includes("Mac"));
  const k = mac
    ? { new: "Meta+t", close: "Meta+w", next: "Meta+Shift+BracketRight", prev: "Meta+Shift+BracketLeft", tab: (n: number) => `Meta+Digit${n}`,
        left: "Meta+Shift+ArrowLeft", right: "Meta+Shift+ArrowRight" }
    : { new: "Control+Shift+T", close: "Control+Shift+W", next: "Control+Tab", prev: "Control+Shift+Tab", tab: (n: number) => `Alt+Digit${n}`,
        left: "Control+Shift+PageUp", right: "Control+Shift+PageDown" };
  const tabs = page.getByRole("tab");
  const selected = page.getByRole("tab", { selected: true });

  await connectDb1(page);
  await expect(page.getByRole("contentinfo")).toContainText("Connected to acme / prod / db-1");
  await page.keyboard.press(k.new);
  await expect(page.getByRole("searchbox")).toBeFocused();
  await page.keyboard.type("pi");
  await page.keyboard.press("Enter");
  await expect(page.getByRole("contentinfo")).toContainText("Connected to homelab / pi");
  await page.keyboard.press(k.new);
  await page.keyboard.type("pi");
  await page.keyboard.press("Enter");
  await expect(tabs).toHaveText([/^Hosts/, /^db-1/, /^pi/, /^pi \(2\)/]);
  await expect(selected).toHaveText(/^pi \(2\)/);
  expect(app.calls("session.close")).toHaveLength(0); // the other sessions stay open

  await page.keyboard.press(k.tab(1));
  await expect(selected).toHaveText(/^db-1/);
  await expect(page.getByRole("contentinfo").getByRole("status")).toHaveText("Connected to acme / prod / db-1");
  await page.keyboard.press(k.prev);
  await expect(selected).toHaveText("Hosts");
  await page.keyboard.press(k.prev);
  await expect(selected).toHaveText(/^pi \(2\)/);
  await page.keyboard.press(k.next);
  await expect(selected).toHaveText("Hosts");
  await page.keyboard.press(k.tab(2));
  await expect(selected).toHaveText(/^pi/);

  await page.keyboard.press(k.left);
  await expect(tabs).toHaveText([/^Hosts/, /^pi/, /^db-1/, /^pi \(2\)/]);
  await page.keyboard.press(k.left); // already first: stays, Hosts is never moved
  await page.keyboard.press(k.right);
  await page.keyboard.press(k.right);
  await expect(tabs).toHaveText([/^Hosts/, /^db-1/, /^pi \(2\)/, /^pi/]);

  await page.keyboard.press(k.close); // pi (session s2): closed with its tab, no question (decision 4)
  await expect(tabs).toHaveText([/^Hosts/, /^db-1/, /^pi \(2\)/]);
  await expect(selected).toHaveText(/^pi \(2\)/);
  expect(app.calls("session.close")).toEqual([expect.objectContaining({ sessionId: "s2" })]);

  await page.keyboard.press(k.tab(0));
  await expect(selected).toHaveText("Hosts");
  await expect(page.getByRole("tree")).toBeFocused();
  await page.keyboard.press(k.close); // the Hosts tab cannot be closed
  await expect(tabs).toHaveCount(3);
});

test("a hidden tab keeps receiving output; dragging a tab reorders it", async ({ page }) => {
  const app = await fake(page);
  await page.goto("/");
  await expect(page.getByRole("treeitem").first()).toBeVisible();
  for (const k of ["ArrowDown", "ArrowRight", "ArrowDown", "Enter"]) await page.keyboard.press(k); // homelab / pi
  await expect(page.getByRole("contentinfo")).toContainText("Connected to homelab / pi");
  await page.getByRole("tree").focus();
  await page.keyboard.press("Enter"); // pi again
  await expect(page.getByRole("contentinfo")).toContainText("Connected to homelab / pi");

  await app.emit({ event: { case: "sessionData", value: { sessionId: "s1", data: new TextEncoder().encode("first$ ") } } });
  await expect.poll(() => app.acks).toEqual([7]); // written to the hidden terminal, and acknowledged
  await page.getByRole("tab", { name: /^pi\b(?! \()/ }).click();
  await expect(page.locator(".pane:visible .xterm-rows")).toContainText("first$");

  const tabs = page.getByRole("tab");
  const first = await tabs.nth(1).boundingBox();
  const second = await tabs.nth(2).boundingBox();
  await page.mouse.move(first!.x + 10, first!.y + 10);
  await page.mouse.down();
  await page.mouse.move(second!.x + second!.width - 5, second!.y + 10, { steps: 5 });
  await page.mouse.up();
  await expect(tabs).toHaveText([/^Hosts/, /^pi \(2\)/, /^pi(?! \()/]);
});

test("a failed connect shows the app's error and offers to try again", async ({ page }) => {
  await fake(page, { fail: { "session.open": { code: 9, message: "unknown host key for [10.0.0.5]:22" } } });
  await connectDb1(page);
  await expect(page.getByRole("contentinfo")).toContainText("unknown host key for [10.0.0.5]:22");
  await expect(page.getByRole("button", { name: "Reconnect" })).toBeFocused();
});

// shortcut: goldens for macOS only (fonts differ per OS); add Linux and Windows ones from CI when bundled fonts make them stable.
for (const scheme of ["dark", "light"] as const) {
  test(`looks right in ${scheme}`, async ({ page }) => {
    test.skip(!(await page.evaluate(() => navigator.userAgent.includes("Mac"))), "goldens are recorded on macOS");
    await page.emulateMedia({ colorScheme: scheme });
    await page.setViewportSize({ width: 960, height: 540 });
    const app = await fake(page);
    await pickDb1(page);
    await expect(page).toHaveScreenshot(`prod-dialog-${scheme}.png`, { maxDiffPixelRatio: 0.01 });
    await page.keyboard.press("Tab");
    await page.keyboard.press("Enter");
    await app.emit({ event: { case: "sessionData", value: { sessionId: "s1", data: new TextEncoder().encode("Last login: never\r\ndb-1$ ") } } });
    await expect(rows(page)).toContainText("db-1$");
    await page.keyboard.press("F6");
    await expect(page).toHaveScreenshot(`window-${scheme}.png`, { maxDiffPixelRatio: 0.01 });
  });
}

test("the server learns the terminal's real size: the terminal is hidden until the first connect", async ({ page }) => {
  const app = await fake(page, { ask: { kind: PromptKind.PASSWORD, message: "Password: ", secret: true } });
  await page.goto("/");
  await expect(page.getByRole("treeitem").first()).toBeVisible();
  for (const k of ["ArrowDown", "ArrowRight", "ArrowDown", "Enter"]) await page.keyboard.press(k); // homelab / pi
  await expect(page.getByRole("dialog", { name: "Password" })).toBeVisible();
  await page.keyboard.type("pw");
  await page.keyboard.press("Enter");
  await expect(page.getByRole("contentinfo")).toContainText("Connected to homelab / pi");
  // The size the server was told last (open, then any resize) is the terminal's own.
  await expect.poll(async () => {
    const sizes = [...app.calls("session.open"), ...app.calls("session.resize")].map((r) => (r as { size: { rows: number } }).size.rows);
    return sizes.at(-1) === (await rows(page).locator("> div").count());
  }).toBe(true);
});

// From the macOS manual check (2026-12-09).
test("when a session ends, the status line says what the banner says, with one period", async ({ page }) => {
  const app = await fake(page);
  await page.goto("/");
  await expect(page.getByRole("treeitem").first()).toBeVisible();
  for (const k of ["ArrowDown", "ArrowRight", "ArrowDown", "Enter"]) await page.keyboard.press(k); // homelab / pi
  await expect(page.getByRole("contentinfo")).toContainText("Connected to homelab / pi");
  await app.emit({ event: { case: "sessionClosed", value: {
    sessionId: "s1", reason: CloseReason.FAILED, error: { message: "no shell; log in again." } } } });
  const banner = page.getByRole("main").getByRole("status");
  await expect(banner).toContainText("Session could not start: no shell; log in again.");
  await expect(banner).not.toContainText("..");
  await expect(page.getByRole("contentinfo").getByRole("status")).toHaveText(await banner.locator("span").innerText());
});

test("a connect error with a dialog: the full text in the dialog, a short summary in the banner and status line", async ({ page }) => {
  const full = "connect acme / prod / db-1: HOST KEY MISMATCH for [10.0.0.5]:22: the server offered ssh-ed25519 SHA256:new";
  await fake(page, { fail: { "session.open": { code: ErrorCode.HOST_KEY_MISMATCH, message: full,
    hostKeyMismatch: { host: "[10.0.0.5]:22", type: "ssh-ed25519", fingerprint: "SHA256:new", known: [] } } } });
  await connectDb1(page);
  const panel = page.getByRole("alertdialog", { name: "Host key mismatch" });
  await expect(panel).toBeVisible();
  await page.keyboard.press("Enter");
  await expect(panel).toBeHidden();
  const summary = "Host key mismatch — connection refused.";
  await expect(page.getByRole("main").getByRole("status")).toContainText(summary);
  await expect(page.getByRole("contentinfo").getByRole("status")).toHaveText(summary);
  await expect(page.getByRole("main")).not.toContainText("SHA256:new");
  await expect(page.getByRole("contentinfo")).not.toContainText("SHA256:new");
});

test("when the catalog cannot be read, the window says so and can try again", async ({ page }) => {
  await fake(page, { fail: { "catalog.get": { code: ErrorCode.INTERNAL, message: "open /home/me/.config/tazsh/tazsh.db: owned by another user" } } });
  await page.goto("/");
  const alert = page.getByRole("alert");
  await expect(alert).toContainText("TAZsh cannot read its hosts");
  await expect(alert).toContainText("owned by another user");
  await page.unrouteAll();
  await fake(page);
  await alert.getByRole("button", { name: "Try again" }).click();
  await expect(page.getByRole("treeitem").first()).toBeVisible();
  await expect(alert).toBeHidden();
});
