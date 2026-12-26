package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/tahakcbg/redelivery/internal/sqlite"
)

const schema = `
CREATE TABLE IF NOT EXISTS entries (
	position INTEGER PRIMARY KEY,
	request_id TEXT NOT NULL,
	idempotency_key TEXT UNIQUE,
	units INTEGER NOT NULL CHECK (units > 0)
) STRICT;
CREATE INDEX IF NOT EXISTS entries_by_request ON entries (request_id);`

const (
	insertEntry = `
		INSERT INTO entries (request_id, idempotency_key, units) VALUES (?, ?, ?)
		ON CONFLICT (idempotency_key) DO NOTHING`
	findKey      = "SELECT request_id, units FROM entries WHERE idempotency_key = ?"
	countEntries = "SELECT count(*) FROM entries WHERE request_id = ?"
)

var ErrKeyConflict = errors.New("idempotency key was already used with a different payload")

type Usage struct {
	RequestID string
	Key       string
	Units     int64
}

type Receipt struct {
	Recorded bool
	Entries  int
}

// Total sums the entries of one request. Keys counts those stored under any
// key, and OwnKeys those whose key is the request ID.
type Total struct {
	Entries  int
	Units    int64
	Smallest int64
	Largest  int64
	Keys     int
	OwnKeys  int
}

type Ledger struct {
	db         *sql.DB
	statements sqlite.Statements
}

func Create(ctx context.Context, path string, busyTimeout time.Duration) (*Ledger, error) {
	db, err := sqlite.Create(ctx, path, schema, busyTimeout)
	if err != nil {
		return nil, fmt.Errorf("ledger: %w", err)
	}
	return start(ctx, db)
}

func Open(ctx context.Context, path string, busyTimeout time.Duration) (*Ledger, error) {
	db, err := sqlite.Open(ctx, path, busyTimeout)
	if err != nil {
		return nil, fmt.Errorf("ledger: %w", err)
	}
	return start(ctx, db)
}

func start(ctx context.Context, db *sql.DB) (*Ledger, error) {
	statements, err := sqlite.Prepare(ctx, db, insertEntry, findKey, countEntries)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("ledger: %w", err), db.Close())
	}
	return &Ledger{db: db, statements: statements}, nil
}

func (l *Ledger) Check(ctx context.Context) error {
	if err := sqlite.Check(ctx, l.db); err != nil {
		return fmt.Errorf("ledger is damaged: %w", err)
	}
	return nil
}

func (l *Ledger) Close() error {
	return errors.Join(l.statements.Close(), l.db.Close())
}

func (l *Ledger) Record(ctx context.Context, usage Usage) (Receipt, error) {
	var receipt Receipt
	_, err := sqlite.InTx(ctx, l.db, func(tx *sql.Tx) error {
		key := sql.NullString{String: usage.Key, Valid: usage.Key != ""}
		result, err := l.statements.Exec(ctx, tx, insertEntry, usage.RequestID, key, usage.Units)
		if err != nil {
			return err
		}
		inserted, err := result.RowsAffected()
		if err != nil {
			return err
		}
		receipt.Recorded = inserted == 1
		if !receipt.Recorded {
			original := Usage{Key: usage.Key}
			if err := l.statements.Scan(ctx, tx, findKey, []any{key}, &original.RequestID, &original.Units); err != nil {
				return err
			}
			if original != usage {
				return ErrKeyConflict
			}
		}
		return l.statements.Scan(ctx, tx, countEntries, []any{usage.RequestID}, &receipt.Entries)
	})
	if err != nil {
		return Receipt{}, fmt.Errorf("record usage: %w", err)
	}
	return receipt, nil
}

func (l *Ledger) Entries(ctx context.Context, requestID string) (int, error) {
	var entries int
	if err := l.statements[countEntries].QueryRowContext(ctx, requestID).Scan(&entries); err != nil {
		return 0, fmt.Errorf("count entries: %w", sqlite.Classify(err))
	}
	return entries, nil
}

func (l *Ledger) Totals(ctx context.Context) (totals map[string]Total, err error) {
	rows, err := l.db.QueryContext(ctx, `
		SELECT request_id, count(*), sum(units), min(units), max(units),
			count(idempotency_key), count(*) FILTER (WHERE idempotency_key = request_id)
		FROM entries GROUP BY request_id`)
	if err != nil {
		return nil, fmt.Errorf("read totals: %w", sqlite.Classify(err))
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	totals = make(map[string]Total)
	for rows.Next() {
		var requestID string
		var total Total
		if err := rows.Scan(&requestID, &total.Entries, &total.Units, &total.Smallest, &total.Largest, &total.Keys, &total.OwnKeys); err != nil {
			return nil, fmt.Errorf("read totals: %w", err)
		}
		totals[requestID] = total
	}
	return totals, rows.Err()
}
