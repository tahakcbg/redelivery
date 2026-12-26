package queue_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/tahakcbg/redelivery/internal/queue"
	"github.com/tahakcbg/redelivery/internal/sqlite"
)

func holdGate(t *testing.T, path string) (release func()) {
	t.Helper()
	file, err := os.OpenFile(path+queue.GateSuffix, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	return func() {
		if err := file.Close(); err != nil {
			t.Error(err)
		}
	}
}

func TestAbandonedWaitAtTheGateBlocksNobody(t *testing.T) {
	path := filepath.Join(t.TempDir(), "queue.db")
	impatient, err := queue.Create(t.Context(), path, 20*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	defer closeQueue(t, impatient)
	enqueue(t, impatient, 1, "a", "b")
	patient := open(t, path)
	defer closeQueue(t, patient)

	release := holdGate(t, path)
	unread := func() time.Time {
		t.Error("the clock was read outside the gate")
		return epoch
	}
	if _, _, err := impatient.Claim(t.Context(), "worker", unread, lease); !errors.Is(err, sqlite.ErrBusy) {
		t.Errorf("error = %v, want ErrBusy", err)
	}
	if impatient.TakeLockWait() < 20*time.Millisecond {
		t.Error("the abandoned wait was not measured")
	}
	stopped, stop := context.WithCancel(t.Context())
	stop()
	if _, _, err := patient.Claim(stopped, "worker", unread, lease); !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want context.Canceled", err)
	}
	release()
	mustClaim(t, patient, epoch)
	mustClaim(t, impatient, epoch)
}

func TestExpiredOperationLeavesTheCurrentWriterItsGate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "queue.db")
	q := open(t, path)
	defer closeQueue(t, q)
	enqueue(t, q, 1, "a")
	probe, err := os.Open(path + queue.GateSuffix)
	if err != nil {
		t.Fatal(err)
	}
	_, found, err := q.Claim(t.Context(), "worker", func() time.Time {
		expiring, cancel := context.WithTimeout(t.Context(), 5*time.Millisecond)
		defer cancel()
		if _, _, err := q.Claim(expiring, "worker", at(epoch), lease); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("error = %v, want context.DeadlineExceeded", err)
		}
		if err := syscall.Flock(int(probe.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); !errors.Is(err, syscall.EWOULDBLOCK) {
			t.Errorf("probe: %v, want the gate to be held", err)
		}
		return epoch
	}, lease)
	if err != nil || !found {
		t.Errorf("claim: found %t, %v", found, err)
	}
	if err := probe.Close(); err != nil {
		t.Fatal(err)
	}
}
