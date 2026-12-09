<script lang="ts">
  // The window (spec 008, Parts 4 and 5): sidebar, one terminal tab, status line, and dialogs one at a time.
  import { onMount, tick } from "svelte";
  import { CallFailed, type Bridge } from "./bridge";
  import Dialog, { dialogErrors, summary, type Ask } from "./Dialog.svelte";
  import EnvBadge from "./EnvBadge.svelte";
  import { envName } from "./catalog";
  import {
    Env, GetCatalogRequestSchema, GetCatalogResponseSchema, ResolveHostRequestSchema, ResolveHostResponseSchema,
    type GetCatalogResponse, type Host,
  } from "./gen/tazsh/v1/catalog_pb";
  import {
    CloseReason, SessionCloseRequestSchema, SessionCloseResponseSchema, SessionInputRequestSchema,
    SessionInputResponseSchema, SessionOpenRequestSchema, SessionOpenResponseSchema, SessionResizeRequestSchema,
    PromptKind, SessionResizeResponseSchema, type SessionClosed,
  } from "./gen/tazsh/v1/session_pb";
  import { SvelteMap } from "svelte/reactivity";
  import Sidebar from "./Sidebar.svelte";
  import Terminal from "./Terminal.svelte";

  let { bridge }: { bridge: Bridge } = $props();

  type Tab = { host: Host; id?: string; state: "connecting" | "open" | "ended"; ended?: string; ok?: boolean };

  let catalog = $state<GetCatalogResponse>();
  let tab = $state<Tab>();
  let status = $state({ text: "", error: false });
  let replacing = $state<Host>(); // asked: close the open session to connect this host?
  let help = $state(false);
  let dialogs = $state.raw<Ask[]>([]); // the first is shown; the rest wait their turn
  // The open() calls whose session.open has not returned, by the open_ref each sent: their questions and
  // notices come before the session id does (audit run-5). Only the newest is current; the others were
  // replaced while connecting, and are closed once their session.open returns.
  type Opening = { host: Host; notice: string; current: boolean }; // notice: shown above its keyboard-interactive questions
  const openings = new SvelteMap<string, Opening>();
  let refs = 0;
  let sidebar: Sidebar;
  let term: Terminal;
  let reconnectBtn = $state<HTMLButtonElement>();
  let cancelBtn = $state<HTMLButtonElement>();
  let opening: Promise<unknown> = Promise.resolve();
  let sent: Promise<unknown> = Promise.resolve(); // input and resizes go one at a time, in order

  const mac = navigator.userAgent.includes("Mac");
  const closeKey = mac ? "⌘W" : "Ctrl+Shift+W";
  const env = $derived(tab && envName(resolution(tab.host)?.config?.env));

  function resolution(h: Host) {
    return catalog?.resolutions.find((r) => r.hostId === h.id);
  }
  /** text as a sentence: a period unless it has one. */
  const sentence = (text: string) => (text.endsWith(".") ? text : text + ".");
  function fail(e: unknown) {
    status = { text: e instanceof CallFailed ? e.error.message : String(e), error: true };
  }

  let loadError = $state<string>(); // why the catalog cannot be read (its database or folder): shown in the window
  async function load() {
    try {
      catalog = await bridge.call("catalog.get", [GetCatalogRequestSchema, {}], GetCatalogResponseSchema);
      loadError = undefined;
    } catch (e) {
      loadError = e instanceof CallFailed ? e.error.message : String(e);
    }
  }

  let back: HTMLElement | null = null; // focus before the first dialog: inert would drop it
  function setDialogs(list: Ask[]) {
    if (!dialogs.length && list.length) back = document.activeElement as HTMLElement | null;
    const restore = dialogs.length > 0 && !list.length ? back : null;
    dialogs = list;
    if (restore) void tick().then(() => restore.focus()); // once the window is no longer inert
  }
  const show = (q: Ask) => setDialogs([...dialogs, q]);
  const hide = (q: Ask) => setDialogs(dialogs.filter((d) => d !== q));
  /** Drops the questions of a session that ended: their answers can no longer be used. */
  const dropPrompts = () => setDialogs(dialogs.filter((d) => d.kind !== "prompt"));

  /** Asks "Connect to PROD?" when the host resolves to prod now; false: do not connect. */
  async function confirmProd(host: Host): Promise<boolean> {
    let cfg;
    try {
      cfg = (await bridge.call("host.resolve", [ResolveHostRequestSchema, { hostRef: host.id }], ResolveHostResponseSchema)).config;
    } catch (e) {
      fail(e);
      return false;
    }
    if (cfg?.env !== Env.PROD) return true;
    const ok = await new Promise<boolean>((done) => {
      const q: Ask = { kind: "prod", path: host.path, route: cfg.jumpChain.map((j) => j.path), done: (ok) => (hide(q), done(ok)) };
      show(q);
    });
    if (!ok) status = { text: `Not connected to ${host.path}`, error: false };
    return ok;
  }

  function connect(host: Host) {
    if (tab && tab.state !== "ended") {
      replacing = host; // tabs come in 009: one session at a time
      return;
    }
    void open(host);
  }

  async function open(host: Host, confirmed = false) {
    const res = resolution(host);
    if (res?.error) return fail(new CallFailed(res.error));
    if (!confirmed && !(await confirmProd(host))) return;
    for (const o of openings.values()) o.current = false;
    for (const d of dialogs) if (d.kind === "prompt" && !openings.get(d.ask.openRef)?.current) void d.done({ cancel: true });
    const ref = `o${++refs}`;
    openings.set(ref, { host, notice: "", current: true });
    tab = { host, state: "connecting" };
    const t = tab; // the $state proxy: compared below to see whether another connect replaced it
    term.reset();
    status = { text: `Connecting to ${host.path}…`, error: false };
    const size = term.size();
    const call = bridge.call("session.open", [SessionOpenRequestSchema, {
      hostRef: host.id, pty: true, size,
      interactive: true, openRef: ref,
    }], SessionOpenResponseSchema);
    opening = call.catch(() => {});
    try {
      const { sessionId } = await call;
      if (tab !== t) return void close(sessionId);
      tab.id = sessionId;
      tab.state = "open";
      // Hidden before the first connect, or resized while connecting (resizes wait for the session): send the size now.
      const now = term.size();
      if (now.cols !== size.cols || now.rows !== size.rows) resize(now.cols, now.rows);
      status = { text: `Connected to ${host.path}`, error: false };
      term.focus();
    } catch (e) {
      if (tab !== t) return;
      dropPrompts();
      end(e instanceof CallFailed ? summary(e.error) : String(e), false); // a dialog below shows the full text
      if (e instanceof CallFailed && dialogErrors.has(e.error.code)) {
        const q: Ask = { kind: "error", path: host.path, error: e.error, done: (retry) => (hide(q), retry && void open(host)) };
        show(q);
      }
    } finally {
      openings.delete(ref);
    }
  }

  function close(id: string) {
    return bridge.call("session.close", [SessionCloseRequestSchema, { sessionId: id }], SessionCloseResponseSchema).catch(fail);
  }

  async function replace(ok: boolean) {
    const host = replacing!;
    replacing = undefined;
    if (!ok || !(await confirmProd(host))) return void sidebar.focus();
    if (tab?.id && tab.state === "open") await close(tab.id);
    void open(host, true);
  }

  /** The tab ends with text, shown in its banner and the status line alike. */
  function end(text: string, ok: boolean) {
    tab!.state = "ended";
    tab!.ended = sentence(text);
    tab!.ok = ok;
    status = { text: tab!.ended, error: !ok };
    queueMicrotask(() => reconnectBtn?.focus());
  }

  function ended(c: SessionClosed) {
    switch (c.reason) {
      case CloseReason.EXITED:
        return end(`Session exited with code ${c.exitCode}`, c.exitCode === 0);
      case CloseReason.SIGNALED:
        return end(`Session killed by signal ${c.signal}`, false);
      case CloseReason.CONNECTION_LOST:
        return end(`Session connection lost${c.error ? ": " + c.error.message : ""}`, false);
      case CloseReason.FAILED:
        return end(`Session could not start${c.error ? ": " + c.error.message : ""}`, false);
      default:
        return end("Session closed", true);
    }
  }

  function send(f: () => Promise<unknown>) {
    sent = sent.then(f).catch(fail);
  }
  function input(data: Uint8Array) {
    const id = tab?.state === "open" ? tab.id : undefined;
    if (id) send(() => bridge.call("session.input", [SessionInputRequestSchema, { sessionId: id, data }], SessionInputResponseSchema));
  }
  function resize(cols: number, rows: number) {
    const id = tab?.state === "open" ? tab.id : undefined;
    if (id) send(() => bridge.call("session.resize", [SessionResizeRequestSchema, { sessionId: id, size: { cols, rows } }], SessionResizeResponseSchema));
  }

  /** The app's own keys: F6 switches pane, the close-tab key ends the session. */
  function shortcut(e: KeyboardEvent): boolean {
    return e.key === "F6" || (e.key.toLowerCase() === "w" && (mac ? e.metaKey : e.ctrlKey && e.shiftKey));
  }

  function key(e: KeyboardEvent) {
    if (dialogs.length) return; // the dialog takes the keys
    if (help) {
      if (e.key === "Escape" || e.key === "?") help = false;
      e.preventDefault();
    } else if (replacing && e.key === "Escape") {
      void replace(false);
    } else if (e.key === "?" && (e.target as Element | null)?.closest?.("[role=tree]")) {
      e.preventDefault();
      help = true;
    } else if (shortcut(e)) {
      e.preventDefault();
      if (e.key === "F6") {
        if ((e.target as Element | null)?.closest?.("nav")) term.focus();
        else sidebar.focus();
      } else if (tab?.id && tab.state === "open") {
        void close(tab.id);
      }
    }
  }

  $effect(() => {
    cancelBtn?.focus(); // the replace question starts on Cancel, like every question
  });

  onMount(() => {
    void load();
    sidebar.focus();
    return bridge.onEvent(async (ev) => {
      const e = ev.event;
      if (e.case === "sessionData" || e.case === "sessionClosed") {
        if (e.value.sessionId !== tab?.id) await opening; // it may come before session.open returns
        if (e.value.sessionId !== tab?.id) return;
        if (e.case === "sessionData") await term.write(e.value.data);
        else {
          dropPrompts();
          ended(e.value);
        }
      } else if (e.case === "notice") {
        const o = openings.get(e.value.openRef);
        if (!o?.current) return; // a replaced open's server: never shown
        o.notice = e.value.message;
        status = { text: e.value.message, error: false };
      } else if (e.case === "promptAsk") {
        // Not held for `opening`: session.open waits for this answer.
        const ask = e.value;
        const o = openings.get(ask.openRef);
        // A replaced open's question is refused unseen: its answer would go to a server the user left.
        if (!o?.current) return void bridge.respond(ask.promptId, { cancel: true }).catch(() => {}); // gone already: nothing to refuse
        const q: Ask = {
          kind: "prompt", path: o.host.path, ask, notice: ask.kind === PromptKind.KEYBOARD_INTERACTIVE ? o.notice : undefined,
          done: (a) => (hide(q), bridge.respond(ask.promptId, a).catch(fail)),
        };
        show(q);
      }
    });
  });
</script>

<svelte:window onkeydown={key} />

<div class="window" inert={dialogs.length > 0}>
  <Sidebar bind:this={sidebar} {catalog} onconnect={connect} />
  <main>
    {#if tab}
      <header class="tab {env}" aria-label="Session">
        <span class="label">{tab.host.path}</span>
        <EnvBadge env={resolution(tab.host)?.config?.env} />
        <span class="state">{tab.state === "connecting" ? "connecting…" : tab.state === "ended" ? "ended" : ""}</span>
      </header>
    {/if}
    {#if replacing && tab}
      <div class="bar" role="alertdialog" aria-label="Close the open session?">
        <span>Close <b>{tab.host.path}</b> and connect to <b>{replacing.path}</b>?</span>
        <button bind:this={cancelBtn} onclick={() => replace(false)}>Cancel</button>
        <button onclick={() => replace(true)}>Close and connect</button>
      </div>
    {/if}
    {#if tab?.state === "ended"}
      <div class="bar" class:ok={tab.ok} role="status">
        <span>{tab.ended}</span>
        <button bind:this={reconnectBtn} onclick={() => tab && connect(tab.host)}>Reconnect</button>
      </div>
    {/if}
    {#if loadError && !tab}
      <div class="load-error" role="alert">
        <p><b>TAZsh cannot read its hosts.</b></p>
        <p class="mono">{loadError}</p>
        <button onclick={load}>Try again</button>
      </div>
    {:else if !tab}
      <p class="hint">Pick a host and press Enter to connect.</p>
    {/if}
    <div class="terminal" class:hidden={!tab}>
      <Terminal bind:this={term} oninput={input} onresize={resize} {shortcut} />
    </div>
  </main>
  <footer>
    <span class:error={status.error} role="status">{status.text}</span>
    <span class="keys">{catalog?.catalog?.hosts.length ?? 0} hosts · F6 switch pane · ? keys</span>
  </footer>
</div>

{#if dialogs[0]}
  {#key dialogs[0]}
    <Dialog q={dialogs[0]} />
  {/key}
{/if}

{#if help}
  <div class="help" role="dialog" aria-modal="true" aria-label="Keyboard">
    <dl>
      <dt>↑ ↓ ← →</dt><dd>move, open and close groups</dd>
      <dt>type</dt><dd>search hosts</dd>
      <dt>Enter</dt><dd>connect</dd>
      <dt>Esc</dt><dd>clear the search, cancel a question</dd>
      <dt>F6</dt><dd>switch between hosts and terminal</dd>
      <dt>{closeKey}</dt><dd>close the session</dd>
      <dt>?</dt><dd>this list (from the hosts)</dd>
    </dl>
  </div>
{/if}

<style>
  .window {
    display: grid;
    grid-template-columns: 270px 1fr;
    grid-template-rows: 1fr auto;
    height: 100vh;
  }
  main {
    display: flex;
    flex-direction: column;
    min-width: 0;
    min-height: 0;
  }
  .tab {
    display: flex;
    align-items: center;
    gap: 8px;
    align-self: flex-start;
    padding: 6px 14px;
    border-bottom: 2px solid var(--border);
    border-top: 3px solid transparent;
  }
  .tab.prod {
    border-top-color: var(--prod);
    border-bottom-color: var(--prod);
  }
  .tab.staging {
    border-bottom-color: var(--staging);
  }
  .tab.dev {
    border-bottom-color: var(--dev);
  }
  .state {
    color: var(--muted);
    font-size: 12px;
  }
  .bar {
    display: flex;
    align-items: center;
    gap: 10px;
    padding: 8px 14px;
    background: var(--panel);
    border-bottom: 1px solid var(--border);
    color: var(--error);
  }
  .bar.ok {
    color: var(--success);
  }
  .bar span {
    flex: 1;
  }
  .bar[role="alertdialog"] {
    color: var(--fg);
  }
  button {
    font: inherit;
    color: var(--fg);
    background: var(--bg);
    border: 1px solid var(--border);
    border-radius: 4px;
    padding: 3px 10px;
  }
  button:focus {
    outline: 1px solid var(--accent);
    border-color: var(--accent);
  }
  .hint {
    margin: auto;
    color: var(--muted);
  }
  .load-error {
    margin: auto;
    max-width: 60ch;
    padding: 0 16px;
  }
  .load-error .mono {
    font-family: var(--mono);
    color: var(--error);
    overflow-wrap: anywhere;
  }
  .terminal {
    display: flex;
    flex: 1;
    min-height: 0;
  }
  .hidden {
    display: none;
  }
  footer {
    grid-column: 1 / -1;
    display: flex;
    justify-content: space-between;
    gap: 16px;
    padding: 3px 12px;
    font-size: 12px;
    border-top: 1px solid var(--border);
    background: var(--panel);
  }
  .error {
    color: var(--error);
  }
  .keys {
    color: var(--muted);
    white-space: nowrap;
  }
  .help {
    position: fixed;
    inset: 0;
    display: grid;
    place-items: center;
    background: rgb(0 0 0 / 0.5);
  }
  dl {
    display: grid;
    grid-template-columns: auto auto;
    gap: 6px 18px;
    padding: 18px 22px;
    background: var(--panel);
    border: 1px solid var(--accent);
    border-radius: 6px;
  }
  dt {
    font-family: var(--mono);
    color: var(--accent);
  }
  dd {
    margin: 0;
  }
</style>
