package lab

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/tahakcbg/redelivery/internal/queue"
	"github.com/tahakcbg/redelivery/internal/receiver"
	"github.com/tahakcbg/redelivery/internal/trace"
	"github.com/tahakcbg/redelivery/internal/worker"
)

const (
	ScenarioLease       = 2 * time.Second
	ScenarioRetryDelay  = 100 * time.Millisecond
	scenarioMaxAttempts = 3
	scenarioDeadline    = 30 * time.Second
	requestTimeout      = 5 * time.Second
)

type Lab struct {
	Executable string
	Abort      <-chan struct{}
}

type scenario struct {
	executable string
	policy     trace.Policy
	site       *site
	clock      *logicalClock
	recorder   *recorder
	started    int
}

func (l Lab) RunScenario(ctx context.Context, fault trace.Fault, policy trace.Policy) (run trace.Run, err error) {
	ctx, cancel := context.WithTimeout(ctx, scenarioDeadline)
	defer cancel()
	directory, err := os.MkdirTemp("", "redelivery-")
	if err != nil {
		return run, fmt.Errorf("create run directory: %w", err)
	}
	defer func() { err = errors.Join(err, os.RemoveAll(directory)) }()

	clock := &logicalClock{}
	recorder := newRecorder(clock)
	lab, err := openSite(ctx, directory, false)
	if err != nil {
		return run, err
	}
	defer func() { err = errors.Join(err, lab.close(ctx)) }()
	if err := lab.startReceiver(ctx, receiver.Hooks{
		Observe: recorder.observe,
		Drop:    func(_ string, attempt int) receiver.Drop { return dropFor(fault, attempt) },
	}); err != nil {
		return run, err
	}

	started := time.Now()
	job := trace.Job{ID: scenarioRequest, Units: 1, Fault: fault}
	if err := lab.queue.Enqueue(ctx, []queue.Job{{ID: job.ID, Units: job.Units}}, scenarioMaxAttempts, time.UnixMicro(0)); err != nil {
		return run, err
	}
	recorder.record(trace.Event{Kind: trace.Enqueued, Job: job.ID})
	s := &scenario{executable: l.Executable, policy: policy, site: lab, clock: clock, recorder: recorder}
	if err := s.play(ctx, fault); err != nil {
		return run, fmt.Errorf("scenario %s (%s): %w", fault, policy, err)
	}
	if err := lab.stopReceiver(ctx); err != nil {
		return run, err
	}
	jobs, err := lab.audit(ctx, []trace.Job{job})
	if err != nil {
		return run, err
	}
	run = trace.Run{
		ID: string(fault) + "." + string(policy), Policy: policy, Clock: trace.LogicalClock, Status: trace.Complete,
		Workload: trace.Workload{
			Jobs: 1, Workers: s.started, MaxAttempts: scenarioMaxAttempts, LeaseUS: ScenarioLease.Microseconds(),
			RetryDelayUS: ScenarioRetryDelay.Microseconds(), RequestTimeoutUS: requestTimeout.Microseconds(),
		},
		WallUS: time.Since(started).Microseconds(), Jobs: jobs, Events: recorder.events,
	}
	run.Summary = trace.Summarize(run)
	return run, nil
}

func (s *scenario) play(ctx context.Context, fault trace.Fault) error {
	if fault == trace.Overlap {
		return s.overlap(ctx)
	}
	if err := s.attempt(ctx, killPoint(fault)); err != nil {
		return err
	}
	for {
		next, open, err := s.site.queue.NextAvailable(ctx)
		if err != nil || !open {
			return err
		}
		if err := s.advance(ctx, next); err != nil {
			return err
		}
		if err := s.attempt(ctx, ""); err != nil {
			return err
		}
	}
}

func (s *scenario) attempt(ctx context.Context, killAt trace.Kind) error {
	p, err := s.start(ctx)
	if err != nil {
		return err
	}
	held, err := s.drive(p, killAt)
	if err != nil {
		return errors.Join(err, p.abandon())
	}
	if held == nil {
		return p.wait()
	}
	if err := p.kill(); err != nil {
		return err
	}
	s.recorder.record(trace.Event{Kind: trace.Killed, Job: held.Job, Attempt: held.Attempt, Worker: p.name, Detail: "SIGKILL"})
	return nil
}

func (s *scenario) overlap(ctx context.Context) error {
	slow, err := s.start(ctx)
	if err != nil {
		return err
	}
	held, err := s.drive(slow, trace.Responded)
	if err != nil {
		return errors.Join(err, slow.abandon())
	}
	if held == nil {
		return errors.Join(errors.New("slow worker finished before it could be paused"), slow.wait())
	}
	if err := s.overtake(ctx, slow, held); err != nil {
		return errors.Join(err, slow.abandon())
	}
	return slow.wait()
}

func (s *scenario) overtake(ctx context.Context, slow *process, held *worker.Report) error {
	pause := trace.Event{Kind: trace.Paused, Job: held.Job, Attempt: held.Attempt, Worker: slow.name}
	s.recorder.record(pause)
	next, _, err := s.site.queue.NextAvailable(ctx)
	if err != nil {
		return err
	}
	if err := s.advance(ctx, next); err != nil {
		return err
	}
	if err := s.attempt(ctx, ""); err != nil {
		return err
	}
	pause.Kind = trace.Resumed
	s.recorder.record(pause)
	if err := slow.proceed(s.directive()); err != nil {
		return err
	}
	_, err = s.drive(slow, "")
	return err
}

func (s *scenario) advance(ctx context.Context, next time.Time) error {
	jobs, err := s.site.queue.Jobs(ctx)
	if err != nil {
		return err
	}
	s.clock.elapsed = time.Duration(next.UnixMicro()) * time.Microsecond
	for _, job := range jobs {
		if job.State == queue.Leased {
			s.recorder.record(trace.Event{Kind: trace.LeaseExpired, Job: job.ID, Attempt: job.Attempts})
		}
	}
	return nil
}

func (s *scenario) start(ctx context.Context) (*process, error) {
	s.started++
	return startWorker(ctx, s.executable, worker.Config{
		Name: fmt.Sprintf("worker-%d", s.started), QueuePath: s.site.queuePath, ReceiverURL: s.site.receiver.URL,
		Policy: s.policy, Lease: ScenarioLease, RetryDelay: ScenarioRetryDelay, RequestTimeout: requestTimeout,
		BusyTimeout: busyTimeout, LogicalNowUS: s.clock.microseconds(),
	})
}

func (s *scenario) drive(p *process, holdAt trace.Kind) (held *worker.Report, err error) {
	for {
		report, running, err := p.next()
		if err != nil || !running {
			return nil, err
		}
		s.recorder.report(p, report)
		if report.Kind == holdAt {
			return &report, nil
		}
		if err := p.proceed(s.directive()); err != nil {
			return nil, err
		}
	}
}

func (s *scenario) directive() worker.Directive {
	return worker.Directive{LogicalNowUS: s.clock.microseconds()}
}
