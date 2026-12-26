package receiver_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tahakcbg/redelivery/internal/ledger"
	"github.com/tahakcbg/redelivery/internal/receiver"
	"github.com/tahakcbg/redelivery/internal/trace"
)

type fixture struct {
	url    string
	ledger *ledger.Ledger
	mu     sync.Mutex
	kinds  []trace.Kind
}

func (f *fixture) observed() []trace.Kind {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.kinds)
}

func start(t *testing.T, drop receiver.Drop) *fixture {
	t.Helper()
	l, err := ledger.Create(t.Context(), filepath.Join(t.TempDir(), "ledger.db"), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{ledger: l}
	server, err := receiver.Listen(t.Context(), receiver.Handler(l, receiver.Hooks{
		Observe: func(observation receiver.Observation) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.kinds = append(f.kinds, observation.Kind)
		},
		Drop: func(string, int) receiver.Drop { return drop },
	}))
	if err != nil {
		t.Fatal(err)
	}
	f.url = server.URL
	t.Cleanup(func() {
		if err := server.Shutdown(context.WithoutCancel(t.Context())); err != nil {
			t.Error(err)
		}
		if err := l.Close(); err != nil {
			t.Error(err)
		}
	})
	return f
}

func request(t *testing.T, f *fixture, body string, header http.Header) *http.Request {
	t.Helper()
	r, err := http.NewRequestWithContext(t.Context(), http.MethodPost, f.url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	r.Header = header.Clone()
	return r
}

func send(t *testing.T, client *http.Client, r *http.Request) (status int, body string) {
	t.Helper()
	reply, err := client.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	content, err := io.ReadAll(reply.Body)
	if err != nil {
		t.Fatal(err)
	}
	if err := reply.Body.Close(); err != nil {
		t.Fatal(err)
	}
	return reply.StatusCode, string(content)
}

func headers(key string) http.Header {
	header := http.Header{receiver.AttemptHeader: {"1"}}
	if key != "" {
		header.Set(receiver.KeyHeader, key)
	}
	return header
}

const usage = `{"request_id":"a","units":2}`

func TestMalformedRequestsLeaveNoTrace(t *testing.T) {
	f := start(t, receiver.DropNone)
	tests := map[string]struct {
		body   string
		header http.Header
		status int
	}{
		"blank key":        {usage, http.Header{receiver.AttemptHeader: {"1"}, receiver.KeyHeader: {" "}}, 400},
		"two keys":         {usage, http.Header{receiver.AttemptHeader: {"1"}, receiver.KeyHeader: {"a", "b"}}, 400},
		"long key":         {usage, headers(strings.Repeat("k", 129)), 400},
		"missing attempt":  {usage, http.Header{}, 400},
		"negative attempt": {usage, http.Header{receiver.AttemptHeader: {"-1"}}, 400},
		"not JSON":         {"units=1", headers("a"), 400},
		"unknown field":    {`{"request_id":"a","units":1,"card":"x"}`, headers("a"), 400},
		"trailing data":    {usage + usage, headers("a"), 400},
		"zero units":       {`{"request_id":"a","units":0}`, headers("a"), 400},
		"fractional units": {`{"request_id":"a","units":1.5}`, headers("a"), 400},
		"no request ID":    {`{"units":1}`, headers("a"), 400},
		"oversized body":   {`{"request_id":"` + strings.Repeat("a", 2000) + `"}`, headers("a"), 413},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			if status, body := send(t, http.DefaultClient, request(t, f, test.body, test.header)); status != test.status {
				t.Errorf("status = %d (%s), want %d", status, strings.TrimSpace(body), test.status)
			}
		})
	}
	if observed := f.observed(); len(observed) != 0 {
		t.Errorf("malformed requests produced events %v", observed)
	}
	totals, err := f.ledger.Totals(t.Context())
	if err != nil || len(totals) != 0 {
		t.Errorf("ledger = %v, %v, want no entries", totals, err)
	}
}

func TestOnlyUsagePostIsRouted(t *testing.T) {
	f := start(t, receiver.DropNone)
	get := request(t, f, "", http.Header{})
	get.Method = http.MethodGet
	if status, _ := send(t, http.DefaultClient, get); status != http.StatusMethodNotAllowed {
		t.Errorf("GET /usage = %d, want 405", status)
	}
	other := request(t, f, usage, headers("a"))
	other.URL.Path = "/other"
	if status, _ := send(t, http.DefaultClient, other); status != http.StatusNotFound {
		t.Errorf("POST /other = %d, want 404", status)
	}
}

func TestReusedKeyWithDifferentPayloadConflicts(t *testing.T) {
	f := start(t, receiver.DropNone)
	send(t, http.DefaultClient, request(t, f, usage, headers("a")))
	status, _ := send(t, http.DefaultClient, request(t, f, `{"request_id":"a","units":3}`, headers("a")))
	if status != http.StatusConflict {
		t.Errorf("status = %d, want 409", status)
	}
	want := []trace.Kind{trace.Received, trace.Recorded, trace.Replied, trace.Received, trace.Refused}
	if observed := f.observed(); !slices.Equal(observed, want) {
		t.Errorf("observed %v, want %v", observed, want)
	}
}

func TestSimultaneousRequestsRecordOneEntry(t *testing.T) {
	const clients = 16
	f := start(t, receiver.DropNone)
	release := make(chan struct{})
	replies := make(chan receiver.Reply, clients)
	var group sync.WaitGroup
	for range clients {
		r := request(t, f, usage, headers("a"))
		group.Go(func() {
			<-release
			response, err := http.DefaultClient.Do(r)
			if err != nil {
				t.Error(err)
				return
			}
			var reply receiver.Reply
			if err := json.NewDecoder(response.Body).Decode(&reply); err != nil {
				t.Error(err)
			}
			if err := response.Body.Close(); err != nil {
				t.Error(err)
			}
			replies <- reply
		})
	}
	close(release)
	group.Wait()
	close(replies)
	recorded := 0
	for reply := range replies {
		if reply.Recorded {
			recorded++
		}
	}
	entries, err := f.ledger.Entries(t.Context(), "a")
	if err != nil || recorded != 1 || entries != 1 {
		t.Errorf("%d replies recorded and %d entries stored (%v), want 1 and 1", recorded, entries, err)
	}
}

func TestDefaultTransportHidesARetryOnReusedConnections(t *testing.T) {
	requests := func(reuse bool) int {
		f := start(t, receiver.DropBeforeWrite)
		client := &http.Client{Transport: &http.Transport{DisableKeepAlives: !reuse}}
		defer client.CloseIdleConnections()
		warm := request(t, f, "{}", http.Header{})
		if status, _ := send(t, client, warm); status != http.StatusBadRequest {
			t.Fatalf("warm-up status = %d, want 400", status)
		}
		reply, err := client.Do(request(t, f, usage, headers("a")))
		if err == nil {
			t.Errorf("closed connection produced status %d", reply.StatusCode)
			if err := reply.Body.Close(); err != nil {
				t.Error(err)
			}
		}
		received := 0
		for _, kind := range f.observed() {
			if kind == trace.Received {
				received++
			}
		}
		return received
	}
	if got := requests(true); got != 2 {
		t.Errorf("keep-alive client sent %d requests; the documented net/http retry no longer happens", got)
	}
	if got := requests(false); got != 1 {
		t.Errorf("one-connection client sent %d requests, want 1", got)
	}
}
