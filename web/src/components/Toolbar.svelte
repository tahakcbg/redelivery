<script lang="ts">
  import type { Inspector } from '../lib/inspector.svelte';
  import OpenTrace from './OpenTrace.svelte';

  const { inspector }: { inspector: Inspector } = $props();
  const groups = $derived([
    ...Map.groupBy(inspector.comparisons, (comparison) => comparison.group),
  ]);
</script>

<header>
  <strong>Redelivery</strong>
  {#if inspector.status === 'ready' && inspector.comparison}
    <span class="name" title={inspector.name}>{inspector.name}</span>
    <label class="compare">
      <span>Compare</span>
      <select
        value={inspector.comparison.id}
        onchange={(event) => {
          inspector.compare(event.currentTarget.value);
        }}
      >
        {#each groups as [group, comparisons] (group)}
          <optgroup label={group}>
            {#each comparisons as comparison (comparison.id)}
              <option value={comparison.id}>{comparison.label}</option>
            {/each}
          </optgroup>
        {/each}
      </select>
    </label>
    <OpenTrace {inspector} />
  {/if}
</header>

<style>
  header {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--space-2) var(--space-4);
    min-height: 52px;
    padding: var(--space-2) var(--space-4);
    border-bottom: 1px solid var(--ink);
  }

  strong {
    font-size: var(--text-strong);
    font-weight: 650;
  }

  .name {
    flex: 0 1 auto;
    min-width: 0;
    max-width: 16rem;
    overflow: hidden;
    color: var(--ink-muted);
    font-family: var(--mono);
    font-size: var(--text-small);
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .compare {
    display: flex;
    flex: 1 1 20rem;
    align-items: center;
    justify-content: flex-end;
    gap: var(--space-2);
    min-width: 0;
  }

  select {
    min-width: 0;
    max-width: 100%;
    text-overflow: ellipsis;
  }

  @media (max-width: 640px) {
    header {
      padding: var(--space-2) var(--space-3);
    }

    .name {
      flex: 1 1 0;
    }

    .compare {
      flex-basis: 100%;
      flex-direction: column;
      order: 1;
      align-items: stretch;
      gap: var(--space-1);
    }
  }
</style>
