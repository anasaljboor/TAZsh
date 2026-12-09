<script lang="ts">
  // A modal dialog (spec 008, Part 5): named by its title, focus starts on the element marked
  // data-default, Tab stays inside, Escape cancels. App makes the rest of the window inert while
  // one is open, and puts focus back where it was when the last one closes.
  import { onMount, type Snippet } from "svelte";

  let { title, oncancel, children, alert = false }: {
    title: string; oncancel: () => void; children: Snippet; alert?: boolean;
  } = $props();

  let el: HTMLElement;
  const titleId = "dlg-" + Math.random().toString(36).slice(2);

  const focusable = () =>
    [...el.querySelectorAll<HTMLElement>("button, input, [tabindex]:not([tabindex='-1'])")].filter((e) => !e.hasAttribute("disabled"));

  onMount(() => {
    (el.querySelector<HTMLElement>("[data-default]") ?? focusable()[0] ?? el).focus();
  });

  function key(e: KeyboardEvent) {
    if (e.key === "Escape") {
      e.preventDefault();
      e.stopPropagation();
      oncancel();
    } else if (e.key === "Tab") {
      const f = focusable();
      const i = f.indexOf(document.activeElement as HTMLElement);
      const next = e.shiftKey ? (i <= 0 ? f.length - 1 : i - 1) : (i === f.length - 1 ? 0 : i + 1);
      e.preventDefault();
      f[next]?.focus();
    }
  }
</script>

<div class="scrim">
  <div
    bind:this={el}
    class="dialog"
    role={alert ? "alertdialog" : "dialog"}
    aria-modal="true"
    aria-labelledby={titleId}
    tabindex="-1"
    onkeydown={key}
  >
    <h2 id={titleId}>{title}</h2>
    {@render children()}
  </div>
</div>

<style>
  .scrim {
    position: fixed;
    inset: 0;
    display: grid;
    place-items: center;
    background: rgb(0 0 0 / 0.55);
  }
  .dialog {
    min-width: 380px;
    max-width: min(640px, 90vw);
    padding: 18px 22px;
    background: var(--panel);
    border: 1px solid var(--border);
    border-radius: 6px;
    outline: none;
  }
  h2 {
    margin: 0 0 12px;
    font-size: 15px;
    font-weight: 600;
  }
</style>
