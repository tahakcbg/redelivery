package lab_test

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tahakcbg/redelivery/internal/lab"
	"github.com/tahakcbg/redelivery/internal/trace"
)

var retriedBatch = lab.Batch{Seed: 1, Jobs: 4, Workers: 1, MaxAttempts: 3, Lease: time.Second}

func TestEveryWorkspaceIsCheckedBeforeAnyRuns(t *testing.T) {
	larger := retriedBatch
	larger.Jobs++
	tests := map[string]struct {
		batch   lab.Batch
		arrange func(t *testing.T, root string)
		message string
	}{
		"another workload": {larger, func(*testing.T, string) {}, "keyed holds a different workload"},
		"damaged ledger": {retriedBatch, func(t *testing.T, root string) {
			execSQL(t, root+"/keyed/ledger.db", "DELETE FROM entries")
		}, "the ledger has no entry"},
		"damaged after an interrupted preparation": {retriedBatch, func(t *testing.T, root string) {
			writeFile(t, root+"/keyed/queue.db", "")
			if err := os.Mkdir(root+"/unkeyed", 0o700); err != nil {
				t.Fatal(err)
			}
			writeFile(t, root+"/unkeyed/workload.json",
				`{"policy":"unkeyed","batch":{"seed":1,"jobs":4,"workers":1,"fault_rate":0,"max_attempts":3,"lease":1000000000},"preparing":true}`)
		}, "queue.db is empty"},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			keyed := workspace(t, trace.Keyed)
			root := filepath.Dir(keyed)
			runBatch(t.Context(), t, retriedBatch, keyed, ignoreProgress)
			test.arrange(t, root)
			before := readTree(t, root)
			_, err := testLab(t).RunBatches(t.Context(), test.batch, trace.Policies, root, ignoreProgress)
			if err == nil || !strings.Contains(err.Error(), test.message) {
				t.Errorf("error = %v, want %q", err, test.message)
			}
			if after := readTree(t, root); !maps.Equal(before, after) {
				t.Errorf("%d files before, %d after, want no change", len(before), len(after))
			}
		})
	}
}

func readTree(t *testing.T, root string) map[string]string {
	t.Helper()
	files := make(map[string]string)
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			files[path] = "directory"
			return err
		}
		content, err := os.ReadFile(path)
		files[path] = string(content)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestInterruptionBetweenPoliciesIsResumed(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	first, err := testLab(t).RunBatches(ctx, retriedBatch, trace.Policies, root, func(_ trace.Policy, settled, total int) {
		if settled == total {
			cancel()
		}
	})
	if err != nil || len(first) != 1 || first[0].Policy != trace.Unkeyed || first[0].Status != trace.Complete {
		t.Fatalf("%d runs with %v, want one complete unkeyed run", len(first), err)
	}
	second, err := testLab(t).RunBatches(t.Context(), retriedBatch, trace.Policies, root, ignoreProgress)
	if err != nil || len(second) != 2 {
		t.Fatalf("%d runs with %v, want two", len(second), err)
	}
	if !second[0].Resumed || len(second[0].Events) != 0 {
		t.Errorf("unkeyed resumed %t with %d events, want nothing repeated", second[0].Resumed, len(second[0].Events))
	}
	if second[1].Resumed || second[1].Summary.Done != retriedBatch.Jobs || countEvents(second[1], trace.Enqueued) != retriedBatch.Jobs {
		t.Errorf("keyed resumed %t with %d done, want a new complete run", second[1].Resumed, second[1].Summary.Done)
	}
}

func TestWaitingPolicyStaysLocked(t *testing.T) {
	root := t.TempDir()
	var nested error
	_, err := testLab(t).RunBatches(t.Context(), retriedBatch, trace.Policies, root, func(policy trace.Policy, _, _ int) {
		if policy == trace.Unkeyed {
			_, nested = testLab(t).RunBatches(t.Context(), retriedBatch, []trace.Policy{trace.Keyed}, root, ignoreProgress)
		}
	})
	if err != nil || nested == nil || !strings.Contains(nested.Error(), "keyed is in use by another batch") {
		t.Errorf("batch ended with %v and the nested one with %v, want only the nested one refused", err, nested)
	}
}

func TestCancellationDuringChecksStartsNothing(t *testing.T) {
	directory := workspace(t, trace.Keyed)
	runBatch(t.Context(), t, retriedBatch, directory, ignoreProgress)
	before := readFiles(t, directory)
	stopped, stop := context.WithCancel(t.Context())
	stop()
	runs, err := testLab(t).RunBatches(stopped, retriedBatch, []trace.Policy{trace.Keyed}, filepath.Dir(directory), ignoreProgress)
	if len(runs) > 0 || !errors.Is(err, context.Canceled) {
		t.Errorf("%d runs with %v, want context.Canceled", len(runs), err)
	}
	if !maps.Equal(before, readFiles(t, directory)) {
		t.Error("files changed")
	}
}
