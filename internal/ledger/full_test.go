package ledger

import (
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestFullLedgerRefusesTheEntryUntilThereIsSpace(t *testing.T) {
	l, err := Create(t.Context(), filepath.Join(t.TempDir(), "ledger.db"), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	limit := func(pages string) {
		t.Helper()
		if _, err := l.db.ExecContext(t.Context(), "PRAGMA max_page_count = "+pages); err != nil {
			t.Fatal(err)
		}
	}
	limit("6")
	var refused Usage
	recorded := 0
	for ; recorded < 1000; recorded++ {
		id := strconv.Itoa(recorded) + strings.Repeat("k", 100)
		refused = Usage{RequestID: id, Key: id, Units: 1}
		if _, err = l.Record(t.Context(), refused); err != nil {
			break
		}
	}
	if err == nil || !strings.Contains(err.Error(), "full") {
		t.Fatalf("error after %d entries = %v, want a full database", recorded, err)
	}
	totals, err := l.Totals(t.Context())
	if err != nil || len(totals) != recorded {
		t.Errorf("%d requests stored (%v), want the %d recorded before the failure", len(totals), err, recorded)
	}
	limit("1000")
	if receipt, err := l.Record(t.Context(), refused); err != nil || !receipt.Recorded || receipt.Entries != 1 {
		t.Errorf("retry with space = %+v, %v, want one new entry", receipt, err)
	}
	if err := l.Close(); err != nil {
		t.Error(err)
	}
}
