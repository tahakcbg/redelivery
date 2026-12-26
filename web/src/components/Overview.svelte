<script lang="ts">
  import { formatDuration } from '../lib/copy';
  import type { Inspector } from '../lib/inspector.svelte';
  import { buildOverview, eventNearest, type Comparison, type SideName } from '../lib/model';
  import { LANES } from '../lib/trace';

  const { inspector, comparison }: { inspector: Inspector; comparison: Comparison } = $props();

  const LANE_HEIGHT = 20;
  const LANE_TITLES = { queue: 'Queue', worker: 'Worker', receiver: 'Receiver' };

  let choice = $state<SideName>('left');

  const side = $derived<SideName>(comparison.right ? choice : 'left');
  const shown = $derived(comparison[side] ?? comparison.left);
  const run = $derived(shown.indexed.run);
  const overview = $derived(buildOverview(run));
  const lanes = $derived(inspector.revealed ? LANES : LANES.filter((lane) => lane !== 'receiver'));
  const at = $derived(
    inspector.columns.slice(0, inspector.step + 1).findLast((column) => column[side])?.[side]
      ?.at_us ?? 0,
  );

  function area(lane: (typeof LANES)[number], index: number): string {
    const base = (index + 1) * LANE_HEIGHT;
    let path = '';
    overview.counts[lane].forEach((value, bucket) => {
      if (value === 0) return;
      const height = Math.max(1, (value / overview.peak) * (LANE_HEIGHT - 3));
      path += `M${bucket} ${base}h1v${-height}h-1z`;
    });
    return path;
  }
</script>

<section aria-label="Whole run">
  <div class="heading">
    <h2>Events over {formatDuration(run.wall_us)}</h2>
    {#if comparison.right}
      <label>
        Run
        <select bind:value={choice}>
          <option value="left">A, {comparison.left.title}</option>
          <option value="right">B, {comparison.right.title}</option>
        </select>
      </label>
    {/if}
  </div>
  <div class="strip">
    <div class="labels" aria-hidden="true">
      {#each lanes as lane (lane)}<span>{LANE_TITLES[lane]}</span>{/each}
    </div>
    <div class="plot" style:height="{LANE_HEIGHT * lanes.length}px">
      <svg
        viewBox="0 0 {overview.buckets} {LANE_HEIGHT * lanes.length}"
        preserveAspectRatio="none"
        aria-hidden="true"
      >
        {#each lanes as lane, index (lane)}
          <path class={lane} d={area(lane, index)} />
        {/each}
      </svg>
      <span class="cursor" style:left="{(at / Math.max(1, run.wall_us)) * 100}%"></span>
      <input
        type="range"
        min="0"
        max={run.wall_us}
        step="any"
        value={at}
        aria-label="Time in run"
        aria-valuetext={formatDuration(at)}
        oninput={(event) => {
          const nearest = eventNearest(run.events, event.currentTarget.valueAsNumber);
          if (nearest) inspector.selectEvent(side, nearest);
        }}
      />
    </div>
  </div>
</section>

<style>
  .heading {
    display: flex;
    align-items: center;
    justify-content: space-between;
    margin-bottom: var(--space-2);
  }

  h2 {
    font-size: var(--text-strong);
    font-weight: 600;
  }

  .strip {
    display: flex;
    border-block: 1px solid var(--line-strong);
  }

  .labels {
    flex: none;
    width: 72px;
    color: var(--ink-muted);
    font-size: var(--text-small);
  }

  .labels span {
    display: block;
    height: 20px;
  }

  .plot {
    position: relative;
    flex: 1;
  }

  svg {
    display: block;
    width: 100%;
    height: 100%;
  }

  .queue {
    fill: var(--line-strong);
  }

  .worker {
    fill: var(--ink);
  }

  .receiver {
    fill: var(--committed);
  }

  .cursor {
    position: absolute;
    inset-block: 0;
    width: 2px;
    margin-left: -1px;
    background: var(--ambiguous-fill);
  }

  input {
    position: absolute;
    inset: 0;
    width: 100%;
    height: 100%;
    margin: 0;
    opacity: 0;
    cursor: ew-resize;
  }

  .plot:has(:focus-visible) {
    outline: 2px solid var(--committed);
    outline-offset: 2px;
  }
</style>
