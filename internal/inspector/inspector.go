package inspector

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/tahakcbg/redelivery/internal/trace"
)

const (
	headerTimeout   = 5 * time.Second
	responseTimeout = time.Minute
	shutdownTimeout = 2 * time.Second
	maxHeaderBytes  = 16 << 10

	contentPolicy = "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self'; " +
		"base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
)

//go:embed all:dist
var bundle embed.FS

var ErrNoAssets = errors.New("this binary was built without inspector assets; run make build")

type Source struct {
	Name     string
	Document *trace.Document
}

func Serve(ctx context.Context, port int, source Source, ready func(url string) error) error {
	assets, err := fs.Sub(bundle, "dist")
	if err != nil {
		return fmt.Errorf("open inspector assets: %w", err)
	}
	listener, err := new(net.ListenConfig).Listen(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return fmt.Errorf("start inspector: %w", err)
	}
	address := listener.Addr().(*net.TCPAddr)
	handler, err := newHandler(assets, address.Port, source)
	if err != nil {
		return errors.Join(err, listener.Close())
	}
	server := &http.Server{
		Handler: handler, ReadTimeout: headerTimeout, WriteTimeout: responseTimeout, MaxHeaderBytes: maxHeaderBytes,
	}
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()
	if err := ready("http://" + address.String() + "/"); err != nil {
		return errors.Join(err, server.Close())
	}
	select {
	case err := <-served:
		return fmt.Errorf("serve inspector: %w", err)
	case <-ctx.Done():
	}
	closing, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer cancel()
	if err := server.Shutdown(closing); errors.Is(err, context.DeadlineExceeded) {
		return server.Close()
	} else if err != nil {
		return fmt.Errorf("stop inspector: %w", err)
	}
	return nil
}

func newHandler(assets fs.FS, port int, source Source) (http.Handler, error) {
	if _, err := fs.Stat(assets, "index.html"); err != nil {
		return nil, ErrNoAssets
	}
	description, err := json.Marshal(struct {
		Name     string `json:"name"`
		HasTrace bool   `json:"has_trace"`
	}{source.Name, source.Document != nil})
	if err != nil {
		return nil, fmt.Errorf("describe trace: %w", err)
	}
	mux := http.NewServeMux()
	mux.Handle("GET /", http.FileServerFS(assets))
	mux.Handle("GET /source.json", serveJSON(description))
	if source.Document != nil {
		var encoded bytes.Buffer
		if err := trace.Encode(&encoded, *source.Document); err != nil {
			return nil, err
		}
		mux.Handle("GET /trace.json", serveJSON(encoded.Bytes()))
	}
	return guard(mux, port), nil
}

func serveJSON(content []byte) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(content))
	}
}

func guard(next http.Handler, port int) http.Handler {
	suffix := ":" + strconv.Itoa(port)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "127.0.0.1"+suffix && r.Host != "localhost"+suffix {
			http.Error(w, "the inspector only answers on its loopback address", http.StatusMisdirectedRequest)
			return
		}
		header := w.Header()
		header.Set("Cache-Control", "no-store")
		header.Set("Content-Security-Policy", contentPolicy)
		header.Set("Cross-Origin-Opener-Policy", "same-origin")
		header.Set("Cross-Origin-Resource-Policy", "same-origin")
		header.Set("Referrer-Policy", "no-referrer")
		header.Set("X-Content-Type-Options", "nosniff")
		next.ServeHTTP(w, r)
	})
}
