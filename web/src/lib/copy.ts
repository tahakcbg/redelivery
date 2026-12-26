import { LANE_BY_KIND, type Kind, type TraceEvent } from './trace';
import { lastObservable, observable, type Column } from './model';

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
      'The queue will not retry. The receiver may still hold an entry from one of the attempts.',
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
  if (!event) return 'no step so far';
  switch (event.kind) {
    case 'enqueued':
      return 'a job waiting in the queue';
    case 'claimed':
      return event.attempt === 1
        ? 'a claimed job, nothing sent'
        : `a job claimed for attempt ${event.attempt}`;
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
  if (first !== second) return `Run A shows ${first}. Run B shows ${second}.`;
  if (observedHistory(left) === observedHistory(right))
    return `Both runs look the same from the worker side: ${first}.`;
  const shared =
    SHARED_STATES[lastObservable(left)?.kind ?? 'enqueued'] ?? `Both runs show ${first}`;
  const [reply, other] = [lastReply(left), lastReply(right)];
  const differed = reply !== null && other !== null && reply !== other;
  return `${shared}${differed ? ', after different responses' : ''}.`;
}

const SHARED_STATES: Partial<Record<Kind, string>> = {
  claimed: 'Both jobs are claimed',
  released: 'Both jobs are waiting for a retry',
  acknowledged: 'Both jobs were acknowledged',
  ack_rejected: 'Both late results were rejected',
  dead: 'Both jobs were dead-lettered',
};

function observedHistory(events: TraceEvent[]): string {
  return JSON.stringify(
    observable(events).map(({ kind, attempt, outcome, detail }) => [
      kind,
      attempt,
      outcome,
      detail,
    ]),
  );
}

function lastReply(events: TraceEvent[]): string | null {
  const reply = events.findLast(({ kind }) => kind === 'responded');
  return reply ? `${reply.outcome} ${reply.detail}` : null;
}

export function stateLedger(left: number | null, right?: number | null): string {
  const first = countEntries(left);
  if (right === undefined) return `The ledger holds ${first}.`;
  const second = countEntries(right);
  if (first === second) return `Each ledger holds ${first}.`;
  return `Ledger A holds ${first}. Ledger B holds ${second}.`;
}

export interface StepCopy {
  title: string;
  meanings: string[];
}

// Runs share a column when they reach the same step, but one receiver can write
// an entry where the other only recognizes the key.
export function describeStep(
  { left, right }: Column,
  paired: boolean,
  revealed: boolean,
): StepCopy {
  const event = left ?? right;
  if (!event) return { title: '', meanings: [] };
  if (!revealed && LANE_BY_KIND[event.kind] === 'receiver') {
    return {
      title: 'Hidden receiver step',
      meanings: ['Something happened at the receiver. Reveal it to see what.'],
    };
  }
  const first = EVENT_COPY[event.kind];
  if (left && right && left.kind !== right.kind) {
    const second = EVENT_COPY[right.kind];
    return {
      title: `${first.title} in A, ${lowerFirst(second.title)} in B`,
      meanings: [`A: ${first.meaning}`, `B: ${second.meaning}`],
    };
  }
  const only = paired && !(left && right) ? ` in ${left ? 'A' : 'B'} only` : '';
  return { title: first.title + only, meanings: [first.meaning] };
}

const lowerFirst = (text: string) => text.charAt(0).toLowerCase() + text.slice(1);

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
