package queue_test

import (
	"database/sql"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/tahakcbg/redelivery/internal/queue"
	"github.com/tahakcbg/redelivery/internal/sqlite"
)

const lease = 2 * time.Second

var epoch = time.UnixMicro(0)

func at(moment time.Time) queue.Clock {
	return func() time.Time { return moment }
}

func open(t *testing.T, path string) *queue.Queue {
	t.Helper()
	q, err := queue.Create(t.Context(), path, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return q
}

func closeQueue(t *testing.T, q *queue.Queue) {
	t.Helper()
	if err := q.Close(); err != nil {
		t.Error(err)
	}
}

func fresh(t *testing.T, maxAttempts int, ids ...string) *queue.Queue {
	t.Helper()
	q := open(t, filepath.Join(t.TempDir(), "queue.db"))
	t.Cleanup(func() { closeQueue(t, q) })
	enqueue(t, q, maxAttempts, ids...)
	return q
}

func enqueue(t *testing.T, q *queue.Queue, maxAttempts int, ids ...string) {
	t.Helper()
	jobs := make([]queue.Job, len(ids))
	for i, id := range ids {
		jobs[i] = queue.Job{ID: id, Units: int64(i + 1)}
	}
	if err := q.Enqueue(t.Context(), jobs, maxAttempts, epoch); err != nil {
		t.Fatal(err)
	}
}

func mustClaim(t *testing.T, q *queue.Queue, now time.Time) queue.Claim {
	t.Helper()
	claim, found, err := q.Claim(t.Context(), "worker", at(now), lease)
	if err != nil {
		t.Fatal(err)
	}
	if !found {
		t.Fatal("no claimable job")
	}
	return claim
}

func expectNoClaim(t *testing.T, q *queue.Queue, now time.Time) {
	t.Helper()
	claim, found, err := q.Claim(t.Context(), "worker", at(now), lease)
	if err != nil {
		t.Fatal(err)
	}
	if found {
		t.Fatalf("claimed %s attempt %d, want nothing", claim.ID, claim.Attempt)
	}
}

func expectState(t *testing.T, q *queue.Queue, id string, state queue.State, attempts int) {
	t.Helper()
	jobs, err := q.Jobs(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, job := range jobs {
		if job.ID == id {
			if job.State != state || job.Attempts != attempts {
				t.Errorf("%s is %s after %d attempts, want %s after %d", id, job.State, job.Attempts, state, attempts)
			}
			return
		}
	}
	t.Errorf("job %s not found", id)
}

func TestLeaseHidesJobUntilExpiry(t *testing.T) {
	q := fresh(t, 3, "a")
	first := mustClaim(t, q, epoch)
	expectNoClaim(t, q, epoch.Add(lease-time.Microsecond))
	second := mustClaim(t, q, epoch.Add(lease))
	if second.Attempt != 2 || second.Token == first.Token {
		t.Errorf("second claim = %+v after %+v, want attempt 2 with a new token", second, first)
	}
}

func TestSettlingRequiresCurrentUnexpiredClaim(t *testing.T) {
	settle := map[string]func(*queue.Queue, queue.Claim, time.Time) error{
		"acknowledge": func(q *queue.Queue, claim queue.Claim, now time.Time) error {
			return q.Acknowledge(t.Context(), claim, at(now))
		},
		"reject": func(q *queue.Queue, claim queue.Claim, now time.Time) error {
			return q.Reject(t.Context(), claim, at(now))
		},
		"release": func(q *queue.Queue, claim queue.Claim, now time.Time) error {
			_, err := q.Release(t.Context(), claim, at(now), 0)
			return err
		},
	}
	for name, action := range settle {
		t.Run(name, func(t *testing.T) {
			q := fresh(t, 3, "a")
			stale := mustClaim(t, q, epoch)
			if err := action(q, stale, epoch.Add(lease)); !errors.Is(err, queue.ErrStaleClaim) {
				t.Errorf("at expiry: %v, want ErrStaleClaim", err)
			}
			current := mustClaim(t, q, epoch.Add(lease))
			if err := action(q, stale, epoch.Add(lease)); !errors.Is(err, queue.ErrStaleClaim) {
				t.Errorf("after reclaim: %v, want ErrStaleClaim", err)
			}
			if err := action(q, current, epoch.Add(lease)); err != nil {
				t.Errorf("current claim: %v", err)
			}
			if err := action(q, current, epoch.Add(lease)); !errors.Is(err, queue.ErrStaleClaim) {
				t.Errorf("second settlement: %v, want ErrStaleClaim", err)
			}
		})
	}
}

func TestReleaseDelaysRetryAndExhaustsAttempts(t *testing.T) {
	q := fresh(t, 2, "a")
	const delay = 100 * time.Millisecond
	retryAt := epoch.Add(delay)
	state, err := q.Release(t.Context(), mustClaim(t, q, epoch), at(epoch), delay)
	if err != nil || state != queue.Pending {
		t.Fatalf("release = %s, %v, want pending", state, err)
	}
	expectNoClaim(t, q, retryAt.Add(-time.Microsecond))
	state, err = q.Release(t.Context(), mustClaim(t, q, retryAt), at(retryAt), delay)
	if err != nil || state != queue.Dead {
		t.Fatalf("release = %s, %v, want dead", state, err)
	}
	expectNoClaim(t, q, retryAt.Add(lease))
	expectState(t, q, "a", queue.Dead, 2)
}

func TestReapBuriesOnlyExpiredFinalAttempts(t *testing.T) {
	q := fresh(t, 1, "a", "b")
	mustClaim(t, q, epoch)
	mustClaim(t, q, epoch.Add(time.Second))
	reaped, err := q.ReapExhausted(t.Context(), at(epoch.Add(lease)))
	if err != nil {
		t.Fatal(err)
	}
	if len(reaped) != 1 || reaped[0].ID != "a" || reaped[0].Attempt != 1 {
		t.Errorf("reaped %+v, want attempt 1 of a", reaped)
	}
	expectState(t, q, "a", queue.Dead, 1)
	expectState(t, q, "b", queue.Leased, 1)
}

func TestNextAvailableTracksOpenJobs(t *testing.T) {
	q := fresh(t, 2, "a")
	claim := mustClaim(t, q, epoch)
	next, open, err := q.NextAvailable(t.Context())
	if err != nil || !open || !next.Equal(epoch.Add(lease)) {
		t.Errorf("next = %s, %t, %v, want lease expiry", next, open, err)
	}
	if err := q.Acknowledge(t.Context(), claim, at(epoch)); err != nil {
		t.Fatal(err)
	}
	if _, open, err := q.NextAvailable(t.Context()); err != nil || open {
		t.Errorf("open = %t, %v, want a drained queue", open, err)
	}
}

func TestEnqueueIsAllOrNothing(t *testing.T) {
	q := fresh(t, 2, "a")
	err := q.Enqueue(t.Context(), []queue.Job{{ID: "b", Units: 1}, {ID: "a", Units: 1}}, 2, epoch)
	if err == nil {
		t.Fatal("duplicate job was accepted")
	}
	jobs, err := q.Jobs(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 {
		t.Errorf("%d jobs stored, want the original one", len(jobs))
	}
}

func TestReopenKeepsPendingWorkAndClaims(t *testing.T) {
	path := filepath.Join(t.TempDir(), "queue.db")
	q := open(t, path)
	enqueue(t, q, 3, "a", "b")
	before := mustClaim(t, q, epoch)
	closeQueue(t, q)

	q = open(t, path)
	defer closeQueue(t, q)
	if claim := mustClaim(t, q, epoch); claim.ID != "b" {
		t.Errorf("claimed %s, want the pending job b", claim.ID)
	}
	if err := q.Acknowledge(t.Context(), before, at(epoch.Add(time.Second))); err != nil {
		t.Errorf("claim from before the restart: %v", err)
	}
}

func TestConcurrentClaimsNeverShareAJob(t *testing.T) {
	const handles, jobs = 8, 64
	path := filepath.Join(t.TempDir(), "queue.db")
	setup := open(t, path)
	ids := make([]string, jobs)
	for i := range ids {
		ids[i] = string(rune('A'+i/8)) + string(rune('a'+i%8))
	}
	enqueue(t, setup, 1, ids...)
	closeQueue(t, setup)

	start := make(chan struct{})
	claimed := make(chan string, handles*jobs)
	var group sync.WaitGroup
	for range handles {
		q := open(t, path)
		defer closeQueue(t, q)
		group.Go(func() {
			<-start
			for {
				claim, found, err := q.Claim(t.Context(), "worker", at(epoch), lease)
				if err != nil {
					t.Error(err)
					return
				}
				if !found {
					return
				}
				claimed <- claim.ID
			}
		})
	}
	close(start)
	group.Wait()
	close(claimed)
	seen := make(map[string]int)
	for id := range claimed {
		seen[id]++
	}
	for _, id := range ids {
		if seen[id] != 1 {
			t.Errorf("job %s claimed %d times, want once", id, seen[id])
		}
	}
}

func TestWaitingForTheLockDoesNotConsumeTheLease(t *testing.T) {
	path := filepath.Join(t.TempDir(), "queue.db")
	q, err := queue.Create(t.Context(), path, 20*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	defer closeQueue(t, q)
	enqueue(t, q, 1, "a")
	blocker, err := sql.Open("sqlite", "file:"+path+"?_txlock=immediate")
	if err != nil {
		t.Fatal(err)
	}
	held, err := blocker.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = q.Claim(t.Context(), "worker", func() time.Time {
		t.Error("the clock was read before the lock was held")
		return epoch
	}, lease)
	if !errors.Is(err, sqlite.ErrBusy) {
		t.Errorf("error = %v, want ErrBusy", err)
	}
	if err := errors.Join(held.Rollback(), blocker.Close()); err != nil {
		t.Fatal(err)
	}
	mustClaim(t, q, epoch)
}

func TestAttemptHistorySurvivesReclaimAndSettlement(t *testing.T) {
	path := filepath.Join(t.TempDir(), "queue.db")
	q := open(t, path)
	enqueue(t, q, 3, "a")
	mustClaim(t, q, epoch)
	second := mustClaim(t, q, epoch.Add(lease))
	if err := q.Acknowledge(t.Context(), second, at(epoch.Add(lease+time.Second))); err != nil {
		t.Fatal(err)
	}
	closeQueue(t, q)

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	var history string
	if err := db.QueryRowContext(t.Context(),
		"SELECT group_concat(number || ' ' || outcome || ' ' || finished_at, ', ' ORDER BY number) FROM attempts").Scan(&history); err != nil {
		t.Fatal(err)
	}
	if want := "1 expired 2000000, 2 acknowledged 3000000"; history != want {
		t.Errorf("history = %q, want %q", history, want)
	}
}
