import type { Kind, TraceEvent } from './trace';
import { lastObservable, ledgerEntries } from './model';

interface EventCopy {
  mark: string;
  title: string;
  meaning: string;
}

export const EVENT_COPY: Record<Kind, EventCopy> = {
  enqueued: {
    mark: 'queued',
    title: 'Job queued',
    meaning: 'The queue committed one pending job to queue.db.',
  },
  claimed: {
    mark: 'claim',
    title: 'Job claimed',
    meaning: 'A worker holds a time-limited lease with a token unique to this attempt.',
  },
  lease_expired: {
    mark: 'expired',
    title: 'Lease expired',
    meaning:
      'The queue may hand the job to another worker. It cannot recall a request already sent.',
  },
  acknowledged: {
    mark: 'ack',
    title: 'Job acknowledged',
    meaning: 'The queue matched the token and the lease, then marked the job done.',
  },
  ack_rejected: {
    mark: 'stale',
    title: 'Stale result rejected',
    meaning: 'The lease had expired or the job was claimed again, so the queue refused the result.',
  },
  released: {
    mark: 'retry',
    title: 'Retry scheduled',
    meaning:
      'Without a clear answer, the worker gave the job back. The next attempt repeats the request.',
  },
  dead: {
    mark: 'dead',
    title: 'Job dead-lettered',
    meaning:
      'The queue will not retry. The receiver may still hold an entry from an earlier attempt.',
  },
  sent: {
    mark: 'send',
    title: 'Request sent',
    meaning: 'The worker starts one HTTP POST on a new connection.',
  },
  responded: {
    mark: 'response',
    title: 'Response received',
    meaning:
      'The worker acknowledges the job only if the reply says whether the entry was recorded. The queue knows nothing yet.',
  },
  request_failed: {
    mark: 'no answer',
    title: 'No response',
    meaning:
      'The worker cannot tell whether the receiver wrote anything before the request failed.',
  },
  paused: {
    mark: 'paused',
    title: 'Worker paused',
    meaning: 'The worker stalls after the response while its lease keeps running.',
  },
  resumed: {
    mark: 'resumed',
    title: 'Worker resumed',
    meaning: 'The worker continues with a claim that is no longer current.',
  },
  killed: {
    mark: 'killed',
    title: 'Worker killed',
    meaning: 'SIGKILL ended the process. Whatever it learned is gone.',
  },
  received: {
    mark: 'receive',
    title: 'Request received',
    meaning: 'The receiver read the whole request body. This attempt has written nothing yet.',
  },
  recorded: {
    mark: 'write',
    title: 'Entry written',
    meaning: 'The receiver committed a new entry to ledger.db.',
  },
  deduplicated: {
    mark: 'same key',
    title: 'Key already recorded',
    meaning: 'The unique key matched an earlier entry with the same payload, so nothing was added.',
  },
  refused: {
    mark: 'refuse',
    title: 'Request refused',
    meaning: 'The receiver returned an error status and wrote nothing.',
  },
  replied: {
    mark: 'reply',
    title: 'Response started',
    meaning: 'The receiver committed first, then began its response.',
  },
  connection_closed: {
    mark: 'close',
    title: 'Connection closed',
    meaning: 'The receiver closed the socket without a response.',
  },
};

export function describeObservation(events: TraceEvent[]): string {
  const event = lastObservable(events);
  if (!event) return 'nothing yet';
  switch (event.kind) {
    case 'enqueued':
      return 'a job waiting in the queue';
    case 'claimed':
      return 'a claimed job, nothing sent';
    case 'sent':
      return 'a request without an answer yet';
    case 'responded':
      return event.detail ? `status ${event.outcome}, ${event.detail}` : `status ${event.outcome}`;
    case 'request_failed':
      return event.detail;
    case 'released':
      return 'a scheduled retry';
    case 'lease_expired':
      return 'an expired lease';
    case 'killed':
      return 'a killed worker';
    case 'paused':
      return 'a stalled worker';
    case 'resumed':
      return 'a worker with a lost lease';
    case 'acknowledged':
      return 'an acknowledged job';
    case 'ack_rejected':
      return 'a rejected stale result';
    default:
      return 'a dead-lettered job';
  }
}

export function stateObservation(left: TraceEvent[], right: TraceEvent[] | null): string {
  const first = describeObservation(left);
  if (!right) return `The worker side shows ${first}.`;
  const second = describeObservation(right);
  if (first === second) return `Both runs look the same from the worker side: ${first}.`;
  return `Run A shows ${first}. Run B shows ${second}.`;
}

export function stateLedger(left: TraceEvent[], right: TraceEvent[] | null): string {
  const first = countEntries(ledgerEntries(left));
  if (!right) return `The ledger holds ${first}.`;
  const second = countEntries(ledgerEntries(right));
  if (first === second) return `Each ledger holds ${first}.`;
  return `Ledger A holds ${first}. Ledger B holds ${second}.`;
}

export function countEntries(entries: number | null): string {
  if (entries === null) return 'an unknown number of entries';
  if (entries === 0) return 'no entry';
  return entries === 1 ? '1 entry' : `${entries} entries`;
}

export function formatDuration(microseconds: number): string {
  if (microseconds === 0) return '0 s';
  if (microseconds < 1_000) return `${microseconds} µs`;
  if (microseconds < 1_000_000) return `${trim(microseconds / 1_000)} ms`;
  return `${trim(microseconds / 1_000_000)} s`;
}

function trim(value: number): string {
  return String(Number(value.toPrecision(value >= 100 ? 4 : 3)));
}
