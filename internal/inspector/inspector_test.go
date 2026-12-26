package inspector

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/tahakcbg/redelivery/internal/trace"
)

const port = 4000

func recorded(t *testing.T) *trace.Document {
	t.Helper()
	file, err := os.Open("../trace/testdata/valid.json")
	if err != nil {
		t.Fatal(err)
	}
	document, err := trace.Decode(file)
	if err := errors.Join(err, file.Close()); err != nil {
		t.Fatal(err)
	}
	return &document
}

func request(t *testing.T, source Source, method, host, path string) *httptest.ResponseRecorder {
	t.Helper()
	assets := fstest.MapFS{"index.html": {Data: []byte("<!doctype html>")}}
	handler, err := newHandler(assets, port, source)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequestWithContext(t.Context(), method, path, nil)
	r.Host = host
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, r)
	return recorder
}

func TestTraceIsServedAsRecorded(t *testing.T) {
	document := recorded(t)
	source := Source{Name: "valid.json", Document: document}
	served, err := trace.Decode(request(t, source, http.MethodGet, "localhost:4000", "/trace.json").Body)
	if err != nil {
		t.Fatal(err)
	}
	if served.Runs[0].ID != document.Runs[0].ID || len(served.Runs[0].Events) != len(document.Runs[0].Events) {
		t.Error("served trace differs from the source")
	}
	if got := request(t, source, http.MethodGet, "127.0.0.1:4000", "/source.json").Body.String(); got != `{"name":"valid.json","has_trace":true}` {
		t.Errorf("source = %s", got)
	}
}

func TestInspectorWithoutTrace(t *testing.T) {
	if got := request(t, Source{}, http.MethodGet, "localhost:4000", "/source.json").Body.String(); got != `{"name":"","has_trace":false}` {
		t.Errorf("source = %s", got)
	}
	if status := request(t, Source{}, http.MethodGet, "localhost:4000", "/trace.json").Code; status != http.StatusNotFound {
		t.Errorf("trace status = %d, want 404", status)
	}
}

func TestForeignHostsAndMutationsAreRefused(t *testing.T) {
	tests := map[string]struct {
		method, host string
		status       int
	}{
		"rebound name": {http.MethodGet, "attacker.example:4000", http.StatusMisdirectedRequest},
		"other port":   {http.MethodGet, "localhost:80", http.StatusMisdirectedRequest},
		"post":         {http.MethodPost, "localhost:4000", http.StatusMethodNotAllowed},
		"delete":       {http.MethodDelete, "localhost:4000", http.StatusMethodNotAllowed},
	}
	for name, test := range tests {
		if status := request(t, Source{Document: recorded(t)}, test.method, test.host, "/trace.json").Code; status != test.status {
			t.Errorf("%s: status = %d, want %d", name, status, test.status)
		}
	}
}

func TestResponsesCarryIsolationHeaders(t *testing.T) {
	header := request(t, Source{}, http.MethodGet, "localhost:4000", "/").Header()
	expected := map[string]string{
		"Content-Security-Policy":      contentPolicy,
		"Cross-Origin-Resource-Policy": "same-origin",
		"X-Content-Type-Options":       "nosniff",
		"Cache-Control":                "no-store",
	}
	for name, want := range expected {
		if got := header.Get(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
}

func TestMissingAssetsAreReported(t *testing.T) {
	if _, err := newHandler(fstest.MapFS{}, port, Source{}); !errors.Is(err, ErrNoAssets) {
		t.Errorf("error = %v, want ErrNoAssets", err)
	}
}

func TestServeStopsWithItsContext(t *testing.T) {
	if _, err := bundle.Open("dist/index.html"); err != nil {
		t.Skip("inspector assets are not built; run make web")
	}
	ctx, cancel := context.WithCancel(t.Context())
	err := Serve(ctx, 0, Source{}, func(url string) error {
		r, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return err
		}
		response, err := http.DefaultClient.Do(r)
		if err != nil {
			return err
		}
		defer cancel()
		page, err := io.ReadAll(response.Body)
		if !strings.Contains(string(page), "<title>") {
			t.Error("embedded page has no title")
		}
		return errors.Join(err, response.Body.Close())
	})
	if err != nil {
		t.Error(err)
	}
}

func TestServeStopsDespiteAnUnusedConnection(t *testing.T) {
	if _, err := bundle.Open("dist/index.html"); err != nil {
		t.Skip("inspector assets are not built; run make web")
	}
	ctx, cancel := context.WithCancel(t.Context())
	var idle net.Conn
	err := Serve(ctx, 0, Source{}, func(address string) (err error) {
		defer cancel()
		parsed, err := url.Parse(address)
		if err != nil {
			return err
		}
		idle, err = new(net.Dialer).DialContext(ctx, "tcp", parsed.Host)
		if err != nil {
			return err
		}
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
		if err != nil {
			return err
		}
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			return err
		}
		return response.Body.Close()
	})
	if err := errors.Join(err, idle.Close()); err != nil {
		t.Error(err)
	}
}
