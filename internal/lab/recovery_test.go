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

const loseFirstAcknowledgement = `
	UPDATE attempts SET outcome = NULL, finished_at = NULL, claimed_at = 0 WHERE job_id = 'req-00001';
	UPDATE jobs SET state = 'leased', available_at = 1000000,
		token = (SELECT token FROM attempts WHERE job_id = 'req-00001') WHERE id = 'req-00001'`

func TestContradictingStoresAreRefusedUnchanged(t *testing.T) {
	tests := map[string]struct {
		policy           trace.Policy
		database, damage string
		message          string
	}{
		"key missing": {
			policy: trace.Keyed, database: "ledger.db", message: "an entry for req-00002 without its key",
			damage: "UPDATE entries SET idempotency_key = NULL WHERE request_id = 'req-00002'",
		},
		"key of another request": {
			policy: trace.Keyed, database: "ledger.db", message: "an entry for req-00002 without its key",
			damage: "UPDATE entries SET idempotency_key = 'req-2' WHERE request_id = 'req-00002'",
		},
		"second entry without a key": {
			policy: trace.Keyed, database: "ledger.db", message: "2 entries for req-00002, but the queue records 1 attempts",
			damage: "INSERT INTO entries (request_id, units) SELECT request_id, units FROM entries WHERE request_id = 'req-00002'",
		},
		"key in an unkeyed ledger": {
			policy: trace.Unkeyed, database: "ledger.db", message: "an entry for req-00002 under a key",
			damage: "UPDATE entries SET idempotency_key = request_id WHERE request_id = 'req-00002'",
		},
		"wrong units": {
			policy: trace.Keyed, database: "ledger.db", message: "an entry for req-00002 that is not for its",
			damage: "UPDATE entries SET units = units + 1 WHERE request_id = 'req-00002'",
		},
		"other attempt limit": {
			policy: trace.Keyed, database: "queue.db", message: "req-00002 allows 9 attempts instead of 3",
			damage: "UPDATE jobs SET max_attempts = 9 WHERE id = 'req-00002'",
		},
		"history lost": {
			policy: trace.Keyed, database: "queue.db", message: "req-00002 counts 1 attempts, but its history has 0",
			damage: "DELETE FROM attempts WHERE job_id = 'req-00002'",
		},
		"history renumbered": {
			policy: trace.Keyed, database: "queue.db", message: "req-00002 counts 1 attempts, but its history has 1",
			damage: "UPDATE attempts SET number = 2 WHERE job_id = 'req-00002'",
		},
		"done without an acknowledgement": {
			policy: trace.Keyed, database: "queue.db", message: "req-00002 is done after 1 of 3 attempts, but the last one is released",
			damage: "UPDATE attempts SET outcome = 'released' WHERE job_id = 'req-00002'",
		},
		"pending after an acknowledgement": {
			policy: trace.Keyed, database: "queue.db", message: "req-00002 is pending after 1 of 3 attempts, but the last one is acknowledged",
			damage: "UPDATE jobs SET state = 'pending' WHERE id = 'req-00002'",
		},
		"dead with attempts left": {
			policy: trace.Keyed, database: "queue.db", message: "req-00002 is dead after 1 of 3 attempts, but the last one is released",
			damage: "UPDATE jobs SET state = 'dead' WHERE id = 'req-00002'; UPDATE attempts SET outcome = 'released' WHERE job_id = 'req-00002'",
		},
		"pending with no attempts left": {
			policy: trace.Keyed, database: "queue.db", message: "req-00002 is pending after 3 of 3 attempts",
			damage: `UPDATE jobs SET state = 'pending', attempts = 3 WHERE id = 'req-00002';
				UPDATE attempts SET outcome = 'released' WHERE job_id = 'req-00002';
				INSERT INTO attempts SELECT job_id, 2, token, worker, 0, 0, 'released' FROM attempts WHERE job_id = 'req-00002';
				INSERT INTO attempts SELECT job_id, 3, token, worker, 0, 0, 'released' FROM attempts WHERE job_id = 'req-00002' AND number = 1`,
		},
		"retried after an acknowledgement": {
			policy: trace.Keyed, database: "queue.db", message: "req-00002 was retried after an attempt that ended it",
			damage: `INSERT INTO attempts SELECT job_id, 2, token, worker, 0, 0, 'acknowledged' FROM attempts WHERE job_id = 'req-00002';
				UPDATE jobs SET attempts = 2 WHERE id = 'req-00002'`,
		},
		"leased with another token": {
			policy: trace.Keyed, database: "queue.db", message: "req-00001 is leased after 1 of 3 attempts",
			damage: loseFirstAcknowledgement + "; UPDATE jobs SET token = 'other' WHERE id = 'req-00001'",
		},
		"lease that never ends": {
			policy: trace.Keyed, database: "queue.db", message: "req-00001 is due at a time that its history does not explain",
			damage: loseFirstAcknowledgement + "; UPDATE jobs SET available_at = 4000000000000000 WHERE id = 'req-00001'",
		},
		"retry that never comes": {
			policy: trace.Keyed, database: "queue.db", message: "req-00002 is due at a time that its history does not explain",
			damage: `UPDATE jobs SET state = 'pending', available_at = 4000000000000000 WHERE id = 'req-00002';
				UPDATE attempts SET outcome = 'released' WHERE job_id = 'req-00002'`,
		},
		"first attempt that never comes": {
			policy: trace.Keyed, database: "queue.db", message: "req-00002 is due at a time that its history does not explain",
			damage: `DELETE FROM attempts;
				UPDATE jobs SET state = 'pending', attempts = 0, available_at = iif(id = 'req-00002', 4000000000000000, 0)`,
		},
		"only untouched job never comes": {
			policy: trace.Keyed, database: "queue.db", message: "req-00002 is due at a time that its history does not explain",
			damage: `DELETE FROM attempts WHERE job_id = 'req-00002';
				UPDATE jobs SET state = 'pending', attempts = 0, available_at = 4000000000000000 WHERE id = 'req-00002'`,
		},
		"attempt of an unknown job": {
			policy: trace.Keyed, database: "queue.db", message: "1 rows refer to rows that do not exist",
			damage: "INSERT INTO attempts VALUES ('req-9', 1, 'token', 'worker', 0, NULL, NULL)",
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			directory := workspace(t, test.policy)
			runBatch(t.Context(), t, retriedBatch, directory, ignoreProgress)
			execSQL(t, filepath.Join(directory, test.database), test.damage)
			before := readFiles(t, directory)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			_, err := tryBatch(ctx, testLab(t), retriedBatch, directory, ignoreProgress)
			if err == nil || !strings.Contains(err.Error(), test.message) || !strings.Contains(err.Error(), "cannot use "+directory) {
				t.Errorf("error = %v, want one about %s with %q", err, directory, test.message)
			}
			if !maps.Equal(before, readFiles(t, directory)) {
				t.Error("files changed")
			}
		})
	}
}

func TestLostAcknowledgementIsRetriedOnResume(t *testing.T) {
	for policy, entries := range map[trace.Policy]int{trace.Keyed: 1, trace.Unkeyed: 2} {
		t.Run(string(policy), func(t *testing.T) {
			directory := workspace(t, policy)
			runBatch(t.Context(), t, retriedBatch, directory, ignoreProgress)
			execSQL(t, filepath.Join(directory, "queue.db"), loseFirstAcknowledgement)
			for _, sent := range []int{1, 0} {
				run := runBatch(t.Context(), t, retriedBatch, directory, ignoreProgress)
				if !run.Resumed || run.Summary.Done != retriedBatch.Jobs || countEvents(run, trace.Sent) != sent {
					t.Errorf("resumed %t with %d done after %d requests, want %d", run.Resumed, run.Summary.Done, countEvents(run, trace.Sent), sent)
				}
				if run.Jobs[0].Attempts != 2 || run.Jobs[0].Entries != entries {
					t.Errorf("%d attempts left %d entries, want 2 and %d", run.Jobs[0].Attempts, run.Jobs[0].Entries, entries)
				}
			}
		})
	}
}

func TestFinishedPolicySurvivesAFailureOfTheNextOne(t *testing.T) {
	executable := filepath.Join(t.TempDir(), "worker")
	if err := os.Symlink(testLab(t).Executable, executable); err != nil {
		t.Fatal(err)
	}
	var removed error
	removeWhenDone := func(_ trace.Policy, settled, total int) {
		if settled == total {
			removed = errors.Join(removed, os.Remove(executable))
		}
	}
	runs, err := lab.Lab{Executable: executable}.RunBatches(t.Context(), retriedBatch, trace.Policies, t.TempDir(), removeWhenDone)
	if removed != nil {
		t.Fatal(removed)
	}
	if err == nil || !strings.Contains(err.Error(), "worker slot") {
		t.Errorf("error = %v, want a worker slot failure", err)
	}
	if len(runs) != 1 || runs[0].Policy != trace.Policies[0] || runs[0].Summary.Done != retriedBatch.Jobs {
		t.Errorf("%d runs returned, want the finished one", len(runs))
	}
}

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
			execSQL(t, root+"/keyed/ledger.db", "UPDATE entries SET idempotency_key = NULL")
		}, "without its key"},
		"damaged after an interrupted preparation": {retriedBatch, func(t *testing.T, root string) {
			writeFile(t, root+"/keyed/queue.db", "")
			if err := os.Mkdir(root+"/unkeyed", 0o700); err != nil {
				t.Fatal(err)
			}
			writeFile(t, root+"/unkeyed/workload.json",
				`{"policy":"unkeyed","batch":{"seed":1,"jobs":4,"workers":1,"fault_rate":0,"max_attempts":3,"lease":1000000000},"preparing":true}`)
		}, "queue.db is empty"},
		"inconsistent preparation after a valid one": {retriedBatch, func(t *testing.T, root string) {
			rewindToPreparing(t, root+"/keyed")
			if err := os.Mkdir(root+"/unkeyed", 0o700); err != nil {
				t.Fatal(err)
			}
			writeFile(t, root+"/unkeyed/workload.json",
				strings.Replace(readFiles(t, root+"/keyed")["workload.json"], "keyed", "unkeyed", 1))
		}, "ledger.db holds records, but no worker has started"},
		"inconsistent preparation after a new workspace": {retriedBatch, func(t *testing.T, root string) {
			rewindToPreparing(t, root+"/keyed")
		}, "ledger.db holds records, but no worker has started"},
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

// rewindToPreparing leaves the entries of a finished run behind an empty queue.
func rewindToPreparing(t *testing.T, directory string) {
	t.Helper()
	execSQL(t, directory+"/queue.db", "DELETE FROM attempts; DELETE FROM jobs")
	manifest := strings.TrimSuffix(readFiles(t, directory)["workload.json"], "}")
	writeFile(t, directory+"/workload.json", manifest+`,"preparing":true}`)
}

func TestEveryInterruptedPreparationIsFinished(t *testing.T) {
	root := t.TempDir()
	if _, err := testLab(t).RunBatches(t.Context(), retriedBatch, trace.Policies, root, ignoreProgress); err != nil {
		t.Fatal(err)
	}
	for _, policy := range trace.Policies {
		directory := filepath.Join(root, string(policy))
		rewindToPreparing(t, directory)
		execSQL(t, directory+"/ledger.db", "DELETE FROM entries")
	}
	runs, err := testLab(t).RunBatches(t.Context(), retriedBatch, trace.Policies, root, ignoreProgress)
	if err != nil || len(runs) != len(trace.Policies) {
		t.Fatalf("%d runs with %v, want one per policy", len(runs), err)
	}
	for _, run := range runs {
		if run.Resumed || run.Summary.Done != retriedBatch.Jobs || countEvents(run, trace.Enqueued) != retriedBatch.Jobs {
			t.Errorf("%s resumed %t with %d done, want a new complete run", run.Policy, run.Resumed, run.Summary.Done)
		}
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
