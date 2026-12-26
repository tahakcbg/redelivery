package sqlite_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tahakcbg/redelivery/internal/sqlite"
)

const schema = "CREATE TABLE IF NOT EXISTS notes (body TEXT NOT NULL) STRICT"

func open(t *testing.T, path string, busyTimeout time.Duration) *sql.DB {
	t.Helper()
	db, err := sqlite.Create(t.Context(), path, schema, busyTimeout)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	return db
}

func TestBundledVersionHasWALResetFix(t *testing.T) {
	db := open(t, filepath.Join(t.TempDir(), "notes.db"), time.Second)
	var version string
	if err := db.QueryRowContext(t.Context(), "SELECT sqlite_version()").Scan(&version); err != nil {
		t.Fatal(err)
	}
	fixed := [3]int{3, 51, 3}
	var actual [3]int
	for i, part := range strings.Split(version, ".")[:3] {
		number, err := strconv.Atoi(part)
		if err != nil {
			t.Fatal(err)
		}
		actual[i] = number
	}
	for i := range fixed {
		if actual[i] > fixed[i] {
			return
		}
		if actual[i] < fixed[i] {
			t.Fatalf("bundled SQLite %s predates the 3.51.3 WAL-reset fix", version)
		}
	}
}

func TestOpenAppliesDurabilityPragmas(t *testing.T) {
	db := open(t, filepath.Join(t.TempDir(), "odd ?name#1.db"), 1500*time.Millisecond)
	expected := map[string]string{
		"journal_mode": "wal",
		"synchronous":  "2",
		"busy_timeout": "1500",
		"foreign_keys": "1",
	}
	for pragma, want := range expected {
		var got string
		if err := db.QueryRowContext(t.Context(), "PRAGMA "+pragma).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("%s = %s, want %s", pragma, got, want)
		}
	}
}

func TestSecondWriterReportsBusyThenRecovers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notes.db")
	first := open(t, path, time.Second)
	second := open(t, path, 20*time.Millisecond)
	insert := func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), "INSERT INTO notes VALUES ('second')")
		return err
	}

	held, err := first.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	waited, err := sqlite.InTx(t.Context(), second, insert)
	if !errors.Is(err, sqlite.ErrBusy) {
		t.Errorf("error = %v, want ErrBusy", err)
	}
	if waited < 20*time.Millisecond {
		t.Errorf("reported lock wait %s is shorter than the busy timeout", waited)
	}
	if err := held.Rollback(); err != nil {
		t.Fatal(err)
	}
	if _, err := sqlite.InTx(t.Context(), second, insert); err != nil {
		t.Errorf("write after the lock was released: %v", err)
	}
}

func TestFailedTransactionLeavesNoRows(t *testing.T) {
	db := open(t, filepath.Join(t.TempDir(), "notes.db"), time.Second)
	failure := errors.New("abort")
	_, err := sqlite.InTx(t.Context(), db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(t.Context(), "INSERT INTO notes VALUES ('lost')"); err != nil {
			return err
		}
		return failure
	})
	if !errors.Is(err, failure) {
		t.Fatalf("error = %v, want %v", err, failure)
	}
	var rows int
	if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM notes").Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 0 {
		t.Errorf("rows = %d, want 0", rows)
	}
}

func TestFullDatabaseRollsBackAndRecovers(t *testing.T) {
	db := open(t, filepath.Join(t.TempDir(), "notes.db"), time.Second)
	limit := func(pages string) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), "PRAGMA max_page_count = "+pages); err != nil {
			t.Fatal(err)
		}
	}
	insert := func(tx *sql.Tx) error {
		for _, body := range []string{"small", strings.Repeat("x", 64<<10)} {
			if _, err := tx.ExecContext(t.Context(), "INSERT INTO notes VALUES (?)", body); err != nil {
				return err
			}
		}
		return nil
	}
	count := func() (rows int) {
		t.Helper()
		if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM notes").Scan(&rows); err != nil {
			t.Fatal(err)
		}
		return rows
	}
	limit("4")
	if _, err := sqlite.InTx(t.Context(), db, insert); err == nil || !strings.Contains(err.Error(), "full") {
		t.Errorf("error = %v, want a full database", err)
	}
	if rows := count(); rows != 0 {
		t.Errorf("%d rows survived the failed transaction", rows)
	}
	limit("1000")
	if _, err := sqlite.InTx(t.Context(), db, insert); err != nil || count() != 2 {
		t.Errorf("retry with space = %v with %d rows, want 2 rows", err, count())
	}
}

func TestOpenReportsUnusablePath(t *testing.T) {
	_, err := sqlite.Create(context.Background(), filepath.Join(t.TempDir(), "missing", "notes.db"), schema, time.Second)
	if err == nil || !strings.Contains(err.Error(), "notes.db") {
		t.Errorf("error = %v, want one naming the file", err)
	}
}

func TestExpiredTransactionNamesItsCause(t *testing.T) {
	db := open(t, filepath.Join(t.TempDir(), "notes.db"), time.Second)
	insert := func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), "INSERT INTO notes VALUES ('late')")
		return err
	}
	tests := map[string]func(cancel func(), tx *sql.Tx) error{
		"before a statement": func(cancel func(), tx *sql.Tx) error {
			cancel()
			for insert(tx) == nil {
			}
			return insert(tx)
		},
		"before the commit": func(cancel func(), tx *sql.Tx) error {
			err := insert(tx)
			cancel()
			return err
		},
		"after the rollback": func(cancel func(), tx *sql.Tx) error {
			err := insert(tx)
			cancel()
			for insert(tx) == nil {
			}
			return err
		},
	}
	for name, body := range tests {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			_, err := sqlite.InTx(ctx, db, func(tx *sql.Tx) error { return body(cancel, tx) })
			if !errors.Is(err, context.Canceled) || strings.Contains(err.Error(), "already been committed") {
				t.Errorf("error = %v, want only context.Canceled", err)
			}
			var rows int
			if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM notes").Scan(&rows); err != nil || rows != 0 {
				t.Errorf("%d rows, %v, want a rollback", rows, err)
			}
		})
	}
}
