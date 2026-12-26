package queue

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/tahakcbg/redelivery/internal/sqlite"
)

const schema = `
CREATE TABLE IF NOT EXISTS jobs (
	position INTEGER PRIMARY KEY,
	id TEXT NOT NULL UNIQUE,
	units INTEGER NOT NULL CHECK (units > 0),
	state TEXT NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'leased', 'done', 'dead')),
	attempts INTEGER NOT NULL DEFAULT 0 CHECK (attempts <= max_attempts),
	max_attempts INTEGER NOT NULL CHECK (max_attempts > 0),
	available_at INTEGER NOT NULL,
	token TEXT UNIQUE,
	CHECK ((state = 'leased') = (token IS NOT NULL))
) STRICT;
CREATE INDEX IF NOT EXISTS open_jobs ON jobs (available_at) WHERE state IN ('pending', 'leased');
CREATE TABLE IF NOT EXISTS attempts (
	token TEXT PRIMARY KEY,
	job_id TEXT NOT NULL REFERENCES jobs (id),
	number INTEGER NOT NULL,
	worker TEXT NOT NULL,
	claimed_at INTEGER NOT NULL,
	finished_at INTEGER,
	outcome TEXT CHECK (outcome IN ('acknowledged', 'released', 'rejected', 'expired')),
	UNIQUE (job_id, number),
	CHECK ((outcome IS NULL) = (finished_at IS NULL))
) STRICT;`

const claimNext = `
UPDATE jobs SET state = 'leased', attempts = attempts + 1, token = ?, available_at = ?
WHERE position = (
	SELECT position FROM jobs
	WHERE state IN ('pending', 'leased') AND available_at <= ? AND attempts < max_attempts
	ORDER BY available_at, position LIMIT 1
)
RETURNING id, units, attempts`

var ErrStaleClaim = errors.New("claim is no longer current")

// Clock is read after the write lock is held, so a lease never starts while its
// claim is still waiting for another writer.
type Clock func() time.Time

type State string

const (
	Pending State = "pending"
	Leased  State = "leased"
	Done    State = "done"
	Dead    State = "dead"
)

type Job struct {
	ID    string
	Units int64
}

type Claim struct {
	Job
	Attempt int
	Token   string
}

type Status struct {
	Job
	State    State
	Attempts int
}

type Queue struct {
	db       *sql.DB
	lockWait atomic.Int64
}

func Create(ctx context.Context, path string, busyTimeout time.Duration) (*Queue, error) {
	db, err := sqlite.Create(ctx, path, schema, busyTimeout)
	if err != nil {
		return nil, fmt.Errorf("queue: %w", err)
	}
	return &Queue{db: db}, nil
}

func Open(ctx context.Context, path string, busyTimeout time.Duration) (*Queue, error) {
	db, err := sqlite.Open(ctx, path, busyTimeout)
	if err != nil {
		return nil, fmt.Errorf("queue: %w", err)
	}
	return &Queue{db: db}, nil
}

func (q *Queue) Check(ctx context.Context) error {
	if err := sqlite.Check(ctx, q.db); err != nil {
		return fmt.Errorf("queue is damaged: %w", err)
	}
	return nil
}

func (q *Queue) Close() error {
	return q.db.Close()
}

func (q *Queue) TakeLockWait() time.Duration {
	return time.Duration(q.lockWait.Swap(0))
}

func (q *Queue) Enqueue(ctx context.Context, jobs []Job, maxAttempts int, now time.Time) error {
	return q.write(ctx, "enqueue", func(tx *sql.Tx) (err error) {
		insert, err := tx.PrepareContext(ctx,
			"INSERT INTO jobs (id, units, max_attempts, available_at) VALUES (?, ?, ?, ?)")
		if err != nil {
			return err
		}
		defer func() { err = errors.Join(err, insert.Close()) }()
		for _, job := range jobs {
			if _, err := insert.ExecContext(ctx, job.ID, job.Units, maxAttempts, now.UnixMicro()); err != nil {
				return fmt.Errorf("job %q: %w", job.ID, err)
			}
		}
		return nil
	})
}

func (q *Queue) Claim(ctx context.Context, worker string, clock Clock, lease time.Duration) (claim Claim, found bool, err error) {
	claim.Token = rand.Text()
	err = q.write(ctx, "claim", func(tx *sql.Tx) error {
		now := clock()
		err := tx.QueryRowContext(ctx, claimNext, claim.Token, now.Add(lease).UnixMicro(), now.UnixMicro()).
			Scan(&claim.ID, &claim.Units, &claim.Attempt)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		found = true
		if _, err := tx.ExecContext(ctx,
			"UPDATE attempts SET outcome = 'expired', finished_at = ? WHERE job_id = ? AND outcome IS NULL",
			now.UnixMicro(), claim.ID); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx,
			"INSERT INTO attempts (token, job_id, number, worker, claimed_at) VALUES (?, ?, ?, ?, ?)",
			claim.Token, claim.ID, claim.Attempt, worker, now.UnixMicro())
		return err
	})
	if err != nil || !found {
		return Claim{}, false, err
	}
	return claim, true, nil
}

func (q *Queue) Acknowledge(ctx context.Context, claim Claim, clock Clock) error {
	return q.write(ctx, "acknowledge", func(tx *sql.Tx) error {
		now := clock()
		return settle(ctx, tx, claim, now, Done, now, "acknowledged")
	})
}

func (q *Queue) Reject(ctx context.Context, claim Claim, clock Clock) error {
	return q.write(ctx, "reject", func(tx *sql.Tx) error {
		now := clock()
		return settle(ctx, tx, claim, now, Dead, now, "rejected")
	})
}

func (q *Queue) Release(ctx context.Context, claim Claim, clock Clock, delay time.Duration) (State, error) {
	state := Pending
	err := q.write(ctx, "release", func(tx *sql.Tx) error {
		var maxAttempts int
		if err := tx.QueryRowContext(ctx, "SELECT max_attempts FROM jobs WHERE id = ?", claim.ID).Scan(&maxAttempts); err != nil {
			return err
		}
		if claim.Attempt >= maxAttempts {
			state = Dead
		}
		now := clock()
		return settle(ctx, tx, claim, now, state, now.Add(delay), "released")
	})
	return state, err
}

func (q *Queue) ReapExhausted(ctx context.Context, clock Clock) ([]Claim, error) {
	var reaped []Claim
	err := q.write(ctx, "reap", func(tx *sql.Tx) error {
		now := clock()
		rows, err := tx.QueryContext(ctx, `
			SELECT id, units, attempts, token FROM jobs
			WHERE state = 'leased' AND available_at <= ? AND attempts = max_attempts`, now.UnixMicro())
		if err != nil {
			return err
		}
		reaped, err = collect(rows, func(claim *Claim) []any {
			return []any{&claim.ID, &claim.Units, &claim.Attempt, &claim.Token}
		})
		if err != nil {
			return err
		}
		for _, claim := range reaped {
			if err := finish(ctx, tx, claim, now, Dead, now, "expired"); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return reaped, nil
}

func (q *Queue) NextAvailable(ctx context.Context) (at time.Time, open bool, err error) {
	var earliest sql.NullInt64
	err = q.db.QueryRowContext(ctx,
		"SELECT min(available_at) FROM jobs WHERE state IN ('pending', 'leased')").Scan(&earliest)
	if err != nil {
		return time.Time{}, false, fmt.Errorf("find next available job: %w", sqlite.Classify(err))
	}
	return time.UnixMicro(earliest.Int64), earliest.Valid, nil
}

func (q *Queue) Jobs(ctx context.Context) ([]Status, error) {
	rows, err := q.db.QueryContext(ctx, "SELECT id, units, state, attempts FROM jobs ORDER BY position")
	if err != nil {
		return nil, fmt.Errorf("list jobs: %w", sqlite.Classify(err))
	}
	jobs, err := collect(rows, func(job *Status) []any {
		return []any{&job.ID, &job.Units, &job.State, &job.Attempts}
	})
	if err != nil {
		return nil, fmt.Errorf("list jobs: %w", err)
	}
	return jobs, nil
}

func (q *Queue) write(ctx context.Context, action string, body func(*sql.Tx) error) error {
	waited, err := sqlite.InTx(ctx, q.db, body)
	q.lockWait.Add(int64(waited))
	if err != nil {
		return fmt.Errorf("%s: %w", action, err)
	}
	return nil
}

func settle(ctx context.Context, tx *sql.Tx, claim Claim, now time.Time, state State, availableAt time.Time, outcome string) error {
	var current bool
	err := tx.QueryRowContext(ctx,
		"SELECT EXISTS (SELECT 1 FROM jobs WHERE id = ? AND token = ? AND available_at > ?)",
		claim.ID, claim.Token, now.UnixMicro()).Scan(&current)
	if err != nil {
		return err
	}
	if !current {
		return ErrStaleClaim
	}
	return finish(ctx, tx, claim, now, state, availableAt, outcome)
}

func finish(ctx context.Context, tx *sql.Tx, claim Claim, now time.Time, state State, availableAt time.Time, outcome string) error {
	if _, err := tx.ExecContext(ctx, "UPDATE jobs SET state = ?, token = NULL, available_at = ? WHERE id = ?",
		state, availableAt.UnixMicro(), claim.ID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "UPDATE attempts SET outcome = ?, finished_at = ? WHERE token = ?",
		outcome, now.UnixMicro(), claim.Token)
	return err
}

func collect[T any](rows *sql.Rows, fields func(*T) []any) (items []T, err error) {
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var item T
		if err := rows.Scan(fields(&item)...); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}
