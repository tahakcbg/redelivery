package trace

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"slices"
	"unicode"
	"unicode/utf8"
)

var ErrTooLarge = fmt.Errorf("trace exceeds %d MiB", MaxBytes>>20)

func Encode(w io.Writer, document Document) error {
	if err := document.Validate(); err != nil {
		return fmt.Errorf("refusing to write an invalid trace: %w", err)
	}
	encoded, err := json.Marshal(document)
	if err != nil {
		return fmt.Errorf("encode trace: %w", err)
	}
	if len(encoded) >= MaxBytes {
		return ErrTooLarge
	}
	if _, err := w.Write(append(encoded, '\n')); err != nil {
		return fmt.Errorf("write trace: %w", err)
	}
	return nil
}

func Decode(r io.Reader) (Document, error) {
	encoded, err := io.ReadAll(io.LimitReader(r, MaxBytes+1))
	if err != nil {
		return Document{}, fmt.Errorf("read trace: %w", err)
	}
	if len(encoded) > MaxBytes {
		return Document{}, ErrTooLarge
	}
	if len(bytes.TrimSpace(encoded)) == 0 {
		return Document{}, errors.New("trace is empty")
	}
	var header struct {
		Format  string `json:"format"`
		Version int    `json:"version"`
	}
	if err := json.Unmarshal(encoded, &header); err != nil {
		return Document{}, fmt.Errorf("not a Redelivery trace: %w", err)
	}
	if header.Format != Format {
		return Document{}, fmt.Errorf("not a Redelivery trace: format is %.40q", header.Format)
	}
	if header.Version != Version {
		return Document{}, fmt.Errorf("unsupported trace version %d: this build reads version %d", header.Version, Version)
	}
	document := Document{}
	layout := shape{decoder: json.NewDecoder(bytes.NewReader(encoded)), fields: make(map[reflect.Type][]field)}
	if err := layout.check("document", reflect.TypeOf(document)); err != nil {
		return Document{}, fmt.Errorf("invalid trace: %w", err)
	}
	if err := json.Unmarshal(encoded, &document); err != nil {
		return Document{}, fmt.Errorf("invalid trace: %w", err)
	}
	if err := document.Validate(); err != nil {
		return Document{}, fmt.Errorf("invalid trace: %w", err)
	}
	return document, nil
}

func (d Document) Validate() error {
	environment := d.Environment
	for _, text := range []string{environment.Tool, environment.Go, environment.SQLite, environment.OS, environment.Arch} {
		if !validText(text) {
			return errors.New("environment has unreadable text")
		}
	}
	if len(d.Runs) == 0 || len(d.Runs) > MaxRuns {
		return fmt.Errorf("%d runs, want 1 to %d", len(d.Runs), MaxRuns)
	}
	seen := make(map[string]bool)
	events := 0
	for _, run := range d.Runs {
		if run.ID == "" || !validText(run.ID) || seen[run.ID] {
			return fmt.Errorf("run ID %.40q is empty, unreadable or repeated", run.ID)
		}
		seen[run.ID] = true
		if err := run.validate(); err != nil {
			return fmt.Errorf("run %s: %w", run.ID, err)
		}
		events += len(run.Events)
	}
	if events > MaxEvents {
		return fmt.Errorf("%d events, limit is %d", events, MaxEvents)
	}
	return nil
}

func (r Run) validate() error {
	switch {
	case !slices.Contains(Policies, r.Policy):
		return fmt.Errorf("unknown policy %.40q", r.Policy)
	case r.Clock != LogicalClock && r.Clock != WallClock:
		return fmt.Errorf("unknown clock %.40q", r.Clock)
	case r.Status != Complete && r.Status != Interrupted:
		return fmt.Errorf("unknown status %.40q", r.Status)
	case r.WallUS < 0 || r.WallUS > MaxInteger:
		return errors.New("wall time is out of range")
	case len(r.Jobs) == 0 || len(r.Jobs) > MaxJobs || len(r.Jobs) != r.Workload.Jobs:
		return fmt.Errorf("%d jobs listed for a workload of %d", len(r.Jobs), r.Workload.Jobs)
	case r.Events == nil:
		return errors.New("events is not a list")
	}
	if err := r.Workload.validate(); err != nil {
		return err
	}
	attempts := make(map[string]int, len(r.Jobs))
	for _, job := range r.Jobs {
		if _, repeated := attempts[job.ID]; repeated {
			return fmt.Errorf("job %s is listed twice", job.ID)
		}
		if err := job.validate(r.Workload.MaxAttempts); err != nil {
			return err
		}
		attempts[job.ID] = job.Attempts
	}
	recorded := make(map[string]int, len(r.Jobs))
	previous := int64(0)
	for i, event := range r.Events {
		if event.Seq != i+1 {
			return fmt.Errorf("event %d has sequence %d", i+1, event.Seq)
		}
		if event.AtUS < previous || event.AtUS > MaxInteger {
			return fmt.Errorf("event %d has a time out of order", event.Seq)
		}
		previous = event.AtUS
		limit, known := attempts[event.Job]
		if !known {
			return fmt.Errorf("event %d names unknown job %.40q", event.Seq, event.Job)
		}
		if err := event.validate(limit); err != nil {
			return fmt.Errorf("event %d: %w", event.Seq, err)
		}
		if recorded[event.Job]++; recorded[event.Job] > MaxJobEvents {
			return fmt.Errorf("job %s has more than %d events", event.Job, MaxJobEvents)
		}
	}
	if r.Summary != Summarize(r) {
		return errors.New("summary does not match the recorded jobs and events")
	}
	if r.Summary.QueueLockWaitUS < 0 || r.Summary.QueueLockWaitUS > MaxInteger {
		return errors.New("total lock wait is out of range")
	}
	return nil
}

func (w Workload) validate() error {
	inRange := func(value int64) bool { return value >= 0 && value <= MaxInteger }
	switch {
	case w.Workers < 1 || w.Workers > MaxInteger || w.MaxAttempts < 1 || w.MaxAttempts > MaxAttempts:
		return errors.New("workload limits are out of range")
	case w.FaultRate < 0 || w.FaultRate > 1:
		return errors.New("fault rate is outside 0 to 1")
	case !inRange(w.Seed) || !inRange(w.LeaseUS) || !inRange(w.RetryDelayUS) || !inRange(w.RequestTimeoutUS):
		return errors.New("workload seed or duration is out of range")
	}
	return nil
}

func (j Job) validate(maxAttempts int) error {
	switch {
	case j.ID == "" || !validText(j.ID):
		return errors.New("a job has an empty or unreadable ID")
	case !slices.Contains(Faults, j.Fault):
		return fmt.Errorf("job %s has unknown fault %.40q", j.ID, j.Fault)
	case j.State != Open && j.State != Done && j.State != DeadLetter:
		return fmt.Errorf("job %s has unknown state %.40q", j.ID, j.State)
	case j.Units < 1 || j.Units > MaxInteger || j.RecordedUnits < 0 || j.RecordedUnits > MaxInteger:
		return fmt.Errorf("job %s has units out of range", j.ID)
	case j.Attempts < 0 || j.Attempts > maxAttempts || j.Entries < 0 || j.Entries > maxAttempts:
		return fmt.Errorf("job %s has counts out of range", j.ID)
	}
	return nil
}

func (e Event) validate(attempts int) error {
	switch {
	case e.Kind.Lane() == "":
		return fmt.Errorf("unknown kind %.40q", e.Kind)
	case e.Kind == Enqueued && e.Attempt != 0, e.Kind != Enqueued && (e.Attempt < 1 || e.Attempt > attempts):
		return fmt.Errorf("attempt %d is out of range", e.Attempt)
	case e.Entries < 0 || e.Entries > attempts:
		return errors.New("entry count is out of range")
	case e.LockWaitUS < 0 || e.LockWaitUS > MaxInteger:
		return errors.New("lock wait is out of range")
	case !validText(e.Worker) || !validText(e.Outcome) || !validText(e.Detail):
		return errors.New("text is unreadable or too long")
	}
	return nil
}

func validText(text string) bool {
	if !utf8.ValidString(text) || utf8.RuneCountInString(text) > MaxTextLength {
		return false
	}
	for _, character := range text {
		if character == utf8.RuneError || !unicode.IsPrint(character) {
			return false
		}
	}
	return true
}
