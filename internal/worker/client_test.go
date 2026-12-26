package worker

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tahakcbg/redelivery/internal/queue"
	"github.com/tahakcbg/redelivery/internal/receiver"
	"github.com/tahakcbg/redelivery/internal/trace"
)

var claim = queue.Claim{ID: "a", Units: 1, Attempt: 2, Token: "secret"}

func TestClientClassifiesOutcomes(t *testing.T) {
	reply := func(status int, body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			if _, err := io.WriteString(w, body); err != nil {
				t.Error(err)
			}
		}
	}
	tests := map[string]struct {
		handler http.HandlerFunc
		want    response
	}{
		"recorded":     {reply(200, `{"recorded":true}`), response{accepted, true, "200", "recorded: true"}},
		"duplicate":    {reply(200, `{"recorded":false}`), response{accepted, true, "200", "recorded: false"}},
		"conflict":     {reply(409, ""), response{refused, true, "409", "Conflict"}},
		"server error": {reply(500, ""), response{unknown, true, "500", "Internal Server Error"}},
		"redirect":     {http.RedirectHandler("/elsewhere", http.StatusTemporaryRedirect).ServeHTTP, response{unknown, true, "307", "Temporary Redirect"}},
		"partial reply": {
			func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Length", "100")
				if _, err := io.WriteString(w, "{"); err != nil {
					t.Error(err)
				}
			},
			response{unknown, false, "connection_closed", "connection closed before a response"},
		},
		"timeout": {
			func(_ http.ResponseWriter, r *http.Request) {
				if _, err := io.Copy(io.Discard, r.Body); err != nil {
					t.Error(err)
				}
				<-r.Context().Done()
			},
			response{unknown, false, "timeout", "no response before the deadline"},
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				test.handler(w, r)
			}))
			defer server.Close()
			got := newClient(server.URL, 200*time.Millisecond).post(t.Context(), claim, trace.Keyed)
			if got != test.want {
				t.Errorf("response = %+v, want %+v", got, test.want)
			}
			if requests.Load() != 1 {
				t.Errorf("server saw %d requests, want 1", requests.Load())
			}
		})
	}
}

func TestOnlyAValidReplyIsAccepted(t *testing.T) {
	const unclear = "reply does not say whether it was recorded"
	padded := func(size int) string {
		const reply = `{"recorded":true}`
		return reply + strings.Repeat(" ", size-len(reply))
	}
	tests := map[string]struct {
		body string
		want response
	}{
		"recorded":         {`{"recorded":true}`, response{accepted, true, "200", "recorded: true"}},
		"deduplicated":     {`{"recorded":false}`, response{accepted, true, "200", "recorded: false"}},
		"trailing newline": {"{\"recorded\":true}\n", response{accepted, true, "200", "recorded: true"}},
		"largest reply":    {padded(maxReplyBytes), response{accepted, true, "200", "recorded: true"}},
		"one byte more":    {padded(maxReplyBytes + 1), response{unknown, true, "200", "reply exceeds 1024 bytes"}},
		"empty body":       {"", response{unknown, true, "200", unclear}},
		"empty object":     {"{}", response{unknown, true, "200", unclear}},
		"null":             {"null", response{unknown, true, "200", unclear}},
		"null field":       {`{"recorded":null}`, response{unknown, true, "200", unclear}},
		"other field":      {`{"stored":true}`, response{unknown, true, "200", unclear}},
		"text":             {`{"recorded":"true"}`, response{unknown, true, "200", unclear}},
		"number":           {`{"recorded":1}`, response{unknown, true, "200", unclear}},
		"list":             {"[true]", response{unknown, true, "200", unclear}},
		"cut short":        {`{"recorded":tr`, response{unknown, true, "200", unclear}},
		"trailing content": {`{"recorded":true}{}`, response{unknown, true, "200", unclear}},
		"not JSON":         {"ok", response{unknown, true, "200", unclear}},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			if got := answered(http.StatusOK, []byte(test.body)); got != test.want {
				t.Errorf("response = %+v, want %+v", got, test.want)
			}
		})
	}
}

func TestClientReportsRefusedConnection(t *testing.T) {
	listener, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	url := "http://" + listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	if got := newClient(url, time.Second).post(t.Context(), claim, trace.Keyed); got.outcome != "connection_refused" {
		t.Errorf("outcome = %s, want connection_refused", got.outcome)
	}
}

func TestClientSendsStableKeyOnlyWhenKeyed(t *testing.T) {
	seen := make(chan http.Header, 1)
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { seen <- r.Header }))
	defer server.Close()
	expected := map[trace.Policy]string{trace.Unkeyed: "", trace.Keyed: "a"}
	for policy, key := range expected {
		newClient(server.URL, time.Second).post(t.Context(), claim, policy)
		header := <-seen
		if got := header.Get(receiver.KeyHeader); got != key {
			t.Errorf("%s: key = %q, want %q", policy, got, key)
		}
		for name, values := range header {
			for _, value := range values {
				if value == claim.Token {
					t.Errorf("%s: claim token leaked in %s", policy, name)
				}
			}
		}
	}
}

func TestWorkerStopsWhenCoordinatorDisappears(t *testing.T) {
	directory := t.TempDir()
	q, err := queue.Create(t.Context(), directory+"/queue.db", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if err := q.Enqueue(t.Context(), []queue.Job{claim.Job}, 1, time.UnixMicro(0)); err != nil {
		t.Fatal(err)
	}
	if err := q.Close(); err != nil {
		t.Fatal(err)
	}
	in, coordinator := io.Pipe()
	reports, out := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := Run(context.WithoutCancel(t.Context()), in, out)
		done <- errors.Join(err, out.CloseWithError(err))
	}()
	if _, err := io.WriteString(coordinator, `{"name":"w","policy":"keyed","queue_path":"`+directory+`/queue.db","lease":1000000000}`+"\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := reports.Read(make([]byte, 1024)); err != nil {
		t.Fatal(err)
	}
	if err := coordinator.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err == nil {
		t.Error("worker kept running without a coordinator")
	}
}

func TestClientNeverRepeatsARequestOnAReusedConnection(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			t.Error(err)
		}
		if requests.Add(1) == 1 {
			if _, err := io.WriteString(w, `{"recorded":true}`); err != nil {
				t.Error(err)
			}
			return
		}
		panic(http.ErrAbortHandler)
	}))
	defer server.Close()
	c := newClient(server.URL, 5*time.Second)
	if got := c.post(t.Context(), claim, trace.Keyed); got.verdict != accepted {
		t.Fatalf("first response = %+v, want accepted", got)
	}
	if got := c.post(t.Context(), claim, trace.Keyed); got.outcome != "connection_closed" {
		t.Errorf("second response = %+v, want a closed connection", got)
	}
	if requests.Load() != 2 {
		t.Errorf("server saw %d requests for 2 attempts", requests.Load())
	}
}
