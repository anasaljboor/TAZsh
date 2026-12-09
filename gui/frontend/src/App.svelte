<script lang="ts">
  // The window (specs 008 and 009 Part 1): sidebar, the fixed Hosts tab and a tab per session, status line,
  // and dialogs one at a time. Tabs and panes are layout.ts's; this wires them to the bridge and terminals.
  import { flushSync, onMount, tick } from "svelte";
  import { SvelteMap, SvelteSet } from "svelte/reactivity";
  import { CallFailed, type Bridge } from "./bridge";
  import Dialog, { dialogErrors, summary, type Ask } from "./Dialog.svelte";
  import EnvBadge from "./EnvBadge.svelte";
  import { envName } from "./catalog";
  import { command } from "./keys";
  import { empty, find, label, live, MAX_SESSIONS, panes, reduce, type Action, type Pane } from "./layout";
  import {
    Env, GetCatalogRequestSchema, GetCatalogResponseSchema, ResolveHostRequestSchema, ResolveHostResponseSchema,
    type GetCatalogResponse, type Host,
  } from "./gen/tazsh/v1/catalog_pb";
  import {
    CloseReason, SessionCloseRequestSchema, SessionCloseResponseSchema, SessionInputRequestSchema,
    SessionInputResponseSchema, SessionOpenRequestSchema, SessionOpenResponseSchema, SessionResizeRequestSchema,
    PromptKind, SessionResizeResponseSchema, type SessionClosed,
  } from "./gen/tazsh/v1/session_pb";
  import Sidebar from "./Sidebar.svelte";
  import Terminal from "./Terminal.svelte";

  let { bridge }: { bridge: Bridge } = $props();

  type Note = { text: string; error: boolean };

  let catalog = $state<GetCatalogResponse>();
  let layout = $state.raw(empty);
  const dispatch = (a: Action) => (layout = reduce(layout, a));
  const terms: Record<string, Terminal> = {}; // by pane id
  const notes = new SvelteMap<string, Note>(); // each pane's status line
  let note = $state<Note>(); // the window's own, shown until a pane says something or another tab is shown
  let help = $state(false);
  let dialogs = $state.raw<Ask[]>([]); // the first is shown; the rest wait their turn
  // The opens whose session.open has not returned, by the open_ref each sent: their questions and notices come
  // before the session id does (audit run-5). An open is current until its pane is closed or reconnected; a
  // stale one's questions are refused unseen, and its session closed once session.open returns.
  type Opening = { pane: string; host: Host; notice: string; current: boolean }; // notice: shown above its keyboard-interactive questions
  const openings = new SvelteMap<string, Opening>();
  const inflight = new SvelteSet<Promise<unknown>>(); // their session.open calls, settled
  let refs = 0;
  let sidebar: Sidebar;
  let sent: Promise<unknown> = Promise.resolve(); // input and resizes go one at a time, in order

  const mac = navigator.userAgent.includes("Mac");
  const keys = mac
    ? { new: "⌘T", close: "⌘W", cycle: "⌘⇧] ⌘⇧[", tab: "⌘1…⌘9", move: "⌘⇧← ⌘⇧→", hosts: "⌘0" }
    : { new: "Ctrl+Shift+T", close: "Ctrl+Shift+W", cycle: "Ctrl+Tab Ctrl+Shift+Tab", tab: "Alt+1…Alt+9", move: "Ctrl+Shift+PageUp/PageDown", hosts: "Alt+0" };
  const shortcut = (e: KeyboardEvent) => command(e, mac) !== undefined;

  const activeTab = $derived(layout.tabs.find((t) => t.id === layout.active));
  const focused = $derived(activeTab && find(layout, activeTab.focus)?.pane);
  const status = $derived(note ?? (focused && notes.get(focused.id)) ?? { text: "", error: false });
  const waiting = $derived(new Set(dialogs.map((d) => d.pane))); // panes with a question shown or in line

  const hostOf = (id: string) => catalog?.catalog?.hosts.find((h) => h.id === id);
  const resolution = (id: string) => catalog?.resolutions.find((r) => r.hostId === id);
  const envOf = (id: string) => resolution(id)?.config?.env;
  const name = (p: Pane) => label(p, hostOf(p.hostId)?.name ?? p.hostId);
  const pathOf = (p: Pane) => hostOf(p.hostId)?.path ?? p.hostId;
  const tabName = (pane: string) => {
    const at = find(layout, pane);
    return at && name(at.pane);
  };

  /** text as a sentence: a period unless it has one. */
  const sentence = (text: string) => (text.endsWith(".") ? text : text + ".");
  /** A pane's status, or the window's own when pane is not given. */
  function say(text: string, error: boolean, pane?: string) {
    if (!pane) return void (note = { text, error });
    notes.set(pane, { text, error });
    if (pane === focused?.id) note = undefined;
  }
  function fail(e: unknown) {
    say(e instanceof CallFailed ? e.error.message : String(e), true);
  }
  const full = (path: string) =>
    say(`${MAX_SESSIONS} sessions are open, the most one window can have. Close one to connect ${path}.`, true);

  let loadError = $state<string>(); // why the catalog cannot be read (its database or folder): shown in the window
  async function load() {
    try {
      catalog = await bridge.call("catalog.get", [GetCatalogRequestSchema, {}], GetCatalogResponseSchema);
      loadError = undefined;
    } catch (e) {
      loadError = e instanceof CallFailed ? e.error.message : String(e);
    }
  }

  /** Shows a tab (null: Hosts) and focuses its pane, or the sidebar. */
  function activate(tab: string | null) {
    dispatch({ type: "activate", tab });
    note = undefined;
    void tick().then(focusActive);
  }
  function focusActive() {
    if (focused) terms[focused.id]?.focus();
    else sidebar.focus();
  }

  let back: HTMLElement | null = null; // focus before the first dialog: inert would drop it
  function setDialogs(list: Ask[]) {
    if (!dialogs.length && list.length) back = document.activeElement as HTMLElement | null;
    const first = list[0];
    if (first && first !== dialogs[0] && first.pane) bringForward(first.pane);
    const restore = dialogs.length > 0 && !list.length ? back : null;
    dialogs = list;
    if (restore) void tick().then(() => restore.focus()); // once the window is no longer inert
  }
  /** A question about a pane: its tab is shown and the pane focused first, so the terminal behind the dialog is the one asking. */
  function bringForward(pane: string) {
    const at = find(layout, pane);
    if (!at) return;
    if (layout.active !== at.tab.id) {
      dispatch({ type: "activate", tab: at.tab.id });
      note = undefined;
      flushSync(); // shown before it is focused
    }
    terms[pane]?.focus();
    back = document.activeElement as HTMLElement | null;
  }
  const show = (q: Ask) => setDialogs([...dialogs, q]);
  const hide = (q: Ask) => setDialogs(dialogs.filter((d) => d !== q));
  /** Drops a pane's questions once its session ended: their answers can no longer be used. */
  const dropPrompts = (pane: string) => setDialogs(dialogs.filter((d) => !(d.kind === "prompt" && d.pane === pane)));
  /** The pane's opens are stale from now on: their questions are refused, unseen if still in line. */
  function forget(pane: string) {
    for (const o of openings.values()) if (o.pane === pane) o.current = false;
    for (const d of dialogs) if (d.kind === "prompt" && d.pane === pane) void d.done({ cancel: true });
  }

  /** Asks "Connect to PROD?" when the host resolves to prod now; false: do not connect. */
  async function confirmProd(host: Host, pane?: string): Promise<boolean> {
    let cfg;
    try {
      cfg = (await bridge.call("host.resolve", [ResolveHostRequestSchema, { hostRef: host.id }], ResolveHostResponseSchema)).config;
    } catch (e) {
      fail(e);
      return false;
    }
    if (cfg?.env !== Env.PROD) return true;
    const ok = await new Promise<boolean>((done) => {
      const q: Ask = {
        kind: "prod", path: host.path, pane, tab: pane && tabName(pane), route: cfg.jumpChain.map((j) => j.path),
        done: (ok) => (hide(q), done(ok)),
      };
      show(q);
    });
    if (!ok) say(`Not connected to ${host.path}`, false, pane);
    return ok;
  }

  /** Opens host in a new tab (sidebar Enter or double-click). */
  async function connect(host: Host) {
    const res = resolution(host.id);
    if (res?.error) return fail(new CallFailed(res.error));
    if (live(layout) >= MAX_SESSIONS) return full(host.path);
    if (!(await confirmProd(host))) return;
    const before = layout;
    dispatch({ type: "open", hostId: host.id });
    if (layout === before) return full(host.path); // filled up while "Connect to PROD?" was asked
    note = undefined;
    void start(activeTab!.focus, host);
  }

  async function reconnect(p: Pane) {
    const host = hostOf(p.hostId);
    if (!host) return;
    if (live(layout) >= MAX_SESSIONS) return full(host.path);
    if (await confirmProd(host, p.id)) void start(p.id, host);
  }

  async function start(pane: string, host: Host) {
    forget(pane);
    const ref = `o${++refs}`;
    const o: Opening = { pane, host, notice: "", current: true };
    openings.set(ref, o);
    dispatch({ type: "set", pane, to: { state: "connecting", sessionId: undefined, ended: undefined, ok: undefined } });
    await tick(); // a new pane's terminal mounts first
    const term = terms[pane];
    if (!o.current || !term) return void openings.delete(ref); // closed meanwhile
    term.reset();
    say(`Connecting to ${host.path}…`, false, pane);
    const size = term.size();
    const call = bridge.call("session.open", [SessionOpenRequestSchema, {
      hostRef: host.id, pty: true, size,
      interactive: true, openRef: ref,
    }], SessionOpenResponseSchema);
    const settled = call.catch(() => {});
    inflight.add(settled);
    try {
      const { sessionId } = await call;
      if (!o.current) return void close(sessionId);
      dispatch({ type: "set", pane, to: { state: "open", sessionId } });
      // Hidden before the first connect, or resized while connecting (resizes wait for the session): send the size now.
      const now = term.size();
      if (now.cols !== size.cols || now.rows !== size.rows) resize(pane, now.cols, now.rows);
      say(`Connected to ${host.path}`, false, pane);
      if (pane === focused?.id && !dialogs.length) term.focus();
    } catch (e) {
      if (!o.current) return;
      dropPrompts(pane);
      end(pane, e instanceof CallFailed ? summary(e.error) : String(e), false); // a dialog below shows the full text
      if (e instanceof CallFailed && dialogErrors.has(e.error.code)) {
        const q: Ask = {
          kind: "error", path: host.path, pane, tab: tabName(pane), error: e.error,
          done: (retry) => (hide(q), retry && find(layout, pane) && void start(pane, host)),
        };
        show(q);
      }
    } finally {
      openings.delete(ref);
      inflight.delete(settled);
    }
  }

  function close(id: string) {
    return bridge.call("session.close", [SessionCloseRequestSchema, { sessionId: id }], SessionCloseResponseSchema).catch(fail);
  }

  /** Closes a pane, and its tab with its last pane: its questions are refused and its session closed (decision 4: no question). */
  function closePane(pane: string) {
    const at = find(layout, pane);
    if (!at) return;
    forget(pane);
    if (at.pane.sessionId && at.pane.state === "open") void close(at.pane.sessionId);
    dispatch({ type: "close", pane });
    notes.delete(pane);
    note = undefined;
    void tick().then(focusActive);
  }

  /** The pane ends with text, shown in its banner and the status line alike. */
  function end(pane: string, text: string, ok: boolean) {
    const ended = sentence(text);
    dispatch({ type: "set", pane, to: { state: "ended", ended, ok } });
    say(ended, !ok, pane);
    if (pane === focused?.id && !dialogs.length) void tick().then(() => document.getElementById(`reconnect-${pane}`)?.focus());
  }

  function ended(pane: string, c: SessionClosed) {
    switch (c.reason) {
      case CloseReason.EXITED:
        return end(pane, `Session exited with code ${c.exitCode}`, c.exitCode === 0);
      case CloseReason.SIGNALED:
        return end(pane, `Session killed by signal ${c.signal}`, false);
      case CloseReason.CONNECTION_LOST:
        return end(pane, `Session connection lost${c.error ? ": " + c.error.message : ""}`, false);
      case CloseReason.FAILED:
        return end(pane, `Session could not start${c.error ? ": " + c.error.message : ""}`, false);
      default:
        return end(pane, "Session closed", true);
    }
  }

  /** The open session of a pane, if it has one. */
  function sessionOf(pane: string) {
    const p = find(layout, pane)?.pane;
    return p?.state === "open" ? p.sessionId : undefined;
  }
  const paneOf = (sessionId: string) => layout.tabs.flatMap((t) => panes(t.root)).find((p) => p.sessionId === sessionId)?.id;

  function send(f: () => Promise<unknown>) {
    sent = sent.then(f).catch(fail);
  }
  function input(pane: string, data: Uint8Array) {
    const id = sessionOf(pane);
    if (id) send(() => bridge.call("session.input", [SessionInputRequestSchema, { sessionId: id, data }], SessionInputResponseSchema));
  }
  function resize(pane: string, cols: number, rows: number) {
    const id = sessionOf(pane);
    if (id) send(() => bridge.call("session.resize", [SessionResizeRequestSchema, { sessionId: id, size: { cols, rows } }], SessionResizeResponseSchema));
  }

  /** Reorders a tab by dragging it (pointer events: the 008 drop guards stay as they are). */
  function drag(e: PointerEvent, tab: string) {
    if (e.button !== 0) return;
    const el = e.currentTarget as HTMLElement;
    el.setPointerCapture(e.pointerId);
    const move = (m: PointerEvent) => {
      const others = [...el.parentElement!.parentElement!.querySelectorAll<HTMLElement>("[data-tab]")].filter((x) => x.dataset.tab !== tab);
      const to = others.filter((x) => x.getBoundingClientRect().left + x.offsetWidth / 2 < m.clientX).length;
      if (layout.tabs.findIndex((t) => t.id === tab) !== to) dispatch({ type: "move", tab, to });
    };
    el.addEventListener("pointermove", move);
    el.addEventListener("lostpointercapture", () => el.removeEventListener("pointermove", move), { once: true });
  }

  function key(e: KeyboardEvent) {
    if (dialogs.length) return; // the dialog takes the keys
    if (help) {
      if (e.key === "Escape" || e.key === "?") help = false;
      return e.preventDefault();
    }
    if (e.key === "?" && (e.target as Element | null)?.closest?.("[role=tree]")) {
      e.preventDefault();
      help = true;
      return;
    }
    const c = command(e, mac);
    if (c === undefined) return;
    e.preventDefault();
    const at = activeTab ? layout.tabs.indexOf(activeTab) : -1;
    if (c === "pane") {
      if ((e.target as Element | null)?.closest?.("nav") && focused) terms[focused.id]?.focus();
      else sidebar.focus();
    } else if (c === "new") sidebar.find();
    else if (c === "close") {
      if (focused) closePane(focused.id);
    }
    else if (c === "next" || c === "prev") activate(reduce(layout, { type: "cycle", by: c === "next" ? 1 : -1 }).active);
    else if (c === "left" || c === "right") {
      if (activeTab) dispatch({ type: "move", tab: activeTab.id, to: at + (c === "left" ? -1 : 1) });
    }
    else if (c === 0 || layout.tabs[c - 1]) activate(c === 0 ? null : layout.tabs[c - 1].id);
  }

  onMount(() => {
    void load();
    sidebar.focus();
    return bridge.onEvent(async (ev) => {
      const e = ev.event;
      if (e.case === "sessionData" || e.case === "sessionClosed") {
        let pane = paneOf(e.value.sessionId);
        // It may come before its session.open returns: wait for the opens in flight, one at a time.
        while (!pane && inflight.size) {
          await Promise.race(inflight);
          pane = paneOf(e.value.sessionId);
        }
        if (!pane) return;
        if (e.case === "sessionData") await terms[pane]?.write(e.value.data);
        else {
          dropPrompts(pane);
          ended(pane, e.value);
        }
      } else if (e.case === "notice") {
        const o = openings.get(e.value.openRef);
        if (!o?.current) return; // a stale open's server: never shown
        o.notice = e.value.message;
        say(e.value.message, false, o.pane);
      } else if (e.case === "promptAsk") {
        // Not held for the opens in flight: session.open waits for this answer.
        const ask = e.value;
        const o = openings.get(ask.openRef);
        // A stale open's question is refused unseen: its answer would go to a server the user left.
        if (!o?.current) return void bridge.respond(ask.promptId, { cancel: true }).catch(() => {}); // gone already: nothing to refuse
        const q: Ask = {
          kind: "prompt", path: o.host.path, pane: o.pane, tab: tabName(o.pane), ask,
          notice: ask.kind === PromptKind.KEYBOARD_INTERACTIVE ? o.notice : undefined,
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
    <div class="tabs" role="tablist" aria-label="Tabs">
      <div class="tab">
        <button role="tab" aria-selected={layout.active === null} onclick={() => activate(null)}>Hosts</button>
      </div>
      {#each layout.tabs as t (t.id)}
        {@const p = find(layout, t.focus)!.pane}
        {@const env = envOf(p.hostId)}
        <div class="tab {envName(env)}" data-tab={t.id} title={pathOf(p)}>
          <button role="tab" aria-selected={t.id === layout.active} onclick={() => activate(t.id)} onpointerdown={(e) => drag(e, t.id)}>
            <span class="label">{name(p)}</span>
            <EnvBadge {env} />
            {#if p.state !== "open"}<span class="state">{p.state === "connecting" ? "connecting…" : "ended"}</span>{/if}
            {#if panes(t.root).some((x) => waiting.has(x.id))}<span class="asks" title="A question is waiting">?</span>{/if}
          </button>
          <button class="x" tabindex="-1" aria-label="Close {name(p)}" onclick={() => closePane(p.id)}>×</button>
        </div>
      {/each}
    </div>
    {#if layout.active === null}
      {#if loadError}
        <div class="load-error" role="alert">
          <p><b>TAZsh cannot read its hosts.</b></p>
          <p class="mono">{loadError}</p>
          <button onclick={load}>Try again</button>
        </div>
      {:else}
        <p class="hint">Pick a host and press Enter to connect.</p>
      {/if}
    {/if}
    {#each layout.tabs as t (t.id)}
      {#each panes(t.root) as p (p.id)}
        <section class="pane" class:hidden={t.id !== layout.active} aria-label="{pathOf(p)} session">
          {#if p.state === "ended"}
            <div class="bar" class:ok={p.ok} role="status">
              <span>{p.ended}</span>
              <button id="reconnect-{p.id}" onclick={() => reconnect(p)}>Reconnect</button>
            </div>
          {/if}
          <div class="terminal">
            <Terminal bind:this={terms[p.id]} oninput={(d) => input(p.id, d)} onresize={(c, r) => resize(p.id, c, r)} {shortcut} />
          </div>
        </section>
      {/each}
    {/each}
  </main>
  <footer>
    <span class:error={status.error} role="status">{status.text}</span>
    <span class="keys">{catalog?.catalog?.hosts.length ?? 0} hosts · {live(layout)} {live(layout) === 1 ? "session" : "sessions"} · F6 switch pane · ? keys</span>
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
      <dt>Enter</dt><dd>connect, in a new tab</dd>
      <dt>Esc</dt><dd>clear the search, cancel a question</dd>
      <dt>F6</dt><dd>switch between hosts and terminal</dd>
      <dt>{keys.new}</dt><dd>new tab: search hosts</dd>
      <dt>{keys.close}</dt><dd>close the tab and its session</dd>
      <dt>{keys.cycle}</dt><dd>next, previous tab</dd>
      <dt>{keys.tab}</dt><dd>tab 1 to 9</dd>
      <dt>{keys.hosts}</dt><dd>Hosts tab</dd>
      <dt>{keys.move}</dt><dd>move the tab left, right</dd>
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
  .tabs {
    display: flex;
    flex: none;
    gap: 2px;
    padding: 0 6px;
    overflow-x: auto;
    background: var(--panel);
    border-bottom: 1px solid var(--border);
  }
  .tab {
    display: flex;
    align-items: center;
    border-top: 3px solid transparent;
    border-bottom: 2px solid transparent;
  }
  .tab button {
    display: flex;
    align-items: center;
    gap: 6px;
    padding: 5px 10px;
    color: var(--muted);
    background: none;
    border: none;
    border-radius: 0;
    white-space: nowrap;
    touch-action: none; /* dragging reorders */
  }
  .tab:has([aria-selected="true"]) {
    background: var(--bg);
  }
  .tab button[aria-selected="true"] {
    color: var(--fg);
  }
  .tab button.x {
    padding: 5px 6px 5px 0;
  }
  .tab button.x:hover {
    color: var(--fg);
  }
  .asks {
    color: var(--accent);
    font-weight: 700;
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
  .pane {
    display: flex;
    flex-direction: column;
    flex: 1;
    min-height: 0;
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
