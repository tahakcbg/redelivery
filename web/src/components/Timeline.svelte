<script lang="ts">
  import { tick } from 'svelte';
  import { describeStep } from '../lib/copy';
  import type { Inspector } from '../lib/inspector.svelte';
  import { leaseSpans, type Comparison } from '../lib/model';
  import Track from './Track.svelte';

  const { inspector, comparison }: { inspector: Inspector; comparison: Comparison } = $props();

  const LABEL_WIDTH = 72;
  const LABELLED_COLUMN_WIDTH = 51;
  const MIN_COLUMN_WIDTH = 24;
  const MAX_LABELLED_COLUMNS = 60;

  let available = $state(0);
  let scroller = $state<HTMLElement>();
  const visible = $derived(Math.max(0, available - LABEL_WIDTH));
  // Whole columns fill the visible width, so scrolling never leaves half of one
  // under the lane labels.
  const columnWidth = $derived.by(() => {
    const count = Math.max(1, inspector.columns.length);
    const narrowest = count > MAX_LABELLED_COLUMNS ? MIN_COLUMN_WIDTH : LABELLED_COLUMN_WIDTH;
    return visible / Math.min(count, Math.max(1, Math.floor(visible / narrowest)));
  });

  const unrecordedEnd = $derived(
    (['left', 'right'] as const).some((side) => {
      const run = comparison[side]?.indexed.run;
      return (
        run &&
        leaseSpans(inspector.columns, side, run).some(
          (span) => span.knownTo < Math.min(inspector.step, span.to),
        )
      );
    }),
  );

  $effect(() => {
    const start = inspector.step * columnWidth;
    const width = columnWidth;
    const shown = visible;
    // The new column width reaches the page only after this effect.
    void tick().then(() => {
      if (!scroller || shown === 0) return;
      const left = scroller.scrollLeft;
      if (start < left - 1 || start + width > left + shown + 1) {
        scroller.scrollLeft = start - Math.floor(shown / width / 2) * width;
      }
    });
  });
</script>

<div class="frame" bind:clientWidth={available} style:--label-width="{LABEL_WIDTH}px">
  <div class="scroller" bind:this={scroller}>
    <div
      class="content"
      style:width="{LABEL_WIDTH + columnWidth * inspector.columns.length}px"
      style:--column-width="{columnWidth}px"
    >
      <div class="columns">
        {#each inspector.columns as column, index (index)}
          <button
            type="button"
            tabindex="-1"
            class={{ selected: index === inspector.step }}
            aria-label={index <= inspector.step
              ? `Step ${index + 1}: ${describeStep(column, comparison.right !== null, inspector.revealed).title}`
              : `Step ${index + 1}`}
            onclick={() => {
              inspector.seek(index);
            }}
          ></button>
        {/each}
      </div>
      <Track
        name="A"
        side="left"
        title={inspector.title('left')}
        columns={inspector.columns}
        step={inspector.step}
        revealed={inspector.revealed}
        {columnWidth}
        labelled={columnWidth >= LABELLED_COLUMN_WIDTH}
        run={comparison.left.indexed.run}
      />
      {#if comparison.right}
        <Track
          name="B"
          side="right"
          title={inspector.title('right')}
          columns={inspector.columns}
          step={inspector.step}
          revealed={inspector.revealed}
          {columnWidth}
          labelled={columnWidth >= LABELLED_COLUMN_WIDTH}
          run={comparison.right.indexed.run}
        />
      {/if}
    </div>
  </div>
</div>
<p class="clock">
  {#if comparison.left.indexed.run.clock === 'logical'}
    Columns are ordered steps. Times are logical and show lease and retry rules, not speed.
  {:else if comparison.left.indexed.run.resumed || comparison.right?.indexed.run.resumed}
    Columns are ordered steps. Times are elapsed since each run's first event for this job.
  {:else}
    Columns are ordered steps. Times are elapsed since the job was queued.
  {/if}
  {#if unrecordedEnd}
    A dotted lease ran out somewhere in that stretch. The run did not record when.
  {/if}
</p>

<style>
  .frame {
    margin-top: var(--space-3);
    border-block: 1px solid var(--ink);
  }

  .scroller {
    overflow-x: auto;
    scroll-padding-left: var(--label-width);
    scroll-snap-type: x proximity;
  }

  .content {
    position: relative;
  }

  .columns {
    position: absolute;
    inset: 0 0 0 var(--label-width);
    display: flex;
  }

  .columns button {
    width: var(--column-width);
    min-height: 100%;
    padding: 0;
    border: 0;
    border-radius: 0;
    background: none;
    scroll-snap-align: start;
  }

  .columns button:hover {
    background: color-mix(in srgb, var(--selected) 55%, transparent);
  }

  .columns .selected,
  .columns .selected:hover {
    background: var(--selected);
  }

  .clock {
    margin-top: var(--space-2);
    color: var(--ink-muted);
    font-size: var(--text-small);
  }
</style>
