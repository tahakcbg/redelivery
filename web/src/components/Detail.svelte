<script lang="ts">
  import { countEntries, describeStep, EVENT_COPY, formatDuration } from '../lib/copy';
  import type { Inspector } from '../lib/inspector.svelte';
  import { FAULT_TITLES, POLICY_TITLES, type Comparison, type SideName } from '../lib/model';
  import { LANE_BY_KIND, type TraceEvent } from '../lib/trace';

  const { inspector, comparison }: { inspector: Inspector; comparison: Comparison } = $props();

  const column = $derived(inspector.columns[inspector.step]);
  const sides = $derived(
    [
      { name: 'A', key: 'left' as const, side: comparison.left, entries: inspector.leftEntries },
      {
        name: 'B',
        key: 'right' as const,
        side: comparison.right,
        entries: inspector.rightEntries ?? null,
      },
    ].flatMap(({ name, key, side, entries }) =>
      side ? [{ name, key, title: inspector.title(key), run: side.indexed.run, entries }] : [],
    ),
  );
  const hidden = $derived.by(() => {
    const event = column?.left ?? column?.right;
    return event ? covered(event) : false;
  });
  const copy = $derived(
    column && describeStep(column, comparison.right !== null, inspector.revealed),
  );
  const job = $derived(comparison.left.indexed.jobs.get(inspector.job));
  const isBatch = $derived(comparison.left.indexed.run.clock === 'wall');

  const covered = (event: TraceEvent) =>
    !inspector.revealed && LANE_BY_KIND[event.kind] === 'receiver';

  function facts(event: TraceEvent, side: SideName): [string, string][] {
    const origin = inspector.columns.find((candidate) => candidate[side])?.[side]?.at_us ?? 0;
    const rows: [string, string][] = [['Time', formatDuration(event.at_us - origin)]];
    if (event.attempt > 0) rows.push(['Attempt', String(event.attempt)]);
    if (event.worker) rows.push(['Worker', event.worker]);
    if (event.outcome && event.kind !== 'request_failed')
      rows.push(['Outcome', event.outcome.replaceAll('_', ' ')]);
    if (event.detail) rows.push(['Detail', event.detail]);
    if (event.lock_wait_us > 0) rows.push(['Lock wait', formatDuration(event.lock_wait_us)]);
    return rows;
  }
</script>

<section aria-label="Selected step">
  {#if isBatch && job}
    <p class="job"><code>{job.id}</code> {FAULT_TITLES[job.fault]}</p>
  {/if}
  {#if copy}
    <h2>{copy.title}</h2>
    {#each copy.meanings as meaning (meaning)}<p>{meaning}</p>{/each}
  {/if}

  {#each sides as { name, key, title, run, entries } (name)}
    {const event = $derived(column?.[key] ?? null)}
    <h3>
      {#if title}<span>{name}</span>{title}{:else}Run {name}{/if}
    </h3>
    <dl>
      {#if event && !covered(event)}
        <dt>Event</dt>
        <dd>{EVENT_COPY[event.kind].title}</dd>
        {#each facts(event, key) as [term, value] (term)}
          <dt>{term}</dt>
          <dd>{value}</dd>
        {/each}
      {:else}
        <dt>Event</dt>
        <dd class="muted">
          {hidden ? 'Not visible to the worker' : 'None at this step'}
        </dd>
      {/if}
      <dt>Key</dt>
      <dd>
        {#if run.policy === 'keyed'}<code>{inspector.job}</code>{:else}{POLICY_TITLES[
            run.policy
          ]}{/if}
      </dd>
      <dt>Ledger</dt>
      {#if inspector.revealed}
        <dd class={(entries ?? 0) > 1 ? 'wrong' : 'committed'}>
          {countEntries(entries)}{(entries ?? 0) > 1 ? ', expected 1' : ''}
        </dd>
      {:else}
        <dd class="muted">Hidden</dd>
      {/if}
    </dl>
  {/each}
</section>

<style>
  section {
    padding-bottom: var(--space-4);
  }

  h2 {
    font-size: var(--text-strong);
    font-weight: 600;
  }

  p {
    margin-top: var(--space-1);
    color: var(--ink-muted);
  }

  .job {
    margin: 0 0 var(--space-3);
    color: var(--ink);
  }

  h3 {
    display: flex;
    gap: var(--space-2);
    margin-top: var(--space-4);
    padding-bottom: var(--space-1);
    border-bottom: 1px solid var(--line);
    font-size: var(--text-body);
    font-weight: 600;
  }

  h3 span {
    width: 1.2em;
    color: var(--ink-muted);
  }

  dl {
    display: grid;
    grid-template-columns: 72px minmax(0, 1fr);
    gap: 2px var(--space-2);
    margin-top: var(--space-2);
  }

  dt,
  .muted {
    color: var(--ink-muted);
  }

  dd {
    overflow-wrap: anywhere;
  }

  code {
    font-family: var(--mono);
    font-size: var(--text-small);
  }

  .committed,
  .wrong {
    color: var(--committed);
    font-weight: 600;
  }

  .wrong {
    color: var(--wrong);
  }
</style>
