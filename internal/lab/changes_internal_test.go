package lab

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/tahakcbg/redelivery/internal/trace"
	"github.com/tahakcbg/redelivery/internal/worker"
)

func testPool() *pool {
	return &pool{batch: Batch{Jobs: 2}, progress: func(trace.Policy, int, int) {}}
}

func rested(t *testing.T, p *pool, seen <-chan struct{}, wait time.Duration) time.Duration {
	t.Helper()
	started := time.Now()
	p.rest(t.Context(), seen, wait)
	return time.Since(started)
}

func TestIdleWorkerRestsUntilItsJobIsDue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := testPool()
		for wait, want := range map[time.Duration]time.Duration{
			300 * time.Millisecond: 300 * time.Millisecond,
			time.Minute:            maxRest,
		} {
			if got := rested(t, p, p.changes.next(), wait); got != want {
				t.Errorf("a wait of %s took %s, want %s", wait, got, want)
			}
		}
	})
}

func TestIdleWorkerHearsOfChanges(t *testing.T) {
	tests := map[string]struct {
		reports []trace.Kind
		wakes   bool
	}{
		"a retry was scheduled":     {[]trace.Kind{trace.Released}, true},
		"the last job ended":        {[]trace.Kind{trace.Acknowledged, trace.Dead}, true},
		"another job ended":         {[]trace.Kind{trace.Acknowledged}, false},
		"another worker went ahead": {[]trace.Kind{trace.Claimed, trace.Sent}, false},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := testPool()
				seen := p.changes.next()
				for _, kind := range test.reports {
					p.track(worker.Report{Kind: kind})
				}
				want := maxRest
				if test.wakes {
					want = 0
				}
				if got := rested(t, p, seen, time.Minute); got != want {
					t.Errorf("a change before the wait: rested %s, want %s", got, want)
				}
				if got := rested(t, p, p.changes.next(), time.Minute); got != maxRest {
					t.Errorf("the same change woke a worker twice, after %s", got)
				}
			})
		})
	}
}

func TestDrainingEndsARest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		draining := make(chan struct{})
		close(draining)
		p := testPool()
		p.draining = draining
		if got := rested(t, p, p.changes.next(), time.Minute); got != 0 {
			t.Errorf("rested %s while draining", got)
		}
	})
}
