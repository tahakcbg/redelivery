package worker

import (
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

func TestResumedWorkerSettlesAtTheNewTime(t *testing.T) {
	path := filepath.Join(t.TempDir(), "queue.db")
	q, err := queue.Create(t.Context(), path, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	enqueue := q.Enqueue(t.Context(), []queue.Job{claim.Job}, 2, time.UnixMicro(0))
	if err := errors.Join(enqueue, q.Close()); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if _, err := io.WriteString(w, `{"recorded":true}`); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()

	in, directives := io.Pipe()
	reports, out := io.Pipe()
	done := make(chan error, 1)
	go func() { done <- errors.Join(Run(t.Context(), in, out), out.Close()) }()
	send, receive := json.NewEncoder(directives), json.NewDecoder(reports)
	started, expired := int64(0), time.Second.Microseconds()
	if err := send.Encode(Config{
		Name: "w", QueuePath: path, ReceiverURL: server.URL, Policy: trace.Keyed, Lease: time.Second,
		RequestTimeout: 5 * time.Second, BusyTimeout: time.Second, LogicalNowUS: &started,
	}); err != nil {
		t.Fatal(err)
	}
	var last Report
	for {
		var report Report
		if err := receive.Decode(&report); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		last = report
		directive := Directive{}
		if report.Kind == trace.Responded {
			directive.LogicalNowUS = &expired
		}
		if err := send.Encode(directive); err != nil {
			t.Fatal(err)
		}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if last.Kind != trace.AckRejected {
		t.Errorf("last report = %+v, want a rejected settlement", last)
	}
}
