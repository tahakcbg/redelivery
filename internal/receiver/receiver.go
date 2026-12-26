package receiver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/tahakcbg/redelivery/internal/ledger"
	"github.com/tahakcbg/redelivery/internal/trace"
)

const (
	KeyHeader     = "Idempotency-Key"
	AttemptHeader = "Redelivery-Attempt"

	maxBodyBytes    = 1 << 10
	maxHeaderBytes  = 8 << 10
	maxKeyLength    = 128
	requestDeadline = 10 * time.Second
)

type Drop int

const (
	DropNone Drop = iota
	DropBeforeWrite
	DropAfterWrite
)

type Usage struct {
	RequestID string `json:"request_id"`
	Units     int64  `json:"units"`
}

type Reply struct {
	Recorded bool `json:"recorded"`
}

type Observation struct {
	Kind      trace.Kind
	RequestID string
	Attempt   int
	Entries   int
	Outcome   string
}

type Hooks struct {
	Observe func(Observation)
	Drop    func(requestID string, attempt int) Drop
}

type handler struct {
	ledger *ledger.Ledger
	hooks  Hooks
}

func Handler(l *ledger.Ledger, hooks Hooks) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("POST /usage", handler{ledger: l, hooks: hooks})
	return mux
}

func (h handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	usage, attempt, status, err := parse(w, r)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	exchange := exchange{handler: h, observation: Observation{RequestID: usage.RequestID, Attempt: attempt}}
	if exchange.observation.Entries, err = h.ledger.Entries(r.Context(), usage.RequestID); err != nil {
		http.Error(w, "ledger is unavailable; retry with the same key", http.StatusInternalServerError)
		return
	}
	exchange.observe(trace.Received, "")
	drop := h.hooks.Drop(usage.RequestID, attempt)
	if drop == DropBeforeWrite {
		exchange.closeConnection()
		return
	}
	receipt, err := h.ledger.Record(r.Context(), usage)
	if err != nil {
		exchange.refuse(w, err)
		return
	}
	exchange.observation.Entries = receipt.Entries
	if receipt.Recorded {
		exchange.observe(trace.Recorded, "")
	} else {
		exchange.observe(trace.Deduplicated, "")
	}
	if drop == DropAfterWrite {
		exchange.closeConnection()
		return
	}
	exchange.observe(trace.Replied, "200")
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(Reply{Recorded: receipt.Recorded}); err != nil {
		panic(http.ErrAbortHandler)
	}
}

type exchange struct {
	handler
	observation Observation
}

func (e exchange) observe(kind trace.Kind, outcome string) {
	observation := e.observation
	observation.Kind = kind
	observation.Outcome = outcome
	e.hooks.Observe(observation)
}

func (e exchange) refuse(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	message := "ledger is unavailable; retry with the same key"
	if errors.Is(err, ledger.ErrKeyConflict) {
		status = http.StatusConflict
		message = ledger.ErrKeyConflict.Error()
	}
	e.observe(trace.Refused, strconv.Itoa(status))
	http.Error(w, message, status)
}

func (e exchange) closeConnection() {
	e.observe(trace.ConnectionClosed, "")
	panic(http.ErrAbortHandler)
}

func parse(w http.ResponseWriter, r *http.Request) (usage ledger.Usage, attempt, status int, err error) {
	keys := r.Header.Values(KeyHeader)
	if len(keys) > 1 || len(keys) == 1 && (strings.TrimSpace(keys[0]) == "" || len(keys[0]) > maxKeyLength) {
		return usage, 0, http.StatusBadRequest, fmt.Errorf("%s must be one value of 1 to %d characters", KeyHeader, maxKeyLength)
	}
	attempt, err = strconv.Atoi(r.Header.Get(AttemptHeader))
	if err != nil || attempt < 1 {
		return usage, 0, http.StatusBadRequest, fmt.Errorf("%s must be a positive integer", AttemptHeader)
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	decoder.DisallowUnknownFields()
	var body Usage
	err = decoder.Decode(&body)
	if err == nil {
		if _, trailing := decoder.Token(); !errors.Is(trailing, io.EOF) {
			err = errors.Join(errors.New("unexpected data after the JSON object"), trailing)
		}
	}
	if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge {
		return usage, 0, http.StatusRequestEntityTooLarge, fmt.Errorf("body exceeds %d bytes", maxBodyBytes)
	}
	if err != nil || body.RequestID == "" || len(body.RequestID) > maxKeyLength || body.Units < 1 {
		return usage, 0, http.StatusBadRequest, errors.New("body must be {\"request_id\": string, \"units\": positive integer}")
	}
	return ledger.Usage{RequestID: body.RequestID, Key: r.Header.Get(KeyHeader), Units: body.Units}, attempt, 0, nil
}

type Server struct {
	URL    string
	server *http.Server
	served chan error
}

func Listen(ctx context.Context, handler http.Handler) (*Server, error) {
	return listen(ctx, handler, requestDeadline)
}

func listen(ctx context.Context, handler http.Handler, deadline time.Duration) (*Server, error) {
	listener, err := new(net.ListenConfig).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("listen on loopback: %w", err)
	}
	s := &Server{
		URL: "http://" + listener.Addr().String() + "/usage",
		server: &http.Server{
			Handler:        handler,
			ReadTimeout:    deadline,
			WriteTimeout:   deadline,
			MaxHeaderBytes: maxHeaderBytes,
		},
		served: make(chan error, 1),
	}
	go func() { s.served <- s.server.Serve(listener) }()
	return s, nil
}

func (s *Server) Shutdown(ctx context.Context) error {
	err := s.server.Shutdown(ctx)
	if err != nil {
		err = errors.Join(fmt.Errorf("drain receiver: %w", err), s.server.Close())
	}
	if served := <-s.served; !errors.Is(served, http.ErrServerClosed) {
		err = errors.Join(err, fmt.Errorf("serve receiver: %w", served))
	}
	return err
}
