package lab

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/tahakcbg/redelivery/internal/queue"
	"github.com/tahakcbg/redelivery/internal/receiver"
	"github.com/tahakcbg/redelivery/internal/trace"
	"github.com/tahakcbg/redelivery/internal/worker"
)

const (
	MaxWorkers = 32

	batchRetryDelay = 100 * time.Millisecond
	maxUnits        = 9
	restartsPerSlot = 3
	minLease        = 100 * time.Millisecond
	maxLease        = time.Minute
)

var injectable = []trace.Fault{
	trace.CrashBeforeSend, trace.CloseBeforeWrite, trace.CloseAfterWrite, trace.CrashBeforeAck,
}

type Batch struct {
	Seed        int64         `json:"seed"`
	Jobs        int           `json:"jobs"`
	Workers     int           `json:"workers"`
	FaultRate   float64       `json:"fault_rate"`
	MaxAttempts int           `json:"max_attempts"`
	Lease       time.Duration `json:"lease"`
}

type Progress func(settled, total int)

var errStopped = errors.New("workers were stopped before they drained")

func (b Batch) Validate() error {
	switch {
	case b.Seed < 0 || b.Seed > trace.MaxInteger:
		return fmt.Errorf("seed must be between 0 and %d", int64(trace.MaxInteger))
	case b.Jobs < 1 || b.Jobs > trace.MaxJobs:
		return fmt.Errorf("jobs must be between 1 and %d", trace.MaxJobs)
	case b.Workers < 1 || b.Workers > MaxWorkers:
		return fmt.Errorf("workers must be between 1 and %d", MaxWorkers)
	case !(b.FaultRate >= 0 && b.FaultRate <= 1):
		return errors.New("fault rate must be between 0 and 1")
	case b.MaxAttempts < 1 || b.MaxAttempts > trace.MaxAttempts:
		return fmt.Errorf("max attempts must be between 1 and %d", trace.MaxAttempts)
	case b.Lease < minLease || b.Lease > maxLease:
		return fmt.Errorf("lease must be between %s and %s", minLease, maxLease)
	}
	return nil
}

func (b Batch) Workload() []trace.Job {
	random := rand.New(rand.NewPCG(uint64(b.Seed), 0))
	jobs := make([]trace.Job, b.Jobs)
	for i := range jobs {
		jobs[i] = trace.Job{ID: fmt.Sprintf("req-%05d", i+1), Units: 1 + random.Int64N(maxUnits), Fault: trace.NoFault}
		if random.Float64() < b.FaultRate {
			jobs[i].Fault = injectable[random.IntN(len(injectable))]
		}
	}
	return jobs
}

type pool struct {
	executable string
	batch      Batch
	policy     trace.Policy
	site       *site
	recorder   *recorder
	faults     map[string]trace.Fault
	progress   Progress
	settledMu  sync.Mutex
	settled    int
	draining   <-chan struct{}
	abort      <-chan struct{}
}

func (l Lab) RunBatch(ctx context.Context, batch Batch, policy trace.Policy, directory string, progress Progress) (run trace.Run, err error) {
	if err := batch.Validate(); err != nil {
		return run, err
	}
	workspace, err := openWorkspace(directory, manifest{Policy: policy, Batch: batch})
	if err != nil {
		return run, err
	}
	defer func() { err = errors.Join(err, workspace.close()) }()

	jobs := batch.Workload()
	faults := make(map[string]trace.Fault, len(jobs))
	for _, job := range jobs {
		faults[job.ID] = job.Fault
	}
	started := time.Now()
	recorder := newRecorder(wallClock{started: started})
	durable := context.WithoutCancel(ctx)
	lab, err := openSite(durable, workspace.directory, workspace.ready, receiver.Hooks{
		Observe: recorder.observe,
		Drop:    func(id string, attempt int) receiver.Drop { return dropFor(faults[id], attempt) },
	})
	if err != nil {
		return run, workspace.refuse("%w", err)
	}
	defer func() { err = errors.Join(err, lab.close(durable)) }()

	p := &pool{
		executable: l.Executable, batch: batch, policy: policy, site: lab,
		recorder: recorder, faults: faults, progress: progress, draining: ctx.Done(), abort: l.Abort,
	}
	resumed := workspace.ready
	if resumed {
		if err := p.resume(durable, jobs); err != nil {
			return run, workspace.refuse("%w", err)
		}
	} else if err := p.enqueue(durable, jobs); err != nil {
		return run, workspace.refuse("%w", err)
	} else if err := workspace.markReady(); err != nil {
		return run, err
	}
	if err := p.work(ctx); err != nil {
		return run, err
	}
	wall := recorder.clock.sinceStart()
	if err := lab.stopReceiver(durable); err != nil {
		return run, err
	}
	audited, err := lab.audit(durable, jobs)
	if err != nil {
		return run, err
	}
	run = trace.Run{
		ID: "batch." + string(policy), Policy: policy, Clock: trace.WallClock, Status: trace.Complete, Resumed: resumed,
		Workload: trace.Workload{
			Seed: batch.Seed, Jobs: batch.Jobs, Workers: batch.Workers, FaultRate: batch.FaultRate,
			MaxAttempts: batch.MaxAttempts, LeaseUS: batch.Lease.Microseconds(),
			RetryDelayUS: batchRetryDelay.Microseconds(), RequestTimeoutUS: batch.requestTimeout().Microseconds(),
		},
		WallUS: wall.Microseconds(), Jobs: audited, Events: recorder.events,
	}
	run.Summary = trace.Summarize(run)
	if run.Summary.Open > 0 {
		run.Status = trace.Interrupted
	}
	return run, nil
}

func (b Batch) requestTimeout() time.Duration { return b.Lease / 2 }

func (p *pool) resume(ctx context.Context, jobs []trace.Job) error {
	if err := errors.Join(p.site.queue.Check(ctx), p.site.ledger.Check(ctx)); err != nil {
		return err
	}
	stored, err := p.site.audit(ctx, jobs)
	if err != nil {
		return err
	}
	for _, job := range stored {
		if job.State != trace.Open {
			p.settled++
		}
	}
	return checkHistory(stored)
}

func (p *pool) enqueue(ctx context.Context, jobs []trace.Job) error {
	stored, err := p.site.queue.Jobs(ctx)
	if err != nil {
		return err
	}
	if len(stored) == 0 {
		queued := make([]queue.Job, len(jobs))
		for i, job := range jobs {
			queued[i] = queue.Job{ID: job.ID, Units: job.Units}
		}
		if err := p.site.queue.Enqueue(ctx, queued, p.batch.MaxAttempts, time.Now()); err != nil {
			return err
		}
	}
	prepared, err := p.site.audit(ctx, jobs)
	if err != nil {
		return err
	}
	for _, job := range prepared {
		if job.Attempts > 0 || job.Entries > 0 {
			return fmt.Errorf("%s ran before the workspace was ready", job.ID)
		}
		p.recorder.record(trace.Event{Kind: trace.Enqueued, Job: job.ID})
	}
	return nil
}

func (p *pool) work(ctx context.Context) error {
	workers, stop := context.WithCancelCause(context.WithoutCancel(ctx))
	defer stop(nil)
	release := context.AfterFunc(ctx, func() {
		grace := time.NewTimer(p.batch.requestTimeout() + 2*busyTimeout)
		defer grace.Stop()
		select {
		case <-workers.Done():
			return
		case <-p.abort:
		case <-grace.C:
		}
		stop(errStopped)
	})
	defer release()

	failures := make(chan error, p.batch.Workers)
	var slots sync.WaitGroup
	for slot := range p.batch.Workers {
		slots.Go(func() {
			if err := p.supervise(workers, slot+1); err != nil {
				failures <- err
				stop(err)
			}
		})
	}
	slots.Wait()
	close(failures)
	return <-failures
}

func (p *pool) supervise(ctx context.Context, slot int) error {
	failures := 0
	for generation := 1; ; generation++ {
		if p.isDraining() {
			return nil
		}
		finished, err := p.runWorker(ctx, fmt.Sprintf("worker-%d.%d", slot, generation))
		if finished {
			return nil
		}
		if cause := context.Cause(ctx); errors.Is(cause, errStopped) {
			return nil
		} else if cause != nil {
			return cause
		}
		if err != nil {
			failures++
			if failures > restartsPerSlot {
				return fmt.Errorf("worker slot %d failed %d times: %w", slot, failures, err)
			}
		}
	}
}

func (p *pool) runWorker(ctx context.Context, name string) (finished bool, err error) {
	process, err := startWorker(ctx, p.executable, worker.Config{
		Name: name, QueuePath: p.site.queuePath, ReceiverURL: p.site.receiver.URL, Policy: p.policy, Lease: p.batch.Lease,
		RetryDelay: batchRetryDelay, RequestTimeout: p.batch.requestTimeout(), BusyTimeout: busyTimeout,
	})
	if err != nil {
		return false, err
	}
	for {
		report, running, err := process.next()
		if err != nil {
			return false, errors.Join(err, process.abandon())
		}
		if !running {
			err := process.wait()
			return err == nil, err
		}
		if report.Kind != worker.Idle {
			p.recorder.report(process, report)
			p.track(report)
		}
		if report.Attempt == 1 && report.Kind == killPoint(p.faults[report.Job]) {
			if err := process.kill(); err != nil {
				return false, err
			}
			p.recorder.record(trace.Event{Kind: trace.Killed, Job: report.Job, Attempt: 1, Worker: name, Detail: "SIGKILL"})
			return false, nil
		}
		if err := process.proceed(worker.Directive{Drain: p.isDraining()}); err != nil {
			return false, errors.Join(err, process.abandon())
		}
	}
}

func (p *pool) track(report worker.Report) {
	if report.Kind == trace.Acknowledged || report.Kind == trace.Dead {
		p.settledMu.Lock()
		defer p.settledMu.Unlock()
		p.settled++
		p.progress(p.settled, p.batch.Jobs)
	}
}

func (p *pool) isDraining() bool {
	select {
	case <-p.draining:
		return true
	default:
		return false
	}
}
