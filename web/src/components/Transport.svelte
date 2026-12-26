<script lang="ts">
  import type { Inspector } from '../lib/inspector.svelte';

  const { inspector }: { inspector: Inspector } = $props();
  const position = $derived(
    `${Math.min(inspector.step + 1, inspector.columns.length)} of ${inspector.columns.length}`,
  );
</script>

<div role="group" aria-label="Playback">
  <button
    class="play"
    type="button"
    onclick={() => {
      inspector.togglePlay();
    }}
  >
    {inspector.playing ? 'Pause' : 'Play'}
  </button>
  <button
    type="button"
    disabled={inspector.step === 0}
    onclick={() => {
      inspector.seek(inspector.step - 1);
    }}
  >
    Back
  </button>
  <button
    type="button"
    disabled={inspector.step === inspector.lastStep}
    onclick={() => {
      inspector.seek(inspector.step + 1);
    }}
  >
    Next
  </button>
  {#if inspector.failure !== null}
    <button
      class="failure"
      type="button"
      disabled={inspector.step === inspector.failure}
      onclick={() => {
        inspector.seek(inspector.failure ?? 0);
      }}
    >
      Jump to failure
    </button>
  {/if}
  <input
    type="range"
    min="0"
    max={inspector.lastStep}
    value={inspector.step}
    aria-label="Step"
    aria-valuetext="Step {position}"
    oninput={(event) => {
      inspector.seek(event.currentTarget.valueAsNumber);
    }}
  />
  <output>{position}</output>
</div>

<style>
  div {
    display: flex;
    align-items: center;
    gap: var(--space-2);
    margin-top: var(--space-3);
  }

  .play {
    min-width: 72px;
  }

  input {
    flex: 1;
    min-width: 40px;
    margin: 0 var(--space-2);
    accent-color: var(--ink);
  }

  output {
    min-width: 5.5em;
    text-align: right;
    white-space: nowrap;
  }

  @media (max-width: 640px) {
    div {
      flex-wrap: wrap;
      position: sticky;
      bottom: 0;
      z-index: 2;
      margin-inline: calc(-1 * var(--space-3));
      padding: var(--space-2) var(--space-3);
      border-top: 1px solid var(--ink);
      background: var(--canvas);
    }

    input {
      flex-basis: calc(100% - 8rem);
      order: -2;
    }

    output {
      order: -1;
      min-width: 0;
    }

    .failure {
      margin-left: auto;
    }
  }
</style>
