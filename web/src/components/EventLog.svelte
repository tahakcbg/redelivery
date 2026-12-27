<script lang="ts">
  import { EVENT_COPY, formatDuration } from '../lib/copy';
  import type { Inspector } from '../lib/inspector.svelte';
  import type { Comparison, SideName } from '../lib/model';
  import { LANE_BY_KIND, type TraceEvent } from '../lib/trace';
  import VirtualRows from './VirtualRows.svelte';

  interface Props {
    inspector: Inspector;
    comparison: Comparison;
    isBatch: boolean;
  }
  const { inspector, comparison, isBatch }: Props = $props();

  const ROW_HEIGHT = 30;
  let choice = $state<SideName>('left');
  let scope = $state<'job' | 'run'>('job');

  const side = $derived<SideName>(comparison.right ? choice : 'left');
  const shown = $derived(comparison[side] ?? comparison.left);
  const steps = $derived(
    new Map(inspector.columns.map((column, index) => [column[side]?.seq, index + 1])),
  );
  const events = $derived.by(() => {
    if (scope === 'run' && isBatch) return shown.indexed.run.events;
    const recorded = shown.indexed.eventsByJob.get(inspector.job) ?? [];
    // The number of receiver events alone would tell the runs apart.
    return inspector.sealed ? recorded.filter((event) => !covered(event)) : recorded;
  });
  const reached = $derived(
    inspector.columns.slice(0, inspector.step + 1).findLast((column) => column[side])?.[side]
      ?.seq ?? 0,
  );
  const selected = $derived(
    scope === 'run' && isBatch ? reached - 1 : events.findIndex(({ seq }) => seq === reached),
  );

  const future = (event: TraceEvent) => event.seq > reached;
  const covered = (event: TraceEvent) =>
    !inspector.revealed && LANE_BY_KIND[event.kind] === 'receiver';

  function optionName(name: string, of: SideName): string {
    const title = inspector.title(of);
    return title ? `${name}, ${title}` : name;
  }

  function describe(event: TraceEvent): string {
    if (future(event)) return 'Not reached yet';
    if (covered(event)) return 'Hidden from the worker';
    return EVENT_COPY[event.kind].title;
  }

  function detail(event: TraceEvent): string {
    if (future(event) || covered(event)) return '';
    return [event.worker, event.detail || event.outcome].filter(Boolean).join(', ');
  }
</script>

<section aria-label="Event log">
  <div class="heading">
    <h2>
      {inspector.sealed ? 'Events outside the receiver' : 'Recorded events'}
      <span>{events.length}</span>
    </h2>
    {#if isBatch}
      <label>
        Show
        <select bind:value={scope}>
          <option value="job">{inspector.job}</option>
          <option value="run">All jobs</option>
        </select>
      </label>
    {/if}
    {#if comparison.right}
      <label>
        Run
        <select bind:value={choice}>
          <option value="left">{optionName('A', 'left')}</option>
          <option value="right">{optionName('B', 'right')}</option>
        </select>
      </label>
    {/if}
  </div>
  <p class="head" aria-hidden="true">
    <span>{inspector.sealed ? 'Step' : 'Seq'}</span><span>Time</span><span>Job</span><span>
      Try
    </span><span>Event</span><span class="detail"> Worker and detail </span>
  </p>
  <div class="rows">
    <VirtualRows count={events.length} rowHeight={ROW_HEIGHT} label="Events" {selected}>
      {#snippet row(index: number)}
        {const event = $derived(events[index])}
        {#if event}
          <button
            type="button"
            class={{ future: future(event) }}
            aria-current={event.seq === reached}
            onclick={() => {
              inspector.selectEvent(side, event);
            }}
          >
            <span class="number">{inspector.sealed ? steps.get(event.seq) : event.seq}</span>
            <span class="number">{formatDuration(event.at_us)}</span>
            <code>{event.job}</code>
            <span class="number">{event.attempt || ''}</span>
            <span class={['event', { covered: covered(event) }]}>{describe(event)}</span>
            <span class="detail">{detail(event)}</span>
          </button>
        {/if}
      {/snippet}
    </VirtualRows>
  </div>
</section>

<style>
  .heading {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--space-2) var(--space-4);
  }

  h2 {
    flex: 1;
    font-size: var(--text-strong);
    font-weight: 600;
    white-space: nowrap;
  }

  h2 span {
    color: var(--ink-muted);
    font-size: var(--text-small);
    font-weight: 400;
  }

  .head,
  .rows button {
    display: grid;
    grid-template-columns: 52px 72px 84px 28px minmax(140px, 1fr) minmax(0, 1.6fr);
    gap: var(--space-3);
    padding-inline: var(--space-2);
  }

  .head {
    overflow: hidden;
    scrollbar-gutter: stable;
    margin: var(--space-3) 0 var(--space-1);
    color: var(--ink-muted);
    font-size: var(--text-small);
  }

  .head span:nth-child(-n + 2),
  .head span:nth-child(4),
  .number {
    text-align: right;
  }

  .rows :global(.viewport) {
    max-height: 450px;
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
    white-space: nowrap;
  }

  .rows button:hover {
    background: color-mix(in srgb, var(--selected) 55%, transparent);
  }

  .rows button[aria-current='true'] {
    background: var(--selected);
  }

  .rows button:focus-visible {
    outline-offset: -2px;
  }

  .future,
  .covered,
  .detail {
    color: var(--ink-muted);
  }

  code {
    font-family: var(--mono);
    font-size: var(--text-small);
  }

  .event,
  .detail,
  code {
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .event {
    font-weight: 500;
  }

  @media (max-width: 640px) {
    .head,
    .rows button {
      grid-template-columns: 40px 60px 20px minmax(0, 1fr);
      gap: var(--space-2);
      padding-inline: 0;
    }

    .head span:nth-child(3),
    .rows code,
    .detail {
      display: none;
    }
  }
</style>
