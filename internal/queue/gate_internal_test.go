package queue

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"

	"github.com/tahakcbg/redelivery/internal/sqlite"
)

const patience = 10 * time.Second

func newGate(t *testing.T, path string, timeout time.Duration) *gate {
	t.Helper()
	g, err := openGate(path, timeout)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func isHeld(t *testing.T, path string) bool {
	t.Helper()
	probe, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	locked := syscall.Flock(int(probe.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if err := probe.Close(); err != nil {
		t.Fatal(err)
	}
	return errors.Is(locked, syscall.EWOULDBLOCK)
}

func awaitTurn(t *testing.T, g *gate, taken bool) {
	t.Helper()
	for limit := time.Now().Add(patience); (len(g.turn) == 1) != taken; runtime.Gosched() {
		if time.Now().After(limit) {
			t.Fatalf("turn taken is still %t", !taken)
		}
	}
}

func openDescriptors(t *testing.T) int {
	t.Helper()
	entries, err := os.ReadDir("/dev/fd")
	if err != nil {
		t.Fatal(err)
	}
	return len(entries)
}

func TestAbandonedWaitNeverReleasesALaterHolder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gate")
	outside, g := newGate(t, path, patience), newGate(t, path, patience)
	for range 200 {
		if err := outside.enter(t.Context()); err != nil {
			t.Fatal(err)
		}
		waiting, abandon := context.WithCancel(t.Context())
		abandoned := make(chan error, 1)
		go func() { abandoned <- g.enter(waiting) }()
		awaitTurn(t, g, true)
		abandon()
		if err := <-abandoned; !errors.Is(err, context.Canceled) {
			t.Fatalf("error = %v, want context.Canceled", err)
		}
		outside.leave()
		if err := g.enter(t.Context()); err != nil {
			t.Fatal(err)
		}
		if !isHeld(t, path) {
			t.Fatal("the gate is open while it is held")
		}
		g.leave()
	}
	if err := errors.Join(outside.close(), g.close()); err != nil {
		t.Fatal(err)
	}
}

func TestOneInstanceAdmitsOneWriter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gate")
	g := newGate(t, path, 5*time.Millisecond)
	if err := g.enter(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := g.enter(t.Context()); !errors.Is(err, sqlite.ErrBusy) {
		t.Errorf("second writer: %v, want ErrBusy", err)
	}
	if !isHeld(t, path) {
		t.Error("the refused writer opened the gate")
	}
	g.leave()
	if isHeld(t, path) {
		t.Error("the gate is still held")
	}
	if err := g.close(); err != nil {
		t.Fatal(err)
	}
}

func TestFreeGateNeedsNoTimeout(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gate")
	g := newGate(t, path, 0)
	for range 100 {
		if err := g.enter(t.Context()); err != nil {
			t.Fatal(err)
		}
		if err := g.enter(t.Context()); !errors.Is(err, sqlite.ErrBusy) {
			t.Fatalf("second writer: %v, want ErrBusy", err)
		}
		g.leave()
	}
	if err := g.close(); err != nil {
		t.Fatal(err)
	}
}

func TestClosingDuringAWaitLeaksNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gate")
	outside := newGate(t, path, patience)
	routines, descriptors := runtime.NumGoroutine(), openDescriptors(t)
	for range 20 {
		if err := outside.enter(t.Context()); err != nil {
			t.Fatal(err)
		}
		pending, abandoned := newGate(t, path, patience), newGate(t, path, time.Millisecond)
		result := make(chan error, 1)
		go func() { result <- pending.enter(t.Context()) }()
		awaitTurn(t, pending, true)
		if err := abandoned.enter(t.Context()); !errors.Is(err, sqlite.ErrBusy) {
			t.Fatalf("error = %v, want ErrBusy", err)
		}
		if err := errors.Join(pending.close(), abandoned.close()); err != nil {
			t.Fatal(err)
		}
		outside.leave()
		if err := <-result; err == nil {
			pending.leave()
		}
		awaitTurn(t, pending, false)
		awaitTurn(t, abandoned, false)
	}
	for limit := time.Now().Add(patience); runtime.NumGoroutine() > routines || openDescriptors(t) > descriptors; runtime.Gosched() {
		if time.Now().After(limit) {
			t.Fatalf("%d goroutines and %d descriptors, started with %d and %d",
				runtime.NumGoroutine(), openDescriptors(t), routines, descriptors)
		}
	}
	if isHeld(t, path) {
		t.Error("a closed gate still holds the lock")
	}
	if err := outside.close(); err != nil {
		t.Fatal(err)
	}
}
