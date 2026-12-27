<script lang="ts">
  import { EVENT_COPY, formatDuration } from '../lib/copy';
  import { failureStep, leaseSpans, workSpans, type Column, type SideName } from '../lib/model';
  import { LANE_BY_KIND, type Run, type TraceEvent } from '../lib/trace';
  import Mark from './Mark.svelte';

  interface Props {
    name: string;
    side: SideName;
    title: string | null;
    columns: Column[];
    step: number;
    revealed: boolean;
    columnWidth: number;
    labelled: boolean;
    run: Run;
  }
  const { name, side, title, columns, step, revealed, columnWidth, labelled, run }: Props =
    $props();

  const ROW = 40;
  const RECEIVER = 52;
  const BAR = 12;
  const MARK = { queue: 14, worker: 28, receiver: 18 };
  const LABEL = { queue: 20, worker: -13, receiver: 20 };
  const TIME_WIDTH = 58;

  const leases = $derived(leaseSpans(columns, side, run));
  const work = $derived(workSpans(columns, side));
  const workerHeight = $derived(ROW * Math.max(1, ...work.map((span) => span.row + 1)));
  const receiverTop = $derived(ROW + workerHeight);
  const height = $derived(receiverTop + RECEIVER);
  const width = $derived(columnWidth * columns.length);
  const failure = $derived.by(() => {
    const index = failureStep(columns, side);
    const event = index === null ? null : columns[index]?.[side];
    return index !== null && event && index <= step
      ? `${EVENT_COPY[event.kind].mark} at step ${index + 1}`
      : null;
  });
  const x = (index: number) => (index + 0.5) * columnWidth;

  const placed = $derived(
    columns.slice(0, step + 1).flatMap((column, index) => {
      const event = column[side];
      return event ? [{ event, index, y: yOf(event) }] : [];
    }),
  );
  const links = $derived(
    placed.flatMap((from, position) => {
      const to = placed
        .slice(position + 1)
        .find(({ event }) => event.attempt === from.event.attempt && connects(from.event, event));
      return to ? [{ from, to, lost: from.event.kind === 'connection_closed' }] : [];
    }),
  );
  const times = $derived.by(() => {
    const origin = columns.find((column) => column[side])?.[side]?.at_us ?? 0;
    let lastText = '';
    let lastEnd = -Infinity;
    return placed.flatMap(({ event, index }) => {
      const text = formatDuration(event.at_us - origin);
      if (text === lastText || x(index) - TIME_WIDTH / 2 < lastEnd) return [];
      lastText = text;
      lastEnd = x(index) + TIME_WIDTH / 2;
      return [{ index, text }];
    });
  });

  function yOf({ kind, attempt }: TraceEvent): number {
    const lane = LANE_BY_KIND[kind];
    if (lane === 'receiver') return receiverTop + MARK.receiver;
    if (lane === 'queue') return MARK.queue;
    const row = work.find((span) => span.attempt === attempt)?.row ?? 0;
    return ROW + row * ROW + MARK.worker;
  }

  function connects(from: TraceEvent, to: TraceEvent): boolean {
    switch (from.kind) {
      case 'sent':
        return to.kind === 'received';
      case 'replied':
      case 'refused':
        return to.kind === 'responded';
      case 'connection_closed':
        return to.kind === 'request_failed';
      default:
        return false;
    }
  }

  function linkPath(from: { index: number; y: number }, to: { index: number; y: number }): string {
    const clip = (y: number) => (revealed ? y : Math.min(y, receiverTop));
    return `M${x(from.index)} ${clip(from.y)}L${x(to.index)} ${clip(to.y)}`;
  }

  const between = (from: number, to: number) => Math.max(0, x(Math.min(step, to)) - x(from));
</script>

<section aria-label={title ? `Run ${name}: ${title}` : `Run ${name}`}>
  <h2>
    {#if title}<span>{name}</span>{title}{:else}Run {name}{/if}{#if failure}<small>
        {failure}
      </small>{/if}
  </h2>
  <div class="track">
    <div class="labels">
      <span style:height="{ROW}px">Queue</span>
      <span style:height="{workerHeight}px">Worker</span>
      <span style:height="{RECEIVER}px">Receiver</span>
    </div>
    <svg {width} height={height + 18} aria-hidden="true">
      <defs>
        <pattern
          id="hidden-{name}"
          width="6"
          height="6"
          patternUnits="userSpaceOnUse"
          patternTransform="rotate(45)"
        >
          <path d="M0 0V6" />
        </pattern>
      </defs>
      <path class="divider" d="M0 {ROW}H{width}M0 {receiverTop}H{width}" />
      {#if !revealed}
        <rect class="hidden" y={receiverTop} {width} height={RECEIVER} fill="url(#hidden-{name})" />
      {/if}
      {#each leases as span (span.attempt)}
        {#if span.from <= step}
          <rect
            class="lease"
            x={x(span.from)}
            y={MARK.queue - BAR / 2}
            width={between(span.from, span.knownTo)}
            height={BAR}
          />
        {/if}
        {#if span.knownTo < Math.min(step, span.to)}
          <path
            class="unrecorded"
            d="M{x(span.knownTo)} {MARK.queue - BAR / 2}h{between(span.knownTo, span.to)}M{x(
              span.knownTo,
            )} {MARK.queue + BAR / 2}h{between(span.knownTo, span.to)}"
          />
        {/if}
      {/each}
      {#each work as span (span.attempt)}
        {#if span.from <= step}
          <path
            class="work"
            d="M{x(span.from)} {ROW + span.row * ROW + MARK.worker}h{between(span.from, span.to)}"
          />
        {/if}
      {/each}
      {#each links as link (link.from.event.seq)}
        <path class={['link', { lost: link.lost }]} d={linkPath(link.from, link.to)} />
      {/each}
      {#each placed as { event, index, y } (event.seq)}
        {#if revealed || LANE_BY_KIND[event.kind] !== 'receiver'}
          <Mark kind={event.kind} x={x(index)} {y} />
          {#if labelled}
            <text x={x(index)} y={y + LABEL[LANE_BY_KIND[event.kind]]}>
              {EVENT_COPY[event.kind].mark}
            </text>
          {/if}
        {/if}
      {/each}
      {#each times as { index, text } (index)}
        <text class="time" x={Math.min(x(index), width - TIME_WIDTH / 2)} y={height + 13}>
          {text}
        </text>
      {/each}
    </svg>
  </div>
</section>

<style>
  section {
    position: relative;
    pointer-events: none;
  }

  section + :global(section) {
    border-top: 1px solid var(--ink);
  }

  h2 {
    position: sticky;
    left: 0;
    display: inline-flex;
    align-items: baseline;
    gap: var(--space-2);
    padding: var(--space-2) 0;
    font-size: var(--text-body);
    font-weight: 600;
  }

  h2 span {
    width: 1.2em;
    color: var(--ink-muted);
  }

  small {
    color: var(--ambiguous);
    font-size: var(--text-small);
    font-weight: 400;
  }

  .track {
    display: flex;
  }

  .labels {
    position: sticky;
    left: 0;
    z-index: 1;
    flex: none;
    width: var(--label-width);
    background: var(--canvas);
    color: var(--ink-muted);
    font-size: var(--text-small);
  }

  .labels span {
    display: block;
    padding-top: 5px;
  }

  svg {
    display: block;
    flex: none;
  }

  .divider {
    stroke: var(--line);
  }

  pattern path {
    stroke: var(--line-strong);
    stroke-width: 1.5;
  }

  .hidden {
    opacity: 0.55;
  }

  .lease {
    fill: var(--line);
  }

  .unrecorded {
    stroke: var(--line-strong);
    stroke-dasharray: 2 3;
  }

  .work {
    stroke: var(--ink);
    stroke-width: 2;
  }

  .link {
    stroke: var(--ink);
    stroke-width: 1.25;
  }

  .link.lost {
    stroke: var(--ambiguous);
    stroke-width: 1.75;
    stroke-dasharray: 3 3;
  }

  text {
    fill: var(--ink);
    font-size: 11px;
    text-anchor: middle;
  }

  .time {
    fill: var(--ink-muted);
  }
</style>
