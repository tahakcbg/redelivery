package lab

import (
	"sync"
	"time"

	"github.com/tahakcbg/redelivery/internal/receiver"
	"github.com/tahakcbg/redelivery/internal/trace"
)

type clock interface {
	sinceStart() time.Duration
}

type wallClock struct{ started time.Time }

func (c wallClock) sinceStart() time.Duration { return time.Since(c.started) }

type logicalClock struct{ elapsed time.Duration }

func (c *logicalClock) sinceStart() time.Duration { return c.elapsed }

func (c *logicalClock) microseconds() *int64 {
	now := c.elapsed.Microseconds()
	return &now
}

type recorder struct {
	clock  clock
	mu     sync.Mutex
	events []trace.Event
}

func newRecorder(clock clock) *recorder {
	return &recorder{clock: clock, events: []trace.Event{}}
}

func (r *recorder) record(event trace.Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	event.Seq = len(r.events) + 1
	event.AtUS = r.clock.sinceStart().Microseconds()
	r.events = append(r.events, event)
}

func (r *recorder) observe(observation receiver.Observation) {
	r.record(trace.Event{
		Kind: observation.Kind, Job: observation.RequestID, Attempt: observation.Attempt,
		Entries: observation.Entries, Outcome: observation.Outcome,
	})
}
