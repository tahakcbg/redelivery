package lab_test

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tahakcbg/redelivery/internal/lab"
	"github.com/tahakcbg/redelivery/internal/trace"
)

var tinyBatch = lab.Batch{Seed: 1, Jobs: 4, Workers: 1, MaxAttempts: 1, Lease: time.Second}

const tinyManifest = `{"policy":"unkeyed","batch":{"seed":1,"jobs":4,"workers":1,"fault_rate":0,"max_attempts":1,"lease":1000000000}}`

func readFiles(t *testing.T, directory string) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	files := make(map[string]string)
	for _, entry := range entries {
		if entry.IsDir() {
			files[entry.Name()] = "directory"
			continue
		}
		content, err := os.ReadFile(filepath.Join(directory, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		files[entry.Name()] = string(content)
	}
	return files
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func remove(t *testing.T, directory string, names ...string) {
	t.Helper()
	for _, name := range names {
		if err := os.Remove(filepath.Join(directory, name)); err != nil {
			t.Fatal(err)
		}
	}
}

func execSQL(t *testing.T, path, statement string) {
	t.Helper()
	db := openDatabase(t, path)
	_, err := db.ExecContext(t.Context(), statement)
	if err := errors.Join(err, db.Close()); err != nil {
		t.Fatal(err)
	}
}

func TestDamagedWorkspacesAreRefusedUnchanged(t *testing.T) {
	tests := map[string]struct {
		damage  func(t *testing.T, directory string)
		message string
	}{
		"queue missing":    {func(t *testing.T, d string) { remove(t, d, "queue.db") }, "queue.db is missing"},
		"ledger missing":   {func(t *testing.T, d string) { remove(t, d, "ledger.db") }, "ledger.db is missing"},
		"both missing":     {func(t *testing.T, d string) { remove(t, d, "queue.db", "ledger.db") }, "is missing"},
		"manifest missing": {func(t *testing.T, d string) { remove(t, d, "workload.json") }, "no workload record"},
		"orphan ledger":    {func(t *testing.T, d string) { remove(t, d, "workload.json", "queue.db") }, "it has ledger.db but no workload record"},
		"queue empty":      {func(t *testing.T, d string) { writeFile(t, d+"/queue.db", "") }, "queue.db is empty"},
		"ledger empty":     {func(t *testing.T, d string) { writeFile(t, d+"/ledger.db", "") }, "ledger.db is empty"},
		"queue garbage":    {func(t *testing.T, d string) { writeFile(t, d+"/queue.db", strings.Repeat("x", 8192)) }, "not a database"},
		"ledger garbage":   {func(t *testing.T, d string) { writeFile(t, d+"/ledger.db", strings.Repeat("x", 8192)) }, "not a database"},
		"manifest garbage": {func(t *testing.T, d string) { writeFile(t, d+"/workload.json", "{") }, "workload.json is unreadable"},
		"queue is a folder": {func(t *testing.T, d string) {
			remove(t, d, "queue.db")
			if err := os.Mkdir(filepath.Join(d, "queue.db"), 0o700); err != nil {
				t.Fatal(err)
			}
		}, "queue.db is not a regular file"},
		"ledger is a link": {func(t *testing.T, d string) {
			outside := filepath.Join(t.TempDir(), "ledger.db")
			if err := errors.Join(os.Rename(filepath.Join(d, "ledger.db"), outside), os.Symlink(outside, filepath.Join(d, "ledger.db"))); err != nil {
				t.Fatal(err)
			}
		}, "ledger.db is not a regular file"},
		"queue has two names": {func(t *testing.T, d string) {
			if err := os.Link(filepath.Join(d, "queue.db"), filepath.Join(t.TempDir(), "copy.db")); err != nil {
				t.Fatal(err)
			}
		}, "queue.db has another hard link"},
		"draft has two names": {func(t *testing.T, d string) {
			other := filepath.Join(t.TempDir(), "notes.txt")
			writeFile(t, other, "notes")
			if err := os.Link(other, filepath.Join(d, "workload.json.draft")); err != nil {
				t.Fatal(err)
			}
		}, "workload.json.draft has another hard link"},
		"stores swapped": {func(t *testing.T, d string) {
			queue, ledger, held := filepath.Join(d, "queue.db"), filepath.Join(d, "ledger.db"), filepath.Join(d, "held")
			if err := errors.Join(os.Rename(queue, held), os.Rename(ledger, queue), os.Rename(held, ledger)); err != nil {
				t.Fatal(err)
			}
		}, "no such table"},
		"broken page": {func(t *testing.T, d string) {
			content := []byte(readFiles(t, d)["ledger.db"])
			for i := 4096; i < 4096+512; i++ {
				content[i] = 0xFF
			}
			writeFile(t, d+"/ledger.db", string(content))
		}, "ledger is damaged"},
		"ledger emptied": {func(t *testing.T, d string) {
			execSQL(t, d+"/ledger.db", "DELETE FROM entries")
		}, "marks req-00001 done, but the ledger has no entry"},
		"queue reset": {func(t *testing.T, d string) {
			execSQL(t, d+"/queue.db", "DELETE FROM attempts; UPDATE jobs SET state = 'pending', attempts = 0, available_at = 0")
		}, "1 entries for req-00001, but the queue records 0 attempts"},
		"job lost": {func(t *testing.T, d string) {
			execSQL(t, d+"/queue.db", "DELETE FROM attempts WHERE job_id = 'req-00004'; DELETE FROM jobs WHERE position = 4")
		}, "queue holds 3 jobs, workload has 4"},
		"unknown request": {func(t *testing.T, d string) {
			execSQL(t, d+"/ledger.db", "UPDATE entries SET request_id = 'other' WHERE position = 1")
		}, "1 unknown requests"},
		"ran while preparing": {func(t *testing.T, d string) {
			writeFile(t, d+"/workload.json", strings.TrimSuffix(tinyManifest, "}")+`,"preparing":true}`)
		}, "ran before the workspace was ready"},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			directory := workspace(t, trace.Unkeyed)
			runBatch(t.Context(), t, tinyBatch, directory, ignoreProgress)
			test.damage(t, directory)
			before := readFiles(t, directory)
			_, err := tryBatch(t.Context(), testLab(t), tinyBatch, directory, ignoreProgress)
			if err == nil || !strings.Contains(err.Error(), test.message) || !strings.Contains(err.Error(), "cannot use "+directory) {
				t.Errorf("error = %v, want one about %s with %q", err, directory, test.message)
			}
			if after := readFiles(t, directory); !maps.Equal(before, after) {
				t.Errorf("files changed: %d before, %d after", len(before), len(after))
			}
		})
	}
}

func TestInaccessibleStateIsRefusedAndKept(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores file permissions")
	}
	for _, name := range []string{"queue.db", "ledger.db", "workload.json"} {
		t.Run(name, func(t *testing.T) {
			directory := workspace(t, trace.Unkeyed)
			runBatch(t.Context(), t, tinyBatch, directory, ignoreProgress)
			before := readFiles(t, directory)
			path := filepath.Join(directory, name)
			if err := os.Chmod(path, 0); err != nil {
				t.Fatal(err)
			}
			_, err := tryBatch(t.Context(), testLab(t), tinyBatch, directory, ignoreProgress)
			if err == nil || !strings.Contains(err.Error(), "cannot use "+directory) || !strings.Contains(err.Error(), name) {
				t.Errorf("error = %v, want one naming %s", err, name)
			}
			if err := os.Chmod(path, 0o600); err != nil {
				t.Fatal(err)
			}
			if !maps.Equal(before, readFiles(t, directory)) {
				t.Error("files changed")
			}
			if run := runBatch(t.Context(), t, tinyBatch, directory, ignoreProgress); !run.Resumed || run.Summary.Done != tinyBatch.Jobs {
				t.Errorf("after restoring access: resumed %t with %d done", run.Resumed, run.Summary.Done)
			}
		})
	}
}

func TestInterruptedPreparationIsFinished(t *testing.T) {
	preparing := strings.TrimSuffix(tinyManifest, "}") + `,"preparing":true}`
	enqueued := func(t *testing.T, directory string) {
		execSQL(t, directory+"/queue.db", "DELETE FROM attempts; UPDATE jobs SET state = 'pending', attempts = 0, available_at = 0")
	}
	tests := map[string]func(t *testing.T, directory string){
		"before the databases": func(t *testing.T, d string) { remove(t, d, "queue.db", "ledger.db") },
		"empty queue file": func(t *testing.T, d string) {
			remove(t, d, "ledger.db")
			writeFile(t, d+"/queue.db", "")
		},
		"queue without jobs": func(t *testing.T, d string) {
			remove(t, d, "ledger.db")
			execSQL(t, d+"/queue.db", "DELETE FROM attempts; DELETE FROM jobs")
		},
		"queue without all tables": func(t *testing.T, d string) {
			remove(t, d, "ledger.db")
			execSQL(t, d+"/queue.db", "DROP TABLE attempts; DELETE FROM jobs")
		},
		"empty stores": func(t *testing.T, d string) {
			execSQL(t, d+"/queue.db", "DELETE FROM attempts; DELETE FROM jobs")
			execSQL(t, d+"/ledger.db", "DELETE FROM entries")
		},
		"jobs queued": func(t *testing.T, d string) {
			enqueued(t, d)
			execSQL(t, d+"/ledger.db", "DELETE FROM entries")
		},
		"stale draft": func(t *testing.T, d string) {
			enqueued(t, d)
			execSQL(t, d+"/ledger.db", "DELETE FROM entries")
			writeFile(t, d+"/workload.json.draft", "{")
		},
	}
	for name, rewind := range tests {
		t.Run(name, func(t *testing.T) {
			directory := workspace(t, trace.Unkeyed)
			runBatch(t.Context(), t, tinyBatch, directory, ignoreProgress)
			rewind(t, directory)
			writeFile(t, directory+"/workload.json", preparing)
			run := runBatch(t.Context(), t, tinyBatch, directory, ignoreProgress)
			if run.Resumed || run.Status != trace.Complete || countEvents(run, trace.Enqueued) != tinyBatch.Jobs {
				t.Errorf("resumed %t, status %s, %d jobs queued", run.Resumed, run.Status, countEvents(run, trace.Enqueued))
			}
			if rows := ledgerRows(t, directory); len(rows) != tinyBatch.Jobs || run.Summary.DuplicatedJobs != 0 {
				t.Errorf("%d requests recorded, %d duplicated, want %d and 0", len(rows), run.Summary.DuplicatedJobs, tinyBatch.Jobs)
			}
			if got := readFiles(t, directory)["workload.json"]; got != tinyManifest {
				t.Errorf("workload record = %s, want %s", got, tinyManifest)
			}
		})
	}
}

func TestInconsistentPreparationIsRefusedUnchanged(t *testing.T) {
	const forgetJobs = "DELETE FROM attempts; DELETE FROM jobs"
	tests := map[string]struct {
		rewind  func(t *testing.T, directory string)
		message string
	}{
		"entries beside an empty queue": {func(t *testing.T, d string) {
			execSQL(t, d+"/queue.db", forgetJobs)
		}, "ledger.db holds records, but no worker has started"},
		"entries beside a missing queue": {func(t *testing.T, d string) {
			remove(t, d, "queue.db")
		}, "ledger.db holds records, but no worker has started"},
		"entries beside an untouched queue": {func(t *testing.T, d string) {
			execSQL(t, d+"/queue.db", "DELETE FROM attempts; UPDATE jobs SET state = 'pending', attempts = 0, available_at = 0")
		}, "ledger.db holds records, but no worker has started"},
		"attempts without jobs": {func(t *testing.T, d string) {
			remove(t, d, "ledger.db")
			execSQL(t, d+"/queue.db", "DELETE FROM jobs")
		}, "refer to rows that do not exist"},
		"some jobs missing": {func(t *testing.T, d string) {
			remove(t, d, "ledger.db")
			execSQL(t, d+"/queue.db", "DELETE FROM attempts; DELETE FROM jobs WHERE position > 2; UPDATE jobs SET state = 'pending', attempts = 0, available_at = 0")
		}, "queue holds 2 jobs, workload has 4"},
		"ledger in place of the queue": {func(t *testing.T, d string) {
			if err := os.Rename(filepath.Join(d, "ledger.db"), filepath.Join(d, "queue.db")); err != nil {
				t.Fatal(err)
			}
		}, "no such table"},
		"log without its queue": {func(t *testing.T, d string) {
			remove(t, d, "queue.db", "ledger.db")
			writeFile(t, d+"/queue.db-wal", "changes")
		}, "queue.db-wal holds changes, but queue.db is missing or empty"},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			directory := workspace(t, trace.Unkeyed)
			runBatch(t.Context(), t, tinyBatch, directory, ignoreProgress)
			test.rewind(t, directory)
			writeFile(t, directory+"/workload.json", strings.TrimSuffix(tinyManifest, "}")+`,"preparing":true}`)
			before := readFiles(t, directory)
			_, err := tryBatch(t.Context(), testLab(t), tinyBatch, directory, ignoreProgress)
			if err == nil || !strings.Contains(err.Error(), test.message) || !strings.Contains(err.Error(), "cannot use "+directory) {
				t.Errorf("error = %v, want one about %s with %q", err, directory, test.message)
			}
			if after := readFiles(t, directory); !maps.Equal(before, after) {
				t.Errorf("files changed: %d before, %d after", len(before), len(after))
			}
		})
	}
}

func TestEmptyWorkloadRecordStartsANewBatch(t *testing.T) {
	directory := workspace(t, trace.Unkeyed)
	writeFile(t, directory+"/workload.json", "")
	if run := runBatch(t.Context(), t, tinyBatch, directory, ignoreProgress); run.Resumed || run.Summary.Done != tinyBatch.Jobs {
		t.Errorf("resumed %t with %d jobs done", run.Resumed, run.Summary.Done)
	}
}

func TestOnlyOneBatchPreparesAWorkspace(t *testing.T) {
	directory := workspace(t, trace.Unkeyed)
	laboratory := testLab(t)
	start := make(chan struct{})
	failures := make([]error, 4)
	var group sync.WaitGroup
	for i := range failures {
		group.Go(func() {
			<-start
			_, failures[i] = tryBatch(t.Context(), laboratory, tinyBatch, directory, ignoreProgress)
		})
	}
	close(start)
	group.Wait()
	succeeded := 0
	for _, err := range failures {
		if err == nil {
			succeeded++
		} else if !strings.Contains(err.Error(), "in use by another batch") {
			t.Errorf("error = %v, want the directory to be in use", err)
		}
	}
	if succeeded == 0 {
		t.Error("no batch ran")
	}
	for id, units := range ledgerRows(t, directory) {
		if len(units) != 1 {
			t.Errorf("%s has %d entries, want 1", id, len(units))
		}
	}
}
