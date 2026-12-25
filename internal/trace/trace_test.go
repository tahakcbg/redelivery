package trace_test

import (
	"testing"

	"github.com/tahakcbg/redelivery/internal/trace"
)

func TestSummarizeSeparatesMissingAndDuplicateRecords(t *testing.T) {
	run := trace.Run{
		Clock:  trace.WallClock,
		WallUS: 2_000_000,
		Jobs: []trace.Job{
			{ID: "missing", Units: 1, State: trace.Done, Attempts: 1},
			{ID: "twice", Units: 1, State: trace.Done, Attempts: 2, Entries: 2, RecordedUnits: 2},
			{ID: "wrong", Units: 3, State: trace.DeadLetter, Attempts: 1, Entries: 1, RecordedUnits: 1},
			{ID: "waiting", Units: 1, State: trace.Open},
		},
		Events: []trace.Event{
			{Kind: trace.Claimed, Job: "missing", Attempt: 1, AtUS: 100, LockWaitUS: 5},
			{Kind: trace.Claimed, Job: "twice", Attempt: 1, AtUS: 200, LockWaitUS: 7},
			{Kind: trace.Acknowledged, Job: "missing", Attempt: 1, AtUS: 400, LockWaitUS: 1},
			{Kind: trace.Claimed, Job: "twice", Attempt: 2, AtUS: 900},
			{Kind: trace.Acknowledged, Job: "twice", Attempt: 2, AtUS: 1200},
			{Kind: trace.AckRejected, Job: "twice", Attempt: 1, AtUS: 1300, LockWaitUS: 2},
		},
	}
	want := trace.Summary{
		Done: 2, Dead: 1, Open: 1, Attempts: 4, Retries: 1, StaleAcks: 1,
		Entries: 3, MissingJobs: 1, DuplicatedJobs: 1, ExtraEntries: 1, WrongUnitJobs: 1,
		JobsPerSecond: 1, LatencySamples: 2, LatencyP50US: 300, LatencyP95US: 1000,
		QueueLockWaitUS: 15, QueueLockWaitP95: 7,
	}
	if got := trace.Summarize(run); got != want {
		t.Errorf("summary = %+v\nwant %+v", got, want)
	}
}

func TestLogicalRunsReportNoPerformance(t *testing.T) {
	run := trace.Run{
		Clock: trace.LogicalClock, WallUS: 1000,
		Jobs: []trace.Job{{ID: "a", Units: 1, State: trace.Done, Attempts: 1, Entries: 1, RecordedUnits: 1}},
		Events: []trace.Event{
			{Kind: trace.Claimed, Job: "a", Attempt: 1},
			{Kind: trace.Acknowledged, Job: "a", Attempt: 1, AtUS: 2_000_000},
		},
	}
	summary := trace.Summarize(run)
	if summary.JobsPerSecond != 0 || summary.LatencySamples != 0 {
		t.Errorf("logical time produced throughput %v and %d latency samples", summary.JobsPerSecond, summary.LatencySamples)
	}
}
