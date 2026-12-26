package main

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/tahakcbg/redelivery/internal/trace"
)

const (
	runAsProgram = "REDELIVERY_TEST_PROGRAM"
	deadline     = 30 * time.Second
	pollInterval = 5 * time.Millisecond
)

func TestMain(m *testing.M) {
	if os.Getenv(runAsProgram) != "" {
		os.Exit(run())
	}
	os.Exit(m.Run())
}

type program struct {
	command        *exec.Cmd
	stdout, stderr bytes.Buffer
	temporary      string
}

func prepare(t *testing.T, args ...string) *program {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*deadline)
	t.Cleanup(cancel)
	p := &program{command: exec.CommandContext(ctx, executable, args...), temporary: t.TempDir()}
	p.command.Env = append(os.Environ(), runAsProgram+"=1", "GORACE=atexit_sleep_ms=0", "TMPDIR="+p.temporary)
	p.command.Stdout = &p.stdout
	p.command.Stderr = &p.stderr
	return p
}

func (p *program) wait(t *testing.T) int {
	t.Helper()
	var exit *exec.ExitError
	if err := p.command.Wait(); err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	return p.command.ProcessState.ExitCode()
}

func execute(t *testing.T, args ...string) (program *program, code int) {
	t.Helper()
	p := prepare(t, args...)
	if err := p.command.Start(); err != nil {
		t.Fatal(err)
	}
	return p, p.wait(t)
}

// signal needs distinct signals: the kernel may merge two equal pending ones.
func (p *program) signal(t *testing.T, signals ...os.Signal) {
	t.Helper()
	for _, signal := range signals {
		if err := p.command.Process.Signal(signal); err != nil {
			t.Fatal(err)
		}
	}
}

func (p *program) expectNoTemporaryFiles(t *testing.T) {
	t.Helper()
	left, err := os.ReadDir(p.temporary)
	if err != nil {
		t.Fatal(err)
	}
	if len(left) > 0 {
		t.Errorf("%d temporary entries left behind, first is %s", len(left), left[0].Name())
	}
}

func eventually(t *testing.T, what string, condition func() bool) {
	t.Helper()
	for limit := time.Now().Add(deadline); time.Now().Before(limit); time.Sleep(pollInterval) {
		if condition() {
			return
		}
	}
	t.Fatalf("gave up waiting until %s", what)
}

func countRows(t *testing.T, path, query string) int {
	t.Helper()
	if _, err := os.Stat(path); err != nil {
		return 0
	}
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=busy_timeout(1000)")
	if err != nil {
		t.Fatal(err)
	}
	var rows int
	queryErr := db.QueryRowContext(t.Context(), query).Scan(&rows)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if queryErr != nil {
		return 0
	}
	return rows
}

func execSQL(t *testing.T, path, statement string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.ExecContext(t.Context(), statement)
	if err := errors.Join(err, db.Close()); err != nil {
		t.Fatal(err)
	}
}

func children(t *testing.T, parent int) []int {
	t.Helper()
	var listed []byte
	eventually(t, "a worker is running", func() bool {
		var err error
		listed, err = exec.CommandContext(t.Context(), "pgrep", "-P", strconv.Itoa(parent)).Output()
		return err == nil
	})
	var found []int
	for field := range strings.FieldsSeq(string(listed)) {
		pid, err := strconv.Atoi(field)
		if err != nil {
			t.Fatal(err)
		}
		found = append(found, pid)
	}
	return found
}

func loadTrace(t *testing.T, path string) trace.Document {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	document, err := trace.Decode(file)
	if err := errors.Join(err, file.Close()); err != nil {
		t.Fatal(err)
	}
	return document
}

func TestRunSavesATraceThatVerifyReproduces(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trace.json")
	recorded, code := execute(t, "run", "close-after-write", "--trace", path)
	if code != 0 {
		t.Fatalf("run exited %d: %s", code, recorded.stderr.String())
	}
	recorded.expectNoTemporaryFiles(t)
	verified, code := execute(t, "verify", path)
	if code != 0 {
		t.Fatalf("verify exited %d: %s", code, verified.stderr.String())
	}
	if recorded.stdout.String() != verified.stdout.String() {
		t.Errorf("run printed\n%s\nverify printed\n%s", recorded.stdout.String(), verified.stdout.String())
	}
	if runs := loadTrace(t, path).Runs; len(runs) != 2 || runs[0].Jobs[0].Entries != 2 || runs[1].Jobs[0].Entries != 1 {
		t.Errorf("trace does not hold 2 unkeyed and 1 keyed entries")
	}
}

func TestEveryScenarioAndPolicyRuns(t *testing.T) {
	all, code := execute(t, "run", "all")
	if code != 0 || strings.Count(all.stdout.String(), "\n") != 13 {
		t.Errorf("exit %d, output:\n%s%s", code, all.stdout.String(), all.stderr.String())
	}
	one, code := execute(t, "run", "none", "--policy", "keyed")
	if code != 0 || strings.Contains(one.stdout.String(), "unkeyed") {
		t.Errorf("exit %d, output:\n%s", code, one.stdout.String())
	}
}

func TestUsageErrors(t *testing.T) {
	tests := map[string][]string{
		"unknown command":              {"deploy"},
		"needs one scenario":           {"run"},
		"unknown scenario":             {"run", "meteor"},
		"unknown policy":               {"run", "none", "--policy", "sometimes"},
		"flag provided but not define": {"run", "none", "--target", "http://example.com"},
		"batch takes flags only":       {"batch", "extra"},
		"jobs must be between":         {"batch", "--jobs", "0"},
		"fault rate must be between":   {"batch", "--fault-rate", "NaN"},
		"at most one trace":            {"inspect", "a", "b"},
		"port must be between":         {"inspect", "--port", "70000"},
		"port must be":                 {"demo", "--port", "70000"},
		"verify needs one trace":       {"verify"},
		"demo takes no arguments":      {"demo", "extra"},
	}
	for message, args := range tests {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			p, code := execute(t, args...)
			if code != 2 || !strings.Contains(p.stderr.String(), message) {
				t.Errorf("exit %d with %q, want 2 with %q", code, p.stderr.String(), message)
			}
		})
	}
}

func TestHelpAndVersion(t *testing.T) {
	for _, args := range [][]string{{}, {"help"}, {"--help"}, {"batch", "--help"}, {"version"}} {
		p, code := execute(t, args...)
		if code != 0 || p.stdout.Len() == 0 || p.stderr.Len() != 0 {
			t.Errorf("%v: exit %d, %d bytes on stdout, stderr %q", args, code, p.stdout.Len(), p.stderr.String())
		}
	}
}

func TestUnreadableTracesFailClearly(t *testing.T) {
	directory := t.TempDir()
	write := func(name, content string) string {
		path := filepath.Join(directory, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	tests := map[string]string{
		filepath.Join(directory, "missing.json"): "no such file",
		write("empty.json", ""):                  "trace is empty",
		write("corrupt.json", "{"):               "not a Redelivery trace",
		write("future.json", `{"format":"redelivery-trace","version":9,"runs":[]}`): "unsupported trace version 9",
	}
	for path, message := range tests {
		for _, command := range []string{"verify", "inspect"} {
			p, code := execute(t, command, path)
			if code != 1 || !strings.Contains(p.stderr.String(), message) {
				t.Errorf("%s %s: exit %d with %q, want 1 with %q", command, filepath.Base(path), code, p.stderr.String(), message)
			}
		}
	}
}

func TestUnwritableTracePathFails(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing", "trace.json")
	for _, args := range [][]string{{"run", "none"}, {"demo"}, {"batch", "--jobs", "1"}} {
		p, code := execute(t, append(args, "--trace", missing)...)
		if code != 1 || !strings.Contains(p.stderr.String(), "save trace") {
			t.Errorf("%v: exit %d with %q, want 1 with a save error", args, code, p.stderr.String())
		}
		if p.stdout.Len() > 0 {
			t.Errorf("%v: ran before checking the trace path", args)
		}
	}
	p, code := execute(t, "run", "none", "--trace", t.TempDir())
	if code != 2 || !strings.Contains(p.stderr.String(), "not a regular file") || p.stdout.Len() > 0 {
		t.Errorf("exit %d with %q after printing %q, want 2 before running", code, p.stderr.String(), p.stdout.String())
	}
}

func snapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	files := make(map[string]string)
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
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

func TestTraceNeverReplacesBatchState(t *testing.T) {
	directory := t.TempDir()
	data := filepath.Join(directory, "state")
	batch := []string{"batch", "--jobs", "4", "--workers", "1", "--fault-rate", "0", "--data", data}
	if p, code := execute(t, batch...); code != 0 {
		t.Fatalf("exit %d: %s", code, p.stderr.String())
	}
	keyed, unkeyed := filepath.Join(data, "keyed"), filepath.Join(data, "unkeyed")
	folderLink, fileLink := filepath.Join(directory, "folder"), filepath.Join(directory, "trace.json")
	if err := errors.Join(os.Symlink(keyed, folderLink), os.Symlink(filepath.Join(keyed, "ledger.db"), fileLink)); err != nil {
		t.Fatal(err)
	}
	before := snapshot(t, data)

	onlyKeyed := append(slices.Clone(batch), "--policy", "keyed")
	tests := map[string]struct {
		command []string
		path    string
	}{
		"queue":            {batch, filepath.Join(keyed, "queue.db")},
		"ledger":           {batch, filepath.Join(unkeyed, "ledger.db")},
		"manifest":         {batch, filepath.Join(keyed, "workload.json")},
		"write-ahead log":  {batch, filepath.Join(keyed, "queue.db-wal")},
		"shared memory":    {batch, filepath.Join(keyed, "ledger.db-shm")},
		"rollback journal": {batch, filepath.Join(keyed, "ledger.db-journal")},
		"other policy":     {onlyKeyed, filepath.Join(unkeyed, "queue.db")},
		"unclean path":     {batch, data + "/keyed/../unkeyed/./queue.db"},
		"other case":       {batch, filepath.Join(keyed, "Queue.DB")},
		"linked folder":    {batch, filepath.Join(folderLink, "queue.db")},
		"linked file":      {batch, fileLink},
		"run command":      {[]string{"run", "none"}, filepath.Join(keyed, "workload.json")},
		"demo command":     {[]string{"demo"}, filepath.Join(unkeyed, "ledger.db")},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			p, code := execute(t, append(slices.Clone(test.command), "--trace", test.path)...)
			if code != 2 || !strings.Contains(p.stderr.String(), "batches keep their state there") || p.stdout.Len() > 0 {
				t.Errorf("exit %d with %q, want 2 before running", code, p.stderr.String())
			}
			if !maps.Equal(before, snapshot(t, data)) {
				t.Error("batch state changed")
			}
		})
	}

	for _, path := range []string{filepath.Join(data, "trace.json"), filepath.Join(keyed, "trace.json"), filepath.Join(directory, "queue.db")} {
		p, code := execute(t, append(slices.Clone(batch), "--trace", path)...)
		if code != 0 {
			t.Fatalf("%s: exit %d: %s", path, code, p.stderr.String())
		}
		for _, run := range loadTrace(t, path).Runs {
			if !run.Resumed || run.Summary.Entries != 4 || run.Summary.Done != 4 {
				t.Errorf("%s: resumed %t with %d done and %d entries, want 4 of each", run.ID, run.Resumed, run.Summary.Done, run.Summary.Entries)
			}
		}
	}
}

func TestTraceNeverReplacesAnIncompleteWorkspace(t *testing.T) {
	const record = `{"policy":"keyed","batch":{"seed":1,"jobs":1,"workers":1,"fault_rate":0,"max_attempts":5,"lease":2000000000}`
	tests := map[string]struct{ existing, content string }{
		"preparing":              {"workload.json", record + `,"preparing":true}`},
		"ready, databases gone":  {"workload.json", record + "}"},
		"damaged record":         {"workload.json", record[:40]},
		"unfinished draft":       {"workload.json.draft", record + "}"},
		"only a write-ahead log": {"queue.db-wal", "wal"},
		"only a gate":            {"queue.db-gate", ""},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			directory, alias := filepath.Join(root, "keyed"), filepath.Join(root, "alias")
			if err := errors.Join(os.Mkdir(directory, 0o700), os.Symlink(directory, alias),
				os.WriteFile(filepath.Join(directory, test.existing), []byte(test.content), 0o600)); err != nil {
				t.Fatal(err)
			}
			before := snapshot(t, directory)
			for _, path := range []string{
				filepath.Join(directory, "workload.json"), filepath.Join(directory, test.existing), filepath.Join(directory, "ledger.db-journal"),
				filepath.Join(alias, "workload.json"), directory + "/../keyed/./WORKLOAD.json",
			} {
				p, code := execute(t, "run", "none", "--trace", path)
				if code != 2 || !strings.Contains(p.stderr.String(), "batches keep their state there") || p.stdout.Len() > 0 {
					t.Errorf("%s: exit %d with %q, want 2 before running", path, code, p.stderr.String())
				}
			}
			if !maps.Equal(before, snapshot(t, directory)) {
				t.Error("files changed")
			}
			if p, code := execute(t, "run", "none", "--trace", filepath.Join(directory, "trace.json")); code != 0 {
				t.Errorf("unreserved name: exit %d with %q", code, p.stderr.String())
			}
		})
	}
}

func TestTraceMayUseAReservedNameElsewhere(t *testing.T) {
	directory := t.TempDir()
	for _, name := range []string{"workload.json", "workload.json", "queue.db", "keyed"} {
		if p, code := execute(t, "run", "none", "--trace", filepath.Join(directory, name)); code != 0 {
			t.Errorf("%s: exit %d with %q", name, code, p.stderr.String())
		}
	}
}

func TestSavingATraceLeavesOtherHardLinksAlone(t *testing.T) {
	directory := t.TempDir()
	original, link := filepath.Join(directory, "original"), filepath.Join(directory, "trace.json")
	if err := errors.Join(os.WriteFile(original, []byte("kept"), 0o600), os.Link(original, link)); err != nil {
		t.Fatal(err)
	}
	if p, code := execute(t, "run", "none", "--trace", link); code != 0 {
		t.Fatalf("exit %d: %s", code, p.stderr.String())
	}
	if content, err := os.ReadFile(original); err != nil || string(content) != "kept" {
		t.Errorf("original holds %q, %v", content, err)
	}
	loadTrace(t, link)
}

func TestTraceCannotTakeThePlaceOfAPolicyDirectory(t *testing.T) {
	for _, policy := range []string{"keyed", "unkeyed"} {
		data := t.TempDir()
		p, code := execute(t, "batch", "--jobs", "1", "--policy", "unkeyed", "--data", data, "--trace", filepath.Join(data, policy))
		if code != 2 || !strings.Contains(p.stderr.String(), "batches keep their state there") || p.stdout.Len() > 0 {
			t.Errorf("%s: exit %d with %q, want 2 before running", policy, code, p.stderr.String())
		}
	}
}

func TestTraceIsWrittenThroughALink(t *testing.T) {
	directory := t.TempDir()
	target, link := filepath.Join(directory, "target.json"), filepath.Join(directory, "link.json")
	if err := errors.Join(os.WriteFile(target, nil, 0o600), os.Symlink(target, link)); err != nil {
		t.Fatal(err)
	}
	if p, code := execute(t, "run", "none", "--trace", link); code != 0 {
		t.Fatalf("exit %d: %s", code, p.stderr.String())
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("link was replaced: %v", err)
	}
	loadTrace(t, target)
}

func TestBatchReplacesAnUnexpectedlyKilledWorker(t *testing.T) {
	const jobs = 600
	data := t.TempDir()
	path := filepath.Join(data, "trace.json")
	batch := prepare(t, "batch", "--jobs", strconv.Itoa(jobs), "--fault-rate", "0", "--workers", "3",
		"--policy", "keyed", "--lease", "1s", "--data", data, "--trace", path)
	if err := batch.command.Start(); err != nil {
		t.Fatal(err)
	}
	eventually(t, "some jobs are done", func() bool {
		return countRows(t, filepath.Join(data, "keyed", "queue.db"), "SELECT count(*) FROM jobs WHERE state = 'done'") >= 10
	})
	if err := syscall.Kill(children(t, batch.command.Process.Pid)[0], syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	if code := batch.wait(t); code != 0 {
		t.Fatalf("exit %d: %s", code, batch.stderr.String())
	}
	run := loadTrace(t, path).Runs[0]
	if run.Summary.Done != jobs || run.Summary.Entries != jobs || run.Summary.MissingJobs != 0 {
		t.Errorf("done %d, entries %d, missing %d, want %d, %d, 0",
			run.Summary.Done, run.Summary.Entries, run.Summary.MissingJobs, jobs, jobs)
	}
	replacements := 0
	for _, event := range run.Events {
		if event.Kind == trace.Claimed && strings.HasSuffix(event.Worker, ".2") {
			replacements++
		}
	}
	if replacements == 0 {
		t.Error("no replacement worker claimed a job")
	}
}

// failSecondPolicy runs both policies and breaks the second workspace after both
// were checked, while the first one is still running.
func failSecondPolicy(t *testing.T, path string, meanwhile func()) *program {
	t.Helper()
	data := t.TempDir()
	batch := prepare(t, "batch", "--jobs", "20", "--fault-rate", "1", "--lease", "2s", "--data", data, "--trace", path)
	if err := batch.command.Start(); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the first policy is running", func() bool {
		return countRows(t, filepath.Join(data, "unkeyed", "queue.db"), "SELECT count(*) FROM attempts") > 0
	})
	if err := os.Mkdir(filepath.Join(data, "keyed", "queue.db"), 0o700); err != nil {
		t.Fatal(err)
	}
	meanwhile()
	if code := batch.wait(t); code != 1 || !strings.Contains(batch.stderr.String(), filepath.Join(data, "keyed")) {
		t.Errorf("exit %d with %q, want 1 and the policy that failed", code, batch.stderr.String())
	}
	return batch
}

func TestFailureOfOnePolicyKeepsTheResultsOfTheOther(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trace.json")
	batch := failSecondPolicy(t, path, func() {})
	runs := loadTrace(t, path).Runs
	if len(runs) != 1 || runs[0].Policy != trace.Unkeyed || runs[0].Status != trace.Complete {
		t.Errorf("%d runs saved, want the finished one", len(runs))
	}
	if !strings.Contains(batch.stdout.String(), "unkeyed") {
		t.Error("the finished run was not printed")
	}
}

func TestFailedSaveDoesNotHideAFailedPolicy(t *testing.T) {
	directory := t.TempDir()
	batch := failSecondPolicy(t, filepath.Join(directory, "queue.db"), func() {
		if err := os.WriteFile(filepath.Join(directory, "ledger.db"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	})
	if !strings.Contains(batch.stderr.String(), "save trace") {
		t.Errorf("%q does not mention the trace", batch.stderr.String())
	}
}

func TestSignalsStopWorkersAndBatchResumes(t *testing.T) {
	tests := map[string]struct {
		signal syscall.Signal
		code   int
	}{
		"interrupt": {syscall.SIGINT, 130},
		"terminate": {syscall.SIGTERM, 130},
		"hangup":    {syscall.SIGHUP, 130},
		"kill":      {syscall.SIGKILL, -1},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			const jobs = 600
			data := t.TempDir()
			path := filepath.Join(data, "trace.json")
			args := []string{
				"batch", "--jobs", strconv.Itoa(jobs), "--workers", "4", "--policy", "keyed", "--lease", "1s", "--data", data, "--trace", path,
			}
			interrupted := prepare(t, args...)
			if err := interrupted.command.Start(); err != nil {
				t.Fatal(err)
			}
			queue := filepath.Join(data, "keyed", "queue.db")
			eventually(t, "some jobs are done", func() bool {
				return countRows(t, queue, "SELECT count(*) FROM jobs WHERE state = 'done'") >= 10
			})
			workers := children(t, interrupted.command.Process.Pid)
			for _, pid := range workers {
				if group, err := syscall.Getpgid(pid); err == nil && group != pid {
					t.Errorf("worker %d is in group %d, so a terminal signal would reach it", pid, group)
				}
			}
			if err := interrupted.command.Process.Signal(test.signal); err != nil {
				t.Fatal(err)
			}
			if code := interrupted.wait(t); code != test.code {
				t.Errorf("exit %d with %q, want %d", code, interrupted.stderr.String(), test.code)
			}
			for _, pid := range workers {
				eventually(t, "worker exits", func() bool { return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) })
			}
			if remaining := countRows(t, queue, "SELECT count(*) FROM jobs WHERE state IN ('pending', 'leased')"); remaining == 0 {
				t.Fatal("batch finished before the signal")
			}
			if test.signal != syscall.SIGKILL {
				interrupted.expectNoTemporaryFiles(t)
				if status := loadTrace(t, path).Runs[0].Status; status != trace.Interrupted {
					t.Errorf("trace status = %s, want interrupted", status)
				}
			}

			resumed, code := execute(t, args...)
			if code != 0 {
				t.Fatalf("resume exited %d: %s", code, resumed.stderr.String())
			}
			run := loadTrace(t, path).Runs[0]
			if !run.Resumed || run.Summary.Done != jobs {
				t.Errorf("resumed: %t with %d of %d jobs done", run.Resumed, run.Summary.Done, jobs)
			}
			ledger := filepath.Join(data, "keyed", "ledger.db")
			if entries := countRows(t, ledger, "SELECT count(*) FROM entries"); entries != jobs {
				t.Errorf("%d entries, want %d", entries, jobs)
			}
			if requests := countRows(t, ledger, "SELECT count(DISTINCT request_id) FROM entries"); requests != jobs {
				t.Errorf("%d distinct requests, want %d", requests, jobs)
			}
		})
	}
}

func TestStuckWorkersDoNotBlockShutdown(t *testing.T) {
	tests := map[string]struct {
		signals []os.Signal
		limit   time.Duration
	}{
		"second signal": {[]os.Signal{syscall.SIGINT, syscall.SIGTERM}, 4 * time.Second},
		"deadline":      {[]os.Signal{syscall.SIGINT}, deadline},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "trace.json")
			batch := prepare(t, "batch", "--jobs", "5000", "--workers", "2", "--fault-rate", "0", "--policy", "keyed", "--lease", "1s", "--trace", path)
			if err := batch.command.Start(); err != nil {
				t.Fatal(err)
			}
			var stores []string
			eventually(t, "some jobs are done", func() bool {
				stores, _ = filepath.Glob(filepath.Join(batch.temporary, "*", "keyed", "queue.db"))
				return len(stores) == 1 && countRows(t, stores[0], "SELECT count(*) FROM jobs WHERE state = 'done'") >= 10
			})
			workers := children(t, batch.command.Process.Pid)
			if err := syscall.Kill(workers[0], syscall.SIGSTOP); err != nil {
				t.Fatal(err)
			}
			signalled := time.Now()
			batch.signal(t, test.signals...)
			if code := batch.wait(t); code != 130 {
				t.Errorf("exit %d with %q, want 130", code, batch.stderr.String())
			}
			if elapsed := time.Since(signalled); elapsed > test.limit {
				t.Errorf("shutdown took %s, limit is %s", elapsed, test.limit)
			}
			for _, pid := range workers {
				eventually(t, "worker exits", func() bool { return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) })
			}
			batch.expectNoTemporaryFiles(t)
			if status := loadTrace(t, path).Runs[0].Status; status != trace.Interrupted {
				t.Errorf("trace status = %s, want interrupted", status)
			}
		})
	}
}

func holdGate(t *testing.T, queue string) (release func()) {
	t.Helper()
	gate, err := os.Open(queue + "-gate")
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(gate.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	return func() {
		if err := gate.Close(); err != nil {
			t.Error(err)
		}
	}
}

func holdWriteLock(t *testing.T, queue string) (release func()) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+queue+"?_txlock=immediate")
	if err != nil {
		t.Fatal(err)
	}
	held, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return func() {
		if err := errors.Join(held.Rollback(), db.Close()); err != nil {
			t.Error(err)
		}
	}
}

// Every worker of a resumed batch starts with a claim, so while the test holds
// the lock no worker can get past that point or learn that it should stop.
func TestShutdownWhileWorkersWaitForTheQueue(t *testing.T) {
	const jobs = 600
	first, both := []os.Signal{syscall.SIGINT}, []os.Signal{syscall.SIGINT, syscall.SIGTERM}
	tests := map[string]struct {
		hold     func(*testing.T, string) func()
		signals  []os.Signal
		stop     bool
		released bool
		atLeast  time.Duration
		limit    time.Duration
	}{
		"gate opens after the first signal":       {hold: holdGate, signals: first, released: true, limit: 4 * time.Second},
		"database opens after the first signal":   {hold: holdWriteLock, signals: first, released: true, limit: 4 * time.Second},
		"gate stays closed":                       {hold: holdGate, signals: first, limit: 9 * time.Second},
		"database stays locked":                   {hold: holdWriteLock, signals: first, limit: 9 * time.Second},
		"second signal at the gate":               {hold: holdGate, signals: both, limit: 4 * time.Second},
		"second signal at the database":           {hold: holdWriteLock, signals: both, limit: 4 * time.Second},
		"frozen worker outlasts the grace period": {hold: holdGate, signals: first, stop: true, atLeast: 10 * time.Second, limit: deadline},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			data := t.TempDir()
			path := filepath.Join(data, "trace.json")
			queue, ledger := filepath.Join(data, "keyed", "queue.db"), filepath.Join(data, "keyed", "ledger.db")
			args := []string{
				"batch", "--jobs", strconv.Itoa(jobs), "--workers", "2", "--fault-rate", "0", "--policy", "keyed", "--lease", "1s", "--data", data, "--trace", path,
			}
			if p, code := execute(t, args...); code != 0 {
				t.Fatalf("exit %d: %s", code, p.stderr.String())
			}
			execSQL(t, queue, "DELETE FROM attempts; UPDATE jobs SET state = 'pending', attempts = 0, available_at = 0")
			execSQL(t, ledger, "DELETE FROM entries")

			release := test.hold(t, queue)
			batch := prepare(t, args...)
			if err := batch.command.Start(); err != nil {
				t.Fatal(err)
			}
			var workers []int
			eventually(t, "both workers are running", func() bool {
				workers = children(t, batch.command.Process.Pid)
				return len(workers) == 2
			})
			if test.stop {
				if err := syscall.Kill(workers[0], syscall.SIGSTOP); err != nil {
					t.Fatal(err)
				}
			}
			signalled := time.Now()
			batch.signal(t, test.signals...)
			if test.released {
				release()
			}
			if code := batch.wait(t); code != 130 {
				t.Errorf("exit %d with %q, want 130", code, batch.stderr.String())
			}
			if elapsed := time.Since(signalled); elapsed < test.atLeast || elapsed > test.limit {
				t.Errorf("shutdown took %s, want %s to %s", elapsed, test.atLeast, test.limit)
			}
			for _, pid := range workers {
				eventually(t, "worker exits", func() bool { return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) })
			}
			run := loadTrace(t, path).Runs[0]
			if run.Status != trace.Interrupted {
				t.Errorf("trace status = %s, want interrupted", run.Status)
			}
			if !test.released {
				if len(run.Events) != 0 {
					t.Errorf("%d events while the queue was locked, want none", len(run.Events))
				}
				release()
			}

			resumed, code := execute(t, args...)
			if code != 0 {
				t.Fatalf("resume exited %d: %s", code, resumed.stderr.String())
			}
			if run := loadTrace(t, path).Runs[0]; run.Summary.Done != jobs || run.Summary.Entries != jobs || run.Summary.MissingJobs != 0 {
				t.Errorf("%d done with %d entries and %d missing, want %d, %d and 0",
					run.Summary.Done, run.Summary.Entries, run.Summary.MissingJobs, jobs, jobs)
			}
		})
	}
}

func TestClosedOutputStillCleansUp(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	batch := prepare(t, "batch", "--jobs", "5")
	batch.command.Stdout = writer
	if err := batch.command.Start(); err != nil {
		t.Fatal(err)
	}
	code := batch.wait(t)
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if code != 1 || !strings.Contains(batch.stderr.String(), "broken pipe") {
		t.Errorf("exit %d with %q, want 1 with a write error", code, batch.stderr.String())
	}
	batch.expectNoTemporaryFiles(t)
}
