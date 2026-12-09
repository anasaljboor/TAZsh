<script lang="ts">
  // One xterm.js terminal: output in, keys and size out. Only the fit addon (spec 008, Part 6): no clipboard
  // addon, so OSC 52 writes do nothing; onTitleChange is never used, so OSC 0/2 cannot set the window title.
  import { FitAddon } from "@xterm/addon-fit";
  import { Terminal } from "@xterm/xterm";
  import "@xterm/xterm/css/xterm.css";
  import { onMount } from "svelte";

  let {
    oninput,
    onresize,
    shortcut,
  }: {
    oninput: (data: Uint8Array) => void;
    onresize: (cols: number, rows: number) => void;
    shortcut: (e: KeyboardEvent) => boolean; // the app's keys, which the terminal must not send
  } = $props();

  let el: HTMLElement;
  let term: Terminal;
  let fit: FitAddon;
  const encoder = new TextEncoder();

  /** Resolves once xterm has written data: the bridge acknowledges it then (back-pressure). */
  export function write(data: Uint8Array): Promise<void> {
    return new Promise((done) => term.write(data, done));
  }
  export function reset() {
    term.reset();
  }
  export function focus() {
    term.focus();
  }
  export function size() {
    return { cols: term.cols, rows: term.rows };
  }

  function theme() {
    const css = getComputedStyle(el);
    const v = (name: string) => css.getPropertyValue(name).trim();
    return { background: v("--bg"), foreground: v("--fg"), cursor: v("--accent"), selectionBackground: v("--selection") };
  }

  onMount(() => {
    term = new Terminal({
      fontFamily: getComputedStyle(el).getPropertyValue("--mono"), fontSize: 13, theme: theme(),
      linkHandler: { activate: () => {} }, // OSC 8 links from the server are not clickable (spec 008, Part 6)
    });
    fit = new FitAddon();
    term.loadAddon(fit);
    term.attachCustomKeyEventHandler((e) => !(e.type === "keydown" && shortcut(e)));
    term.open(el);
    fit.fit();
    const subs = [
      term.onData((d) => oninput(encoder.encode(d))),
      term.onBinary((d) => oninput(Uint8Array.from(d, (c) => c.charCodeAt(0)))),
      term.onResize(({ cols, rows }) => onresize(cols, rows)),
    ];
    const ro = new ResizeObserver(() => fit.fit());
    ro.observe(el);
    const scheme = matchMedia("(prefers-color-scheme: dark)");
    const retheme = () => (term.options.theme = theme());
    scheme.addEventListener("change", retheme);
    return () => {
      scheme.removeEventListener("change", retheme);
      ro.disconnect();
      subs.forEach((s) => s.dispose());
      term.dispose();
    };
  });
</script>

<div class="term" bind:this={el}></div>

<style>
  .term {
    flex: 1;
    min-height: 0;
    padding: 6px 0 0 8px;
    background: var(--bg);
  }
</style>
