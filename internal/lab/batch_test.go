package lab_test

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tahakcbg/redelivery/internal/lab"
	"github.com/tahakcbg/redelivery/internal/trace"
)

var smallBatch = lab.Batch{Seed: 7, Jobs: 100, Workers: 4, FaultRate: 1, MaxAttempts: 5, Lease: time.Second}

func ignoreProgress(trace.Policy, int, int) {}

func workspace(t *testing.T, policy trace.Policy) string {
	t.Helper()
	directory := filepath.Join(t.TempDir(), string(policy))
	if err := os.Mkdir(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	return directory
}

func tryBatch(ctx context.Context, l lab.Lab, batch lab.Batch, directory string, progress lab.Progress) (trace.Run, error) {
	root, policy := filepath.Split(directory)
	runs, err := l.RunBatches(ctx, batch, []trace.Policy{trace.Policy(policy)}, root, progress)
	if err != nil {
		return trace.Run{}, err
	}
	return runs[0], nil
}

func runBatch(ctx context.Context, t *testing.T, batch lab.Batch, directory string, progress lab.Progress) trace.Run {
	t.Helper()
	run, err := tryBatch(ctx, testLab(t), batch, directory, progress)
	if err != nil {
		t.Fatal(err)
	}
	document := trace.Document{Format: trace.Format, Version: trace.Version, Runs: []trace.Run{run}}
	if err := document.Validate(); err != nil {
		t.Fatalf("recorded batch is not a valid trace: %v", err)
	}
	return run
}

func countEvents(run trace.Run, kind trace.Kind) int {
	total := 0
	for _, event := range run.Events {
		if event.Kind == kind {
			total++
		}
	}
	return total
}

func openDatabase(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func ledgerRows(t *testing.T, directory string) map[string][]int64 {
	t.Helper()
	db := openDatabase(t, filepath.Join(directory, "ledger.db"))
	rows, err := db.QueryContext(t.Context(), "SELECT request_id, units FROM entries")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := errors.Join(rows.Close(), db.Close()); err != nil {
			t.Error(err)
		}
	}()
	found := make(map[string][]int64)
	for rows.Next() {
		var id string
		var units int64
		if err := rows.Scan(&id, &units); err != nil {
			t.Fatal(err)
		}
		found[id] = append(found[id], units)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return found
}

func TestBatchRecordsEachRequestIndependently(t *testing.T) {
	for _, policy := range trace.Policies {
		t.Run(string(policy), func(t *testing.T) {
			directory := workspace(t, policy)
			run := runBatch(t.Context(), t, smallBatch, directory, ignoreProgress)
			if run.Status != trace.Complete || run.Summary.Done != smallBatch.Jobs {
				t.Fatalf("status %s with %d jobs done, want all %d", run.Status, run.Summary.Done, smallBatch.Jobs)
			}
			rows := ledgerRows(t, directory)
			if len(rows) != smallBatch.Jobs {
				t.Errorf("ledger names %d requests, want %d", len(rows), smallBatch.Jobs)
			}
			if sent := countEvents(run, trace.Sent); run.Summary.Requests > sent {
				t.Errorf("receiver saw %d requests for %d sends", run.Summary.Requests, sent)
			}
			for i, job := range smallBatch.Workload() {
				units := rows[job.ID]
				lostReply := job.Fault == trace.CloseAfterWrite || job.Fault == trace.CrashBeforeAck
				switch {
				case policy == trace.Keyed && len(units) != 1:
					t.Errorf("%s (%s) has %d entries, want 1", job.ID, job.Fault, len(units))
				case policy == trace.Unkeyed && lostReply && len(units) < 2:
					t.Errorf("%s (%s) has %d entries, want at least 2", job.ID, job.Fault, len(units))
				case slices.ContainsFunc(units, func(value int64) bool { return value != job.Units }):
					t.Errorf("%s has units %v, want %d", job.ID, units, job.Units)
				}
				if run.Jobs[i].Entries != len(units) {
					t.Errorf("%s: trace reports %d entries, ledger has %d", job.ID, run.Jobs[i].Entries, len(units))
				}
				if run.Jobs[i].Attempts < 2 {
					t.Errorf("%s (%s) finished in %d attempts despite its fault", job.ID, job.Fault, run.Jobs[i].Attempts)
				}
			}
		})
	}
}

func TestSeedFixesWorkload(t *testing.T) {
	other := smallBatch
	other.Seed++
	if !slices.Equal(smallBatch.Workload(), smallBatch.Workload()) {
		t.Error("the same seed produced different workloads")
	}
	if slices.Equal(smallBatch.Workload(), other.Workload()) {
		t.Error("different seeds produced the same workload")
	}
}

func TestInterruptedBatchResumesFromBothStores(t *testing.T) {
	directory := workspace(t, trace.Keyed)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	first := runBatch(ctx, t, smallBatch, directory, func(_ trace.Policy, settled, _ int) {
		if settled == 20 {
			cancel()
		}
	})
	if first.Status != trace.Interrupted || first.Summary.Open == 0 {
		t.Fatalf("status %s with %d open jobs, want an interrupted run", first.Status, first.Summary.Open)
	}
	second := runBatch(t.Context(), t, smallBatch, directory, ignoreProgress)
	if !second.Resumed || second.Status != trace.Complete || second.Summary.Done != smallBatch.Jobs {
		t.Errorf("resumed: %t, status: %s, done: %d", second.Resumed, second.Status, second.Summary.Done)
	}
	for id, units := range ledgerRows(t, directory) {
		if len(units) != 1 {
			t.Errorf("%s has %d entries across the restart, want 1", id, len(units))
		}
	}
}

func TestFinishedBatchCanBeRepeated(t *testing.T) {
	directory := workspace(t, trace.Keyed)
	batch := lab.Batch{Seed: 1, Jobs: 3, Workers: 1, MaxAttempts: 1, Lease: time.Second}
	runBatch(t.Context(), t, batch, directory, ignoreProgress)
	again := runBatch(t.Context(), t, batch, directory, ignoreProgress)
	if !again.Resumed || again.Status != trace.Complete || len(again.Events) != 0 || again.Summary.Entries != batch.Jobs {
		t.Errorf("resumed %t, status %s, %d events, %d entries", again.Resumed, again.Status, len(again.Events), again.Summary.Entries)
	}
}

func TestExhaustedRetriesAreDeadLettered(t *testing.T) {
	batch := lab.Batch{Seed: 3, Jobs: 24, Workers: 3, FaultRate: 1, MaxAttempts: 1, Lease: 500 * time.Millisecond}
	run := runBatch(t.Context(), t, batch, workspace(t, trace.Keyed), ignoreProgress)
	if run.Summary.Dead != batch.Jobs || run.Summary.Attempts != batch.Jobs {
		t.Errorf("%d dead after %d attempts, want %d after one each", run.Summary.Dead, run.Summary.Attempts, batch.Jobs)
	}
	for _, job := range run.Jobs {
		want := 0
		if job.Fault == trace.CloseAfterWrite || job.Fault == trace.CrashBeforeAck {
			want = 1
		}
		if job.Entries != want {
			t.Errorf("%s (%s) has %d entries, want %d", job.ID, job.Fault, job.Entries, want)
		}
	}
}

func TestDataDirectoryRejectsOtherWorkloads(t *testing.T) {
	directory := workspace(t, trace.Keyed)
	batch := lab.Batch{Seed: 1, Jobs: 1, Workers: 1, MaxAttempts: 1, Lease: time.Second}
	runBatch(t.Context(), t, batch, directory, ignoreProgress)
	batch.Jobs++
	_, err := tryBatch(t.Context(), testLab(t), batch, directory, ignoreProgress)
	if err == nil || !strings.Contains(err.Error(), "different workload") {
		t.Errorf("error = %v, want a workload mismatch", err)
	}
}

func TestDataDirectoryIsExclusive(t *testing.T) {
	directory := workspace(t, trace.Keyed)
	batch := lab.Batch{Seed: 1, Jobs: 1, Workers: 1, MaxAttempts: 1, Lease: time.Second}
	var nested error
	runBatch(t.Context(), t, batch, directory, func(trace.Policy, int, int) {
		_, nested = tryBatch(t.Context(), testLab(t), batch, directory, ignoreProgress)
	})
	if nested == nil || !strings.Contains(nested.Error(), "in use") {
		t.Errorf("error = %v, want the directory to be in use", nested)
	}
}

func TestBatchLimits(t *testing.T) {
	invalid := map[string]func(*lab.Batch){
		"seed":         func(b *lab.Batch) { b.Seed = -1 },
		"jobs":         func(b *lab.Batch) { b.Jobs = trace.MaxJobs + 1 },
		"workers":      func(b *lab.Batch) { b.Workers = lab.MaxWorkers + 1 },
		"fault rate":   func(b *lab.Batch) { b.FaultRate = 1.5 },
		"max attempts": func(b *lab.Batch) { b.MaxAttempts = 0 },
		"lease":        func(b *lab.Batch) { b.Lease = time.Millisecond },
	}
	for name, change := range invalid {
		batch := smallBatch
		change(&batch)
		if err := batch.Validate(); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: error = %v", name, err)
		}
	}
}

func TestWorkerSlotStopsAfterThreeRestarts(t *testing.T) {
	starts := filepath.Join(t.TempDir(), "starts")
	batch := lab.Batch{Seed: 1, Jobs: 1, Workers: 1, MaxAttempts: 1, Lease: time.Second}
	broken := fakeWorker(t, "echo started >> '"+starts+"'; echo 'disk is full' >&2; exit 1")
	_, err := tryBatch(t.Context(), broken, batch, workspace(t, trace.Keyed), ignoreProgress)
	if err == nil || !strings.Contains(err.Error(), "worker slot 1 failed 4 times") || !strings.Contains(err.Error(), "disk is full") {
		t.Errorf("error = %v, want the slot, the count and the cause", err)
	}
	started, err := os.ReadFile(starts)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(string(started), "started"); got != 4 {
		t.Errorf("worker started %d times, want once and three restarts", got)
	}
}

func TestPlannedKillsDoNotUseUpRestarts(t *testing.T) {
	batch := lab.Batch{Seed: 1, Jobs: 20, Workers: 1, FaultRate: 1, MaxAttempts: 5, Lease: time.Second}
	run := runBatch(t.Context(), t, batch, workspace(t, trace.Keyed), ignoreProgress)
	if kills := countEvents(run, trace.Killed); kills <= 4 || run.Summary.Done != batch.Jobs {
		t.Errorf("%d kills with %d of %d jobs done, want more than 4 kills and every job done", kills, run.Summary.Done, batch.Jobs)
	}
}

func TestWorkerThatCannotStartFailsTheBatch(t *testing.T) {
	batch := lab.Batch{Seed: 1, Jobs: 1, Workers: 2, MaxAttempts: 1, Lease: time.Second}
	_, err := tryBatch(t.Context(), lab.Lab{Executable: "/usr/bin/false"}, batch, workspace(t, trace.Keyed), ignoreProgress)
	if err == nil || !strings.Contains(err.Error(), "worker slot") {
		t.Errorf("error = %v, want a worker slot failure", err)
	}
}
