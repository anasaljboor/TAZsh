<script lang="ts">
  // Groups as a tree with host counts and env, hosts with their env badge; search filters the hosts.
  // Keyboard: arrows move, Right/Left open and close, Enter connects, typing searches (spec 008, Keyboard).
  import { envName, rows as buildRows, type Row } from "./catalog";
  import EnvBadge from "./EnvBadge.svelte";
  import type { GetCatalogResponse, Host } from "./gen/tazsh/v1/catalog_pb";
  import { SvelteSet } from "svelte/reactivity";

  let { catalog, onconnect }: { catalog: GetCatalogResponse | undefined; onconnect: (host: Host) => void } = $props();

  let query = $state("");
  const open = new SvelteSet<string>();
  let cursor = $state(0);
  let tree: HTMLElement;
  let search: HTMLInputElement;

  const rows = $derived(catalog ? buildRows(catalog, open, query) : []);
  const empty = $derived(!!catalog?.catalog && catalog.catalog.hosts.length + catalog.catalog.groups.length === 0);
  $effect(() => {
    if (cursor >= rows.length) cursor = Math.max(0, rows.length - 1);
  });

  export function focus() {
    tree?.focus();
  }
  /** Focuses the search, its text selected: the new-tab key (spec 009). */
  export function find() {
    search.focus();
    search.select();
  }

  const id = (r: Row) => (r.kind === "group" ? "g-" + r.group.id : "h-" + r.host.id);

  function toggle(groupId: string, to: boolean) {
    if (to) open.add(groupId);
    else open.delete(groupId);
  }

  function activate(r: Row | undefined) {
    if (r?.kind === "host") onconnect(r.host);
    else if (r) toggle(r.group.id, !r.open);
  }

  function move(key: string): boolean {
    const r = rows[cursor];
    switch (key) {
      case "ArrowDown":
        cursor = Math.min(cursor + 1, rows.length - 1);
        return true;
      case "ArrowUp":
        cursor = Math.max(cursor - 1, 0);
        return true;
      case "Home":
        cursor = 0;
        return true;
      case "End":
        cursor = rows.length - 1;
        return true;
      case "Enter":
        activate(r);
        return true;
    }
    return false;
  }

  function treeKey(e: KeyboardEvent) {
    const r = rows[cursor];
    if (move(e.key)) {
      e.preventDefault();
    } else if (e.key === "ArrowRight" && r?.kind === "group") {
      e.preventDefault();
      if (!r.open) toggle(r.group.id, true);
      else if (rows[cursor + 1]?.depth > r.depth) cursor++;
    } else if (e.key === "ArrowLeft" && r) {
      e.preventDefault();
      if (r.kind === "group" && r.open) toggle(r.group.id, false);
      else for (let i = cursor - 1; i >= 0; i--) if (rows[i].depth < r.depth) return void (cursor = i);
    } else if (e.key.length === 1 && e.key !== "?" && e.key !== " " && !e.ctrlKey && !e.metaKey && !e.altKey) {
      e.preventDefault(); // type-to-search: the key starts the query
      query += e.key;
      cursor = 0;
      search.focus();
    }
  }

  function searchKey(e: KeyboardEvent) {
    if (move(e.key)) {
      e.preventDefault();
    } else if (e.key === "Escape") {
      e.preventDefault();
      query = "";
      tree.focus();
    }
  }
</script>

<nav aria-label="Hosts">
  <input
    bind:this={search}
    bind:value={query}
    oninput={() => (cursor = 0)}
    onkeydown={searchKey}
    type="search"
    placeholder="Search hosts"
    aria-label="Search hosts"
    aria-controls="host-tree"
    spellcheck="false"
    autocomplete="off"
  />
  {#if empty}
    <div class="empty">
      <p>No hosts yet. Add or import them from a terminal:</p>
      <code>tazsh import ~/.ssh/config</code>
      <code>tazsh host add NAME --address ADDR</code>
    </div>
  {:else if query && rows.length === 0}
    <p class="empty">No host matches “{query}”.</p>
  {/if}
  <ul
    bind:this={tree}
    id="host-tree"
    role="tree"
    aria-label={query ? "Search results" : "Groups and hosts"}
    tabindex="0"
    aria-activedescendant={rows[cursor] ? id(rows[cursor]) : undefined}
    onkeydown={treeKey}
  >
    {#each rows as r, i (id(r))}
      <!-- svelte-ignore a11y_click_events_have_key_events (the tree takes the keys: aria-activedescendant) -->
      <li
        id={id(r)}
        role="treeitem"
        aria-level={r.depth + 1}
        aria-selected={i === cursor}
        aria-expanded={r.kind === "group" ? r.open : undefined}
        class:selected={i === cursor}
        style:padding-left="{8 + r.depth * 14}px"
        onclick={() => {
          cursor = i;
          if (r.kind === "group") activate(r);
        }}
        ondblclick={() => r.kind === "host" && activate(r)}
      >
        {#if r.kind === "group"}
          <span class="twisty" aria-hidden="true">{r.open ? "▾" : "▸"}</span>
          <span class="name">{r.group.name}</span>
          {#if envName(r.group.settings?.env)}
            <span class="dot {envName(r.group.settings?.env)}">{envName(r.group.settings?.env)}</span>
          {/if}
          <span class="count" aria-label="{r.count} hosts">{r.count}</span>
        {:else}
          <span class="name" title={r.res?.error?.message}>{query ? r.host.path : r.host.name}</span>
          {#if r.res?.error}<span class="bad" aria-label="does not resolve">!</span>{/if}
          <EnvBadge env={r.res?.config?.env} />
        {/if}
      </li>
    {/each}
  </ul>
</nav>

<style>
  nav {
    display: flex;
    flex-direction: column;
    min-height: 0;
    background: var(--panel);
    border-right: 1px solid var(--border);
  }
  input {
    margin: 10px;
    padding: 6px 8px;
    font: inherit;
    color: var(--fg);
    background: var(--bg);
    border: 1px solid var(--border);
    border-radius: 4px;
  }
  input:focus,
  ul:focus {
    outline: 1px solid var(--accent);
  }
  ul {
    flex: 1;
    overflow: auto;
    margin: 0;
    padding: 0 0 8px;
    list-style: none;
    outline-offset: -1px;
  }
  li {
    display: flex;
    align-items: center;
    gap: 6px;
    padding: 3px 10px 3px 8px;
    cursor: default;
    white-space: nowrap;
  }
  li.selected {
    background: var(--selection);
  }
  ul:focus li.selected {
    box-shadow: inset 2px 0 var(--accent);
  }
  .twisty {
    width: 10px;
    color: var(--muted);
  }
  .name {
    flex: 1;
    overflow: hidden;
    text-overflow: ellipsis;
  }
  .count {
    color: var(--muted);
    font-size: 12px;
  }
  .dot {
    font-size: 11px;
    color: var(--muted);
  }
  .dot::before {
    content: "●";
    margin-right: 3px;
  }
  .dot.prod::before {
    color: var(--prod);
  }
  .dot.staging::before {
    color: var(--staging);
  }
  .dot.dev::before {
    color: var(--dev);
  }
  .bad {
    color: var(--error);
    font-weight: 700;
  }
  .empty {
    margin: 4px 12px;
    color: var(--muted);
  }
  .empty code {
    display: block;
    margin: 6px 0;
    color: var(--fg);
    font-family: var(--mono);
    font-size: 12px;
    user-select: text;
  }
</style>
