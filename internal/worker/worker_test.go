package worker

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/tahakcbg/redelivery/internal/queue"
	"github.com/tahakcbg/redelivery/internal/trace"
)

func reports(t *testing.T, reply string, maxAttempts int, direct func(Report) Directive) (reports []Report, state queue.Status) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "queue.db")
	q, err := queue.Create(t.Context(), path, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if err := q.Enqueue(t.Context(), []queue.Job{claim.Job}, maxAttempts, time.UnixMicro(0)); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if _, err := io.WriteString(w, reply); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()

	in, directives := io.Pipe()
	output, out := io.Pipe()
	done := make(chan error, 1)
	go func() { done <- errors.Join(Run(t.Context(), in, out), out.Close()) }()
	send, receive := json.NewEncoder(directives), json.NewDecoder(output)
	started := int64(0)
	if err := send.Encode(Config{
		Name: "w", QueuePath: path, ReceiverURL: server.URL, Policy: trace.Keyed, Lease: time.Second,
		RequestTimeout: 5 * time.Second, BusyTimeout: time.Second, LogicalNowUS: &started,
	}); err != nil {
		t.Fatal(err)
	}
	for {
		var report Report
		if err := receive.Decode(&report); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		reports = append(reports, report)
		if err := send.Encode(direct(report)); err != nil {
			t.Fatal(err)
		}
	}
	jobs, err := q.Jobs(t.Context())
	if err := errors.Join(<-done, err, q.Close()); err != nil {
		t.Fatal(err)
	}
	return reports, jobs[0]
}

func TestIdleWorkerDoesNotTakeTheWriteLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "queue.db")
	q, err := queue.Create(t.Context(), path, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if err := q.Enqueue(t.Context(), []queue.Job{claim.Job}, 1, time.UnixMicro(0)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := q.Claim(t.Context(), "other", time.Now, time.Hour); err != nil {
		t.Fatal(err)
	}
	writer, err := sql.Open("sqlite", "file:"+path+"?_txlock=immediate")
	if err != nil {
		t.Fatal(err)
	}

	in, directives := io.Pipe()
	output, out := io.Pipe()
	done := make(chan error, 1)
	go func() { done <- errors.Join(Run(t.Context(), in, out), out.Close()) }()
	send, receive := json.NewEncoder(directives), json.NewDecoder(output)
	if err := send.Encode(Config{Name: "w", QueuePath: path, Lease: time.Second, BusyTimeout: time.Millisecond}); err != nil {
		t.Fatal(err)
	}
	var report Report
	if err := receive.Decode(&report); err != nil {
		t.Fatal(err)
	}
	if wait := time.Duration(report.WaitUS) * time.Microsecond; report.Kind != Idle || wait < 59*time.Minute || wait > time.Hour {
		t.Errorf("report = %+v, want an idle one that waits out the other lease", report)
	}
	held, err := writer.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for polls := range 3 {
		if err := send.Encode(Directive{Drain: polls == 2}); err != nil {
			t.Fatal(err)
		}
		if polls == 2 {
			break
		}
		if err := receive.Decode(&report); err != nil {
			t.Fatalf("poll %d: %v, worker ended with %v", polls+1, err, <-done)
		}
	}
	if err := errors.Join(<-done, held.Rollback(), writer.Close(), q.Close()); err != nil {
		t.Error(err)
	}
}

func TestResumedWorkerSettlesAtTheNewTime(t *testing.T) {
	expired := time.Second.Microseconds()
	steps, job := reports(t, `{"recorded":true}`, 2, func(report Report) Directive {
		if report.Kind == trace.Responded {
			return Directive{LogicalNowUS: &expired}
		}
		return Directive{}
	})
	if last := steps[len(steps)-1]; last.Kind != trace.AckRejected || job.State != queue.Leased {
		t.Errorf("last report = %+v with the job %s, want a rejected settlement and an unsettled job", last, job.State)
	}
}

func TestUnclearReplyNeverAcknowledges(t *testing.T) {
	tests := map[string]struct {
		attempts int
		kind     trace.Kind
		state    queue.State
	}{
		"attempts left": {2, trace.Released, queue.Pending},
		"last attempt":  {1, trace.Dead, queue.Dead},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			steps, job := reports(t, "{}", test.attempts, func(Report) Directive { return Directive{} })
			if last := steps[len(steps)-1]; last.Kind != test.kind || job.State != test.state {
				t.Errorf("last report = %+v with the job %s, want %s and %s", last, job.State, test.kind, test.state)
			}
		})
	}
}
