package queue_test

import (
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/tahakcbg/redelivery/internal/queue"
)

func BenchmarkClaimAndAcknowledge(b *testing.B) {
	q, err := queue.Create(b.Context(), filepath.Join(b.TempDir(), "queue.db"), time.Second)
	if err != nil {
		b.Fatal(err)
	}
	jobs := make([]queue.Job, b.N)
	for i := range jobs {
		jobs[i] = queue.Job{ID: strconv.Itoa(i), Units: 1}
	}
	if err := q.Enqueue(b.Context(), jobs, 1, epoch); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for range b.N {
		claim, _, err := q.Claim(b.Context(), "worker", at(epoch), lease)
		if err != nil {
			b.Fatal(err)
		}
		if err := q.Acknowledge(b.Context(), claim, at(epoch)); err != nil {
			b.Fatal(err)
		}
	}
	b.StopTimer()
	if err := q.Close(); err != nil {
		b.Fatal(err)
	}
}
