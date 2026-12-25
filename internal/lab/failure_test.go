package lab_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tahakcbg/redelivery/internal/lab"
	"github.com/tahakcbg/redelivery/internal/trace"
)

func fakeWorker(t *testing.T, script string) lab.Lab {
	t.Helper()
	path := filepath.Join(t.TempDir(), "worker")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nread -r configuration\n"+script+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return lab.Lab{Executable: path}
}

func TestBrokenWorkersFailTheScenario(t *testing.T) {
	tests := map[string]struct{ script, message string }{
		"garbage output": {"echo nonsense; exec sleep 60", "read report from worker-1"},
		"error message":  {"echo 'disk is full' >&2; echo nonsense; exec sleep 60", "worker-1 reported: disk is full"},
		"error exit":     {"echo 'disk is full' >&2; exit 3", "disk is full"},
		"early exit":     {"exit 0", "slow worker finished before it could be paused"},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := fakeWorker(t, test.script).RunScenario(t.Context(), trace.Overlap, trace.Keyed)
			if err == nil || !strings.Contains(err.Error(), test.message) {
				t.Errorf("error = %v, want %q", err, test.message)
			}
		})
	}
}

func TestCancellationStopsAHungScenarioWorker(t *testing.T) {
	directory := t.TempDir()
	started := filepath.Join(directory, "started")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	laboratory := fakeWorker(t, "echo $$ > '"+started+"'; exec sleep 60")
	go func() {
		_, err := laboratory.RunScenario(ctx, trace.NoFault, trace.Keyed)
		done <- err
	}()
	poll := time.NewTicker(time.Millisecond)
	defer poll.Stop()
	for {
		if info, err := os.Stat(started); err == nil && info.Size() > 0 {
			break
		} else if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		select {
		case err := <-done:
			t.Fatalf("scenario ended early: %v", err)
		case <-poll.C:
		}
	}
	cancel()
	if err := <-done; err == nil {
		t.Error("cancelled scenario reported success")
	}
}
