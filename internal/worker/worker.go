package worker

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/tahakcbg/redelivery/internal/queue"
	"github.com/tahakcbg/redelivery/internal/trace"
)

const (
	idlePoll        = 25 * time.Millisecond
	settleTimeout   = 10 * time.Second
	Idle            = trace.Kind("idle")
	maxMessageBytes = 4 << 10
)

type Config struct {
	Name           string        `json:"name"`
	QueuePath      string        `json:"queue_path"`
	ReceiverURL    string        `json:"receiver_url"`
	Policy         trace.Policy  `json:"policy"`
	Lease          time.Duration `json:"lease"`
	RetryDelay     time.Duration `json:"retry_delay"`
	RequestTimeout time.Duration `json:"request_timeout"`
	BusyTimeout    time.Duration `json:"busy_timeout"`
	LogicalNowUS   *int64        `json:"logical_now_us,omitempty"`
}

type Report struct {
	Kind       trace.Kind `json:"kind"`
	Job        string     `json:"job,omitempty"`
	Attempt    int        `json:"attempt,omitempty"`
	Outcome    string     `json:"outcome,omitempty"`
	Detail     string     `json:"detail,omitempty"`
	LockWaitUS int64      `json:"lock_wait_us,omitempty"`
}

type Directive struct {
	Drain        bool   `json:"drain,omitempty"`
	LogicalNowUS *int64 `json:"logical_now_us,omitempty"`
}

type worker struct {
	config     Config
	queue      *queue.Queue
	client     *client
	directives *json.Decoder
	reports    *json.Encoder
	draining   bool
}

func Run(ctx context.Context, in io.Reader, out io.Writer) (err error) {
	directives := json.NewDecoder(bufio.NewReaderSize(in, maxMessageBytes))
	var config Config
	if err := directives.Decode(&config); err != nil {
		return fmt.Errorf("read worker configuration: %w", err)
	}
	q, err := queue.Open(ctx, config.QueuePath, config.BusyTimeout)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, q.Close()) }()
	w := &worker{
		config:     config,
		queue:      q,
		client:     newClient(config.ReceiverURL, config.RequestTimeout),
		directives: directives,
		reports:    json.NewEncoder(out),
	}
	if config.LogicalNowUS != nil {
		return w.runOnce(ctx)
	}
	return w.runUntilDrained(ctx)
}

func (w *worker) runOnce(ctx context.Context) error {
	claim, found, err := w.queue.Claim(ctx, w.config.Name, w.now, w.config.Lease)
	if err != nil {
		return err
	}
	if !found {
		return errors.New("no claimable job")
	}
	return w.process(ctx, claim)
}

func (w *worker) runUntilDrained(ctx context.Context) error {
	for !w.draining {
		claim, found, err := w.queue.Claim(ctx, w.config.Name, w.now, w.config.Lease)
		if err != nil {
			return err
		}
		if found {
			if err := w.process(ctx, claim); err != nil {
				return err
			}
			continue
		}
		open, err := w.waitForWork(ctx)
		if err != nil {
			return err
		}
		if !open {
			return nil
		}
	}
	return nil
}

func (w *worker) waitForWork(ctx context.Context) (open bool, err error) {
	for waited := false; !w.draining; waited = true {
		next, open, err := w.queue.NextAvailable(ctx)
		if err != nil || !open {
			return false, err
		}
		wait := next.Sub(w.now())
		if wait <= 0 && waited {
			return true, nil
		}
		if wait <= 0 {
			return true, w.reap(ctx)
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(min(wait, idlePoll)):
		}
		if err := w.report(Report{Kind: Idle}); err != nil {
			return false, err
		}
	}
	return true, nil
}

func (w *worker) reap(ctx context.Context) error {
	exhausted, err := w.queue.ReapExhausted(ctx, w.now)
	if err != nil {
		return err
	}
	for _, claim := range exhausted {
		if err := w.reportQueue(claim, trace.Dead, "attempts exhausted"); err != nil {
			return err
		}
	}
	return nil
}

func (w *worker) process(ctx context.Context, claim queue.Claim) error {
	if err := w.reportQueue(claim, trace.Claimed, ""); err != nil {
		return err
	}
	if err := w.report(Report{Kind: trace.Sent, Job: claim.ID, Attempt: claim.Attempt}); err != nil {
		return err
	}
	response := w.client.post(ctx, claim, w.config.Policy)
	kind := trace.RequestFailed
	if response.answered {
		kind = trace.Responded
	}
	if err := w.report(Report{
		Kind: kind, Job: claim.ID, Attempt: claim.Attempt, Outcome: response.outcome, Detail: response.detail,
	}); err != nil {
		return err
	}
	return w.settle(ctx, claim, response)
}

func (w *worker) settle(ctx context.Context, claim queue.Claim, response response) error {
	ctx, cancel := context.WithTimeout(ctx, settleTimeout)
	defer cancel()
	kind, detail := trace.Acknowledged, ""
	var err error
	switch response.verdict {
	case accepted:
		err = w.queue.Acknowledge(ctx, claim, w.now)
	case refused:
		kind, detail = trace.Dead, "receiver refused the request"
		err = w.queue.Reject(ctx, claim, w.now)
	case unknown:
		var state queue.State
		state, err = w.queue.Release(ctx, claim, w.now, w.config.RetryDelay)
		kind, detail = trace.Released, "retry scheduled"
		if state == queue.Dead {
			kind, detail = trace.Dead, "attempts exhausted"
		}
	}
	if errors.Is(err, queue.ErrStaleClaim) {
		kind, detail = trace.AckRejected, "claim is no longer current"
		err = nil
	}
	if err != nil {
		return err
	}
	return w.reportQueue(claim, kind, detail)
}

func (w *worker) reportQueue(claim queue.Claim, kind trace.Kind, detail string) error {
	return w.report(Report{
		Kind: kind, Job: claim.ID, Attempt: claim.Attempt, Detail: detail,
		LockWaitUS: w.queue.TakeLockWait().Microseconds(),
	})
}

func (w *worker) report(report Report) error {
	if err := w.reports.Encode(report); err != nil {
		return fmt.Errorf("report %s: %w", report.Kind, err)
	}
	var directive Directive
	if err := w.directives.Decode(&directive); err != nil {
		return fmt.Errorf("coordinator stopped responding after %s: %w", report.Kind, err)
	}
	w.draining = w.draining || directive.Drain
	if directive.LogicalNowUS != nil {
		w.config.LogicalNowUS = directive.LogicalNowUS
	}
	return nil
}

func (w *worker) now() time.Time {
	if w.config.LogicalNowUS != nil {
		return time.UnixMicro(*w.config.LogicalNowUS)
	}
	return time.Now()
}
