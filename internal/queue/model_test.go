package queue_test

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/tahakcbg/redelivery/internal/queue"
)

type modelJob struct {
	state       queue.State
	attempts    int
	availableAt time.Time
	token       string
}

type model struct {
	maxAttempts int
	jobs        []modelJob
}

func (m *model) nextClaimable(now time.Time) int {
	best := -1
	for i, job := range m.jobs {
		open := job.state == queue.Pending || job.state == queue.Leased
		if !open || job.attempts == m.maxAttempts || job.availableAt.After(now) {
			continue
		}
		if best < 0 || job.availableAt.Before(m.jobs[best].availableAt) {
			best = i
		}
	}
	return best
}

func (m *model) holds(claim queue.Claim, index int, now time.Time) bool {
	job := m.jobs[index]
	return job.state == queue.Leased && job.token == claim.Token && job.availableAt.After(now)
}

func FuzzQueueMatchesModel(f *testing.F) {
	f.Add([]byte{0, 0, 1, 5, 2, 0, 3, 5, 0, 4})
	f.Add([]byte{0, 5, 5, 0, 1, 5, 5, 0, 4, 5, 5, 4})
	f.Add([]byte{0, 0, 0, 18, 10, 2, 5, 0, 8, 5, 5, 5, 4, 0})
	f.Fuzz(func(t *testing.T, operations []byte) {
		if len(operations) > 64 {
			t.Skip()
		}
		reference := model{maxAttempts: 3, jobs: make([]modelJob, 3)}
		ids := make([]string, len(reference.jobs))
		index := make(map[string]int)
		for i := range reference.jobs {
			ids[i] = fmt.Sprintf("job-%d", i)
			index[ids[i]] = i
			reference.jobs[i] = modelJob{state: queue.Pending, availableAt: epoch}
		}
		q := fresh(t, reference.maxAttempts, ids...)
		now := epoch
		var claims []queue.Claim

		for _, operation := range operations {
			argument := int(operation / 6)
			var claim queue.Claim
			if len(claims) > 0 {
				claim = claims[argument%len(claims)]
			}
			switch operation % 6 {
			case 0:
				expected := reference.nextClaimable(now)
				got, found, err := q.Claim(t.Context(), "worker", at(now), lease)
				if err != nil {
					t.Fatal(err)
				}
				if found != (expected >= 0) || found && got.ID != ids[expected] {
					t.Fatalf("claimed %q (%t), model expected job %d", got.ID, found, expected)
				}
				if found {
					job := &reference.jobs[expected]
					job.state, job.token, job.availableAt = queue.Leased, got.Token, now.Add(lease)
					job.attempts++
					claims = append(claims, got)
				}
			case 1, 2, 3:
				if claim.Token == "" {
					continue
				}
				job := &reference.jobs[index[claim.ID]]
				held := reference.holds(claim, index[claim.ID], now)
				state, availableAt := queue.Done, now
				var err error
				switch operation % 6 {
				case 1:
					err = q.Acknowledge(t.Context(), claim, at(now))
				case 2:
					state = queue.Dead
					err = q.Reject(t.Context(), claim, at(now))
				case 3:
					const delay = 100 * time.Millisecond
					availableAt = now.Add(delay)
					state = queue.Pending
					if claim.Attempt == reference.maxAttempts {
						state = queue.Dead
					}
					_, err = q.Release(t.Context(), claim, at(now), delay)
				}
				if held && err != nil || !held && !errors.Is(err, queue.ErrStaleClaim) {
					t.Fatalf("settling attempt %d of %s: %v, model holds claim: %t", claim.Attempt, claim.ID, err, held)
				}
				if held {
					job.state, job.token, job.availableAt = state, "", availableAt
				}
			case 4:
				reaped, err := q.ReapExhausted(t.Context(), at(now))
				if err != nil {
					t.Fatal(err)
				}
				expected := 0
				for i := range reference.jobs {
					job := &reference.jobs[i]
					if job.state == queue.Leased && job.attempts == reference.maxAttempts && !job.availableAt.After(now) {
						job.state = queue.Dead
						expected++
					}
				}
				if len(reaped) != expected {
					t.Fatalf("reaped %d jobs, model expected %d", len(reaped), expected)
				}
			case 5:
				now = now.Add(time.Duration(argument+1) * 100 * time.Millisecond)
			}
		}

		stored, err := q.Jobs(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for i, job := range stored {
			if job.State != reference.jobs[i].state || job.Attempts != reference.jobs[i].attempts {
				t.Errorf("%s = %s/%d, model has %+v", job.ID, job.State, job.Attempts, reference.jobs[i])
			}
		}
	})
}
