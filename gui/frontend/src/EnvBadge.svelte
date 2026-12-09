<script lang="ts">
  // A host's env, in colour and text (DESIGN.md): PROD white on red, staging and dev in their colour.
  import { envName } from "./catalog";
  import type { Env } from "./gen/tazsh/v1/catalog_pb";

  let { env }: { env: Env | undefined } = $props();
  const name = $derived(envName(env));
</script>

{#if name}
  <span class="badge {name}">{name === "prod" ? "PROD" : name}</span>
{/if}

<style>
  .badge {
    font-size: 11px;
    font-weight: 600;
    padding: 0 5px;
    border-radius: 3px;
    border: 1px solid currentColor;
    white-space: nowrap;
  }
  .prod {
    color: var(--prod-fg);
    background: var(--prod);
    border-color: var(--prod);
    letter-spacing: 0.04em;
  }
  .staging {
    color: var(--staging);
  }
  .dev {
    color: var(--dev);
  }
</style>
