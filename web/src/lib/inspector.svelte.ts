import {
  alignEvents,
  buildComparisons,
  eventsThrough,
  failureStep,
  filterJobs,
  ledgerEntries,
  type Comparison,
  type JobFilter,
  type SideName,
} from './model';
import demoURL from '../../../examples/demo.json?url';
import { LIMITS, parseTrace, TraceError, type TraceEvent } from './trace';

const PLAY_INTERVAL_MS = 1_000;

type Status = 'loading' | 'empty' | 'ready';

export class Inspector {
  status = $state<Status>('loading');
  error = $state<string | null>(null);
  name = $state('');
  revealed = $state(false);
  playing = $state(false);
  step = $state(0);
  job = $state('');
  query = $state('');
  filter = $state<JobFilter>('all');

  comparisons = $state.raw<Comparison[]>([]);
  comparison = $state.raw<Comparison | null>(null);

  columns = $derived.by(() => {
    if (!this.comparison) return [];
    const { left, right } = this.comparison;
    return alignEvents(
      left.indexed.eventsByJob.get(this.job) ?? [],
      right?.indexed.eventsByJob.get(this.job) ?? [],
    );
  });
  lastStep = $derived(Math.max(0, this.columns.length - 1));
  leftEvents = $derived(eventsThrough(this.columns, 'left', this.step));
  rightEvents = $derived(
    this.comparison?.right ? eventsThrough(this.columns, 'right', this.step) : null,
  );
  leftEntries = $derived(
    this.comparison ? ledgerEntries(this.leftEvents, this.job, this.comparison.left.indexed) : null,
  );
  rightEntries = $derived(
    this.comparison?.right && this.rightEvents
      ? ledgerEntries(this.rightEvents, this.job, this.comparison.right.indexed)
      : undefined,
  );
  failure = $derived(failureStep(this.columns));
  sealed = $derived(!this.revealed && (this.comparison?.spoils ?? false));
  jobs = $derived(this.comparison ? filterJobs(this.comparison, this.query, this.filter) : []);

  #timer: ReturnType<typeof setInterval> | undefined;

  async loadServed(): Promise<void> {
    try {
      const source = (await fetchJSON('source.json')) as { name: string; has_trace: boolean };
      if (!source.has_trace) {
        this.status = 'empty';
        return;
      }
      const response = await fetch('trace.json');
      if (!response.ok) throw new Error(`the inspector answered ${response.status}`);
      this.open(source.name, await response.text());
    } catch (error) {
      this.#fail('Could not load the served trace', error);
    }
  }

  async openDemo(): Promise<void> {
    try {
      const response = await fetch(demoURL);
      if (!response.ok) throw new Error(`the inspector answered ${response.status}`);
      this.open('Included demo', await response.text());
    } catch (error) {
      this.#fail('Could not open the included demo', error);
    }
  }

  async openFile(file: File): Promise<void> {
    try {
      if (file.size > LIMITS.bytes) {
        throw new TraceError(`trace exceeds ${LIMITS.bytes / 1024 / 1024} MiB`);
      }
      this.open(file.name, await file.text());
    } catch (error) {
      this.#fail(`Could not open ${file.name}`, error);
    }
  }

  open(name: string, text: string): void {
    const document = parseTrace(text);
    const comparisons = buildComparisons(document);
    const [first] = comparisons;
    if (!first) throw new TraceError('invalid trace: no run can be displayed');
    this.pause();
    this.name = name;
    this.comparisons = comparisons;
    this.revealed = false;
    this.error = null;
    this.status = 'ready';
    this.compare(first.id);
  }

  compare(id: string): void {
    const next = this.comparisons.find((candidate) => candidate.id === id);
    if (!next) return;
    this.pause();
    this.comparison = next;
    this.query = '';
    this.filter = 'all';
    const jobs = next.left.indexed.run.jobs;
    this.selectJob((jobs.find((job) => job.fault !== 'none') ?? jobs[0])?.id ?? '');
  }

  selectJob(id: string): void {
    this.pause();
    this.job = id;
    this.step = this.failure ?? this.lastStep;
  }

  selectEvent(side: SideName, event: TraceEvent): void {
    this.pause();
    this.job = event.job;
    this.step = Math.max(
      0,
      this.columns.findIndex((column) => column[side]?.seq === event.seq),
    );
  }

  seek(step: number): void {
    this.pause();
    this.#moveTo(step);
  }

  title(side: SideName): string | null {
    return this.sealed ? null : (this.comparison?.[side]?.title ?? null);
  }

  toggleReveal(): void {
    this.revealed = !this.revealed;
    if (!this.revealed && this.filter === 'wrong') this.filter = 'all';
  }

  togglePlay(): void {
    if (this.playing) {
      this.pause();
      return;
    }
    if (this.step >= this.lastStep) this.#moveTo(0);
    this.playing = true;
    this.#timer = setInterval(() => {
      this.#moveTo(this.step + 1);
      if (this.step >= this.lastStep) this.pause();
    }, PLAY_INTERVAL_MS);
  }

  pause(): void {
    clearInterval(this.#timer);
    this.playing = false;
  }

  #moveTo(step: number): void {
    this.step = Math.min(this.lastStep, Math.max(0, step));
  }

  #fail(what: string, error: unknown): void {
    this.error = `${what}: ${error instanceof Error ? error.message : String(error)}.`;
    if (this.status === 'loading') this.status = 'empty';
  }
}

async function fetchJSON(path: string): Promise<unknown> {
  const response = await fetch(path);
  if (!response.ok) throw new Error(`the inspector answered ${response.status}`);
  return response.json();
}
