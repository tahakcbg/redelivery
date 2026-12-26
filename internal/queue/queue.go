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
	token TEXT,
	CHECK ((state = 'leased') = (token IS NOT NULL))
) STRICT;
CREATE INDEX IF NOT EXISTS open_jobs ON jobs (available_at) WHERE state IN ('pending', 'leased');
CREATE TABLE IF NOT EXISTS attempts (
	job_id TEXT NOT NULL REFERENCES jobs (id),
	number INTEGER NOT NULL,
	token TEXT NOT NULL,
	worker TEXT NOT NULL,
	claimed_at INTEGER NOT NULL,
	finished_at INTEGER,
	outcome TEXT CHECK (outcome IN ('acknowledged', 'released', 'rejected', 'expired')),
	PRIMARY KEY (job_id, number),
	CHECK ((outcome IS NULL) = (finished_at IS NULL))
) STRICT, WITHOUT ROWID;`

const (
	claimNext = `
		UPDATE jobs SET state = 'leased', attempts = attempts + 1, token = ?, available_at = ?
		WHERE position = (
			SELECT position FROM jobs
			WHERE state IN ('pending', 'leased') AND available_at <= ? AND attempts < max_attempts
			ORDER BY available_at, position LIMIT 1
		)
		RETURNING id, units, attempts`
	settleClaim = `
		UPDATE jobs SET state = ?, token = NULL, available_at = ?
		WHERE id = ? AND token = ? AND available_at > ?`
	startAttempt  = "INSERT INTO attempts (job_id, number, token, worker, claimed_at) VALUES (?, ?, ?, ?, ?)"
	expireAttempt = "UPDATE attempts SET outcome = 'expired', finished_at = ? WHERE job_id = ? AND number < ? AND outcome IS NULL"
	finishAttempt = "UPDATE attempts SET outcome = ?, finished_at = ? WHERE job_id = ? AND number = ?"
	attemptLimit  = "SELECT max_attempts FROM jobs WHERE id = ?"
	nextAvailable = "SELECT min(available_at) FROM jobs WHERE state IN ('pending', 'leased')"
	findProblem   = `
		WITH history AS (
			SELECT job_id, count(*) AS recorded, min(number) AS first, max(number) AS last,
				count(*) FILTER (WHERE number < jobs.attempts AND coalesce(outcome, '') NOT IN ('released', 'expired')) AS unretried
			FROM attempts JOIN jobs ON jobs.id = job_id
			GROUP BY job_id
		), examined AS (
			SELECT position, jobs.id, CASE
				WHEN max_attempts <> ?1
					THEN format('allows %d attempts instead of %d', max_attempts, ?1)
				WHEN attempts <> coalesce(recorded, 0) OR attempts <> coalesce(last, 0) OR first <> 1
					THEN format('counts %d attempts, but its history has %d', attempts, coalesce(recorded, 0))
				WHEN unretried > 0
					THEN 'was retried after an attempt that ended it'
				WHEN NOT coalesce(CASE state
					WHEN 'pending' THEN attempts = 0 OR (latest.outcome = 'released' AND attempts < max_attempts)
					WHEN 'leased' THEN latest.outcome IS NULL AND latest.token = jobs.token
					WHEN 'done' THEN latest.outcome = 'acknowledged'
					ELSE latest.outcome = 'rejected' OR (latest.outcome IN ('released', 'expired') AND attempts = max_attempts)
				END, FALSE)
					THEN format('is %s after %d of %d attempts, but the last one is %s',
						state, attempts, max_attempts, coalesce(latest.outcome, 'open'))
				WHEN NOT CASE
					WHEN state = 'leased' THEN available_at - latest.claimed_at BETWEEN ?2 AND ?2 + 1
					WHEN state = 'pending' AND attempts > 0 THEN available_at - latest.finished_at BETWEEN ?3 AND ?3 + 1
					WHEN state = 'pending' THEN available_at = (SELECT min(available_at) FROM jobs WHERE state = 'pending' AND attempts = 0)
						AND available_at <= coalesce((SELECT min(claimed_at) FROM attempts WHERE number = 1), available_at)
					ELSE TRUE
				END
					THEN 'is due at a time that its history does not explain'
			END AS problem
			FROM jobs
			LEFT JOIN history ON history.job_id = jobs.id
			LEFT JOIN attempts latest ON latest.job_id = jobs.id AND latest.number = jobs.attempts
		)
		SELECT id, problem FROM examined WHERE problem IS NOT NULL ORDER BY position LIMIT 1`
)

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
	db         *sql.DB
	statements sqlite.Statements
	gate       *gate
	lockWait   atomic.Int64
}

func Create(ctx context.Context, path string, busyTimeout time.Duration) (*Queue, error) {
	db, err := sqlite.Create(ctx, path, schema, busyTimeout)
	if err != nil {
		return nil, fmt.Errorf("queue: %w", err)
	}
	return start(ctx, db, path, busyTimeout)
}

func Open(ctx context.Context, path string, busyTimeout time.Duration) (*Queue, error) {
	db, err := sqlite.Open(ctx, path, busyTimeout)
	if err != nil {
		return nil, fmt.Errorf("queue: %w", err)
	}
	return start(ctx, db, path, busyTimeout)
}

func start(ctx context.Context, db *sql.DB, path string, busyTimeout time.Duration) (*Queue, error) {
	statements, err := sqlite.Prepare(ctx, db,
		claimNext, settleClaim, startAttempt, expireAttempt, finishAttempt, attemptLimit, nextAvailable)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("queue: %w", err), db.Close())
	}
	gate, err := openGate(path+GateSuffix, busyTimeout)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("queue: %w", err), statements.Close(), db.Close())
	}
	return &Queue{db: db, statements: statements, gate: gate}, nil
}

// Check rejects a queue whose jobs do not follow from their recorded attempts,
// given the limit, lease and retry delay that were used to write it.
func (q *Queue) Check(ctx context.Context, maxAttempts int, lease, retryDelay time.Duration) error {
	if err := sqlite.Check(ctx, q.db); err != nil {
		return fmt.Errorf("queue is damaged: %w", err)
	}
	var id, problem string
	err := q.db.QueryRowContext(ctx, findProblem, maxAttempts, lease.Microseconds(), retryDelay.Microseconds()).Scan(&id, &problem)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("check queue: %w", sqlite.Classify(err))
	}
	return fmt.Errorf("queue is inconsistent: %s %s", id, problem)
}

func (q *Queue) Close() error {
	return errors.Join(q.statements.Close(), q.db.Close(), q.gate.close())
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
		err := q.statements.Scan(ctx, tx, claimNext,
			[]any{claim.Token, now.Add(lease).UnixMicro(), now.UnixMicro()},
			&claim.ID, &claim.Units, &claim.Attempt)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		found = true
		if claim.Attempt > 1 {
			if _, err := q.statements.Exec(ctx, tx, expireAttempt, now.UnixMicro(), claim.ID, claim.Attempt); err != nil {
				return err
			}
		}
		_, err = q.statements.Exec(ctx, tx, startAttempt, claim.ID, claim.Attempt, claim.Token, worker, now.UnixMicro())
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
		return q.settle(ctx, tx, claim, now, Done, now, "acknowledged")
	})
}

func (q *Queue) Reject(ctx context.Context, claim Claim, clock Clock) error {
	return q.write(ctx, "reject", func(tx *sql.Tx) error {
		now := clock()
		return q.settle(ctx, tx, claim, now, Dead, now, "rejected")
	})
}

func (q *Queue) Release(ctx context.Context, claim Claim, clock Clock, delay time.Duration) (State, error) {
	state := Pending
	err := q.write(ctx, "release", func(tx *sql.Tx) error {
		var maxAttempts int
		if err := q.statements.Scan(ctx, tx, attemptLimit, []any{claim.ID}, &maxAttempts); err != nil {
			return err
		}
		if claim.Attempt >= maxAttempts {
			state = Dead
		}
		now := clock()
		return q.settle(ctx, tx, claim, now, state, now.Add(delay), "released")
	})
	return state, err
}

func (q *Queue) ReapExhausted(ctx context.Context, clock Clock) ([]Claim, error) {
	var reaped []Claim
	err := q.write(ctx, "reap", func(tx *sql.Tx) error {
		now := clock()
		rows, err := tx.QueryContext(ctx, `
			UPDATE jobs SET state = 'dead', token = NULL
			WHERE state = 'leased' AND available_at <= ? AND attempts = max_attempts
			RETURNING id, units, attempts`, now.UnixMicro())
		if err != nil {
			return err
		}
		reaped, err = collect(rows, func(claim *Claim) []any {
			return []any{&claim.ID, &claim.Units, &claim.Attempt}
		})
		if err != nil {
			return err
		}
		for _, claim := range reaped {
			if err := q.finish(ctx, tx, claim, now, "expired"); err != nil {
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
	err = q.statements[nextAvailable].QueryRowContext(ctx).Scan(&earliest)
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
	queued := time.Now()
	err := q.gate.enter(ctx)
	q.lockWait.Add(int64(time.Since(queued)))
	if err != nil {
		return fmt.Errorf("%s: %w", action, err)
	}
	defer q.gate.leave()
	waited, err := sqlite.InTx(ctx, q.db, body)
	q.lockWait.Add(int64(waited))
	if err != nil {
		return fmt.Errorf("%s: %w", action, err)
	}
	return nil
}

func (q *Queue) settle(ctx context.Context, tx *sql.Tx, claim Claim, now time.Time, state State, availableAt time.Time, outcome string) error {
	result, err := q.statements.Exec(ctx, tx, settleClaim, state, availableAt.UnixMicro(), claim.ID, claim.Token, now.UnixMicro())
	if err != nil {
		return err
	}
	if settled, err := result.RowsAffected(); err != nil {
		return err
	} else if settled == 0 {
		return ErrStaleClaim
	}
	return q.finish(ctx, tx, claim, now, outcome)
}

func (q *Queue) finish(ctx context.Context, tx *sql.Tx, claim Claim, now time.Time, outcome string) error {
	_, err := q.statements.Exec(ctx, tx, finishAttempt, outcome, now.UnixMicro(), claim.ID, claim.Attempt)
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
