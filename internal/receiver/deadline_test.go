package receiver

import (
	"context"
	"errors"
	"io"
	"net"
	"net/url"
	"path/filepath"
	"testing"
	"time"

	"github.com/tahakcbg/redelivery/internal/ledger"
)

func TestStalledRequestIsClosedWithoutAnEntry(t *testing.T) {
	const deadline = 50 * time.Millisecond
	l, err := ledger.Create(t.Context(), filepath.Join(t.TempDir(), "ledger.db"), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	server, err := listen(t.Context(), Handler(l, Hooks{
		Observe: func(observation Observation) { t.Errorf("observed %+v", observation) },
		Drop:    func(string, int) Drop { return DropNone },
	}), deadline)
	if err != nil {
		t.Fatal(err)
	}
	address, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	stalls := map[string]string{
		"no request":      "",
		"partial headers": "POST /usage HTTP/1.1\r\nHost: lab\r\n",
		"partial body":    "POST /usage HTTP/1.1\r\nHost: lab\r\n" + AttemptHeader + ": 1\r\nContent-Length: 100\r\n\r\n{\"request_id\":\"a\",",
	}
	for name, sent := range stalls {
		t.Run(name, func(t *testing.T) {
			connection, err := new(net.Dialer).DialContext(t.Context(), "tcp", address.Host)
			if err != nil {
				t.Fatal(err)
			}
			if err := connection.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
				t.Fatal(err)
			}
			if _, err := io.WriteString(connection, sent); err != nil {
				t.Fatal(err)
			}
			if _, err := io.Copy(io.Discard, connection); err != nil {
				t.Errorf("the server did not close the connection: %v", err)
			}
			if err := connection.Close(); err != nil {
				t.Error(err)
			}
		})
	}
	entries, err := l.Entries(t.Context(), "a")
	if err != nil || entries != 0 {
		t.Errorf("entries = %d, %v, want none", entries, err)
	}
	if err := errors.Join(server.Shutdown(context.WithoutCancel(t.Context())), l.Close()); err != nil {
		t.Error(err)
	}
}
