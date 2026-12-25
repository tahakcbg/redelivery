<script lang="ts">
  import type { Snippet } from 'svelte';

  interface Props {
    count: number;
    rowHeight: number;
    label: string;
    selected: number;
    row: Snippet<[number]>;
  }
  const { count, rowHeight, label, selected, row }: Props = $props();

  const OVERSCAN = 6;

  let viewport = $state<HTMLElement>();
  let viewportHeight = $state(0);
  let scrollTop = $state(0);
  const first = $derived(
    Math.max(0, Math.min(count - 1, Math.floor(scrollTop / rowHeight)) - OVERSCAN),
  );
  const last = $derived(
    Math.min(count, Math.ceil((scrollTop + viewportHeight) / rowHeight) + OVERSCAN),
  );
  const indexes = $derived(Array.from({ length: Math.max(0, last - first) }, (_, i) => first + i));

  $effect(() => {
    if (!viewport || selected < 0) return;
    const top = selected * rowHeight;
    if (top < viewport.scrollTop || top + rowHeight > viewport.scrollTop + viewport.clientHeight) {
      viewport.scrollTop = top - viewport.clientHeight / 2;
    }
  });
</script>

<div
  class="viewport"
  role="group"
  aria-label={label}
  bind:this={viewport}
  bind:clientHeight={viewportHeight}
  onscroll={(event) => {
    scrollTop = event.currentTarget.scrollTop;
  }}
>
  <ol style:height="{count * rowHeight}px">
    {#each indexes as index (index)}
      <li
        style:height="{rowHeight}px"
        style:top="{index * rowHeight}px"
        aria-setsize={count}
        aria-posinset={index + 1}
      >
        {@render row(index)}
      </li>
    {/each}
  </ol>
</div>

<style>
  .viewport {
    overflow-y: auto;
    scrollbar-gutter: stable;
    border-block: 1px solid var(--line-strong);
  }

  ol {
    position: relative;
    list-style: none;
  }

  li {
    position: absolute;
    inset-inline: 0;
  }
</style>
