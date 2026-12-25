<script lang="ts">
  import type { Inspector } from '../lib/inspector.svelte';

  const { inspector }: { inspector: Inspector } = $props();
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
  <input
    type="range"
    min="0"
    max={inspector.lastStep}
    value={inspector.step}
    aria-label="Step"
    aria-valuetext="Step {inspector.step + 1} of {inspector.columns.length}"
    oninput={(event) => {
      inspector.seek(event.currentTarget.valueAsNumber);
    }}
  />
  <output>{inspector.step + 1} of {inspector.columns.length}</output>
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
      position: sticky;
      bottom: 0;
      z-index: 2;
      margin-inline: calc(-1 * var(--space-3));
      padding: var(--space-2) var(--space-3);
      border-top: 1px solid var(--ink);
      background: var(--canvas);
    }

    output {
      min-width: 0;
    }
  }
</style>
