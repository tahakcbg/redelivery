package trace_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/tahakcbg/redelivery/internal/trace"
)

type fixture struct {
	Name   string  `json:"name"`
	Text   *string `json:"text"`
	Path   []any   `json:"path"`
	Value  any     `json:"value"`
	Remove bool    `json:"remove"`
	Error  string  `json:"error"`
	GoOnly bool    `json:"go_only"`
}

func read(t testing.TB, name string) []byte {
	t.Helper()
	content, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return content
}

func patch(t *testing.T, node any, change fixture) {
	t.Helper()
	last := len(change.Path) - 1
	for i, step := range change.Path {
		switch container := node.(type) {
		case map[string]any:
			key := step.(string)
			if i == last && change.Remove {
				delete(container, key)
			} else if i == last {
				container[key] = change.Value
			}
			node = container[key]
		case []any:
			index := int(step.(float64))
			if i == last {
				container[index] = change.Value
			}
			node = container[index]
		default:
			t.Fatalf("path %v does not exist", change.Path)
		}
	}
}

func TestDecodeAcceptsRecordedTrace(t *testing.T) {
	original := read(t, "valid.json")
	document, err := trace.Decode(bytes.NewReader(original))
	if err != nil {
		t.Fatal(err)
	}
	var encoded bytes.Buffer
	if err := trace.Encode(&encoded, document); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(encoded.Bytes(), original) {
		t.Error("encoding a decoded trace changed it")
	}
}

func TestDecodeMatchesSharedCases(t *testing.T) {
	var fixtures []fixture
	if err := json.Unmarshal(read(t, "cases.json"), &fixtures); err != nil {
		t.Fatal(err)
	}
	for _, fixture := range fixtures {
		t.Run(fixture.Name, func(t *testing.T) {
			var encoded []byte
			if fixture.Text != nil {
				encoded = []byte(*fixture.Text)
			} else {
				var document any
				if err := json.Unmarshal(read(t, "valid.json"), &document); err != nil {
					t.Fatal(err)
				}
				patch(t, document, fixture)
				var err error
				if encoded, err = json.Marshal(document); err != nil {
					t.Fatal(err)
				}
			}
			_, err := trace.Decode(bytes.NewReader(encoded))
			if fixture.Error == "" {
				if err != nil {
					t.Errorf("rejected: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), fixture.Error) {
				t.Errorf("error = %v, want %q", err, fixture.Error)
			}
		})
	}
}

func TestDecodeRejectsTextItWouldAlter(t *testing.T) {
	valid := read(t, "valid.json")
	for name, tool := range map[string]string{"lone surrogate": `\ud800`, "invalid UTF-8": "\xff"} {
		damaged := bytes.Replace(valid, []byte(`"tool":"`), []byte(`"tool":"`+tool), 1)
		if _, err := trace.Decode(bytes.NewReader(damaged)); err == nil || !strings.Contains(err.Error(), "unreadable text") {
			t.Errorf("%s: error = %v, want unreadable text", name, err)
		}
	}
}

func TestDecodeRejectsRepeatedFields(t *testing.T) {
	repeated := bytes.Replace(read(t, "valid.json"), []byte(`"events":`), []byte(`"events":[],"events":`), 1)
	if _, err := trace.Decode(bytes.NewReader(repeated)); err == nil || !strings.Contains(err.Error(), "run repeats events") {
		t.Errorf("error = %v, want one about the repeated field", err)
	}
}

func TestDecodeRejectsOversizedInput(t *testing.T) {
	_, err := trace.Decode(bytes.NewReader(make([]byte, trace.MaxBytes+1)))
	if !errors.Is(err, trace.ErrTooLarge) {
		t.Errorf("error = %v, want ErrTooLarge", err)
	}
}

func TestEncodeRefusesTracesItCannotReadBack(t *testing.T) {
	document, err := trace.Decode(bytes.NewReader(read(t, "valid.json")))
	if err != nil {
		t.Fatal(err)
	}
	document.Runs[0].Summary.Entries++
	var encoded bytes.Buffer
	if err := trace.Encode(&encoded, document); err == nil || encoded.Len() != 0 {
		t.Errorf("wrote %d bytes with error %v, want none and an error", encoded.Len(), err)
	}
}

func TestValidateRejectsWhatFixturesCannotExpress(t *testing.T) {
	tests := map[string]func(*trace.Document){
		"repeated": func(d *trace.Document) { d.Runs = append(d.Runs, d.Runs[0]) },
		"listed twice": func(d *trace.Document) {
			run := &d.Runs[0]
			run.Jobs = append(run.Jobs, run.Jobs[0])
			run.Workload.Jobs = 2
		},
		"more than 1000 events": func(d *trace.Document) {
			run := &d.Runs[0]
			for range trace.MaxJobEvents {
				run.Events = append(run.Events, trace.Event{Seq: len(run.Events) + 1, Kind: trace.Enqueued, Job: run.Jobs[0].ID})
			}
		},
		"not a list": func(d *trace.Document) { d.Runs[0].Events = nil },
		"total lock wait": func(d *trace.Document) {
			run := &d.Runs[0]
			run.Workload.Jobs = 3
			run.Jobs = nil
			for _, id := range []string{"a", "b", "c"} {
				run.Jobs = append(run.Jobs, trace.Job{ID: id, Units: 1, Fault: trace.NoFault, State: trace.Open, Attempts: 1})
			}
			run.Events = nil
			for i := range 2049 {
				run.Events = append(run.Events, trace.Event{Seq: i + 1, Kind: trace.Claimed, Attempt: 1, Job: run.Jobs[i%3].ID, LockWaitUS: trace.MaxInteger})
			}
			run.Events[2048].LockWaitUS = 2055
			run.Summary = trace.Summarize(*run)
		},
	}
	for message, change := range tests {
		document, err := trace.Decode(bytes.NewReader(read(t, "valid.json")))
		if err != nil {
			t.Fatal(err)
		}
		change(&document)
		if err := document.Validate(); err == nil || !strings.Contains(err.Error(), message) {
			t.Errorf("error = %v, want %q", err, message)
		}
	}
}

func TestEventLimitIsExact(t *testing.T) {
	const jobs = trace.MaxEvents/trace.MaxJobEvents + 1
	document, err := trace.Decode(bytes.NewReader(read(t, "valid.json")))
	if err != nil {
		t.Fatal(err)
	}
	run := &document.Runs[0]
	run.Status, run.Workload.Jobs = trace.Interrupted, jobs
	run.Jobs = make([]trace.Job, jobs)
	for i := range run.Jobs {
		run.Jobs[i] = trace.Job{ID: strconv.Itoa(i), Units: 1, Fault: trace.NoFault, State: trace.Open}
	}
	run.Events = make([]trace.Event, trace.MaxEvents, trace.MaxEvents+1)
	for i := range run.Events {
		run.Events[i] = trace.Event{Seq: i + 1, Kind: trace.Enqueued, Job: run.Jobs[i%jobs].ID}
	}
	run.Summary = trace.Summarize(*run)
	if err := document.Validate(); err != nil {
		t.Errorf("%d events: %v", len(run.Events), err)
	}
	run.Events = append(run.Events, trace.Event{Seq: trace.MaxEvents + 1, Kind: trace.Enqueued, Job: "0"})
	if err := document.Validate(); err == nil || !strings.Contains(err.Error(), "500001 events, limit is 500000") {
		t.Errorf("one event over the limit: %v", err)
	}
}

func FuzzDecode(f *testing.F) {
	f.Add(read(f, "valid.json"))
	f.Add([]byte(`{"format":"redelivery-trace","version":1,"runs":[]}`))
	f.Add([]byte(`{"format":"redelivery-trace","version":2}`))
	f.Fuzz(func(t *testing.T, encoded []byte) {
		document, err := trace.Decode(bytes.NewReader(encoded))
		if err != nil {
			return
		}
		var again bytes.Buffer
		if err := trace.Encode(&again, document); err != nil {
			t.Fatal(err)
		}
		if _, err := trace.Decode(&again); err != nil {
			t.Fatalf("accepted trace is rejected after encoding: %v", err)
		}
	})
}
