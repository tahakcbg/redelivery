<script lang="ts">
  import type { Kind } from '../lib/trace';

  const { kind, x, y }: { kind: Kind; x: number; y: number } = $props();
</script>

<g transform="translate({x} {y})">
  {#if kind === 'request_failed'}
    <circle class="ambiguous" r="8" />
    <text y="4">?</text>
  {:else if kind === 'recorded'}
    <path class="committed" d="M-7-7H7V7H-7z" />
    <path class="inverse" d="M-3.5 0H3.5M0-3.5V3.5" />
  {:else if kind === 'deduplicated'}
    <path class="committed-outline" d="M-6-6H6V6H-6z" />
    <path class="committed-stroke" d="M-3-2H3M-3 2H3" />
  {:else if kind === 'connection_closed'}
    <path class="ambiguous-stroke" d="M-5-5L5 5M5-5L-5 5" />
  {:else if kind === 'killed'}
    <path class="solid" d="M-7-7H7V7H-7z" />
    <path class="inverse" d="M-3-3L3 3M3-3L-3 3" />
  {:else if kind === 'acknowledged'}
    <circle class="solid" r="8" />
    <path class="inverse" d="M-3.5 0.5L-1 3L4-2.5" />
  {:else if kind === 'ack_rejected'}
    <circle class="outline" r="7" />
    <path class="stroke" d="M-5 5L5-5" />
  {:else if kind === 'dead' || kind === 'refused'}
    <circle class="outline" r="7" />
    <path class="stroke" d="M-3-3L3 3M3-3L-3 3" />
  {:else if kind === 'released'}
    <path class="outline" d="M0-7L7 0L0 7L-7 0z" />
  {:else if kind === 'lease_expired'}
    <path class="stroke" d="M-2-8V8M2-8V8" />
  {:else if kind === 'paused'}
    <path class="solid" d="M-5-6H-1V6H-5zM1-6H5V6H1z" />
  {:else if kind === 'resumed'}
    <path class="solid" d="M-4-6L6 0L-4 6z" />
  {:else if kind === 'enqueued'}
    <path class="outline" d="M-5-5H5V5H-5z" />
  {:else if kind === 'claimed'}
    <path class="solid" d="M-1.5-8H1.5V8H-1.5z" />
  {:else if kind === 'sent' || kind === 'replied'}
    <circle class="solid" r="4" />
  {:else}
    <circle class="outline" r="4" />
  {/if}
</g>

<style>
  path,
  circle {
    stroke-width: 2;
  }

  .solid {
    fill: var(--ink);
  }

  .outline {
    fill: var(--surface);
    stroke: var(--ink);
  }

  .stroke {
    fill: none;
    stroke: var(--ink);
  }

  .inverse {
    fill: none;
    stroke: var(--surface);
  }

  .committed {
    fill: var(--committed);
  }

  .committed-outline {
    fill: var(--surface);
    stroke: var(--committed);
  }

  .committed-stroke {
    stroke: var(--committed);
  }

  .ambiguous {
    fill: var(--ambiguous-fill);
  }

  .ambiguous-stroke {
    stroke: var(--ambiguous);
    stroke-width: 2.5;
  }

  text {
    fill: var(--ink);
    font-size: 12px;
    font-weight: 700;
    text-anchor: middle;
  }
</style>
