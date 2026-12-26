package ledger_test

import (
	"database/sql"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/tahakcbg/redelivery/internal/ledger"
)

func open(t *testing.T, path string) *ledger.Ledger {
	t.Helper()
	l, err := ledger.Create(t.Context(), path, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := l.Close(); err != nil {
			t.Error(err)
		}
	})
	return l
}

func expectReceipt(t *testing.T, l *ledger.Ledger, usage ledger.Usage, want ledger.Receipt) {
	t.Helper()
	got, err := l.Record(t.Context(), usage)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("record %+v = %+v, want %+v", usage, got, want)
	}
}

func TestMissingKeyAppendsEveryRequest(t *testing.T) {
	l := open(t, filepath.Join(t.TempDir(), "ledger.db"))
	usage := ledger.Usage{RequestID: "a", Units: 2}
	expectReceipt(t, l, usage, ledger.Receipt{Recorded: true, Entries: 1})
	expectReceipt(t, l, usage, ledger.Receipt{Recorded: true, Entries: 2})
}

func TestKeySurvivesReopenAndRejectsDifferentPayload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ledger.db")
	usage := ledger.Usage{RequestID: "a", Key: "a", Units: 2}
	first, err := ledger.Create(t.Context(), path, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	expectReceipt(t, first, usage, ledger.Receipt{Recorded: true, Entries: 1})
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}

	l := open(t, path)
	expectReceipt(t, l, usage, ledger.Receipt{Entries: 1})
	conflicts := []ledger.Usage{
		{RequestID: "a", Key: "a", Units: 3},
		{RequestID: "b", Key: "a", Units: 2},
	}
	for _, conflict := range conflicts {
		if _, err := l.Record(t.Context(), conflict); !errors.Is(err, ledger.ErrKeyConflict) {
			t.Errorf("record %+v: %v, want ErrKeyConflict", conflict, err)
		}
	}
	totals, err := l.Totals(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(totals) != 1 || totals["a"] != (ledger.Total{Entries: 1, Units: 2, Smallest: 2, Largest: 2, Keys: 1, OwnKeys: 1}) {
		t.Errorf("totals = %v, want one entry of 2 units for a", totals)
	}
}

func TestPerAttemptKeyScopeRecordsTwice(t *testing.T) {
	l := open(t, filepath.Join(t.TempDir(), "ledger.db"))
	expectReceipt(t, l, ledger.Usage{RequestID: "a", Key: "a/attempt-1", Units: 1}, ledger.Receipt{Recorded: true, Entries: 1})
	expectReceipt(t, l, ledger.Usage{RequestID: "a", Key: "a/attempt-2", Units: 1}, ledger.Receipt{Recorded: true, Entries: 2})
}

func TestForgottenKeyRecordsTwice(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ledger.db")
	l := open(t, path)
	usage := ledger.Usage{RequestID: "a", Key: "a", Units: 1}
	expectReceipt(t, l, usage, ledger.Receipt{Recorded: true, Entries: 1})

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), "UPDATE entries SET idempotency_key = NULL"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	expectReceipt(t, l, usage, ledger.Receipt{Recorded: true, Entries: 2})
}

func TestConcurrentHandlesRecordAKeyOnce(t *testing.T) {
	const writers = 8
	path := filepath.Join(t.TempDir(), "ledger.db")
	handles := make([]*ledger.Ledger, writers)
	for i := range handles {
		handles[i] = open(t, path)
	}
	start := make(chan struct{})
	recorded := make(chan bool, writers)
	var group sync.WaitGroup
	for _, handle := range handles {
		group.Go(func() {
			<-start
			receipt, err := handle.Record(t.Context(), ledger.Usage{RequestID: "a", Key: "a", Units: 1})
			if err != nil {
				t.Error(err)
			}
			recorded <- receipt.Recorded
		})
	}
	close(start)
	group.Wait()
	close(recorded)
	inserts := 0
	for inserted := range recorded {
		if inserted {
			inserts++
		}
	}
	if inserts != 1 {
		t.Errorf("%d writers recorded the key, want 1", inserts)
	}
}
