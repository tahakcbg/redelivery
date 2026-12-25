<script lang="ts">
  import type { Inspector } from '../lib/inspector.svelte';

  const { inspector }: { inspector: Inspector } = $props();

  async function choose(event: Event & { currentTarget: HTMLInputElement }) {
    const input = event.currentTarget;
    const [file] = input.files ?? [];
    if (file) await inspector.openFile(file);
    input.value = '';
  }
</script>

<label class="button">
  Open trace
  <input class="visually-hidden" type="file" accept=".json,application/json" onchange={choose} />
</label>

<style>
  label {
    display: inline-flex;
    align-items: center;
    white-space: nowrap;
  }

  label:has(:focus-visible) {
    outline: 2px solid var(--committed);
    outline-offset: 2px;
  }
</style>
