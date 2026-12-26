<script lang="ts">
  import { stateLedger, stateObservation } from '../lib/copy';
  import type { Inspector } from '../lib/inspector.svelte';
  import { ledgerEntries } from '../lib/model';

  const { inspector }: { inspector: Inspector } = $props();
  const finished = $derived(inspector.step === inspector.lastStep);
  const duplicated = $derived(
    [inspector.leftEvents, inspector.rightEvents ?? []].some(
      (events) => (ledgerEntries(events) ?? 0) > 1,
    ),
  );
</script>

<section aria-label="State at the selected step">
  <div aria-live={inspector.playing ? 'off' : 'polite'}>
    <h1>
      {inspector.columns.length === 0
        ? 'This session recorded no events for this job.'
        : stateObservation(inspector.leftEvents, inspector.rightEvents)}
    </h1>
    {#if inspector.revealed}
      <p class={['ledger', { duplicated }]}>
        {stateLedger(inspector.leftEvents, inspector.rightEvents)}
        {#if finished || duplicated}Expected: 1 entry per request.{/if}
      </p>
    {:else}
      <p>What the receiver stored is hidden, as it is from a real client.</p>
    {/if}
  </div>
  <button
    type="button"
    aria-pressed={inspector.revealed}
    onclick={() => {
      inspector.toggleReveal();
    }}
  >
    {inspector.revealed ? 'Hide receiver' : 'Reveal receiver'}
  </button>
</section>

<style>
  section {
    display: flex;
    align-items: flex-start;
    justify-content: space-between;
    gap: var(--space-4);
    min-height: 92px;
  }

  h1 {
    max-width: 52ch;
    font-size: var(--text-statement);
    font-weight: 600;
    line-height: 1.25;
    letter-spacing: -0.012em;
    text-wrap: balance;
  }

  p {
    margin-top: var(--space-1);
    color: var(--ink-muted);
    font-size: 0.9375rem;
  }

  .ledger {
    color: var(--committed);
    font-weight: 600;
  }

  .duplicated {
    color: var(--wrong);
  }

  button {
    flex: none;
    border-color: var(--ink);
    font-weight: 600;
  }

  button[aria-pressed='false'] {
    background: var(--ink);
    color: var(--surface);
  }

  @media (max-width: 640px) {
    section {
      flex-direction: column;
      gap: var(--space-3);
      min-height: 0;
    }

    h1 {
      font-size: 1.125rem;
    }
  }
</style>
