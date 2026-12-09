<script lang="ts" module>
  import type { MessageInitShape } from "@bufbuild/protobuf";
  import { ErrorCode, type Error as AppError } from "./gen/tazsh/v1/error_pb";
  import type { PromptAnswerSchema, PromptAsk } from "./gen/tazsh/v1/session_pb";

  /**
   * One question for the user; the App shows them one at a time, in order. path: the host's; pane and tab:
   * the pane it is about and its tab's label, when it has one (spec 009: its tab is brought forward first).
   */
  export type Ask = { path: string; pane?: string; tab?: string } & (
    | { kind: "prod"; route: string[]; done: (ok: boolean) => void }
    | { kind: "prompt"; ask: PromptAsk; notice?: string; done: (a: MessageInitShape<typeof PromptAnswerSchema>) => Promise<void> }
    | { kind: "error"; error: AppError; done: (retry: boolean) => void }
  );

  /**
   * The connect errors that get their own dialog, which shows the full text; the tab and status line show
   * this summary. Other errors show their full message there.
   */
  const summaries: Record<number, string> = {
    [ErrorCode.HOST_KEY_MISMATCH]: "Host key mismatch — connection refused",
    [ErrorCode.KEY_FILE_UNREADABLE]: "Key file cannot be used — not connected",
    [ErrorCode.KEY_PASSPHRASE_WRONG]: "Wrong passphrase — not connected",
    [ErrorCode.AUTH_FAILED]: "Authentication failed — not connected",
  };
  export const dialogErrors = new Set(Object.keys(summaries).map(Number));
  export const summary = (e: AppError) => summaries[e.code] ?? e.message;
</script>

<script lang="ts">
  import EnvBadge from "./EnvBadge.svelte";
  import { Env } from "./gen/tazsh/v1/catalog_pb";
  import { PromptKind } from "./gen/tazsh/v1/session_pb";
  import Modal from "./Modal.svelte";

  let { q }: { q: Ask } = $props();
  const where = $derived(q.tab ? `${q.path} (tab ${q.tab})` : q.path);

  let secret = $state("");
  let field = $state<HTMLInputElement>();

  // The field is emptied however the dialog closes.
  $effect(() => () => {
    secret = "";
    if (field) field.value = "";
  });

  async function submit(e: SubmitEvent) {
    e.preventDefault();
    if (q.kind !== "prompt") return;
    const answer = new TextEncoder().encode(secret);
    secret = "";
    field!.value = "";
    await q.done({ answer });
    answer.fill(0); // the bridge zeroes its own copy (gui/bind); the JS string cannot be wiped
  }

  const titles: Record<number, string> = {
    [PromptKind.HOST_KEY]: "Trust this host key?",
    [PromptKind.PASSPHRASE]: "Key passphrase",
    [PromptKind.PASSWORD]: "Password",
    [PromptKind.KEYBOARD_INTERACTIVE]: "The server asks",
  };
  const errorTitles: Record<number, string> = {
    [ErrorCode.HOST_KEY_MISMATCH]: "Host key mismatch",
    [ErrorCode.KEY_FILE_UNREADABLE]: "Key file cannot be used",
    [ErrorCode.KEY_PASSPHRASE_WRONG]: "Wrong passphrase",
    [ErrorCode.AUTH_FAILED]: "Authentication failed",
  };
  const noCopy = (e: ClipboardEvent) => e.preventDefault();
  // An Enter held from the terminal when the question appears repeats: it must not send an empty answer.
  const heldEnter = (e: KeyboardEvent) => e.key === "Enter" && e.repeat && e.preventDefault();
</script>

{#if q.kind === "prod"}
  {@const done = q.done}
  <Modal title="Connect to PROD?" alert oncancel={() => done(false)}>
    <p class="host">{q.path} <EnvBadge env={Env.PROD} /></p>
    {#if q.route.length}<p class="muted">via {q.route.join(" → ")}</p>{/if}
    <div class="buttons">
      <button data-default onclick={() => done(false)}>Cancel</button>
      <button class="prod" onclick={() => done(true)}>Connect to PROD</button>
    </div>
  </Modal>
{:else if q.kind === "prompt" && q.ask.kind === PromptKind.HOST_KEY}
  {@const done = q.done}
  {@const hk = q.ask.hostKey}
  <Modal title={titles[PromptKind.HOST_KEY]} oncancel={() => done({ cancel: true })}>
    <p class="muted">{where}: the host is not known yet. Check the fingerprint with the server's owner before you trust it.</p>
    <dl>
      <dt>Host</dt><dd>{hk?.host}</dd>
      <dt>Key type</dt><dd>{hk?.type}</dd>
      <dt>Fingerprint</dt><dd class="mono">{hk?.fingerprint}</dd>
    </dl>
    <div class="buttons">
      <button data-default onclick={() => done({ cancel: true })}>Cancel</button>
      <button onclick={() => done({ confirmFingerprint: hk?.fingerprint ?? "" })}>Trust this key</button>
    </div>
  </Modal>
{:else if q.kind === "prompt"}
  {@const done = q.done}
  <Modal title={titles[q.ask.kind] ?? "The server asks"} oncancel={() => done({ cancel: true })}>
    <p class="muted">{where}</p>
    {#if q.notice}<pre class="notice">{q.notice}</pre>{/if}
    <form onsubmit={submit}>
      <label>
        <span>{q.ask.message.replace(/:\s*$/, "")}</span>
        <input
          bind:this={field}
          bind:value={secret}
          data-default
          type={q.ask.secret || q.ask.kind !== PromptKind.KEYBOARD_INTERACTIVE ? "password" : "text"}
          autocomplete="off"
          spellcheck="false"
          oncopy={noCopy}
          oncut={noCopy}
          onkeydown={heldEnter}
        />
      </label>
      <div class="buttons">
        <button type="button" onclick={() => done({ cancel: true })}>Cancel</button>
        <button type="submit">Continue</button>
      </div>
    </form>
  </Modal>
{:else}
  {@const done = q.done}
  {@const e = q.error}
  <Modal title={errorTitles[e.code] ?? "Cannot connect"} alert oncancel={() => done(false)}>
    <p class="muted">{where}</p>
    {#if e.code === ErrorCode.HOST_KEY_MISMATCH && e.hostKeyMismatch}
      {@const m = e.hostKeyMismatch}
      <p class="danger">The server {m.host} offered a key that is not the one on record. Someone may be intercepting the connection.</p>
      <dl>
        <dt>Offered</dt><dd class="mono">{m.type} {m.fingerprint}</dd>
        {#each m.known as k, i (i)}
          <dt>On record</dt><dd class="mono">{k.type} {k.fingerprint}<br />{k.file}:{k.line}</dd>
        {/each}
      </dl>
      <p>If the host key really changed, remove that line from the file and connect again.</p>
    {:else if e.keyFile && (e.code === ErrorCode.KEY_FILE_UNREADABLE || e.code === ErrorCode.KEY_PASSPHRASE_WRONG)}
      <dl>
        <dt>Identity</dt><dd>{e.keyFile.identity}</dd>
        <dt>Key file</dt><dd class="mono">{e.keyFile.path}</dd>
      </dl>
      <p>{e.message}</p>
    {:else}
      <p>{e.message}</p>
      {#if e.tried.length}
        <p class="muted">Tried:</p>
        <ul>{#each e.tried as t, i (i)}<li class="mono">{t}</li>{/each}</ul>
      {/if}
    {/if}
    <div class="buttons">
      {#if e.code === ErrorCode.KEY_PASSPHRASE_WRONG}
        <button onclick={() => done(false)}>Close</button>
        <button data-default onclick={() => done(true)}>Try again</button>
      {:else}
        <button data-default onclick={() => done(false)}>Close</button>
      {/if}
    </div>
  </Modal>
{/if}

<style>
  p {
    margin: 0 0 10px;
  }
  .host {
    display: flex;
    gap: 8px;
    align-items: center;
    font-weight: 600;
  }
  .muted {
    color: var(--muted);
  }
  .danger {
    color: var(--error);
  }
  dl {
    display: grid;
    grid-template-columns: auto 1fr;
    gap: 4px 14px;
    margin: 0 0 12px;
  }
  dt {
    color: var(--muted);
  }
  dd {
    margin: 0;
  }
  .mono {
    font-family: var(--mono);
    font-size: 12px;
    word-break: break-all; /* never truncated */
    user-select: text;
  }
  ul {
    margin: 0 0 12px;
    padding-left: 18px;
  }
  .notice {
    margin: 0 0 10px;
    padding: 8px;
    font-family: var(--mono);
    font-size: 12px;
    white-space: pre-wrap;
    background: var(--bg);
    border: 1px solid var(--border);
  }
  label {
    display: grid;
    gap: 4px;
    margin-bottom: 12px;
  }
  input {
    padding: 6px 8px;
    font: inherit;
    color: var(--fg);
    background: var(--bg);
    border: 1px solid var(--border);
    border-radius: 4px;
  }
  .buttons {
    display: flex;
    justify-content: flex-end;
    gap: 8px;
  }
  button {
    font: inherit;
    color: var(--fg);
    background: var(--bg);
    border: 1px solid var(--border);
    border-radius: 4px;
    padding: 4px 12px;
  }
  button:focus,
  input:focus {
    outline: 1px solid var(--accent);
    border-color: var(--accent);
  }
  button.prod {
    color: var(--prod-fg);
    background: var(--prod);
    border-color: var(--prod);
  }
</style>
