package lab

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/tahakcbg/redelivery/internal/ledger"
	"github.com/tahakcbg/redelivery/internal/queue"
	"github.com/tahakcbg/redelivery/internal/receiver"
	"github.com/tahakcbg/redelivery/internal/trace"
)

const (
	busyTimeout     = 5 * time.Second
	receiverDrain   = 5 * time.Second
	queueFileName   = "queue.db"
	ledgerFileName  = "ledger.db"
	scenarioRequest = "req-042"
)

type site struct {
	queuePath string
	queue     *queue.Queue
	ledger    *ledger.Ledger
	receiver  *receiver.Server
}

func openSite(ctx context.Context, directory string, established bool) (*site, error) {
	openQueue, openLedger := queue.Create, ledger.Create
	if established {
		openQueue, openLedger = queue.Open, ledger.Open
	}
	s := &site{queuePath: filepath.Join(directory, queueFileName)}
	var err error
	if s.queue, err = openQueue(ctx, s.queuePath, busyTimeout); err != nil {
		return nil, err
	}
	if s.ledger, err = openLedger(ctx, filepath.Join(directory, ledgerFileName), busyTimeout); err != nil {
		return nil, errors.Join(err, s.queue.Close())
	}
	return s, nil
}

func (s *site) startReceiver(ctx context.Context, hooks receiver.Hooks) (err error) {
	s.receiver, err = receiver.Listen(ctx, receiver.Handler(s.ledger, hooks))
	return err
}

func (s *site) stopReceiver(ctx context.Context) error {
	if s.receiver == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), receiverDrain)
	defer cancel()
	err := s.receiver.Shutdown(ctx)
	s.receiver = nil
	return err
}

func (s *site) close(ctx context.Context) error {
	return errors.Join(s.stopReceiver(ctx), s.ledger.Close(), s.queue.Close())
}

func (s *site) enqueue(ctx context.Context, batch Batch) error {
	stored, err := s.queue.Jobs(ctx)
	if err != nil || len(stored) > 0 {
		return err
	}
	jobs := make([]queue.Job, 0, batch.Jobs)
	for _, job := range batch.Workload() {
		jobs = append(jobs, queue.Job{ID: job.ID, Units: job.Units})
	}
	return s.queue.Enqueue(ctx, jobs, batch.MaxAttempts, time.Now())
}

func (s *site) audit(ctx context.Context, expected []trace.Job) ([]trace.Job, error) {
	totals, err := s.ledger.Totals(ctx)
	if err != nil {
		return nil, err
	}
	return match(ctx, s.queue, expected, totals)
}

// verify also requires that both stores can belong to one run of the workload.
// A resumed run would add to anything it accepts here.
func (s *site) verify(ctx context.Context, workload manifest) ([]trace.Job, error) {
	batch := workload.Batch
	if err := s.queue.Check(ctx, batch.MaxAttempts, batch.Lease, batchRetryDelay); err != nil {
		return nil, err
	}
	if err := s.ledger.Check(ctx); err != nil {
		return nil, err
	}
	totals, err := s.ledger.Totals(ctx)
	if err != nil {
		return nil, err
	}
	stored, err := match(ctx, s.queue, batch.Workload(), totals)
	if err != nil {
		return nil, err
	}
	for _, job := range stored {
		if err := checkEntries(job, totals[job.ID], workload.Policy); err != nil {
			return nil, err
		}
	}
	return stored, nil
}

func match(ctx context.Context, stored *queue.Queue, expected []trace.Job, totals map[string]ledger.Total) ([]trace.Job, error) {
	statuses, err := stored.Jobs(ctx)
	if err != nil {
		return nil, err
	}
	if len(statuses) != len(expected) {
		return nil, fmt.Errorf("queue holds %d jobs, workload has %d", len(statuses), len(expected))
	}
	audited := make([]trace.Job, len(expected))
	unknown := len(totals)
	for i, job := range expected {
		status := statuses[i]
		if status.ID != job.ID || status.Units != job.Units {
			return nil, fmt.Errorf("queue holds %s with %d units where the workload has %s with %d", status.ID, status.Units, job.ID, job.Units)
		}
		job.Attempts = status.Attempts
		job.State = jobState(status.State)
		if total, found := totals[job.ID]; found {
			job.Entries, job.RecordedUnits = total.Entries, total.Units
			unknown--
		}
		audited[i] = job
	}
	if unknown > 0 {
		return nil, fmt.Errorf("ledger holds entries for %d unknown requests", unknown)
	}
	return audited, nil
}

func checkEntries(job trace.Job, total ledger.Total, policy trace.Policy) error {
	switch {
	case total.Entries > job.Attempts:
		return fmt.Errorf("the ledger holds %d entries for %s, but the queue records %d attempts", total.Entries, job.ID, job.Attempts)
	case total.Entries == 0 && job.State == trace.Done:
		return fmt.Errorf("the queue marks %s done, but the ledger has no entry for it", job.ID)
	case total.Entries == 0:
		return nil
	case total.Smallest != job.Units || total.Largest != job.Units:
		return fmt.Errorf("the ledger holds an entry for %s that is not for its %d units", job.ID, job.Units)
	case policy == trace.Keyed && total.OwnKeys != total.Entries:
		return fmt.Errorf("the ledger holds an entry for %s without its key, so a retry could record it again", job.ID)
	case policy == trace.Unkeyed && total.Keys > 0:
		return fmt.Errorf("the ledger holds an entry for %s under a key, but this workload sends none", job.ID)
	}
	return nil
}

func jobState(state queue.State) trace.JobState {
	switch state {
	case queue.Done:
		return trace.Done
	case queue.Dead:
		return trace.DeadLetter
	default:
		return trace.Open
	}
}

func dropFor(fault trace.Fault, attempt int) receiver.Drop {
	switch {
	case attempt == 1 && fault == trace.CloseBeforeWrite:
		return receiver.DropBeforeWrite
	case attempt == 1 && fault == trace.CloseAfterWrite:
		return receiver.DropAfterWrite
	default:
		return receiver.DropNone
	}
}

func killPoint(fault trace.Fault) trace.Kind {
	switch fault {
	case trace.CrashBeforeSend:
		return trace.Claimed
	case trace.CrashBeforeAck:
		return trace.Responded
	default:
		return ""
	}
}
