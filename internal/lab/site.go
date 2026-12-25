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

func openSite(ctx context.Context, directory string, hooks receiver.Hooks) (*site, error) {
	s := &site{queuePath: filepath.Join(directory, queueFileName)}
	var err error
	if s.queue, err = queue.Open(ctx, s.queuePath, busyTimeout); err != nil {
		return nil, err
	}
	if s.ledger, err = ledger.Open(ctx, filepath.Join(directory, ledgerFileName), busyTimeout); err != nil {
		return nil, errors.Join(err, s.queue.Close())
	}
	if s.receiver, err = receiver.Listen(ctx, receiver.Handler(s.ledger, hooks)); err != nil {
		return nil, errors.Join(err, s.ledger.Close(), s.queue.Close())
	}
	return s, nil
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

func (s *site) audit(ctx context.Context, expected []trace.Job) ([]trace.Job, error) {
	statuses, err := s.queue.Jobs(ctx)
	if err != nil {
		return nil, err
	}
	totals, err := s.ledger.Totals(ctx)
	if err != nil {
		return nil, err
	}
	if len(statuses) != len(expected) {
		return nil, fmt.Errorf("queue holds %d jobs, workload has %d", len(statuses), len(expected))
	}
	audited := make([]trace.Job, len(expected))
	for i, job := range expected {
		status := statuses[i]
		if status.ID != job.ID || status.Units != job.Units {
			return nil, fmt.Errorf("queue holds %s with %d units where the workload has %s with %d", status.ID, status.Units, job.ID, job.Units)
		}
		job.Attempts = status.Attempts
		job.State = jobState(status.State)
		job.Entries = totals[job.ID].Entries
		job.RecordedUnits = totals[job.ID].Units
		delete(totals, job.ID)
		audited[i] = job
	}
	if len(totals) > 0 {
		return nil, fmt.Errorf("ledger holds entries for %d unknown requests", len(totals))
	}
	return audited, nil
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
