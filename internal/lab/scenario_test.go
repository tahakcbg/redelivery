package lab_test

import (
	"bytes"
	"encoding/json"
	"os"
	"slices"
	"testing"

	"github.com/tahakcbg/redelivery/internal/lab"
	"github.com/tahakcbg/redelivery/internal/trace"
)

func runScenario(t *testing.T, fault trace.Fault, policy trace.Policy) trace.Run {
	t.Helper()
	run, err := testLab(t).RunScenario(t.Context(), fault, policy)
	if err != nil {
		t.Fatal(err)
	}
	document := trace.Document{Format: trace.Format, Version: trace.Version, Runs: []trace.Run{run}}
	var encoded bytes.Buffer
	if err := trace.Encode(&encoded, document); err != nil {
		t.Fatal(err)
	}
	if _, err := trace.Decode(&encoded); err != nil {
		t.Fatalf("recorded run does not survive a round trip: %v", err)
	}
	return run
}

func kinds(run trace.Run, attempt int) []trace.Kind {
	var found []trace.Kind
	for _, event := range run.Events {
		if event.Attempt == attempt {
			found = append(found, event.Kind)
		}
	}
	return found
}

func find(t *testing.T, run trace.Run, kind trace.Kind, attempt int) trace.Event {
	t.Helper()
	for _, event := range run.Events {
		if event.Kind == kind && event.Attempt == attempt {
			return event
		}
	}
	t.Fatalf("%s has no %s event for attempt %d", run.ID, kind, attempt)
	return trace.Event{}
}

func TestBaselineOutcomes(t *testing.T) {
	successful := func(effect trace.Kind) []trace.Kind {
		return []trace.Kind{
			trace.Claimed, trace.Sent, trace.Received, effect, trace.Replied, trace.Responded, trace.Acknowledged,
		}
	}
	tests := []struct {
		fault          trace.Fault
		first          []trace.Kind
		unkeyedEntries int
	}{
		{trace.NoFault, successful(trace.Recorded), 1},
		{trace.CrashBeforeSend, []trace.Kind{trace.Claimed, trace.Killed, trace.LeaseExpired}, 1},
		{trace.CloseBeforeWrite, []trace.Kind{
			trace.Claimed, trace.Sent, trace.Received, trace.ConnectionClosed, trace.RequestFailed, trace.Released,
		}, 1},
		{trace.CloseAfterWrite, []trace.Kind{
			trace.Claimed, trace.Sent, trace.Received, trace.Recorded, trace.ConnectionClosed, trace.RequestFailed, trace.Released,
		}, 2},
		{trace.CrashBeforeAck, []trace.Kind{
			trace.Claimed, trace.Sent, trace.Received, trace.Recorded, trace.Replied, trace.Responded, trace.Killed, trace.LeaseExpired,
		}, 2},
	}
	for _, test := range tests {
		for _, policy := range trace.Policies {
			t.Run(string(test.fault)+"/"+string(policy), func(t *testing.T) {
				run := runScenario(t, test.fault, policy)
				if got := kinds(run, 1); !slices.Equal(got, test.first) {
					t.Errorf("first attempt = %v, want %v", got, test.first)
				}
				attempts, entries := 1, 1
				if policy == trace.Unkeyed {
					entries = test.unkeyedEntries
				}
				if test.fault != trace.NoFault {
					attempts = 2
					effect := trace.Recorded
					if policy == trace.Keyed && test.unkeyedEntries == 2 {
						effect = trace.Deduplicated
					}
					if got := kinds(run, 2); !slices.Equal(got, successful(effect)) {
						t.Errorf("second attempt = %v, want %v", got, successful(effect))
					}
				}
				job := run.Jobs[0]
				if job.State != trace.Done || job.Attempts != attempts || job.Entries != entries || job.RecordedUnits != int64(entries) {
					t.Errorf("job = %+v, want done after %d attempts with %d entries", job, attempts, entries)
				}
				requests := attempts
				if test.fault == trace.CrashBeforeSend {
					requests--
				}
				if run.Summary.Requests != requests {
					t.Errorf("receiver saw %d requests, want %d", run.Summary.Requests, requests)
				}
			})
		}
	}
}

func TestClosedConnectionsLookIdenticalToTheClient(t *testing.T) {
	for _, policy := range trace.Policies {
		before := find(t, runScenario(t, trace.CloseBeforeWrite, policy), trace.RequestFailed, 1)
		after := find(t, runScenario(t, trace.CloseAfterWrite, policy), trace.RequestFailed, 1)
		if before.Outcome != "connection_closed" {
			t.Errorf("client observed %q, want connection_closed", before.Outcome)
		}
		if before.Outcome != after.Outcome || before.Detail != after.Detail {
			t.Errorf("client can tell the failures apart: %+v and %+v", before, after)
		}
	}
}

func TestClosedConnectionReachesItsCheckpoint(t *testing.T) {
	before := find(t, runScenario(t, trace.CloseBeforeWrite, trace.Unkeyed), trace.ConnectionClosed, 1)
	after := find(t, runScenario(t, trace.CloseAfterWrite, trace.Unkeyed), trace.ConnectionClosed, 1)
	if before.Entries != 0 || after.Entries != 1 {
		t.Errorf("entries at close = %d and %d, want 0 and 1", before.Entries, after.Entries)
	}
}

func TestOverlappingWorkerCannotAcknowledgeAfterExpiry(t *testing.T) {
	expected := map[trace.Policy]int{trace.Unkeyed: 2, trace.Keyed: 1}
	for policy, entries := range expected {
		run := runScenario(t, trace.Overlap, policy)
		paused := find(t, run, trace.Paused, 1)
		acknowledged := find(t, run, trace.Acknowledged, 2)
		rejected := find(t, run, trace.AckRejected, 1)
		if paused.Seq >= acknowledged.Seq || acknowledged.Seq >= rejected.Seq {
			t.Errorf("%s: pause, retry and stale acknowledgement are at %d, %d and %d",
				policy, paused.Seq, acknowledged.Seq, rejected.Seq)
		}
		if run.Jobs[0].Entries != entries || run.Jobs[0].State != trace.Done {
			t.Errorf("%s: job = %+v, want done with %d entries", policy, run.Jobs[0], entries)
		}
	}
}

func TestLogicalClockAdvancesExactlyToRetry(t *testing.T) {
	expected := map[trace.Fault]int64{
		trace.CrashBeforeAck:  lab.ScenarioLease.Microseconds(),
		trace.CloseAfterWrite: lab.ScenarioRetryDelay.Microseconds(),
	}
	for fault, at := range expected {
		claim := find(t, runScenario(t, fault, trace.Unkeyed), trace.Claimed, 2)
		if claim.AtUS != at {
			t.Errorf("%s: retry claimed at %d µs, want %d", fault, claim.AtUS, at)
		}
	}
}

func TestOutcomesMatchNodeReference(t *testing.T) {
	type step struct {
		Phase   string `json:"phase"`
		Attempt int    `json:"attempt"`
		Total   int    `json:"total"`
	}
	var reference []struct {
		Policy trace.Policy `json:"policy"`
		Fault  trace.Fault  `json:"fault"`
		Steps  []step       `json:"steps"`
	}
	encoded, err := os.ReadFile("testdata/node-reference.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(encoded, &reference); err != nil {
		t.Fatal(err)
	}
	phases := map[trace.Kind]string{
		trace.Enqueued: "queued", trace.Claimed: "claim", trace.Recorded: "commit", trace.Deduplicated: "duplicate",
		trace.Killed: "killed", trace.LeaseExpired: "expired", trace.Acknowledged: "ack",
	}
	if len(reference) != 6 {
		t.Fatalf("%d reference runs, want 6", len(reference))
	}
	for _, expected := range reference {
		run := runScenario(t, expected.Fault, expected.Policy)
		var steps []step
		total := 0
		for _, event := range run.Events {
			if event.Kind == trace.Recorded {
				total++
			}
			if phase, mapped := phases[event.Kind]; mapped {
				steps = append(steps, step{Phase: phase, Attempt: event.Attempt, Total: total})
			}
		}
		if !slices.Equal(steps, expected.Steps) {
			t.Errorf("%s:\n got %v\nwant %v", run.ID, steps, expected.Steps)
		}
	}
}
