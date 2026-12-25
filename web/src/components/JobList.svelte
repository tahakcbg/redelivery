<script lang="ts">
  import type { Inspector } from '../lib/inspector.svelte';
  import { FAULT_TITLES, isWrong, type Comparison, type JobFilter } from '../lib/model';
  import type { Job } from '../lib/trace';
  import VirtualRows from './VirtualRows.svelte';

  const { inspector, comparison }: { inspector: Inspector; comparison: Comparison } = $props();

  const ROW_HEIGHT = 44;
  const total = $derived(comparison.left.indexed.run.jobs.length);
  const selected = $derived(inspector.jobs.findIndex((job) => job.id === inspector.job));

  function counterpart(id: string): Job | undefined {
    return comparison.right?.indexed.jobs.get(id);
  }
</script>

<section aria-label="Jobs">
  <h2>Jobs <span>{inspector.jobs.length} of {total}</span></h2>
  <div class="filters">
    <input
      type="search"
      placeholder="Job ID"
      aria-label="Filter by job ID"
      bind:value={inspector.query}
    />
    <select
      aria-label="Show jobs"
      value={inspector.filter}
      onchange={(event) => {
        inspector.filter = event.currentTarget.value as JobFilter;
      }}
    >
      <option value="all">All</option>
      <option value="faulted">Fault injected</option>
      <option value="retried">Retried</option>
      <option value="wrong" disabled={!inspector.revealed}>Wrong entries</option>
    </select>
  </div>
  <p class="head" aria-hidden="true">
    <span>Job and fault</span><span>Tries</span><span>Entries</span>
  </p>
  <div class="rows">
    <VirtualRows count={inspector.jobs.length} rowHeight={ROW_HEIGHT} label="Job list" {selected}>
      {#snippet row(index: number)}
        {const job = $derived(inspector.jobs[index])}
        {#if job}
          {const other = $derived(counterpart(job.id))}
          <button
            type="button"
            aria-current={job.id === inspector.job}
            onclick={() => {
              inspector.selectJob(job.id);
            }}
          >
            <span class="id">{job.id}<small>{FAULT_TITLES[job.fault]}</small></span>
            <span class="number">{job.attempts}{other ? ` / ${other.attempts}` : ''}</span>
            {#if inspector.revealed}
              <span class="number">
                <span class={{ wrong: isWrong(job) }}>{job.entries}</span>
                {#if other}
                  / <span class={{ wrong: isWrong(other) }}>{other.entries}</span>
                {/if}
              </span>
            {:else}
              <span class="number hidden">hidden</span>
            {/if}
          </button>
        {/if}
      {/snippet}
    </VirtualRows>
  </div>
  {#if inspector.jobs.length === 0}
    <p class="none">
      No job matches. <button
        type="button"
        onclick={() => {
          inspector.query = '';
          inspector.filter = 'all';
        }}
      >
        Clear filters
      </button>
    </p>
  {/if}
</section>

<style>
  h2 {
    font-size: var(--text-strong);
    font-weight: 600;
  }

  h2 span {
    color: var(--ink-muted);
    font-size: var(--text-small);
    font-weight: 400;
  }

  .filters {
    display: grid;
    grid-template-columns: minmax(0, 1fr) minmax(0, 1fr);
    gap: var(--space-2);
    margin-top: var(--space-2);
  }

  input {
    min-width: 0;
    padding: 0 var(--space-2);
    border: 1px solid var(--line-strong);
    border-radius: 3px;
    background: var(--surface);
  }

  .head,
  .rows button {
    display: grid;
    grid-template-columns: minmax(0, 1fr) 44px 52px;
    gap: var(--space-2);
    padding-inline: var(--space-2);
  }

  .head {
    overflow: hidden;
    scrollbar-gutter: stable;
    margin: var(--space-3) 0 var(--space-1);
    color: var(--ink-muted);
    font-size: var(--text-small);
  }

  .head span:not(:first-child),
  .number {
    text-align: right;
  }

  .rows :global(.viewport) {
    height: min(68vh, 720px);
  }

  .rows button {
    align-items: center;
    width: 100%;
    height: 100%;
    min-height: 0;
    border: 0;
    border-bottom: 1px solid var(--line);
    border-radius: 0;
    background: none;
    text-align: left;
  }

  .rows button:hover {
    background: color-mix(in srgb, var(--selected) 55%, transparent);
  }

  .rows button[aria-current='true'] {
    background: var(--selected);
    font-weight: 600;
  }

  .rows button:focus-visible {
    outline-offset: -2px;
  }

  small {
    display: block;
    overflow: hidden;
    color: var(--ink-muted);
    font-size: 0.6875rem;
    font-weight: 400;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .hidden {
    color: var(--ink-muted);
    font-size: 0.6875rem;
  }

  .wrong {
    color: var(--wrong);
    font-weight: 700;
    text-decoration: underline;
  }

  .none {
    margin-top: var(--space-3);
  }

  @media (max-width: 900px) {
    .rows :global(.viewport) {
      height: 264px;
    }
  }
</style>
