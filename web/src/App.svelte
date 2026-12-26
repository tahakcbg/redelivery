<script lang="ts">
  import { onMount } from 'svelte';
  import Detail from './components/Detail.svelte';
  import EventLog from './components/EventLog.svelte';
  import JobList from './components/JobList.svelte';
  import OpenTrace from './components/OpenTrace.svelte';
  import Overview from './components/Overview.svelte';
  import Results from './components/Results.svelte';
  import Statement from './components/Statement.svelte';
  import Timeline from './components/Timeline.svelte';
  import Toolbar from './components/Toolbar.svelte';
  import Transport from './components/Transport.svelte';
  import { Inspector } from './lib/inspector.svelte';

  const inspector = new Inspector();
  const isBatch = $derived(inspector.comparison?.left.indexed.run.clock === 'wall');

  onMount(() => {
    void inspector.loadServed();
    return () => {
      inspector.pause();
    };
  });

  function handleKey(event: KeyboardEvent) {
    const target = event.target;
    if (inspector.status !== 'ready' || event.ctrlKey || event.metaKey || event.altKey) return;
    if (target instanceof HTMLInputElement || target instanceof HTMLSelectElement) return;
    const actions: Record<string, () => void> = {
      ArrowLeft: () => {
        inspector.seek(inspector.step - 1);
      },
      ArrowRight: () => {
        inspector.seek(inspector.step + 1);
      },
      Home: () => {
        inspector.seek(0);
      },
      End: () => {
        inspector.seek(inspector.lastStep);
      },
      r: () => {
        inspector.toggleReveal();
      },
    };
    if (!(target instanceof HTMLButtonElement)) {
      actions[' '] = () => {
        inspector.togglePlay();
      };
    }
    const action = actions[event.key.length === 1 ? event.key.toLowerCase() : event.key];
    if (!action) return;
    event.preventDefault();
    action();
  }
</script>

<svelte:window onkeydown={handleKey} />

<Toolbar {inspector} />

{#if inspector.error}
  <p class="error" role="alert">{inspector.error}</p>
{/if}

{#if inspector.status === 'loading'}
  <p class="loading" role="status">Loading the trace</p>
{:else if inspector.status === 'empty'}
  <main class="empty">
    <h1>Open a trace to inspect it</h1>
    <p>
      Record one with <code>redelivery run all --trace trace.json</code>, then open the file here.
      The included demo holds every scenario, recorded with and without a key.
    </p>
    <div class="choices">
      <button
        type="button"
        onclick={() => {
          void inspector.openDemo();
        }}
      >
        Explore the included demo
      </button>
      <OpenTrace {inspector} />
    </div>
  </main>
{:else if inspector.comparison}
  <main class={{ batch: isBatch }}>
    {#if isBatch}
      <div class="overview"><Overview {inspector} comparison={inspector.comparison} /></div>
      <div class="jobs"><JobList {inspector} comparison={inspector.comparison} /></div>
    {/if}
    <div class="trace">
      <Statement {inspector} />
      <Timeline {inspector} comparison={inspector.comparison} />
      <Transport {inspector} />
    </div>
    <aside>
      <Detail {inspector} comparison={inspector.comparison} />
      {#if isBatch}
        <Results comparison={inspector.comparison} revealed={inspector.revealed} />
      {/if}
    </aside>
    <div class="log"><EventLog {inspector} comparison={inspector.comparison} {isBatch} /></div>
  </main>
{/if}

<style>
  main {
    display: grid;
    grid-template: 'trace detail' auto 'log detail' 1fr / minmax(0, 1fr) 300px;
    column-gap: var(--space-5);
    padding: var(--space-4);
  }

  main.batch {
    grid-template:
      'overview overview overview' auto
      'jobs trace detail' auto
      'jobs log detail' 1fr / 240px minmax(0, 1fr) 280px;
    column-gap: var(--space-4);
  }

  .overview {
    grid-area: overview;
    margin-bottom: var(--space-4);
  }

  .jobs {
    grid-area: jobs;
  }

  .trace {
    grid-area: trace;
    min-width: 0;
  }

  aside {
    grid-area: detail;
  }

  .log {
    grid-area: log;
    min-width: 0;
    margin-top: var(--space-5);
  }

  main.empty {
    display: block;
    max-width: 34rem;
    margin: 12vh auto 0;
  }

  .choices {
    display: flex;
    flex-wrap: wrap;
    gap: var(--space-2);
  }

  .empty p {
    margin: var(--space-2) 0 var(--space-4);
    color: var(--ink-muted);
  }

  code {
    font-family: var(--mono);
    color: var(--ink);
  }

  .loading,
  .error {
    padding: var(--space-3) var(--space-4);
  }

  .error {
    border-bottom: 1px solid var(--wrong);
    color: var(--wrong);
    overflow-wrap: anywhere;
  }

  @media (max-width: 1240px) {
    main.batch {
      grid-template:
        'overview overview' auto
        'jobs trace' auto
        'jobs detail' auto
        'jobs log' 1fr / 240px minmax(0, 1fr);
    }

    main.batch aside {
      margin-top: var(--space-4);
    }
  }

  @media (max-width: 900px) {
    main,
    main.batch {
      display: flex;
      flex-direction: column;
      gap: var(--space-4);
      padding: var(--space-3);
    }

    .overview,
    .log {
      margin: 0;
    }

    .trace {
      order: 1;
    }

    .jobs {
      order: 2;
    }

    aside {
      order: 3;
    }

    .log {
      order: 4;
    }
  }
</style>
