package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"time"

	driver "modernc.org/sqlite"
	codes "modernc.org/sqlite/lib"
)

const Version = codes.SQLITE_VERSION

var ErrBusy = errors.New("database is locked by another writer")

// Create opens path, making the file and its tables if they are missing.
func Create(ctx context.Context, path, schema string, busyTimeout time.Duration) (*sql.DB, error) {
	db, err := connect(ctx, path, "rwc", busyTimeout)
	if err != nil {
		return nil, err
	}
	if _, err := db.ExecContext(ctx, schema); err != nil {
		return nil, errors.Join(fmt.Errorf("prepare %s: %w", path, Classify(err)), db.Close())
	}
	return db, nil
}

// Open fails if path does not exist, so lost state is never replaced by an empty file.
func Open(ctx context.Context, path string, busyTimeout time.Duration) (*sql.DB, error) {
	return connect(ctx, path, "rw", busyTimeout)
}

// IsBlank reports whether path holds no records, which includes a file that is
// missing or has no tables yet. Unlike Create, it adds nothing to it.
func IsBlank(ctx context.Context, path string, busyTimeout time.Duration) (blank bool, err error) {
	size, err := sizeOf(path)
	if err != nil {
		return false, err
	}
	if size == 0 {
		// Creating a database here would delete a log that outlived the last one.
		log := path + "-wal"
		if size, err := sizeOf(log); err != nil || size == 0 {
			return err == nil, err
		}
		return false, fmt.Errorf("%s holds changes, but %s is missing or empty", filepath.Base(log), filepath.Base(path))
	}
	db, err := connect(ctx, path, "rw", busyTimeout)
	if err != nil {
		return false, err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	if err := Check(ctx, db); err != nil {
		return false, fmt.Errorf("%s is damaged: %w", filepath.Base(path), err)
	}
	var records string
	if err := db.QueryRowContext(ctx, `
		SELECT coalesce(group_concat(format('SELECT 1 FROM "%w"', name), ' UNION ALL '), 'SELECT 1 WHERE false')
		FROM sqlite_schema WHERE type = 'table' AND name NOT LIKE 'sqlite\_%' ESCAPE '\'`).Scan(&records); err != nil {
		return false, Classify(err)
	}
	var found bool
	if err := db.QueryRowContext(ctx, "SELECT EXISTS ("+records+")").Scan(&found); err != nil {
		return false, Classify(err)
	}
	return !found, nil
}

func sizeOf(path string) (int64, error) {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("inspect database: %w", err)
	}
	return info.Size(), nil
}

func Check(ctx context.Context, db *sql.DB) error {
	var result string
	if err := db.QueryRowContext(ctx, "PRAGMA integrity_check(1)").Scan(&result); err != nil {
		return Classify(err)
	}
	if result != "ok" {
		return errors.New(result)
	}
	var orphans int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM pragma_foreign_key_check").Scan(&orphans); err != nil {
		return Classify(err)
	}
	if orphans > 0 {
		return fmt.Errorf("%d rows refer to rows that do not exist", orphans)
	}
	return nil
}

func connect(ctx context.Context, path, mode string, busyTimeout time.Duration) (*sql.DB, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve %s: %w", path, err)
	}
	options := url.Values{
		"mode":    {mode},
		"_txlock": {"immediate"},
		"_pragma": {
			"busy_timeout(" + strconv.FormatInt(busyTimeout.Milliseconds(), 10) + ")",
			"journal_mode(WAL)",
			"synchronous(FULL)",
			"foreign_keys(ON)",
		},
	}
	source := url.URL{Scheme: "file", OmitHost: true, Path: absolute, RawQuery: options.Encode()}
	db, err := sql.Open("sqlite", source.String())
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	db.SetMaxOpenConns(1)
	if err := db.PingContext(ctx); err != nil {
		return nil, errors.Join(fmt.Errorf("open %s: %w", path, Classify(err)), db.Close())
	}
	return db, nil
}

func Classify(err error) error {
	var failure *driver.Error
	if errors.As(err, &failure) && failure.Code()&0xff == codes.SQLITE_BUSY {
		return fmt.Errorf("%w: %w", ErrBusy, err)
	}
	return err
}

// Statements stay prepared for the life of the connection, keyed by their SQL.
type Statements map[string]*statement

type statement struct{ *sql.Stmt }

func Prepare(ctx context.Context, db *sql.DB, queries ...string) (Statements, error) {
	statements := make(Statements, len(queries))
	for _, query := range queries {
		prepared, err := db.PrepareContext(ctx, query)
		if err != nil {
			return nil, errors.Join(fmt.Errorf("prepare statement: %w", Classify(err)), statements.Close())
		}
		statements[query] = &statement{prepared}
	}
	return statements, nil
}

func (s Statements) Exec(ctx context.Context, tx *sql.Tx, query string, arguments ...any) (result sql.Result, err error) {
	statement := tx.StmtContext(ctx, s[query].Stmt)
	defer func() { err = errors.Join(err, statement.Close()) }()
	return statement.ExecContext(ctx, arguments...)
}

func (s Statements) Scan(ctx context.Context, tx *sql.Tx, query string, arguments []any, fields ...any) (err error) {
	statement := tx.StmtContext(ctx, s[query].Stmt)
	defer func() { err = errors.Join(err, statement.Close()) }()
	return statement.QueryRowContext(ctx, arguments...).Scan(fields...)
}

func (s Statements) Close() error {
	var failures []error
	for _, statement := range s {
		failures = append(failures, statement.Close())
	}
	return errors.Join(failures...)
}

func InTx(ctx context.Context, db *sql.DB, body func(*sql.Tx) error) (lockWait time.Duration, err error) {
	started := time.Now()
	tx, err := db.BeginTx(ctx, nil)
	lockWait = time.Since(started)
	if err != nil {
		return lockWait, Classify(err)
	}
	if err := body(tx); err != nil {
		rollback := tx.Rollback()
		if errors.Is(rollback, sql.ErrTxDone) {
			rollback = nil
		}
		return lockWait, errors.Join(explain(ctx, err), rollback)
	}
	return lockWait, explain(ctx, tx.Commit())
}

// explain names the reason when database/sql has already rolled a transaction
// back because its context ended, which it reports only as ErrTxDone.
func explain(ctx context.Context, err error) error {
	if errors.Is(err, sql.ErrTxDone) && ctx.Err() != nil {
		return fmt.Errorf("transaction was rolled back: %w", ctx.Err())
	}
	return Classify(err)
}
