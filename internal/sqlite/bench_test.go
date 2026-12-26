package sqlite_test

import (
	"database/sql"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/tahakcbg/redelivery/internal/sqlite"
)

func BenchmarkSmallestDurableWrite(b *testing.B) {
	db, err := sqlite.Create(b.Context(), filepath.Join(b.TempDir(), "notes.db"),
		"CREATE TABLE notes (body INTEGER) STRICT; INSERT INTO notes VALUES (0)", time.Second)
	if err != nil {
		b.Fatal(err)
	}
	const increment = "UPDATE notes SET body = body + 1"
	statements, err := sqlite.Prepare(b.Context(), db, increment)
	if err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		if _, err := sqlite.InTx(b.Context(), db, func(tx *sql.Tx) error {
			_, err := statements.Exec(b.Context(), tx, increment)
			return err
		}); err != nil {
			b.Fatal(err)
		}
	}
	if err := statements.Close(); err != nil {
		b.Fatal(err)
	}
	if err := db.Close(); err != nil {
		b.Fatal(err)
	}
}

// BenchmarkAppendAndSync makes the same system calls as a one-page commit. It
// avoids File.Sync, which flushes the drive cache on macOS. SQLite does not.
func BenchmarkAppendAndSync(b *testing.B) {
	file, err := os.Create(filepath.Join(b.TempDir(), "log"))
	if err != nil {
		b.Fatal(err)
	}
	frame := make([]byte, 24+4096)
	for b.Loop() {
		if _, err := file.Write(frame); err != nil {
			b.Fatal(err)
		}
		if err := syscall.Fsync(int(file.Fd())); err != nil {
			b.Fatal(err)
		}
	}
	if err := file.Close(); err != nil {
		b.Fatal(err)
	}
}
