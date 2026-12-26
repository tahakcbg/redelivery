<script lang="ts">
  import { formatDuration } from '../lib/copy';
  import type { Comparison } from '../lib/model';
  import type { Summary } from '../lib/trace';

  const { comparison, revealed }: { comparison: Comparison; revealed: boolean } = $props();

  const runs = $derived([
    comparison.left.indexed.run,
    ...(comparison.right ? [comparison.right.indexed.run] : []),
  ]);
  const latency = (summary: Summary, value: number) =>
    summary.latency_samples > 0 ? formatDuration(value) : 'not measured';
  const rows: [string, (summary: Summary) => string][] = [
    ['Jobs per second', (summary) => summary.jobs_per_second.toFixed(1)],
    ['Retries', (summary) => String(summary.retries)],
    ['Claim to ack, p50', (summary) => latency(summary, summary.latency_p50_us)],
    ['Claim to ack, p95', (summary) => latency(summary, summary.latency_p95_us)],
    ['Queue lock wait', (summary) => formatDuration(summary.queue_lock_wait_us)],
    ['Stale results', (summary) => String(summary.stale_acks)],
    ['Dead-lettered', (summary) => String(summary.dead)],
    ['Still open', (summary) => String(summary.open)],
  ];
  const ledgerRows: [string, (summary: Summary) => number][] = [
    ['Missing records', (summary) => summary.missing_jobs],
    ['Duplicated requests', (summary) => summary.duplicated_jobs],
    ['Wrong units', (summary) => summary.wrong_unit_jobs],
  ];
</script>

<table>
  <caption>Batch results</caption>
  <thead>
    <tr>
      <td></td>
      {#each runs as run, index (run.id)}<th scope="col">{index === 0 ? 'A' : 'B'}</th>{/each}
    </tr>
  </thead>
  <tbody>
    <tr>
      <th scope="row">Wall time</th>
      {#each runs as run (run.id)}<td>{formatDuration(run.wall_us)}</td>{/each}
    </tr>
    {#each rows as [label, value] (label)}
      <tr>
        <th scope="row">{label}</th>
        {#each runs as run (run.id)}<td>{value(run.summary)}</td>{/each}
      </tr>
    {/each}
    {#each ledgerRows as [label, value] (label)}
      <tr>
        <th scope="row">{label}</th>
        {#each runs as run (run.id)}
          <td class={{ wrong: revealed && value(run.summary) > 0 }}>
            {revealed ? value(run.summary) : 'hidden'}
          </td>
        {/each}
      </tr>
    {/each}
  </tbody>
</table>
{#if runs.some((run) => run.status === 'interrupted')}
  <p>At least one run was interrupted, so its counts are partial.</p>
{/if}
{#if runs.some((run) => run.resumed)}
  <p>A run resumed from disk. Its events and timings cover only the last session.</p>
{/if}

<style>
  table {
    width: 100%;
    border-collapse: collapse;
  }

  caption {
    padding-bottom: var(--space-1);
    font-size: var(--text-strong);
    font-weight: 600;
    text-align: left;
  }

  th,
  td {
    padding: 3px 0;
    border-bottom: 1px solid var(--line);
    font-weight: 400;
    text-align: right;
  }

  th[scope='row'] {
    color: var(--ink-muted);
    text-align: left;
  }

  .wrong {
    color: var(--wrong);
    font-weight: 700;
  }

  p {
    margin-top: var(--space-2);
    color: var(--ambiguous);
  }
</style>
